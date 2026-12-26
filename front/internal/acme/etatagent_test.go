// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func stateStore(t *testing.T) *StateStore {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return &StateStore{Dir: dir}
}

func TestStateNew(t *testing.T) {
	s := stateStore(t)
	st, err := s.Load()
	if err != nil || !reflect.DeepEqual(st, NewState()) || st.Window != DefaultWindow {
		t.Fatalf("%+v %v", st, err)
	}
}

func TestStateRoundTrip(t *testing.T) {
	s := stateStore(t)
	st := NewState()
	st.Window = Window{Hour: 23, Hours: 4}
	st.Restart = &Restart{Since: at(1, 10, 0), Expires: at(3, 8, 0), Missed: at(2, 23, 0), Cert: strings.Repeat("0f", 32)}
	st.Record([]string{"mail.example.org", "webmail.example.org"}, at(1, 9, 0))
	if err := s.Save(st); err != nil {
		t.Fatal(err)
	}
	// Rewritten whole.
	st.Restart.Forced = true
	if err := s.Save(st); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	// Times come back with the same instant and offset, not the same *time.Location: Equal, not DeepEqual.
	if got.Window != st.Window || len(got.Issued) != 1 || !reflect.DeepEqual(got.Issued[0].Names, st.Issued[0].Names) ||
		!got.Issued[0].At.Equal(st.Issued[0].At) || got.Restart == nil ||
		!got.Restart.Since.Equal(st.Restart.Since) || !got.Restart.Expires.Equal(st.Restart.Expires) ||
		!got.Restart.Missed.Equal(st.Restart.Missed) || !got.Restart.Forced || !got.Restart.Tried.IsZero() ||
		got.Restart.Cert != st.Restart.Cert {
		t.Errorf("%+v\n%+v", got, st)
	}
	p := filepath.Join(s.Dir, stateFile)
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", fi.Mode(), err)
	}
	b, _ := os.ReadFile(p)
	for _, want := range []string{`"version": 3`, `"window"`, `"restart"`, `"missed"`, `"forced": true`, `"issued"`,
		`"certificate": "0f0f`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("manque %s :\n%s", want, b)
		}
	}
	if strings.Contains(string(b), `"tried"`) {
		t.Errorf("une date nulle écrite :\n%s", b)
	}
	if entries, _ := os.ReadDir(s.Dir); len(entries) != 1 {
		t.Errorf("%d fichiers laissés", len(entries))
	}
}

// A restart written by an agent that did not keep the expected certificate reads as it is.
func TestStateRestartWithoutCert(t *testing.T) {
	s := stateStore(t)
	body := `{"version": 1, "fenetre": {"heure": 3, "duree": 1}, "redemarrage": {"depuis": "2026-12-01T10:00:00+01:00",
		"expire": "2027-01-01T10:00:00+01:00", "essaye": "2026-12-02T03:00:00+01:00"}}`
	if err := os.WriteFile(filepath.Join(s.Dir, stateFile), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := s.Load()
	if err != nil || st.Restart == nil || st.Restart.Cert != "" || !st.Restart.Tried.Equal(at(2, 3, 0)) {
		t.Errorf("%+v %v", st.Restart, err)
	}
}

func TestStateRefused(t *testing.T) {
	good := `{"version": 1, "fenetre": {"heure": 3, "duree": 1}}`
	cases := []struct {
		name, body, has string
	}{
		{"version neuve", `{"version": 4, "window": {"hour": 3, "hours": 1}}`, "version 4, the agent reads 1, 2 and 3"},
		{"sans version", `{"window": {"hour": 3, "hours": 1}}`, "version 0"},
		{"noms d'avant dans une v3", `{"version": 3, "fenetre": {"heure": 3, "duree": 1}}`, "unknown field"},
		{"noms d'aujourd'hui dans une v2", `{"version": 2, "window": {"hour": 3, "hours": 1}}`, "present name"},
		{"noms mêlés dans une v2", `{"version": 2, "fenetre": {"hour": 3, "duree": 1}}`, "present name"},
		{"champ inconnu", `{"version": 1, "fenetre": {"heure": 3, "duree": 1}, "cle": "x"}`, "unknown field"},
		{"fenêtre de 5 h", `{"version": 1, "fenetre": {"heure": 3, "duree": 5}}`, "the duration from 1 to 4 h"},
		{"redémarrage sans expiration", `{"version": 1, "fenetre": {"heure": 3, "duree": 1},
			"redemarrage": {"depuis": "2026-12-01T10:00:00+01:00", "expire": "0001-01-01T00:00:00Z"}}`, "without its date"},
		{"empreinte illisible", `{"version": 1, "fenetre": {"heure": 3, "duree": 1}, "redemarrage": {"depuis":
			"2026-12-01T10:00:00+01:00", "expire": "2027-01-01T10:00:00+01:00", "certificat": "` + strings.Repeat("AB", 32) + `"}}`,
			"is not one"},
		{"empreinte trop longue", `{"version": 1, "fenetre": {"heure": 3, "duree": 1}, "redemarrage": {"depuis":
			"2026-12-01T10:00:00+01:00", "expire": "2027-01-01T10:00:00+01:00", "certificat": "` + strings.Repeat("ab", 32) + `a"}}`,
			"is not one"},
		{"historique sans date", `{"version": 1, "fenetre": {"heure": 3, "duree": 1},
			"obtenus": [{"noms": ["mail.example.org"], "le": "0001-01-01T00:00:00Z"}]}`, "without its date"},
		{"nom illisible", `{"version": 1, "fenetre": {"heure": 3, "duree": 1},
			"obtenus": [{"noms": ["Mail.Example.org"], "le": "2026-12-01T10:00:00+01:00"}]}`, "is not a lowercase DNS name"},
		{"deux objets", good + good, "after its object"},
		{"crochet après", good + "]", "after its object"},
		{"accolade après", good + "}", "after its object"},
		{"texte après", good + " x", "after its object"},
		{"tronqué", good[:20], "unreadable"},
		{"trop long", good + strings.Repeat(" ", maxStateSize), "exceeds"},
		{"historique trop long", `{"version": 1, "fenetre": {"heure": 3, "duree": 1}, "obtenus": [` +
			strings.Repeat(`{"noms": ["mail.example.org"], "le": "2026-12-01T10:00:00+01:00"},`, maxIssued) +
			`{"noms": ["mail.example.org"], "le": "2026-12-01T10:00:00+01:00"}]}`, "at most 64"},
	}
	for _, c := range cases {
		s := stateStore(t)
		if err := os.WriteFile(filepath.Join(s.Dir, stateFile), []byte(c.body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Load(); err == nil || !strings.Contains(err.Error(), c.has) {
			t.Errorf("%s : %v, voulu %q", c.name, err, c.has)
		}
	}
}

func TestStateFiles(t *testing.T) {
	good := []byte(`{"version": 1, "fenetre": {"heure": 3, "duree": 1}}`)
	// The directory open to others.
	s := stateStore(t)
	if err := os.Chmod(s.Dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(); err == nil || !strings.Contains(err.Error(), "0700") {
		t.Errorf("répertoire 0750 : %v", err)
	}
	if err := s.Save(NewState()); err == nil {
		t.Errorf("écrit dans un répertoire 0750")
	}
	// The file open to others.
	s = stateStore(t)
	if err := os.WriteFile(filepath.Join(s.Dir, stateFile), good, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(); err == nil || !strings.Contains(err.Error(), "0600") {
		t.Errorf("fichier 0640 : %v", err)
	}
	// A link, even to a good state.
	s = stateStore(t)
	other := filepath.Join(t.TempDir(), "ailleurs.json")
	if err := os.WriteFile(other, good, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(s.Dir, stateFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(); err == nil {
		t.Errorf("lien suivi")
	}
	// A directory in its place.
	s = stateStore(t)
	if err := os.Mkdir(filepath.Join(s.Dir, stateFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Errorf("répertoire : %v", err)
	}
}

func TestStateSaveRefused(t *testing.T) {
	s := stateStore(t)
	if err := s.Save(NewState()); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(s.Dir, stateFile))
	bad := NewState()
	bad.Window.Hours = 0
	if err := s.Save(bad); err == nil || !strings.Contains(err.Error(), "before writing") {
		t.Errorf("%v", err)
	}
	after, _ := os.ReadFile(filepath.Join(s.Dir, stateFile))
	if string(before) != string(after) {
		t.Errorf("réécrit")
	}
	if entries, _ := os.ReadDir(s.Dir); len(entries) != 1 {
		t.Errorf("%d fichiers laissés", len(entries))
	}
}

func TestStateRecord(t *testing.T) {
	st := NewState()
	names := []string{"mail.example.org"}
	now := at(10, 12, 0)
	st.Record(names, now.Add(-SameSetPeriod))
	st.Record(names, now.Add(-SameSetPeriod+time.Second))
	names[0] = "autre.example.org"
	st.Record([]string{"mail.example.org"}, now)
	// The one exactly 7 days old is forgotten; the names were copied.
	if len(st.Issued) != 2 || !st.Issued[0].At.Equal(now.Add(-SameSetPeriod+time.Second)) ||
		st.Issued[0].Names[0] != "mail.example.org" {
		t.Errorf("%+v", st.Issued)
	}
	// Bounded, the oldest go first.
	for i := range maxIssued + 3 {
		st.Record([]string{"mail.example.org"}, now.Add(time.Duration(i)*time.Second))
	}
	if len(st.Issued) != maxIssued || !st.Issued[0].At.Equal(now.Add(3*time.Second)) {
		t.Errorf("%d, premier %v", len(st.Issued), st.Issued[0].At)
	}
}
