// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The new place when it exists; else the former one when only that exists, with a line that says the migration did
// not happen; else the new one. For the journal, that keeps the chain: no new file is born beside the former one.
func TestPlaceOf(t *testing.T) {
	dir := t.TempDir()
	now, former := filepath.Join(dir, "nouveau", "acme.jsonl"), filepath.Join(dir, "ancien", "acme.jsonl")
	var line bytes.Buffer
	if got := PlaceOf("journal", now, former, &line); got != now || line.Len() != 0 {
		t.Errorf("rien nulle part : %q, ligne %q", got, line.String())
	}
	if err := os.MkdirAll(filepath.Dir(former), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(former, []byte("{\"t\":\"x\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := PlaceOf("journal", now, former, &line); got != former {
		t.Errorf("seul l'ancien existe : %q", got)
	}
	for _, want := range []string{"journal", now, former, "migration"} {
		if !strings.Contains(line.String(), want) {
			t.Errorf("la ligne de repli ne dit pas %q : %q", want, line.String())
		}
	}
	if _, err := os.Stat(filepath.Dir(now)); err == nil {
		t.Error("le répertoire neuf est né avant le déplacement")
	}
	line.Reset()
	if err := os.MkdirAll(filepath.Dir(now), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(now, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := PlaceOf("journal", now, former, &line); got != now || line.Len() != 0 {
		t.Errorf("les deux existent : %q, ligne %q", got, line.String())
	}
}
