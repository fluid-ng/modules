// SPDX-License-Identifier: AGPL-3.0-or-later

package frontapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The users' sessions, as the webmail holds them. None may appear in a log, the audit log or an
// answer.
const (
	sessA = "0_a1b2c3d4e5f60718293a4b5c6d7e8f9001234567_69643d33363a"
	sessB = "0_b1b2c3d4e5f60718293a4b5c6d7e8f9001234567_69643d33363b"
	sessC = "0_c1b2c3d4e5f60718293a4b5c6d7e8f9001234567_69643d33363c"
	// sessAs is a session of a that an administrator opened as a: mailboxd answers GetInfo with a.
	sessAs = "0_d1b2c3d4e5f60718293a4b5c6d7e8f9001234567_69643d33363a"
)

const asp = "abcdefghijklmnop" // an application password: 16 letters

// What the second step of a login carries and opens. None may appear in a log, the audit log or an
// answer.
const (
	earlyA = "0_e1b2c3d4e5f60718293a4b5c6d7e8f9001234567_69643d333661" // a provisional token of a
	earlyB = "0_e2b2c3d4e5f60718293a4b5c6d7e8f9001234567_69643d333662" // one of b
	codeA  = "Q7zK3x"                                                  // a code, which no identifier of the tests may hold
	pwA    = "correct horse battery staple"                            // the password of a, typed for the act
	bornA  = "0_f1b2c3d4e5f60718293a4b5c6d7e8f9001234567_69643d333661" // the session the second step opens for a
	bornB  = "0_f2b2c3d4e5f60718293a4b5c6d7e8f9001234567_69643d333662" // and for b
)

type account struct{ id, name string }

// getInfo is one call the fake mailboxd received.
type getInfo struct {
	name, token, ip, body string
	left                  time.Duration // what was left of the context's deadline; -1: none
}

// fakeMail plays mailboxd's GetInfo: a session it knows names its account, any other is refused.
type fakeMail struct {
	mu       sync.Mutex
	accounts map[string]account // by session
	err      error              // when set, every call fails with it
	errs     map[string]error   // when set for a token, a call with it fails with that error
	block    bool               // every call waits for its context to end
	answer   map[string]any     // when set, every call answers it
	calls    []getInfo
}

func (m *fakeMail) Call(ctx context.Context, token, name string, body, out any) error {
	m.mu.Lock()
	left := time.Duration(-1)
	if dl, ok := ctx.Deadline(); ok {
		left = time.Until(dl)
	}
	raw, _ := json.Marshal(body)
	m.calls = append(m.calls, getInfo{name: name, token: token, ip: mail.ClientIP(ctx), body: string(raw), left: left})
	err, block, ans := m.err, m.block, m.answer
	if e := m.errs[token]; e != nil {
		err = e
	}
	a, known := m.accounts[token]
	m.mu.Unlock()
	if block {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
			return errors.New("not cut")
		}
	}
	switch {
	case err != nil:
		return err
	case ans != nil:
	case !known:
		return fmt.Errorf("%w: zimbra : service.AUTH_REQUIRED : no valid authtoken present", mail.ErrSession)
	default:
		ans = map[string]any{"id": a.id, "name": a.name, "used": 1}
	}
	raw, _ = json.Marshal(ans)
	return json.Unmarshal(raw, out)
}

// knows says whether token opens a session mailboxd knows.
func (m *fakeMail) knows(token string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.accounts[token]
	return ok
}

func (m *fakeMail) asked() []getInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.calls)
}

// failingStore is a store whose door, list, revocation, renewal, activation or deactivation fails
// when asked. A deactivation that fails is done first: it stops after the revocations; or, with
// stopAfterOne, after the first grant of the account it revokes, which leaves the others and the
// activation.
type failingStore struct {
	*grant.Store
	door, list, revoke, renew, activate, deactivate error
	stopAfterOne                                    bool
}

func (s *failingStore) Activate(id, address string) error {
	if s.activate != nil {
		return s.activate
	}
	return s.Store.Activate(id, address)
}

func (s *failingStore) Deactivate(id string, why grant.Revocation) (grant.Closure, error) {
	if s.stopAfterOne {
		all, _, err := s.Store.List()
		if err != nil {
			return grant.Closure{}, err
		}
		for _, g := range all {
			if g.Account == id {
				if _, err := s.Store.Revoke(g.ID); err != nil {
					return grant.Closure{}, err
				}
				return grant.Closure{Why: why, Revoked: []*grant.Grant{g}}, errors.New("grants: EROFS")
			}
		}
	}
	c, err := s.Store.Deactivate(id, why)
	if s.deactivate != nil {
		return c, s.deactivate
	}
	return c, err
}

func (s *failingStore) DoorFor(account string) (grant.Door, error) {
	if s.door != nil {
		return grant.Door{}, s.door
	}
	return s.Store.DoorFor(account)
}

func (s *failingStore) List() ([]*grant.Grant, []error, error) {
	if s.list != nil {
		return nil, nil, s.list
	}
	return s.Store.List()
}

func (s *failingStore) RevokeOf(id, account string) (*grant.Grant, error) {
	if s.revoke != nil {
		return nil, s.revoke
	}
	return s.Store.RevokeOf(id, account)
}

func (s *failingStore) Renew(id, account string, life grant.Lifetime) (*grant.Grant, error) {
	if s.renew != nil {
		return nil, s.renew
	}
	return s.Store.Renew(id, account, life)
}

type failingAudit struct{}

func (failingAudit) Record(audit.Event) error { return errors.New("audit: disk full") }

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// fixture is the webmail's API over a real grant store and audit log, and a fake mailboxd. The door
// is open for a and b, not for c. a has two grants, b one, c none.
type fixture struct {
	t      *testing.T
	dir    string
	store  *grant.Store
	fs     *failingStore
	mail   *fakeMail
	issuer *fakeIssuer
	login  *fakeLogin
	ids    *opaque.Sealer
	steps  *steps
	trail  string
	logs   *syncBuffer
	now    time.Time
	h      http.Handler
	mu     sync.Mutex
	forgot []string
	bodies []string
	a1, a2 *grant.Grant
	b1     *grant.Grant
}

// closeByHand closes the door for a and b and leaves their grants, as a door of the first format
// that opened them alone does, read by this gateway: a closure by a command revokes them as well.
func (f *fixture) closeByHand() {
	f.t.Helper()
	door := `{"domains":["example.org"],"accounts_by_id":[{"id":"acc-a","address":"a@example.org"},{"id":"acc-b","address":"b@example.org"}]}`
	if err := os.WriteFile(filepath.Join(f.dir, "door.json"), []byte(door), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// activatedAgain puts back a door of the first format, then activates acc-a: its grants are of no
// activation, and never serve again.
func (f *fixture) activatedAgain() {
	f.t.Helper()
	f.closeByHand()
	if err := f.store.Activate("acc-a", "a@example.org"); err != nil {
		f.t.Fatal(err)
	}
}

func newFixture(t *testing.T, rec Recorder) *fixture {
	t.Helper()
	f := &fixture{t: t, dir: t.TempDir(), logs: &syncBuffer{}, now: time.Now()}
	if err := os.Chmod(f.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var err error
	if f.store, err = grant.Open(f.dir); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.OpenDomain("example.org", grant.DefaultPolicy()); err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"a@example.org", "b@example.org"} {
		if err := f.store.Activate("acc-"+a[:1], a); err != nil {
			t.Fatal(err)
		}
	}
	f.a1 = f.create("acc-a", "a@example.org", "A1", grant.DefaultLifetime)
	f.a2 = f.create("acc-a", "a@example.org", "A2", grant.DefaultLifetime)
	f.b1 = f.create("acc-b", "b@example.org", "B1", grant.DefaultLifetime)
	f.mail = &fakeMail{accounts: map[string]account{sessA: {"acc-a", "A@Example.ORG"}, sessB: {"acc-b", "b@example.org"},
		sessC: {"acc-c", "c@example.org"}, bornA: {"acc-a", "a@example.org"}, bornB: {"acc-b", "b@example.org"}}}
	f.steps = &steps{}
	f.issuer = &fakeIssuer{steps: f.steps, mail: f.mail, store: f.store}
	f.login = &fakeLogin{steps: f.steps, mail: f.mail, born: map[string]string{"a@example.org": bornA, "b@example.org": bornB},
		plain: map[string]string{"a@example.org": bornA, "b@example.org": bornB}}
	f.trail = filepath.Join(t.TempDir(), "audit.jsonl")
	if rec == nil {
		l, err := audit.Open(f.trail, "fluid-ng-gateway", nil)
		if err != nil {
			t.Fatal(err)
		}
		rec = l
	}
	rec = stepRecorder{rec, f.steps}
	f.fs = &failingStore{Store: f.store}
	ids, err := opaque.New(bytes.Repeat([]byte{7}, opaque.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	f.ids = ids
	f.h = Handler(API{Mail: f.mail, Store: f.fs, Audit: rec, Issuer: f.issuer, Login: f.login, IDs: f.ids,
		Forget: func(id string) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.forgot = append(f.forgot, id)
		},
		Log: slog.New(slog.NewJSONHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Now: func() time.Time { return f.now }})
	t.Cleanup(f.noSecret)
	return f
}

func (f *fixture) create(account, address, name string, life time.Duration) *grant.Grant {
	f.t.Helper()
	_, g, err := f.store.Create(grant.Terms{Account: account, Address: address, Name: name,
		Scopes: []tools.Scope{tools.ScopeSearch}, Caps: grant.DefaultCaps}, []byte(asp), grant.Span(life))
	if err != nil {
		f.t.Fatal(err)
	}
	return g
}

// noSecret: no session, provisional token, code or application password in the process log, the
// audit log or an answer; no token given in the process log or the audit log, the answer that
// hands it over aside.
func (f *fixture) noSecret() {
	trail, err := os.ReadFile(f.trail)
	if err != nil && !os.IsNotExist(err) {
		f.t.Error(err)
	}
	secrets := []string{sessA, sessB, sessC, sessAs, earlyA, earlyB, codeA, bornA, bornB, asp, pwA}
	written := append(secrets, f.issuer.given()...)
	for i, text := range append([]string{f.logs.String(), string(trail)}, f.bodies...) {
		against := secrets
		if i < 2 {
			against = written
		}
		for _, s := range against {
			if strings.Contains(text, s) {
				f.t.Errorf("a secret (%.6s…) in %.300q", s, text)
			}
		}
	}
}

func (f *fixture) do(method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, httptest.NewRequest(method, "http://front"+path, strings.NewReader(body)))
	f.bodies = append(f.bodies, w.Body.String())
	return w
}

func (f *fixture) post(path string, v any) *httptest.ResponseRecorder {
	f.t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.do(http.MethodPost, path, string(raw))
}

func (f *fixture) list(session, client string) grantsAnswer {
	f.t.Helper()
	w := f.post(PathGrants, map[string]string{"session": session, "client": client})
	var out grantsAnswer
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		f.t.Fatalf("%d %s", w.Code, w.Body)
	}
	return out
}

func (f *fixture) revoke(session, id, reason string) (int, string) {
	f.t.Helper()
	w := f.post(PathRevoke, map[string]string{"session": session, "client": "192.0.2.7", "id": id, "reason": reason})
	return w.Code, w.Body.String()
}

func (f *fixture) forgotten() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.forgot)
}

// lines are the audit log's lines.
func (f *fixture) lines() []audit.Event {
	f.t.Helper()
	raw, err := os.ReadFile(f.trail)
	if os.IsNotExist(err) || err == nil && len(raw) == 0 {
		return nil
	}
	if err != nil {
		f.t.Fatal(err)
	}
	var out []audit.Event
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		var e audit.Event
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			f.t.Fatalf("%v: %s", err, line)
		}
		out = append(out, e)
	}
	return out
}

// ids are the grants' identifiers, sorted.
func ids(gs []grantView) []string {
	var out []string
	for _, g := range gs {
		out = append(out, g.ID)
	}
	slices.Sort(out)
	return out
}

func sorted(s ...string) []string {
	slices.Sort(s)
	return s
}

func (f *fixture) stored() []string {
	f.t.Helper()
	all, _, err := f.store.List()
	if err != nil {
		f.t.Fatal(err)
	}
	var out []string
	for _, g := range all {
		out = append(out, g.ID)
	}
	slices.Sort(out)
	return out
}

func TestHandlerNeedsItsParts(t *testing.T) {
	full := API{Mail: &fakeMail{}, Store: &failingStore{}, Forget: func(string) {}, Issuer: &fakeIssuer{}, Login: &fakeLogin{},
		IDs: &opaque.Sealer{}, Audit: failingAudit{}, Log: slog.Default()}
	for name, drop := range map[string]func(*API){
		"mail": func(a *API) { a.Mail = nil }, "store": func(a *API) { a.Store = nil },
		"forget": func(a *API) { a.Forget = nil }, "issuer": func(a *API) { a.Issuer = nil }, "login": func(a *API) { a.Login = nil },
		"ids": func(a *API) { a.IDs = nil }, "audit": func(a *API) { a.Audit = nil }, "log": func(a *API) { a.Log = nil },
	} {
		a := full
		drop(&a)
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("no panic without %s", name)
				}
			}()
			Handler(a)
		}()
	}
	Handler(full)
}

// The list: the door for the session's account, by its address as mailboxd writes it, and that
// account's grants only, found by its identifier. GetInfo carries the session and the browser's
// address, bounded in time. Nothing is written.
// The list gives each grant the end its domain's ceiling brings nearer, and its state by that end.
func TestGrantsShowTheCeiling(t *testing.T) {
	f := newFixture(t, nil)
	f.ceiling(5)
	d, err := f.store.Door()
	if err != nil {
		t.Fatal(err)
	}
	end := d.End(f.a1)
	if !end.Before(f.a1.Expires) {
		t.Fatalf("end %v, expires %v", end, f.a1.Expires)
	}
	list := func() map[string]grantView {
		t.Helper()
		w := f.post(PathGrants, map[string]string{"session": sessA, "client": "192.0.2.8"})
		var out grantsAnswer
		if err := json.Unmarshal(w.Body.Bytes(), &out); w.Code != http.StatusOK || err != nil {
			t.Fatalf("%d %v %s", w.Code, err, w.Body)
		}
		views := map[string]grantView{}
		for _, g := range out.Grants {
			views[g.ID] = g
		}
		return views
	}
	if g := list()[f.a1.ID]; !g.Expires.Equal(end) || g.State != StateLive {
		t.Fatalf("%+v, end %v", g, end)
	}
	// The ceiling itself is told, for the webmail to bound its form.
	w := f.post(PathGrants, map[string]string{"session": sessA, "client": "192.0.2.8"})
	var told grantsAnswer
	if err := json.Unmarshal(w.Body.Bytes(), &told); err != nil || told.MaxDays != 5 {
		t.Fatalf("max_days %d, %v: %s", told.MaxDays, err, w.Body)
	}
	f.now = end
	if g := list()[f.a1.ID]; !g.Expires.Equal(end) || g.State != StateExpired {
		t.Fatalf("%+v", g)
	}
}

func TestGrants(t *testing.T) {
	f := newFixture(t, nil)
	if err := f.store.Touch(f.a1.ID, mustAddr(t, "198.51.100.4")); err != nil {
		t.Fatal(err)
	}
	// The address a had before, now another account's: its grant is not a's.
	if err := f.store.Activate("acc-old", "a@example.org"); err != nil {
		t.Fatal(err)
	}
	f.create("acc-old", "a@example.org", "Ancien compte", grant.DefaultLifetime)
	w := f.post(PathGrants, map[string]string{"session": sessA, "client": "::ffff:192.0.2.8"})
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" ||
		w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %v %s", w.Code, w.Header(), w.Body)
	}
	var raw struct {
		Door     *bool            `json:"door"`
		Allowed  *bool            `json:"allowed"`
		Active   *bool            `json:"active"`
		Complete *bool            `json:"complete"`
		MaxDays  *int             `json:"max_days"`
		Grants   []map[string]any `json:"grants"`
		// Credential: the kind the grants made here hold.
		Credential *string `json:"credential"`
	}
	dec := json.NewDecoder(bytes.NewReader(w.Body.Bytes()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil || raw.Door == nil || !*raw.Door || raw.Allowed == nil || !*raw.Allowed ||
		raw.Active == nil || !*raw.Active || raw.Complete == nil || !*raw.Complete {
		t.Fatalf("%v %s", err, w.Body)
	}
	var out grantsAnswer
	json.Unmarshal(w.Body.Bytes(), &out)
	if got := ids(out.Grants); !slices.Equal(got, sorted(f.a1.ID, f.a2.ID)) {
		t.Fatalf("grants %v", got)
	}
	for i, g := range out.Grants {
		want, keys := f.a2, []string{"app_password", "created", "credential", "expires", "id", "name", "state"}
		if g.ID == f.a1.ID {
			want, keys = f.a1, []string{"app_password", "created", "credential", "expires", "id", "last_from", "last_used", "name", "state"}
			if g.LastUsed == nil || g.LastUsed.IsZero() || g.LastFrom != "198.51.100.4" {
				t.Errorf("last use: %+v", g)
			}
		}
		var got []string
		for k := range raw.Grants[i] {
			got = append(got, k)
		}
		if slices.Sort(got); !slices.Equal(got, keys) {
			t.Errorf("%s: keys %v", want.Name, got)
		}
		if g.Name != want.Name || g.AppPassword != "MCP — "+want.Name || !g.Created.Equal(want.Created) ||
			!g.Expires.Equal(want.Expires) || g.State != StateLive || g.Dead != "" {
			t.Errorf("%+v", g)
		}
	}
	calls := f.mail.asked()
	if len(calls) != 1 || calls[0].name != "GetInfo" || calls[0].token != sessA || calls[0].ip != "192.0.2.8" ||
		calls[0].body != `{"_jsns":"urn:zimbraAccount","sections":"mbox"}` ||
		calls[0].left <= 0 || calls[0].left > infoTime {
		t.Fatalf("%+v", calls)
	}
	// b sees its own grant only; c, whose domain is open but who has not activated MCP, none, as an
	// empty list.
	if out := f.list(sessB, "192.0.2.9"); !out.Door || !slices.Equal(ids(out.Grants), []string{f.b1.ID}) {
		t.Fatalf("b: %+v", out)
	}
	if w := f.post(PathGrants, map[string]string{"session": sessC, "client": "192.0.2.9"}); w.Code != http.StatusOK ||
		w.Body.String() != `{"door":false,"allowed":true,"active":false,"max_days":365,"complete":true,"grants":[],"credential":"app_password"}`+"\n" {
		t.Fatalf("c: %d %s", w.Code, w.Body)
	}
	// A door that no longer opens for a still lists a's grants.
	f.closeByHand()
	if out := f.list(sessA, "192.0.2.8"); out.Door || !out.Allowed || out.Active || len(out.Grants) != 2 {
		t.Fatalf("closed: %+v", out)
	}
	// Closed by a command, the account has no grant left, and may not activate MCP.
	if _, err := f.store.CloseAccount("acc-a", "a@example.org"); err != nil {
		t.Fatal(err)
	}
	if out := f.list(sessA, "192.0.2.8"); out.Door || out.Allowed || out.Active || len(out.Grants) != 0 {
		t.Fatalf("closed by a command: %+v", out)
	}
	if len(f.lines()) != 0 || len(f.forgotten()) != 0 {
		t.Fatalf("a list wrote: %v %v", f.lines(), f.forgotten())
	}
}

// A grant's state: dead, with its cause by name, whatever its end date; expired from its end date
// on, to the second; live before.
func TestGrantStates(t *testing.T) {
	f := newFixture(t, nil)
	short := f.create("acc-a", "a@example.org", "Courte", time.Hour)
	refused := f.create("acc-a", "a@example.org", "Refusée", time.Hour)
	other := f.create("acc-a", "a@example.org", "Autre compte", grant.DefaultLifetime)
	odd := f.create("acc-a", "a@example.org", "Cause inconnue", grant.DefaultLifetime)
	for id, why := range map[string]string{refused.ID: grant.DeadRefused, other.ID: grant.DeadOtherAccount, odd.ID: "x"} {
		if err := f.store.MarkDead(id, why); err != nil {
			t.Fatal(err)
		}
	}
	states := func() map[string]string {
		got := map[string]string{}
		for _, g := range f.list(sessA, "192.0.2.8").Grants {
			got[g.Name] = g.State + "/" + g.Dead
		}
		return got
	}
	f.now = short.Expires.Add(-time.Second)
	want := map[string]string{"A1": "live/", "A2": "live/", "Courte": "live/", "Refusée": "dead/refused",
		"Autre compte": "dead/other_account", "Cause inconnue": "dead/other"}
	if got := states(); !mapsEqual(got, want) {
		t.Fatalf("%v", got)
	}
	f.now = short.Expires
	want["Courte"] = "expired/"
	if got := states(); got["Courte"] != "expired/" {
		t.Fatalf("at its end: %v", got)
	}
	// Past both ends, the dead one stays dead.
	if refused.Expires.After(f.now) {
		f.now = refused.Expires
	}
	if got := states(); !mapsEqual(got, want) {
		t.Fatalf("past both ends: %v", got)
	}

	// Activated again: what was made before is dead, whatever its end date; what is made after lives.
	f.now = short.Expires.Add(-time.Second)
	f.activatedAgain()
	f.create("acc-a", "a@example.org", "Nouvelle", grant.DefaultLifetime)
	want = map[string]string{"A1": "dead/before_activation", "A2": "dead/before_activation", "Courte": "dead/before_activation",
		"Refusée": "dead/refused", "Autre compte": "dead/other_account", "Cause inconnue": "dead/other", "Nouvelle": "live/"}
	if got := states(); !mapsEqual(got, want) {
		t.Fatalf("activated again: %v", got)
	}
	if out := f.list(sessA, "192.0.2.8"); !out.Door {
		t.Fatal("the door read closed")
	}
}

func mustAddr(t *testing.T, s string) netip.Addr {
	t.Helper()
	a, err := netip.ParseAddr(s)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// A grant that cannot be read may be the account's: the list says it is not complete, and gives
// what it read.
func TestGrantsIncomplete(t *testing.T) {
	f := newFixture(t, nil)
	if err := os.WriteFile(filepath.Join(f.dir, "grants", grant.NewToken().ID+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := f.list(sessA, "192.0.2.8")
	if out.Complete || !out.Door || !slices.Equal(ids(out.Grants), sorted(f.a1.ID, f.a2.ID)) {
		t.Fatalf("%+v", out)
	}
	if !strings.Contains(f.logs.String(), `"msg":"front: grants that cannot be read: the list is incomplete","unreadable":1`) {
		t.Fatalf("not logged: %s", f.logs)
	}
}

// A revocation removes a grant of the session's account, ends its Zimbra token in the door, and
// leaves one line in the audit log, with the user's account, the webmail as channel, the browser's
// address, the reason the webmail gave and the state the gateway saw. A grant that does not exist,
// already removed, or of another account gets one same answer: nothing removed. The last one is an
// alert, and nothing of it is touched.
func TestRevoke(t *testing.T) {
	f := newFixture(t, nil)
	code, body := f.revoke(sessA, f.a1.ID, "requested")
	if code != http.StatusOK || body != `{"removed":true,"app_password":"MCP — A1","credential":"app_password"}`+"\n" {
		t.Fatalf("%d %s", code, body)
	}
	if got := f.stored(); !slices.Equal(got, sorted(f.a2.ID, f.b1.ID)) {
		t.Fatalf("left %v", got)
	}
	if got := f.forgotten(); !slices.Equal(got, []string{f.a1.ID}) {
		t.Fatalf("forgot %v", got)
	}
	lines := f.lines()
	if len(lines) != 1 {
		t.Fatalf("%+v", lines)
	}
	e := lines[0]
	if e.Action != audit.ActionRevoke || e.Channel != audit.ChannelWebmail || e.IP != "192.0.2.7" || e.Admin != nil ||
		e.Account == nil || *e.Account != (audit.Account{ID: "acc-a", Address: "a@example.org"}) ||
		e.Grant == nil || *e.Grant != (audit.Grant{ID: f.a1.ID, Name: "A1"}) || e.Result != audit.ResultOK || e.Code != "" ||
		e.Detail != "removed from the webmail; reason given: requested; state seen by the gateway: live" {
		t.Fatalf("%+v", e)
	}
	calls := f.mail.asked()
	if len(calls) != 1 || calls[0].token != sessA || calls[0].ip != "192.0.2.7" {
		t.Fatalf("%+v", calls)
	}

	none := `{"removed":false}` + "\n"
	for name, id := range map[string]string{"again": f.a1.ID, "unknown": grant.NewToken().ID, "b's": f.b1.ID} {
		if code, body := f.revoke(sessA, id, "requested"); code != http.StatusOK || body != none {
			t.Fatalf("%s: %d %s", name, code, body)
		}
	}
	if got := f.stored(); !slices.Equal(got, sorted(f.a2.ID, f.b1.ID)) {
		t.Fatalf("left %v", got)
	}
	if got := f.forgotten(); !slices.Equal(got, []string{f.a1.ID}) {
		t.Fatalf("forgot %v", got)
	}
	lines = f.lines()
	if len(lines) != 2 {
		t.Fatalf("%+v", lines)
	}
	e = lines[1]
	if e.Action != audit.ActionAlert || e.Code != AlertOtherAccount || e.Channel != audit.ChannelWebmail ||
		e.IP != "192.0.2.7" || e.Account == nil || *e.Account != (audit.Account{ID: "acc-a", Address: "a@example.org"}) ||
		e.Grant == nil || *e.Grant != (audit.Grant{ID: f.b1.ID}) || e.Result != "" ||
		e.Detail != "the webmail asked, on this account's session, for the removal of a grant of another account; nothing is removed" {
		t.Fatalf("%+v", e)
	}
	if !strings.Contains(f.logs.String(), `"msg":"front: alarm","alarm":"front_other_account","grant":"`+f.b1.ID+`"`) {
		t.Fatalf("no alarm: %s", f.logs)
	}
	// b still has its grant, and removes it itself.
	if code, body := f.revoke(sessB, f.b1.ID, "requested"); code != http.StatusOK || body != `{"removed":true,"app_password":"MCP — B1","credential":"app_password"}`+"\n" {
		t.Fatalf("b: %d %s", code, body)
	}
}

// The reason the webmail gives and the state the gateway sees are both written: neither is taken
// for the other.
func TestRevokeReasons(t *testing.T) {
	f := newFixture(t, nil)
	short := f.create("acc-a", "a@example.org", "Courte", time.Hour)
	dead := f.create("acc-a", "a@example.org", "Morte", grant.DefaultLifetime)
	if err := f.store.MarkDead(dead.ID, grant.DeadRefused); err != nil {
		t.Fatal(err)
	}
	earlier := f.create("acc-a", "a@example.org", "Ancienne", grant.DefaultLifetime)
	f.now = short.Expires
	for _, c := range []struct {
		g      *grant.Grant
		reason string
		detail string
	}{
		{short, "expired", "reason given: expired; state seen by the gateway: expired"},
		{dead, "dead", "reason given: dead; state seen by the gateway: dead (the authentication port refused its application password or its account)"},
		{f.a1, "app_password_gone", "reason given: application password gone; state seen by the gateway: live"},
		{f.a2, "expired", "reason given: expired; state seen by the gateway: live"},
		// The state seen before the revocation, which takes the grant out of its activation.
		{earlier, "dead", "reason given: dead; state seen by the gateway: dead (outside the account's current activation)"},
	} {
		if c.g == earlier {
			f.activatedAgain()
		}
		if code, body := f.revoke(sessA, c.g.ID, c.reason); code != http.StatusOK || !strings.Contains(body, `"removed":true`) {
			t.Fatalf("%s: %d %s", c.g.Name, code, body)
		}
		lines := f.lines()
		if got := lines[len(lines)-1]; got.Grant.ID != c.g.ID || got.Detail != "removed from the webmail; "+c.detail {
			t.Errorf("%s: %+v", c.g.Name, got)
		}
	}
}

// What is not a POST of the expected object is refused before mailboxd is asked, and nothing is
// written.
func TestRefused(t *testing.T) {
	f := newFixture(t, nil)
	ok := `{"session":"` + sessA + `","client":"192.0.2.7"}`
	rev := func(id, reason string) string {
		return `{"session":"` + sessA + `","client":"192.0.2.7","id":"` + id + `","reason":"` + reason + `"}`
	}
	for _, c := range []struct {
		name, method, path, body string
		code                     int
		want                     string
	}{
		{"get", http.MethodGet, PathGrants, ok, 405, CodeInvalid},
		{"put", http.MethodPut, PathRevoke, rev(f.a1.ID, "requested"), 405, CodeInvalid},
		{"unknown path", http.MethodPost, "/v1/grants/new", ok, 404, CodeNotFound},
		{"unknown path, get", http.MethodGet, "/mcp", "", 404, CodeNotFound},
		{"trailing slash", http.MethodPost, PathGrants + "/", ok, 404, CodeNotFound},
		{"empty", http.MethodPost, PathGrants, "", 400, CodeInvalid},
		{"not json", http.MethodPost, PathGrants, "session=x", 400, CodeInvalid},
		{"array", http.MethodPost, PathGrants, "[]", 400, CodeInvalid},
		{"null", http.MethodPost, PathGrants, "null", 400, CodeInvalid},
		{"an account named", http.MethodPost, PathGrants,
			`{"session":"` + sessA + `","client":"192.0.2.7","account":"b@example.org"}`, 400, CodeInvalid},
		{"a revocation's field", http.MethodPost, PathGrants,
			`{"session":"` + sessA + `","client":"192.0.2.7","id":"` + f.a1.ID + `"}`, 400, CodeInvalid},
		{"a trusted device", http.MethodPost, PathRevoke,
			strings.TrimSuffix(rev(f.a1.ID, "requested"), "}") + `,"trust":true}`, 400, CodeInvalid},
		{"two objects", http.MethodPost, PathGrants, ok + ok, 400, CodeInvalid},
		{"something after", http.MethodPost, PathGrants, ok + " x", 400, CodeInvalid},
		{"too long", http.MethodPost, PathGrants, ok + strings.Repeat(" ", maxBody), 400, CodeInvalid},
		{"no session", http.MethodPost, PathGrants, `{"client":"192.0.2.7"}`, 400, CodeInvalid},
		{"session with a space", http.MethodPost, PathGrants, `{"session":"0_ab cd","client":"192.0.2.7"}`, 400, CodeInvalid},
		{"session with a control", http.MethodPost, PathGrants, `{"session":"0_ab\u0007cd","client":"192.0.2.7"}`, 400, CodeInvalid},
		{"session with a DEL", http.MethodPost, PathGrants, `{"session":"0_ab\u007fcd","client":"192.0.2.7"}`, 400, CodeInvalid},
		{"session not ASCII", http.MethodPost, PathGrants, `{"session":"0_abécd","client":"192.0.2.7"}`, 400, CodeInvalid},
		{"session too long", http.MethodPost, PathGrants,
			`{"session":"` + strings.Repeat("a", maxSession+1) + `","client":"192.0.2.7"}`, 400, CodeInvalid},
		{"session not a string", http.MethodPost, PathGrants, `{"session":12,"client":"192.0.2.7"}`, 400, CodeInvalid},
		{"no client", http.MethodPost, PathGrants, `{"session":"` + sessA + `"}`, 400, CodeInvalid},
		{"client not an address", http.MethodPost, PathGrants, `{"session":"` + sessA + `","client":"front"}`, 400, CodeInvalid},
		{"client with a port", http.MethodPost, PathGrants, `{"session":"` + sessA + `","client":"192.0.2.7:443"}`, 400, CodeInvalid},
		{"client with a zone", http.MethodPost, PathGrants, `{"session":"` + sessA + `","client":"fe80::1%eth0"}`, 400, CodeInvalid},
		{"no id", http.MethodPost, PathRevoke, rev("", "requested"), 400, CodeInvalid},
		{"id in capitals", http.MethodPost, PathRevoke, rev(strings.ToUpper(f.a1.ID), "requested"), 400, CodeInvalid},
		{"id too short", http.MethodPost, PathRevoke, rev(f.a1.ID[1:], "requested"), 400, CodeInvalid},
		{"id as a path", http.MethodPost, PathRevoke, rev("../"+f.a1.ID[3:], "requested"), 400, CodeInvalid},
		{"no reason", http.MethodPost, PathRevoke, rev(f.a1.ID, ""), 400, CodeInvalid},
		{"unknown reason", http.MethodPost, PathRevoke, rev(f.a1.ID, "bored"), 400, CodeInvalid},
		{"reason in French", http.MethodPost, PathRevoke, rev(f.a1.ID, "demandée"), 400, CodeInvalid},
		{"reason in capitals", http.MethodPost, PathRevoke, rev(f.a1.ID, "Requested"), 400, CodeInvalid},
	} {
		w := f.do(c.method, c.path, c.body)
		if w.Code != c.code || w.Body.String() != `{"error":"`+c.want+`"}`+"\n" ||
			w.Header().Get("Content-Type") != "application/json" {
			t.Errorf("%s: %d %s", c.name, w.Code, w.Body)
		}
	}
	if calls := f.mail.asked(); len(calls) != 0 {
		t.Fatalf("mailboxd asked: %+v", calls)
	}
	if got := f.stored(); !slices.Equal(got, sorted(f.a1.ID, f.a2.ID, f.b1.ID)) || len(f.lines()) != 0 || len(f.forgotten()) != 0 {
		t.Fatalf("written: %v %v %v", got, f.lines(), f.forgotten())
	}
	// At its bound, a session is read, and mailboxd judges it.
	w := f.do(http.MethodPost, PathGrants, `{"session":"`+strings.Repeat("a", maxSession)+`","client":"192.0.2.7"}`)
	if w.Code != http.StatusUnauthorized || len(f.mail.asked()) != 1 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// A session mailboxd refuses reads nothing and removes nothing.
func TestSessionRefused(t *testing.T) {
	f := newFixture(t, nil)
	const gone = "0_ffb2c3d4e5f60718293a4b5c6d7e8f9001234567_69643d333600"
	for _, w := range []*httptest.ResponseRecorder{
		f.post(PathGrants, map[string]string{"session": gone, "client": "192.0.2.7"}),
		f.post(PathRevoke, map[string]string{"session": gone, "client": "192.0.2.7", "id": f.a1.ID, "reason": "requested"}),
	} {
		if w.Code != http.StatusUnauthorized || w.Body.String() != `{"error":"session_refused"}`+"\n" {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	if got := f.stored(); !slices.Equal(got, sorted(f.a1.ID, f.a2.ID, f.b1.ID)) || len(f.lines()) != 0 || len(f.forgotten()) != 0 {
		t.Fatalf("written: %v %v %v", got, f.lines(), f.forgotten())
	}
	if n := strings.Count(f.logs.String(), `"msg":"front: session refused by mailboxd","from":"192.0.2.7"`); n != 2 {
		t.Fatalf("%d: %s", n, f.logs)
	}
	if strings.Contains(f.logs.String(), gone) {
		t.Fatal("the session is in the log")
	}
}

// mailboxd away, a GetInfo that names no account, or one that does not answer in time: unavailable,
// and nothing is read or removed. An error that quotes the session has it masked in the log.
func TestUnavailable(t *testing.T) {
	old := infoTime
	t.Cleanup(func() { infoTime = old })
	infoTime = 50 * time.Millisecond
	for name, c := range map[string]struct {
		set func(m *fakeMail)
		log string
	}{
		"away": {func(m *fakeMail) { m.err = errors.New("dial tcp 127.0.0.1:8443: GetInfo of " + sessA + " refused") },
			`"msg":"front: GetInfo failed","from":"192.0.2.7","error":"dial tcp 127.0.0.1:8443: GetInfo of [session] refused"`},
		"fault": {func(m *fakeMail) { m.err = errors.New("zimbra : service.FAILURE : system failure") },
			`"msg":"front: GetInfo failed","from":"192.0.2.7","error":"zimbra : service.FAILURE : system failure"`},
		// An error is kept in the log valid and bounded.
		"long": {func(m *fakeMail) { m.err = errors.New(strings.Repeat("x", maxLogged+50)) },
			`"error":"` + strings.Repeat("x", maxLogged) + `…"`},
		"not utf-8": {func(m *fakeMail) { m.err = errors.New("bad \xff byte") }, `"error":"bad ? byte"`},
		"no id":     {func(m *fakeMail) { m.answer = map[string]any{"name": "a@example.org"} }, `"msg":"front: GetInfo named no account"`},
		"bad name":  {func(m *fakeMail) { m.answer = map[string]any{"id": "acc-a", "name": "a"} }, `"msg":"front: GetInfo named no account"`},
		"no answer": {func(m *fakeMail) { m.block = true }, `"error":"context deadline exceeded"`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, nil)
			c.set(f.mail)
			start := time.Now()
			for _, w := range []*httptest.ResponseRecorder{
				f.post(PathGrants, map[string]string{"session": sessA, "client": "192.0.2.7"}),
				f.post(PathRevoke, map[string]string{"session": sessA, "client": "192.0.2.7", "id": f.a1.ID, "reason": "requested"}),
			} {
				if w.Code != http.StatusServiceUnavailable || w.Body.String() != `{"error":"unavailable"}`+"\n" {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
			}
			if time.Since(start) > 2*time.Second {
				t.Fatal("GetInfo not bounded")
			}
			if got := f.stored(); !slices.Equal(got, sorted(f.a1.ID, f.a2.ID, f.b1.ID)) || len(f.lines()) != 0 || len(f.forgotten()) != 0 {
				t.Fatalf("written: %v %v %v", got, f.lines(), f.forgotten())
			}
			if n := strings.Count(f.logs.String(), c.log); n != 2 {
				t.Fatalf("%d: %s", n, f.logs)
			}
		})
	}
}

// A door, a list or a revocation the store cannot do is unavailable, said in the process log.
func TestStoreFails(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(s *failingStore)
		path string
		log  string
	}{
		"door":   {func(s *failingStore) { s.door = errors.New("door.json: EIO") }, PathGrants, `"msg":"front: the door cannot be read","error":"door.json: EIO"`},
		"list":   {func(s *failingStore) { s.list = errors.New("grants: EIO") }, PathGrants, `"msg":"front: the grants cannot be read","error":"grants: EIO"`},
		"revoke": {func(s *failingStore) { s.revoke = errors.New("grants: EROFS") }, PathRevoke, `"msg":"front: the grant cannot be revoked","grant":"`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, nil)
			c.set(f.fs)
			w := f.post(c.path, map[string]string{"session": sessA, "client": "192.0.2.7", "id": f.a1.ID, "reason": "requested"})
			if c.path == PathGrants {
				w = f.post(c.path, map[string]string{"session": sessA, "client": "192.0.2.7"})
			}
			if w.Code != http.StatusServiceUnavailable || w.Body.String() != `{"error":"unavailable"}`+"\n" {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if !strings.Contains(f.logs.String(), c.log) || len(f.lines()) != 0 || len(f.forgotten()) != 0 {
				t.Fatalf("%s %v %v", f.logs, f.lines(), f.forgotten())
			}
		})
	}
}

// A revocation closes: when the audit log cannot be written, the grant is removed all the same, its
// token forgotten, and the webmail told; the process log says the line is missing. An alert that
// cannot be written is said there too.
func TestRevokeAuditFails(t *testing.T) {
	f := newFixture(t, failingAudit{})
	if code, body := f.revoke(sessA, f.a1.ID, "requested"); code != http.StatusOK || !strings.Contains(body, `"removed":true`) {
		t.Fatalf("%d %s", code, body)
	}
	if got := f.stored(); !slices.Equal(got, sorted(f.a2.ID, f.b1.ID)) || !slices.Equal(f.forgotten(), []string{f.a1.ID}) {
		t.Fatalf("%v %v", got, f.forgotten())
	}
	if code, body := f.revoke(sessA, f.b1.ID, "requested"); code != http.StatusOK || body != `{"removed":false}`+"\n" {
		t.Fatalf("%d %s", code, body)
	}
	for _, want := range []string{
		`"msg":"front: revocation not written to the audit log; the grant is removed","grant":"` + f.a1.ID + `","error":"audit: disk full"`,
		`"msg":"front: alert not written to the audit log","alert":"front_other_account","error":"audit: disk full"`,
	} {
		if !strings.Contains(f.logs.String(), want) {
			t.Errorf("not logged: %s\n%s", want, f.logs)
		}
	}
}
