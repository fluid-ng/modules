// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The console of the second version says nothing of Exchange: its switch is the first version's, and only where the
// server offers it.
func TestTheSecondConsoleSaysNothingOfExchange(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	more, _ := filepath.Glob("templates/*")
	files = append(files, more...)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if s := string(b); strings.Contains(s, "Exchange") || strings.Contains(s, "zimbraFeatureEws") {
			t.Errorf("%s speaks of Exchange", f)
		}
	}
	if len(files) < 20 {
		t.Errorf("only %d files read: the test no longer looks at the console", len(files))
	}
}
