// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestEmlName(t *testing.T) {
	for in, want := range map[string]string{
		"Facture d’octobre à valider": "Facture d’octobre à valider.eml",
		"Re: a/b\\c*?\"<>|":           "Re- a-b-c------.eml",
		"  ":                          "message.eml",
		"ligne\nsuivante":             "ligne-suivante.eml",
	} {
		if got := EmlName(in); got != want {
			t.Errorf("%q : %q", in, got)
		}
	}
	long := EmlName(strings.Repeat("é", 200))
	if utf8.RuneCountInString(long) != 84 || !utf8.ValidString(long) {
		t.Errorf("long : %d %q", utf8.RuneCountInString(long), long)
	}
}
