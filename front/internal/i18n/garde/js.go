// SPDX-License-Identifier: AGPL-3.0-or-later

package garde

import (
	"regexp"
	"strconv"
	"strings"
)

// jsIdentCalls are the functions whose first string argument is a name, a selector or a key, not a text.
var jsIdentCalls = regexp.MustCompile(`\b(getElementById|querySelector|querySelectorAll|closest|matches|getAttribute|setAttribute|` +
	`removeAttribute|hasAttribute|addEventListener|removeEventListener|getItem|setItem|removeItem|createElement|` +
	`dispatchEvent|CustomEvent|Event|fetch|open|setRequestHeader|getResponseHeader)\s*\(\s*$|` +
	`\b(classList\.(add|remove|toggle|contains)|(params|searchParams|headers|formData|fd|sp|localStorage|sessionStorage)\.` +
	`(get|set|has|delete))\s*\(\s*$`)

// ScanJS is the French in the string literals of one JavaScript file: comments aside, and except the
// names, selectors and keys given to the calls above, the keys of an object literal and the selectors.
// It is a lexer, not a parser: strings, template literals, comments and regular expression literals.
func ScanJS(name string, src []byte) []Hit {
	var hits []Hit
	s := string(src)
	line, last := 1, byte(0) // the last significant byte, to tell a regexp from a division
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\n':
			line++
			i++
		case c == ' ' || c == '\t' || c == '\r':
			i++
		case c == '/' && i+1 < len(s) && s[i+1] == '/':
			for i < len(s) && s[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			j := strings.Index(s[i+2:], "*/")
			if j < 0 {
				j = len(s) - i - 2
			}
			line += strings.Count(s[i:i+2+j], "\n")
			i += j + 4
		case c == '/' && strings.IndexByte("(,=:[!&|?{};", last) >= 0 || c == '/' && last == 0:
			i++
			for inClass := false; i < len(s) && s[i] != '\n'; i++ {
				if s[i] == '\\' {
					i++
				} else if s[i] == '[' {
					inClass = true
				} else if s[i] == ']' {
					inClass = false
				} else if s[i] == '/' && !inClass {
					break
				}
			}
			i++
			last = 'r'
		case c == '"' || c == '\'' || c == '`':
			start, startLine := i, line
			i++
			for i < len(s) && s[i] != c {
				if s[i] == '\\' {
					i++
				}
				if i < len(s) && s[i] == '\n' {
					line++
				}
				i++
			}
			text := jsUnescape(s[start+1 : min(i, len(s))])
			i++
			if French(text) && !jsIdentifier(s, start, i, text) {
				hits = append(hits, Hit{File: name, Line: startLine, Text: text})
			}
			last = 's'
		default:
			last = c
			i++
		}
	}
	return hits
}

// jsIdentifier says whether the literal at s[start:end] is a name and not a text: a selector, the first
// argument of a call that takes a name, or a key of an object literal.
func jsIdentifier(s string, start, end int, text string) bool {
	if text != "" && strings.IndexByte(".#[", text[0]) >= 0 {
		return true
	}
	if jsIdentCalls.MatchString(s[max(0, start-40):start]) {
		return true
	}
	before := strings.TrimRight(s[:start], " \t\r\n")
	after := strings.TrimLeft(s[min(end, len(s)):], " \t\r\n")
	if strings.HasPrefix(after, ":") && (strings.HasSuffix(before, "{") || strings.HasSuffix(before, ",")) {
		return true
	}
	return strings.HasSuffix(before, "[") && strings.HasPrefix(after, "]")
}

// jsUnescape is the text of a JavaScript string: its escapes are decoded, so that "de\u00a0:" is read as
// French typography and "caf\u00e9" as an accent.
func jsUnescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case 'u', 'x':
			if r, n, ok := hexEscape(s[i:]); ok {
				b.WriteRune(r)
				i += n
				continue
			}
			b.WriteByte(s[i])
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// hexEscape reads uXXXX, u{X…} or xXX at the start of s (the backslash is gone): the rune, how many bytes
// after the first one it takes, and whether it was one.
func hexEscape(s string) (rune, int, bool) {
	if s[0] == 'u' && len(s) > 1 && s[1] == '{' {
		j := strings.IndexByte(s, '}')
		if j < 3 {
			return 0, 0, false
		}
		n, err := strconv.ParseUint(s[2:j], 16, 32)
		return rune(n), j, err == nil
	}
	digits := 4
	if s[0] == 'x' {
		digits = 2
	}
	if len(s) < 1+digits {
		return 0, 0, false
	}
	n, err := strconv.ParseUint(s[1:1+digits], 16, 32)
	return rune(n), digits, err == nil
}
