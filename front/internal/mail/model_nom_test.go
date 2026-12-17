// SPDX-License-Identifier: AGPL-3.0-or-later
package mail

import (
	"strings"
	"testing"
	"unicode/utf16"
)

// A name the server takes for a file (MailItem.validateItemName): « : », « / », « \ », « " », tab
// and line breaks replaced, control characters left out, no space at either end, neither « . » nor
// « .. », 255 UTF-16 units at most, the extension kept.
func TestNameItem(t *testing.T) {
	for in, want := range map[string]string{
		"Security report: six issues in Zimbra Collaboration 10.1.21 (encrypted, PGP).eml": "Security report - six issues in Zimbra Collaboration 10.1.21 (encrypted, PGP).eml",
		"Objet : réponse.txt":       "Objet - réponse.txt",
		"12:30.txt":                 "12-30.txt",
		`Rapport "final" v1/v2.pdf`: "Rapport 'final' v1_v2.pdf",
		`C:\Images\logo.png`:        "C-_Images_logo.png",
		"ligne\r\nsuite\tfin.txt":   "ligne suite fin.txt",
		"a\x00b\x1fc\u0085d.txt":    "abcd.txt",
		"  devis.pdf  ":             "devis.pdf",
		"":                          "piece-jointe",
		" . ":                       "piece-jointe",
		"..":                        "piece-jointe",
		"\x01\x02":                  "piece-jointe",
		"déjà bon.odt":              "déjà bon.odt",
		"bad\xffutf8.txt":           "badutf8.txt",
	} {
		if got := NameItem(in); got != want {
			t.Errorf("%q : %q, %q attendu", in, got, want)
		}
	}
	// Too long: cut before the extension, which stays; counted as Java counts (UTF-16).
	long := NameItem(strings.Repeat("a", 300) + ".txt")
	if len(long) != 255 || !strings.HasSuffix(long, "a.txt") {
		t.Errorf("trop long : %d %q", len(long), long[len(long)-10:])
	}
	emoji := NameItem(strings.Repeat("😀", 200) + ".pdf") // 2 UTF-16 units each
	if n := len(utf16.Encode([]rune(emoji))); n > 255 || n < 253 || !strings.HasSuffix(emoji, "😀.pdf") {
		t.Errorf("emoji : %d unités", n)
	}
	if got := NameItem(strings.Repeat("b", 300) + "." + strings.Repeat("x", 20)); len(got) != 255 || strings.Contains(got, ".") {
		t.Errorf("extension trop longue gardée : %q", got[len(got)-10:])
	}
	if got := NameItem(strings.Repeat(" ", 10) + strings.Repeat("c", 260) + " .pdf"); len(got) > 255 || !strings.HasSuffix(got, "c .pdf") && !strings.HasSuffix(got, "c.pdf") {
		t.Errorf("espaces : %q", got[len(got)-10:])
	}
	// One pass over the name, whatever its length.
	if got := NameItem(strings.Repeat("d", 1<<20)); len(got) != 255 {
		t.Errorf("un mégaoctet : %d", len(got))
	}
}
