// SPDX-License-Identifier: AGPL-3.0-or-later

package tools

import (
	"strings"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
)

// The bounds of the headers that sort mail. A value past its bound is left out, never cut: a cut
// identifier would be another one. maxSortRaw and maxSortRead bound what a core hands over, as
// soapcore does when it decodes.
const (
	maxMessageID   = 250
	maxInReplyTo   = 4
	maxListID      = 255
	maxKeyword     = 40
	maxDeliveredTo = 10
	maxSortRaw     = 4096
	maxSortRead    = 50
)

// setSorts gives a header the strict forms of its message's sort headers. None is free text: no
// phrase of List-Id, no address or URI of List-Unsubscribe, no comment or parameter of
// Auto-Submitted. A single-valued header counts by its first occurrence, and a value out of its
// form is left out, with no fall back on the next one.
//
// The hygiene of clean holds for every value: a value is kept only when clean leaves it as it is.
// clean takes out what the reader does not see, and an identifier without it would be another one:
// the value is out of its form, never mended.
func (out *headerItem) setSorts(s core.SortHeaders) {
	if s.Unavailable {
		out.HeadersUnavailable = true
		return
	}
	if raw, ok := firstOf(s.MessageID); ok {
		if ids := bracketed(raw); len(ids) > 0 && msgID(ids[0]) {
			out.MessageID = ids[0]
		}
	}
	if raw, ok := firstOf(s.InReplyTo); ok {
		for _, id := range bracketed(raw) {
			if len(out.InReplyTo) == maxInReplyTo {
				break
			}
			if msgID(id) && !contains(out.InReplyTo, id, false) {
				out.InReplyTo = append(out.InReplyTo, id)
			}
		}
	}
	if raw, ok := firstOf(s.ListID); ok {
		if ids := bracketed(raw); len(ids) > 0 && listID(ids[0]) {
			out.ListID = strings.ToLower(ids[0])
		}
	}
	if raw, ok := firstOf(s.ListUnsubscribe); ok {
		for _, u := range bracketed(raw) {
			if foldedPrefix(u, "mailto:") || foldedPrefix(u, "http:") || foldedPrefix(u, "https:") {
				out.ListUnsubscribe = true
				break
			}
		}
	}
	if raw, ok := firstOf(s.AutoSubmitted); ok {
		out.AutoSubmitted = keyword(raw, false)
	}
	if raw, ok := firstOf(s.Precedence); ok {
		out.Precedence = keyword(raw, true)
	}
	for i, raw := range s.DeliveredTo {
		if i == maxSortRead || len(out.DeliveredTo) == maxDeliveredTo {
			break
		}
		if a, ok := deliveredTo(raw); ok && !contains(out.DeliveredTo, a, true) {
			out.DeliveredTo = append(out.DeliveredTo, a)
		}
	}
}

// firstOf is a header's first occurrence, within maxSortRaw bytes.
func firstOf(values []string) (string, bool) {
	if len(values) == 0 || len(values[0]) > maxSortRaw {
		return "", false
	}
	return values[0], true
}

// bracketed gives the contents of the <…> of an occurrence, in their order. One that clean would
// change keeps its place, empty: the first <…> stays the first.
func bracketed(raw string) []string {
	var out []string
	for s := raw; ; {
		open := strings.IndexByte(s, '<')
		if open < 0 {
			return out
		}
		end := strings.IndexByte(s[open:], '>')
		if end < 0 {
			return out
		}
		in := s[open+1 : open+end]
		if !unchanged(in) {
			in = ""
		}
		out = append(out, in)
		s = s[open+end+1:]
	}
}

// unchanged says whether clean leaves v as it is.
func unchanged(v string) bool { return clean(v, len(v)+1) == v }

// msgID says whether id is a msg-id without its angle brackets: visible ASCII only, an @ at least.
// A msg-id in UTF-8 is left out: an identifier that sorts compares byte by byte.
func msgID(id string) bool {
	if len(id) == 0 || len(id) > maxMessageID || !strings.Contains(id, "@") {
		return false
	}
	for i := 0; i < len(id); i++ {
		if c := id[i]; c < 0x21 || c > 0x7e || c == '<' || c == '>' {
			return false
		}
	}
	return true
}

// listID says whether id is a list-id (RFC 2919): dot-atom-text with a dot at least.
func listID(id string) bool {
	if len(id) == 0 || len(id) > maxListID || id[0] == '.' || id[len(id)-1] == '.' ||
		!strings.Contains(id, ".") || strings.Contains(id, "..") {
		return false
	}
	for i := 0; i < len(id); i++ {
		if c := id[i]; c != '.' && !atext(c) {
			return false
		}
	}
	return true
}

func atext(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.IndexByte("!#$%&'*+-/=?^_`{|}~", c) >= 0
}

// keyword is the word an occurrence starts with, in lower case: a letter or a digit, then letters,
// digits and hyphens, and underscores too for Precedence. What follows it, a blank, « ; » or
// « ( », is dropped: Zimbra's out-of-office reply carries « auto-replied (zimbra; vacation) ». A
// comment before the word is out of the form.
func keyword(raw string, underscore bool) string {
	s := strings.TrimLeft(raw, " \t")
	if i := strings.IndexAny(s, " \t;("); i >= 0 {
		s = s[:i]
	}
	if len(s) == 0 || len(s) > maxKeyword || !unchanged(s) {
		return ""
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		case i > 0 && (c == '-' || c == '_' && underscore):
		default:
			return ""
		}
	}
	return strings.ToLower(s)
}

// deliveredTo is the address of an occurrence of Delivered-To, its angle brackets taken out: one @,
// something on each side, neither a blank nor a bracket. UTF-8 stays: an address folded to ASCII
// would be another one.
func deliveredTo(raw string) (string, bool) {
	if len(raw) > maxSortRaw {
		return "", false
	}
	a := strings.Trim(raw, " \t")
	if strings.HasPrefix(a, "<") && strings.HasSuffix(a, ">") {
		a = a[1 : len(a)-1]
	}
	at := strings.IndexByte(a, '@')
	if at <= 0 || at == len(a)-1 || strings.Count(a, "@") != 1 || strings.ContainsAny(a, " \t<>") ||
		utf8.RuneCountInString(a) > maxAddress || !unchanged(a) {
		return "", false
	}
	return a, true
}

// foldedPrefix says whether s starts with prefix, in ASCII lower case, whatever the case of s.
func foldedPrefix(s, prefix string) bool {
	if len(s) < len(prefix) {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		c := s[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != prefix[i] {
			return false
		}
	}
	return true
}

func contains(list []string, v string, folded bool) bool {
	for _, x := range list {
		if x == v || folded && strings.EqualFold(x, v) {
			return true
		}
	}
	return false
}
