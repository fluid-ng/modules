// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// What the console sends to journald, byte for byte, and what its process log says when journald
// goes away and comes back. testdata/journald.golden.json was written by the console's code from
// before the journald transport moved to internal/journald, with TestMakeJournalGolden; the same
// scenario must give the same bytes now.

type journalGolden struct {
	Datagrams []goldenDatagram `json:"datagrammes"`
	Log       string           `json:"journal_du_processus"`
}

type goldenDatagram struct {
	Case  string `json:"cas"`
	Bytes []byte `json:"octets"`
}

var goldenErr = regexp.MustCompile(`err="[^"]*"|err=[^ \n]+`)

// journalScenario runs the scenario against a fake journald on a Unix socket, without network.
func journalScenario(t *testing.T) journalGolden {
	t.Helper()
	var g journalGolden
	sock, path := journalSocket(t)
	read := func(name string) {
		t.Helper()
		buf := make([]byte, 1<<16)
		sock.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, err := sock.Read(buf)
		if err != nil {
			t.Fatalf("%s : %v", name, err)
		}
		g.Datagrams = append(g.Datagrams, goldenDatagram{name, buf[:n]})
	}
	j, err := DialJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	who := &Who{ID: "6f1c2a7e-0d4b-4c8e-9a51-3b2f7d9e0c14", Name: "admin@exemple.test"}
	full := Event{T: "2026-11-29T21:00:00.000Z", ID: "j2", Prev: "p2", Phase: "intention", Admin: who, Session: "3c9d1e",
		IP: "203.0.113.7", Agent: "Mozilla/5.0", Lot: "lot-1", Action: "compte.modifier", SOAP: []string{"ModifyAccountRequest"},
		Target: &Target{Type: "compte", ID: "a2e4", Name: "camille.bernard@exemple.test"}, Result: "ok", Code: "c",
		Detail: "deux\nlignes"}
	cases := []struct {
		name string
		e    Event
		line []byte // nil: the event marshalled
	}{
		{"simple", Event{T: "2026-11-29T21:00:00.000Z", ID: "j1", Action: "console.demarrage"}, nil},
		{"complet", full, nil},
		{"refus", Event{ID: "j3", Prev: "p3", Phase: "resultat", Action: "compte.supprimer", Result: "refuse",
			Code: "service.PERM_DENIED", Target: &Target{Type: "compte", Name: "parti@exemple.test"}}, nil},
		{"erreur", Event{ID: "j4", Action: "certificat.recharger", Result: "erreur"}, nil},
		{"saut de ligne", Event{ID: "j5", Action: "compte.renommer", Admin: &Who{Name: "a=b\nc"},
			Target: &Target{Type: "compte", Name: "deux\nlignes é « »"}}, nil},
		{"trop grande", Event{ID: "j6", Action: "grande"}, bytes.Repeat([]byte("x"), 1<<20)},
	}
	for _, c := range cases {
		line := c.line
		if line == nil {
			line, _ = json.Marshal(c.e)
		}
		if err := j.Send(line, c.e, "h-"+c.e.ID, sendWait); err != nil {
			t.Fatalf("%s : %v", c.name, err)
		}
		read(c.name)
	}

	// Through the audit, with a fixed clock: Record, then Begin and End.
	var logged bytes.Buffer
	noTime := func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return a
	}
	a, err := OpenAudit(filepath.Join(t.TempDir(), "audit.jsonl"), slog.New(slog.NewTextHandler(&logged,
		&slog.HandlerOptions{ReplaceAttr: noTime})))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	clock := time.Date(2026, 11, 29, 21, 0, 0, 0, time.UTC)
	a.now = func() time.Time { return clock }
	a.CopyTo(j)
	if err := a.Record(Event{ID: "r1", Admin: who, IP: "127.0.0.1", Action: "connexion", Result: "ok"}); err != nil {
		t.Fatal(err)
	}
	read("audit : connexion")
	act, err := a.Begin(Event{ID: "r2", Admin: who, Action: "compte.supprimer",
		Target: &Target{Type: "compte", Name: "parti@exemple.test"}})
	if err != nil {
		t.Fatal(err)
	}
	read("audit : intention")
	act.End(errors.New("le serveur ne répond pas"), nil)
	read("audit : résultat")

	// journald goes away: the failure is said once, then the copies not made are counted; it comes
	// back: the first copy that goes says how many.
	sock.Close()
	os.Remove(path)
	for _, id := range []string{"r3", "r4"} {
		if err := a.Record(Event{ID: id, Action: "essai"}); err != nil {
			t.Fatal(err)
		}
	}
	back, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer back.Close()
	sock = back
	if err := a.Record(Event{ID: "r5", Action: "essai"}); err != nil {
		t.Fatal(err)
	}
	read("audit : journald revenu")
	// The error's text names the socket and the system's words for it: it is left out.
	g.Log = goldenErr.ReplaceAllString(logged.String(), "err=…")
	return g
}

// TestMakeJournalGolden writes testdata/journald.golden.json into JOURNAL_GOLDEN_DIR, when set.
func TestMakeJournalGolden(t *testing.T) {
	dir := os.Getenv("JOURNAL_GOLDEN_DIR")
	if dir == "" {
		t.Skip("JOURNAL_GOLDEN_DIR")
	}
	b, err := json.MarshalIndent(journalScenario(t), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "journald.golden.json"), append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestJournalGolden(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "journald.golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	var want journalGolden
	if err := json.Unmarshal(b, &want); err != nil {
		t.Fatal(err)
	}
	got := journalScenario(t)
	if len(got.Datagrams) != len(want.Datagrams) {
		t.Fatalf("%d datagrammes, %d attendus", len(got.Datagrams), len(want.Datagrams))
	}
	for i, w := range want.Datagrams {
		if g := got.Datagrams[i]; g.Case != w.Case || !bytes.Equal(g.Bytes, w.Bytes) {
			t.Errorf("%s : datagramme changé\n%q\nattendu\n%q", w.Case, g.Bytes, w.Bytes)
		}
	}
	if got.Log != want.Log {
		t.Errorf("journal du processus changé :\n%s\nattendu :\n%s", got.Log, want.Log)
	}
	if !strings.Contains(want.Log, "not_copied=2") {
		t.Errorf("la référence ne compte pas les copies perdues : %s", want.Log)
	}
}
