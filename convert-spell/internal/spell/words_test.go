// SPDX-License-Identifier: AGPL-3.0-or-later

package spell

import (
	"reflect"
	"testing"
)

// Each case follows a line of aspell.php (zm-aspell, src/php/aspell.php).
func TestWords(t *testing.T) {
	cases := []struct {
		name    string
		text    string
		ignore  string
		allCaps bool
		want    []string
	}{
		{"plain words", "Bonjour le mond", "", false, []string{"Bonjour", "le", "mond"}},
		{"duplicates once, case kept", "le chat le Chat", "", false, []string{"le", "chat", "Chat"}},
		{"addresses, URLs, hashtags, ~ and : go with their whole run",
			"voir https://exemple.fr/x et bob@exemple.fr #tag ~home a:b fin", "", false,
			[]string{"voir", "et", "fin"}},
		{"a run ends at ASCII blanks only", "avant x y@z après", "", false, []string{"avant", "après"}},
		{"two dashes or more split", "avant--après a --- b", "", false, []string{"avant", "après", "a", "b"}},
		{"a word ending with a dash takes the next one with it", "auto-\nmobile reste", "", false, []string{"reste"}},
		{"dash at the very end", "fin-", "", false, nil},
		{"a dash or a digit inside: not checked", "peut-être 2fa abc123 Ⅻ ok", "", false, []string{"ok"}},
		{"ASCII apostrophe stays in the word", "l'été dernier", "", false, []string{"l'été", "dernier"}},
		{"typographic apostrophe stays in the word (aspell.php split there)", "l’été", "", false, []string{"l’été"}},
		{"ignore list, exact and case-sensitive", "le blog Zimbra zimbra", "blog, zimbra", false,
			[]string{"le", "Zimbra"}},
		{"ignoreAllCaps, ASCII", "ONU et Onu", "", true, []string{"et", "Onu"}},
		{"ignoreAllCaps, accented capitals (aspell.php missed them)", "ÉTÉ et été", "", true,
			[]string{"et", "été"}},
		{"ignoreAllCaps keeps a capital word with an apostrophe", "L'ONU", "", true, []string{"L'ONU"}},
		{"without ignoreAllCaps, capitals are checked", "ONU ÉTÉ", "", false, []string{"ONU", "ÉTÉ"}},
		{"stripslashes: escaped apostrophe", `l\'été`, "", false, []string{"l'été"}},
		{"stripslashes: double backslash splits", `a\\b`, "", false, []string{"a", "b"}},
		{"stripslashes: \\0 is a NUL, a separator", `a\0b`, "", false, []string{"a", "b"}},
		{"Devanagari signs stay in the word", "नमस्ते दुनिया", "", false, []string{"नमस्ते", "दुनिया"}},
		{"other combining marks split, as in aspell.php", "éte", "", false, []string{"e", "te"}},
		{"invalid UTF-8 is a separator", "abc\xffdef", "", false, []string{"abc", "def"}},
		{"only separators", " , ; ! ", "", false, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Words(c.text, IgnoreList(c.ignore), c.allCaps)
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("Words(%q) = %q, want %q", c.text, got, c.want)
			}
		})
	}
}

func TestIgnoreList(t *testing.T) {
	got := IgnoreList(" blog,zimbra\tfoo,, bar\n")
	for _, w := range []string{"blog", "zimbra", "foo", "bar"} {
		if !got[w] {
			t.Errorf("%q missing from %v", w, got)
		}
	}
	if len(got) != 4 {
		t.Errorf("IgnoreList: %d words, want 4: %v", len(got), got)
	}
}

func TestStripSlashes(t *testing.T) {
	for in, want := range map[string]string{
		`plain`:     `plain`,
		`a\'b`:      `a'b`,
		`a\\b`:      `a\b`,
		`a\0b`:      "a\x00b",
		`trailing\`: `trailing`,
		`\\\\`:      `\\`,
	} {
		if got := stripSlashes(in); got != want {
			t.Errorf("stripSlashes(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestForEngineAndAsWritten(t *testing.T) {
	sent, written := ForEngine([]string{"aujourd’hui", "l’étté", "l'étté", "mond"})
	if want := []string{"aujourd'hui", "l'étté", "mond"}; !reflect.DeepEqual(sent, want) {
		t.Errorf("sent %q, want %q", sent, want)
	}
	got := AsWritten([]Misspelling{
		{"l'étté", []string{"l'été", "lutte"}},
		{"étté", []string{"été"}},
		{"mond", []string{"monde"}},
	}, written)
	want := []Misspelling{
		{"l’étté", []string{"l’été", "lutte"}},
		{"étté", []string{"été"}},
		{"mond", []string{"monde"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("AsWritten = %q, want %q", got, want)
	}
}
