// SPDX-License-Identifier: AGPL-3.0-or-later

package modules

// What a module proposes its user: a reply to a message, or text to insert in the message being
// written. The gateway keeps a proposal, and acts on nothing: the webmail shows it, its user
// confirms it or not, and the webmail does what is confirmed, with its own session. The recipients
// of a reply are those of its message, as the webmail chooses them: never the module's, nor its
// model's.
//
// A proposal is bound to its account, its module, and the digest of its content: it serves once
// (take), and lives an hour. The memory holds 20 of them per account; one ticket makes 3 at most.
// A consent withdrawn or given again drops the module's proposals for the account; a proposal of a
// module no longer in force for its account, or without user.confirm, is neither listed nor taken.

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/blocks"
	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// ProposalKind is what a proposal is.
type ProposalKind string

const (
	// ProposalReply is a reply to a message, its text: the message's recipients, as the webmail
	// chooses them.
	ProposalReply ProposalKind = "reply"
	// ProposalInsertText is text for the message being written.
	ProposalInsertText ProposalKind = "insert_text"
)

// ProposalKinds are those served. A new message and an appointment wait for a client that needs
// them: they would have the model choose their recipients.
var ProposalKinds = []ProposalKind{ProposalReply, ProposalInsertText}

// The bounds of the proposals.
const (
	proposalLife       = time.Hour
	proposalText       = 10000    // characters of a proposal's text
	proposalsByAccount = 20       // proposals held for one account
	proposalsByTicket  = 3        // proposals one ticket makes, taken ones included
	proposalsBytes     = 16 << 20 // the texts held, every account's
)

// The refusals of proposals.
var (
	ErrNoProposal     = errors.New("modules: no such proposal")
	ErrProposalDigest = errors.New("modules: the proposal's digest differs")
	ErrProposalsFull  = errors.New("modules: too many proposals held")
	ErrTicketSpent    = errors.New("modules: the ticket made its proposals")
)

// Proposal is a proposal as the webmail reads it.
type Proposal struct {
	ID      string       `json:"id"`
	Module  string       `json:"module"`
	Kind    ProposalKind `json:"kind"`
	Message string       `json:"message,omitempty"` // a reply's message: the core's identifier
	Text    string       `json:"text"`
	// Digest is the SHA-256, in hexadecimal, of the content's JSON as encoding/json writes
	// proposalContent: {"kind":…,"message":…,"text":…}, the message the core's identifier, absent
	// for insert_text.
	Digest  string    `json:"digest"`
	Expires time.Time `json:"expires"`
}

// proposalContent is what a proposal's digest is of.
type proposalContent struct {
	Kind    ProposalKind `json:"kind"`
	Message string       `json:"message,omitempty"`
	Text    string       `json:"text"`
}

func (c proposalContent) digest() string {
	b, _ := json.Marshal(c) // strings alone
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// heldProposal is a proposal in memory, with its account and its rank among those made.
type heldProposal struct {
	Proposal
	account string
	made    uint64
}

// ticketCount is how many proposals a ticket made, kept until the ticket's end.
type ticketCount struct {
	n     int
	until time.Time
}

// Proposals holds the proposals, in memory alone: a restart forgets them.
type Proposals struct {
	now func() time.Time

	mu       sync.Mutex
	held     map[string]*heldProposal // by identifier
	byTicket map[digest]*ticketCount
	bytes    int
	made     uint64 // the proposals made, the rank of the next
}

// NewProposals builds an empty memory; now is its clock, time.Now when nil.
func NewProposals(now func() time.Time) *Proposals {
	if now == nil {
		now = time.Now
	}
	return &Proposals{now: now, held: map[string]*heldProposal{}, byTicket: map[digest]*ticketCount{}}
}

// Make keeps a proposal of the mandate's module for its account. message is the core's identifier
// of a reply's message, "" for insert_text: the caller checked that the module reads it. Past the
// bounds of the memory, ErrProposalsFull; past the ticket's, ErrTicketSpent.
func (p *Proposals) Make(m Mandate, kind ProposalKind, message, text string) (Proposal, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.sweep(now)
	if c := p.byTicket[m.ticket]; c != nil && c.n >= proposalsByTicket {
		return Proposal{}, ErrTicketSpent
	}
	n := 0
	for _, h := range p.held {
		if h.account == m.Account {
			n++
		}
	}
	if n >= proposalsByAccount || p.bytes+len(text) > proposalsBytes {
		return Proposal{}, ErrProposalsFull
	}
	content := proposalContent{Kind: kind, Message: message, Text: text}
	out := Proposal{ID: secret(), Module: m.Module, Kind: kind, Message: message, Text: text,
		Digest: content.digest(), Expires: now.Add(proposalLife)}
	p.held[out.ID] = &heldProposal{Proposal: out, account: m.Account, made: p.made}
	p.made++
	p.bytes += len(text)
	c := p.byTicket[m.ticket]
	if c == nil {
		c = &ticketCount{until: m.Expires}
		p.byTicket[m.ticket] = c
	}
	c.n++
	return out, nil
}

// List gives the account's live proposals, the oldest first: in the order they were made, which
// two proposals made at the same instant, or a clock set back, keep.
func (p *Proposals) List(account string) []Proposal {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sweep(p.now())
	var mine []*heldProposal
	for _, h := range p.held {
		if h.account == account {
			mine = append(mine, h)
		}
	}
	slices.SortFunc(mine, func(a, b *heldProposal) int { return cmp.Compare(a.made, b.made) })
	out := make([]Proposal, 0, len(mine))
	for _, h := range mine {
		out = append(out, h.Proposal)
	}
	return out
}

// Peek gives a live proposal of the account, without taking it.
func (p *Proposals) Peek(account, id string) (Proposal, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sweep(p.now())
	h, ok := p.held[id]
	if !ok || h.account != account {
		return Proposal{}, ErrNoProposal
	}
	return h.Proposal, nil
}

// Take gives a live proposal of the account, and forgets it: it serves once. A digest that differs
// from the proposal's is ErrProposalDigest, and the proposal stays.
func (p *Proposals) Take(account, id, digest string) (Proposal, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sweep(p.now())
	h, ok := p.held[id]
	switch {
	case !ok || h.account != account:
		return Proposal{}, ErrNoProposal
	case h.Digest != digest:
		return Proposal{}, ErrProposalDigest
	}
	p.forget(id)
	return h.Proposal, nil
}

// Drop forgets a module's proposals for an account, as a consent withdrawn or given again does;
// module "" forgets all of the account's. It says how many it forgot.
func (p *Proposals) Drop(account, module string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for id, h := range p.held {
		if h.account == account && (module == "" || h.Module == module) {
			p.forget(id)
			n++
		}
	}
	return n
}

// forgetOne forgets one proposal: one the gateway could not write in its audit log.
func (p *Proposals) forgetOne(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.forget(id)
}

// forget forgets one proposal; the lock is held.
func (p *Proposals) forget(id string) {
	if h, ok := p.held[id]; ok {
		p.bytes -= len(h.Text)
		delete(p.held, id)
	}
}

// sweep forgets the proposals past their end, and the counts of tickets past theirs; the lock is
// held.
func (p *Proposals) sweep(now time.Time) {
	for id, h := range p.held {
		if !now.Before(h.Expires) {
			p.forget(id)
		}
	}
	for t, c := range p.byTicket {
		if !now.Before(c.until) {
			delete(p.byTicket, t)
		}
	}
}

// The module's side: POST /v1/proposals, under user.confirm.

// opProposal names a proposal's call in the audit log.
const opProposal = "proposal"

// proposalNames are the names of a proposal's body.
var proposalNames = map[string]bool{"kind": true, "message": true, "text": true}

// proposalRequest is a proposal as the module sends it.
type proposalRequest struct {
	Kind    ProposalKind `json:"kind"`
	Message string       `json:"message"` // a reply's message, as the module reads it (msg_…)
	Text    string       `json:"text"`
}

// proposalAnswer is what the module learns of its proposal: the identifier a block of the kind
// proposal names (internal/blocks), its digest, and its end.
type proposalAnswer struct {
	ID      string    `json:"id"`
	Digest  string    `json:"digest"`
	Expires time.Time `json:"expires"`
}

// propose keeps a proposal of the module for its user. It is counted in the caps and written in
// the audit log as any call: the names of the fields it used, never their values. A proposal whose
// line cannot be written is not kept.
func (c *Catalog) propose(w http.ResponseWriter, r *http.Request, call *Call) {
	start := c.cfg.Now()
	made, fields, p := c.proposal(r, call)
	line := c.line(call, start, p)
	line.Tool, line.Scope = opProposal, string(ScopeUserConfirm)
	if p == nil {
		line.Items, line.Fields = 1, fields
	}
	if !c.record(line) {
		if made != nil {
			c.cfg.Proposals.forgetOne(made.ID)
		}
		Fail(w, tools.NewProblem(tools.CodeUnavailable, ""))
		return
	}
	if p != nil {
		Fail(w, p)
		return
	}
	answer(w, made)
}

// proposal reads the proposal, checks that the module reads a reply's message, and keeps it.
func (c *Catalog) proposal(r *http.Request, call *Call) (*proposalAnswer, []string, *tools.Problem) {
	m := call.Mandate
	if p := c.caps.admit(m.Module, m.Account, c.cfg.Now()); p != nil {
		return nil, nil, p
	}
	if r.URL.RawQuery != "" {
		return nil, nil, tools.NewProblem(tools.CodeInvalidRequest, "no query is taken here")
	}
	if t, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || t != "application/json" {
		return nil, nil, tools.NewProblem(tools.CodeInvalidRequest, "the body is application/json")
	}
	b, err := io.ReadAll(r.Body)
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		return nil, nil, tools.NewProblem(tools.CodePayloadTooLarge, "")
	case err != nil:
		return nil, nil, tools.NewProblem(tools.CodeInvalidRequest, "the body could not be read")
	}
	var q proposalRequest
	if !tools.Strict(b, proposalNames, &q) {
		return nil, nil, tools.NewProblem(tools.CodeInvalidRequest, "a proposal is one object: kind, message, text")
	}
	if !slices.Contains(ProposalKinds, q.Kind) {
		return nil, nil, tools.NewProblem(tools.CodeInvalidRequest, "kind: reply or insert_text")
	}
	if !blocks.UserText(q.Text, proposalText) {
		return nil, nil, tools.NewProblem(tools.CodeInvalidRequest,
			fmt.Sprintf("text: 1 to %d characters, line feeds and tabs, no other control", proposalText))
	}
	fields := []string{"kind", "text"}
	var message string
	switch {
	case q.Kind == ProposalInsertText && q.Message != "":
		return nil, nil, tools.NewProblem(tools.CodeInvalidRequest, "message: a reply's alone")
	case q.Kind == ProposalReply && q.Message == "":
		return nil, nil, tools.NewProblem(tools.CodeInvalidRequest, "message is required for a reply")
	case q.Kind == ProposalReply:
		var p *tools.Problem
		if message, p = c.readable(r.Context(), call, q.Message); p != nil {
			return nil, nil, p
		}
		fields = []string{"kind", "message", "text"}
	}
	made, err := c.cfg.Proposals.Make(m, q.Kind, message, q.Text)
	switch {
	case errors.Is(err, ErrTicketSpent):
		return nil, nil, tools.NewProblem(tools.CodeRateLimited, fmt.Sprintf("%d proposals per ticket",
			proposalsByTicket))
	case errors.Is(err, ErrProposalsFull):
		return nil, nil, full()
	case err != nil:
		return nil, nil, tools.NewProblem(tools.CodeUnavailable, "")
	}
	return &proposalAnswer{ID: made.ID, Digest: made.Digest, Expires: made.Expires.UTC()}, fields, nil
}

// readable gives the core's identifier of a reply's message, when the module reads it under its
// mandate: mail.read in force, the message in the perimeter, and under a ticket bound to a
// message, in its thread. Every way to miss is not_found, as a read answers it.
func (c *Catalog) readable(ctx context.Context, call *Call, sealed string) (string, *tools.Problem) {
	scopes := toolScopes(c.scopes(call))
	if !slices.Contains(scopes, tools.ScopeRead) {
		return "", tools.NewProblem(tools.CodeScopeNotGranted, "a reply's message is read under mail.read")
	}
	ctx, cancel := context.WithTimeout(ctx, callTime)
	defer cancel()
	box, leave, p := c.open(ctx, call.Mandate)
	if p != nil {
		return "", p
	}
	defer leave()
	id, p := c.env(call, box, scopes).Readable(ctx, sealed)
	if p != nil && p.Code == tools.CodeUnavailable && box.SessionLost() {
		return "", tools.NewProblem(tools.CodeUnauthenticated, "")
	}
	return id, p
}

// The webmail's side, on front.sock.

type proposalTakeRequest struct {
	Session string `json:"session"`
	ID      string `json:"id"`
	Digest  string `json:"digest"`
}

// proposals lists the proposals of the account of the session, of the modules in force for it
// with user.confirm. A proposal of a module that no longer is is forgotten.
func (f *Front) proposals(w http.ResponseWriter, r *http.Request) {
	var q sessionRequest
	if !f.read(w, r, &q) || !f.shaped(w, idShaped(q.Session)) {
		return
	}
	account, address, _, err := f.cfg.Tickets.Session(q.Session)
	if err != nil {
		Fail(w, problem(tools.CodeUnauthenticated))
		return
	}
	out := []Proposal{}
	for _, pr := range f.cfg.Proposals.List(account) {
		ok, p := f.confirms(pr.Module, account, address)
		if p != nil {
			Fail(w, p)
			return
		}
		if !ok {
			f.cfg.Proposals.Drop(account, pr.Module)
			continue
		}
		out = append(out, pr)
	}
	answer(w, struct {
		Proposals []Proposal `json:"proposals"`
	}{out})
}

// take gives a proposal of the account of the session, and forgets it: the webmail asks it when its
// user confirmed what it showed, with the digest of what it showed. A proposal unknown, of another
// account, past its end, already taken, or whose digest differs, is not_found; it is not taken
// then. Its module must still be in force for the account, with user.confirm.
func (f *Front) take(w http.ResponseWriter, r *http.Request) {
	var q proposalTakeRequest
	if !f.read(w, r, &q) || !f.shaped(w, idShaped(q.Session) && idShaped(q.ID) && digestShaped(q.Digest)) {
		return
	}
	account, address, _, err := f.cfg.Tickets.Session(q.Session)
	if err != nil {
		Fail(w, problem(tools.CodeUnauthenticated))
		return
	}
	held, err := f.cfg.Proposals.Peek(account, q.ID)
	if err != nil {
		Fail(w, problem(tools.CodeNotFound))
		return
	}
	ok, p := f.confirms(held.Module, account, address)
	switch {
	case p != nil:
		Fail(w, p)
		return
	case !ok:
		f.cfg.Proposals.Drop(account, held.Module)
		Fail(w, problem(tools.CodeNotFound))
		return
	}
	taken, err := f.cfg.Proposals.Take(account, q.ID, q.Digest)
	if err != nil {
		Fail(w, problem(tools.CodeNotFound))
		return
	}
	f.record(audit.Event{Channel: audit.ChannelWebmail, Action: audit.ActionModuleProposalTake,
		Account: &audit.Account{ID: account, Address: address}, Target: moduleTarget(taken.Module),
		Scope: string(ScopeUserConfirm), Result: audit.ResultOK, Detail: "kind: " + string(taken.Kind)})
	answer(w, taken)
}

// confirms says whether a module is in force for the account with user.confirm. A state that
// cannot be read is a refusal of the request.
func (f *Front) confirms(module, account, address string) (bool, *tools.Problem) {
	_, _, scopes, why := f.cfg.Judge.inForce(module, account, address)
	switch why {
	case accepted:
		return slices.Contains(scopes, ScopeUserConfirm), nil
	case unreadable:
		return false, problem(tools.CodeUnavailable)
	}
	return false, nil
}

// digestShaped says whether s may be a proposal's digest: 64 hexadecimal digits, in lower case.
func digestShaped(s string) bool {
	if len(s) != 2*sha256.Size {
		return false
	}
	for _, c := range []byte(s) {
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}
