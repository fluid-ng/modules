// SPDX-License-Identifier: AGPL-3.0-or-later

package lecture

import (
	"strings"
	"unicode"

	"golang.org/x/net/idna"
)

// Hosts whose letters can deceive. A name is read label by label, in the form the Lookup profile
// gives it (ToUnicode of ToASCII), never on the text the sender wrote.
//
// A label is deceiving when:
//   - its letters mix writings other than as UTS #39 allows at its "Highly Restrictive" level: one
//     writing; or Latin, Han, Hiragana and Katakana; or Latin, Han and Bopomofo; or Latin, Han and
//     Hangul. Common and Inherited characters (digits, the hyphen, marks) count for none;
//   - or it is all of one writing, Cyrillic or Greek, and every letter of it is one that
//     confusables.txt maps to a single Latin letter (confusable below): "аррӏе" in Cyrillic only;
//   - or it is in punycode (xn--) and does not decode.
//
// A short Greek word whose letters are all among those that pass for Latin ones (γνυ) is marked
// too; the rule cannot tell it from an imitation.
//
// An honest name in one writing (пример.рф, exämple.fr, 例え.jp) is not marked: an alert that rings
// for every international name would soon mean nothing.

// confusable is the letters of Greek and Cyrillic whose entry in confusables.txt (Unicode Security
// Mechanisms, file dated 2026-08-06, Unicode 18.0.0) maps to one lowercase Latin letter. The rule that
// selects them: a single code point, a lowercase letter, of Greek or Cyrillic, whose skeleton is
// one letter from a to z. The comment names the letter.
var confusable = map[rune]rune{
	0x03B1: 'a', // GREEK SMALL LETTER ALPHA
	0x0430: 'a', // CYRILLIC SMALL LETTER A
	0x03F2: 'c', // GREEK LUNATE SIGMA SYMBOL
	0x0441: 'c', // CYRILLIC SMALL LETTER ES
	0x1C83: 'c', // CYRILLIC SMALL LETTER WIDE ES
	0x0501: 'd', // CYRILLIC SMALL LETTER KOMI DE
	0x0435: 'e', // CYRILLIC SMALL LETTER IE
	0x04BD: 'e', // CYRILLIC SMALL LETTER ABKHASIAN CHE
	0x04BB: 'h', // CYRILLIC SMALL LETTER SHHA
	0x03B9: 'i', // GREEK SMALL LETTER IOTA
	0x0456: 'i', // CYRILLIC SMALL LETTER BYELORUSSIAN-UKRAINIAN I
	0xA647: 'i', // CYRILLIC SMALL LETTER IOTA
	0x03F3: 'j', // GREEK LETTER YOT
	0x0458: 'j', // CYRILLIC SMALL LETTER JE
	0x04CF: 'l', // CYRILLIC SMALL LETTER PALOCHKA
	0x03BF: 'o', // GREEK SMALL LETTER OMICRON
	0x03C3: 'o', // GREEK SMALL LETTER SIGMA
	0x043E: 'o', // CYRILLIC SMALL LETTER O
	0x1C82: 'o', // CYRILLIC SMALL LETTER NARROW O
	0x03C1: 'p', // GREEK SMALL LETTER RHO
	0x03F1: 'p', // GREEK RHO SYMBOL
	0x03F8: 'p', // GREEK SMALL LETTER SHO
	0x0440: 'p', // CYRILLIC SMALL LETTER ER
	0x051B: 'q', // CYRILLIC SMALL LETTER QA
	0x1D26: 'r', // GREEK LETTER SMALL CAPITAL GAMMA
	0x0433: 'r', // CYRILLIC SMALL LETTER GHE
	0x0455: 's', // CYRILLIC SMALL LETTER DZE
	0x03C5: 'u', // GREEK SMALL LETTER UPSILON
	0x03BD: 'v', // GREEK SMALL LETTER NU
	0x0475: 'v', // CYRILLIC SMALL LETTER IZHITSA
	0x0461: 'w', // CYRILLIC SMALL LETTER OMEGA
	0x0448: 'w', // CYRILLIC SMALL LETTER SHA
	0x051D: 'w', // CYRILLIC SMALL LETTER WE
	0x0445: 'x', // CYRILLIC SMALL LETTER HA
	0x03B3: 'y', // GREEK SMALL LETTER GAMMA
	0x0443: 'y', // CYRILLIC SMALL LETTER U
	0x04AF: 'y', // CYRILLIC SMALL LETTER STRAIGHT U
}

// mixAllowed are the sets of writings that may meet in one label (UTS #39, "Highly Restrictive",
// beyond a single writing).
var mixAllowed = []map[string]bool{
	{"Latin": true, "Han": true, "Hiragana": true, "Katakana": true},
	{"Latin": true, "Han": true, "Bopomofo": true},
	{"Latin": true, "Han": true, "Hangul": true},
}

// scriptTables are the writings by name, Common and Inherited left out.
var scriptTables = func() map[string]*unicode.RangeTable {
	m := map[string]*unicode.RangeTable{}
	for name, t := range unicode.Scripts {
		if name != "Common" && name != "Inherited" {
			m[name] = t
		}
	}
	return m
}()

// scriptOf is the writing of a character, or "" for those that belong to none (digits, hyphen,
// marks). It reads the Script property (unicode.Scripts), not Script_Extensions as UTS #39 does: a
// character shared by two writings, such as a Han or Katakana mark, counts for the one it is
// assigned to. The cases that differ are marks and punctuation of the East Asian writings.
func scriptOf(r rune) string {
	if r < 0x80 {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			return "Latin"
		}
		return ""
	}
	for name, t := range scriptTables {
		if unicode.Is(t, r) {
			return name
		}
	}
	return ""
}

// deceptiveLabel says whether a label, in Unicode, mixes writings or imitates Latin letters in
// another writing.
func deceptiveLabel(label string) bool {
	scripts := map[string]bool{}
	var letters []rune
	ascii := true
	for _, r := range label {
		if r >= 0x80 {
			ascii = false
		}
		if s := scriptOf(r); s != "" {
			scripts[s] = true
			letters = append(letters, r)
		}
	}
	if ascii || len(letters) == 0 {
		return false
	}
	if len(scripts) > 1 {
		for _, ok := range mixAllowed {
			within := true
			for s := range scripts {
				within = within && ok[s]
			}
			if within {
				return false
			}
		}
		return true
	}
	if !scripts["Cyrillic"] && !scripts["Greek"] {
		return false
	}
	for _, r := range letters {
		if _, ok := confusable[r]; !ok {
			return false
		}
	}
	return true
}

// Deceptive says whether a host, as a link writes it, can deceive the eye. The host is that of the
// link read through the redirectors that name their target.
func Deceptive(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if host == "" || len(host) > 1024 {
		return false
	}
	ascii, err := idna.Lookup.ToASCII(host)
	if err != nil {
		// A label in punycode that does not decode: the address bar would not show what it names.
		for _, l := range strings.Split(host, ".") {
			if strings.HasPrefix(l, "xn--") {
				return true
			}
		}
		return false
	}
	shown, err := idna.Lookup.ToUnicode(ascii)
	if err != nil {
		return true
	}
	for _, l := range strings.Split(shown, ".") {
		if deceptiveLabel(l) {
			return true
		}
	}
	return false
}

// deceptiveDestination says whether a link leads to a host whose characters can deceive the eye,
// and gives that host in punycode. The host is empty when it cannot be written without risk: the
// text of a host comes from the sender, url.Parse lets through bytes that are not letters (spaces
// of other writings, signs), and a name that does not convert is not repeated, to the reader or to
// the model. Only what ToASCII gives, and only letters, digits, dots and hyphens, is returned.
func deceptiveDestination(href string) (host string, ok bool) {
	raw, found := rawDestination(href)
	if !found || !Deceptive(raw) {
		return "", false
	}
	a, err := idna.Lookup.ToASCII(raw)
	if err != nil || a == "" {
		return "", true
	}
	for i := 0; i < len(a); i++ {
		if c := a[i]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '-') {
			return "", true
		}
	}
	return a, true
}
