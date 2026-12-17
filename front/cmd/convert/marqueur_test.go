package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The marker is the new one when it exists, else the former one when only that exists, with a line that says
// the migration did not happen, else the new one.
func TestPlaceOf(t *testing.T) {
	dir := t.TempDir()
	now, former := filepath.Join(dir, "nouveau"), filepath.Join(dir, "ancien")
	var line bytes.Buffer
	markerLog = &line
	defer func() { markerLog = os.Stderr }()

	if got := placeOf(now, former); got != now || line.Len() != 0 {
		t.Errorf("rien nulle part : %q, ligne %q", got, line.String())
	}
	if err := os.WriteFile(former, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := placeOf(now, former); got != former {
		t.Errorf("seul l'ancien existe : %q", got)
	}
	for _, want := range []string{now, former, "migration"} {
		if !strings.Contains(line.String(), want) {
			t.Errorf("la ligne de repli ne dit pas %q : %q", want, line.String())
		}
	}
	line.Reset()
	if err := os.WriteFile(now, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := placeOf(now, former); got != now || line.Len() != 0 {
		t.Errorf("les deux existent : %q, ligne %q", got, line.String())
	}
}
