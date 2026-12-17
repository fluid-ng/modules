// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"slices"
	"strings"
	"testing"
)

// encodeTags writes names as Zimbra does (TagUtil.encodeTags): each backslash doubled, then each
// comma escaped, the names joined by commas.
func encodeTags(names []string) string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = strings.ReplaceAll(strings.ReplaceAll(n, `\`, `\\`), ",", `\,`)
	}
	return strings.Join(out, ",")
}

func TestTagNames(t *testing.T) {
	for _, c := range []struct {
		name, tn string
		want     []string
	}{
		{"nothing", "", nil},
		{"one", "Clients", []string{"Clients"}},
		{"two", "Clients,Factures", []string{"Clients", "Factures"}},
		{"an escaped comma", `Un\, deux,Trois`, []string{"Un, deux", "Trois"}},
		{"a name made of a comma", `\,`, []string{","}},
		{"a comma alone", ",", nil},
		{"commas alone", ",,,", nil},
		{"an escaped backslash", `a\\b`, []string{`a\b`}},
		{"a name ending in a backslash", `a\\,b`, []string{`a\`, "b"}},
		{"a backslash then an escaped comma", `a\\\,b`, []string{`a\,b`}},
		{"a lone backslash at the end, kept", `a\`, []string{`a\`}},
		{"an empty name between two", "a,,b", []string{"a", "b"}},
		{"a leading and a trailing comma", ",a,", []string{"a"}},
		{"a name of spaces, kept", "a, ,b", []string{"a", " ", "b"}},
		{"spaces around a name, kept", " a , b", []string{" a ", " b"}},
		{"Unicode", "partagé avec l'IA,日本語,🙂", []string{"partagé avec l'IA", "日本語", "🙂"}},
		{"Unicode around an escaped comma", `é\,ü`, []string{"é,ü"}},
		{"bytes that are not UTF-8, kept", "a\xff,\xc3", []string{"a\xff", "\xc3"}},
		{"an escaped letter", `\a`, []string{"a"}},
	} {
		if got := TagNames(c.tn); !slices.Equal(got, c.want) {
			t.Errorf("%s: TagNames(%q) = %q, want %q", c.name, c.tn, got, c.want)
		}
	}
}

// Whatever names Zimbra writes, they are read back as they are. A name is never empty in Zimbra.
func FuzzTagNames(f *testing.F) {
	for _, s := range []string{"", "a", "a,b", `a\b`, `a\`, ",", `\,`, " ", "a\x00b", "a\x00,\x00b", "é\x00日本", "\xff"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		var names []string
		for n := range strings.SplitSeq(s, "\x00") {
			if n != "" {
				names = append(names, n)
			}
		}
		if got := TagNames(encodeTags(names)); !slices.Equal(got, names) {
			t.Fatalf("names %q, encoded %q, read %q", names, encodeTags(names), got)
		}
		// Any tn, written by Zimbra or not, is read to names that read back the same.
		read := TagNames(s)
		if again := TagNames(encodeTags(read)); !slices.Equal(again, read) {
			t.Fatalf("tn %q: read %q, then %q", s, read, again)
		}
		for _, n := range read {
			if n == "" {
				t.Fatalf("tn %q: an empty name", s)
			}
		}
	})
}
