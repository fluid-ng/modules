// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

// renewNames: the names of the certificate the renewal starts from: the server's, the
// autodiscover name of one domain, and a name typed.
var renewNames = []string{"example.com", "autodiscover.example.org", "webmail.example.com"}

// renewAgent: an agent that obtained, in automatic, a certificate for renewNames, leaving out the
// autodiscover name of the other domain, example.net: the record a renewal starts from. Its
// gestures answer domaines and etat besides those of an order, with keys the passage takes over;
// the public view sees every name, and the probes pass. The restart the order left to the window is
// cleared. The clock is the test's, from now: the CA dates its certificates by the real one, and
// the agent checks them so; a renewal is made due by its record (dueNow).
type renewAgent struct {
	*obtainAgent
	clock            time.Time
	public, internal fakeResolver
	// down: the names the public view does not answer for.
	down []string
	// cut, when set, runs when deployer arrives, before its answer.
	cut *atomic.Pointer[context.CancelFunc]
}

// silentResolver: a view that does not answer for the names in down.
type silentResolver struct {
	fakeResolver
	down []string
}

func (s silentResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	if slices.Contains(s.down, host) {
		return nil, &net.DNSError{Err: "server misbehaving", Name: host, IsTemporary: true}
	}
	return s.fakeResolver.LookupNetIP(ctx, network, host)
}

func newRenewAgent(t *testing.T) *renewAgent {
	t.Helper()
	cut := &atomic.Pointer[context.CancelFunc]{}
	ob := newObtainAgent(t, func(ob *obtainAgent) {
		ob.set.domains = `{"ok":true,"domaines":["example.org","example.net"],"ecartees":0}`
		ob.set.etat = etatAnswer(time.Now().AddDate(0, 3, 0))
		ob.set.rsa = true
		ob.set.onDeploy = func() {
			if c := cut.Load(); c != nil {
				(*c)()
			}
		}
	})
	ra := &renewAgent{obtainAgent: ob, clock: time.Now().UTC(), cut: cut,
		public: fakeResolver{
			"example.com":              {"198.51.100.10"},
			"autodiscover.example.org": {"198.51.100.10"},
			"autodiscover.example.net": {"198.51.100.10"},
			"autodiscover.example.edu": {"198.51.100.10"},
			"webmail.example.com":      {"198.51.100.10"},
		},
		internal: fakeResolver{"example.com": {"198.51.100.10"}, "autodiscover.example.org": {"198.51.100.10"}},
	}
	ob.rnd = func(time.Duration) time.Duration { return 0 }
	// The turns run in the test's goroutine: the views and the clock change between them only.
	ob.Names = func() (*Rule, error) {
		return &Rule{Public: silentResolver{ra.public, ra.down}, Internal: ra.internal, IsPublic: docPublic}, nil
	}
	ob.now = func() time.Time { return ra.clock }
	rec := &recorder{}
	ob.ports.servers[hp("127.0.0.1:80")] = rec.httpServer(nil, ob.Challenges.ServeHTTP)
	ob.ports.servers[hp("198.51.100.10:80")] = rec.httpServer(nil, ob.Challenges.ServeHTTP)
	ob.Route = Route{Dial: ob.ports.dial, Timeout: 2 * time.Second}
	ob.summary.names = []string{"example.com", "autodiscover.example.org", "autodiscover.example.net", "webmail.example.com"}
	ob.summary.typed = []string{"webmail.example.com"}
	if w, _ := ob.start(t, "/obtenir", orderBody(summaryID, renewNames...)); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if op := ob.status(t).Operation; op == nil || op.Result != ResultOK {
		t.Fatalf("commande: %+v", op)
	}
	st := ob.loadState(t)
	st.Restart = nil
	if err := ob.Store.Save(st); err != nil {
		t.Fatal(err)
	}
	ob.gestes.requests()
	ob.relance.requests()
	return ra
}

func (ra *renewAgent) record(t *testing.T) *Renewal {
	t.Helper()
	r := ra.loadState(t).Renewal
	if r == nil {
		t.Fatal("aucun enregistrement")
	}
	return r
}

// dueAt sets the due date of the record, and gives the record.
func (ra *renewAgent) dueAt(t *testing.T, due time.Time) *Renewal {
	t.Helper()
	st := ra.loadState(t)
	if st.Renewal == nil {
		t.Fatal("aucun enregistrement")
	}
	st.Renewal.Due = due.UTC()
	if err := ra.Store.Save(st); err != nil {
		t.Fatal(err)
	}
	return st.Renewal
}

// dueNow makes the record due a minute before the clock.
func (ra *renewAgent) dueNow(t *testing.T) *Renewal {
	t.Helper()
	return ra.dueAt(t, ra.clock.Add(-time.Minute))
}

// served443 changes what 443 serves.
func (ra *renewAgent) served443(c tls.Certificate) {
	ra.mu.Lock()
	defer ra.mu.Unlock()
	ra.served[443] = c
}

func (ra *renewAgent) now443() tls.Certificate {
	ra.mu.Lock()
	defer ra.mu.Unlock()
	return ra.served[443]
}

// renewLines: the lines of the renewal, alone or by hand.
func renewLines(t *testing.T, ta *testAgent) []Event {
	t.Helper()
	var out []Event
	for _, e := range ta.lines(t) {
		if e.Action == ActionRenew {
			out = append(out, e)
		}
	}
	return out
}

// newRecordAgent: an agent whose state holds r, in version 2, whose 443 serves cert (nothing when
// nil), and whose clock reads at. It has no gestures: a renewal that passes the drift fails there.
func newRecordAgent(t *testing.T, r *Renewal, cert *tls.Certificate, at time.Time) *passageAgent {
	t.Helper()
	pa := newPassageAgent(t, cert)
	keepRecord(t, pa.Store, r)
	pa.setClock(at)
	return pa
}

// The waits after a failure: 1 h, 2 h, 4 h, 8 h, then 12 h.
func TestRetryAfter(t *testing.T) {
	want := []time.Duration{time.Hour, 2 * time.Hour, 4 * time.Hour, 8 * time.Hour, 12 * time.Hour, 12 * time.Hour}
	for i, w := range want {
		if got := retryAfter(i + 1); got != w {
			t.Errorf("échec %d: %v, et non %v", i+1, got, w)
		}
	}
	if retryAfter(0) != time.Hour || retryAfter(maxFailures) != 12*time.Hour {
		t.Errorf("bornes: %v %v", retryAfter(0), retryAfter(maxFailures))
	}
}

// What a turn does with a record: only an automatic one, neither drifted nor withdrawn, is
// renewed at its due date or at its retry, and looked at once its look is due.
func TestRenewalNext(t *testing.T) {
	r := testRecord()
	for _, c := range []struct {
		name        string
		change      func(*Renewal) *Renewal
		at          time.Time
		renew, look bool
	}{
		{"aucun", func(*Renewal) *Renewal { return nil }, r.Due, false, false},
		{"rien de passé", nil, r.NotBefore.Add(time.Hour), false, false},
		{"veille", nil, r.Look, false, true},
		{"échéance", nil, r.Due, true, false},
		{"à la main", func(r *Renewal) *Renewal { r.Mode = ModeManual; return r }, r.Due, false, false},
		{"en dérive", func(r *Renewal) *Renewal { r.Drift = &Drift{At: r.Look, Cert: strings.Repeat("cd", 32)}; return r },
			r.Due, false, false},
		{"retiré", func(r *Renewal) *Renewal { r.Withdrawn = r.Look; return r }, r.Due, false, false},
		{"avant la reprise", func(r *Renewal) *Renewal {
			r.Failures, r.Retry, r.Look = 1, r.Due.Add(time.Hour), r.Due.Add(12*time.Hour)
			return r
		}, r.Due.Add(30 * time.Minute), false, false},
		{"reprise", func(r *Renewal) *Renewal { r.Failures, r.Retry = 1, r.Due.Add(time.Hour); return r }, r.Due.Add(time.Hour), true, false},
	} {
		rec := testRecord()
		if c.change != nil {
			rec = c.change(rec)
		}
		if renew, look := rec.next(c.at); renew != c.renew || look != c.look {
			t.Errorf("%s: renouveler %v, veille %v", c.name, renew, look)
		}
	}
}

// The renewal alone, at its due date: the drift, the controls, the choice of the names, then an
// order, under certificate.acme.renew, without an administrator. The new record keeps the mode,
// who chose it, the typed and the unchecked names; the restart is left to the window. Nothing
// leaves at the minute before, nor at the one after.
func TestRenewAlone(t *testing.T) {
	ra := newRenewAgent(t)
	was := ra.record(t)
	if was.Mode != ModeAuto || !slices.Equal(was.Typed, []string{"webmail.example.com"}) ||
		!slices.Equal(was.Unchecked, []string{"autodiscover.example.net"}) || was.ModeBy == nil {
		t.Fatalf("enregistrement de départ: %+v", was)
	}
	before := len(ra.lines(t))
	ra.dueAt(t, ra.clock.Add(time.Minute))
	ra.wake(context.Background())
	if n := len(ra.lines(t)); n != before || len(ra.deployed()) != 1 {
		t.Fatalf("avant l'échéance: %d lignes de plus, %d déploiements", n-before, len(ra.deployed()))
	}
	// A summary waiting for "Obtenir" was made against the certificate the renewal replaces.
	ra.summary = &summary{id: "r-attente", expires: time.Now().Add(summaryLife)}

	was = ra.dueNow(t)
	ra.wake(context.Background())
	deploys := ra.deployed()
	if len(deploys) != 2 {
		t.Fatalf("deployer: %d", len(deploys))
	}
	leaf := deployedLeaf(t, ra.obtainAgent)
	fp := acmegestes.Fingerprint(leaf)
	if !slices.Equal(leaf.DNSNames, renewNames) {
		t.Errorf("noms: %v", leaf.DNSNames)
	}
	st := ra.loadState(t)
	r := st.Renewal
	if r == nil || r.Cert != fp || r.Cert == was.Cert || r.Env != EnvStaging || r.KeyBits != 3072 ||
		!slices.Equal(r.Names, renewNames) || !slices.Equal(r.Typed, was.Typed) || !slices.Equal(r.Unchecked, was.Unchecked) ||
		r.Mode != ModeAuto || r.ModeBy == nil || *r.ModeBy != *was.ModeBy || !r.ModeAt.Equal(was.ModeAt) || r.Failures != 0 ||
		!r.Retry.IsZero() || r.Drift != nil || !r.TakenOver.IsZero() || !r.Due.Equal(r.NotBefore.Add(r.NotAfter.Sub(r.NotBefore)/3*2)) {
		t.Errorf("nouvel enregistrement: %+v", r)
	}
	if st.Restart == nil || st.Restart.Cert != fp {
		t.Errorf("redémarrage laissé à la fenêtre: %+v", st.Restart)
	}
	if ra.summary != nil {
		t.Errorf("récapitulatif encore là: %+v", ra.summary)
	}

	lines := renewLines(t, ra.testAgent)
	want := []string{StepAsked, StepDrift, StepDomains, StepNames, StepProbes, StepState, StepChoice, StepKey, StepOrder}
	if got := steps(lines); len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
		t.Fatalf("étapes: %v", got)
	}
	if got := afterChain(t, lines); !slices.Equal(got, []string{StepBefore, StepDeploy, StepPending, StepReload, StepCheck, StepDone}) {
		t.Errorf("après la chaîne: %v", got)
	}
	for i, e := range lines {
		if e.Admin != nil || e.Command != lines[0].Command || (i > 0 && e.Result != ResultOK) || e.Env != EnvStaging {
			t.Errorf("ligne %d: %+v", i, e)
		}
	}
	if e := lines[0]; e.Cert != was.Cert || !slices.Equal(e.Names, renewNames) || e.Detail != "decision taken alone (§ 7): "+
		"due on "+day(was.Due.Local())+", automatic mode chosen by "+was.ModeBy.Name+" on "+day(was.ModeAt.Local()) {
		t.Errorf("demande: %+v", e)
	}
	if e := lineOf(t, lines, StepDrift); e.Cert != was.Cert || e.Detail != "port 443 serves the agent's latest certificate" {
		t.Errorf("dérive: %+v", e)
	}
	if e := lineOf(t, lines, StepChoice); !slices.Equal(e.Names, renewNames) || e.Detail != "names chosen: "+
		strings.Join(renewNames, ", ")+"; unchecked by an administrator, they stay out: autodiscover.example.net" {
		t.Errorf("choice: %+v", e)
	}
	if e := lines[len(lines)-1]; e.Cert != fp || !strings.Contains(e.Detail, "renewal planned on "+day(r.Due.Local())) {
		t.Errorf("fin: %+v", e)
	}
	op := ra.status(t).Operation
	if op == nil || op.Action != ActionRenew || op.Command != lines[0].Command || op.Result != ResultOK || op.Cert != fp ||
		!slices.Equal(op.Names, renewNames) {
		t.Errorf("opération: %+v", op)
	}
	if !ra.act.TryLock() {
		t.Fatal("verrou gardé après la fin")
	}
	ra.act.Unlock()

	n := len(ra.lines(t))
	ra.clock = ra.clock.Add(time.Minute)
	ra.renewTurn(context.Background())
	if len(ra.lines(t)) != n || len(ra.deployed()) != 2 {
		t.Errorf("la minute suivante: %d lignes de plus, %d déploiements", len(ra.lines(t))-n, len(ra.deployed()))
	}
}

// The names, judged again: a domain added enters with its autodiscover name, a name the public
// view no longer sees goes out, a name unchecked stays out though it still points, and a name the
// public view does not answer for, seen by the internal one, is left out. The line says each.
func TestRenewNames(t *testing.T) {
	ra := newRenewAgent(t)
	was := ra.record(t)
	ra.set.domains = `{"ok":true,"domaines":["example.org","example.net","example.edu","example.info"],"ecartees":0}`
	ra.internal["autodiscover.example.info"] = []string{"198.51.100.10"}
	ra.down = []string{"autodiscover.example.info"}
	delete(ra.public, "autodiscover.example.org")
	ra.dueNow(t)
	ra.renewTurn(context.Background())

	want := []string{"example.com", "autodiscover.example.edu", "webmail.example.com"}
	if leaf := deployedLeaf(t, ra.obtainAgent); len(ra.deployed()) != 2 || !slices.Equal(leaf.DNSNames, want) {
		t.Fatalf("déployé: %d, noms %v", len(ra.deployed()), leaf.DNSNames)
	}
	r := ra.record(t)
	if !slices.Equal(r.Names, want) || !slices.Equal(r.Typed, was.Typed) || !slices.Equal(r.Unchecked, was.Unchecked) {
		t.Errorf("enregistrement: %+v", r)
	}
	e := lineOf(t, renewLines(t, ra.testAgent), StepChoice)
	if e.Detail != "names chosen: example.com, autodiscover.example.edu, webmail.example.com; come in, compared with the "+
		"agent's certificate: autodiscover.example.edu; go out: autodiscover.example.org; unchecked by an "+
		"administrator, they stay out: autodiscover.example.net; seen without the public view, left out in "+
		"automatic mode: autodiscover.example.info" {
		t.Errorf("choice: %q", e.Detail)
	}
}

// A host that goes up from a state of version 1 has a journal whose deployment lines carry the
// names of before: Obtain and Renew were certificat.acme.obtenir and certificat.acme.renouveler. The
// passage finds its deployment line there, and takes the certificate over all the same.
func TestTakenOverFromFormerNames(t *testing.T) {
	ra := newRenewAgent(t)
	served := ra.record(t)
	st := ra.loadState(t)
	st.Version, st.Renewal = oldStateVersion, nil
	if err := ra.Store.Save(st); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(ra.journal)
	if err != nil {
		t.Fatal(err)
	}
	former := strings.NewReplacer("certificate.acme.obtain", "certificat.acme.obtenir", "certificate.acme.renew", "certificat.acme.renouveler")
	if err := os.WriteFile(ra.journal, []byte(former.Replace(string(b))), 0o600); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "certificat.") || !strings.Contains(former.Replace(string(b)), "certificat.acme.obtenir") {
		t.Fatal("the journal of the test has no deployment line to rename")
	}
	ra.passageTurn(context.Background())
	if was := ra.record(t); was == nil || was.TakenOver.IsZero() || was.Cert != served.Cert {
		t.Fatalf("not taken over from the former names: %+v", was)
	}
	if found, ok, err := ra.Journal.Deployed(served.Cert); err != nil || !ok || found.Action != "certificat.acme.obtenir" && found.Action != "certificat.acme.renouveler" {
		t.Errorf("Deployed: %+v %v %v", found, ok, err)
	}
}

// A state of version 1 whose certificate carries a name typed and leaves out a name proposed: the
// passage takes it over, in automatic; its first renewal sets the typed and the unchecked against
// the names its controls propose, and asks the names in service again, those alone.
func TestRenewTakenOver(t *testing.T) {
	ra := newRenewAgent(t)
	served := ra.record(t)
	st := ra.loadState(t)
	st.Version, st.Renewal = oldStateVersion, nil
	if err := ra.Store.Save(st); err != nil {
		t.Fatal(err)
	}
	ra.passageTurn(context.Background())
	was := ra.record(t)
	if was.TakenOver.IsZero() || was.ModeBy != nil || was.Typed != nil || was.Unchecked != nil || was.Cert != served.Cert ||
		!slices.Equal(was.Names, renewNames) {
		t.Fatalf("repris: %+v", was)
	}

	was = ra.dueNow(t)
	ra.renewTurn(context.Background())
	if leaf := deployedLeaf(t, ra.obtainAgent); len(ra.deployed()) != 2 || !slices.Equal(leaf.DNSNames, renewNames) {
		t.Fatalf("déployé: %d, noms %v", len(ra.deployed()), leaf.DNSNames)
	}
	r := ra.record(t)
	if !slices.Equal(r.Typed, []string{"webmail.example.com"}) || !slices.Equal(r.Unchecked, []string{"autodiscover.example.net"}) ||
		!r.TakenOver.IsZero() || r.ModeBy != nil || !r.ModeAt.Equal(was.ModeAt) || r.Mode != ModeAuto {
		t.Errorf("enregistrement: %+v", r)
	}
	lines := renewLines(t, ra.testAgent)
	if !strings.Contains(lines[0].Detail, "automatic mode chosen by the agent, when the state went to version 2, on "+
		day(was.ModeAt.Local())) {
		t.Errorf("demande: %q", lines[0].Detail)
	}
	if e := lineOf(t, lines, StepChoice); !strings.HasSuffix(e.Detail, "; unchecked by an administrator, they stay out: "+
		"autodiscover.example.net; certificate taken from the version 1 state: typed names established: webmail.example.com; "+
		"unchecked names established: autodiscover.example.net") || strings.Contains(e.Detail, "come in") ||
		strings.Contains(e.Detail, "go out") {
		t.Errorf("choice: %q", e.Detail)
	}
}

// 443 serves another certificate: the renewal stops at the drift, refused, without counting its
// try; the drift is in the record, and nothing is tried after it. Automatic is refused on it.
func TestRenewDrift(t *testing.T) {
	ra := newRenewAgent(t)
	was := ra.record(t)
	other, otherFP := testCert(t, 2)
	ra.served443(other)
	was = ra.dueNow(t)
	ra.renewTurn(context.Background())

	if len(ra.deployed()) != 1 || len(ra.gestes.requests()) != 0 {
		t.Fatal("un geste est parti")
	}
	r := ra.record(t)
	if r.Drift == nil || r.Drift.Cert != otherFP || !r.Drift.At.Equal(ra.clock) || r.Failures != 0 || !r.Retry.IsZero() ||
		r.Cert != was.Cert {
		t.Errorf("enregistrement: %+v", r)
	}
	lines := renewLines(t, ra.testAgent)
	if got := steps(lines); !slices.Equal(got, []string{StepAsked, StepDrift, StepDone}) {
		t.Fatalf("étapes: %v", got)
	}
	for _, e := range lines[1:] {
		if e.Result != ResultRefused || e.Code != ReasonDrift || !strings.Contains(e.Detail, "port 443 serves certificate "+
			otherFP+", which is not the agent's latest ("+was.Cert+"): the automatic renewal is suspended") {
			t.Errorf("%s: %+v", e.Step, e)
		}
	}
	if !strings.HasPrefix(lines[2].Detail, "the drift is written: the attempt is not counted: ") {
		t.Errorf("fin: %q", lines[2].Detail)
	}
	if op := ra.status(t).Operation; op == nil || op.Result != ResultError || op.Reason != ReasonDrift {
		t.Errorf("opération: %+v", op)
	}
	n := len(ra.lines(t))
	at := ra.clock
	for _, d := range []time.Duration{time.Minute, 13 * time.Hour, 30 * 24 * time.Hour} {
		ra.clock = at.Add(d)
		ra.wake(context.Background())
	}
	if len(ra.lines(t)) != n {
		t.Errorf("après la dérive: %d lignes de plus", len(ra.lines(t))-n)
	}
	if w := putMode(ra.testAgent, ModeAuto); w.Code != http.StatusConflict || refusalOf(t, w).Reason != ReasonMode {
		t.Errorf("automatique: %d %s", w.Code, w.Body)
	}
}

// 443 gives no certificate: a failure, counted, with its retry an hour later; nothing leaves
// before it. The certificate ends within 7 days: each failure alerts. At the retry, 443 serves
// again, and the renewal goes through, its failures back to zero.
func TestRenewSilent(t *testing.T) {
	ra := newRenewAgent(t)
	was := ra.record(t)
	good := ra.now443()
	ra.served443(tls.Certificate{})
	was = ra.dueNow(t)
	at := ra.clock
	ra.renewTurn(context.Background())

	r := ra.record(t)
	if r.Failures != 1 || !r.Retry.Equal(at.Add(time.Hour)) || r.Drift != nil || len(ra.deployed()) != 1 {
		t.Fatalf("enregistrement: %+v", r)
	}
	lines := renewLines(t, ra.testAgent)
	if got := steps(lines); !slices.Equal(got, []string{StepAsked, StepDrift, StepDone, StepAlert}) {
		t.Fatalf("étapes: %v", got)
	}
	if e := lines[1]; e.Result != ResultError || e.Code != ReasonSilent || !strings.HasPrefix(e.Detail, "port 443 gives no certificate") {
		t.Errorf("dérive: %+v", e)
	}
	if e := lines[2]; e.Result != ResultError || e.Code != ReasonSilent ||
		!strings.HasPrefix(e.Detail, "failure 1, retry on "+day(at.Add(time.Hour).Local())+": ") {
		t.Errorf("fin: %+v", e)
	}
	if e := lines[3]; e.Result != ResultError || e.Code != ReasonExpiry || e.Command != lines[0].Command || e.Admin != nil ||
		e.Detail != "the agent's certificate ends on "+day(was.NotAfter.Local())+", in less than 7 days, and its automatic "+
			"renewal failed (failure 1): retry on "+day(at.Add(time.Hour).Local()) {
		t.Errorf("alerte: %+v", e)
	}

	n := len(ra.lines(t))
	ra.clock = at.Add(59 * time.Minute)
	ra.renewTurn(context.Background())
	if len(ra.lines(t)) != n {
		t.Fatal("parti avant la reprise")
	}
	ra.served443(good)
	ra.clock = at.Add(time.Hour)
	ra.renewTurn(context.Background())
	if r := ra.record(t); len(ra.deployed()) != 2 || r.Failures != 0 || !r.Retry.IsZero() || r.Cert == was.Cert {
		t.Errorf("à la reprise: %d déploiements, %+v", len(ra.deployed()), r)
	}
	lines = renewLines(t, ra.testAgent)[4:]
	if !strings.HasSuffix(lines[0].Detail, "; resumed after 1 failure") || lines[len(lines)-1].Result != ResultOK {
		t.Errorf("reprise: %q, fin %+v", lines[0].Detail, lines[len(lines)-1])
	}
}

// The limit in production holds for the renewal too: refused at the choice, a failure counted,
// nothing ordered.
func TestRenewLimit(t *testing.T) {
	ra := newRenewAgent(t)
	ra.summary = &summary{}
	ra.production(t)
	ra.summary = nil
	st := ra.loadState(t)
	st.Renewal.Env = EnvProduction
	for range SameSetMax {
		st.Record(renewNames, time.Now().Add(-time.Hour))
	}
	if err := ra.Store.Save(st); err != nil {
		t.Fatal(err)
	}
	ra.dueNow(t)
	ra.renewTurn(context.Background())

	if len(ra.deployed()) != 1 || slices.ContainsFunc(ra.gestes.requests(), func(r string) bool { return strings.Contains(r, `"demande"`) }) {
		t.Fatal("une commande est partie")
	}
	if r := ra.record(t); r.Failures != 1 || !r.Retry.Equal(ra.clock.Add(time.Hour)) {
		t.Errorf("enregistrement: %+v", r)
	}
	lines := renewLines(t, ra.testAgent)
	e := lineOf(t, lines, StepChoice)
	if e.Result != ResultRefused || e.Code != ReasonLimit || e.Env != EnvProduction || !slices.Equal(e.Names, renewNames) {
		t.Errorf("choice: %+v", e)
	}
	if e := lineOf(t, lines, StepDone); e.Result != ResultRefused || e.Code != ReasonLimit {
		t.Errorf("fin: %+v", e)
	}
}

// The failures in a row: each counted before it leaves, its retry 1, 2, 4, 8, then 12 h after it.
// The certificate ends in more than 7 days: no alert.
func TestRenewRetries(t *testing.T) {
	r := testRecord()
	at := r.Due.Add(time.Minute)
	pa := newRecordAgent(t, r, nil, at)
	for i, wait := range []time.Duration{time.Hour, 2 * time.Hour, 4 * time.Hour, 8 * time.Hour, 12 * time.Hour} {
		pa.setClock(at)
		pa.renewTurn(context.Background())
		got := pa.loaded(t).Renewal
		if got.Failures != i+1 || !got.Retry.Equal(at.Add(wait)) {
			t.Fatalf("échec %d: %d, reprise %v", i+1, got.Failures, got.Retry)
		}
		at = got.Retry
	}
	lines := renewLines(t, pa.testAgent)
	if len(lines) != 15 || slices.ContainsFunc(lines, func(e Event) bool { return e.Step == StepAlert }) {
		t.Errorf("%d lignes: %v", len(lines), steps(lines))
	}
	if !strings.HasSuffix(lines[12].Detail, "; resumed after 4 failures") {
		t.Errorf("cinquième demande: %q", lines[12].Detail)
	}
}

// Under 7 days before the end, each failure alerts, not once only.
func TestRenewAlert(t *testing.T) {
	r := testRecord()
	at := r.NotAfter.Add(-3 * 24 * time.Hour)
	pa := newRecordAgent(t, r, nil, at)
	pa.renewTurn(context.Background())
	pa.setClock(at.Add(time.Hour))
	pa.renewTurn(context.Background())
	var alerts []Event
	for _, e := range renewLines(t, pa.testAgent) {
		if e.Step == StepAlert {
			alerts = append(alerts, e)
		}
	}
	if len(alerts) != 2 || alerts[0].Command == alerts[1].Command || !strings.Contains(alerts[1].Detail, "(failure 2)") {
		t.Errorf("alertes: %+v", alerts)
	}
}

// Nothing is done with a record by hand, drifted, withdrawn, or not yet due; nor while another
// action holds the lock, which marks nothing.
func TestRenewIdle(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(*Renewal)
		at     func(*Renewal) time.Time
		busy   bool
	}{
		{"à la main", func(r *Renewal) { r.Mode = ModeManual }, nil, false},
		{"en dérive", func(r *Renewal) { r.Drift = &Drift{At: r.NotBefore, Cert: strings.Repeat("cd", 32)} }, nil, false},
		{"retiré", func(r *Renewal) { r.Withdrawn = r.NotBefore }, nil, false},
		{"pas encore", nil, func(r *Renewal) time.Time { return r.Look.Add(-time.Minute) }, false},
		{"occupé", nil, nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := testRecord()
			if c.change != nil {
				c.change(r)
			}
			at := r.Due.Add(time.Minute)
			if c.at != nil {
				at = c.at(r)
			}
			pa := newRecordAgent(t, r, nil, at)
			before := pa.stateFileBytes(t)
			if c.busy {
				pa.act.Lock()
			}
			pa.wake(context.Background())
			if c.busy {
				pa.act.Unlock()
			}
			if len(pa.lines(t)) != 0 || pa.stateFileBytes(t) != before {
				t.Errorf("%d lignes, état changé: %v", len(pa.lines(t)), pa.stateFileBytes(t) != before)
			}
			if c.busy {
				pa.wake(context.Background())
				if pa.loaded(t).Renewal.Failures != 1 {
					t.Error("le tour suivant ne reprend pas")
				}
			}
		})
	}
}

// The state does not write: nothing leaves, and it is said once. Once it writes again, the
// renewal leaves.
func TestRenewStateFails(t *testing.T) {
	r := testRecord()
	pa := newRecordAgent(t, r, nil, r.Due.Add(time.Minute))
	if err := os.Chmod(pa.state, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(pa.state, 0o700) })
	pa.renewTurn(context.Background())
	pa.renewTurn(context.Background())
	lines := renewLines(t, pa.testAgent)
	if len(lines) != 1 || lines[0].Step != StepAlert || lines[0].Code != ReasonState ||
		!strings.HasPrefix(lines[0].Detail, "The automatic renewal does not write the state: nothing is started: ") {
		t.Fatalf("lignes: %+v", lines)
	}
	if err := os.Chmod(pa.state, 0o700); err != nil {
		t.Fatal(err)
	}
	pa.renewTurn(context.Background())
	if got := steps(renewLines(t, pa.testAgent)); !slices.Equal(got, []string{StepAlert, StepAsked, StepDrift, StepDone}) {
		t.Errorf("étapes: %v", got)
	}
	if pa.loaded(t).Renewal.Failures != 1 {
		t.Error("essai non compté")
	}
}

// The agent stops before the gesture demande: the try is given back, and the fin line says so.
func TestRenewStops(t *testing.T) {
	r := testRecord()
	pa := newRecordAgent(t, r, nil, r.Due.Add(time.Minute))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	pa.renewTurn(ctx)
	if got := pa.loaded(t).Renewal; got.Failures != 0 || !got.Retry.IsZero() {
		t.Errorf("essai gardé: %+v", got)
	}
	lines := renewLines(t, pa.testAgent)
	if got := steps(lines); !slices.Equal(got, []string{StepAsked, StepDrift, StepDone}) {
		t.Fatalf("étapes: %v", got)
	}
	if e := lines[1]; e.Code != ReasonStop {
		t.Errorf("dérive: %+v", e)
	}
	if e := lines[2]; e.Code != ReasonStop || !strings.HasPrefix(e.Detail, "the demande gesture did not leave: the attempt is not counted: ") {
		t.Errorf("fin: %+v", e)
	}
}

// cancelResolver cancels the turn when it is asked, then answers as its view does.
type cancelResolver struct {
	fakeResolver
	cancel context.CancelFunc
}

func (c cancelResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	c.cancel()
	return c.fakeResolver.LookupNetIP(ctx, network, host)
}

// The agent stops during the controls of a renewal: the try is given back, and no line says the
// console closed its request, which only the controls asked by the console can say.
func TestRenewStopsInControls(t *testing.T) {
	ra := newRenewAgent(t)
	ra.dueNow(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ra.Names = func() (*Rule, error) {
		return &Rule{Public: cancelResolver{ra.public, cancel}, Internal: ra.internal, IsPublic: docPublic}, nil
	}
	ra.renewTurn(ctx)
	if r := ra.record(t); r.Failures != 0 || !r.Retry.IsZero() {
		t.Errorf("essai gardé: %+v", r)
	}
	lines := renewLines(t, ra.testAgent)
	if got := steps(lines); !slices.Contains(got, StepNames) || got[len(got)-1] != StepDone {
		t.Fatalf("étapes: %v", got)
	}
	if e := lines[len(lines)-1]; !strings.HasPrefix(e.Detail, "the demande gesture did not leave: the attempt is not counted: ") {
		t.Errorf("fin: %+v", e)
	}
	for _, e := range lines {
		if e.Code == ReasonClosed {
			t.Errorf("%s: %+v", e.Step, e)
		}
	}
}

// The agent stops (Base ended, as in production) during the rule of the names of a renewal, whose
// two views give the error of their context: the line of the names says the stop, as an order
// does, and not the words of the call cut.
func TestRenewStopsInControlsSaysSo(t *testing.T) {
	ra := newRenewAgent(t)
	ra.dueNow(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ra.Base = ctx
	ra.Names = func() (*Rule, error) {
		return &Rule{Public: closing{cancel}, Internal: hangs{}, IsPublic: docPublic}, nil
	}
	ra.renewTurn(ctx)
	if r := ra.record(t); r.Failures != 0 || !r.Retry.IsZero() {
		t.Errorf("essai gardé: %+v", r)
	}
	stopSaid(t, renewLines(t, ra.testAgent), StepNames)
}

// The agent stops during the probes of a renewal: the failure of the route carries the probes'
// words only, without their error; read under the context the stop ended, it is the stop too.
func TestRenewStopsInProbes(t *testing.T) {
	ra := newRenewAgent(t)
	ra.dueNow(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ra.Base = ctx
	ra.ports.servers[hp("127.0.0.1:80")] = func(c net.Conn) {
		cancel()
		_ = c.Close()
	}
	ra.renewTurn(ctx)
	if r := ra.record(t); r.Failures != 0 || !r.Retry.IsZero() {
		t.Errorf("essai gardé: %+v", r)
	}
	stopSaid(t, renewLines(t, ra.testAgent), StepProbes)
}

// stopSaid: the controls of a renewal stop at step, whose line says the agent's stop, without the
// words of what was cut; the fin line follows it, and says the stop too.
func stopSaid(t *testing.T, lines []Event, step string) {
	t.Helper()
	const stop = "the agent is stopping: the step under way is cut, and nothing follows"
	got := steps(lines)
	if len(got) < 2 || got[len(got)-2] != step || got[len(got)-1] != StepDone {
		t.Fatalf("étapes: %v", got)
	}
	if e := lines[len(lines)-2]; e.Code != ReasonStop || e.Detail != stop {
		t.Errorf("%s: %+v", step, e)
	}
	if e := lines[len(lines)-1]; e.Code != ReasonStop ||
		e.Detail != "the demande gesture did not leave: the attempt is not counted: "+stop {
		t.Errorf("fin: %+v", e)
	}
	for _, e := range lines {
		if strings.Contains(e.Detail, "context canceled") {
			t.Errorf("%s: %q", e.Step, e.Detail)
		}
	}
}

// The agent stops once deployer is sent: the renewal goes to its end, as an order does
// (TestStopBound). The certificate deployed is checked and recorded, its failures at zero.
func TestRenewStopsAfterDeploy(t *testing.T) {
	ra := newRenewAgent(t)
	was := ra.dueNow(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ra.cut.Store(&cancel)
	ra.renewTurn(ctx)
	if ctx.Err() == nil {
		t.Fatal("deployer n'est pas arrivé")
	}
	if r := ra.record(t); len(ra.deployed()) != 2 || r.Cert == was.Cert || r.Failures != 0 || !r.Retry.IsZero() {
		t.Errorf("%d déploiements, enregistrement %+v", len(ra.deployed()), r)
	}
	lines := renewLines(t, ra.testAgent)
	if got := afterChain(t, lines); !slices.Equal(got, []string{StepBefore, StepDeploy, StepPending, StepReload, StepCheck, StepDone}) {
		t.Errorf("après la chaîne: %v", got)
	}
	if e := lines[len(lines)-1]; e.Result != ResultOK {
		t.Errorf("fin: %+v", e)
	}
}

// The look at the drift, between two renewals: 443 serves the agent's certificate, or nothing; the
// next look is drawn, without a line. 443 serves another: the drift is written and said once, and
// nothing follows.
func TestLookDrift(t *testing.T) {
	r := testRecord()
	cert, fp := rsaCert(t, 11, r.NotBefore, r.NotAfter, r.Names...)
	r.Cert = fp
	at := r.Look.Add(time.Minute)
	pa := newRecordAgent(t, r, cert, at)
	pa.renewTurn(context.Background())
	if got := pa.loaded(t).Renewal; !got.Look.Equal(at.Add(lookEvery-lookSpread)) || got.Drift != nil || len(pa.lines(t)) != 0 {
		t.Fatalf("même certificat: %+v, %d lignes", got, len(pa.lines(t)))
	}
	pa.serve(nil)
	at = at.Add(12 * time.Hour)
	pa.setClock(at)
	pa.renewTurn(context.Background())
	if got := pa.loaded(t).Renewal; !got.Look.Equal(at.Add(lookEvery-lookSpread)) || got.Drift != nil || got.Failures != 0 ||
		len(pa.lines(t)) != 0 {
		t.Fatalf("443 muet: %+v, %d lignes", got, len(pa.lines(t)))
	}

	other, otherFP := rsaCert(t, 12, r.NotBefore, r.NotAfter, r.Names...)
	pa.serve(other)
	at = at.Add(12 * time.Hour)
	pa.setClock(at)
	pa.renewTurn(context.Background())
	got := pa.loaded(t).Renewal
	if got.Drift == nil || got.Drift.Cert != otherFP || !got.Drift.At.Equal(at) || got.Failures != 0 {
		t.Fatalf("dérive: %+v", got)
	}
	lines := renewLines(t, pa.testAgent)
	if len(lines) != 1 || lines[0].Step != StepDrift || lines[0].Result != ResultRefused || lines[0].Code != ReasonDrift ||
		lines[0].Cert != fp || lines[0].Admin != nil || !strings.Contains(lines[0].Detail, otherFP) {
		t.Fatalf("lignes: %+v", lines)
	}
	pa.setClock(r.Due.Add(time.Minute))
	pa.wake(context.Background())
	if len(pa.lines(t)) != 1 {
		t.Errorf("après la dérive: %d lignes", len(pa.lines(t)))
	}
}

// The line of a drift seen at a look does not write: the agent is stopping, and the record goes
// back to what it was, for the look of its next start.
func TestLookDriftJournalFails(t *testing.T) {
	r := testRecord()
	other, _ := rsaCert(t, 13, r.NotBefore, r.NotAfter, r.Names...)
	pa := newRecordAgent(t, r, other, r.Look.Add(time.Minute))
	before := pa.stateFileBytes(t)
	pa.Journal.Close()
	pa.renewTurn(context.Background())
	if pa.stateFileBytes(t) != before || len(pa.stopCalls()) != 1 {
		t.Errorf("état changé %v, arrêts %d", pa.stateFileBytes(t) != before, len(pa.stopCalls()))
	}
}

// The choice of the names in automatic: the server's always; the others proposed, seen by the
// public view, and not unchecked; the public probe leaves nothing out. When the public view did
// not conclude for the server's name, it goes alone.
func TestAutoChoice(t *testing.T) {
	sn := func(name string, proposed bool, view View, probe bool) SummaryName {
		return SummaryName{Name: name, Proposed: proposed, View: view, PublicProbe: &Routed{OK: probe}}
	}
	sum := &Summary{Names: []SummaryName{
		sn("example.com", true, ViewPublic, true),
		sn("autodiscover.example.org", true, ViewPublic, true),
		sn("autodiscover.example.net", true, ViewPublic, true),
		sn("autodiscover.example.edu", true, ViewPublic, false),
		sn("autodiscover.example.info", true, ViewInternal, true),
		sn("autodiscover.example.biz", false, ViewPublic, true),
		sn("webmail.example.com", true, ViewPublic, true),
	}}
	was := testRecord()
	was.Names = []string{"example.com", "autodiscover.example.org", "autodiscover.example.info", "webmail.example.com", "vieux.example.com"}
	names, detail := autoChoice(sum, was, was.Typed, []string{"autodiscover.example.net"})
	if want := []string{"example.com", "autodiscover.example.org", "autodiscover.example.edu", "webmail.example.com"}; !slices.Equal(names, want) {
		t.Errorf("noms: %v", names)
	}
	if detail != "names chosen: example.com, autodiscover.example.org, autodiscover.example.edu, webmail.example.com; "+
		"come in, compared with the agent's certificate: autodiscover.example.edu; go out: autodiscover.example.info, "+
		"vieux.example.com; unchecked by an administrator, they stay out: autodiscover.example.net; seen without the public view, "+
		"left out in automatic mode: autodiscover.example.info; public probe failed, with no effect on the "+
		"choice: autodiscover.example.edu" {
		t.Errorf("ligne: %q", detail)
	}

	// The public view did not conclude for the server's name: it goes alone, whatever the others say.
	for i := range sum.Names {
		sum.Names[i].View = ViewInternal
	}
	sum.Names[1].View = ViewPublic
	was.Names, was.TakenOver = []string{"example.com"}, was.NotBefore
	names, detail = autoChoice(sum, was, nil, nil)
	if !slices.Equal(names, []string{"example.com"}) || !strings.Contains(detail, "seen without the public view, left out in "+
		"automatic mode: autodiscover.example.org, autodiscover.example.net, autodiscover.example.edu, autodiscover.example.info, "+
		"webmail.example.com") || !strings.HasSuffix(detail, "; certificate taken from the version 1 state: typed names "+
		"established: none; unchecked names established: none") {
		t.Errorf("serveur seul: %v %q", names, detail)
	}
}

// The names of a record taken over from version 1: unchecked, those the controls propose among
// the server's and the domains' that the certificate does not carry; typed, the names of the
// certificate that are not proposed so, an autodiscover name the rule leaves out among them.
func TestEstablish(t *testing.T) {
	sum := &Summary{
		own: []string{"example.com", "autodiscover.example.org", "autodiscover.example.net", "autodiscover.example.edu"},
		Names: []SummaryName{{Name: "example.com", Proposed: true}, {Name: "autodiscover.example.org", Proposed: true},
			{Name: "autodiscover.example.net", Proposed: true}, {Name: "autodiscover.example.edu"},
			{Name: "webmail.example.com", Proposed: true}},
	}
	typed, unchecked := establish([]string{"example.com", "autodiscover.example.org", "autodiscover.example.edu",
		"webmail.example.com"}, sum)
	if !slices.Equal(typed, []string{"autodiscover.example.edu", "webmail.example.com"}) ||
		!slices.Equal(unchecked, []string{"autodiscover.example.net"}) {
		t.Errorf("saisis %v, décochés %v", typed, unchecked)
	}
}
