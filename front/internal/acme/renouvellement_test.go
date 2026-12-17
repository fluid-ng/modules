// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

// testRecord: a record that check takes, of 90 days, due at its two thirds.
func testRecord() *Renewal {
	nb := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	return &Renewal{
		Cert: strings.Repeat("ab", 32), Env: EnvStaging, KeyBits: 2048, Names: []string{"example.com", "webmail.example.com"},
		Typed: []string{"webmail.example.com"}, Unchecked: []string{"autodiscover.example.org"},
		NotBefore: nb, NotAfter: nb.AddDate(0, 0, 90), Mode: ModeAuto, ModeBy: &Admin{Name: "admin@example.org", ID: adminID},
		ModeAt: nb, Due: nb.AddDate(0, 0, 60), Look: nb.Add(12 * time.Hour),
	}
}

// keepRecord writes r in the state, in version 2, keeping the rest.
func keepRecord(t *testing.T, s *StateStore, r *Renewal) {
	t.Helper()
	st, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	st.Version, st.Renewal = stateVersion, r
	if err := s.Save(st); err != nil {
		t.Fatal(err)
	}
}

// The record goes through etat.json whole, under the names of § 6.5; the fields of a record that
// has neither failed, drifted, been withdrawn nor been taken over are not written.
func TestRenewalState(t *testing.T) {
	ta := newTestAgent(t, newMailboxd(t, granting(infoOK, nil)))
	r := testRecord()
	r.Failures, r.Retry = 2, r.Due.Add(2*time.Hour)
	r.Drift = &Drift{At: r.Due, Cert: strings.Repeat("cd", 32)}
	r.Withdrawn, r.TakenOver = r.Due.Add(time.Hour), r.NotBefore.Add(time.Hour)
	st := NewState()
	st.Renewal = r
	if err := ta.Store.Save(st); err != nil {
		t.Fatal(err)
	}
	got, err := ta.Store.Load()
	if err != nil || got.Version != stateVersion {
		t.Fatalf("%+v %v", got, err)
	}
	want, _ := json.Marshal(st)
	have, _ := json.Marshal(got)
	if !bytes.Equal(want, have) {
		t.Errorf("relu :\n%s\nécrit :\n%s", have, want)
	}
	file := func() []byte {
		b, err := os.ReadFile(filepath.Join(ta.state, stateFile))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	b := file()
	for _, k := range []string{`"version": 2`, `"renouvellement"`, `"certificat"`, `"environnement"`, `"taille"`, `"noms"`,
		`"saisis"`, `"decoches"`, `"debut"`, `"fin"`, `"mode"`, `"mode_par"`, `"mode_le"`, `"echeance"`, `"veille"`, `"echecs"`,
		`"reprise"`, `"derive"`, `"le"`, `"empreinte"`, `"retire"`, `"repris"`} {
		if !bytes.Contains(b, []byte(k)) {
			t.Errorf("%s manque :\n%s", k, b)
		}
	}

	r = testRecord()
	r.ModeBy, r.Typed, r.Unchecked = nil, nil, nil
	st.Renewal = r
	if err := ta.Store.Save(st); err != nil {
		t.Fatal(err)
	}
	b = file()
	for _, k := range []string{`"mode_par"`, `"saisis"`, `"decoches"`, `"echecs"`, `"reprise"`, `"derive"`, `"retire"`, `"repris"`} {
		if bytes.Contains(b, []byte(k)) {
			t.Errorf("%s écrit :\n%s", k, b)
		}
	}
	if got, err := ta.Store.Load(); err != nil || got.Renewal == nil || got.Renewal.ModeBy != nil {
		t.Errorf("%+v %v", got.Renewal, err)
	}
}

// Each field of the record is checked, at the write as at the read; a state of version 1 has none.
func TestRenewalCheck(t *testing.T) {
	fp := strings.Repeat("cd", 32)
	for _, c := range []struct {
		name   string
		change func(r *Renewal)
		want   string
	}{
		{"empreinte", func(r *Renewal) { r.Cert = "AB" }, `the fingerprint "AB" is not one`},
		{"environnement", func(r *Renewal) { r.Env = "autre" }, ""},
		{"mode inconnu", func(r *Renewal) { r.Mode = "auto" }, `the mode "auto" is not one`},
		{"sans mode", func(r *Renewal) { r.Mode = "" }, `the mode "" is not one`},
		{"taille", func(r *Renewal) { r.KeyBits = 1024 }, "key size 1024"},
		{"taille nulle", func(r *Renewal) { r.KeyBits = 0 }, "key size 0"},
		{"sans noms", func(r *Renewal) { r.Names = nil }, "No name."},
		{"nom", func(r *Renewal) { r.Names = []string{"Example.com"} }, "lowercase DNS name"},
		{"saisi", func(r *Renewal) { r.Typed = []string{"pas un nom"} }, "lowercase DNS name"},
		{"décoché", func(r *Renewal) { r.Unchecked = []string{"a.example.com", "a.example.com"} }, "given twice"},
		{"sans début", func(r *Renewal) { r.NotBefore = time.Time{} }, "ends before it begins"},
		{"fin au début", func(r *Renewal) { r.NotAfter = r.NotBefore }, "ends before it begins"},
		{"sans date du mode", func(r *Renewal) { r.ModeAt = time.Time{} }, "without the mode's date"},
		{"sans échéance", func(r *Renewal) { r.Due = time.Time{} }, "without the mode's date"},
		{"sans veille", func(r *Renewal) { r.Look = time.Time{} }, "without the mode's date"},
		{"administrateur sans id", func(r *Renewal) { r.ModeBy = &Admin{Name: "admin@example.org"} }, "without a name or an id"},
		{"administrateur sans nom", func(r *Renewal) { r.ModeBy = &Admin{ID: adminID} }, "without a name or an id"},
		{"échecs négatifs", func(r *Renewal) { r.Failures, r.Retry = -1, r.Due }, "-1 failures"},
		{"trop d'échecs", func(r *Renewal) { r.Failures, r.Retry = maxFailures+1, r.Due }, "65537 failures"},
		{"échecs sans reprise", func(r *Renewal) { r.Failures = 1 }, "failures without a retry"},
		{"dérive sans date", func(r *Renewal) { r.Drift = &Drift{Cert: fp} }, "a drift without its date"},
		{"dérive sans empreinte", func(r *Renewal) { r.Drift = &Drift{At: r.Due} }, "a drift without its date"},
		{"trop de décochés", func(r *Renewal) { r.Unchecked = manyNames(maxListed + 1) }, "16385 names, at most 16384"},
		{"saisi en double", func(r *Renewal) { r.Typed = []string{"a.example.com", "a.example.com"} }, "given twice"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := testRecord()
			c.change(r)
			st := NewState()
			st.Renewal = r
			err := st.check()
			if err == nil || !strings.HasPrefix(err.Error(), "renewal: ") || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%v", err)
			}
			ta := newTestAgent(t, newMailboxd(t, granting(infoOK, nil)))
			if err := ta.Store.Save(st); err == nil || ta.stateWritten(t) {
				t.Errorf("écrit : %v", err)
			}
			// Written by another hand, it is refused at the read.
			b, _ := json.Marshal(st)
			if err := os.WriteFile(filepath.Join(ta.state, stateFile), b, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := ta.Store.Load(); err == nil || !strings.Contains(err.Error(), "refused: renewal: ") {
				t.Errorf("lu : %v", err)
			}
		})
	}
	st := State{Version: oldStateVersion, Window: DefaultWindow, Renewal: testRecord()}
	if err := st.check(); err == nil || err.Error() != "version 1 with a renewal, which exists only from 2 on" {
		t.Errorf("version 1 : %v", err)
	}
	st.Renewal = nil
	if err := st.check(); err != nil {
		t.Errorf("version 1 sans renouvellement : %v", err)
	}
}

// The dates: the due date at two thirds plus up to a sixtieth, the look at 12 hours give or take
// one, and the due date drawn again when the state is taken over (§ 3.2, § 6.5).
func TestRenewalDates(t *testing.T) {
	nb := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	na := nb.AddDate(0, 0, 90)
	low, high := nb.AddDate(0, 0, 60), nb.AddDate(0, 0, 61).Add(12*time.Hour)
	a := &Agent{}
	for _, c := range []struct {
		rnd  func(time.Duration) time.Duration
		due  time.Time
		look time.Duration
	}{
		{func(time.Duration) time.Duration { return 0 }, low, 11 * time.Hour},
		{func(n time.Duration) time.Duration { return n }, high, 13 * time.Hour},
		// A source out of its bounds is held in them.
		{func(time.Duration) time.Duration { return -time.Hour }, low, 11 * time.Hour},
		{func(n time.Duration) time.Duration { return 2 * n }, high, 13 * time.Hour},
	} {
		a.rnd = c.rnd
		if got := a.dueOf(nb, na); !got.Equal(c.due) {
			t.Errorf("échéance %v, attendu %v", got, c.due)
		}
		if got := a.nextLook(nb); !got.Equal(nb.Add(c.look)) {
			t.Errorf("veille %v, attendu %v", got, nb.Add(c.look))
		}
	}
	a.rnd = nil
	for range 200 {
		if d := a.dueOf(nb, na); d.Before(low) || d.After(high) {
			t.Fatalf("échéance %v hors de [%v, %v]", d, low, high)
		}
		if l := a.nextLook(nb); l.Before(nb.Add(11*time.Hour)) || l.After(nb.Add(13*time.Hour)) {
			t.Fatalf("veille %v", l)
		}
	}

	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	zero := func(time.Duration) time.Duration { return 0 }
	full := func(n time.Duration) time.Duration { return n }
	for _, c := range []struct {
		name      string
		due, end  time.Time
		rnd       func(time.Duration) time.Duration
		want      time.Time
		drawnAgin bool
	}{
		{"plus d'une heure après : gardée", now.Add(2 * time.Hour), now.AddDate(0, 0, 30), full, now.Add(2 * time.Hour), false},
		{"une heure juste : gardée", now.Add(time.Hour), now.AddDate(0, 0, 30), full, now.Add(time.Hour), false},
		{"moins d'une heure : au plus tôt", now.Add(30 * time.Minute), now.AddDate(0, 0, 30), zero, now.Add(time.Hour), true},
		{"passée : au plus tard 24 h", now.AddDate(0, 0, -5), now.AddDate(0, 0, 25), full, now.Add(24 * time.Hour), true},
		{"10 h restantes : 5 h au plus", now.AddDate(0, 0, -50), now.Add(10 * time.Hour), full, now.Add(5 * time.Hour), true},
		{"2 h restantes : une heure", now.AddDate(0, 0, -50), now.Add(2 * time.Hour), full, now.Add(time.Hour), true},
		{"90 min restantes : une heure", now.AddDate(0, 0, -50), now.Add(90 * time.Minute), full, now.Add(time.Hour), true},
		{"expiré : une heure", now.AddDate(0, 0, -50), now.AddDate(0, 0, -1), full, now.Add(time.Hour), true},
	} {
		a.rnd = c.rnd
		got, again := a.passageDue(c.due, c.end, now)
		if !got.Equal(c.want) || again != c.drawnAgin {
			t.Errorf("%s : %v %v, attendu %v %v", c.name, got, again, c.want, c.drawnAgin)
		}
	}
	a.rnd = nil
	for range 200 {
		got, _ := a.passageDue(now, now.AddDate(0, 0, 30), now)
		if got.Before(now.Add(time.Hour)) || got.After(now.Add(24*time.Hour)) {
			t.Fatalf("tirage %v", got)
		}
	}
}

// deployedLeaf: the certificate the order deployed.
func deployedLeaf(t *testing.T, ob *obtainAgent) *x509.Certificate {
	t.Helper()
	d := ob.deployed()
	if len(d) == 0 {
		t.Fatal("rien de déployé")
	}
	block, _ := pem.Decode([]byte(d[len(d)-1].Certificate))
	if block == nil {
		t.Fatal("certificat déployé illisible")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return leaf
}

// lineOf: the line of step among lines.
func lineOf(t *testing.T, lines []Event, step string) Event {
	t.Helper()
	i := slices.IndexFunc(lines, func(e Event) bool { return e.Step == step })
	if i < 0 {
		t.Fatalf("pas de ligne %s : %v", step, steps(lines))
	}
	return lines[i]
}

// "Obtenir" writes the record of the certificate it deployed, with the mode, who chose it, the
// names typed and those left out; the state goes to version 2. The deployment's line and the end
// say it. GET /etat gives it.
func TestObtainRecord(t *testing.T) {
	ob := newObtainAgent(t, nil)
	ob.rnd = func(time.Duration) time.Duration { return 0 }
	ob.summary.typed = []string{"webmail.example.com"}
	before := time.Now()
	if w, _ := ob.start(t, "/obtenir", orderBody(summaryID, "webmail.example.com", "example.com")); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	after := time.Now()
	st := ob.loadState(t)
	r := st.Renewal
	if st.Version != stateVersion || r == nil {
		t.Fatalf("état : %+v", st)
	}
	leaf := deployedLeaf(t, ob)
	op := ob.lastOperation()
	if op.Result != ResultOK || r.Cert != op.Cert {
		t.Errorf("opération : %+v", op)
	}
	admin := Admin{Name: "admin@example.org", ID: adminID}
	if r.Env != EnvStaging || r.KeyBits != 3072 || !slices.Equal(r.Names, []string{"example.com", "webmail.example.com"}) ||
		!slices.Equal(r.Typed, []string{"webmail.example.com"}) || !slices.Equal(r.Unchecked, []string{"autodiscover.example.org"}) {
		t.Errorf("commande : %+v", r)
	}
	if r.Mode != ModeAuto || r.ModeBy == nil || *r.ModeBy != admin || r.ModeAt.Before(before) || r.ModeAt.After(after) {
		t.Errorf("mode : %+v", r)
	}
	if !r.NotBefore.Equal(leaf.NotBefore) || !r.NotAfter.Equal(leaf.NotAfter) ||
		!r.Due.Equal(leaf.NotBefore.Add(leaf.NotAfter.Sub(leaf.NotBefore)/3*2)) ||
		r.Look.Before(before.Add(11*time.Hour)) || r.Look.After(after.Add(11*time.Hour)) {
		t.Errorf("dates : %+v ; certificat %v à %v", r, leaf.NotBefore, leaf.NotAfter)
	}
	if r.Failures != 0 || !r.Retry.IsZero() || r.Drift != nil || !r.Withdrawn.IsZero() || !r.TakenOver.IsZero() {
		t.Errorf("suivi : %+v", r)
	}
	lines := ob.actionLines(t, ActionObtain)
	if e := lineOf(t, lines, StepAsked); !strings.HasSuffix(e.Detail, "; mode automatique") {
		t.Errorf("demande : %q", e.Detail)
	}
	if e := lineOf(t, lines, StepDeploy); e.Result != ResultOK ||
		!strings.HasSuffix(e.Detail, "; recorded for its renewal, mode automatique") {
		t.Errorf("déploiement : %+v", e)
	}
	if e := lineOf(t, lines, StepDone); !strings.HasSuffix(e.Detail, "wait for the window; "+dueText(r)) ||
		!strings.Contains(e.Detail, "renewal planned on ") {
		t.Errorf("fin : %q", e.Detail)
	}
	if got := ob.status(t).Renewal; got == nil || got.Cert != r.Cert || !got.Due.Equal(r.Due) || got.Mode != ModeAuto {
		t.Errorf("GET /etat : %+v", got)
	}
}

// By the hand: the record is written all the same, and the end says from when to renew. The record
// of a former certificate, drifted and withdrawn, gives way to the new one; an order on a state of
// version 1 writes it in version 2.
func TestObtainRecordManual(t *testing.T) {
	ob := newObtainAgent(t, nil)
	old := testRecord()
	old.Drift = &Drift{At: old.Due, Cert: strings.Repeat("cd", 32)}
	old.Withdrawn, old.Failures, old.Retry = old.Due, 3, old.Due
	keepRecord(t, ob.Store, old)
	body := bodyOf(ObtainBody{Summary: summaryID, Names: []string{"example.com"}, Mode: ModeManual})
	if w, _ := ob.start(t, "/obtenir", body); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	r := ob.loadState(t).Renewal
	if r == nil || r.Mode != ModeManual || r.Cert == old.Cert || r.Drift != nil || !r.Withdrawn.IsZero() || r.Failures != 0 ||
		r.Typed != nil || !slices.Equal(r.Unchecked, []string{"autodiscover.example.org", "webmail.example.com"}) {
		t.Fatalf("enregistrement : %+v", r)
	}
	lines := ob.actionLines(t, ActionObtain)
	if e := lineOf(t, lines, StepDeploy); !strings.HasSuffix(e.Detail, "; recorded for its renewal, mode manuel") {
		t.Errorf("déploiement : %q", e.Detail)
	}
	if e := lineOf(t, lines, StepDone); !strings.HasSuffix(e.Detail, "; by hand: to renew from "+day(r.Due.Local())) {
		t.Errorf("fin : %q", e.Detail)
	}

	ob = newObtainAgent(t, nil)
	st := ob.loadState(t)
	st.Version = oldStateVersion
	if err := ob.Store.Save(st); err != nil {
		t.Fatal(err)
	}
	if w, _ := ob.start(t, "/obtenir", orderBody(summaryID, "example.com")); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if st := ob.loadState(t); st.Version != stateVersion || st.Renewal == nil || len(st.Accounts) == 0 {
		t.Errorf("version 1 : %+v", st)
	}
}

// manyNames: n names, a0.example.com and so on.
func manyNames(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("a%d.example.com", i)
	}
	return out
}

// The controls propose more names than a certificate carries, one autodiscover name for each
// domain: those left out are many more than 100, and the record holds them all.
func TestObtainRecordManyProposed(t *testing.T) {
	ob := newObtainAgent(t, nil)
	ob.summary.names = append(ob.summary.names, manyNames(147)...)
	if w, _ := ob.start(t, "/obtenir", orderBody(summaryID, "example.com")); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	r := ob.loadState(t).Renewal
	if r == nil || len(r.Unchecked) != 149 || r.Unchecked[0] != "autodiscover.example.org" || ob.lastOperation().Result != ResultOK {
		t.Fatalf("enregistrement : %+v, opération %+v", r, ob.lastOperation())
	}
	st := NewState()
	st.Renewal = testRecord()
	st.Renewal.Unchecked = manyNames(maxListed)
	if err := st.check(); err != nil {
		t.Errorf("%d décochés : %v", maxListed, err)
	}
}

// The dry run deploys nothing: it takes no mode, and writes no record.
func TestTryNoRecord(t *testing.T) {
	ob := newObtainAgent(t, nil)
	w := ob.do("POST", "/essai", "jeton-essai", orderBody(summaryID, "example.com"))
	if r := refusalOf(t, w); w.Code != http.StatusBadRequest || r.Reason != ReasonRequest ||
		r.Message != "the dry run takes no mode: nothing is deployed" {
		t.Errorf("%d %+v", w.Code, r)
	}
	if w, _ := ob.start(t, "/essai", tryBody(summaryID, "example.com")); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if st := ob.loadState(t); st.Renewal != nil || ob.lastOperation().Result != ResultOK {
		t.Errorf("état %+v, opération %+v", st.Renewal, ob.lastOperation())
	}
}

// putMode is PUT /mode.
func putMode(ta *testAgent, mode string) *httptest.ResponseRecorder {
	return ta.do("PUT", "/mode", "jeton-essai", `{"mode":"`+mode+`"}`)
}

// PUT /mode: the mode changes, with who and when; the asked line before, the done one after, with
// the administrator, the certificate and what is due. Automatic again on a date passed says that
// the renewal leaves at the next turn.
func TestSetMode(t *testing.T) {
	ta := newTestAgent(t, newMailboxd(t, granting(infoOK, nil)))
	r := testRecord()
	r.ModeBy = nil
	keepRecord(t, ta.Store, r)
	now := r.Due.Add(-time.Hour)
	ta.now = func() time.Time { return now }

	w := putMode(ta, ModeManual)
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var answer stateAnswer
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil || answer.Renewal == nil || answer.Renewal.Mode != ModeManual {
		t.Fatalf("réponse %s : %v", w.Body, err)
	}
	admin := Admin{Name: "admin@example.org", ID: adminID}
	st, err := ta.Store.Load()
	if err != nil || st.Renewal.Mode != ModeManual || st.Renewal.ModeBy == nil || *st.Renewal.ModeBy != admin ||
		!st.Renewal.ModeAt.Equal(now) || !st.Renewal.Due.Equal(r.Due) {
		t.Fatalf("état %+v %v", st.Renewal, err)
	}
	lines := ta.lines(t)
	if len(lines) != 2 {
		t.Fatalf("%d lignes : %+v", len(lines), lines)
	}
	id := w.Header().Get(CommandHeader)
	for i, e := range lines {
		if e.Command != id || e.Admin == nil || *e.Admin != admin || e.Action != ActionMode {
			t.Errorf("ligne %d : %+v", i, e)
		}
	}
	if e := lines[0]; e.Step != StepAsked || e.Result != "" || e.Detail != "requested mode: manuel" {
		t.Errorf("demande : %+v", e)
	}
	if e := lines[1]; e.Step != StepDone || e.Result != ResultOK || e.Cert != r.Cert || e.Env != r.Env ||
		!slices.Equal(e.Names, r.Names) || e.Detail != "from automatique to manuel; by hand: to renew from "+
		day(r.Due.Local()) {
		t.Errorf("fin : %+v", e)
	}

	now = r.Due.Add(time.Hour)
	if w := putMode(ta, ModeAuto); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	lines = ta.lines(t)
	if e := lines[len(lines)-1]; e.Result != ResultOK || e.Detail != "from manuel to automatique; renewal planned on "+
		day(r.Due.Local())+": the deadline has passed, the renewal leaves at the timer's next turn" {
		t.Errorf("fin : %+v", e)
	}
	if st, _ := ta.Store.Load(); st.Renewal.Mode != ModeAuto || !st.Renewal.ModeAt.Equal(now) {
		t.Errorf("état : %+v", st.Renewal)
	}
}

// PUT /mode refused: without a record, 409 mode; automatic on a drifted or withdrawn certificate,
// 409 mode, while to the hand is taken. Each refusal has its two lines, and the state is not
// touched.
func TestSetModeRefused(t *testing.T) {
	drifted := testRecord()
	drifted.Drift = &Drift{At: drifted.Due, Cert: strings.Repeat("cd", 32)}
	withdrawn := testRecord()
	withdrawn.Withdrawn = withdrawn.Due
	for _, c := range []struct {
		name string
		r    *Renewal
		want string
	}{
		{"sans enregistrement", nil, "no certificate of the agent is recorded: the mode is chosen when ordering"},
		{"dérive", drifted, "the certificate port 443 serves (" + drifted.Drift.Cert + ") is not the agent's latest: " +
			"an order must be placed again"},
		{"retiré", withdrawn, "the agent's certificate is withdrawn since " + day(withdrawn.Withdrawn.Local()) +
			": an order must be placed again"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ta := newTestAgent(t, newMailboxd(t, granting(infoOK, nil)))
			if c.r != nil {
				keepRecord(t, ta.Store, c.r)
			} else if err := ta.Store.Save(NewState()); err != nil {
				t.Fatal(err)
			}
			before, _ := os.ReadFile(filepath.Join(ta.state, stateFile))
			w := putMode(ta, ModeAuto)
			if r := refusalOf(t, w); w.Code != http.StatusConflict || r.Reason != ReasonMode || r.Message != c.want {
				t.Errorf("%d %+v", w.Code, r)
			}
			if after, _ := os.ReadFile(filepath.Join(ta.state, stateFile)); !bytes.Equal(before, after) {
				t.Error("état touché")
			}
			lines := ta.lines(t)
			if len(lines) != 2 || lines[1].Result != ResultRefused || lines[1].Code != ReasonMode || lines[1].Detail != c.want {
				t.Errorf("lignes : %+v", lines)
			}
			// To the hand is taken once there is a record.
			w = putMode(ta, ModeManual)
			if c.r == nil {
				if w.Code != http.StatusConflict {
					t.Errorf("à la main sans enregistrement : %d", w.Code)
				}
				return
			}
			if w.Code != http.StatusOK {
				t.Errorf("à la main : %d %s", w.Code, w.Body)
			}
			if st, _ := ta.Store.Load(); st.Renewal.Mode != ModeManual || (st.Renewal.Drift == nil) != (c.r.Drift == nil) ||
				!st.Renewal.Withdrawn.Equal(c.r.Withdrawn) {
				t.Errorf("état : %+v", st.Renewal)
			}
		})
	}
}

// PUT /mode that the agent does not take: a body that is not a mode is 400 and writes nothing;
// another action under way, 409 occupe; a right missing, 403; a state that does not read, 500.
func TestSetModeBadRequest(t *testing.T) {
	for _, body := range []string{``, `{`, `{}`, `{"mode":"auto"}`, `{"mode":"manuel","autre":1}`, `{"mode":1}`} {
		ta := newTestAgent(t, newMailboxd(t, granting(infoOK, nil)))
		keepRecord(t, ta.Store, testRecord())
		w := ta.do("PUT", "/mode", "jeton-essai", body)
		if r := refusalOf(t, w); w.Code != http.StatusBadRequest || r.Reason != ReasonRequest {
			t.Errorf("%q : %d %+v", body, w.Code, r)
		}
		if len(ta.lines(t)) != 0 {
			t.Errorf("%q : lignes %+v", body, ta.lines(t))
		}
	}

	ta := newTestAgent(t, newMailboxd(t, granting(infoOK, nil)))
	keepRecord(t, ta.Store, testRecord())
	ta.act.Lock()
	w := putMode(ta, ModeManual)
	ta.act.Unlock()
	if r := refusalOf(t, w); w.Code != http.StatusConflict || r.Reason != ReasonBusy || len(ta.lines(t)) != 0 {
		t.Errorf("occupé : %d %+v, lignes %d", w.Code, r, len(ta.lines(t)))
	}

	m := newMailboxd(t, granting(infoOK, map[string]string{RightInstall: `{"Body":{"CheckRightResponse":{"allow":false}}}`}))
	ta = newTestAgent(t, m)
	keepRecord(t, ta.Store, testRecord())
	w = putMode(ta, ModeManual)
	if r := refusalOf(t, w); w.Code != http.StatusForbidden || r.Reason != ReasonRight || r.Right != RightInstall {
		t.Errorf("droit : %d %+v", w.Code, r)
	}
	if st, _ := ta.Store.Load(); st.Renewal.Mode != ModeAuto {
		t.Errorf("droit : mode %s", st.Renewal.Mode)
	}

	ta = newTestAgent(t, newMailboxd(t, granting(infoOK, nil)))
	keepRecord(t, ta.Store, testRecord())
	if err := os.Chmod(ta.state, 0o750); err != nil {
		t.Fatal(err)
	}
	w = putMode(ta, ModeManual)
	_ = os.Chmod(ta.state, 0o700)
	if r := refusalOf(t, w); w.Code != http.StatusInternalServerError || r.Reason != ReasonState {
		t.Errorf("état : %d %+v", w.Code, r)
	}
	if lines := ta.lines(t); len(lines) != 2 || lines[1].Result != ResultError || lines[1].Code != ReasonState {
		t.Errorf("état : lignes %+v", lines)
	}
	if st, _ := ta.Store.Load(); st.Renewal.Mode != ModeAuto {
		t.Errorf("état : mode %s", st.Renewal.Mode)
	}
}

// A withdrawal or a self-signed certificate stops the renewal of the agent's certificate: the
// record is marked withdrawn, once, and the gesture's line says it.
func TestWithdrawnRecord(t *testing.T) {
	for _, c := range []struct {
		path   string
		action string
		body   func(pa *putAgent) string
	}{
		{"/autosigne", ActionSelf, func(*putAgent) string { return `{"noms":["example.com"],"jours":30,"taille":2048}` }},
		{"/retirer", ActionWithdraw, func(pa *putAgent) string { return `{"vers":"precedent","empreinte":"` + pa.prevFP + `"}` }},
	} {
		t.Run(c.path, func(t *testing.T) {
			pa := newPutAgent(t, nil)
			keepRecord(t, pa.Store, testRecord())
			before := time.Now()
			pa.start(t, c.path, c.body(pa))
			st, err := pa.Store.Load()
			if err != nil || st.Renewal == nil || st.Renewal.Withdrawn.Before(before) || st.Renewal.Withdrawn.After(time.Now()) {
				t.Fatalf("état %+v %v", st.Renewal, err)
			}
			said := withdrawnLines(pa.actionLines(t, c.action))
			if len(said) != 1 || !strings.HasSuffix(said[0].Detail, "; the agent's certificate, "+st.Renewal.Cert+
				", is withdrawn: nothing renews it") || said[0].Result != ResultOK {
				t.Errorf("lignes : %+v", said)
			}
			if op := pa.lastOperation(); op.Result != ResultOK {
				t.Errorf("opération : %+v", op)
			}
		})
	}

	// Already withdrawn: its date stays, and the line does not say it again.
	pa := newPutAgent(t, nil)
	r := testRecord()
	r.Withdrawn = r.Due
	keepRecord(t, pa.Store, r)
	pa.start(t, "/autosigne", `{"noms":["example.com"],"jours":30,"taille":2048}`)
	if st, _ := pa.Store.Load(); !st.Renewal.Withdrawn.Equal(r.Due) {
		t.Errorf("date : %v", st.Renewal.Withdrawn)
	}
	if said := withdrawnLines(pa.actionLines(t, ActionSelf)); len(said) != 0 {
		t.Errorf("redit : %+v", said)
	}
}

// withdrawnLines: the lines that tell of the renewal stopped, or not.
func withdrawnLines(lines []Event) []Event {
	return slices.DeleteFunc(lines, func(e Event) bool {
		return !strings.Contains(e.Detail, "is withdrawn: nothing renews it") &&
			!strings.Contains(e.Detail, "the stop of the renewal of the agent's certificate")
	})
}

// The state that does not write when the gesture is done: the certificate serves, the line says
// that the renewal is not stopped, and the operation ends in error etat.
func TestWithdrawnStateFails(t *testing.T) {
	pa := newPutAgent(t, func(pa *putAgent) {
		pa.onGesture = func(name string) {
			if name == acmegestes.GestureSelf {
				_ = os.Chmod(pa.state, 0o750)
			}
		}
	})
	t.Cleanup(func() { _ = os.Chmod(pa.state, 0o700) })
	keepRecord(t, pa.Store, testRecord())
	pa.start(t, "/autosigne", `{"noms":["example.com"],"jours":30,"taille":2048}`)
	said := withdrawnLines(pa.actionLines(t, ActionSelf))
	if len(said) != 1 || !strings.HasPrefix(said[0].Detail, "deployed;") ||
		!strings.Contains(said[0].Detail, "; the stop of the renewal of the agent's certificate is not written: ") {
		t.Errorf("lignes : %+v", said)
	}
	if op := pa.lastOperation(); op.Result != ResultError || op.Reason != ReasonState ||
		!strings.Contains(op.Message, "the certificate is in service, but the stop of the renewal of the agent's one is not written") {
		t.Errorf("opération : %+v", op)
	}
}
