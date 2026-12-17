// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build unix

package modules

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// fakeCore names the accounts of gateway tokens: token-1… opens testAccount, token-2 another account;
// the core refuses dead, and does not answer for any other.
type fakeCore struct{}

func (fakeCore) Account(_ context.Context, token string) (string, string, error) {
	switch {
	case strings.HasPrefix(token, "token-1"):
		return testAccount, "User@Example.org", nil
	case token == "token-2":
		return "acc-2", "other@example.org", nil
	case token == "dead":
		return "", "", core.ErrSession
	}
	return "", "", errors.New("the core is down")
}

// lines is an audit log in memory; down, it writes nothing.
type lines struct {
	written []audit.Event
	down    bool
}

func (l *lines) Record(e audit.Event) error {
	if l.down {
		return errors.New("disk full")
	}
	l.written = append(l.written, e)
	return nil
}

// frontWorld is the world with the webmail's routes of the Go core.
type frontWorld struct {
	*world
	front *Front
	audit *lines
	ids   *opaque.Sealer
}

func newFrontWorld(t *testing.T) *frontWorld {
	t.Helper()
	w := newWorld(t)
	ids, err := opaque.New(bytes.Repeat([]byte{7}, opaque.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	fw := &frontWorld{world: w, audit: &lines{}, ids: ids}
	fw.front, err = NewFront(FrontConfig{Tickets: w.tickets, Judge: w.judge, Core: fakeCore{}, IDs: ids,
		Audit: fw.audit, Alert: w.alert, Log: discard, Proposals: NewProposals(func() time.Time { return w.now }),
		Now: func() time.Time { return w.now }})
	if err != nil {
		t.Fatal(err)
	}
	return fw
}

// post sends a request of the webmail, a value or its JSON as a string: it gives the status, the
// code of a refusal, and the answer.
func (fw *frontWorld) post(path string, body any) (int, string, map[string]any) {
	fw.t.Helper()
	raw, ok := body.(string)
	if !ok {
		b, err := json.Marshal(body)
		if err != nil {
			fw.t.Fatal(err)
		}
		raw = string(b)
	}
	rec := httptest.NewRecorder()
	fw.front.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(raw)))
	c := code(fw.t, rec)
	var out map[string]any
	if rec.Code == http.StatusOK {
		if rec.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			fw.t.Fatalf("answer %q", rec.Body)
		}
	}
	return rec.Code, c, out
}

type obj = map[string]any

// A session opens with a gateway token, of the account the core names; a refresh keeps a token of
// that account alone: another's ends the session, with an alert. A token the core refuses is
// unauthenticated; a core that does not answer, unavailable.
func TestFrontSessions(t *testing.T) {
	fw := newFrontWorld(t)
	st, c, out := fw.post(PathSessions, obj{"token": "token-1b"})
	s, _ := out["session"].(string)
	if st != 200 || len(out) != 1 || len(s) != 43 {
		t.Fatalf("witness: %d %s %v", st, c, out)
	}
	ask := obj{"session": s, "module": testModule, "purpose": "panel"}
	if st, c, _ := fw.post(PathTickets, ask); st != 200 {
		t.Fatalf("witness, a ticket: %d %s", st, c)
	}
	if st, c, _ := fw.post(PathSessionRefresh, obj{"session": s, "token": "token-1c"}); st != 200 {
		t.Fatalf("refresh: %d %s", st, c)
	}
	if _, _, token, _ := fw.tickets.Session(s); token != "token-1c" {
		t.Fatalf("the token kept: %q", token)
	}
	if st, c, _ := fw.post(PathSessionRefresh, obj{"session": s, "token": "token-2"}); st != 401 ||
		c != tools.CodeUnauthenticated {
		t.Fatalf("another account's token: %d %s", st, c)
	}
	if len(fw.alerts) != 1 || !strings.HasPrefix(fw.alerts[0], AlertSessionOtherAccount+": ") ||
		!strings.Contains(fw.alerts[0], "acc-2") || strings.Contains(fw.alerts[0], "token-2") ||
		strings.Contains(fw.alerts[0], s) {
		t.Fatalf("alerts: %q", fw.alerts)
	}
	if st, c, _ := fw.post(PathTickets, ask); st != 401 || c != tools.CodeUnauthenticated {
		t.Fatalf("the session ended: %d %s", st, c)
	}
	for token, want := range map[string]string{"dead": tools.CodeUnauthenticated, "down": tools.CodeUnavailable,
		"a b": tools.CodeInvalidRequest, "": tools.CodeInvalidRequest} {
		if _, c, _ := fw.post(PathSessions, obj{"token": token}); c != want {
			t.Errorf("token %q: %s, want %s", token, c, want)
		}
	}
	_, _, out = fw.post(PathSessions, obj{"token": "token-1"})
	s2, _ := out["session"].(string)
	if st, _, _ := fw.post(PathSessionEnd, obj{"session": s2}); st != 200 {
		t.Fatalf("end: %d", st)
	}
	if _, c, _ := fw.post(PathTickets, obj{"session": s2, "module": testModule, "purpose": "panel"}); c !=
		tools.CodeUnauthenticated {
		t.Fatalf("ended: %s", c)
	}
	if _, c, _ := fw.post(PathSessionRefresh, obj{"session": s2, "token": "token-1"}); c != tools.CodeUnauthenticated {
		t.Fatalf("refresh of an ended session: %s", c)
	}
}

// What every request of the webmail must be: a POST of one strict JSON object, to a route.
func TestFrontForm(t *testing.T) {
	fw := newFrontWorld(t)
	for _, body := range []string{`{"token":"token-1","account":"acc-2"}`, `{"token":"token-1"} {}`, `[]`, ``,
		`{"token":"token-1"`, `{"token":"` + strings.Repeat("a", maxFrontBody) + `"}`} {
		if st, c, _ := fw.post(PathSessions, body); st != 400 || c != tools.CodeInvalidRequest {
			t.Errorf("%.40q: %d %s", body, st, c)
		}
	}
	if st, c, _ := fw.post("/v1/front/grants", obj{"session": fw.session}); st != 404 || c != tools.CodeNotFound {
		t.Errorf("no such route: %d %s", st, c)
	}
	rec := httptest.NewRecorder()
	fw.front.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, PathModules, nil))
	if rec.Code != 405 || code(t, rec) != tools.CodeInvalidRequest {
		t.Errorf("GET: %d", rec.Code)
	}
}

// A ticket carries the scopes in force, its purpose and its item, whose identifier the module reads
// comes back sealed for the account; each refusal follows its witness.
func TestFrontTicket(t *testing.T) {
	fw := newFrontWorld(t)
	st, c, out := fw.post(PathTickets, obj{"session": fw.session, "module": testModule, "purpose": "chat",
		"item": "M42"})
	if st != 200 {
		t.Fatalf("witness: %d %s", st, c)
	}
	expires, err := time.Parse(time.RFC3339Nano, out["expires"].(string))
	if err != nil || !expires.Equal(fw.now.Add(10*time.Minute)) {
		t.Fatalf("expires %v %v", out["expires"], err)
	}
	if out["item"] != fw.ids.Seal(opaque.Message, testAccount, "M42") {
		t.Fatalf("item %v", out["item"])
	}
	m := fw.use(out["ticket"].(string))
	if !slices.Equal(m.Scopes, []Scope{ScopeMailSearch, ScopeMailRead}) || m.Item != "M42" ||
		m.Purpose != PurposeChat || m.Account != testAccount || m.UID != testUID {
		t.Fatalf("mandate %+v", m)
	}
	_, _, out = fw.post(PathTickets, obj{"session": fw.session, "module": testModule, "purpose": "panel"})
	if _, ok := out["item"]; ok || out["ticket"] == nil {
		t.Fatalf("an item without one asked: %v", out)
	}
	cases := []struct {
		name string
		code string
		ask  obj
		edit func(fw *frontWorld)
	}{
		{"embed", tools.CodeInvalidRequest, obj{"purpose": "embed"}, nil},
		{"an item that is no identifier", tools.CodeInvalidRequest, obj{"item": "a b"}, nil},
		{"a module's name that is none", tools.CodeInvalidRequest, obj{"module": "Test"}, nil},
		{"no such session", tools.CodeUnauthenticated, obj{"session": secret()}, nil},
		{"a module not active", tools.CodeNotFound, obj{"module": "other-module"}, nil},
		{"no line for the account", tools.CodeNotFound, nil, func(fw *frontWorld) {
			fw.put(availableFile, `{"domains":{},"accounts":{}}`)
		}},
		{"offered off to the domain", tools.CodeNotFound, nil, func(fw *frontWorld) {
			fw.state.SetAvailable(testModule, "example.org", OffOffer)
		}},
		{"offered off to the account", tools.CodeNotFound, nil, func(fw *frontWorld) {
			fw.state.SetAvailable(testModule, "example.org", Mandatory)
			fw.state.SetAvailable(testModule, testAddress, OffOffer)
		}},
		{"no consent", tools.CodeConsentRequired, nil, func(fw *frontWorld) { fw.remove(consentFile(testAccount)) }},
		{"every module cut", tools.CodeUnavailable, nil, func(fw *frontWorld) { fw.state.SetOff(true) }},
		{"no scope in force", tools.CodeScopeNotGranted, nil, func(fw *frontWorld) {
			fw.activate(fw.in.manifest, ScopeContactsRead)
		}},
		{"the module removed", tools.CodeNotFound, nil, func(fw *frontWorld) { fw.state.RemoveRecord(testModule) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fw := newFrontWorld(t)
			ask := obj{"session": fw.session, "module": testModule, "purpose": "panel"}
			if st, c, _ := fw.post(PathTickets, ask); st != 200 {
				t.Fatalf("witness: %d %s", st, c)
			}
			for k, v := range c.ask {
				ask[k] = v
			}
			if c.edit != nil {
				c.edit(fw)
			}
			if _, got, _ := fw.post(PathTickets, ask); got != c.code {
				t.Fatalf("got %s, want %s", got, c.code)
			}
		})
	}
	// A session full of live tickets: rate_limited, with its delay.
	fw = newFrontWorld(t)
	ask := obj{"session": fw.session, "module": testModule, "purpose": "panel"}
	for i := range maxPerSession {
		if st, c, _ := fw.post(PathTickets, ask); st != 200 {
			t.Fatalf("ticket %d: %d %s", i, st, c)
		}
	}
	rec := httptest.NewRecorder()
	fw.front.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, PathTickets, strings.NewReader(
		`{"session":"`+fw.session+`","module":"`+testModule+`","purpose":"panel"}`)))
	if code(t, rec) != tools.CodeRateLimited || rec.Header().Get("Retry-After") != "60" {
		t.Fatalf("full: %d %q", rec.Code, rec.Header().Get("Retry-After"))
	}
}

// The modules offered to the account, active, with each scope of the manifest: required or not,
// approved, consented to; and the consent.
func TestFrontModules(t *testing.T) {
	fw := newFrontWorld(t)
	m, err := Decode(fw.in.manifest)
	if err != nil {
		t.Fatal(err)
	}
	fw.activate(fw.in.manifest, ScopeMailSearch, ScopeMailRead, ScopeContactsRead)
	var got struct {
		Off     bool         `json:"off"`
		Modules []moduleView `json:"modules"`
	}
	list := func() {
		t.Helper()
		rec := httptest.NewRecorder()
		fw.front.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, PathModules, strings.NewReader(
			`{"session":"`+fw.session+`"}`)))
		got.Off, got.Modules = false, nil
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
	}
	list()
	if got.Off || len(got.Modules) != 1 {
		t.Fatalf("%+v", got)
	}
	v := got.Modules[0]
	if v.ID != testModule || v.Name != m.Name || v.Version != m.Version || v.Availability != OnOffer ||
		len(v.Scopes) != len(m.Scopes()) || v.Consent == nil || !slices.Equal(v.Consent.Scopes,
		[]Scope{ScopeMailSearch, ScopeMailRead}) {
		t.Fatalf("%+v", v)
	}
	for _, s := range v.Scopes {
		want := scopeView{Scope: s.Scope, Required: slices.Contains(m.Required, s.Scope),
			Approved:  slices.Contains([]Scope{ScopeMailSearch, ScopeMailRead, ScopeContactsRead}, s.Scope),
			Consented: slices.Contains([]Scope{ScopeMailSearch, ScopeMailRead}, s.Scope)}
		if s != want {
			t.Errorf("%+v, want %+v", s, want)
		}
	}
	fw.remove(consentFile(testAccount))
	if list(); len(got.Modules) != 1 || got.Modules[0].Consent != nil {
		t.Fatalf("no consent: %+v", got)
	}
	fw.state.SetAvailable(testModule, "example.org", OffOffer)
	if list(); len(got.Modules) != 1 || got.Modules[0].Availability != OffOffer {
		t.Fatalf("offered off: %+v", got)
	}
	fw.state.SetOff(true)
	if list(); !got.Off || len(got.Modules) != 0 {
		t.Fatalf("every module cut: %+v", got)
	}
	fw.state.SetOff(false)
	fw.state.SetAvailable(testModule, "example.org", "")
	if list(); len(got.Modules) != 0 {
		t.Fatalf("no line: %+v", got)
	}
}

// consentAsk is the test module's consent, with a proof of that time, with or without a second
// factor.
func (fw *frontWorld) consentAsk(provedAt time.Time, totp bool) obj {
	return obj{"session": fw.session, "module": testModule, "scopes": []Scope{ScopeMailRead, ScopeMailSearch},
		"provedAt": provedAt.Format(time.RFC3339Nano), "totp": totp}
}

// The rule of a consent: a proof of five minutes at most, one minute ahead at most. A domain
// without the rule, or with it off, asks for no second factor: an account without one consents with
// a fresh password. With the rule on, the second factor is asked, and a proof with it is taken.
func TestFrontConsentProof(t *testing.T) {
	fw := newFrontWorld(t)
	fw.remove(consentFile(testAccount))
	for _, c := range []struct {
		name     string
		domains  string // "": no file
		provedAt time.Duration
		totp     bool
		code     string
	}{
		{"no domains.json, a password of five minutes", "", -proofAge, false, ""},
		{"a line without the key", `{"example.org":{}}`, 0, false, ""},
		{"the key off", `{"example.org":{"require_second_factor":false}}`, 0, false, ""},
		{"the rule on for another domain", `{"example.net":{"require_second_factor":true}}`, 0, false, ""},
		{"a proof of five minutes and a second", "", -proofAge - time.Second, false, tools.CodeProofRequired},
		{"a minute ahead", "", proofAhead, false, ""},
		{"a minute and a second ahead", "", proofAhead + time.Second, false, tools.CodeProofRequired},
		{"the rule on, without the second factor", `{"example.org":{"require_second_factor":true}}`, 0, false,
			tools.CodeSecondFactorRequired},
		{"the rule on, with it", `{"example.org":{"require_second_factor":true}}`, 0, true, ""},
	} {
		if c.domains == "" {
			fw.remove(domainsFile)
		} else {
			fw.put(domainsFile, c.domains)
		}
		before, _ := fw.state.Consent(testAccount, testModule)
		st, got, out := fw.post(PathConsents, fw.consentAsk(fw.now.Add(c.provedAt), c.totp))
		after, err := fw.state.Consent(testAccount, testModule)
		if err != nil || got != c.code {
			t.Errorf("%s: %d %s, want %q (%v)", c.name, st, got, c.code, err)
			continue
		}
		if c.code != "" {
			if !sameConsent(before, after) {
				t.Errorf("%s: refused, and written: %+v", c.name, after)
			}
			continue
		}
		if after == nil || after.TOTP != c.totp || !after.ProvedAt.Equal(fw.now.Add(c.provedAt)) ||
			!after.At.Equal(fw.now) || !slices.Equal(after.Scopes, []Scope{ScopeMailSearch, ScopeMailRead}) {
			t.Errorf("%s: written %+v", c.name, after)
		}
		if scopes, _ := out["scopes"].([]any); len(scopes) != 2 || scopes[0] != "mail.search" {
			t.Errorf("%s: answered %v", c.name, out)
		}
	}
}

func sameConsent(a, b *Consent) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.At.Equal(b.At) && a.ProvedAt.Equal(b.ProvedAt) && a.TOTP == b.TOTP && slices.Equal(a.Scopes, b.Scopes)
}

// A consent is written to the audit log, its intention first: an intention that cannot be written
// stops it. Neither line holds a token or a session.
func TestFrontConsentAudit(t *testing.T) {
	fw := newFrontWorld(t)
	fw.remove(consentFile(testAccount))
	fw.audit.down = true
	if _, c, _ := fw.post(PathConsents, fw.consentAsk(fw.now, false)); c != tools.CodeUnavailable {
		t.Fatalf("audit down: %s", c)
	}
	if c, _ := fw.state.Consent(testAccount, testModule); c != nil {
		t.Fatalf("written without its intention: %+v", c)
	}
	fw.audit.down = false
	if st, c, _ := fw.post(PathConsents, fw.consentAsk(fw.now, false)); st != 200 {
		t.Fatalf("witness: %d %s", st, c)
	}
	l := fw.audit.written
	if len(l) != 2 || l[0].Phase != audit.PhaseIntention || l[1].Phase != audit.PhaseResult || l[0].ID != l[1].ID ||
		l[1].Result != audit.ResultOK || l[0].Action != audit.ActionModuleConsent ||
		l[0].Channel != audit.ChannelWebmail || l[0].Account == nil || l[0].Account.ID != testAccount ||
		l[0].Target == nil || l[0].Target.Name != testModule || !strings.Contains(l[1].Detail, "proof: password") {
		t.Fatalf("%+v", l)
	}
	raw, _ := json.Marshal(l)
	for _, hidden := range []string{fw.session, "token-1"} {
		if strings.Contains(string(raw), hidden) {
			t.Fatalf("%.6s… in the audit log", hidden)
		}
	}
}

// The other refusals of a consent, each after its witness; and a consent given again kills the
// module's tickets for the account.
func TestFrontConsentRefusals(t *testing.T) {
	cases := []struct {
		name string
		code string
		ask  obj
		edit func(fw *frontWorld)
	}{
		{"a scope approved no more", tools.CodeScopeNotGranted, nil, func(fw *frontWorld) {
			fw.activate(fw.in.manifest, ScopeMailSearch)
		}},
		{"an unknown scope", tools.CodeInvalidRequest, obj{"scopes": []string{"mail.write"}}, nil},
		{"no scope", tools.CodeInvalidRequest, obj{"scopes": []string{}}, nil},
		{"a scope twice", tools.CodeInvalidRequest, obj{"scopes": []string{"mail.read", "mail.read"}}, nil},
		{"no totp", tools.CodeInvalidRequest, obj{"totp": nil}, nil},
		{"no proof", tools.CodeInvalidRequest, obj{"provedAt": nil}, nil},
		{"a negative window", tools.CodeInvalidRequest, obj{"perimeter": obj{"windowDays": -1}}, nil},
		{"a date that is none", tools.CodeInvalidRequest, obj{"perimeter": obj{"since": "2026-13-01"}}, nil},
		{"no such session", tools.CodeUnauthenticated, obj{"session": secret()}, nil},
		{"the session's token dead", tools.CodeUnauthenticated, nil, func(fw *frontWorld) {
			fw.session, _ = fw.tickets.OpenSession(testAccount, testAddress, "dead")
		}},
		{"offered off", tools.CodeNotFound, nil, func(fw *frontWorld) {
			fw.state.SetAvailable(testModule, testAddress, OffOffer)
		}},
		{"not active", tools.CodeNotFound, obj{"module": "other-module"}, nil},
		{"every module cut", tools.CodeUnavailable, nil, func(fw *frontWorld) { fw.state.SetOff(true) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fw := newFrontWorld(t)
			if st, c, _ := fw.post(PathConsents, fw.consentAsk(fw.now, false)); st != 200 {
				t.Fatalf("witness: %d %s", st, c)
			}
			if c.edit != nil {
				c.edit(fw)
			}
			ask := fw.consentAsk(fw.now, false)
			for k, v := range c.ask {
				ask[k] = v
			}
			if _, got, _ := fw.post(PathConsents, ask); got != c.code {
				t.Fatalf("got %s, want %s", got, c.code)
			}
		})
	}

	// The session's token of another account: the session ends, with an alert.
	fw := newFrontWorld(t)
	fw.session, _ = fw.tickets.OpenSession(testAccount, testAddress, "token-2")
	if _, c, _ := fw.post(PathConsents, fw.consentAsk(fw.now, false)); c != tools.CodeUnauthenticated ||
		len(fw.alerts) != 1 || !strings.HasPrefix(fw.alerts[0], AlertSessionOtherAccount) {
		t.Fatalf("%s %q", c, fw.alerts)
	}
	if _, _, _, err := fw.tickets.Session(fw.session); !errors.Is(err, ErrNoSession) {
		t.Fatalf("the session goes on: %v", err)
	}

	// Consented again, in place of the former consent: the module's tickets die.
	fw = newFrontWorld(t)
	ticket := fw.issue(ScopeMailRead)
	if st, c, _ := fw.post(PathConsents, fw.consentAsk(fw.now, false)); st != 200 {
		t.Fatalf("again: %d %s", st, c)
	}
	if _, err := fw.tickets.Use(ticket, testUID); !errors.Is(err, ErrUnknown) {
		t.Fatalf("a ticket of the former consent: %v", err)
	}
	if l := fw.audit.written; len(l) != 2 || !strings.Contains(l[1].Detail, "1 tickets ended") {
		t.Fatalf("%+v", l)
	}
}

// A consent withdrawn during a long call: the call is cut at once, its ticket dies, and the next
// ticket asks for a consent. The withdrawal is written to the audit log.
func TestFrontWithdraw(t *testing.T) {
	fw := newFrontWorld(t)
	a, err := NewAPI(APIConfig{Tickets: fw.tickets, Judge: fw.judge, Alert: fw.alert, Log: discard})
	if err != nil {
		t.Fatal(err)
	}
	started, ended := make(chan struct{}), make(chan error, 1)
	a.Handle("POST /v1/long", ScopeMailRead, func(rw http.ResponseWriter, r *http.Request, _ *Call) {
		close(started)
		<-r.Context().Done()
		ended <- r.Context().Err()
		Fail(rw, tools.NewProblem(tools.CodeUnavailable, ""))
	})
	ticket := fw.issue(ScopeMailRead)
	go fw.call(a, testUID, "POST", "/v1/long", "Ticket "+ticket, strings.NewReader("{}"))
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the call did not start")
	}
	if n := fw.tickets.Running(); n != 1 {
		t.Fatalf("running: %d", n)
	}
	st, c, out := fw.post(PathConsentWithdraw, obj{"session": fw.session, "module": testModule})
	if st != 200 || out["withdrawn"] != true {
		t.Fatalf("%d %s %v", st, c, out)
	}
	select {
	case err := <-ended:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("the call ended by %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the call was not cut")
	}
	if _, err := fw.tickets.Use(ticket, testUID); !errors.Is(err, ErrUnknown) {
		t.Fatalf("the ticket lives: %v", err)
	}
	if _, c, _ := fw.post(PathTickets, obj{"session": fw.session, "module": testModule, "purpose": "panel"}); c !=
		tools.CodeConsentRequired {
		t.Fatalf("a ticket after the withdrawal: %s", c)
	}
	l := fw.audit.written
	if len(l) != 1 || l[0].Action != audit.ActionModuleWithdraw || l[0].Result != audit.ResultOK ||
		l[0].Detail != "1 tickets ended, 0 proposals dropped" || l[0].Account == nil ||
		l[0].Account.ID != testAccount {
		t.Fatalf("%+v", l)
	}
	// Again: nothing to withdraw, no line.
	_, _, out = fw.post(PathConsentWithdraw, obj{"session": fw.session, "module": testModule})
	if out["withdrawn"] != false || len(fw.audit.written) != 1 {
		t.Fatalf("again: %v %+v", out, fw.audit.written)
	}
}
