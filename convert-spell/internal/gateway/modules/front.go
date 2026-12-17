// SPDX-License-Identifier: AGPL-3.0-or-later

package modules

// What the webmail asks on front.sock, on the Go core: its user's sessions of the gateway, the
// tickets of a module, the modules offered to its user, the user's consents, and what the modules
// propose (proposals.go). The routes of Zimbra's front.sock (internal/gateway/frontapi) are not
// served here.
//
// Every request is a POST of one JSON object, read strictly: an unknown field, anything after the
// object, or a body over maxFrontBody is refused. Every answer is a JSON object; a refusal is
// application/problem+json, with a code and no text: the webmail translates the code.
//
// Whose. A session of the gateway opens with a gateway token of the core, the one the core gives
// the webmail for its user's web session, five minutes at most: the core names its account, and the
// session keeps it. Nothing in a request names an account. The webmail refreshes the token; a
// refresh with a token of another account ends the session, with an alert. Neither a token nor a
// session's identifier is ever written: not in a log, not in the audit log, not in an answer but
// the one that opens the session.
//
// Consenting. The webmail says when its user proved who they are, and whether with a second
// factor, as the core gave it these facts with the token: the gateway cannot read them again. It
// checks what it can: the session's token is alive and of the session's account; the proof is of
// less than five minutes, and of one minute ahead at most, the base's clock may run on another
// host; and where the account's domain asks it (require_second_factor in modules/domains.json, off
// by default), the proof passed a second factor. A domain without the rule asks for nothing more
// than a fresh proof. The consent is written to the audit log: its intention before, nothing
// written when it cannot be; its result after. Consenting again in place of a consent kills the
// module's tickets for the account.
//
// Withdrawing a consent kills the module's tickets for the account, and ends their calls at once;
// it drops the module's proposals for the account, as consenting again does.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/perimeter"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// The webmail's requests.
const (
	PathSessions        = "/v1/front/sessions"         // {token} → {session}
	PathSessionRefresh  = "/v1/front/sessions/refresh" // {session, token}
	PathSessionEnd      = "/v1/front/sessions/end"     // {session}
	PathTickets         = "/v1/front/tickets"          // {session, module, purpose, item?} → {ticket, expires, item?}
	PathModules         = "/v1/front/modules"          // {session} → the modules offered to the account
	PathConsents        = "/v1/front/consents"         // {session, module, scopes, perimeter?, provedAt, totp}
	PathConsentWithdraw = "/v1/front/consents/withdraw"
	PathProposals       = "/v1/front/proposals"      // {session} → the account's proposals
	PathProposalTake    = "/v1/front/proposals/take" // {session, id, digest} → the proposal, taken
)

// AlertSessionOtherAccount is the alert of a gateway token of another account than its session's:
// the session ends, with its tickets.
const AlertSessionOtherAccount = "module_session_other_account"

const (
	maxFrontBody = 16 << 10
	maxToken     = 4096
	maxItem      = 255 // a JMAP identifier
	// proofAge bounds the age of the proof a consent comes with; proofAhead, a proof dated ahead.
	proofAge   = 5 * time.Minute
	proofAhead = time.Minute
	// fullRetry is the Retry-After of a memory full of tickets or sessions.
	fullRetry = 60
)

// accountTime bounds the core's answer that names a token's account. A variable for the tests.
var accountTime = 15 * time.Second

// Accounts names the account a gateway token opens: gocore.Core. A token the core refuses is
// core.ErrSession.
type Accounts interface {
	Account(ctx context.Context, token string) (id, address string, err error)
}

// Sealer seals an identifier of the core for an account: opaque.Sealer.
type Sealer interface {
	Seal(kind opaque.Kind, account, id string) string
}

// Recorder writes a line of the audit log: audit.Log.
type Recorder interface {
	Record(e audit.Event) error
}

// FrontConfig is what the webmail's routes need.
type FrontConfig struct {
	Tickets *Tickets
	Judge   *Judge
	Core    Accounts
	IDs     Sealer
	Audit   Recorder
	Alert   func(code, detail string)
	Log     *slog.Logger
	// Proposals are those the catalogue keeps (CatalogConfig.Proposals).
	Proposals *Proposals
	// Now is the clock the proofs are judged by. Nil: time.Now.
	Now func() time.Time
}

// Front serves the webmail's routes of the Go core.
type Front struct{ cfg FrontConfig }

// NewFront builds the webmail's routes.
func NewFront(cfg FrontConfig) (*Front, error) {
	if cfg.Tickets == nil || cfg.Judge == nil || cfg.Core == nil || cfg.IDs == nil || cfg.Audit == nil ||
		cfg.Alert == nil || cfg.Log == nil || cfg.Proposals == nil {
		return nil, errors.New("modules: Tickets, Judge, Core, IDs, Audit, Alert, Log and Proposals are required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Front{cfg: cfg}, nil
}

func (f *Front) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		p := tools.NewProblem(tools.CodeInvalidRequest, "")
		p.Status, p.Title = http.StatusMethodNotAllowed, http.StatusText(http.StatusMethodNotAllowed)
		Fail(w, p)
		return
	}
	switch r.URL.Path {
	case PathSessions:
		f.open(w, r)
	case PathSessionRefresh:
		f.refresh(w, r)
	case PathSessionEnd:
		var q sessionRequest
		if f.read(w, r, &q) && f.shaped(w, idShaped(q.Session)) {
			f.cfg.Tickets.EndSession(q.Session)
			answer(w, struct{}{})
		}
	case PathTickets:
		f.ticket(w, r)
	case PathModules:
		f.modules(w, r)
	case PathConsents:
		f.consent(w, r)
	case PathConsentWithdraw:
		f.withdraw(w, r)
	case PathProposals:
		f.proposals(w, r)
	case PathProposalTake:
		f.take(w, r)
	default:
		Fail(w, problem(tools.CodeNotFound))
	}
}

type tokenRequest struct {
	Token string `json:"token"`
}

type refreshRequest struct {
	Session string `json:"session"`
	Token   string `json:"token"`
}

type sessionRequest struct {
	Session string `json:"session"`
}

type ticketRequest struct {
	Session string  `json:"session"`
	Module  string  `json:"module"`
	Purpose Purpose `json:"purpose"`
	Item    string  `json:"item"` // the core's identifier of a message, as the webmail holds it; "": none
}

type ticketAnswer struct {
	Ticket  string    `json:"ticket"`
	Expires time.Time `json:"expires"`
	Item    string    `json:"item,omitempty"` // the item's identifier as the module reads it (msg_…)
}

type consentRequest struct {
	Session   string           `json:"session"`
	Module    string           `json:"module"`
	Scopes    []Scope          `json:"scopes"`
	Perimeter *perimeterFields `json:"perimeter"`
	ProvedAt  time.Time        `json:"provedAt"`
	TOTP      *bool            `json:"totp"`
}

type moduleRequest struct {
	Session string `json:"session"`
	Module  string `json:"module"`
}

// perimeterFields is a perimeter as the webmail writes it: the core's identifiers of folders and
// of a label, a date, a window in days.
type perimeterFields struct {
	Folders    []string `json:"folders,omitempty"`
	Exclude    []string `json:"exclude,omitempty"`
	Since      string   `json:"since,omitempty"` // YYYY-MM-DD
	WindowDays int      `json:"windowDays,omitempty"`
	TagID      string   `json:"tagId,omitempty"`
}

// maxWindowDays bounds a window: ten years.
const maxWindowDays = 3660

const day = 24 * time.Hour

func (p *perimeterFields) perimeter() (perimeter.Perimeter, bool) {
	if p == nil {
		return perimeter.Perimeter{}, true
	}
	if p.WindowDays < 0 || p.WindowDays > maxWindowDays {
		return perimeter.Perimeter{}, false
	}
	out := perimeter.Perimeter{Folders: p.Folders, Exclude: p.Exclude, Window: time.Duration(p.WindowDays) * day,
		TagID: p.TagID}
	if p.Since != "" {
		since, err := time.ParseInLocation("2006-01-02", p.Since, time.UTC)
		if err != nil {
			return perimeter.Perimeter{}, false
		}
		out.Since = since
	}
	return out, checkPerimeter(out) == nil
}

func fieldsOf(p perimeter.Perimeter) perimeterFields {
	out := perimeterFields{Folders: p.Folders, Exclude: p.Exclude, WindowDays: int(p.Window / day), TagID: p.TagID}
	if !p.Since.IsZero() {
		out.Since = p.Since.Format("2006-01-02")
	}
	return out
}

// open opens a session for the account a gateway token opens.
func (f *Front) open(w http.ResponseWriter, r *http.Request) {
	var q tokenRequest
	if !f.read(w, r, &q) || !f.shaped(w, tokenShaped(q.Token)) {
		return
	}
	id, address, ok := f.account(r.Context(), w, q.Token)
	if !ok {
		return
	}
	session, err := f.cfg.Tickets.OpenSession(id, address, q.Token)
	if err != nil {
		Fail(w, full())
		return
	}
	answer(w, struct {
		Session string `json:"session"`
	}{session})
}

// refresh keeps a new gateway token for a session, of the session's account alone.
func (f *Front) refresh(w http.ResponseWriter, r *http.Request) {
	var q refreshRequest
	if !f.read(w, r, &q) || !f.shaped(w, idShaped(q.Session) && tokenShaped(q.Token)) {
		return
	}
	account, _, _, err := f.cfg.Tickets.Session(q.Session)
	if err != nil {
		Fail(w, problem(tools.CodeUnauthenticated))
		return
	}
	id, _, ok := f.account(r.Context(), w, q.Token)
	if !ok {
		return
	}
	switch err := f.cfg.Tickets.RefreshSession(q.Session, id, q.Token); {
	case errors.Is(err, ErrOtherAccount):
		f.otherAccount(account, id)
		Fail(w, problem(tools.CodeUnauthenticated))
	case err != nil:
		Fail(w, problem(tools.CodeUnauthenticated))
	default:
		answer(w, struct{}{})
	}
}

// otherAccount says in an alert that a session's token opened another account.
func (f *Front) otherAccount(account, other string) {
	f.cfg.Alert(AlertSessionOtherAccount, fmt.Sprintf("a session of the gateway of the account %s was given a "+
		"token of the account %s: the session ended, with its tickets", account, other))
}

// ticket gives a ticket of a module, for the account of the session, with the scopes in force.
func (f *Front) ticket(w http.ResponseWriter, r *http.Request) {
	var q ticketRequest
	if !f.read(w, r, &q) || !f.shaped(w, idShaped(q.Session) && ValidName(q.Module) &&
		slices.Contains(Purposes, q.Purpose) && (q.Item == "" || itemShaped(q.Item))) {
		return
	}
	account, address, _, err := f.cfg.Tickets.Session(q.Session)
	if err != nil {
		Fail(w, problem(tools.CodeUnauthenticated))
		return
	}
	m, _, scopes, why := f.cfg.Judge.inForce(q.Module, account, address)
	if why != accepted {
		Fail(w, frontRefusal(why))
		return
	}
	if len(scopes) == 0 {
		Fail(w, problem(tools.CodeScopeNotGranted))
		return
	}
	ticket, expires, err := f.cfg.Tickets.Issue(q.Session, Mandate{Module: q.Module, UID: m.Record.UID, Scopes: scopes,
		Purpose: q.Purpose, Item: q.Item})
	switch {
	case errors.Is(err, ErrFull):
		Fail(w, full())
		return
	case err != nil:
		Fail(w, problem(tools.CodeUnauthenticated))
		return
	}
	a := ticketAnswer{Ticket: ticket, Expires: expires.UTC()}
	if q.Item != "" {
		a.Item = f.cfg.IDs.Seal(opaque.Message, account, q.Item)
	}
	answer(w, a)
}

// moduleView is a module as the webmail shows it in its user's settings, to consent to it.
type moduleView struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	Version      string       `json:"version"`
	Publisher    string       `json:"publisher"`
	Availability Availability `json:"availability"` // "!", "+" or "-"
	Scopes       []scopeView  `json:"scopes"`
	Models       []string     `json:"models"`
	Data         Data         `json:"data"`
	UI           []Slot       `json:"ui"`
	Consent      *consentView `json:"consent"` // null: none
}

// scopeView is one scope of a module's manifest: required or optional, approved by the
// administrator, consented to by the user.
type scopeView struct {
	Scope     Scope `json:"scope"`
	Required  bool  `json:"required"`
	Approved  bool  `json:"approved"`
	Consented bool  `json:"consented"`
}

type consentView struct {
	At        time.Time       `json:"at"`
	Scopes    []Scope         `json:"scopes"`
	Perimeter perimeterFields `json:"perimeter"`
}

// modules lists the modules offered to the account of the session, active, with their consents.
func (f *Front) modules(w http.ResponseWriter, r *http.Request) {
	var q sessionRequest
	if !f.read(w, r, &q) || !f.shaped(w, idShaped(q.Session)) {
		return
	}
	account, address, _, err := f.cfg.Tickets.Session(q.Session)
	if err != nil {
		Fail(w, problem(tools.CodeUnauthenticated))
		return
	}
	state := f.cfg.Judge.State
	off, err := state.Off()
	if err != nil {
		f.unreadable(w, err)
		return
	}
	views := []moduleView{}
	if off {
		answer(w, struct {
			Off     bool         `json:"off"`
			Modules []moduleView `json:"modules"`
		}{true, views})
		return
	}
	offered, err := state.Offered(address)
	if err != nil {
		f.unreadable(w, err)
		return
	}
	consents, err := state.Consents(account)
	if err != nil {
		f.unreadable(w, err)
		return
	}
	for _, id := range sortedKeys(offered) {
		m, err := f.cfg.Judge.Registry.Current(id)
		if err != nil {
			f.unreadable(w, err)
			return
		}
		if m == nil {
			continue
		}
		v := moduleView{ID: id, Name: m.Manifest.Name, Version: m.Manifest.Version, Publisher: m.Manifest.Publisher,
			Availability: offered[id], Models: slices.Clone(m.Manifest.Models), Data: m.Manifest.Data,
			UI: slices.Clone(m.Manifest.UI)}
		c, consented := consents.Modules[id]
		for _, s := range m.Manifest.Scopes() {
			v.Scopes = append(v.Scopes, scopeView{Scope: s, Required: slices.Contains(m.Manifest.Required, s),
				Approved: slices.Contains(m.Record.Approved, s), Consented: consented && slices.Contains(c.Scopes, s)})
		}
		if consented {
			v.Consent = &consentView{At: c.At.UTC(), Scopes: slices.Clone(c.Scopes), Perimeter: fieldsOf(c.Perimeter)}
		}
		views = append(views, v)
	}
	answer(w, struct {
		Off     bool         `json:"off"`
		Modules []moduleView `json:"modules"`
	}{false, views})
}

// consent writes the user's consent to a module, by the rule of a fresh proof.
func (f *Front) consent(w http.ResponseWriter, r *http.Request) {
	var q consentRequest
	if !f.read(w, r, &q) {
		return
	}
	p, ok := q.Perimeter.perimeter()
	if !f.shaped(w, ok && idShaped(q.Session) && ValidName(q.Module) && q.TOTP != nil && !q.ProvedAt.IsZero() &&
		setOf("scopes", q.Scopes, knownScopes, true) == nil) {
		return
	}
	account, address, token, err := f.cfg.Tickets.Session(q.Session)
	if err != nil {
		Fail(w, problem(tools.CodeUnauthenticated))
		return
	}
	// The token is alive and of the session's account: the proof the webmail tells of is its.
	id, _, ok := f.account(r.Context(), w, token)
	if !ok {
		return
	}
	if id != account {
		f.cfg.Tickets.EndSession(q.Session)
		f.otherAccount(account, id)
		Fail(w, problem(tools.CodeUnauthenticated))
		return
	}
	now := f.cfg.Now()
	if now.Sub(q.ProvedAt) > proofAge || q.ProvedAt.Sub(now) > proofAhead {
		Fail(w, problem(tools.CodeProofRequired))
		return
	}
	rules, err := f.cfg.Judge.State.Domain(domainOf(address))
	if err != nil {
		f.unreadable(w, err)
		return
	}
	if rules.RequireSecondFactor && !*q.TOTP {
		Fail(w, problem(tools.CodeSecondFactorRequired))
		return
	}
	m, a, why := f.cfg.Judge.offer(q.Module, address)
	if why == accepted && !a.Usable() {
		why = offeredOff
	}
	if why != accepted {
		Fail(w, frontRefusal(why))
		return
	}
	granted := m.Granted()
	for _, s := range q.Scopes {
		if !slices.Contains(granted, s) {
			Fail(w, problem(tools.CodeScopeNotGranted))
			return
		}
	}
	scopes := intersect(granted, q.Scopes) // in the manifest's order
	detail := "scopes: " + joinScopes(scopes) + "; " + describe(p) + "; proof: " + proofOf(*q.TOTP)
	line := audit.Event{ID: audit.NewID(), Channel: audit.ChannelWebmail, Action: audit.ActionModuleConsent,
		Account: &audit.Account{ID: account, Address: address}, Target: &audit.Target{Type: "module", Name: q.Module}}
	intention := line
	intention.Phase, intention.Detail = audit.PhaseIntention, detail
	if err := f.cfg.Audit.Record(intention); err != nil {
		f.cfg.Log.Error("modules: a consent's intention not written to the audit log: nothing written", "error",
			err.Error())
		Fail(w, problem(tools.CodeUnavailable))
		return
	}
	result := line
	result.Phase = audit.PhaseResult
	replaced, err := f.cfg.Judge.State.PutConsent(account, q.Module, Consent{Scopes: scopes, Perimeter: p,
		At: now.UTC(), ProvedAt: q.ProvedAt.UTC(), TOTP: *q.TOTP})
	if err != nil {
		f.cfg.Log.Error("modules: a consent not written", "error", err.Error())
		result.Result, result.Code = audit.ResultError, tools.CodeUnavailable
		f.record(result)
		Fail(w, problem(tools.CodeUnavailable))
		return
	}
	result.Result, result.Detail = audit.ResultOK, detail
	if replaced {
		n := f.cfg.Tickets.Withdraw(account, q.Module)
		dropped := f.cfg.Proposals.Drop(account, q.Module)
		result.Detail += fmt.Sprintf("; in place of the former consent, %d tickets ended, %d proposals dropped", n,
			dropped)
	}
	f.record(result)
	answer(w, struct {
		Scopes []Scope `json:"scopes"`
	}{scopes})
}

// withdraw removes the user's consent to a module, kills its tickets, and ends their calls.
func (f *Front) withdraw(w http.ResponseWriter, r *http.Request) {
	var q moduleRequest
	if !f.read(w, r, &q) || !f.shaped(w, idShaped(q.Session) && ValidName(q.Module)) {
		return
	}
	account, address, _, err := f.cfg.Tickets.Session(q.Session)
	if err != nil {
		Fail(w, problem(tools.CodeUnauthenticated))
		return
	}
	// It closes: the tickets and the proposals die first, whatever the files say.
	n := f.cfg.Tickets.Withdraw(account, q.Module)
	np := f.cfg.Proposals.Drop(account, q.Module)
	dropped, err := f.cfg.Judge.State.DropConsent(account, q.Module)
	line := audit.Event{Channel: audit.ChannelWebmail, Action: audit.ActionModuleWithdraw,
		Account: &audit.Account{ID: account, Address: address}, Target: &audit.Target{Type: "module", Name: q.Module},
		Result: audit.ResultOK, Detail: fmt.Sprintf("%d tickets ended, %d proposals dropped", n, np)}
	switch {
	case err != nil:
		f.cfg.Log.Error("modules: a consent not withdrawn", "error", err.Error())
		line.Result, line.Code = audit.ResultError, tools.CodeUnavailable
		f.record(line)
		Fail(w, problem(tools.CodeUnavailable))
		return
	case dropped:
		f.record(line)
	}
	answer(w, struct {
		Withdrawn bool `json:"withdrawn"`
	}{dropped})
}

// account asks the core which account a gateway token opens. It answers the refusal itself.
func (f *Front) account(ctx context.Context, w http.ResponseWriter, token string) (id, address string, ok bool) {
	ctx, cancel := context.WithTimeout(ctx, accountTime)
	defer cancel()
	id, address, err := f.cfg.Core.Account(ctx, token)
	switch {
	case errors.Is(err, core.ErrSession), errors.Is(err, core.ErrWrongAccount):
		Fail(w, problem(tools.CodeUnauthenticated))
		return "", "", false
	case err != nil:
		f.cfg.Log.Warn("modules: the core did not name a token's account", "error",
			strings.ReplaceAll(err.Error(), token, "[token]"))
		Fail(w, problem(tools.CodeUnavailable))
		return "", "", false
	}
	address, err = grant.NormalizeAddress(address)
	if err != nil || id == "" {
		f.cfg.Log.Warn("modules: the core named no account for a token")
		Fail(w, problem(tools.CodeUnavailable))
		return "", "", false
	}
	return id, address, true
}

// read reads the request strictly into q. It answers the refusal itself.
func (f *Front) read(w http.ResponseWriter, r *http.Request, q any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxFrontBody))
	d.DisallowUnknownFields()
	if err := d.Decode(q); err != nil {
		Fail(w, problem(tools.CodeInvalidRequest))
		return false
	}
	if _, err := d.Token(); err != io.EOF {
		Fail(w, problem(tools.CodeInvalidRequest))
		return false
	}
	return true
}

// shaped answers invalid_request when ok is false.
func (f *Front) shaped(w http.ResponseWriter, ok bool) bool {
	if !ok {
		Fail(w, problem(tools.CodeInvalidRequest))
	}
	return ok
}

// unreadable refuses a request when the state cannot be read, and says it in the process log.
func (f *Front) unreadable(w http.ResponseWriter, err error) {
	f.cfg.Judge.unreadable(err)
	Fail(w, problem(tools.CodeUnavailable))
}

// record writes a line that follows an act; one that cannot be written is said in the process log.
func (f *Front) record(e audit.Event) {
	if err := f.cfg.Audit.Record(e); err != nil {
		f.cfg.Log.Error("modules: a line not written to the audit log", "action", e.Action, "error", err.Error())
	}
}

// frontRefusal is a refusal as the webmail reads it: a module it may not have is not found.
func frontRefusal(why refusal) *tools.Problem {
	switch why {
	case inactive, notOffered, offeredOff:
		return problem(tools.CodeNotFound)
	case noConsent:
		return problem(tools.CodeConsentRequired)
	}
	return problem(tools.CodeUnavailable)
}

// problem is a refusal without text: the webmail translates its code.
func problem(code string) *tools.Problem { return tools.NewProblem(code, "") }

func full() *tools.Problem {
	p := problem(tools.CodeRateLimited)
	p.RetryAfter = fullRetry
	return p
}

func answer(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(v)
}

// idShaped says whether s may be a session's identifier: as a ticket, drawn on 256 bits.
func idShaped(s string) bool { return s != "" && len(s) <= maxTicket && urlSafe(s) }

// tokenShaped says whether s may be a gateway token: visible ASCII, bounded.
func tokenShaped(s string) bool {
	if s == "" || len(s) > maxToken {
		return false
	}
	for _, c := range []byte(s) {
		if c <= ' ' || c > '~' {
			return false
		}
	}
	return true
}

// itemShaped says whether s may be a JMAP identifier: 1 to 255 of letters, digits, - and _.
func itemShaped(s string) bool { return s != "" && len(s) <= maxItem && urlSafe(s) }

func urlSafe(s string) bool {
	for _, c := range []byte(s) {
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func joinScopes(scopes []Scope) string {
	s := make([]string, len(scopes))
	for i, sc := range scopes {
		s[i] = string(sc)
	}
	return strings.Join(s, ", ")
}

// describe is a perimeter as the audit log writes it: how many folders, never their identifiers.
func describe(p perimeter.Perimeter) string {
	if len(p.Folders) == 0 && len(p.Exclude) == 0 && p.Since.IsZero() && p.Window == 0 && p.TagID == "" {
		return "perimeter: the default"
	}
	parts := []string{}
	if len(p.Folders) > 0 {
		parts = append(parts, fmt.Sprintf("%d folders kept", len(p.Folders)))
	}
	if len(p.Exclude) > 0 {
		parts = append(parts, fmt.Sprintf("%d folders left out", len(p.Exclude)))
	}
	if !p.Since.IsZero() {
		parts = append(parts, "since "+p.Since.Format("2006-01-02"))
	}
	if p.Window > 0 {
		parts = append(parts, fmt.Sprintf("the last %d days", int(p.Window/day)))
	}
	if p.TagID != "" {
		parts = append(parts, "one label")
	}
	return "perimeter: " + strings.Join(parts, ", ")
}

func proofOf(totp bool) string {
	if totp {
		return "password and second factor"
	}
	return "password"
}
