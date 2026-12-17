// SPDX-License-Identifier: AGPL-3.0-or-later

package i18n

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// JSKeys reads a script's source for the keys it hands to the interface's functions: T("key"), Tf("key %s", a),
// N(n, "one", "other") and Nf(n, "%d one", "%d other"), the strings in single or double quotes. It also says the
// line of each call whose key is not a literal (a variable, a concatenation): such a key cannot be found here, so it
// would be shown in English with nothing to say so.
//
// It is a reader of calls, not a parser of JavaScript: a call name is taken where it follows no letter, digit, dot
// or dollar sign, and what a string literal or a comment holds that looks like a call is read as one.
func JSKeys(src string) (keys []string, bad []int) {
	line := 1
	for i := 0; i < len(src); {
		c := src[i]
		if c == '\n' {
			line++
			i++
			continue
		}
		if c != 'T' && c != 'N' {
			i++
			continue
		}
		if i > 0 && isIdentRune(src, i-1) {
			i++
			continue
		}
		j := i + 1
		if j < len(src) && src[j] == 'f' {
			j++
		}
		if j >= len(src) || src[j] != '(' {
			i++
			continue
		}
		plural := c == 'N'
		args, _, ok := splitCallArgs(src, j+1)
		if !ok {
			bad = append(bad, line)
			i++
			continue
		}
		want := 1
		first := 0
		if plural {
			want, first = 2, 1
		}
		if len(args) < first+want {
			bad = append(bad, line)
			i = j + 1 // the arguments are read too: a call may hold another
			continue
		}
		okCall := true
		var got []string
		for _, a := range args[first : first+want] {
			s, lit := jsLiteral(strings.TrimSpace(a))
			if !lit {
				okCall = false
				break
			}
			got = append(got, s)
		}
		if okCall {
			keys = append(keys, got...)
		} else {
			bad = append(bad, line)
		}
		i = j + 1
	}
	return keys, bad
}

func isIdentRune(src string, at int) bool {
	r, _ := utf8.DecodeRuneInString(src[at:])
	return r == '.' || r == '$' || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// splitCallArgs cuts the arguments of a call whose "(" is just before from, at the commas that sit outside brackets
// and strings; end is the index after the closing ")".
func splitCallArgs(src string, from int) (args []string, end int, ok bool) {
	depth, start := 0, from
	for i := from; i < len(src); i++ {
		switch c := src[i]; c {
		case '"', '\'', '`':
			j := skipString(src, i)
			if j < 0 {
				return nil, 0, false
			}
			i = j
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth == 0 {
				if c != ')' {
					return nil, 0, false
				}
				return append(args, src[start:i]), i + 1, true
			}
			depth--
		case ',':
			if depth == 0 {
				args = append(args, src[start:i])
				start = i + 1
			}
		}
	}
	return nil, 0, false
}

// skipString is the index of the quote that closes the string that opens at i, or -1.
func skipString(src string, i int) int {
	q := src[i]
	for j := i + 1; j < len(src); j++ {
		switch src[j] {
		case '\\':
			j++
		case q:
			return j
		case '\n':
			if q != '`' {
				return -1
			}
		}
	}
	return -1
}

// jsLiteral is the text of a string literal in single or double quotes, and whether s is one and nothing else.
func jsLiteral(s string) (string, bool) {
	if len(s) < 2 || (s[0] != '"' && s[0] != '\'') || s[len(s)-1] != s[0] {
		return "", false
	}
	if skipString(s, 0) != len(s)-1 {
		return "", false
	}
	var b strings.Builder
	body := s[1 : len(s)-1]
	for i := 0; i < len(body); i++ {
		if body[i] != '\\' || i+1 >= len(body) {
			b.WriteByte(body[i])
			continue
		}
		i++
		switch body[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case 'u':
			if r, n, ok := hexRune(body[i+1:], 4); ok {
				b.WriteRune(r)
				i += n
			} else if strings.HasPrefix(body[i+1:], "{") {
				if k := strings.IndexByte(body[i+1:], '}'); k > 0 {
					if r, _, ok := hexRune(body[i+2:i+1+k], k-1); ok {
						b.WriteRune(r)
						i += k + 1
					}
				}
			}
		case 'x':
			if r, n, ok := hexRune(body[i+1:], 2); ok {
				b.WriteRune(r)
				i += n
			}
		default:
			b.WriteByte(body[i])
		}
	}
	return b.String(), true
}

// hexRune reads n hexadecimal digits at the start of s.
func hexRune(s string, n int) (rune, int, bool) {
	if n <= 0 || len(s) < n {
		return 0, 0, false
	}
	var r rune
	for i := 0; i < n; i++ {
		d := strings.IndexByte("0123456789abcdef", s[i]|0x20)
		if d < 0 {
			return 0, 0, false
		}
		r = r<<4 | rune(d)
	}
	return r, n, true
}

// ScriptTable is what a page hands to its scripts for the language l: the code of the language, which gives the
// scripts their rule of plurals, and the translations of the keys they use (the keys that have none are not there:
// the script shows them in English). A nil l, or English, has an empty table.
func (l *Lang) ScriptTable(keys []string) map[string]any {
	table := map[string]string{}
	if l != nil {
		for _, k := range keys {
			if s, ok := l.table[k]; ok && s != "" {
				table[k] = s
			}
		}
	}
	return map[string]any{"lang": l.Code(), "t": table}
}
