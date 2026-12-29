// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/json"
	"os"
	"testing"
)

// Every name of a day and of a month (in full, abridged, in its short and in its initial forms) has a line in the file of each
// language of the interface, the hidden ones included: a missing one would show the English word in the middle of a translated agenda.
// The file is read, not the language: a word that is the same in both (« April » in German) is a translation too.
func TestEveryDateNameExistsInEachLanguage(t *testing.T) {
	var keys []string
	for _, group := range [][]string{dayKeys[:], dayAbbrKeys[:], dayAbbrLowKeys[:], dayInitialKeys[:], monthKeys[:], monthAbbrKeys[:]} {
		keys = append(keys, group...)
	}
	if len(keys) != 52 {
		t.Fatalf("%d names of days and months, want 52", len(keys))
	}
	for _, code := range []string{"fr", "de", "it", "es"} {
		raw, err := os.ReadFile("../i18n/locales/" + code + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var lines map[string]string
		if err := json.Unmarshal(raw, &lines); err != nil {
			t.Fatalf("%s: %v", code, err)
		}
		for _, k := range keys {
			if v, ok := lines[k]; !ok || v == "" {
				t.Errorf("%s: no line for %q", code, k)
			}
		}
	}
}
