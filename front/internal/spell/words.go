// SPDX-License-Identifier: AGPL-3.0-or-later

// Package spell stands in for Zimbra's aspell.php, the HTTP endpoint that mailboxd calls for
// CheckSpellingRequest (zimbraSpellCheckURL). It accepts the same form, answers in the same text
// format, and checks words through an ispell-compatible program (aspell -a or hunspell -a) run as
// a subprocess, without a shell.
package spell

import (
	"strings"
	"unicode"
)

// Words returns the words aspell.php would check in text, in order and without duplicates.
//
// It follows aspell.php (zm-aspell, src/php/aspell.php) step by step:
//  1. stripslashes;
//  2. any run of non-blank characters that contains @ / : # or ~ is removed (addresses, URLs,
//     hashtags);
//  3. two dashes or more become a space;
//  4. the text is split on anything that is not a letter, a Devanagari character, a digit, a dash
//     or an apostrophe;
//  5. a word in ignore is skipped; a word that ends with a dash is skipped together with the next
//     one (hyphenation at a line end); a word that contains a digit or a dash is skipped; with
//     ignoreAllCaps, a word made of capital letters only is skipped; duplicates are skipped.
//
// Two deliberate differences:
//   - aspell.php tests capitals byte by byte, without the u modifier, so a capitalised word with a
//     non-ASCII letter (ÉTÉ) was never ignored. Here it is.
//   - aspell.php splits on the typographic apostrophe (’, U+2019, what macOS and iOS type), so
//     aujourd’hui gave « aujourd » and « hui ». Here it stays in the word, like the ASCII one;
//     ForEngine then gives the engine an ASCII apostrophe.
func Words(text string, ignore map[string]bool, ignoreAllCaps bool) []string {
	text = strings.ToValidUTF8(stripSlashes(text), "�")
	text = dropSpecialRuns(text)
	text = collapseDashes(text)
	fields := strings.FieldsFunc(text, func(r rune) bool { return !wordRune(r) })

	var words []string
	seen := make(map[string]bool)
	skip := false
	for _, w := range fields {
		if skip {
			skip = false
			continue
		}
		if ignore[w] {
			continue
		}
		if strings.HasSuffix(w, "-") {
			skip = true
			continue
		}
		if strings.ContainsFunc(w, func(r rune) bool { return r == '-' || unicode.IsNumber(r) }) {
			continue
		}
		if ignoreAllCaps && allUpper(w) {
			continue
		}
		if seen[w] {
			continue
		}
		seen[w] = true
		words = append(words, w)
	}
	return words
}

// IgnoreList splits the ignore field the way aspell.php does: on blanks and commas.
func IgnoreList(s string) map[string]bool {
	set := make(map[string]bool)
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || asciiSpace(r) }) {
		set[w] = true
	}
	return set
}

// stripSlashes is PHP's stripslashes: a backslash is dropped and the byte after it kept, \0
// becomes a NUL byte, and a trailing backslash disappears.
func stripSlashes(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		i++
		if i == len(s) {
			break
		}
		if s[i] == '0' {
			b.WriteByte(0)
		} else {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// dropSpecialRuns removes every run of non-blank characters that contains @ / : # or ~, as the
// pattern /[\S]*[@\/\:#~][\S]*/ of aspell.php does. That pattern has no u modifier: \S is any
// byte but an ASCII blank, so only ASCII blanks end a run here too.
func dropSpecialRuns(s string) string {
	if !strings.ContainsAny(s, "@/:#~") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for len(s) > 0 {
		if asciiSpace(rune(s[0])) {
			b.WriteByte(s[0])
			s = s[1:]
			continue
		}
		end := strings.IndexFunc(s, asciiSpace)
		if end < 0 {
			end = len(s)
		}
		if !strings.ContainsAny(s[:end], "@/:#~") {
			b.WriteString(s[:end])
		}
		s = s[end:]
	}
	return b.String()
}

// collapseDashes turns every run of two dashes or more into one space (/--+/u).
func collapseDashes(s string) string {
	if !strings.Contains(s, "--") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '-' && i+1 < len(s) && s[i+1] == '-' {
			for i < len(s) && s[i] == '-' {
				i++
			}
			b.WriteByte(' ')
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// wordRune is the complement of the split pattern of aspell.php, [^\p{L}\p{Devanagari}\-\p{N}\'],
// plus the typographic apostrophe.
func wordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.Is(unicode.Devanagari, r) || unicode.IsNumber(r) ||
		r == '-' || r == '\'' || r == typoApostrophe
}

const typoApostrophe = '’'

// ForEngine gives the engine an ASCII apostrophe in place of the typographic one: neither
// aspell-fr nor the elision rules of hunspell-fr expect ’. It returns the words to check, without
// duplicates, and for each of them that changed, the word as written.
func ForEngine(words []string) (sent []string, written map[string]string) {
	written = make(map[string]string)
	seen := make(map[string]bool)
	for _, w := range words {
		n := strings.ReplaceAll(w, string(typoApostrophe), "'")
		if n != w {
			if _, ok := written[n]; !ok {
				written[n] = w
			}
		}
		if !seen[n] {
			seen[n] = true
			sent = append(sent, n)
		}
	}
	return sent, written
}

// AsWritten puts back the typographic apostrophe in what the engine reported for a word that had
// one, so that Classic finds the word in the text, and gives the suggestions the same apostrophe.
// A word written both ways in the text is reported in its first form only.
func AsWritten(bad []Misspelling, written map[string]string) []Misspelling {
	if len(written) == 0 {
		return bad
	}
	out := make([]Misspelling, 0, len(bad))
	for _, m := range bad {
		if w, ok := written[m.Word]; ok {
			sugs := make([]string, len(m.Suggestions))
			for i, s := range m.Suggestions {
				sugs[i] = strings.ReplaceAll(s, "'", string(typoApostrophe))
			}
			m = Misspelling{Word: w, Suggestions: sugs}
		}
		out = append(out, m)
	}
	return out
}

// asciiSpace is \s of PCRE without the u modifier and in the C locale.
func asciiSpace(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\v', '\f', '\r':
		return true
	}
	return false
}

func allUpper(w string) bool {
	for _, r := range w {
		if !unicode.IsUpper(r) {
			return false
		}
	}
	return true
}
