// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import "testing"

// a variation selector after each visible character carries a byte no one
// sees ("emoji smuggling"). A selector is kept only after a character that has variants of its kind;
// any other is taken out, and the text holds a hidden passage.
func TestVariationSelectors(t *testing.T) {
	for _, c := range []struct {
		name, in, want string
		smuggled       int
	}{
		{"Latin letters, each with a selector", "H\uFE00e\uFE01l\U000E0101l\U000E0102o\uFE02 visible", "Hello visible", 1},
		{"an emoji and its presentation", "\u2764\uFE0F merci", "\u2764\uFE0F merci", 0},
		{"a keycap", "1\uFE0F\u20E3 un", "1\uFE0F\u20E3 un", 0},
		{"text presentation of a symbol", "\u2600\uFE0E soleil", "\u2600\uFE0E soleil", 0},
		{"a Han ideograph and its variant", "\u845B\U000E0100 nom", "\u845B\U000E0100 nom", 0},
		{"an ideographic variant after a Latin letter", "a\U000E0100b", "ab", 1},
		{"a mathematical symbol, a standardized variant", "\u2229\uFE00 ensemble", "\u2229\uFE00 ensemble", 0},
		{"zero with a short stroke", "0\uFE00", "0\uFE00", 0},
		{"one with a standardized variant it has not", "1\uFE00", "1", 1},
		{"emoji presentation after a letter", "x\uFE0Fy", "xy", 1},
		{"two selectors: the second goes, and carries a byte", "\u2764\uFE0F\uFE0E", "\u2764\uFE0F", 1},
		{"a run of selectors after an emoji and its presentation, once a text", "\u2764\uFE0F\uFE00\uFE01 \u2600\uFE0E\uFE02", "\u2764\uFE0F \u2600\uFE0E", 1},
		{"an emoji drawn from punctuation, and from a letter", "\u203C\uFE0F \u2139\uFE0F", "\u203C\uFE0F \u2139\uFE0F", 0},
		{"an arrow, a mathematical symbol drawn as an emoji", "\u2194\uFE0F", "\u2194\uFE0F", 0},
		{"a Han ideograph and its compatibility variant", "\u349E\uFE00", "\u349E\uFE00", 0},
		{"a Phags-pa letter and its variant", "\uA856\uFE00", "\uA856\uFE00", 0},
		{"a Myanmar letter and its variant", "\u1000\uFE00", "\u1000\uFE00", 0},
		{"a Mongolian letter: its variants have selectors of their own", "\u1820\uFE00", "\u1820", 1},
		{"a selector first", "\uFE0Fa", "a", 1},
	} {
		out, _, smuggled := withoutInvisible(c.in)
		if out != c.want || smuggled != c.smuggled {
			t.Errorf("%s: %+q (%d hidden), %+q (%d) wanted", c.name, out, smuggled, c.want, c.smuggled)
		}
	}
	// Through Extract: the hidden passage is said.
	for _, c := range []struct{ in, want string }{
		{"H\uFE00e\uFE01l\uFE02l\uFE03o visible", "Hello visible"},
		{"\u2764\uFE0F\uFE01\uFE02 visible", "\u2764\uFE0F visible"},
	} {
		if r := Extract(t.Context(), Mail{Text: c.in}, MaxChars); r.Text != c.want || r.Hidden == 0 {
			t.Fatalf("%+q: %+v", c.in, r)
		}
	}
}
