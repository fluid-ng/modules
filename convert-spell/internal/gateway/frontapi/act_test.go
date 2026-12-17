// SPDX-License-Identifier: AGPL-3.0-or-later

package frontapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/issue"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// steps is what the fakes and the audit log saw, in order.
type steps struct {
	mu sync.Mutex
	s  []string
}

func (s *steps) add(x string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.s = append(s.s, x)
}

func (s *steps) list() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.s)
}

// stepRecorder notes each line it is given, written or not: "audit <action> <phase>".
type stepRecorder struct {
	Recorder
	steps *steps
}

func (r stepRecorder) Record(e audit.Event) error {
	r.steps.add(strings.TrimSuffix("audit "+e.Action+" "+e.Phase, " "))
	return r.Recorder.Record(e)
}

// The steps of an act, as the audit log and the fakes see them.
const (
	grantIntention = "audit " + audit.ActionGrant + " " + audit.PhaseIntention
	grantResult    = "audit " + audit.ActionGrant + " " + audit.PhaseResult
	renewIntention = "audit " + audit.ActionRenew + " " + audit.PhaseIntention
	renewResult    = "audit " + audit.ActionRenew + " " + audit.PhaseResult
	alertLine      = "audit " + audit.ActionAlert
)

type loginCall struct {
	account, provisional, code, ip string
	trust                          bool
}

// fakeLogin plays the second step of a login: unless told to fail, it opens the account's session
// (born). Logout ends a session. As zimbra.Store does, it refuses a token that opens a session (one
// fakeMail knows) before any call: it takes only a first step's token.
type fakeLogin struct {
	mu      sync.Mutex
	steps   *steps
	mail    *fakeMail
	born    map[string]string        // by account
	err     error                    // when set, the second step fails with it
	hold    map[string]chan struct{} // the second step of that account waits for it to close
	entered chan struct{}            // told when a second step that is held begins
	held    map[string]bool          // a second step of that account is held; another fails at once
	calls   []loginCall
	// The whole login by the password (the request carries it): what the first step answers.
	pwErr   error              // when set, the first step fails with it
	factor  *mail.SecondFactor // when set, the account has a second factor: its token
	plain   map[string]string  // by account: the session the password alone opens
	pwCalls []passwordCall
	ended   []string
	endErr  error
	endCtx  []error         // the context's error at each Logout
	endLeft []time.Duration // what was left of its deadline; -1: none
}

type passwordCall struct{ account, password, ip string }

func (l *fakeLogin) Login(ctx context.Context, account, password string, device mail.Device) (string, error) {
	l.steps.add("login-password")
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pwCalls = append(l.pwCalls, passwordCall{account, password, mail.ClientIP(ctx)})
	switch {
	case l.pwErr != nil:
		return "", l.pwErr
	case l.factor != nil:
		return "", l.factor
	}
	return l.plain[account], nil
}

func (l *fakeLogin) LoginCode(ctx context.Context, account, provisional, code string, trust bool) (string, mail.Device, error) {
	l.steps.add("login")
	l.mu.Lock()
	l.calls = append(l.calls, loginCall{account, provisional, code, mail.ClientIP(ctx), trust})
	err, hold, born := l.err, l.hold[account], l.born[account]
	twice := hold != nil && l.held[account]
	if hold != nil && !twice {
		if l.held == nil {
			l.held = map[string]bool{}
		}
		l.held[account] = true
	}
	l.mu.Unlock()
	if twice {
		// Two at once for one account: what busy keeps from happening. It fails, never waits, so
		// that a test sees it rather than hangs.
		return "", mail.Device{}, errors.New("fake: a second step of that account while another is held")
	}
	if hold != nil {
		l.entered <- struct{}{}
		<-hold
		l.mu.Lock()
		delete(l.held, account)
		l.mu.Unlock()
	}
	if l.mail.knows(provisional) {
		return "", mail.Device{}, fmt.Errorf("%w (not a first step's token)", mail.ErrSession)
	}
	if err != nil {
		return "", mail.Device{}, err
	}
	return born, mail.Device{}, nil
}

func (l *fakeLogin) Logout(ctx context.Context, token string) error {
	l.steps.add("logout")
	left := time.Duration(-1)
	if dl, ok := ctx.Deadline(); ok {
		left = time.Until(dl)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ended = append(l.ended, token)
	l.endCtx = append(l.endCtx, ctx.Err())
	l.endLeft = append(l.endLeft, left)
	return l.endErr
}

func (l *fakeLogin) seen() ([]loginCall, []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.calls), slices.Clone(l.ended)
}

type issueCall struct {
	session, ip string
	r           issue.Request
}

// fakeIssuer plays issue.Issuer over the fixture's store: Account asks the fake mailboxd, Free
// answers what it is told, and Issue writes the grant, then hands its token over; a hand-over that
// fails removes the grant, unless keep.
type fakeIssuer struct {
	mu     sync.Mutex
	steps  *steps
	mail   *fakeMail
	store  *grant.Store
	free   error  // what Free answers
	err    error  // when set, Issue fails with it before writing anything
	keep   bool   // the grant whose token could not be handed over cannot be removed
	secret bool   // the grants it writes hold an MCP secret: no second factor asked
	during func() // runs in Issue, first
	frees  []string
	issues []issueCall
	tokens []string
}

func (i *fakeIssuer) UsesSecret() bool { return i.secret }

func (i *fakeIssuer) Free(address, account, name string) error {
	i.steps.add("free")
	i.mu.Lock()
	defer i.mu.Unlock()
	i.frees = append(i.frees, address+" "+account+" "+name)
	return i.free
}

func (i *fakeIssuer) Account(ctx context.Context, session string) (string, string, error) {
	i.steps.add("account")
	var info struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := i.mail.Call(ctx, session, "GetInfo", map[string]any{"_jsns": "urn:zimbraAccount", "sections": "mbox"}, &info); err != nil {
		return "", "", fmt.Errorf("GetInfo : %w", err)
	}
	return info.ID, strings.ToLower(info.Name), nil
}

func (i *fakeIssuer) Issue(ctx context.Context, session string, r *issue.Request, deliver func(grant.Token, *grant.Grant) error) (*grant.Grant, error) {
	i.steps.add("issue")
	i.mu.Lock()
	i.issues = append(i.issues, issueCall{session, mail.ClientIP(ctx), *r})
	err, keep, during := i.err, i.keep, i.during
	i.mu.Unlock()
	if during != nil {
		during()
	}
	if err != nil {
		return nil, err
	}
	tok, g, err := i.store.Create(r.Terms, []byte(asp), grant.Span(r.Lifetime))
	if err != nil {
		return nil, err
	}
	i.mu.Lock()
	i.tokens = append(i.tokens, tok.Reveal())
	i.mu.Unlock()
	if err := deliver(tok, g); err != nil {
		if keep {
			return nil, fmt.Errorf("not removed: %w", err)
		}
		if _, rerr := i.store.Revoke(g.ID); rerr != nil {
			return nil, rerr
		}
		return nil, fmt.Errorf("removed: %w", err)
	}
	return g, nil
}

func (i *fakeIssuer) given() []string {
	i.mu.Lock()
	defer i.mu.Unlock()
	return slices.Clone(i.tokens)
}

func (i *fakeIssuer) seen() ([]string, []issueCall) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return slices.Clone(i.frees), slices.Clone(i.issues)
}

// lostWriter is an answer whose connection is gone: it cannot be flushed.
type lostWriter struct{ *httptest.ResponseRecorder }

func (lostWriter) FlushError() error { return errors.New("client gone") }

// body is a request as the webmail sends it, for a on its session; more changes it, a nil value
// removing the field.
func body(b, more map[string]any) map[string]any {
	for k, v := range more {
		if v == nil {
			delete(b, k)
		} else {
			b[k] = v
		}
	}
	return b
}

func createBody(more map[string]any) map[string]any {
	return body(map[string]any{"session": sessA, "client": "192.0.2.7", "early": earlyA, "code": codeA, "name": "Claude",
		"scopes": []string{"mail.search"}, "days": 30}, more)
}

// ceiling sets the ceiling of example.org.
func (f *fixture) ceiling(days int) {
	f.t.Helper()
	if _, _, _, err := f.store.ChangePolicy("example.org", func(p grant.Policy) grant.Policy { p.MaxDays = days; return p }); err != nil {
		f.t.Fatal(err)
	}
}

// sharesWithdrawn makes a grant of a reaching the shares, then writes the door of example.org
// without them and revokes nothing, as a renewal may meet between its reading of the grant and of
// the door. It returns the grant's identifier.
func (f *fixture) sharesWithdrawn() string {
	f.t.Helper()
	if _, _, _, err := f.store.ChangePolicy("example.org", func(p grant.Policy) grant.Policy { p.Shares = true; return p }); err != nil {
		f.t.Fatal(err)
	}
	_, g, err := f.store.Create(grant.Terms{Account: "acc-a", Address: "a@example.org", Name: "Partages",
		Scopes: []tools.Scope{tools.ScopeSearch}, Caps: grant.DefaultCaps, Shares: true}, []byte(asp), grant.Span(grant.DefaultLifetime))
	if err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, "door.json"), []byte(`{"version":2,"domains":[{"name":"example.org","max_days":365}]}`), 0o600); err != nil {
		f.t.Fatal(err)
	}
	return g.ID
}

func renewBody(id string, more map[string]any) map[string]any {
	return body(map[string]any{"session": sessA, "client": "192.0.2.7", "early": earlyA, "code": codeA, "id": id, "days": 10}, more)
}

// grantOf reads a grant from the store; nil when it is not there.
func (f *fixture) grantOf(id string) *grant.Grant {
	f.t.Helper()
	all, _, err := f.store.List()
	if err != nil {
		f.t.Fatal(err)
	}
	for _, g := range all {
		if g.ID == id {
			return g
		}
	}
	return nil
}

// pair checks an act's intention and result lines: one identifier, the webmail's, a's, from the
// browser's address.
func pair(t *testing.T, in, res audit.Event, action string) {
	t.Helper()
	for _, e := range []audit.Event{in, res} {
		if e.ID != in.ID || e.Action != action || e.Channel != audit.ChannelWebmail || e.IP != "192.0.2.7" || e.Account == nil ||
			*e.Account != (audit.Account{ID: "acc-a", Address: "a@example.org"}) || e.Admin != nil {
			t.Fatalf("%+v", e)
		}
	}
	if in.ID == "" || in.Phase != audit.PhaseIntention || res.Phase != audit.PhaseResult || in.Result != "" || in.Code != "" {
		t.Fatalf("%+v %+v", in, res)
	}
}

// refusedLine checks a result line refuses with code.
func refusedLine(t *testing.T, res audit.Event, code string) {
	t.Helper()
	result := audit.ResultRefused
	if code == CodeUnavailable {
		result = audit.ResultError
	}
	if res.Result != result || res.Code != code || res.Detail != refusals[code].text || res.Detail == "" {
		t.Fatalf("%+v", res)
	}
}

// A creation: the intention written, the door and the name checked, then the code sent with the
// provisional token, never asking to trust a device, the browser's address passed on; the session it
// opens is a's, by GetInfo; the grant is written for a, its token handed over once, the result
// written, and the session ended.
func TestCreate(t *testing.T) {
	f := newFixture(t, nil)
	w := f.post(PathCreate, createBody(nil))
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var out createAnswer
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	g, tok, err := f.store.Check(out.Token, mustAddr(t, "192.0.2.7"))
	if err != nil || g.ID != out.ID {
		t.Fatalf("the token does not open the grant: %v", err)
	}
	tok.Clear()
	if g.Account != "acc-a" || g.Address != "a@example.org" || g.Name != "Claude" || out.Name != "Claude" ||
		out.AppPassword != "MCP — Claude" || !out.Expires.Equal(g.Expires) || g.Expires.Sub(g.Created) != 30*day ||
		!slices.Equal(g.Scopes, []tools.Scope{tools.ScopeSearch}) || g.Caps != grant.DefaultCaps || g.AllowedFrom != "" {
		t.Fatalf("%+v %+v", out, g)
	}
	if got, want := f.steps.list(), []string{grantIntention, "free", "account", "login", "account", "issue", grantResult, "logout"}; !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
	calls, ended := f.login.seen()
	if len(calls) != 1 || calls[0] != (loginCall{"a@example.org", earlyA, codeA, "192.0.2.7", false}) || !slices.Equal(ended, []string{bornA}) {
		t.Fatalf("%+v %v", calls, ended)
	}
	frees, issues := f.issuer.seen()
	if !slices.Equal(frees, []string{"a@example.org acc-a Claude"}) || len(issues) != 1 || issues[0].session != bornA ||
		issues[0].ip != "192.0.2.7" || issues[0].r.Terms.Account != "acc-a" || issues[0].r.Terms.Address != "a@example.org" ||
		issues[0].r.Lifetime != 30*day {
		t.Fatalf("%v %+v", frees, issues)
	}
	// GetInfo: the current session, the provisional token (refused: it opens no session), then the
	// session the code opened, each with the browser's address.
	asked := f.mail.asked()
	if len(asked) != 3 || asked[0].token != sessA || asked[1].token != earlyA || asked[2].token != bornA {
		t.Fatalf("%+v", asked)
	}
	for _, q := range asked {
		if q.ip != "192.0.2.7" {
			t.Fatalf("%+v", asked)
		}
	}
	lines := f.lines()
	if len(lines) != 2 {
		t.Fatalf("%+v", lines)
	}
	in, res := lines[0], lines[1]
	pair(t, in, res, audit.ActionGrant)
	if *in.Grant != (audit.Grant{Name: "Claude"}) || in.Detail != "scopes mail.search; 0 folder(s), 0 excluded; 30 day(s); accepted from everywhere" {
		t.Fatalf("%+v", in)
	}
	if res.Result != audit.ResultOK || res.Code != "" || *res.Grant != (audit.Grant{ID: g.ID, Name: "Claude"}) || res.Detail != issue.Granted(g) {
		t.Fatalf("%+v", res)
	}
	if !strings.Contains(f.logs.String(), `"msg":"front: grant created","grant":"`+g.ID+`"`) {
		t.Fatal(f.logs)
	}
	if got := f.stored(); !slices.Equal(got, sorted(f.a1.ID, f.a2.ID, f.b1.ID, g.ID)) {
		t.Fatalf("%v", got)
	}
}

// The terms reach the issuer as asked: paths without their slashes at either end, the label by
// name, and the account the session's.
func TestCreateTerms(t *testing.T) {
	f := newFixture(t, nil)
	w := f.post(PathCreate, createBody(map[string]any{"scopes": []string{"mail.read", "mail.search"},
		"folders": []string{"/Inbox/Projets/", "Inbox"}, "exclude": []string{"Inbox/Vieux"}, "label": "Projet",
		"since": "2026-01-02", "window_days": 30, "days": 90, "allowed_from": "192.0.2.7/24"}))
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	_, issues := f.issuer.seen()
	r := issues[0].r
	if !slices.Equal(r.Folders, []string{"Inbox/Projets", "Inbox"}) || !slices.Equal(r.Exclude, []string{"Inbox/Vieux"}) ||
		r.Label != "Projet" || r.Lifetime != 90*day {
		t.Fatalf("%+v", r)
	}
	terms := r.Terms
	if !slices.Equal(terms.Scopes, []tools.Scope{tools.ScopeRead, tools.ScopeSearch}) || terms.Name != "Claude" ||
		!terms.Perimeter.Since.Equal(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)) || terms.Perimeter.Window != 30*day ||
		terms.AllowedFrom != "192.0.2.7/24" || terms.Caps != grant.DefaultCaps || terms.Account != "acc-a" || terms.Address != "a@example.org" {
		t.Fatalf("%+v", terms)
	}
	if in := f.lines()[0]; in.Detail != "scopes mail.read, mail.search; 2 folder(s), 1 excluded; a label; "+
		"since 2026-01-02, last 30 days; 90 day(s); accepted from 192.0.2.7/24" {
		t.Fatalf("%q", in.Detail)
	}
}

// A request out of shape is refused before anything: mailboxd is not asked, nothing is written. At
// their bounds, the requests reach mailboxd.
func TestActInvalid(t *testing.T) {
	f := newFixture(t, nil)
	for name, more := range map[string]map[string]any{
		"no provisional token":         {"early": nil},
		"provisional token with space": {"early": "0_ab cd"},
		"provisional token too long":   {"early": strings.Repeat("e", maxSession+1)},
		"no code":                      {"code": nil},
		"empty code":                   {"code": ""},
		"code too long":                {"code": strings.Repeat("a", maxCode+1)},
		"code with a space":            {"code": "421 337"},
		"code with a dash":             {"code": "421-337"},
		"code with a slash":            {"code": "421/337"},
		"code with a colon":            {"code": "421:337"},
		"code with an at":              {"code": "421@337"},
		"code with a bracket":          {"code": "421[337"},
		"code with a backquote":        {"code": "421`337"},
		"code with a brace":            {"code": "421{337"},
		"code not ASCII":               {"code": "４２１３３７"},
		"code with a newline":          {"code": "421337\n"},
		"code not a string":            {"code": 421337},
		"a trusted device":             {"trust": true},
		"a device to trust":            {"deviceTrusted": true},
		"an account named":             {"account": "b@example.org"},
		"no name":                      {"name": nil},
		"name with a control":          {"name": "Cl\u0007aude"},
		"name with a space at its end": {"name": "Claude "},
		"no scope":                     {"scopes": nil},
		"unknown scope":                {"scopes": []string{"mail.send"}},
		"no days":                      {"days": nil},
		"days 0":                       {"days": 0},
		"days negative":                {"days": -1},
		"days past the bound":          {"days": maxDays + 1},
		"days that wrap to none":       {"days": 1 << 48},
		"days that wrap to one":        {"days": 1<<48 + 1},
		"days as text":                 {"days": "30"},
		"window negative":              {"window_days": -1},
		"window past the bound":        {"window_days": issue.MaxWindowDays + 1},
		"since unreadable":             {"since": "02/01/2026"},
		"since with a time":            {"since": "2026-01-02T00:00:00Z"},
		"a folder empty":               {"folders": []string{""}},
		"a folder of slashes":          {"folders": []string{"//"}},
		"an excluded folder empty":     {"exclude": []string{"/"}},
		"allowed from a name":          {"allowed_from": "front"},
	} {
		if w := f.post(PathCreate, createBody(more)); w.Code != http.StatusBadRequest || w.Body.String() != `{"error":"invalid"}`+"\n" {
			t.Errorf("create, %s: %d %s", name, w.Code, w.Body)
		}
	}
	for name, more := range map[string]map[string]any{
		"no id":                  {"id": nil},
		"id in capitals":         {"id": strings.ToUpper(f.a1.ID)},
		"no days":                {"days": nil},
		"days 0":                 {"days": 0},
		"days past the bound":    {"days": maxDays + 1},
		"days that wrap to none": {"days": 1 << 48},
		"days that wrap to one":  {"days": 1<<48 + 1},
		"no code":                {"code": nil},
		"code too long":          {"code": strings.Repeat("a", maxCode+1)},
		"code with a space":      {"code": "421 337"},
		"no provisional token":   {"early": nil},
		"a trusted device":       {"trust": true},
		"an end date":            {"expires": "2027-01-01T00:00:00Z"},
		"a name":                 {"name": "A1"},
	} {
		if w := f.post(PathRenew, renewBody(f.a1.ID, more)); w.Code != http.StatusBadRequest || w.Body.String() != `{"error":"invalid"}`+"\n" {
			t.Errorf("renew, %s: %d %s", name, w.Code, w.Body)
		}
	}
	if len(f.mail.asked()) != 0 || len(f.steps.list()) != 0 || len(f.lines()) != 0 {
		t.Fatalf("asked or written: %v %v", f.steps.list(), f.lines())
	}
	if g := f.grantOf(f.a1.ID); !g.Expires.Equal(f.a1.Expires) {
		t.Fatal("renewed")
	}
	// At their bounds.
	long := strings.Repeat("Zz09", maxCode/4)
	if w := f.post(PathCreate, createBody(map[string]any{"code": long, "days": maxDays, "window_days": issue.MaxWindowDays})); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := f.post(PathRenew, renewBody(f.a1.ID, map[string]any{"code": "7", "days": maxDays})); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if calls, _ := f.login.seen(); len(calls) != 2 || calls[0].code != long || calls[1].code != "7" {
		t.Fatalf("%+v", calls)
	}
}

// Each refusal of a creation: its code and status, the result line that says it, the code sent only
// once the door and the name are checked, and the session the code opened ended whatever happens.
// An error that quotes a session, the provisional token or the code has them masked in the log.
func TestCreateRefused(t *testing.T) {
	quoting := "connection reset; provisional " + earlyA + ", session " + sessA + ", code " + codeA
	masked := "connection reset; provisional [session], session [session], code [code]"
	issued := []string{"account", "login", "account", "issue", grantResult, "logout"}
	for _, c := range []struct {
		name   string
		set    func(f *fixture)
		status int
		code   string
		steps  []string // after the intention and Free
		log    string
	}{
		{"door closed", func(f *fixture) { f.issuer.free = fmt.Errorf("x: %w", grant.ErrDoorClosed) }, 403, CodeDoorClosed,
			[]string{grantResult}, ""},
		{"name taken", func(f *fixture) { f.issuer.free = fmt.Errorf("x: %w", grant.ErrNameTaken) }, 409, CodeNameTaken,
			[]string{grantResult}, ""},
		{"files unreadable", func(f *fixture) { f.issuer.free = fmt.Errorf("x: %w", issue.ErrUnreadable) }, 503, CodeUnavailable,
			[]string{grantResult}, `"msg":"front: the grant cannot be checked","error":"x: `},
		{"code refused", func(f *fixture) {
			f.login.err = fmt.Errorf("%w: zimbra : account.TWO_FACTOR_AUTH_FAILED", mail.ErrCredentials)
		}, 403, CodeCodeRefused, []string{"account", "login", grantResult}, `"msg":"front: code refused by mailboxd","from":"192.0.2.7"`},
		{"provisional token expired", func(f *fixture) { f.login.err = fmt.Errorf("%w: zimbra : service.AUTH_EXPIRED", mail.ErrSession) },
			403, CodeProvisionalExpired, []string{"account", "login", grantResult}, `"msg":"front: provisional token refused","from":"192.0.2.7"`},
		{"password expired", func(f *fixture) { f.login.err = mail.ErrPasswordExpired }, 403, CodePasswordExpired,
			[]string{"account", "login", grantResult}, `"msg":"front: the password must be changed","from":"192.0.2.7"`},
		{"password to change", func(f *fixture) { f.login.err = &mail.PasswordReset{Token: bornA} }, 403, CodePasswordExpired,
			[]string{"account", "login", grantResult}, `"msg":"front: the password must be changed","from":"192.0.2.7"`},
		{"second step fails", func(f *fixture) { f.login.err = errors.New(quoting) }, 503, CodeUnavailable,
			[]string{"account", "login", grantResult}, `"msg":"front: second step failed","from":"192.0.2.7","error":"` + masked + `"`},
		{"session opened unreadable", func(f *fixture) { delete(f.mail.accounts, bornA) }, 503, CodeUnavailable,
			[]string{"account", "login", "account", grantResult, "logout"}, `"msg":"front: GetInfo of the second step failed","from":"192.0.2.7","error":"GetInfo : `},
		{"session opened of another account", func(f *fixture) { f.mail.accounts[bornA] = account{"acc-b", "b@example.org"} }, 400, CodeInvalid,
			[]string{"account", "login", "account", alertLine, grantResult, "logout"}, `"msg":"front: alarm","alarm":"front_reauth_other_account","from":"192.0.2.7"`},
		{"folder not found", func(f *fixture) { f.issuer.err = fmt.Errorf("x: %w", issue.ErrFolderNotFound) }, 422, CodeFolderNotFound, issued, ""},
		{"folder outside", func(f *fixture) { f.issuer.err = fmt.Errorf("x: %w", issue.ErrFolderOutside) }, 422, CodeFolderOutside, issued, ""},
		{"perimeter empty", func(f *fixture) { f.issuer.err = fmt.Errorf("x: %w", issue.ErrPerimeterEmpty) }, 422, CodePerimeterEmpty, issued, ""},
		{"label not found", func(f *fixture) { f.issuer.err = fmt.Errorf("x: %w", issue.ErrLabelNotFound) }, 422, CodeLabelNotFound, issued, ""},
		{"label unsearchable", func(f *fixture) { f.issuer.err = fmt.Errorf("x: %w", core.ErrLabelNotSearchable) }, 422, CodeLabelUnsearchable, issued, ""},
		{"too many application passwords", func(f *fixture) { f.issuer.err = fmt.Errorf("x: %w", mail.ErrTooManyAppPasswords) }, 422,
			CodeTooManyAppPasswords, issued, ""},
		{"terms refused by the store", func(f *fixture) { f.issuer.err = fmt.Errorf("x: %w", grant.ErrInvalid) }, 400, CodeInvalid, issued, ""},
		{"a fresh leftover", func(f *fixture) { f.issuer.err = fmt.Errorf("x: %w", issue.ErrBusy) }, 409, CodeBusy, issued, ""},
		{"door closed meanwhile", func(f *fixture) { f.issuer.err = fmt.Errorf("x: %w", grant.ErrDoorClosed) }, 403, CodeDoorClosed, issued, ""},
		{"over the ceiling", func(f *fixture) { f.issuer.err = fmt.Errorf("x: %w", grant.ErrOverCeiling) }, 422, CodeLifetimeOverCeiling, issued, ""},
		{"shares forbidden", func(f *fixture) { f.issuer.err = fmt.Errorf("x: %w", grant.ErrSharesForbidden) }, 403, CodeSharesForbidden, issued, ""},
		{"name taken meanwhile", func(f *fixture) { f.issuer.err = fmt.Errorf("x: %w", grant.ErrNameTaken) }, 409, CodeNameTaken, issued, ""},
		{"issue fails", func(f *fixture) { f.issuer.err = errors.New(quoting + ", opened " + bornA) }, 503, CodeUnavailable, issued,
			`"msg":"front: the grant cannot be written","error":"` + masked + `, opened [session]"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, nil)
			c.set(f)
			w := f.post(PathCreate, createBody(nil))
			if w.Code != c.status || w.Body.String() != `{"error":"`+c.code+`"}`+"\n" {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if got, want := f.steps.list(), append([]string{grantIntention, "free"}, c.steps...); !slices.Equal(got, want) {
				t.Fatalf("%v", got)
			}
			lines := f.lines()
			in, res := lines[0], lines[len(lines)-1]
			pair(t, in, res, audit.ActionGrant)
			refusedLine(t, res, c.code)
			if *res.Grant != (audit.Grant{Name: "Claude"}) {
				t.Fatalf("%+v", res.Grant)
			}
			if len(lines) == 3 {
				if al := lines[1]; al.Action != audit.ActionAlert || al.Code != AlertReauthOtherAccount || al.IP != "192.0.2.7" ||
					*al.Account != (audit.Account{ID: "acc-a", Address: "a@example.org"}) || al.Channel != audit.ChannelWebmail {
					t.Fatalf("%+v", al)
				}
			}
			calls, ended := f.login.seen()
			for _, call := range calls {
				if call.trust || call.ip != "192.0.2.7" || call.provisional != earlyA || call.code != codeA {
					t.Fatalf("%+v", call)
				}
			}
			if slices.Contains(c.steps, "logout") != slices.Equal(ended, []string{bornA}) || len(ended) > 1 {
				t.Fatalf("ended: %v", ended)
			}
			if got := f.stored(); !slices.Equal(got, sorted(f.a1.ID, f.a2.ID, f.b1.ID)) {
				t.Fatalf("written: %v", got)
			}
			if !strings.Contains(f.logs.String(), c.log) {
				t.Fatalf("not logged: %s\n%s", c.log, f.logs)
			}
		})
	}
}

// A token that cannot be handed to the webmail: the grant is removed, the result an error that says
// so, and the session ended. When the grant cannot be removed, or its removal cannot be checked,
// the result says how to remove it.
func TestCreateNotHandedOver(t *testing.T) {
	for name, c := range map[string]struct {
		set       func(f *fixture)
		held, out bool // the result says it is held; it is still in the store
	}{
		"removed":          {func(*fixture) {}, false, false},
		"not removed":      {func(f *fixture) { f.issuer.keep = true }, true, true},
		"store unreadable": {func(f *fixture) { f.fs.list = errors.New("grants: EIO") }, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, nil)
			c.set(f)
			raw, err := json.Marshal(createBody(nil))
			if err != nil {
				t.Fatal(err)
			}
			f.h.ServeHTTP(lostWriter{httptest.NewRecorder()}, httptest.NewRequest(http.MethodPost, "http://front"+PathCreate, bytes.NewReader(raw)))
			lines := f.lines()
			if len(lines) != 2 {
				t.Fatalf("%+v", lines)
			}
			res := lines[1]
			pair(t, lines[0], res, audit.ActionGrant)
			id := res.Grant.ID
			detail := "the token could not be handed to the webmail; the grant is removed"
			if c.held {
				detail = "the token could not be handed to the webmail, and the grant could not be removed: mcp revoke --id " + id
			}
			if res.Result != audit.ResultError || res.Code != CodeUnavailable || id == "" || res.Grant.Name != "Claude" || res.Detail != detail {
				t.Fatalf("%+v", res)
			}
			want := sorted(f.a1.ID, f.a2.ID, f.b1.ID)
			if c.out {
				want = sorted(f.a1.ID, f.a2.ID, f.b1.ID, id)
			}
			if got := f.stored(); !slices.Equal(got, want) {
				t.Fatalf("%v", got)
			}
			if _, ended := f.login.seen(); !slices.Equal(ended, []string{bornA}) || len(f.issuer.given()) != 1 {
				t.Fatalf("%v", ended)
			}
			if !strings.Contains(f.logs.String(), `"msg":"front: the token could not be handed to the webmail","grant":"`+id+`","error":"`) {
				t.Fatal(f.logs)
			}
		})
	}
}

// One act at a time per account: while a creation of a waits for mailboxd, another creation or a
// renewal for a is busy, before anything is written; b is not. Once it ends, a may act again, after
// a refusal as after a grant.
func TestActBusy(t *testing.T) {
	f := newFixture(t, nil)
	hold := make(chan struct{})
	f.login.hold = map[string]chan struct{}{"a@example.org": hold}
	f.login.entered = make(chan struct{}, 1)
	raw, err := json.Marshal(createBody(nil))
	if err != nil {
		t.Fatal(err)
	}
	first := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "http://front"+PathCreate, bytes.NewReader(raw)))
		first <- w
	}()
	<-f.login.entered
	written := len(f.lines())
	for _, w := range []*httptest.ResponseRecorder{
		f.post(PathCreate, createBody(map[string]any{"name": "Deux"})),
		f.post(PathRenew, renewBody(f.a1.ID, nil)),
	} {
		if w.Code != http.StatusConflict || w.Body.String() != `{"error":"busy"}`+"\n" {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	if frees, _ := f.issuer.seen(); len(f.lines()) != written || len(frees) != 1 {
		t.Fatalf("written while busy: %v %v", f.lines(), frees)
	}
	if w := f.post(PathCreate, createBody(map[string]any{"session": sessB, "early": earlyB, "name": "B2"})); w.Code != http.StatusOK {
		t.Fatalf("b held by a: %d %s", w.Code, w.Body)
	}
	close(hold)
	w := <-first
	f.bodies = append(f.bodies, w.Body.String())
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	f.login.mu.Lock()
	f.login.hold, f.login.err = nil, mail.ErrCredentials
	f.login.mu.Unlock()
	if w := f.post(PathCreate, createBody(map[string]any{"name": "Trois"})); w.Code != http.StatusForbidden {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	f.login.mu.Lock()
	f.login.err = nil
	f.login.mu.Unlock()
	if w := f.post(PathRenew, renewBody(f.a1.ID, nil)); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// An intention that cannot be written: nothing is done, the code is not sent, and the webmail is
// told unavailable.
func TestActAuditFails(t *testing.T) {
	f := newFixture(t, failingAudit{})
	for _, w := range []*httptest.ResponseRecorder{f.post(PathCreate, createBody(nil)), f.post(PathRenew, renewBody(f.a1.ID, nil))} {
		if w.Code != http.StatusServiceUnavailable || w.Body.String() != `{"error":"unavailable"}`+"\n" {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	if got := f.steps.list(); !slices.Equal(got, []string{grantIntention, renewIntention}) {
		t.Fatalf("%v", got)
	}
	if g := f.grantOf(f.a1.ID); !g.Expires.Equal(f.a1.Expires) || len(f.stored()) != 3 {
		t.Fatal("written")
	}
	for _, action := range []string{audit.ActionGrant, audit.ActionRenew} {
		if want := `"msg":"front: intention not written to the audit log; nothing is done","action":"` + action + `","error":"audit: disk full"`; !strings.Contains(f.logs.String(), want) {
			t.Fatalf("not logged: %s\n%s", want, f.logs)
		}
	}
}

// resultLost writes the intentions, not the results.
type resultLost struct{ Recorder }

func (r resultLost) Record(e audit.Event) error {
	if e.Phase == audit.PhaseResult {
		return errors.New("audit: disk full")
	}
	return r.Recorder.Record(e)
}

// A result that cannot be written does not undo the act: the token was handed over, the end moved.
// The process log says the line is missing.
func TestActResultLost(t *testing.T) {
	f := newFixture(t, nil)
	f.h = Handler(API{Mail: f.mail, Store: f.fs, Forget: func(string) {}, Issuer: f.issuer, Login: f.login, IDs: f.ids,
		Audit: resultLost{f.h.(*api).Audit}, Log: f.h.(*api).Log})
	if w := f.post(PathCreate, createBody(nil)); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := f.post(PathRenew, renewBody(f.a1.ID, nil)); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for _, action := range []string{audit.ActionGrant, audit.ActionRenew} {
		if want := `"msg":"front: result not written to the audit log","action":"` + action + `","result":"ok","code":"","error":"audit: disk full"`; !strings.Contains(f.logs.String(), want) {
			t.Fatalf("not logged: %s\n%s", want, f.logs)
		}
	}
	if len(f.stored()) != 4 || f.grantOf(f.a1.ID).Expires.Equal(f.a1.Expires) {
		t.Fatal("undone")
	}
}

// The session the second step opened is ended in a call of its own, which the request's end does
// not cut, bounded in time; an end that fails is said in the log, the session masked.
func TestActSessionEnded(t *testing.T) {
	f := newFixture(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.issuer.during, f.issuer.err = cancel, context.Canceled
	f.login.endErr = errors.New("EndSession of " + bornA + " failed")
	raw, err := json.Marshal(createBody(nil))
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "http://front"+PathCreate, bytes.NewReader(raw)).WithContext(ctx))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	f.login.mu.Lock()
	ended, errs, left := slices.Clone(f.login.ended), slices.Clone(f.login.endCtx), slices.Clone(f.login.endLeft)
	f.login.mu.Unlock()
	if !slices.Equal(ended, []string{bornA}) || errs[0] != nil || left[0] <= 0 || left[0] > issue.CleanupTime {
		t.Fatalf("%v %v %v", ended, errs, left)
	}
	if want := `"msg":"front: the session of the second step could not be ended","error":"EndSession of [session] failed"`; !strings.Contains(f.logs.String(), want) {
		t.Fatalf("not logged: %s\n%s", want, f.logs)
	}
}

// A renewal: the intention written, the grant's state and door checked, the code sent as for a
// creation, the session it opens checked to be a's; the end moved, nothing else, the result written
// and the session ended.
func TestRenew(t *testing.T) {
	f := newFixture(t, nil)
	if err := f.store.Touch(f.a1.ID, mustAddr(t, "198.51.100.4")); err != nil {
		t.Fatal(err)
	}
	before := f.grantOf(f.a1.ID)
	start := time.Now().UTC().Truncate(time.Second)
	w := f.post(PathRenew, renewBody(f.a1.ID, nil))
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var out renewAnswer
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	after := f.grantOf(f.a1.ID)
	if out.ID != f.a1.ID || !out.Expires.Equal(after.Expires) || after.Expires.Before(start.Add(10*day)) ||
		after.Expires.After(time.Now().Add(10*day)) || !after.Created.Equal(before.Created) || after.Name != before.Name ||
		!slices.Equal(after.Scopes, before.Scopes) || after.Caps != before.Caps || !after.LastUsed.Equal(before.LastUsed) ||
		after.LastFrom != before.LastFrom || after.Dead != "" {
		t.Fatalf("%+v\n%+v\n%+v", out, before, after)
	}
	if got, want := f.steps.list(), []string{renewIntention, "account", "login", "account", renewResult, "logout"}; !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
	calls, ended := f.login.seen()
	if len(calls) != 1 || calls[0] != (loginCall{"a@example.org", earlyA, codeA, "192.0.2.7", false}) || !slices.Equal(ended, []string{bornA}) {
		t.Fatalf("%+v %v", calls, ended)
	}
	asked := f.mail.asked()
	if len(asked) != 3 || asked[0].token != sessA || asked[1].token != earlyA || asked[2].token != bornA ||
		asked[1].ip != "192.0.2.7" || asked[2].ip != "192.0.2.7" {
		t.Fatalf("%+v", asked)
	}
	lines := f.lines()
	if len(lines) != 2 {
		t.Fatalf("%+v", lines)
	}
	in, res := lines[0], lines[1]
	pair(t, in, res, audit.ActionRenew)
	if *in.Grant != (audit.Grant{ID: f.a1.ID, Name: "A1"}) || in.Detail != "10 day(s); end until then "+before.Expires.UTC().Format(issue.DateFormat) {
		t.Fatalf("%+v", in)
	}
	if res.Result != audit.ResultOK || *res.Grant != *in.Grant || res.Detail != "end "+after.Expires.UTC().Format(issue.DateFormat) {
		t.Fatalf("%+v", res)
	}
	if !strings.Contains(f.logs.String(), `"msg":"front: grant renewed","grant":"`+f.a1.ID+`"`) {
		t.Fatal(f.logs)
	}
}

// Each refusal of a renewal: a grant the account does not have, unknown or another's, is not
// found, the other's raising an alert, before any line of the act; a grant past its end or dead, or
// behind a closed door, is refused before the code is sent; what the store finds under its lock
// after the code is refused as well. The end does not move, and a session the code opened is ended.
func TestRenewRefused(t *testing.T) {
	sent := []string{renewIntention, "account", "login", "account", renewResult, "logout"}
	for _, c := range []struct {
		name   string
		set    func(f *fixture) string // the identifier to renew
		status int
		code   string
		steps  []string
		log    string
	}{
		{"unknown", func(f *fixture) string {
			if _, err := f.store.Revoke(f.a2.ID); err != nil {
				f.t.Fatal(err)
			}
			return f.a2.ID
		}, 404, CodeGrantNotFound, nil, `"msg":"front: no grant to renew","grant":"`},
		{"another account's", func(f *fixture) string { return f.b1.ID }, 404, CodeGrantNotFound, []string{alertLine},
			`"msg":"front: alarm","alarm":"front_other_account","grant":"`},
		{"grants unreadable", func(f *fixture) string { f.fs.list = errors.New("grants: EIO"); return f.a1.ID }, 503, CodeUnavailable, nil,
			`"msg":"front: the grants cannot be read","error":"grants: EIO"`},
		{"past its end", func(f *fixture) string { f.now = f.a1.Expires; return f.a1.ID }, 409, CodeNotLive,
			[]string{renewIntention, renewResult}, ""},
		{"dead", func(f *fixture) string {
			if err := f.store.MarkDead(f.a1.ID, grant.DeadRefused); err != nil {
				f.t.Fatal(err)
			}
			return f.a1.ID
		}, 409, CodeNotLive, []string{renewIntention, renewResult}, ""},
		{"door closed", func(f *fixture) string { f.closeByHand(); return f.a1.ID }, 403, CodeDoorClosed,
			[]string{renewIntention, renewResult}, ""},
		{"of an earlier activation", func(f *fixture) string { f.activatedAgain(); return f.a1.ID }, 409, CodeNotLive,
			[]string{renewIntention, renewResult}, ""},
		// The ceiling lowered: the ten days asked go past it; or the grant is past it already.
		{"over the ceiling", func(f *fixture) string { f.ceiling(5); return f.a1.ID }, 422, CodeLifetimeOverCeiling,
			[]string{renewIntention, renewResult}, ""},
		{"past the ceiling", func(f *fixture) string { f.ceiling(1); f.now = f.now.Add(72 * time.Hour); return f.a1.ID }, 409, CodeNotLive,
			[]string{renewIntention, renewResult}, ""},
		{"shares withdrawn", func(f *fixture) string { return f.sharesWithdrawn() }, 403, CodeSharesForbidden,
			[]string{renewIntention, renewResult}, ""},
		{"account closed", func(f *fixture) string {
			if _, err := f.store.CloseAccount("acc-a", "a@example.org"); err != nil {
				f.t.Fatal(err)
			}
			return f.a1.ID
		}, 404, CodeGrantNotFound, nil, ""}, // revoked by the closure: nothing to renew
		{"door unreadable", func(f *fixture) string { f.fs.door = errors.New("door.json: EIO"); return f.a1.ID }, 503, CodeUnavailable,
			[]string{renewIntention, renewResult}, `"msg":"front: the door cannot be read","error":"door.json: EIO"`},
		{"code refused", func(f *fixture) string { f.login.err = mail.ErrCredentials; return f.a1.ID }, 403, CodeCodeRefused,
			[]string{renewIntention, "account", "login", renewResult}, ""},
		{"session opened of another account", func(f *fixture) string {
			f.mail.accounts[bornA] = account{"acc-b", "b@example.org"}
			return f.a1.ID
		}, 400, CodeInvalid, []string{renewIntention, "account", "login", "account", alertLine, renewResult, "logout"}, ""},
		{"gone meanwhile", func(f *fixture) string { f.fs.renew = grant.ErrNotFound; return f.a1.ID }, 404, CodeGrantNotFound, sent, ""},
		{"another account's meanwhile", func(f *fixture) string { f.fs.renew = grant.ErrOtherAccount; return f.a1.ID }, 404, CodeGrantNotFound, sent, ""},
		{"dead meanwhile", func(f *fixture) string { f.fs.renew = grant.ErrNotLive; return f.a1.ID }, 409, CodeNotLive, sent, ""},
		{"door closed meanwhile", func(f *fixture) string { f.fs.renew = grant.ErrDoorClosed; return f.a1.ID }, 403, CodeDoorClosed, sent, ""},
		{"over the ceiling meanwhile", func(f *fixture) string { f.fs.renew = grant.ErrOverCeiling; return f.a1.ID }, 422,
			CodeLifetimeOverCeiling, sent, ""},
		{"shares withdrawn meanwhile", func(f *fixture) string { f.fs.renew = grant.ErrSharesForbidden; return f.a1.ID }, 403,
			CodeSharesForbidden, sent, ""},
		{"store fails", func(f *fixture) string { f.fs.renew = errors.New("grants: EROFS"); return f.a1.ID }, 503, CodeUnavailable, sent,
			`"msg":"front: the grant cannot be renewed","grant":"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, nil)
			id := c.set(f)
			before := f.grantOf(id)
			w := f.post(PathRenew, renewBody(id, nil))
			if w.Code != c.status || w.Body.String() != `{"error":"`+c.code+`"}`+"\n" {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if got := f.steps.list(); !slices.Equal(got, c.steps) {
				t.Fatalf("%v", got)
			}
			if after := f.grantOf(id); before != nil && !after.Expires.Equal(before.Expires) {
				t.Fatal("renewed")
			}
			lines := f.lines()
			switch {
			case len(c.steps) == 0:
				if len(lines) != 0 {
					t.Fatalf("%+v", lines)
				}
			case c.steps[0] == alertLine:
				if len(lines) != 1 || lines[0].Code != AlertOtherAccount || *lines[0].Grant != (audit.Grant{ID: id}) ||
					*lines[0].Account != (audit.Account{ID: "acc-a", Address: "a@example.org"}) {
					t.Fatalf("%+v", lines)
				}
			default:
				in, res := lines[0], lines[len(lines)-1]
				pair(t, in, res, audit.ActionRenew)
				refusedLine(t, res, c.code)
				if *res.Grant != (audit.Grant{ID: id, Name: before.Name}) {
					t.Fatalf("%+v", res.Grant)
				}
				if len(lines) == 3 && lines[1].Code != AlertReauthOtherAccount {
					t.Fatalf("%+v", lines[1])
				}
			}
			calls, ended := f.login.seen()
			for _, call := range calls {
				if call.trust || call.ip != "192.0.2.7" {
					t.Fatalf("%+v", call)
				}
			}
			if slices.Contains(c.steps, "logout") != slices.Equal(ended, []string{bornA}) || len(ended) > 1 {
				t.Fatalf("ended: %v", ended)
			}
			if !strings.Contains(f.logs.String(), c.log) {
				t.Fatalf("not logged: %s\n%s", c.log, f.logs)
			}
		})
	}
}

// A token presented as provisional that opens a session: the user's own, one an administrator opened
// as the user, or another account's. GetInfo answers it: it is refused there, before the second step,
// with an alert, then provisional_expired, so that the webmail asks the password again; nothing
// written, no session ended. Login would refuse it as well (fakeLogin does, as zimbra.Store does),
// but without the alert. A token GetInfo cannot judge is unavailable; a second step that answers the
// token it was given back, as mailboxd does with a session, is refused with the alert.
func TestNotProvisional(t *testing.T) {
	const opens = "the provisional token presented opens a session: no second step, nothing is written"
	const echoed = "the second step gave back the provisional token presented: nothing is written"
	for _, act := range []struct {
		name, path     string
		start          []string // the steps before the second step
		result, action string
	}{
		{"create", PathCreate, []string{grantIntention, "free"}, grantResult, audit.ActionGrant},
		{"renew", PathRenew, []string{renewIntention}, renewResult, audit.ActionRenew},
	} {
		for _, c := range []struct {
			name   string
			early  string
			set    func(f *fixture)
			status int
			code   string
			steps  []string // after the start
			detail string   // the alert's; "": none
			log    string
		}{
			{"the current session", sessA, nil, 403, CodeProvisionalExpired, []string{"account", alertLine, act.result}, opens,
				`"msg":"front: alarm","alarm":"front_not_provisional","from":"192.0.2.7"`},
			{"a session opened as the user", sessAs, func(f *fixture) { f.mail.accounts[sessAs] = account{"acc-a", "a@example.org"} },
				403, CodeProvisionalExpired, []string{"account", alertLine, act.result}, opens,
				`"msg":"front: alarm","alarm":"front_not_provisional","from":"192.0.2.7"`},
			{"another account's session", sessB, nil, 403, CodeProvisionalExpired, []string{"account", alertLine, act.result}, opens,
				`"msg":"front: alarm","alarm":"front_not_provisional","from":"192.0.2.7"`},
			{"GetInfo cannot judge it", earlyA, func(f *fixture) {
				f.mail.errs = map[string]error{earlyA: errors.New("connection reset; provisional " + earlyA)}
			}, 503, CodeUnavailable, []string{"account", act.result}, "",
				`"msg":"front: the provisional token could not be checked","from":"192.0.2.7","error":"GetInfo : connection reset; provisional [session]"`},
			{"the second step answers it back", earlyA, func(f *fixture) { f.login.born["a@example.org"] = earlyA },
				403, CodeProvisionalExpired, []string{"account", "login", alertLine, act.result}, echoed,
				`"msg":"front: alarm","alarm":"front_not_provisional","from":"192.0.2.7"`},
		} {
			t.Run(act.name+"/"+c.name, func(t *testing.T) {
				f := newFixture(t, nil)
				if c.set != nil {
					c.set(f)
				}
				before := f.grantOf(f.a1.ID)
				var w *httptest.ResponseRecorder
				if act.path == PathCreate {
					w = f.post(PathCreate, createBody(map[string]any{"early": c.early}))
				} else {
					w = f.post(PathRenew, renewBody(f.a1.ID, map[string]any{"early": c.early}))
				}
				if w.Code != c.status || w.Body.String() != `{"error":"`+c.code+`"}`+"\n" {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
				if got, want := f.steps.list(), append(slices.Clone(act.start), c.steps...); !slices.Equal(got, want) {
					t.Fatalf("%v", got)
				}
				calls, ended := f.login.seen()
				if len(ended) != 0 || slices.Contains(c.steps, "login") != (len(calls) == 1) || len(calls) > 1 {
					t.Fatalf("%+v %v", calls, ended)
				}
				if asked := f.mail.asked(); len(asked) != 2 || asked[0].token != sessA || asked[1].token != c.early || asked[1].ip != "192.0.2.7" {
					t.Fatalf("%+v", asked)
				}
				if got := f.stored(); !slices.Equal(got, sorted(f.a1.ID, f.a2.ID, f.b1.ID)) {
					t.Fatalf("written: %v", got)
				}
				if after := f.grantOf(f.a1.ID); !after.Expires.Equal(before.Expires) {
					t.Fatal("renewed")
				}
				if _, issues := f.issuer.seen(); len(issues) != 0 {
					t.Fatalf("%+v", issues)
				}
				lines := f.lines()
				in, res := lines[0], lines[len(lines)-1]
				pair(t, in, res, act.action)
				refusedLine(t, res, c.code)
				switch {
				case c.detail == "" && len(lines) != 2:
					t.Fatalf("%+v", lines)
				case c.detail != "":
					if len(lines) != 3 {
						t.Fatalf("%+v", lines)
					}
					if al := lines[1]; al.Action != audit.ActionAlert || al.Code != AlertNotProvisional || al.Detail != c.detail ||
						al.IP != "192.0.2.7" || al.Channel != audit.ChannelWebmail || al.Grant != nil ||
						*al.Account != (audit.Account{ID: "acc-a", Address: "a@example.org"}) {
						t.Fatalf("%+v", al)
					}
				}
				if !strings.Contains(f.logs.String(), c.log) {
					t.Fatalf("not logged: %s\n%s", c.log, f.logs)
				}
			})
		}
	}
}
