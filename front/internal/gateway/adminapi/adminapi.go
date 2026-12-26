// SPDX-License-Identifier: AGPL-3.0-or-later

// Package adminapi is the gateway's administration socket: the console asks there for the gestures of the administrator (open
// or close a domain or an account, change a domain's policy, revoke grants' files, list), which internal/gateway/admin does
// for the command line too. One POST per gesture, a JSON body read strictly, and a signed order of the console in X-Admin-Order,
// proved before a byte of the body is decoded (internal/gateway/order): the console judged the administrator's rights, and the
// order says which gesture, for which body, for a few seconds, once. The gateway holds no credential of Zimbra's administration
// port, and refuses a request that carries the administrator's token. Every gesture writes its lines to the gateway's audit log
// as the command line does: the intention before an act that opens, and no act when it cannot be written; the lines of the
// result, and of each grant revoked, after. Each line names the order it was done on.
//
// The accounts a gesture reads are in its body, in a directory the console read for it: the gateway reads none.
package adminapi

import (
	"bytes"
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
	"github.com/fluid-ng/modules/front/internal/gateway/order"
	"github.com/fluid-ng/modules/front/internal/gateway/wire"
)

// The wire types live in internal/gateway/wire, which the console imports without the gateway behind it; these names stay here
// for the handler and the gateway's own code.
const (
	TokenHeader = wire.TokenHeader
	OrderHeader = wire.OrderHeader
)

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
	MaxBody     int64 = wire.MaxRequest // the directory of a closure is in it
	GestureTime       = 2 * time.Minute
)

// Identity is the administrator the order names: the console proved it, the gateway writes it down.
type Identity struct {
	ID, Name  string
	Delegated bool // a delegated administrator: the console judged it object by object
}

// Config is what the handler needs.
type Config struct {
	Store *grant.Store
	// Orders proves the orders. One for the life of the service: its identifiers and its start are what refuse a replay.
	Orders *order.Verifier
	// Ready says whether the service holds a key to prove orders with: not yet, the socket answers 503. Nil: always.
	Ready func() error
	Audit *audit.Log
	Log   *slog.Logger
	// Alert is told what the supervision must see: a refused order. Nil: nothing.
	Alert func(code, detail string)
	// Secret says the grants made from now on hold an MCP secret (the list says so to the console).
	Secret bool
}

// Handler is the administration socket's handler.
func Handler(c Config) http.Handler {
	h := &handler{c}
	mux := http.NewServeMux()
	for path, g := range map[string]struct {
		act string
		f   func(*request) (any, *Failure)
	}{
		"/v1/list":        {"list", h.list},
		"/v1/door/open":   {"door.open", func(r *request) (any, *Failure) { return h.door(r, admin.VerbOpen) }},
		"/v1/door/policy": {"door.policy", func(r *request) (any, *Failure) { return h.door(r, admin.VerbPolicy) }},
		"/v1/door/close":  {"door.close", func(r *request) (any, *Failure) { return h.door(r, admin.VerbClose) }},
		"/v1/door/moved":  {"door.moved", h.moved},
		"/v1/revoke":      {"revoke", h.revoke},
	} {
		mux.HandleFunc(path, h.serve(g.act, g.f))
	}
	// Health answers whether the socket is served, to anyone who reaches it: no token, nothing of the door.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	return mux
}

type handler struct{ Config }

// request is a gesture the console ordered, its body read and proved.
type request struct {
	w     http.ResponseWriter
	r     *http.Request
	who   Identity
	order order.Claims
	body  []byte
	ctx   context.Context
	trail *recorder
}

// finder is the Finder of the gestures: it answers from the directory the console joined to the body, and from nothing else. A key
// that is not in it is an account that was not read.
func (h *handler) finder(dir map[string]wire.DirEntry) admin.Finder {
	return func(key string) (admin.Account, error) {
		e, ok := dir[key]
		if !ok || e.ID == "" || e.Name == "" {
			return admin.Account{}, errors.New("the account " + key + " is not in the directory of the request")
		}
		return admin.Account{ID: e.ID, Name: e.Name}, nil
	}
}

func fail(status int, code, detail string) *Failure {
	return &Failure{Status: status, Code: code, Detail: detail}
}

// serve is the common path: the method, no token, the order proved against the body, then the body decoded, then the gesture.
func (h *handler) serve(act string, gesture func(*request) (any, *Failure)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			h.answer(w, nil, fail(http.StatusMethodNotAllowed, "method", "POST only"))
			return
		}
		// The administrator's token is not this socket's way in, and is not read: a console that still sends it is told.
		if len(r.Header.Values(TokenHeader)) > 0 {
			h.refuse(w, "token_refused", "the administrator's token is not accepted here: an order of the console is")
			return
		}
		if h.Ready != nil {
			if err := h.Ready(); err != nil {
				if h.Alert != nil {
					h.Alert("admin_no_key", "administration socket: no key of the console to prove its orders with")
				}
				h.Log.Warn("admin: no key of the console", "error", err.Error())
				h.answer(w, nil, fail(http.StatusServiceUnavailable, "no_key", "the socket holds no key of the console yet"))
				return
			}
		}
		compact := r.Header.Get(OrderHeader)
		if compact == "" {
			h.refuse(w, "no_order", "no order of the console")
			return
		}
		body, f := readBody(w, r)
		if f != nil {
			h.answer(w, nil, f)
			return
		}
		c, err := h.Orders.Verify(compact, act, body)
		switch {
		case errors.Is(err, order.ErrBusy):
			h.answer(w, nil, fail(http.StatusServiceUnavailable, "busy", "too many orders at once"))
			return
		case err != nil:
			// The reason is for the service's log: the answer is the same whatever refused.
			h.Log.Warn("admin: order refused", "gesture", act, "reason", err.Error())
			h.refuse(w, "order_refused", "the order is not valid for this request")
			return
		}
		ctx, stop := context.WithTimeout(r.Context(), GestureTime)
		defer stop()
		who := Identity{ID: c.Adm.ID, Name: c.Adm.Name, Delegated: c.Adm.Delegated}
		q := &request{w: w, r: r, who: who, order: c, body: body, ctx: ctx, trail: &recorder{log: h.Audit, who: who, order: c}}
		out, f := gesture(q)
		h.answer(w, out, f)
	}
}

// readBody reads the request's body, whole, up to MaxBody: the order is proved against its bytes.
func readBody(w http.ResponseWriter, r *http.Request) ([]byte, *Failure) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBody))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, fail(http.StatusRequestEntityTooLarge, "too_large", "the body is too long")
		}
		return nil, fail(http.StatusBadRequest, "bad_request", "the body could not be read")
	}
	return b, nil
}

// refuse answers 401 the same way whatever refused, and tells the supervision.
func (h *handler) refuse(w http.ResponseWriter, code, detail string) {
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

// decode reads the body strictly into v: a JSON object, no field unknown, nothing after it (the order bound its bytes).
func (q *request) decode(v any) *Failure {
	dec := json.NewDecoder(bytes.NewReader(q.body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fail(http.StatusBadRequest, "bad_request", "the body is not the JSON object of this gesture: "+err.Error())
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return fail(http.StatusBadRequest, "bad_request", "something follows the JSON object")
	}
	return nil
}

// directory checks the accounts the console joined are within what a request may carry.
func directory(dir map[string]wire.DirEntry) *Failure {
	if len(dir) > wire.MaxDirectory {
		return fail(http.StatusRequestEntityTooLarge, "too_large", "the directory of the request is too long")
	}
	return nil
}

// --- the audit log ---

// recorder writes the lines of a gesture, naming the administrator the order says, and the order.
type recorder struct {
	log   *audit.Log
	who   Identity
	order order.Claims
}

func (t *recorder) record(e audit.Event) error {
	e.Admin = &audit.Admin{ID: t.who.ID, Name: t.who.Name, Delegated: t.who.Delegated, Order: t.order.JTI, Key: t.order.KID}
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
	if f := directory(b.Directory); f != nil {
		return nil, f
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
	find := h.finder(b.Directory)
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
		return nil, doorFailure(err, oc)
	}
	out := DoorAnswer{Early: notes(oc.Early), Late: notes(oc.Late), Revoked: revoked(oc.Closures), AuditErr: lerr != nil}
	if oc.DoorRead {
		d := h.wireDoor(oc.Door)
		out.Door = &d
	}
	if oc.Unread != nil {
		out.Unread = oc.Unread.Error()
		out.Remaining = remaining(oc.Unread)
	}
	return out, nil
}

// remaining is the number of accounts a closure could not read again, when that is what its error says.
func remaining(err error) int {
	var u *admin.UnreadAccountsError
	if errors.As(err, &u) {
		return u.N
	}
	return 0
}

// moved takes again, for a domain that is closed, the accounts renamed into it: those the door judged by an address of another domain
// and the directory of the request says are now in it lose their grants and their activation, as the closure of the domain does for
// its own. The console sends it after the closure, in as many orders as its readings need: a closure is never held back by them. A
// domain that is open is refused: nothing is closed by this gesture.
func (h *handler) moved(q *request) (any, *Failure) {
	var b DoorBody
	if f := q.decode(&b); f != nil {
		return nil, f
	}
	if b.Domain == "" || b.Account != "" || b.Shares != nil || b.MaxDays != nil {
		return nil, fail(http.StatusBadRequest, "bad_request", "a domain, and nothing else but the directory")
	}
	if f := directory(b.Directory); f != nil {
		return nil, f
	}
	d, err := grant.NormalizeDomain(b.Domain)
	if err != nil {
		return nil, fail(http.StatusBadRequest, "bad_request", err.Error())
	}
	door, err := h.Store.Door()
	if err != nil {
		return nil, fail(http.StatusServiceUnavailable, "door_unreadable", "the door cannot be read; nothing is done")
	}
	if _, open := door.Policy(d); open {
		return nil, fail(http.StatusConflict, "already_open", "the domain is open: it is closed first")
	}
	closures, ns, unread := admin.CloseMoved(h.Store, d, h.finder(b.Directory))
	r := audit.Event{Action: audit.ActionDoor, Target: &audit.Target{Type: "domain", Name: d}, Detail: "accounts renamed into the closed domain"}
	lines := append([]audit.Event{result(r, unread)}, admin.RevokedEvents(closures)...)
	lerr := q.trail.all(lines)
	if lerr != nil {
		h.Log.Error("admin: audit log", "error", lerr.Error())
	}
	out := DoorAnswer{Early: notes(ns), Late: []WireNote{}, Revoked: revoked(closures), AuditErr: lerr != nil}
	if cur, err := h.Store.Door(); err == nil {
		w := h.wireDoor(cur)
		out.Door = &w
	}
	if unread != nil {
		out.Unread = unread.Error()
		out.Remaining = remaining(unread)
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
	if f := directory(b.Directory); f != nil {
		return nil, f
	}
	o, err := admin.Revoke(h.Store, admin.RevokeRequest{ID: b.ID, Account: b.Account, Name: b.Name, Credential: b.Credential}, h.finder(b.Directory))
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
		return nil, f
	}
	out := RevokeAnswer{Revoked: revoked([]grant.Closure{{Revoked: o.Revoked}}), AuditErr: lerr != nil}
	if o.Unreadable != nil {
		out.Unreadable = o.Unreadable.Error()
	}
	for _, p := range o.Problems {
		out.Left = append(out.Left, p.Error())
	}
	return out, nil
}
