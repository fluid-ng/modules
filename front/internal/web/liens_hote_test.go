// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"testing"

	"github.com/fluid-ng/modules/front/internal/lecture"
)

// The letters that pass for Latin ones are given as escapes, so that what a test says cannot be
// changed by an editor that shows or folds them: U+0430 is the Cyrillic small letter A and U+0435 the
// Cyrillic small letter IE (a Latin a and a Latin e to the eye), U+03BF the Greek omicron, U+0440 the
// Cyrillic ER (a Latin p), U+04CF the Cyrillic palochka (a Latin l). The honest names are written as
// they are.
func TestDeceptiveHosts(t *testing.T) {
	cases := []struct {
		name, host string
		want       bool
	}{
		// Mixed writings in one label.
		{"Latin and Cyrillic", "ex\u0430mple.example.org", true},
		{"Latin and Greek", "ex\u03bfmple.example.org", true},
		{"only the first label", "\u0430pple.example.org", true},
		{"the same, as punycode", "xn--pple-43d.example.org", true},
		// All of one writing, every letter of it one that passes for a Latin letter.
		{"Greek, every letter one that passes for a Latin one", "\u03b3\u03bd\u03c5.example.org", true},
		{"Cyrillic that reads as apple", "\u0430\u0440\u0440\u04cf\u0435.example.org", true},
		{"the same, as punycode", "xn--80ak6aa92e.example.org", true},
		// Punycode that does not decode.
		{"punycode that does not decode", "xn--a-.example.org", true},
		// Honest names: one writing, or the combinations of UTS #39.
		{"Cyrillic", "\u043fример.example.org", false},
		{"Greek", "παράδειγμα.example.org", false},
		{"Latin with accents", "exämple.example.fr", false},
		{"Latin and digits", "a1.example.org", false},
		{"a Cyrillic label under a Latin one", "пример.example.org", false},
		{"Japanese katakana with Latin", "ブログabc.example.jp", false},
		{"Japanese kanji, hiragana and Latin", "例えabc.example.jp", false},
		{"Korean alone", "한국.example.kr", false},
		{"Korean with Latin", "한국abc.example.kr", false},
		{"Chinese with Latin", "例子abc.example.cn", false},
		{"Arabic", "مثال.example.org", false},
		{"Hebrew", "דוגמה.example.org", false},
		{"plain", "www.example.org", false},
		{"an address", "203.0.113.5", false},
		{"punycode of an honest name", "xn--exmple-cua.example.fr", false},
		{"nothing", "", false},
	}
	for _, c := range cases {
		if got := lecture.Deceptive(c.host); got != c.want {
			t.Errorf("%s: deceptive(%q) = %v, want %v", c.name, c.host, got, c.want)
		}
	}
}

// What the pane and the gateway are told of a link whose host deceives: the host in punycode, for a
// link read through a redirector too; nothing for an honest one.
func TestDeceptiveDestination(t *testing.T) {
	for _, c := range []struct{ href, want string }{
		{"https://ex\u0430mple.example.org/login", "xn--exmple-4nf.example.org"},
		{"https://www.example.org/", ""},
		{"https://\u043fример.example.org/", ""},
		{"mailto:ex\u0430mple@example.org", ""},
		{"https://www.google.com/url?q=https%3A%2F%2Fex\u0430mple.example.org%2F", "xn--exmple-4nf.example.org"},
	} {
		got, ok := lecture.DeceptiveDestination(c.href)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("deceptiveDestination(%q) = %q, %v; want %q", c.href, got, ok, c.want)
		}
	}
}

func FuzzDeceptive(f *testing.F) {
	for _, s := range []string{"example.org", "xn--pple-43d.org", "a.b.c", "", "xn--", "..", "аpple.org"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, host string) { _ = lecture.Deceptive(host) })
}
