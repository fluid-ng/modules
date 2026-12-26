// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

// The fingerprints the fake gesture state gives.
var (
	fpCommercial = strings.Repeat("c", 64)
	fpDeployed   = strings.Repeat("d", 64)
)

// etatAnswer is the gesture state's answer: a commercial set whose key no longer goes with it (a
// request waits), and the certificate deployed, which ends at end.
func etatAnswer(end time.Time) string {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b, err := json.Marshal(acmegestes.Response{OK: true, State: &acmegestes.State{
		Commercial: &acmegestes.CommercialInfo{
			CertInfo: acmegestes.CertInfo{Fingerprint: fpCommercial, Names: []string{"example.com"},
				Issuer: "CN=Autorité commerciale", NotBefore: start, NotAfter: start.AddDate(1, 0, 0)},
			Reason: "sa clé ne va plus avec lui",
		},
		Deployed: &acmegestes.CertInfo{Fingerprint: fpDeployed, Names: []string{"example.com"},
			Issuer: "CN=Autorité commerciale", NotBefore: start, NotAfter: end.UTC()},
	}})
	if err != nil {
		panic(err)
	}
	return string(b)
}

// controlsSetup is what the fakes give, set before they start.
type controlsSetup struct {
	domains, etat    string
	public, internal fakeResolver
	ruleErr          error
	ports            map[netip.AddrPort]server
	state            func(*State)
	// broken: etat.json does not read.
	broken bool
	// delay: the gesture domains takes that long.
	delay time.Duration
}

// controlsAgent: an agent with an account for essai, its gestures on a fake gestes.sock, the rule
// on fake views, and the probes on fake ports. The server's name is example.com (mailboxd.rights).
type controlsAgent struct {
	*testAgent
	gestures *fakeSocket
	ports    *fakePorts
}

// The candidates of the setup: the server's name, three autodiscover names, and the names typed
// in controlsBody, one of which is not a DNS name.
const controlsBody = `{"environnement":"essai","noms":["webmail.example.com","Bad_Name"],"taille":3072}`

func newControlsAgent(t *testing.T, change func(*controlsSetup)) *controlsAgent {
	t.Helper()
	ta := newTestAgent(t, newMailboxd(t, granting(infoOK, nil)))
	ta.Challenges = NewChallenges()
	// autodiscover.example.edu has no route through the proxy: its local probe fails.
	local := func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "autodiscover.example.edu" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		ta.Challenges.ServeHTTP(w, r)
	}
	rec := &recorder{}
	s := &controlsSetup{
		domains: `{"ok":true,"domaines":["example.org","example.net","example.edu"],"ecartees":2}`,
		etat:    etatAnswer(time.Now().AddDate(0, 3, 0)),
		public: fakeResolver{
			"example.com":              {"198.51.100.10"},
			"autodiscover.example.org": {"198.51.100.10"},
			"autodiscover.example.net": {"10.1.2.3"},
			"autodiscover.example.edu": {"198.51.100.10"},
			"webmail.example.com":      {"198.51.100.10"},
		},
		internal: fakeResolver{
			"example.com":              {"198.51.100.10"},
			"autodiscover.example.org": {"192.168.1.10"},
		},
		ports: map[netip.AddrPort]server{
			hp("127.0.0.1:80"):     rec.httpServer(nil, local),
			hp("198.51.100.10:80"): rec.httpServer(nil, ta.Challenges.ServeHTTP),
		},
	}
	if change != nil {
		change(s)
	}
	st := NewState()
	st.Accounts = map[string]Account{EnvStaging: {URL: "https://acme.example/acct/1", At: time.Now().UTC(),
		By: Admin{Name: "admin@example.org", ID: adminID}}}
	if s.state != nil {
		s.state(&st)
	}
	if err := ta.Store.Save(st); err != nil {
		t.Fatal(err)
	}
	if s.broken {
		if err := os.WriteFile(filepath.Join(ta.state, stateFile), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dir := shortDir(t)
	ca := &controlsAgent{testAgent: ta, ports: &fakePorts{servers: s.ports}}
	ca.gestures = listenGestures(t, dir, "gestes.sock", func(req string) string {
		if strings.Contains(req, `"domains"`) {
			time.Sleep(s.delay)
			return s.domains
		}
		return s.etat
	})
	ta.Gestures = &Gestures{Dir: dir}
	ta.Names = func() (*Rule, error) {
		if s.ruleErr != nil {
			return nil, s.ruleErr
		}
		return &Rule{Public: s.public, Internal: s.internal, IsPublic: docPublic}, nil
	}
	ta.Route = Route{Dial: ca.ports.dial, Timeout: 2 * time.Second}
	return ca
}

func (ca *controlsAgent) controls(body string) *http.Response {
	w := ca.do("POST", "/checks", "jeton-essai", body)
	return w.Result()
}

// controlLines: the lines of the controls.
func (ca *controlsAgent) controlLines(t *testing.T) []Event {
	t.Helper()
	var out []Event
	for _, e := range ca.lines(t) {
		if e.Action == ActionControls {
			out = append(out, e)
		}
	}
	return out
}

func steps(lines []Event) []string {
	var out []string
	for _, e := range lines {
		out = append(out, e.Step)
	}
	return out
}

// requests: the gestures asked, in order.
func (s *fakeSocket) requests() []string {
	var out []string
	for {
		select {
		case r := <-s.got:
			out = append(out, r)
		default:
			return out
		}
	}
}

func decodeSummary(t *testing.T, r *http.Response) (*Summary, string) {
	t.Helper()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	var sum Summary
	if err := json.Unmarshal(b, &sum); err != nil {
		t.Fatalf("récapitulatif illisible %q : %v", b, err)
	}
	return &sum, string(b)
}

// The controls: the domains, the rule, the probes of the names it keeps, what is in service, and
// the summary, kept under its id. One line per step, each with the request's id.
func TestControls(t *testing.T) {
	ca := newControlsAgent(t, func(s *controlsSetup) { s.delay = 20 * time.Millisecond })
	// The controls are bounded as a whole: the rule's own bounds are set beyond theirs.
	var mu sync.Mutex
	var deadline time.Time
	inner := ca.Names
	ca.Names = func() (*Rule, error) {
		r, err := inner()
		r.Timeout, r.NameTimeout = time.Hour, time.Hour
		r.Public = deadlineOf{r.Public, func(d time.Time) {
			mu.Lock()
			deadline = d
			mu.Unlock()
		}}
		return r, err
	}
	before := time.Now()
	r := ca.controls(controlsBody)
	sum, raw := decodeSummary(t, r)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("%d %s", r.StatusCode, raw)
	}
	id := r.Header.Get(CommandHeader)
	if !commandID.MatchString(sum.ID) || sum.ID == id || sum.Env != EnvStaging || sum.KeyBits != 3072 || sum.Skipped != 2 ||
		sum.Limit != nil || len(sum.Notes) != 0 {
		t.Errorf("récapitulatif : %s", raw)
	}
	if sum.Expires.Before(before.Add(summaryLife-time.Second)) || sum.Expires.After(time.Now().Add(summaryLife)) {
		t.Errorf("expire %v", sum.Expires)
	}
	mu.Lock()
	if deadline.Before(before.Add(controlsTimeout-time.Second)) || deadline.After(time.Now().Add(controlsTimeout)) {
		t.Errorf("échéance du DNS : %v", deadline)
	}
	mu.Unlock()

	type want struct {
		name     string
		proposed bool
		reason   string
		view     View
		probed   bool
	}
	wants := []want{
		{"example.com", true, "", ViewPublic, true},
		{"autodiscover.example.org", true, "", ViewPublic, true},
		{"autodiscover.example.net", false, "10.1.2.3 is not a public address", ViewPublic, false},
		{"autodiscover.example.edu", false, "the local probe failed: http: 404, the route does not lead to the agent", ViewPublic, true},
		{"webmail.example.com", true, "", ViewPublic, true},
		{"bad_name", false, "Bad_Name", "", false},
		{"autoconfig.example.org", false, "the name does not exist in the DNS", ViewPublic, false},
		{"autoconfig.example.net", false, "the name does not exist in the DNS", ViewPublic, false},
		{"autoconfig.example.edu", false, "the name does not exist in the DNS", ViewPublic, false},
	}
	if len(sum.Names) != len(wants) {
		t.Fatalf("noms : %s", raw)
	}
	for i, w := range wants {
		n := sum.Names[i]
		if n.Name != w.name || n.Proposed != w.proposed || n.View != w.view || (n.LocalProbe != nil) != w.probed ||
			(n.PublicProbe != nil) != w.probed || (w.reason == "") != (n.Reason == "") ||
			!strings.Contains(strings.ToLower(n.Reason), strings.ToLower(w.reason)) {
			t.Errorf("%d : %+v", i, n)
		}
		if w.probed && !n.PublicProbe.OK {
			t.Errorf("%d, sonde publique : %+v", i, n.PublicProbe)
		}
	}
	if org := sum.Names[1]; !org.Differ || org.Public == nil || !slices.Equal(org.Public.Addrs, []string{"198.51.100.10"}) ||
		org.Internal == nil || !slices.Equal(org.Internal.Addrs, []string{"192.168.1.10"}) {
		t.Errorf("deux vues : %+v %+v %+v", org, org.Public, org.Internal)
	}
	// The internal view has no address for it: both answered, and differ.
	if net := sum.Names[2]; net.Internal == nil || len(net.Internal.Addrs) != 0 || net.Internal.Error != "" || !net.Differ {
		t.Errorf("internal view: %+v %+v", net, net.Internal)
	}
	if bad := sum.Names[5]; bad.Public != nil || bad.Internal != nil {
		t.Errorf("nom invalide demandé au DNS : %+v", bad)
	}
	if c := sum.State.Commercial; c == nil || c.Fingerprint != fpCommercial || c.KeyMatches || sum.State.Deployed == nil {
		t.Errorf("état : %s", raw)
	}
	st, err := ca.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if sum.Window != st.Window || !sum.NextWindow.Equal(st.Window.Next(time.Now())) ||
		!sum.ServedUntil.Equal(sum.State.Deployed.NotAfter) || sum.NowFirst {
		t.Errorf("fenêtre : %s", raw)
	}

	proposedNames := []string{"example.com", "autodiscover.example.org", "webmail.example.com"}
	if s := ca.summary; s == nil || s.id != sum.ID || !s.expires.Equal(sum.Expires) || s.env != EnvStaging || s.keyBits != 3072 ||
		!slices.Equal(s.names, proposedNames) || s.servedUntil.IsZero() || !s.servedUntil.Equal(sum.ServedUntil) {
		t.Errorf("gardé : %+v", ca.summary)
	}
	// Each run copies the model of the probes: the agent's own stays as it was.
	if ca.Route.Challenges != nil || ca.Route.Server != nil {
		t.Errorf("modèle des sondes changé : %+v", ca.Route)
	}
	if got := ca.gestures.requests(); !slices.Equal(got, []string{`{"gesture":"domains"}`, `{"gesture":"state"}`}) {
		t.Errorf("gestes : %q", got)
	}
	ca.Challenges.mu.Lock()
	left := len(ca.Challenges.tokens)
	ca.Challenges.mu.Unlock()
	if left != 0 {
		t.Errorf("%d sondes encore servies", left)
	}

	lines := ca.controlLines(t)
	if got := steps(lines); !slices.Equal(got, []string{StepAsked, StepDomains, StepNames, StepProbes, StepState, StepDone}) {
		t.Fatalf("étapes : %q", got)
	}
	for _, e := range lines {
		if e.Command != id || e.Admin == nil || e.Admin.ID != adminID || e.Env != EnvStaging {
			t.Errorf("%s : %+v", e.Step, e)
		}
		if e.Step != StepAsked && e.Result != ResultOK {
			t.Errorf("%s : %+v", e.Step, e)
		}
	}
	if d := lines[0].Detail; d != "size 3072; 2 names entered" {
		t.Errorf("demande : %q", d)
	}
	if e := lines[1]; e.Detail != "3 domains; 2 lines dropped" || e.DurationMS < 20 {
		t.Errorf("domaines : %+v", e)
	}
	if e := lines[5]; e.DurationMS < 20 {
		t.Errorf("fin : %+v", e)
	}
	if e := lines[2]; !slices.Equal(e.Names, []string{"example.com", "autodiscover.example.org", "autodiscover.example.edu", "webmail.example.com"}) ||
		!strings.HasPrefix(e.Detail, "4 names kept out of 9; dropped: autodiscover.example.net (10.1.2.3 is not a public address") ||
		!strings.Contains(e.Detail, "; bad_name (") {
		t.Errorf("noms : %+v", e)
	}
	if d := lines[3].Detail; !strings.HasPrefix(d, "example.com: local ok, public ok; autodiscover.example.org: local ok, public ok; "+
		"autodiscover.example.edu: local failure (http: 404, the route does not lead to the agent), public ok; webmail.example.com: local ok") {
		t.Errorf("sondes : %q", d)
	}
	wantState := "commercial " + fpCommercial + ": key that fits no, in service no, copyable no; deployed " + fpDeployed +
		", until " + sum.State.Deployed.NotAfter.Format(time.RFC3339) + "; 0 previous ones"
	if e := lines[4]; e.Cert != fpDeployed || e.Detail != wantState {
		t.Errorf("etat : %+v", e)
	}
	if e := lines[5]; !slices.Equal(e.Names, proposedNames) || e.Detail != "summary "+sum.ID+": 3 names proposed out of 9; "+
		"compared with the deployed one, names that come in: 2, that go out: 0" {
		t.Errorf("fin : %+v", e)
	}
	if c := sum.Changes; c == nil || !slices.Equal(c.In, []string{"autodiscover.example.org", "webmail.example.com"}) ||
		len(c.Out) != 0 || c.Partial {
		t.Errorf("changements : %+v", c)
	}

	// New controls replace the summary.
	r = ca.controls(`{"environnement":"essai","noms":[]}`)
	again, raw := decodeSummary(t, r)
	if r.StatusCode != http.StatusOK || again.ID == sum.ID || ca.summary.id != again.ID || again.KeyBits != 2048 ||
		ca.summary.keyBits != 2048 {
		t.Errorf("seconds contrôles : %d %s", r.StatusCode, raw)
	}
}

// When LDAP and mailboxd serve a certificate that ends before the next window, "now" comes first.
// The certificate is the waiting restart's, else the one deployed; unknown, nothing is said.
func TestControlsNowFirst(t *testing.T) {
	next := DefaultWindow.Next(time.Now())
	for _, c := range []struct {
		name    string
		restart *Restart
		etat    string
		until   time.Time
		first   bool
	}{
		{"redémarrage en attente", &Restart{Since: time.Now().Add(-time.Hour), Expires: next.Add(-time.Minute)},
			etatAnswer(next.Add(48 * time.Hour)), next.Add(-time.Minute), true},
		{"déployé, échu avant la fenêtre", nil, etatAnswer(next.Add(-time.Minute)), next.Add(-time.Minute), true},
		{"déployé, après la fenêtre", nil, etatAnswer(next.Add(48 * time.Hour)), next.Add(48 * time.Hour), false},
		{"inconnu", nil, `{"ok":true,"etat":{}}`, time.Time{}, false},
	} {
		ca := newControlsAgent(t, func(s *controlsSetup) {
			s.etat = c.etat
			s.state = func(st *State) { st.Restart = c.restart }
		})
		r := ca.controls(controlsBody)
		sum, raw := decodeSummary(t, r)
		if r.StatusCode != http.StatusOK || !sum.ServedUntil.Equal(c.until) || sum.NowFirst != c.first {
			t.Errorf("%s : %d %s", c.name, r.StatusCode, raw)
		}
		if c.until.IsZero() && strings.Contains(raw, "servi_jusqu_au") {
			t.Errorf("%s: %s", c.name, raw)
		}
	}
}

// The limit of § 6.4 is counted on the proposed set, in any order, in production. Reached,
// it is in the summary, which still gets its id: unchecking a name makes another set.
func TestControlsLimit(t *testing.T) {
	now := time.Now()
	// Another order: the set is the same.
	set := []string{"webmail.example.com", "autodiscover.example.org", "example.com"}
	ca := newControlsAgent(t, func(s *controlsSetup) {
		s.state = func(st *State) {
			st.Accounts[EnvProduction] = Account{URL: "https://acme.example/acct/2", At: now.UTC(),
				By: Admin{Name: "admin@example.org", ID: adminID}}
			for i := range SameSetMax {
				st.Issued = append(st.Issued, Issued{Names: slices.Clone(set), At: now.Add(-time.Duration(i+1) * time.Hour)})
			}
			// Another set does not count.
			st.Issued = append(st.Issued, Issued{Names: []string{"example.com"}, At: now.Add(-time.Hour)})
		}
	})
	production := strings.Replace(controlsBody, `"essai"`, `"production"`, 1)
	r := ca.controls(production)
	sum, raw := decodeSummary(t, r)
	if r.StatusCode != http.StatusOK || sum.Limit == nil || ca.summary == nil || ca.summary.id != sum.ID {
		t.Fatalf("%d %s", r.StatusCode, raw)
	}
	again := now.Add(-time.Duration(SameSetMax)*time.Hour + SameSetPeriod)
	if d := sum.Limit.Again.Sub(again); d < -time.Second || d > time.Second ||
		!strings.HasPrefix(sum.Limit.Message, "Already 4 certificates for these names in 7 days") {
		t.Errorf("limite : %+v, attendu %v", sum.Limit, again)
	}
	lines := ca.controlLines(t)
	if e := lines[len(lines)-1]; e.Result != ResultOK || !strings.HasSuffix(e.Detail, "; "+sum.Limit.Message) {
		t.Errorf("fin : %+v", e)
	}

	// Without the typed name, the set is another one.
	r = ca.controls(`{"environnement":"production","noms":[]}`)
	if sum, raw := decodeSummary(t, r); r.StatusCode != http.StatusOK || sum.Limit != nil {
		t.Errorf("autre jeu : %d %s", r.StatusCode, raw)
	}
	// The history is that of production: the staging environment does not count it.
	r = ca.controls(controlsBody)
	if sum, raw := decodeSummary(t, r); r.StatusCode != http.StatusOK || sum.Limit != nil {
		t.Errorf("essai : %d %s", r.StatusCode, raw)
	}
}

// What stops the controls: each refusal ends with its fin line, after the line of the step that
// met it, and nothing is kept.
func TestControlsRefusals(t *testing.T) {
	for _, c := range []struct {
		name    string
		change  func(*controlsSetup)
		code    int
		reason  string
		message string
		steps   []string
		sent    int
		// detail: how the line of the step that met it begins.
		detail string
	}{
		{"état illisible", func(s *controlsSetup) { s.broken = true },
			500, ReasonState, "", []string{StepAsked, StepDone}, 0, ""},
		{"sans compte", func(s *controlsSetup) { s.state = func(st *State) { st.Accounts = nil } },
			409, ReasonNoAccount, "no account is registered for the staging environment: the terms must be accepted first",
			[]string{StepAsked, StepDone}, 0, ""},
		{"domaines refusé", func(s *controlsSetup) { s.domains = `{"ok":false,"erreur":"zmprov a échoué"}` },
			502, ReasonGestures, "zmprov a échoué", []string{StepAsked, StepDomains, StepDone}, 1, "zmprov a échoué"},
		{"règle sans serveur", func(s *controlsSetup) { s.ruleErr = ErrNoServer },
			409, ReasonNames, "the names rule does not conclude: " + ErrNoServer.Error(),
			[]string{StepAsked, StepDomains, StepNames, StepDone}, 1, "the names rule"},
		{"nom du serveur sans adresse", func(s *controlsSetup) { delete(s.public, "example.com") },
			409, ReasonNames, "the server's name has no address: example.com. Nothing can be ordered",
			[]string{StepAsked, StepDomains, StepNames, StepDone}, 1, "the server's name"},
		{"route absente", func(s *controlsSetup) { delete(s.ports, hp("127.0.0.1:80")) },
			409, ReasonRoute, "the challenge route does not lead to the agent for example.com: ",
			[]string{StepAsked, StepDomains, StepNames, StepProbes, StepDone}, 1, "example.com: local failure ("},
		{"etat refusé", func(s *controlsSetup) { s.etat = `{"ok":false,"erreur":"lecture impossible"}` },
			502, ReasonGestures, "lecture impossible", []string{StepAsked, StepDomains, StepNames, StepProbes, StepState, StepDone}, 2,
			"lecture impossible"},
		{"etat vide", func(s *controlsSetup) { s.etat = `{"ok":true}` },
			502, ReasonGestures, "the state gesture returned nothing", []string{StepAsked, StepDomains, StepNames, StepProbes, StepState, StepDone}, 2,
			"the state gesture"},
	} {
		ca := newControlsAgent(t, c.change)
		w := ca.do("POST", "/checks", "jeton-essai", controlsBody)
		ref := refusalOf(t, w)
		if w.Code != c.code || ref.Reason != c.reason || !strings.HasPrefix(ref.Message, c.message) {
			t.Errorf("%s : %d %+v", c.name, w.Code, ref)
		}
		if ca.summary != nil {
			t.Errorf("%s : récapitulatif gardé", c.name)
		}
		if n := len(ca.gestures.requests()); n != c.sent {
			t.Errorf("%s : %d gestes", c.name, n)
		}
		lines := ca.controlLines(t)
		if got := steps(lines); !slices.Equal(got, c.steps) {
			t.Errorf("%s : étapes %q", c.name, got)
			continue
		}
		result := ResultError
		if c.code == http.StatusConflict {
			result = ResultRefused
		}
		// The line of the step that met it, then fin.
		for _, e := range lines[len(lines)-min(2, len(lines)-1):] {
			if e.Result != result || e.Code != c.reason || !strings.HasSuffix(e.Detail, ref.Message) ||
				e.Step == StepDone && e.Detail != ref.Message {
				t.Errorf("%s, %s : %+v", c.name, e.Step, e)
			}
		}
		if e := lines[len(lines)-2]; len(lines) > 2 && !strings.HasPrefix(e.Detail, c.detail) {
			t.Errorf("%s, %s : %q", c.name, e.Step, e.Detail)
		}
		for _, e := range lines[1 : len(lines)-min(2, len(lines)-1)] {
			if e.Result != ResultOK {
				t.Errorf("%s, %s : %+v", c.name, e.Step, e)
			}
		}
		if len(ca.stopCalls()) != 0 {
			t.Errorf("%s : arrêt", c.name)
		}
	}
}

// What is refused before anything: no line, no gesture, nothing kept.
func TestControlsBadRequest(t *testing.T) {
	many := make([]string, acmegestes.MaxNames+1)
	for i := range many {
		many[i] = fmt.Sprintf("n%d.example.com", i)
	}
	tooMany, _ := json.Marshal(map[string]any{"environnement": "staging", "noms": many})
	for _, c := range []struct{ body, message string }{
		{`{"environnement":"prod"}`, `environment "prod": production or staging`},
		{`{"noms":[]}`, `environment "": production or staging`},
		{`{"environnement":"essai","taille":1024}`, "Key size 1024: 2048, 3072 or 4096 only."},
		{string(tooMany), "101 names entered, at most 100"},
		{`{"environnement":"essai","mode":"auto"}`, "unreadable request"},
		{`{"environnement":"essai"}{}`, "unreadable request: a single object expected"},
	} {
		ca := newControlsAgent(t, nil)
		w := ca.do("POST", "/checks", "jeton-essai", c.body)
		ref := refusalOf(t, w)
		if w.Code != http.StatusBadRequest || ref.Reason != ReasonRequest || !strings.HasPrefix(ref.Message, c.message) {
			t.Errorf("%.40s : %d %+v", c.body, w.Code, ref)
		}
		if len(ca.lines(t)) != 0 || len(ca.gestures.requests()) != 0 || ca.summary != nil {
			t.Errorf("%.40s : quelque chose est fait", c.body)
		}
	}

	// The rights to act: without them, the refusal is written, and nothing is done.
	m := newMailboxd(t, granting(infoOK, map[string]string{RightInstall: `{"Body":{"CheckRightResponse":{"allow":false}}}`}))
	ta := newTestAgent(t, m)
	w := ta.do("POST", "/checks", "jeton-essai", controlsBody)
	if ref := refusalOf(t, w); w.Code != http.StatusForbidden || ref.Right != RightInstall {
		t.Errorf("droits : %d %+v", w.Code, ref)
	}
	if lines := ta.lines(t); len(lines) != 1 || lines[0].Action != ActionControls || lines[0].Result != ResultRefused {
		t.Errorf("droits : %+v", lines)
	}
}

// One action at a time: the controls do not wait.
func TestControlsBusy(t *testing.T) {
	ca := newControlsAgent(t, nil)
	ca.act.Lock()
	w := ca.do("POST", "/checks", "jeton-essai", controlsBody)
	ca.act.Unlock()
	if ref := refusalOf(t, w); w.Code != http.StatusConflict || ref.Reason != ReasonBusy {
		t.Errorf("%d %+v", w.Code, ref)
	}
	if len(ca.lines(t)) != 0 || len(ca.gestures.requests()) != 0 {
		t.Error("quelque chose est fait")
	}
}

// A line that cannot be written stops the controls there, and the agent: nothing after it, no
// summary kept, and no probe left served.
func TestControlsJournalFails(t *testing.T) {
	// The gestures sent when the line after the k-th fails.
	sent := []int{0, 1, 1, 1, 2, 2}
	for k := range sent {
		ca := newControlsAgent(t, nil)
		closeJournalAfter(t, ca.testAgent, k, ActionControls)
		w := ca.do("POST", "/checks", "jeton-essai", controlsBody)
		ref := refusalOf(t, w)
		if w.Code != http.StatusServiceUnavailable || ref.Reason != ReasonJournal || ref.Message != errNothingDone.Error() ||
			len(ca.stopCalls()) != 1 || ca.summary != nil {
			t.Errorf("%d : %d %+v, arrêts %d", k, w.Code, ref, len(ca.stopCalls()))
		}
		if n := len(ca.controlLines(t)); n != k {
			t.Errorf("%d : %d lignes", k, n)
		}
		if n := len(ca.gestures.requests()); n != sent[k] {
			t.Errorf("%d : %d gestes", k, n)
		}
		ca.Challenges.mu.Lock()
		left := len(ca.Challenges.tokens)
		ca.Challenges.mu.Unlock()
		if left != 0 {
			t.Errorf("%d : %d sondes encore servies", k, left)
		}
	}

	// The fin line of a refusal, too.
	ca := newControlsAgent(t, func(s *controlsSetup) { s.state = func(st *State) { st.Accounts = nil } })
	closeJournalAfter(t, ca.testAgent, 1, ActionControls)
	w := ca.do("POST", "/checks", "jeton-essai", controlsBody)
	if ref := refusalOf(t, w); w.Code != http.StatusServiceUnavailable || ref.Reason != ReasonJournal || len(ca.stopCalls()) != 1 {
		t.Errorf("refus : %d %+v", w.Code, ref)
	}
}

// closeJournalAfter gives ta a journal that closes after the k-th line of action; k = 0 closes it
// now.
func closeJournalAfter(t *testing.T, ta *testAgent, k int, action string) {
	t.Helper()
	ta.Journal.Close()
	h := &closeAfter{k: k, action: action}
	j, err := OpenJournal(ta.journal, slog.New(h), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	h.j, ta.Journal = j, j
	if k == 0 {
		j.Close()
	}
}

// The rule of the agent: the servers of the system read at each run, a fresh public view, and
// the bench's roots in place of the IANA's.
func TestViewsRule(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	conf := write("resolv.conf", "nameserver 192.0.2.53\n")
	v := Views{ResolvConf: conf, ResolvedConf: filepath.Join(dir, "absent")}
	r1, err := v.Rule()
	if err != nil {
		t.Fatal(err)
	}
	in, ok := r1.Internal.(*DNS)
	pub, ok2 := r1.Public.(*Iterative)
	if !ok || !ok2 || !slices.Equal(in.Servers, []netip.AddrPort{hp("192.0.2.53:53")}) || r1.Local || pub.Roots != nil || pub.RootsAnswer {
		t.Fatalf("%+v %+v", r1, r1.Public)
	}
	r2, err := v.Rule()
	if err != nil || r2.Public == r1.Public {
		t.Errorf("vue publique reprise : %v", err)
	}

	// The servers are read again: a change counts at the next run.
	write("resolv.conf", "nameserver 127.0.0.53\n")
	v.Roots = []netip.AddrPort{hp("127.0.0.1:8053")}
	r3, err := v.Rule()
	if err != nil {
		t.Fatal(err)
	}
	if in := r3.Internal.(*DNS); !slices.Equal(in.Servers, []netip.AddrPort{hp("127.0.0.53:53")}) || !r3.Local {
		t.Errorf("serveur local : %+v %v", in, r3.Local)
	}
	if pub := r3.Public.(*Iterative); !slices.Equal(pub.Roots, v.Roots) || !pub.RootsAnswer {
		t.Errorf("racines : %+v", pub)
	}
	if r3.IsPublic != nil || r3.Public.(*Iterative).IsPublic != nil {
		t.Error("sans plages, la règle et la vue publique ont leur propre test d'adresse")
	}

	// The bench's ranges are public for the rule and for the public view, and only them besides
	// the public addresses.
	v.Public = []netip.Prefix{netip.MustParsePrefix("10.1.0.0/16"), netip.MustParsePrefix("fd00::/8")}
	r4, err := v.Rule()
	if err != nil {
		t.Fatal(err)
	}
	pub4 := r4.Public.(*Iterative)
	if r4.IsPublic == nil || pub4.IsPublic == nil {
		t.Fatal("plages sans effet")
	}
	for addr, want := range map[string]bool{
		"10.1.2.3": true, "::ffff:10.1.2.3": true, "fd12::1": true, "8.8.8.8": true, "2a00:1450::1": true,
		"10.2.0.1": false, "192.168.1.1": false, "127.0.0.1": false, "fe80::1": false, "fd12::1%eth0": false,
		"::ffff:10.1.2.3%eth0": false, "2a00:1450::1%eth0": false,
	} {
		a := netip.MustParseAddr(addr)
		if got := r4.IsPublic(a); got != want {
			t.Errorf("règle, %s : %v", addr, got)
		}
		if got := pub4.IsPublic(a); got != want {
			t.Errorf("vue publique, %s : %v", addr, got)
		}
	}
	if r4.IsPublic(netip.Addr{}) {
		t.Error("adresse vide tenue pour publique")
	}

	v.ResolvConf = filepath.Join(dir, "manque")
	if _, err := v.Rule(); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("sans resolv.conf : %v", err)
	}
}

// deadlineOf is a view that notes the deadline of its questions.
type deadlineOf struct {
	r    Resolver
	note func(time.Time)
}

func (d deadlineOf) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	if t, ok := ctx.Deadline(); ok {
		d.note(t)
	}
	return d.r.LookupNetIP(ctx, network, host)
}

func TestSeenOf(t *testing.T) {
	if v := seenOf(Seen{Addrs: []netip.Addr{netip.MustParseAddr("192.0.2.1")}}); v != nil {
		t.Errorf("non demandée : %+v", v)
	}
	if v := seenOf(Seen{Asked: true, Err: errors.New("muette")}); v == nil || v.Error != "muette" || v.Addrs != nil {
		t.Errorf("muette : %+v", v)
	}
	v := seenOf(Seen{Asked: true, Addrs: []netip.Addr{netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("2001:db8::1")}})
	if v == nil || !slices.Equal(v.Addrs, []string{"192.0.2.1", "2001:db8::1"}) || v.Error != "" {
		t.Errorf("adresses : %+v", v)
	}
	if v := seenOf(Seen{Asked: true}); v == nil || v.Addrs != nil || v.Error != "" {
		t.Errorf("aucune adresse : %+v", v)
	}
}

func TestStateText(t *testing.T) {
	cert, detail := stateText(&acmegestes.State{Previous: make([]acmegestes.CertInfo, 2)})
	if cert != "" || detail != "no commercial set; 2 previous ones" {
		t.Errorf("%q %q", cert, detail)
	}
	cert, detail = stateText(&acmegestes.State{Commercial: &acmegestes.CommercialInfo{
		CertInfo: acmegestes.CertInfo{Fingerprint: fpCommercial}, KeyMatches: true, InService: false, Copyable: true}})
	if cert != "" || detail != "commercial "+fpCommercial+": key that fits yes, in service no, copyable yes; 0 previous ones" {
		t.Errorf("%q %q", cert, detail)
	}
}

// The outcome of a step that failed comes after its detail; a refusal of the agent is a 409.
func TestEventResult(t *testing.T) {
	e := Event{Detail: "3 domaines", Result: ResultOK}
	e.result(failed(http.StatusConflict, ReasonNames, errors.New("refus")))
	if e.Result != ResultRefused || e.Code != ReasonNames || e.Detail != "3 domaines: refus" {
		t.Errorf("refus : %+v", e)
	}
	e = Event{Result: ResultOK}
	e.result(failed(http.StatusBadGateway, ReasonGestures, errors.New("panne")))
	if e.Result != ResultError || e.Code != ReasonGestures || e.Detail != "panne" {
		t.Errorf("erreur : %+v", e)
	}
}

// The rule's notes reach the summary, in their order: the public view silent, then a local server.
func TestControlsNotes(t *testing.T) {
	ca := newControlsAgent(t, nil)
	inner := ca.Names
	ca.Names = func() (*Rule, error) {
		r, err := inner()
		r.Public, r.Local = silent{}, true
		return r, err
	}
	r := ca.controls(controlsBody)
	sum, raw := decodeSummary(t, r)
	if r.StatusCode != http.StatusOK || !slices.Equal(sum.Notes, []string{NotePublicSilent, NoteLocal}) {
		t.Errorf("notes : %d %s", r.StatusCode, raw)
	}
	// The notes go to the line of the rule too: the summary is not shown when a probe fails.
	for _, e := range ca.controlLines(t) {
		if e.Step == StepNames && (!strings.Contains(e.Detail, NotePublicSilent) || !strings.Contains(e.Detail, NoteLocal)) {
			t.Errorf("ligne noms sans les notes : %q", e.Detail)
		}
	}
}

// closing cancels the request when it is asked, then answers when the cancellation reaches it.
type closing struct{ cancel context.CancelFunc }

func (c closing) LookupNetIP(ctx context.Context, _, _ string) ([]netip.Addr, error) {
	c.cancel()
	<-ctx.Done()
	return nil, ctx.Err()
}

// TestControlsClosed: the console closes its request during the rule (the browser left the page):
// the controls stop at the step under way, which says so, without blaming DNS, and nothing is
// probed.
func TestControlsClosed(t *testing.T) {
	ca := newControlsAgent(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	inner := ca.Names
	ca.Names = func() (*Rule, error) {
		r, err := inner()
		r.Public, r.Internal = closing{cancel}, hangs{}
		return r, err
	}
	req := httptest.NewRequest("POST", "/checks", strings.NewReader(controlsBody)).WithContext(ctx)
	req.Header.Set(TokenHeader, "jeton-essai")
	ca.Handler().ServeHTTP(httptest.NewRecorder(), req)
	lines := ca.controlLines(t)
	if got := steps(lines); !slices.Equal(got, []string{StepAsked, StepDomains, StepNames, StepDone}) {
		t.Fatalf("étapes %v", got)
	}
	for _, e := range lines[2:] {
		if e.Result != ResultError || e.Code != "closed" || !strings.HasSuffix(e.Detail, "the console closed the request before the checks ended") {
			t.Errorf("%+v", e)
		}
	}
}

// The agent is stopping (Base ended) while the console's controls run, and each step goes through:
// each line after the request says so. Only a step that fails can be one the stop cut.
func TestControlsAfterStop(t *testing.T) {
	ca := newControlsAgent(t, nil)
	base, cancel := context.WithCancel(context.Background())
	cancel()
	ca.Base = base
	r := ca.controls(controlsBody)
	if _, raw := decodeSummary(t, r); r.StatusCode != http.StatusOK {
		t.Fatalf("%d %s", r.StatusCode, raw)
	}
	lines := ca.controlLines(t)
	if got := steps(lines); !slices.Equal(got, []string{StepAsked, StepDomains, StepNames, StepProbes, StepState, StepDone}) {
		t.Fatalf("étapes %v", got)
	}
	for _, e := range lines[1:] {
		if e.Result != ResultOK || e.Code != "" {
			t.Errorf("%+v", e)
		}
	}
}

// The names that change against the certificate deployed, without case and each once. Names that
// etat counts without listing them make the changes partial.
func TestChangesOf(t *testing.T) {
	if c := changesOf(nil, []string{"example.com"}); c != nil {
		t.Errorf("sans déployé : %+v", c)
	}
	proposed := []string{"example.com", "new.example.com", "webmail.example.com"}
	for _, c := range []struct {
		name    string
		d       acmegestes.CertInfo
		in, out []string
		partial bool
	}{
		{"les mêmes", acmegestes.CertInfo{Names: []string{"Example.com", "webmail.EXAMPLE.com", "new.example.com"}}, nil, nil, false},
		{"entrent et sortent", acmegestes.CertInfo{Names: []string{"example.com", "Old.example.com", "old.example.com", "mail.example.com"}},
			[]string{"new.example.com", "webmail.example.com"}, []string{"old.example.com", "mail.example.com"}, false},
		{"sans noms", acmegestes.CertInfo{}, proposed, nil, false},
		{"incomplets", acmegestes.CertInfo{Names: []string{"example.com"}, OtherNames: 1},
			[]string{"new.example.com", "webmail.example.com"}, nil, true},
	} {
		got := changesOf(&c.d, proposed)
		if got == nil || !slices.Equal(got.In, c.in) || !slices.Equal(got.Out, c.out) || got.Partial != c.partial {
			t.Errorf("%s : %+v", c.name, got)
		}
	}
	for _, c := range []struct {
		c    Changes
		want string
	}{
		{Changes{}, `{}`},
		{Changes{In: []string{"a.example.com"}, Out: []string{"b.example.com"}, Partial: true},
			`{"entering":["a.example.com"],"leaving":["b.example.com"],"incomplete":true}`},
	} {
		if b, err := json.Marshal(c.c); err != nil || string(b) != c.want {
			t.Errorf("%s %v", b, err)
		}
	}
}

// The controls compare the names proposed to the certificate deployed, in the summary and on the
// fin line. Nothing deployed, nothing is said.
func TestControlsChanges(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	etat := gestureAnswer(acmegestes.Response{OK: true, State: &acmegestes.State{
		Deployed: &acmegestes.CertInfo{Fingerprint: fpDeployed, Names: []string{"EXAMPLE.com", "old.example.com"}, OtherNames: 2,
			Issuer: "CN=Autorité commerciale", NotBefore: start, NotAfter: time.Now().AddDate(0, 3, 0).UTC()},
	}})
	ca := newControlsAgent(t, func(s *controlsSetup) { s.etat = etat })
	r := ca.controls(controlsBody)
	sum, raw := decodeSummary(t, r)
	if r.StatusCode != http.StatusOK || !strings.Contains(raw,
		`"changes":{"entering":["autodiscover.example.org","webmail.example.com"],"leaving":["old.example.com"],"incomplete":true}`) {
		t.Fatalf("%d %s", r.StatusCode, raw)
	}
	lines := ca.controlLines(t)
	if e := lines[len(lines)-1]; e.Step != StepDone || e.Detail != "summary "+sum.ID+": 3 names proposed out of 9; "+
		"compared with the deployed one, names that come in: 2, that go out: 1 (deployed names incomplete)" {
		t.Errorf("fin : %+v", e)
	}

	ca = newControlsAgent(t, func(s *controlsSetup) { s.etat = `{"ok":true,"etat":{}}` })
	r = ca.controls(controlsBody)
	sum, raw = decodeSummary(t, r)
	if r.StatusCode != http.StatusOK || sum.Changes != nil || strings.Contains(raw, "changements") {
		t.Fatalf("sans déployé : %d %s", r.StatusCode, raw)
	}
	lines = ca.controlLines(t)
	if e := lines[len(lines)-1]; e.Detail != "summary "+sum.ID+": 3 names proposed out of 9" {
		t.Errorf("fin sans déployé : %+v", e)
	}
}
