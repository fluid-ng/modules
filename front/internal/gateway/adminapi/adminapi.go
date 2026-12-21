// SPDX-License-Identifier: AGPL-3.0-or-later

// Package adminapi is the gateway's administration socket: the console asks there for the gestures of the administrator (open
// or close a domain or an account, change a domain's policy, revoke grants' files, list), which internal/gateway/admin does
// for the command line too. One POST per gesture, a JSON body read strictly, and the Zimbra token of an administrator, global or
// delegated, in X-Admin-Token, proved before a byte of the body is decoded. Every gesture writes its lines to the gateway's audit log
// as the command line does: the intention before an act that opens, and no act when it cannot be written; the lines of the
// result, and of each grant revoked, after.
//
// The token is never logged, never put in an audit line or an error, never kept: it lives for the time of one request, and the
// header is removed once it is proved.
package adminapi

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

	"github.com/fluid-ng/modules/front/internal/gateway/admin"
	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/wire"
)

// The wire types live in internal/gateway/wire, which the console imports without the gateway behind it; these names stay here
// for the handler and the gateway's own code.
const TokenHeader = wire.TokenHeader

type (
	Failure      = wire.Failure
	WireGrant    = wire.WireGrant
	WireDoor     = wire.WireDoor
	WireDomain   = wire.WireDomain
	WireAccount  = wire.WireAccount
	ListAnswer   = wire.ListAnswer
	DoorBody     = wire.DoorBody
	WireNote     = wire.WireNote
	WireRevoked  = wire.WireRevoked
	DoorAnswer   = wire.DoorAnswer
	RevokeBody   = wire.RevokeBody
	RevokeAnswer = wire.RevokeAnswer
)

// The bounds of a request. Variables for the tests only.
var (
	MaxBody     int64 = 16 << 10
	MaxToken          = 4096
	VerifyTime        = 20 * time.Second
	GestureTime       = 2 * time.Minute
)

// Identity is the administrator the token proved.
type Identity struct {
	ID, Name  string
	Delegated bool // a delegated administrator: judged object by object (Scope), never as a global one
}

// ErrNotAdmin is what a Verifier answers when the token is neither a global nor a delegated administrator's administration token: a refusal. Any
// other error is a failure to prove (the administration port does not answer, its certificate, a wrong admin_soap): the socket says
// 503, and the supervision sees a failure, not a run of refused tokens.
var ErrNotAdmin = errors.New("adminapi: the token is not a global administrator's")

// Verifier proves that the token is an administrator's administration token, and says whose and of which kind.
type Verifier func(ctx context.Context, token string) (Identity, error)

// Config is what the handler needs.
type Config struct {
	Store  *grant.Store
	Verify Verifier
	// Lookup reads an account in the core by an address or an identifier, with the administrator's token, for the time of the
	// request: the service runs no program, so it asks the administration port. The command line has its own (zmprov).
	Lookup func(ctx context.Context, token, key string) (admin.Account, error)
	Audit  *audit.Log
	Log    *slog.Logger
	// Alert is told what the supervision must see: a refused token. Nil: nothing.
	Alert func(code, detail string)
	// Scope reads, with the administrator's token, the rights a delegated administrator holds on one domain or one account. Nil: a
	// delegated administrator is refused, as before.
	Scope Scope
	// Secret says the grants made from now on hold an MCP secret (the list says so to the console).
	Secret bool
}

// Handler is the administration socket's handler.
func Handler(c Config) http.Handler {
	h := &handler{c}
	mux := http.NewServeMux()
	for path, f := range map[string]func(*request) (any, *Failure){
		"/v1/list":        h.list,
		"/v1/door/open":   func(r *request) (any, *Failure) { return h.door(r, admin.VerbOpen) },
		"/v1/door/policy": func(r *request) (any, *Failure) { return h.door(r, admin.VerbPolicy) },
		"/v1/door/close":  func(r *request) (any, *Failure) { return h.door(r, admin.VerbClose) },
		"/v1/revoke":      h.revoke,
	} {
		mux.HandleFunc(path, h.serve(f))
	}
	// Health answers whether the socket is served, to anyone who reaches it: no token, nothing of the door.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	return mux
}

type handler struct{ Config }

// request is a gesture asked by a proved administrator, its body not yet read.
type request struct {
	w     http.ResponseWriter
	r     *http.Request
	who   Identity
	token string // the administrator's, for the time of the gesture: serve clears it when the gesture ends
	ctx   context.Context
	trail *recorder
	rc    *reach // a delegate's reach, read once for the request (delegate.go)
}

// finder is the Finder of the gestures: it reads the account with the administrator's token, in the context of the request.
func (h *handler) finder(q *request) admin.Finder {
	return func(key string) (admin.Account, error) {
		if h.Lookup == nil {
			return admin.Account{}, errors.New("no way to read an account")
		}
		return h.Lookup(q.ctx, q.token, key)
	}
}

func fail(status int, code, detail string) *Failure {
	return &Failure{Status: status, Code: code, Detail: detail}
}

// serve is the common path: the method, the token proved, then the body, then the gesture.
func (h *handler) serve(gesture func(*request) (any, *Failure)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			h.answer(w, nil, fail(http.StatusMethodNotAllowed, "method", "POST only"))
			return
		}
		token := r.Header.Get(TokenHeader)
		r.Header.Del(TokenHeader)
		if token == "" || len(token) > MaxToken {
			h.refuse(w, r, "no_token", "no administration token")
			return
		}
		vctx, cancel := context.WithTimeout(r.Context(), VerifyTime)
		who, err := h.Verify(vctx, token)
		cancel()
		switch {
		case errors.Is(err, ErrNotAdmin) || (err == nil && who.ID == ""):
			// What the server said is not repeated: it could hold anything of the token's life.
			h.refuse(w, r, "not_global_admin", "the token is not a global administrator's administration token")
			return
		case err != nil:
			// A failure to prove says nothing of the token: no text of the error, which could hold anything of it.
			if h.Alert != nil {
				h.Alert("admin_port_unreachable", "administration socket: the administrator's token could not be proved, the administration port does not answer as expected")
			}
			h.answer(w, nil, fail(http.StatusServiceUnavailable, "verify_unavailable", "the token could not be proved"))
			return
		}
		if who.Delegated && h.Scope == nil {
			h.refuse(w, r, "not_global_admin", "the token is not a global administrator's administration token")
			return
		}
		ctx, stop := context.WithTimeout(r.Context(), GestureTime)
		defer stop()
		q := &request{w: w, r: r, who: who, token: token, ctx: ctx, trail: &recorder{log: h.Audit, who: who}}
		out, f := gesture(q)
		q.token, token = "", ""
		h.answer(w, out, f)
	}
}

// refuse answers 401 the same way whatever refused, and tells the supervision.
func (h *handler) refuse(w http.ResponseWriter, r *http.Request, code, detail string) {
	if h.Alert != nil {
		h.Alert("admin_"+code, "administration socket: "+detail)
	}
	h.answer(w, nil, fail(http.StatusUnauthorized, code, detail))
}

func (h *handler) answer(w http.ResponseWriter, out any, f *Failure) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if f != nil {
		w.WriteHeader(f.Status)
		json.NewEncoder(w).Encode(map[string]any{"error": f})
		return
	}
	json.NewEncoder(w).Encode(out)
}

// decode reads the body strictly into v: a JSON object, no field unknown, nothing after it, 16 KiB at most.
func (q *request) decode(v any) *Failure {
	body := http.MaxBytesReader(q.w, q.r.Body, MaxBody)
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return fail(http.StatusRequestEntityTooLarge, "too_large", "the body is too long")
		}
		return fail(http.StatusBadRequest, "bad_request", "the body is not the JSON object of this gesture: "+err.Error())
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return fail(http.StatusBadRequest, "bad_request", "something follows the JSON object")
	}
	return nil
}

// --- the audit log ---

// recorder writes the lines of a gesture, naming the administrator the token proved.
type recorder struct {
	log *audit.Log
	who Identity
}

func (t *recorder) record(e audit.Event) error {
	e.Admin = &audit.Admin{ID: t.who.ID, Name: t.who.Name, Delegated: t.who.Delegated}
	return t.log.Record(e)
}

func (t *recorder) all(lines []audit.Event) error {
	var first error
	for _, e := range lines {
		if err := t.record(e); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func result(e audit.Event, err error) audit.Event {
	e.Result = audit.ResultOK
	if err != nil {
		e.Result = audit.ResultError
		if e.Detail != "" {
			e.Detail += ": "
		}
		e.Detail += err.Error()
	}
	return e
}

// --- list ---

func accounts(as []grant.Account) []WireAccount {
	out := []WireAccount{}
	for _, a := range as {
		out = append(out, WireAccount{ID: a.ID, Address: a.Address})
	}
	return out
}

func (h *handler) wireDoor(d grant.Door) WireDoor {
	w := WireDoor{Domains: []WireDomain{}, Closed: slices.Clone(d.Closed), Active: []WireAccount{}, Dropped: accounts(d.Dropped),
		Closure: accounts(d.ClosedByID)}
	if w.Closed == nil {
		w.Closed = []string{}
	}
	for _, dom := range d.Domains {
		w.Domains = append(w.Domains, WireDomain{Name: dom.Name, Shares: dom.Policy.Shares, MaxDays: dom.Policy.MaxDays})
	}
	for _, a := range d.Active {
		w.Active = append(w.Active, WireAccount{ID: a.ID, Address: a.Address, Grants: len(a.Grants)})
	}
	for _, e := range d.Unreadable {
		w.Bad = append(w.Bad, e.Error())
	}
	return w
}

// list answers the door and every grant, none of their secrets: the store keeps none to give.
func (h *handler) list(q *request) (any, *Failure) {
	var none struct{}
	if f := q.decode(&none); f != nil {
		return nil, f
	}
	ls := admin.List(h.Store)
	out := ListAnswer{Grants: []WireGrant{}, Credential: wire.CredentialAppPassword}
	if h.Secret {
		out.Credential = wire.CredentialMCP
	}
	if ls.DoorErr != nil {
		out.DoorErr = ls.DoorErr.Error()
	} else {
		d := h.wireDoor(*ls.Door)
		out.Door = &d
	}
	now := time.Now()
	for _, g := range ls.Grants {
		w := WireGrant{ID: g.ID, Account: g.Account, Address: g.Address, Name: g.Name, Shares: g.Shares, Created: g.Created,
			Expires: g.Expires, End: g.Expires, LastUsed: g.LastUsed, LastFrom: g.LastFrom, Dead: string(g.Dead),
			Credential: wire.CredentialAppPassword}
		if g.UsesSecret() {
			w.Credential = wire.CredentialMCP
		}
		for _, s := range g.Scopes {
			w.Scopes = append(w.Scopes, string(s))
		}
		if ls.Door != nil {
			if end := ls.Door.End(g); end.Before(w.End) {
				w.End = end
			}
		}
		w.Live = g.Dead == "" && now.Before(w.End) // alive until the bound the domain's ceiling gives, not its own end alone
		out.Grants = append(out.Grants, w)
	}
	for _, p := range ls.Problems {
		out.Problems = append(out.Problems, p.Error())
	}
	if ls.ListErr != nil {
		out.Partial = ls.ListErr.Error()
	}
	if q.who.Delegated {
		if f := h.narrow(q, &out); f != nil {
			return nil, f
		}
	}
	return out, nil
}

// --- door ---

var noteKinds = map[admin.NoteKind]string{
	admin.NoteOtherAddress: "other_address", admin.NotePolicy: "policy", admin.NoteNotClosed: "not_closed",
	admin.NoteNotRead: "not_read", admin.NoteMoved: "moved", admin.NoteStayClosed: "stay_closed",
	admin.NoteDeactivated: "deactivated", admin.NoteOpensOnActivation: "opens_on_activation",
}

func notes(ns []admin.Note) []WireNote {
	out := []WireNote{}
	for _, n := range ns {
		w := WireNote{Kind: noteKinds[n.Kind], Domain: n.Domain, Given: n.Given, Name: n.Name, ID: n.ID, List: n.List}
		if n.Kind == admin.NotePolicy {
			w.Before = &WireDomain{Name: n.Domain, Shares: n.Before.Shares, MaxDays: n.Before.MaxDays}
			w.After = &WireDomain{Name: n.Domain, Shares: n.After.Shares, MaxDays: n.After.MaxDays}
		}
		if n.Err != nil {
			w.Error = n.Err.Error()
		}
		out = append(out, w)
	}
	return out
}

func revoked(closures []grant.Closure) []WireRevoked {
	out := []WireRevoked{}
	for _, c := range closures {
		for _, g := range c.Revoked {
			out = append(out, WireRevoked{ID: g.ID, Account: g.Account, Address: g.Address, Name: g.Name, Why: string(c.Why), Credential: admin.CredentialKind(g)})
		}
	}
	return out
}

func policyDetail(p grant.Policy) string {
	shares := "no shares"
	if p.Shares {
		shares = "shares allowed"
	}
	return fmt.Sprintf("%s, %d days at most", shares, p.MaxDays)
}

func (h *handler) door(q *request, verb string) (any, *Failure) {
	var b DoorBody
	if f := q.decode(&b); f != nil {
		return nil, f
	}
	if (b.Domain == "") == (b.Account == "") {
		return nil, fail(http.StatusBadRequest, "bad_request", "one of domain and account, and one only")
	}
	if verb == admin.VerbPolicy && (b.Domain == "" || (b.Shares == nil && b.MaxDays == nil)) {
		return nil, fail(http.StatusBadRequest, "bad_request", "a policy change names a domain, and shares or max_days")
	}
	if verb != admin.VerbPolicy && (b.Shares != nil || b.MaxDays != nil) && !(verb == admin.VerbOpen && b.Domain != "") {
		return nil, fail(http.StatusBadRequest, "bad_request", "shares and max_days go with a domain to open, or a policy to change")
	}
	var target *audit.Target
	if b.Domain != "" {
		d, err := grant.NormalizeDomain(b.Domain)
		if err != nil {
			return nil, fail(http.StatusBadRequest, "bad_request", err.Error())
		}
		b.Domain, target = d, &audit.Target{Type: "domain", Name: d}
	} else {
		a, err := grant.NormalizeAddress(b.Account)
		if err != nil {
			return nil, fail(http.StatusBadRequest, "bad_request", err.Error())
		}
		b.Account, target = a, &audit.Target{Type: "account", Name: a}
	}
	var delegateFind admin.Finder
	if q.who.Delegated {
		var f *Failure
		if f, delegateFind = h.authorizeDoor(q, verb, b.Domain, b.Account); f != nil {
			h.refused(q, audit.ActionDoor, target, nil, f)
			return nil, f
		}
	}
	req := admin.DoorRequest{Verb: verb, Domain: b.Domain, Account: b.Account, Policy: grant.DefaultPolicy()}
	if b.Shares != nil {
		req.Policy.Shares = *b.Shares
	}
	if b.MaxDays != nil {
		req.Policy.MaxDays = *b.MaxDays
	}
	req.Change = func(p grant.Policy) grant.Policy {
		if b.Shares != nil {
			p.Shares = *b.Shares
		}
		if b.MaxDays != nil {
			p.MaxDays = *b.MaxDays
		}
		return p
	}
	before, _ := h.Store.DoorFor("")
	find := h.finder(q)
	if delegateFind != nil {
		find = delegateFind
	}
	detail := "closing"
	var intention *audit.Event
	switch {
	case verb == admin.VerbPolicy:
		var parts []string
		if b.Shares != nil {
			parts = append(parts, map[bool]string{true: "shares allowed", false: "no shares"}[*b.Shares])
		}
		if b.MaxDays != nil {
			parts = append(parts, fmt.Sprintf("%d days at most", *b.MaxDays))
		}
		detail = "policy: " + strings.Join(parts, ", ")
		intention = &audit.Event{Action: audit.ActionDoor, Target: target, Detail: detail}
	case verb == admin.VerbOpen:
		detail = "opening"
		if b.Domain != "" {
			detail += "; " + policyDetail(req.Policy)
		}
		intention = &audit.Event{Action: audit.ActionDoor, Target: target, Detail: detail}
	}
	var id string
	var started time.Time
	if intention != nil {
		intention.ID, intention.Phase = audit.NewID(), audit.PhaseIntention
		if err := q.trail.record(*intention); err != nil {
			h.Log.Error("admin: audit log", "error", err.Error())
			return nil, fail(http.StatusServiceUnavailable, "audit", "the audit log cannot be written; nothing is done")
		}
		id, started = intention.ID, time.Now()
	}
	oc, err := admin.Door(h.Store, req, find)
	r := audit.Event{Action: audit.ActionDoor, Target: target}
	if intention != nil {
		r.ID, r.Phase, r.DurationMS = id, audit.PhaseResult, time.Since(started).Milliseconds()
	} else {
		r.Detail = detail // a closure is one line, written once it is done
	}
	if err == nil {
		if r.Detail != "" {
			r.Detail += "; "
		}
		r.Detail += "door: " + doorEnglish(oc.Door) + admin.DroppedText(before)
	}
	lines := append([]audit.Event{result(r, err)}, admin.RevokedEvents(oc.Closures)...)
	lerr := q.trail.all(lines)
	if lerr != nil {
		h.Log.Error("admin: audit log", "error", lerr.Error())
	}
	if err != nil {
		f := doorFailure(err, oc)
		if q.who.Delegated {
			f = narrowFailure(f)
		}
		return nil, f
	}
	out := DoorAnswer{Early: notes(oc.Early), Late: notes(oc.Late), Revoked: revoked(oc.Closures), AuditErr: lerr != nil}
	if oc.DoorRead {
		d := h.wireDoor(oc.Door)
		out.Door = &d
	}
	if oc.Unread != nil {
		out.Unread = oc.Unread.Error()
	}
	if q.who.Delegated {
		if f := h.narrowDoorAnswer(q, &out); f != nil {
			return nil, f
		}
	}
	return out, nil
}

// doorFailure says a gesture's error to the console, with the closures it had made before it.
func doorFailure(err error, oc admin.DoorOutcome) *Failure {
	f := fail(http.StatusInternalServerError, "error", err.Error())
	f.Fields = map[string]any{"revoked": revoked(oc.Closures), "early": notes(oc.Early)}
	var (
		notOpen  *admin.NotOpenError
		already  *admin.AlreadyOpenError
		notRead  *admin.NotReadError
		tooLarge *admin.TooLargeError
	)
	switch {
	case errors.As(err, &notOpen):
		f.Status, f.Code = http.StatusConflict, "not_open"
	case errors.As(err, &already):
		f.Status, f.Code = http.StatusConflict, "already_open"
		if already.Current != nil {
			f.Fields["current"] = WireDomain{Name: already.Domain, Shares: already.Current.Shares, MaxDays: already.Current.MaxDays}
		}
	case errors.As(err, &notRead):
		// The cause is in the audit log, not in the answer: open and close say the same.
		f.Status, f.Code, f.Detail = http.StatusUnprocessableEntity, "account_not_read", "the account was not read"
	case errors.As(err, &tooLarge):
		f.Status, f.Code = http.StatusConflict, "door_too_large"
	case errors.Is(err, grant.ErrInvalid):
		f.Status, f.Code = http.StatusBadRequest, "bad_request"
	}
	return f
}

// doorEnglish is the door as the audit log of a gesture says it: the domains and their policy, the accounts closed.
func doorEnglish(d grant.Door) string {
	var parts []string
	for _, dom := range d.Domains {
		parts = append(parts, dom.Name+" ("+policyDetail(dom.Policy)+")")
	}
	text := "open: " + strings.Join(parts, ", ")
	if len(parts) == 0 {
		text = "no domain open"
	}
	if n := len(d.Closed) + len(d.ClosedByID); n > 0 {
		text += fmt.Sprintf("; %d account(s) closed one by one", n)
	}
	return text
}

// --- revoke ---

// revoke removes grants' files by their identifier, or one account's, or one account's grant of a name. Every grant of the
// system is the command line's alone. The application passwords stay in the accounts: the gateway holds no right over
// them here; the answer says which.
func (h *handler) revoke(q *request) (any, *Failure) {
	var b RevokeBody
	if f := q.decode(&b); f != nil {
		return nil, f
	}
	if (b.ID == "") == (b.Account == "") {
		return nil, fail(http.StatusBadRequest, "bad_request", "one of id and account, and one only")
	}
	if b.Name != "" && b.Account == "" {
		return nil, fail(http.StatusBadRequest, "bad_request", "name goes with account")
	}
	if b.ID != "" && !grant.ValidID(b.ID) {
		return nil, fail(http.StatusBadRequest, "bad_request", "id is a grant's identifier, 32 lowercase hexadecimal digits")
	}
	if b.Credential != "" && (b.Account == "" || b.Credential != wire.CredentialMCP && b.Credential != wire.CredentialAppPassword) {
		return nil, fail(http.StatusBadRequest, "bad_request", "credential goes with account, and is mcp or app_password")
	}
	if q.who.Delegated {
		if f := h.authorizeRevoke(q, b); f != nil {
			h.refused(q, audit.ActionRevoke, nil, &b, f)
			return nil, f
		}
	}
	o, err := admin.Revoke(h.Store, admin.RevokeRequest{ID: b.ID, Account: b.Account, Name: b.Name, Credential: b.Credential}, h.finder(q))
	var lines []audit.Event
	for _, g := range o.Revoked {
		lines = append(lines, audit.Event{Action: audit.ActionRevoke, Account: &audit.Account{ID: g.Account, Address: g.Address},
			Grant: &audit.Grant{ID: g.ID, Name: g.Name}, Result: audit.ResultOK,
			Detail: "file removed; the credential \"" + g.AppPasswordName() + "\" (" + admin.CredentialKind(g) + ") stays in the account"})
	}
	if o.Unreadable != nil {
		lines = append(lines, audit.Event{Action: audit.ActionRevoke, Grant: &audit.Grant{ID: b.ID}, Result: audit.ResultOK,
			Detail: "unreadable file removed (" + o.Unreadable.Error() + "); its application password, if it has one, stays in the account"})
	}
	if len(lines) == 0 || err != nil {
		r := audit.Event{Action: audit.ActionRevoke, Detail: "no grant removed"}
		switch {
		case b.ID != "":
			r.Grant = &audit.Grant{ID: b.ID}
		default:
			addr := o.Address
			if addr == "" {
				addr, _ = grant.NormalizeAddress(b.Account) // not read in the core: the address as the gesture normalizes it
			}
			r.Account = &audit.Account{Address: addr}
			if b.Name != "" {
				r.Grant = &audit.Grant{Name: b.Name}
			}
		}
		if err != nil {
			r.Detail = "revocation stopped"
		}
		lines = append(lines, result(r, err))
	}
	lerr := q.trail.all(lines)
	if lerr != nil {
		h.Log.Error("admin: audit log", "error", lerr.Error())
	}
	if err != nil {
		f := fail(http.StatusInternalServerError, "error", err.Error())
		f.Fields = map[string]any{"revoked": revoked([]grant.Closure{{Revoked: o.Revoked}})}
		var none *admin.NoGrantError
		var unread *admin.AccountNotReadError
		switch {
		case errors.As(err, &none):
			f.Status, f.Code = http.StatusNotFound, "no_grant"
		case errors.As(err, &unread):
			f.Status, f.Code, f.Detail = http.StatusUnprocessableEntity, "account_not_read", "the account was not read"
		case errors.Is(err, grant.ErrInvalid):
			f.Status, f.Code = http.StatusBadRequest, "bad_request"
		}
		if q.who.Delegated {
			if f = narrowFailure(f); f.Code == "no_grant" {
				f = unknown()
			}
		}
		return nil, f
	}
	out := RevokeAnswer{Revoked: revoked([]grant.Closure{{Revoked: o.Revoked}}), AuditErr: lerr != nil}
	if o.Unreadable != nil {
		out.Unreadable = o.Unreadable.Error()
	}
	for _, p := range o.Problems {
		out.Left = append(out.Left, p.Error())
	}
	if q.who.Delegated {
		out.Unreadable, out.Left = "", nil
	}
	return out, nil
}
