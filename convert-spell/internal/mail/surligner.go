// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Highlight finds a search's words in a text, as Classic's search highlighter (the core zimlet
// com_zimbra_srchhighlighter) marks them in the message opened from a search: whole words, a
// trailing * for the beginning of a word, the operators (de:, dans:, has:…) and what is negated
// left out. Case and accents do not count, as in Zimbra's index (NormalizeTokenFilter folds them):
// « ete » finds « Été », as the search did. Classic's \b, ASCII only, misses such words.
type Highlight struct {
	terms []term
}

// term is a word, or the words of a phrase in quotes, folded.
type term struct {
	words  [][]rune
	prefix bool // the last word may go on: « fact* » finds « facture »
}

// Each term reads the whole text: a search of a few words keeps that cheap. Beyond these bounds the
// rest is not marked: maxTerms distinct terms, maxPhraseWords words in a phrase, maxWordRunes letters
// in a word (Zimbra's index cuts its tokens at 255).
const (
	maxTerms       = 10
	maxPhraseWords = 8
	maxWordRunes   = 64
)

// HighlightOf reads a query typed in the front, in its syntax or Zimbra's.
func HighlightOf(query string) Highlight {
	var h Highlight
	seen := map[string]bool{}
	negated := false
	for _, tok := range queryTokens(query) {
		quoted := strings.HasPrefix(tok, `"`)
		low := strings.ToLower(tok)
		switch {
		case !quoted && (low == "not" || low == "-"):
			negated = true
			continue
		case !quoted && (low == "and" || low == "or"):
			continue
		}
		skip := negated
		negated = false
		if !quoted && strings.HasPrefix(tok, "-") {
			skip = true
		}
		tok = strings.Trim(tok, "()")
		if skip || (!quoted && strings.Contains(tok, ":")) {
			continue
		}
		// As Classic: ?, + and * mean nothing, but a last * opens the word. What is not a letter
		// or a digit cuts the words, as Zimbra's tokenizer does.
		t := term{prefix: !quoted && (strings.HasSuffix(tok, "*") || Prefixable(tok))}
		for _, w := range strings.FieldsFunc(string(foldRunes(tok)), func(r rune) bool { return !isWordRune(r) }) {
			t.words = append(t.words, []rune(w))
		}
		// One letter would mark the whole text.
		if len(t.words) == 0 || (len(t.words) == 1 && len(t.words[0]) < 2) || len(t.words) > maxPhraseWords ||
			slices.ContainsFunc(t.words, func(w []rune) bool { return len(w) > maxWordRunes }) {
			continue
		}
		key := fmt.Sprint(t.prefix, t.words)
		if seen[key] {
			continue
		}
		seen[key] = true
		if h.terms = append(h.terms, t); len(h.terms) == maxTerms {
			break
		}
	}
	return h
}

// queryTokens splits a query on spaces, a phrase in quotes kept whole with its quotes.
func queryTokens(q string) []string {
	var out []string
	var b strings.Builder
	inQuotes := false
	flush := func() {
		if b.Len() > 0 {
			out = append(out, b.String())
			b.Reset()
		}
	}
	for _, r := range q {
		switch {
		case r == '"':
			b.WriteRune(r)
			inQuotes = !inQuotes
		case unicode.IsSpace(r) && !inQuotes:
			flush()
		default:
			b.WriteRune(r)
		}
	}
	flush()
	return out
}

// Empty: nothing to find.
func (h Highlight) Empty() bool { return len(h.terms) == 0 }

// Find gives where the words are in text, as byte offsets: in order, without overlap.
func (h Highlight) Find(text string) [][2]int {
	if h.Empty() || text == "" {
		return nil
	}
	f := foldText(text)
	var found [][2]int
	for _, t := range h.terms {
		for p := 0; p < len(f.runes); p++ {
			if p > 0 && isWordRune(f.runes[p-1]) {
				continue
			}
			if end, ok := t.matchAt(f.runes, p); ok {
				found = append(found, [2]int{f.start[p], f.originalEnd(text, end-1)})
				p = end - 1
			}
		}
	}
	slices.SortFunc(found, func(a, b [2]int) int {
		if a[0] != b[0] {
			return a[0] - b[0]
		}
		return b[1] - a[1]
	})
	out := found[:0]
	for _, m := range found {
		if len(out) == 0 || m[0] >= out[len(out)-1][1] {
			out = append(out, m)
		}
	}
	return out
}

// matchAt says whether the term starts at p, at the start of a word, and where it ends.
func (t term) matchAt(f []rune, p int) (int, bool) {
	q := p
	for i, w := range t.words {
		if i > 0 {
			// Between the words of a phrase: anything but a letter or a digit.
			start := q
			for q < len(f) && !isWordRune(f[q]) {
				q++
			}
			if q == start {
				return 0, false
			}
		}
		if len(f)-q < len(w) || !slices.Equal(f[q:q+len(w)], w) {
			return 0, false
		}
		q += len(w)
	}
	if t.prefix {
		for q < len(f) && isWordRune(f[q]) {
			q++
		}
	} else if q < len(f) && isWordRune(f[q]) {
		return 0, false
	}
	return q, true
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// folded is a text in lower case without accents, each rune with the bytes of the original one it
// comes from: « œ » gives two runes from the same two bytes.
type folded struct {
	runes      []rune
	start, end []int
}

func foldText(text string) folded {
	var f folded
	for i, r := range text {
		size := utf8.RuneLen(r)
		if size < 0 {
			size = 1
		}
		for _, g := range foldRune(r) {
			f.runes = append(f.runes, g)
			f.start = append(f.start, i)
			f.end = append(f.end, i+size)
		}
	}
	return f
}

// originalEnd is where the folded rune k ends in the original text, the accents written apart
// that follow it included (« e » then U+0301).
func (f folded) originalEnd(text string, k int) int {
	end := f.end[k]
	for end < len(text) {
		r, size := utf8.DecodeRuneInString(text[end:])
		if !unicode.Is(unicode.Mn, r) {
			break
		}
		end += size
	}
	return end
}

func foldRunes(s string) []rune {
	var out []rune
	for _, r := range s {
		out = append(out, foldRune(r)...)
	}
	return out
}

// foldRune lowers a rune and takes its accents off; the ligatures become two letters, as
// Lucene's ASCIIFoldingFilter does. Wider than Fold (plier.go), which keeps one rune for one for
// the palette: here the positions are kept apart (folded).
func foldRune(r rune) []rune {
	switch r {
	case 'œ', 'Œ':
		return []rune("oe")
	case 'æ', 'Æ':
		return []rune("ae")
	case 'ß':
		return []rune("ss")
	case 'ø', 'Ø':
		return []rune("o")
	case 'đ', 'Đ':
		return []rune("d")
	case 'ł', 'Ł':
		return []rune("l")
	}
	if r < utf8.RuneSelf {
		return []rune{unicode.ToLower(r)}
	}
	var out []rune
	for _, d := range norm.NFD.String(string(r)) {
		if !unicode.Is(unicode.Mn, d) {
			out = append(out, unicode.ToLower(d))
		}
	}
	return out
}
