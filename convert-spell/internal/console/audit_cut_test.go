// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// A write that fails leaves the log broken: nothing more is written, even once the file could take
// it again, until the console starts again.
func TestAuditStopsAfterFailedWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	a, err := OpenAudit(path, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.Record(Event{ID: "1", Action: "essai"}); err != nil {
		t.Fatal(err)
	}
	good := a.f
	ro, err := os.Open(path) // read only: Write fails
	if err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.f = ro
	a.mu.Unlock()
	if err := a.Record(Event{ID: "2", Action: "essai"}); err == nil {
		t.Fatal("l'écriture devait échouer")
	}
	a.mu.Lock()
	a.f = good
	a.mu.Unlock()
	ro.Close()
	if err := a.Record(Event{ID: "3", Action: "essai"}); err == nil || !strings.Contains(err.Error(), "restart") {
		t.Errorf("après un échec, plus rien ne doit s'écrire : %v", err)
	}
}

// At start, a cut last line is ended, and a journal.reprise line resumes the chain at the last whole
// line; VerifyAudit lets that pair pass, and says it. A cut line without it stays unreadable.
func TestAuditResumesAfterCutLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	a, err := OpenAudit(path, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"1", "2", "3"} {
		if err := a.Record(Event{ID: id, Action: "essai"}); err != nil {
			t.Fatal(err)
		}
	}
	a.Close()
	f, _ := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	f.WriteString(`{"t":"2026-11-08T20:00:00.000Z","id":"4","prec":"`)
	f.Close()
	if _, err := VerifyAudit([]string{path}); err == nil || !strings.Contains(err.Error(), "line 4: unreadable") {
		t.Errorf("une ligne coupée seule doit être illisible : %v", err)
	}
	a, err = OpenAudit(path, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Record(Event{ID: "5", Action: "essai"}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	n, notes, err := VerifyAuditNotes([]string{path})
	if err != nil || n != 5 || len(notes) != 1 || !strings.Contains(notes[0], "line 4: incomplete") {
		t.Errorf("reprise : %d lignes, %v, %v", n, notes, err)
	}
	b, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 6 || !strings.Contains(lines[4], `"action":"journal.resume"`) {
		t.Errorf("la ligne de reprise doit suivre la ligne coupée : %q", lines)
	}
	// A cut line followed by anything else than journal.reprise is not let through.
	bad := filepath.Join(t.TempDir(), "audit.jsonl")
	os.WriteFile(bad, []byte(lines[0]+"\n"+`{"t":"x`+"\n"+lines[1]+"\n"), 0o600)
	if _, err := VerifyAudit([]string{bad}); err == nil {
		t.Error("une ligne coupée sans reprise doit rompre la vérification")
	}
}
