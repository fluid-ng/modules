// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/auditchain"
)

// The console on internal/auditchain, against the log its own code wrote before the chain moved
// there (internal/auditchain/testdata, frozen): it verifies it, goes on with it, and writes the same
// journal.resume and journal.join lines, but for their time, id and hash. The log of testdata holds the
// former names of those two (journal.reprise, journal.raccord), still read; testdata/english holds the
// same log as the code writes it now, and is what the new lines are compared with.

func frozenAudit(t *testing.T) string { return frozenAuditIn(t, "") }

func frozenAuditIn(t *testing.T, sub string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"audit.jsonl-20261128", "audit.jsonl"} {
		b, err := os.ReadFile(filepath.Join("..", "auditchain", "testdata", sub, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "audit.jsonl")
}

func auditLines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

// sameLine compares two lines but for t, id and prec.
func sameLine(t *testing.T, got, want string) {
	t.Helper()
	var g, w map[string]any
	if err := json.Unmarshal([]byte(got), &g); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"t", "id", "prec"} {
		delete(g, k)
		delete(w, k)
	}
	if !reflect.DeepEqual(g, w) {
		t.Errorf("ligne écrite :\n%s\nligne du journal figé :\n%s", got, want)
	}
}

func TestAuditGoesOnWithFrozen(t *testing.T) {
	cur := frozenAudit(t)
	old := cur + "-20261128"
	if n, notes, err := VerifyAuditNotes([]string{old, cur}); err != nil || n != 10 || len(notes) != 1 {
		t.Fatalf("%d lignes, %q, %v", n, notes, err)
	}
	before := auditLines(t, cur)
	a, err := OpenAudit(cur, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Record(Event{ID: NewEventID(), Action: "console.demarrage"}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	after := auditLines(t, cur)
	var e Event
	if len(after) != len(before)+1 || json.Unmarshal([]byte(after[len(after)-1]), &e) != nil ||
		e.Prev != auditchain.Hash([]byte(before[len(before)-1])) {
		t.Errorf("la ligne neuve ne suit pas la dernière du journal figé : %s", after[len(after)-1])
	}
	if n, err := VerifyAudit([]string{old, cur}); err != nil || n != 11 {
		t.Errorf("%d lignes, %v", n, err)
	}
}

func TestAuditWritesFrozenLines(t *testing.T) {
	cur := frozenAuditIn(t, "english")
	frozen := append(auditLines(t, cur+"-20261128"), auditLines(t, cur)...)
	f, err := os.OpenFile(cur, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"t":"2026-11-29T21:00:00.000Z","id":"coupee2","prec":"`)
	f.Close()
	a, err := OpenAudit(cur, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := os.Rename(cur, cur+"-20261129"); err != nil {
		t.Fatal(err)
	}
	if err := a.Reopen(); err != nil {
		t.Fatal(err)
	}
	rotated := auditLines(t, cur+"-20261129")
	sameLine(t, rotated[len(rotated)-1], frozen[9]) // journal.resume
	sameLine(t, auditLines(t, cur)[0], frozen[6])   // journal.join
	n, notes, err := VerifyAuditNotes([]string{cur + "-20261128", cur + "-20261129", cur})
	if err != nil || n != 12 || len(notes) != 2 {
		t.Errorf("%d lignes, %q, %v", n, notes, err)
	}
}
