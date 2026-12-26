// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"github.com/fluid-ng/modules/front/internal/dialect"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const stateV2 = `{
  "version": 2,
  "fenetre": {"heure": 3, "duree": 1},
  "obtenus": [{"noms": ["mail.example.org"], "le": "2026-12-01T10:00:00+01:00"}],
  "comptes": {"essai": {"url": "https://acme.example.org/acct/1", "conditions": "https://acme.example.org/t.pdf", "le": "2026-12-01T10:00:00+01:00",
    "par": {"nom": "admin@example.org", "id": "6f1c2a7e"}}}
}
`

// A state of before is read with its names, its account of the staging found under the present name, and
// written in the present ones; its file is kept beside it, once.
func TestStateOfTheFormerVersionGoesToTheNextOne(t *testing.T) {
	s := stateStore(t)
	p := filepath.Join(s.Dir, stateFile)
	if err := os.WriteFile(p, []byte(stateV2), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := s.Load()
	if err != nil || st.Version != formerStateVersion || st.Window.Hour != 3 || len(st.Issued) != 1 || st.Accounts[EnvStaging].URL == "" {
		t.Fatalf("%+v %v", st, err)
	}
	if err := s.Save(st); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	for _, want := range []string{`"version": 3`, `"window"`, `"issued"`, `"accounts"`, `"staging"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("%s absent :\n%s", want, b)
		}
	}
	for _, not := range []string{"fenetre", "obtenus", "comptes", "essai", `"noms"`} {
		if strings.Contains(string(b), not) {
			t.Errorf("%s left :\n%s", not, b)
		}
	}
	kept, err := os.ReadFile(p + ".v2")
	if err != nil || string(kept) != stateV2 {
		t.Errorf("the file of before is kept as it was: %v\n%s", err, kept)
	}
	if fi, _ := os.Stat(p + ".v2"); fi == nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("mode of the kept file: %v", fi)
	}
	again, err := s.Load()
	if err != nil || again.Version != stateVersion || again.Accounts[EnvStaging].URL != st.Accounts[EnvStaging].URL || again.Window != st.Window {
		t.Fatalf("%+v %v", again, err)
	}
	// A second write does not touch the copy: it holds the state of before, not this one.
	again.Window.Hour = 5
	if err := s.Save(again); err != nil {
		t.Fatal(err)
	}
	if kept, _ = os.ReadFile(p + ".v2"); string(kept) != stateV2 {
		t.Errorf("the kept file changed:\n%s", kept)
	}
}

// The state of 0.8.3 keeps its version and its names at every write, until the timer takes it over.
func TestStateOfTheOldestVersionStaysAsItIs(t *testing.T) {
	s := stateStore(t)
	p := filepath.Join(s.Dir, stateFile)
	body := `{"version": 1, "fenetre": {"heure": 3, "duree": 1}, "comptes": {"essai": {"url": "https://acme.example.org/a", "conditions": "t", "le": "2026-12-01T10:00:00Z", "par": {"nom": "a", "id": "6f1c2a7e"}}}}`
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := s.Load()
	if err != nil || st.Version != oldStateVersion || st.Accounts[EnvStaging].URL == "" {
		t.Fatalf("%+v %v", st, err)
	}
	st.Window.Hour = 4
	if err := s.Save(st); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), `"version": 1`) || !strings.Contains(string(b), `"fenetre"`) || !strings.Contains(string(b), `"comptes"`) ||
		!strings.Contains(string(b), `"essai"`) || strings.Contains(string(b), `"window"`) {
		t.Errorf("a state of version 1 is written as it was read:\n%s", b)
	}
	if _, err := os.Stat(p + ".v2"); err == nil {
		t.Error("nothing to keep: it is not of version 2")
	}
}

// The timer takes the state of 0.8.3 over to the present version: its file is kept beside, as the one of version 2.
func TestStateOfTheOldestVersionIsKeptWhenTakenOver(t *testing.T) {
	s := stateStore(t)
	p := filepath.Join(s.Dir, stateFile)
	body := `{"version": 1, "fenetre": {"heure": 3, "duree": 1}}`
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	st.Version = stateVersion
	if err := s.Save(st); err != nil {
		t.Fatal(err)
	}
	kept, err := os.ReadFile(p + ".v1")
	if err != nil || string(kept) != body {
		t.Errorf("the file of before is kept as it was: %v\n%s", err, kept)
	}
	if b, _ := os.ReadFile(p); !strings.Contains(string(b), `"version": 3`) {
		t.Errorf("%s", b)
	}
}

// The key of an account registered before is where it was.
func TestKeyOfTheAccountKeepsItsFile(t *testing.T) {
	if keyFile(EnvStaging) != "compte-essai.key" || keyFile(EnvProduction) != "compte-production.key" {
		t.Errorf("%s %s", keyFile(EnvStaging), keyFile(EnvProduction))
	}
}

// A line of the journal written before the words went English says them in the former ones: they are read as the present ones.
func TestJournalLineOfBeforeIsReadWithTheWordsOfNow(t *testing.T) {
	e := Event{Step: "deploiement", Result: "refuse", Env: "essai", Code: "droit"}.presentWords()
	if e.Step != StepDeploy || e.Result != ResultRefused || e.Env != EnvStaging || e.Code != ReasonRight {
		t.Errorf("%+v", e)
	}
	if e := (Event{Step: StepDeploy, Result: ResultOK, Env: EnvProduction}).presentWords(); e.Step != StepDeploy || e.Result != ResultOK || e.Env != EnvProduction {
		t.Errorf("the words of now stay: %+v", e)
	}
}

// A console that was not restarted since the update calls the routes by their former names, and the health
// check by the one it had.
func TestFormerRoutesAreServed(t *testing.T) {
	ta := newTestAgent(t, newMailboxd(t, granting(infoOK, nil)))
	for _, c := range []struct{ now, former, token string }{
		{"/state", "/etat", "jeton-essai"},
		{"/events", "/evenements", "jeton-essai"},
		{HealthPath, "/sante", ""},
	} {
		a, b := ta.do("GET", c.now, c.token, ""), ta.do("GET", c.former, c.token, "")
		if a.Code != 200 || b.Code != 200 {
			t.Errorf("%s %d, %s %d", c.now, a.Code, c.former, b.Code)
		}
	}
	// The window is read and written under both names, and the request may speak the former ones.
	if w := ta.do("PUT", "/window", "jeton-essai", `{"hour":2,"hours":2}`); w.Code != 200 {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if w := ta.do("PUT", "/fenetre", "jeton-essai", `{"heure":4,"duree":1}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"heure":4`) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

// A former route answers in the former names, whole: the console of before reads the answer strictly, with
// the names it knew, and a name of now would be a field it does not have.
func TestFormerRouteAnswersInTheFormerNames(t *testing.T) {
	ta := newTestAgent(t, newMailboxd(t, granting(infoOK, nil)))
	if w := ta.do("PUT", "/fenetre", "jeton-essai", `{"heure":4,"duree":1}`); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for _, c := range []struct {
		path string
		into any
	}{{"/etat", &stateAnswer{}}, {"/fenetre", &stateAnswer{}}} {
		method := "GET"
		if c.path == "/fenetre" {
			method = "PUT"
		}
		body := `{"heure":4,"duree":1}`
		if method == "GET" {
			body = ""
		}
		w := ta.do(method, c.path, "jeton-essai", body)
		if w.Code != 200 {
			t.Fatalf("%s %d %s", c.path, w.Code, w.Body)
		}
		if err := dialect.Unmarshal(w.Body.Bytes(), c.into, dialect.Former, true); err != nil {
			t.Errorf("%s under the former names: %v\n%s", c.path, err, w.Body)
		}
	}
	// The lines of the journal it gives carry the words of before too: a console of before reads "fin", not "end".
	if err := ta.Trace(Event{Action: ActionObtain, Step: StepDone, Result: ResultRefused, Env: EnvStaging, Code: ReasonRight}); err != nil {
		t.Fatal(err)
	}
	w := ta.do("GET", "/evenements", "jeton-essai", "")
	for _, want := range []string{`"etape":"fin"`, `"resultat":"refuse"`, `"environnement":"essai"`, `"code":"droit"`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s absent of the former answer: %s", want, w.Body)
		}
	}
	// The answer of a route of now is in the names of now.
	w = ta.do("GET", "/state", "jeton-essai", "")
	var st stateAnswer
	if err := dialect.Unmarshal(w.Body.Bytes(), &st, dialect.Present, true); err != nil || !strings.Contains(w.Body.String(), `"window"`) {
		t.Errorf("%v\n%s", err, w.Body)
	}
}
