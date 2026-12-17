// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// sizeUnits are the units of a size, in bytes as Zimbra's server counts them (SizeQuery: 1 Ko is
// 1024 o). French and English, and their first letter.
var sizeUnits = map[string]float64{"": 1, "o": 1, "b": 1, "k": 1 << 10, "ko": 1 << 10, "kb": 1 << 10,
	"m": 1 << 20, "mo": 1 << 20, "mb": 1 << 20, "g": 1 << 30, "go": 1 << 30, "gb": 1 << 30}

var sizeValue = regexp.MustCompile(`^([<>]?)(\d+(?:[.,]\d+)?)\s*([a-zA-Z]*)$`)

// ReadSize reads the value of taille: (>2Mo, <500Ko, 1,5Mo) in bytes, and whether it is a maximum.
// Without a sign, it is a minimum.
func ReadSize(v string) (bytes int64, smaller, ok bool) {
	m := sizeValue.FindStringSubmatch(v)
	if m == nil {
		return 0, false, false
	}
	unit, ok := sizeUnits[strings.ToLower(m[3])]
	n, err := strconv.ParseFloat(strings.Replace(m[2], ",", ".", 1), 64)
	if !ok || err != nil {
		return 0, false, false
	}
	return int64(math.Round(n * unit)), m[1] == "<", true
}

// QueryWords cuts a query into its words, a quoted value with its spaces staying one word. Inside
// the quotes, a backslash escapes the next character, as Zimbra's syntax reads it: an escaped
// quote does not end them.
func QueryWords(q string) []string {
	var out []string
	var b strings.Builder
	quoted, escaped := false, false
	for _, r := range q {
		switch {
		case escaped:
			escaped = false
		case quoted && r == '\\':
			escaped = true
		case r == '"':
			quoted = !quoted
		case !quoted && unicode.IsSpace(r):
			if b.Len() > 0 {
				out = append(out, b.String())
				b.Reset()
			}
			continue
		}
		b.WriteRune(r)
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}

// Prefixable tells whether a typed word is a plain word the search reads as the start of a longer one
// ("agricol" finds "agricole"): only letters and digits, at least three of them, one of them a letter,
// and not one of the words of the query's own grammar. A word with punctuation (an address, a date, a
// value after a colon), a word in quotes and a word already starred are not plain. The search adds the
// star to the words that are (zimbra.translate), and the highlight of the messages reads them as
// opened (HighlightOf): one function, so that what is found is what is marked.
func Prefixable(w string) bool {
	letters, n := 0, 0
	for _, r := range w {
		switch {
		case unicode.IsLetter(r):
			letters++
		case !unicode.IsDigit(r):
			return false
		}
		n++
	}
	if n < 3 || letters == 0 {
		return false
	}
	switch strings.ToLower(w) {
	case "and", "or", "not":
		return false
	}
	// The server's index leaves out English's most common words (Lucene's stop words) and its search ignores
	// them: opened with a star they would become a constraint the mail does not meet, and "invoice for the
	// client" would lose the mail.
	return !stopWords[strings.ToLower(w)]
}

// stopWords are the words of three letters or more that the server's analyzer does not index.
var stopWords = map[string]bool{"and": true, "are": true, "but": true, "for": true, "into": true, "not": true,
	"such": true, "that": true, "the": true, "their": true, "then": true, "there": true, "these": true,
	"they": true, "this": true, "was": true, "will": true, "with": true}
