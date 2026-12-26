// SPDX-License-Identifier: AGPL-3.0-or-later

package acmeadmin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acme"
	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

const command = "0123456789abcdef01"

// strictly decodes a body as the agent does: one object of known fields.
func strictly(t *testing.T, body string, v any) {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		t.Fatalf("corps %q : %v", body, err)
	}
}

func withCommand(id string, answer func(http.ResponseWriter, *http.Request)) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(CommandHeader, id)
		answer(w, r)
	}
}

// agentSummary is an answer of POST /controles, made of the agent's own types, every field set.
func agentSummary(env string) acme.Summary {
	cert := acmegestes.CertInfo{Fingerprint: "aa", Names: []string{"mail.exemple.test"}, OtherNames: 1, Issuer: "CN=R11\x07",
		NotBefore: at("2026-09-01T00:00:00Z"), NotAfter: at("2026-12-01T00:00:00Z")}
	return acme.Summary{ID: command, Expires: at("2026-11-30T12:10:00Z"), Env: env, KeyBits: 3072,
		Names: []acme.SummaryName{{Name: "mail.exemple.test", Proposed: true, View: acme.ViewPublic,
			Public: &acme.SeenView{Addrs: []string{"192.0.2.10"}}, Internal: &acme.SeenView{Error: "pas de réponse\x00"},
			Differ: true, LocalProbe: &acme.Routed{OK: true, Addr: "127.0.0.1:80"},
			PublicProbe: &acme.Routed{Addr: "192.0.2.10:80", Redirected: true, Error: "délai\x07"}},
			{Name: "autodiscover.filiale.test", Reason: "ne pointe pas sur ce serveur", View: acme.ViewInternal}},
		Notes: []string{strings.Repeat("é", 600)}, Skipped: 2,
		Limit: &acme.Limit{Message: "limite atteinte", Again: at("2026-12-03T00:00:00Z")},
		State: &acmegestes.State{Commercial: &acmegestes.CommercialInfo{CertInfo: cert, KeyMatches: true, InService: true,
			Copyable: true, Reason: "r"}, Deployed: &cert, Previous: []acmegestes.CertInfo{cert}},
		Window: acme.Window{Hour: 3, Hours: 1}, NextWindow: at("2026-12-01T02:00:00Z"),
		ServedUntil: at("2026-12-01T00:00:00Z"), NowFirst: true,
		Changes: &acme.Changes{In: []string{"a"}, Out: []string{"b"}, Partial: true}}
}

// The account: read with its environment in the query, registered with its body; what is shown is
// clipped, and the terms are links only when https.
func TestAccount(t *testing.T) {
	f, c, _ := serve(t, nil)
	ctx := context.Background()
	f.set(replyJSON(t, 200, acme.AccountAnswer{Env: "staging", TermsNow: "https://acme.exemple.test/c.pdf"}))
	a, err := c.Account(ctx, caller, "staging")
	if err != nil || a.Registered || a.TermsNow != "https://acme.exemple.test/c.pdf" {
		t.Fatalf("%+v, %v", a, err)
	}
	r := f.seen[0]
	if r.Method != http.MethodGet || r.URL.Path != AccountPath || r.URL.Query().Get("environment") != "staging" ||
		r.Header.Get(TokenHeader) != token || f.bodies[0] != "" {
		t.Errorf("demande : %s %s", r.Method, r.URL)
	}
	f.set(replyJSON(t, 200, acme.AccountAnswer{Env: "production", Registered: true, Contact: "cert@exemple.test\x07",
		Terms: "javascript:alert(1)", TermsNow: "http://acme.exemple.test/c.pdf", By: "admin@exemple.test\n",
		At: at("2026-11-01T00:00:00Z")}))
	if a, err := c.Account(ctx, caller, "production"); err != nil || a.Contact != "cert@exemple.test" || a.Terms != "" ||
		a.TermsNow != "" || a.By != "admin@exemple.test" || !a.Registered {
		t.Errorf("enregistré : %+v, %v", a, err)
	}
	// An answer for another environment is not this one's.
	if _, err := c.Account(ctx, caller, "staging"); ReasonOf(err) != ReasonAnswer {
		t.Errorf("autre environnement : %v", err)
	}

	f.set(withCommand(command, replyJSON(t, 200, acme.AccountAnswer{Env: "staging", Registered: true, Contact: "cert@exemple.test",
		Terms: "https://acme.exemple.test/c.pdf"})))
	reg := Registration{Env: "staging", Terms: "https://acme.exemple.test/c.pdf", Contact: "cert@exemple.test"}
	a, id, err := c.Register(ctx, caller, reg)
	if err != nil || id != command || !a.Registered || a.Terms != reg.Terms {
		t.Fatalf("%+v, %q, %v", a, id, err)
	}
	last := len(f.seen) - 1
	var sent acme.AccountRequest
	strictly(t, f.bodies[last], &sent)
	if f.seen[last].Method != http.MethodPost || f.seen[last].URL.Path != AccountPath ||
		f.seen[last].Header.Get("Content-Type") != "application/json" ||
		sent != (acme.AccountRequest{Env: reg.Env, Terms: reg.Terms, Contact: reg.Contact}) {
		t.Errorf("corps : %s", f.bodies[last])
	}
	// An id that is not the agent's is not kept; an account the agent says not registered is no answer.
	f.set(withCommand("x;y", replyJSON(t, 200, acme.AccountAnswer{Env: "staging"})))
	if _, id, err := c.Register(ctx, caller, reg); id != "" || ReasonOf(err) != ReasonAnswer {
		t.Errorf("non enregistré : %q, %v", id, err)
	}
	// The terms changed: the agent's refusal gives those of the moment.
	f.set(withCommand(command, replyJSON(t, 409, map[string]string{"raison": "terms", "message": "elles ont changé",
		"conditions": "https://acme.exemple.test/c2.pdf"})))
	_, id, err = c.Register(ctx, caller, reg)
	var e *Error
	if !errors.As(err, &e) || e.Reason != ReasonTerms || e.Terms != "https://acme.exemple.test/c2.pdf" || id != command ||
		!e.Refused() {
		t.Errorf("conditions : %#v, %q", err, id)
	}
	for _, bad := range []string{"http://acme.exemple.test/c2.pdf", "https:///c", "https://a b/c", "https://u@acme.exemple.test/",
		"https://acme.exemple.test/\x07", "https://acme.exemple.test/\"onclick", "data:text/html,x",
		"https://acme.exemple.test/" + strings.Repeat("a", 3000)} {
		f.set(replyJSON(t, 409, map[string]string{"raison": "terms", "message": "m", "conditions": bad}))
		if _, _, err := c.Register(ctx, caller, reg); !errors.As(err, &e) || e.Terms != "" {
			t.Errorf("conditions %q gardées", bad)
		}
	}
	// The terms go with their reason only.
	f.set(replyJSON(t, 409, map[string]string{"raison": "busy", "message": "m", "conditions": "https://acme.exemple.test/c"}))
	if _, _, err := c.Register(ctx, caller, reg); !errors.As(err, &e) || e.Terms != "" {
		t.Errorf("conditions gardées hors de leur raison : %#v", err)
	}
}

// The controls: the body the agent reads, the summary it gives, clipped.
func TestControls(t *testing.T) {
	f, c, _ := serve(t, nil)
	ctx := context.Background()
	f.set(withCommand(command, replyJSON(t, 200, agentSummary("production"))))
	req := ControlsRequest{Env: "production", Names: []string{"webmail.exemple.test"}, KeyBits: 3072}
	s, id, err := c.Controls(ctx, caller, req)
	if err != nil || id != command || s.ID != command || len(s.Names) != 2 || s.Installed == nil || s.Installed.Deployed == nil ||
		!s.NowFirst || s.Changes == nil || !s.Changes.Partial {
		t.Fatalf("%+v, %q, %v", s, id, err)
	}
	var sent acme.ControlsRequest
	strictly(t, f.bodies[0], &sent)
	if f.seen[0].Method != http.MethodPost || f.seen[0].URL.Path != ControlsPath || sent.Env != "production" ||
		!slices.Equal(sent.Names, req.Names) || sent.KeyBits != 3072 {
		t.Errorf("corps : %s", f.bodies[0])
	}
	n := s.Names[0]
	if n.Internal.Error != "pas de réponse" || s.Installed.Deployed.Issuer != "CN=R11" || s.Installed.Commercial.Issuer != "CN=R11" ||
		s.Installed.Previous[0].Issuer != "CN=R11" || !strings.HasSuffix(s.Notes[0], " […]") || len([]rune(s.Notes[0])) != maxMessage+4 ||
		!n.PublicProbe.Redirected || n.PublicProbe.Error != "délai" || n.View != "public" || s.Names[1].View != "internal only" {
		t.Errorf("montré : %+v", s)
	}
	// A summary for another environment, or without an id the agent makes, is no answer.
	f.set(replyJSON(t, 200, agentSummary("staging")))
	if _, _, err := c.Controls(ctx, caller, req); ReasonOf(err) != ReasonAnswer {
		t.Errorf("autre environnement : %v", err)
	}
	bad := agentSummary("production")
	bad.ID = "../x"
	f.set(replyJSON(t, 200, bad))
	if _, _, err := c.Controls(ctx, caller, req); ReasonOf(err) != ReasonAnswer {
		t.Errorf("id : %v", err)
	}
	// A refusal keeps the agent's id of the request, for the audit.
	f.set(withCommand(command, replyJSON(t, 409, map[string]string{"raison": "account", "message": "aucun compte"})))
	if _, id, err := c.Controls(ctx, caller, req); ReasonOf(err) != ReasonNoAccount || id != command {
		t.Errorf("refus : %q, %v", id, err)
	}
}

// A request the agent would not read is not sent.
func TestTooLong(t *testing.T) {
	f, c, _ := serve(t, reply(200, "{}"))
	var names []string
	for i := range MaxNames {
		names = append(names, strings.Repeat("a", 240)+"."+string(rune('a'+i%26))+".test")
	}
	req := ControlsRequest{Env: "production", Names: names}
	if req.Fits() == nil {
		t.Fatal("trop long, et pris")
	}
	_, _, err := c.Controls(context.Background(), caller, req)
	if ReasonOf(err) != ReasonRequest || !strings.Contains(MessageOf(err), "the agent reads only 4096") || len(f.seen) != 0 {
		t.Errorf("%v ; %d demandes", err, len(f.seen))
	}
	if (ControlsRequest{Env: "production", Names: names[:10]}).Fits() != nil {
		t.Error("dix noms refusés")
	}
}

// Each kind of request has its own bound: the controls take minutes where a reading takes seconds.
func TestBounds(t *testing.T) {
	f, c, _ := serve(t, nil)
	f.set(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		switch r.URL.Path {
		case ControlsPath:
			replyJSON(t, 200, agentSummary("production"))(w, r)
		case AccountPath:
			replyJSON(t, 200, acme.AccountAnswer{Env: "staging"})(w, r)
		default:
			reply(200, "{}")(w, r)
		}
	})
	if c.read != requestTimeout || c.account != 2*time.Minute+requestTimeout || c.controls != 5*time.Minute+requestTimeout {
		t.Errorf("bornes : %v %v %v", c.read, c.account, c.controls)
	}
	c.read, c.account, c.controls = 50*time.Millisecond, 50*time.Millisecond, 5*time.Second
	ctx := context.Background()
	if _, err := c.State(ctx, caller); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("lecture : %v", err)
	}
	if _, err := c.Account(ctx, caller, "staging"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("compte : %v", err)
	}
	if _, _, err := c.Controls(ctx, caller, ControlsRequest{Env: "production"}); err != nil {
		t.Errorf("contrôles : %v", err)
	}
	c.read = 5 * time.Second
	if _, err := c.State(ctx, caller); err != nil {
		t.Errorf("lecture dans sa borne : %v", err)
	}
}

// The types of C5b have the agent's names, and read every field of its answers.
func TestSameNamesAccount(t *testing.T) {
	for _, p := range []struct{ agent, console any }{
		{acme.AccountAnswer{}, Account{}},
		{acme.AccountRequest{}, Registration{}},
		{acme.ControlsRequest{}, ControlsRequest{}},
		{acme.Summary{}, Summary{}},
		{acme.SummaryName{}, SummaryName{}},
		{acme.SeenView{}, SeenView{}},
		{acme.Routed{}, Routed{}},
		{acme.Limit{}, Limit{}},
		{acme.Changes{}, Changes{}},
		{acmegestes.State{}, Installed{}},
		{acmegestes.CertInfo{}, Cert{}},
		{acmegestes.CommercialInfo{}, Commercial{}},
	} {
		a, c := jsonNames(reflect.TypeOf(p.agent)), jsonNames(reflect.TypeOf(p.console))
		if !slices.Equal(a, c) {
			t.Errorf("%T : agent %v, console %v", p.console, a, c)
		}
	}
	for _, tc := range []struct {
		answer any
		into   any
	}{
		{agentSummary("production"), &Summary{}},
		{acme.AccountAnswer{Env: "staging", Registered: true, Contact: "c", Terms: "t", TermsNow: "n", At: at("2026-11-01T00:00:00Z"),
			By: "b"}, &Account{}},
	} {
		raw, err := json.Marshal(tc.answer)
		if err != nil {
			t.Fatal(err)
		}
		strictly(t, string(raw), tc.into)
		back, err := json.Marshal(tc.into)
		if err != nil {
			t.Fatal(err)
		}
		var x, y any
		if json.Unmarshal(raw, &x) != nil || json.Unmarshal(back, &y) != nil || !reflect.DeepEqual(x, y) {
			t.Errorf("%T :\n%s\n%s", tc.into, raw, back)
		}
	}
	// What the console sends, the agent reads.
	for _, v := range []any{Registration{Env: "staging", Terms: "t", Contact: "c"},
		ControlsRequest{Env: "staging", Names: []string{"a"}, KeyBits: 2048}} {
		raw, _ := json.Marshal(v)
		var into any = &acme.AccountRequest{}
		if _, ok := v.(ControlsRequest); ok {
			into = &acme.ControlsRequest{}
		}
		strictly(t, string(raw), into)
	}
}

// The demo's account and controls judge the rights to act, and keep nothing outside of memory.
func TestDemoAccount(t *testing.T) {
	rights := map[string]bool{RightRead: true, "generateCSR": true, "installCertificate": true}
	d := NewDemo(at("2026-11-30T12:00:00Z"), func(_ context.Context, tok, right string) (bool, error) {
		if tok != token {
			return false, errors.New("jeton inconnu")
		}
		return rights[right], nil
	}, "mail.exemple.test")
	d.SetClock(func() time.Time { return at("2026-11-30T12:00:00Z") })
	ctx := context.Background()
	if a, err := d.Account(ctx, caller, EnvProduction); err != nil || !a.Registered {
		t.Fatalf("production : %+v, %v", a, err)
	}
	a, err := d.Account(ctx, caller, EnvTry)
	if err != nil || a.Registered || a.TermsNow != DemoTerms {
		t.Fatalf("essai : %+v, %v", a, err)
	}
	if _, err := d.Account(ctx, caller, "autre"); ReasonOf(err) != ReasonRequest {
		t.Errorf("environnement : %v", err)
	}
	// The controls want the account.
	if _, id, err := d.Controls(ctx, caller, ControlsRequest{Env: EnvTry}); ReasonOf(err) != ReasonNoAccount || !commandID.MatchString(id) {
		t.Errorf("sans compte : %q, %v", id, err)
	}
	// Other terms are refused with those of the moment.
	_, _, err = d.Register(ctx, caller, Registration{Env: EnvTry, Terms: "https://autre.exemple.test/c.pdf"})
	var e *Error
	if !errors.As(err, &e) || e.Reason != ReasonTerms || e.Terms != DemoTerms {
		t.Errorf("autres conditions : %#v", err)
	}
	// Without the second right, nothing is registered.
	rights["installCertificate"] = false
	if _, _, err := d.Register(ctx, caller, Registration{Env: EnvTry, Terms: DemoTerms}); RightOf(err) != "installCertificate" {
		t.Errorf("sans le droit : %v", err)
	}
	rights["installCertificate"] = true
	if a, _, err := d.Register(ctx, caller, Registration{Env: EnvTry, Terms: DemoTerms, Contact: "cert@exemple.test"}); err != nil ||
		!a.Registered || a.Contact != "cert@exemple.test" {
		t.Fatalf("enregistrement : %+v, %v", a, err)
	}
	s, id, err := d.Controls(ctx, caller, ControlsRequest{Env: EnvTry, Names: []string{"webmail.exemple.test", "www.ailleurs.test",
		"MAIL.exemple.test"}})
	if err != nil || s.ID != id || !commandID.MatchString(id) || s.Env != EnvTry || s.KeyBits != 2048 || len(s.Names) != 7 {
		t.Fatalf("contrôles : %+v, %v", s, err)
	}
	verdict := map[string]bool{}
	for _, n := range s.Names {
		verdict[n.Name] = n.Proposed
	}
	if !verdict["mail.exemple.test"] || !verdict["webmail.exemple.test"] || !verdict["autodiscover.exemple.test"] ||
		!verdict["autoconfig.exemple.test"] || verdict["autodiscover.filiale.test"] || verdict["autoconfig.filiale.test"] || verdict["www.ailleurs.test"] || len(verdict) != 7 {
		t.Errorf("verdicts : %v", verdict)
	}
	if !s.NextWindow.After(at("2026-11-30T12:00:00Z")) || s.Installed == nil || s.Installed.Deployed == nil ||
		s.Changes == nil || len(s.Changes.Out) != 0 || !s.Expires.Equal(at("2026-11-30T12:10:00Z")) {
		t.Errorf("récapitulatif : %+v", s)
	}
	// What is given is a copy.
	s.Installed.Deployed.Names[0] = "x"
	if s2, _, _ := d.Controls(ctx, caller, ControlsRequest{Env: EnvTry}); s2.Installed.Deployed.Names[0] == "x" {
		t.Error("le déployé de la démo changé par la page")
	}
	rights["generateCSR"] = false
	if _, _, err := d.Controls(ctx, caller, ControlsRequest{Env: EnvTry}); RightOf(err) != "generateCSR" {
		t.Errorf("sans le premier droit : %v", err)
	}
	// Reading needs RightRead only.
	if _, err := d.Account(ctx, caller, EnvTry); err != nil {
		t.Errorf("lecture : %v", err)
	}
}
