// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
)

// A default place is the new one; the former one serves while the new one is absent and the former one is
// there, and a line says so. Both there (the migration done, a link or the moved directory), the new one
// serves and nothing is said. Neither there: the new one, which a command may create.
func TestPlaceOf(t *testing.T) {
	dir := t.TempDir()
	now, former := filepath.Join(dir, "nouveau"), filepath.Join(dir, "ancien")
	var line bytes.Buffer
	defer func(w *bytes.Buffer) { formerLog = os.Stderr }(&line)
	formerLog = &line

	if got := placeOf("état", now, former); got != now || line.Len() != 0 {
		t.Errorf("rien nulle part : %q, ligne %q", got, line.String())
	}
	if err := os.Mkdir(former, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := placeOf("état", now, former); got != former {
		t.Errorf("seul l'ancien existe : %q", got)
	}
	for _, want := range []string{"état", now, former, "migration"} {
		if !strings.Contains(line.String(), want) {
			t.Errorf("la ligne de repli ne dit pas %q : %q", want, line.String())
		}
	}
	line.Reset()
	if err := os.Mkdir(now, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := placeOf("état", now, former); got != now || line.Len() != 0 {
		t.Errorf("les deux existent : %q, ligne %q", got, line.String())
	}
}

// The audit log is the case that matters: while the former file is there and the new one is not, the former
// serves, and the chain goes on in it ; no new chain is born in the new place, which stays absent.
func TestFormerAuditChainGoesOn(t *testing.T) {
	dir := t.TempDir()
	former := filepath.Join(dir, "ancien", "audit.jsonl")
	now := filepath.Join(dir, "nouveau", "audit.jsonl")
	if err := os.MkdirAll(filepath.Dir(former), 0o700); err != nil {
		t.Fatal(err)
	}
	var line bytes.Buffer
	defer func() { formerLog = os.Stderr }()
	formerLog = &line

	a, err := audit.Open(former, "fluid-ng-gateway", nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := a.Record(audit.Event{Action: audit.ActionStart}); err != nil {
			t.Fatal(err)
		}
	}
	chosen := placeOf("journal d'audit", now, former)
	if chosen != former {
		t.Fatalf("le journal d'avant doit servir : %q", chosen)
	}
	b, err := audit.Open(chosen, "fluid-ng-gateway", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Record(audit.Event{Action: audit.ActionStart}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(former)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimRight(raw, "\n"), []byte("\n"))
	if len(lines) != 3 {
		t.Fatalf("%d lignes, 3 attendues", len(lines))
	}
	var third audit.Event
	if err := json.Unmarshal(lines[2], &third); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(lines[1])
	if third.Prev != hex.EncodeToString(sum[:]) {
		t.Errorf("la chaîne est coupée : prec %q", third.Prev)
	}
	if _, err := os.Stat(now); err == nil {
		t.Error("un journal neuf est né à côté de celui d'avant")
	}
	if _, err := os.Stat(filepath.Dir(now)); err == nil {
		t.Error("le répertoire neuf est né avant le déplacement")
	}
}
