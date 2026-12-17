// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// A selector of a mail's stylesheet, as far as this package reads them: type, universal, #id,
// .class, attribute tests, :first-child and its kin, with the four combinators. A state
// pseudo-class (:hover) never holds at rest; a rule for generated content (::before) touches no
// text of the mail. Anything else is not understood: the caller then cannot say what the rule
// hides.
type selector struct {
	parts []compound
	combs []byte // combs[i] joins parts[i] and parts[i+1]: ' ', '>', '+' or '~'
	cased bool   // an id or a class in it: it may match in quirks mode only
}

type compound struct {
	tag     string   // "" or "*": any
	ids     []string // each must be the element's: #a#a holds once, and weighs twice
	classes []string
	attrs   []attrTest
	first   bool // :first-child
	last    bool // :last-child
	link    bool // :any-link
	root    bool // :root
	pseudos int  // the pseudo-classes read, each occurrence: what they weigh
	never   bool // a state pseudo-class, or generated content
}

type attrTest struct {
	name, op, value string
	fold            bool // the i flag
	sensitive       bool // the s flag
}

// caseless are the attributes whose values a selector matches in any ASCII case in an HTML
// document, as HTML lists them ("Case-sensitivity of selectors"), unless the s flag says
// otherwise.
var caseless = map[string]bool{
	"accept": true, "accept-charset": true, "align": true, "alink": true, "axis": true, "bgcolor": true,
	"charset": true, "checked": true, "clear": true, "codetype": true, "color": true, "compact": true,
	"declare": true, "defer": true, "dir": true, "direction": true, "disabled": true, "enctype": true,
	"face": true, "frame": true, "hreflang": true, "http-equiv": true, "lang": true, "language": true,
	"link": true, "media": true, "method": true, "multiple": true, "nohref": true, "noresize": true,
	"noshade": true, "nowrap": true, "readonly": true, "rel": true, "rev": true, "rules": true,
	"scope": true, "scrolling": true, "selected": true, "shape": true, "target": true, "text": true,
	"type": true, "valign": true, "valuetype": true, "vlink": true,
}

// maxParts bounds a selector: a longer one is not understood.
const maxParts = 12

// parseSelector reads one selector of a comma list.
func parseSelector(s string) (selector, bool) {
	return parse(&selParser{s: strings.TrimSpace(s)})
}

// parseWider reads a selector that parseSelector does not, for the elements it may touch: it
// leaves out of each compound the pseudo-classes this package does not read, with their
// arguments: functional (:not(), :nth-child(), :has()), dynamic (:hover), or not known: of these,
// some may hold at rest (:visited, :checked, :focus by autofocus).
// Each only narrows what its compound touches, so the selector read touches every element the one
// written may touch, and more (TestWiderSuperset). Its combinators and pseudo-elements stay as
// written: one not read leaves ok false.
func parseWider(s string) (selector, bool) {
	return parse(&selParser{s: strings.TrimSpace(s), wide: true})
}

func parse(p *selParser) (selector, bool) {
	var sel selector
	for {
		c, ok := p.compound()
		if !ok {
			return selector{}, false
		}
		sel.parts = append(sel.parts, c)
		sel.cased = sel.cased || len(c.ids) > 0 || len(c.classes) > 0
		if len(sel.parts) > maxParts {
			return selector{}, false
		}
		space := p.spaces()
		if p.done() {
			return sel, true
		}
		switch b := p.s[p.i]; b {
		case '>', '+', '~':
			p.i++
			p.spaces()
			sel.combs = append(sel.combs, b)
		default:
			if !space {
				return selector{}, false
			}
			sel.combs = append(sel.combs, ' ')
		}
	}
}

type selParser struct {
	s    string
	i    int
	wide bool // parseWider: the pseudo-classes not read are left out
}

func (p *selParser) done() bool { return p.i >= len(p.s) }

func (p *selParser) spaces() bool {
	start := p.i
	for !p.done() && strings.IndexByte(" \t\n\r\f", p.s[p.i]) >= 0 {
		p.i++
	}
	return p.i > start
}

// ident reads a name, escapes decoded as a browser decodes them: .\64 isp is .disp.
func (p *selParser) ident() string {
	var b strings.Builder
	for !p.done() {
		if p.s[p.i] == '\\' {
			j := p.i + 1
			for j < len(p.s) && j-p.i <= 6 && isHex(p.s[j]) {
				j++
			}
			switch {
			case j > p.i+1:
				b.WriteString(unescape(p.s[p.i:j]))
				if j < len(p.s) && strings.IndexByte(" \t\n\r\f", p.s[j]) >= 0 {
					j++
				}
				p.i = j
			case j < len(p.s):
				r, size := utf8.DecodeRuneInString(p.s[j:])
				b.WriteRune(r)
				p.i = j + size
			default:
				p.i = j
			}
			continue
		}
		r, size := utf8.DecodeRuneInString(p.s[p.i:])
		if !(r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) || r >= 0x80) {
			break
		}
		b.WriteRune(r)
		p.i += size
	}
	return b.String()
}

func (p *selParser) compound() (compound, bool) {
	var c compound
	left := false // a pseudo-class left out: the compound may touch any element
	if !p.done() && p.s[p.i] == '*' {
		p.i++
		c.tag = "*"
	} else if t := p.ident(); t != "" {
		c.tag = strings.ToLower(t)
	}
	for !p.done() {
		switch p.s[p.i] {
		case '#':
			p.i++
			id := p.ident()
			if id == "" {
				return c, false
			}
			c.ids = append(c.ids, id)
		case '.':
			p.i++
			name := p.ident()
			if name == "" {
				return c, false
			}
			c.classes = append(c.classes, name)
		case '[':
			a, ok := p.attr()
			if !ok {
				return c, false
			}
			c.attrs = append(c.attrs, a)
		case ':':
			p.i++
			element := !p.done() && p.s[p.i] == ':'
			if element {
				p.i++
			}
			name := strings.ToLower(p.ident())
			if !p.done() && p.s[p.i] == '(' {
				// :not(), :nth-child(): not understood
				if !p.wide || element || !p.skipArgs() {
					return c, false
				}
				left = true
				continue
			}
			switch name {
			case "hover", "active", "target":
				// They hold only after a gesture of the reader: at rest, never; read wider, they may.
				left = left || p.wide
				c.never = c.never || !p.wide
			case "before", "after", "selection", "placeholder", "marker", "backdrop", "-moz-selection":
				c.never = true
			case "first-child":
				c.first = true
				c.pseudos++
			case "last-child":
				c.last = true
				c.pseudos++
			case "only-child":
				c.first, c.last = true, true
				c.pseudos++
			case "any-link":
				c.link = true
				c.pseudos++
			case "root":
				c.root = true
				c.pseudos++
			case "first-line", "first-letter":
				return c, false // a pseudo-element, whatever the colons
			default:
				// Not understood, or that may hold at rest by what this package does not follow:
				// :link and :visited by the reader's history, :checked by the mail's own controls,
				// :focus and its kin by autofocus, :empty, vendor pseudo-classes. A pseudo-element
				// is not left out.
				if !p.wide || element || name == "" {
					return c, false
				}
				left = true
			}
		case ' ', '\t', '\n', '\r', '\f', '>', '+', '~':
			return c, c.tag != "" || len(c.ids) > 0 || len(c.classes) > 0 || len(c.attrs) > 0 || c.pseudos > 0 || c.never || left
		default:
			return c, false
		}
	}
	return c, c.tag != "" || len(c.ids) > 0 || len(c.classes) > 0 || len(c.attrs) > 0 || c.pseudos > 0 || c.never || left
}

// skipArgs passes over the arguments of a pseudo-class, from its "(" to the ")" that closes it,
// over the strings and the escapes they hold. ok is false when it does not close, nor a string in
// them.
func (p *selParser) skipArgs() bool {
	depth := 0
	for ; !p.done(); p.i++ {
		switch b := p.s[p.i]; b {
		case '\\':
			p.i++
		case '"', '\'':
			for p.i++; !p.done() && p.s[p.i] != b; p.i++ {
				if p.s[p.i] == '\\' {
					p.i++
				}
			}
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				p.i++
				return true
			}
		}
	}
	return false
}

func (p *selParser) attr() (attrTest, bool) {
	p.i++ // [
	p.spaces()
	a := attrTest{name: strings.ToLower(p.ident())}
	if a.name == "" {
		return a, false
	}
	p.spaces()
	if p.done() {
		return a, false
	}
	if p.s[p.i] == ']' {
		p.i++
		return a, true
	}
	for _, op := range []string{"~=", "|=", "^=", "$=", "*=", "="} {
		if strings.HasPrefix(p.s[p.i:], op) {
			a.op = op
			p.i += len(op)
			break
		}
	}
	if a.op == "" {
		return a, false
	}
	p.spaces()
	if p.done() {
		return a, false
	}
	if q := p.s[p.i]; q == '"' || q == '\'' {
		end := strings.IndexByte(p.s[p.i+1:], q)
		if end < 0 || strings.ContainsRune(p.s[p.i+1:p.i+1+end], '\\') {
			return a, false
		}
		a.value = p.s[p.i+1 : p.i+1+end]
		p.i += end + 2
	} else if a.value = p.ident(); a.value == "" {
		return a, false
	}
	p.spaces()
	if !p.done() {
		switch p.s[p.i] {
		case 'i', 'I':
			a.fold = true
			p.i++
			p.spaces()
		case 's', 'S':
			a.sensitive = true
			p.i++
			p.spaces()
		}
	}
	if p.done() || p.s[p.i] != ']' {
		return a, false
	}
	p.i++
	return a, true
}

// key is where a selector is filed: its last compound's id, else a class, else its type, else *.
func (s selector) key() string {
	c := s.parts[len(s.parts)-1]
	switch {
	case len(c.ids) > 0:
		return "#" + c.ids[0]
	case len(c.classes) > 0:
		return "." + c.classes[0]
	case c.tag != "" && c.tag != "*":
		return c.tag
	}
	return "*"
}

// specificity is the weight of a selector in the cascade: ids, then classes, attribute tests and
// pseudo-classes, then types, one above the other, each counted as often as it is written. A style
// attribute weighs more than any.
func (s selector) specificity() uint32 {
	var ids, classes, types uint32
	for _, c := range s.parts {
		ids += uint32(len(c.ids))
		classes += uint32(len(c.classes) + len(c.attrs) + c.pseudos)
		if c.tag != "" && c.tag != "*" {
			types++
		}
	}
	return min(ids, 255)<<16 | min(classes, 255)<<8 | min(types, 255)
}

// inlineWeight is the weight of a style attribute, above any selector's; importantWeight, of an
// important declaration, above any not important.
const (
	inlineWeight    = 1 << 24
	importantWeight = 1 << 25
)

// matcher matches selectors against one document, within a budget of steps shared by every
// match: a selector of many descendant combinators against a deep tree costs much, and a mail
// must not be able to hold a CPU with its stylesheet.
type matcher struct {
	left *int
	over bool
	memo map[memoKey]bool
}

type memoKey struct {
	sel   *selector
	part  int
	node  *html.Node
	exact bool
}

// matches says whether the selector may match the element, and whether it surely does. A mail
// without doctype is shown in quirks mode, where ids and classes match in any ASCII case; one with
// a doctype, in standards mode, where they match as written. A selector that matches only in
// quirks mode may match: its declarations apply under that condition.
func (m *matcher) matches(s *selector, n *html.Node) (may, sure bool) {
	if m.over {
		return false, false
	}
	if !m.at(s, len(s.parts)-1, n, false) {
		return false, false
	}
	// Without an id or a class, the case of none of its tests depends on the mode.
	return true, !s.cased || m.at(s, len(s.parts)-1, n, true)
}

func (m *matcher) at(s *selector, i int, n *html.Node, exact bool) bool {
	// Every step counts, a remembered one too: the loops of the combinators go over remembered
	// answers, and a sheet of many rules makes them many.
	if *m.left--; *m.left <= 0 {
		m.over = true
		return false
	}
	k := memoKey{s, i, n, exact}
	if v, ok := m.memo[k]; ok {
		return v
	}
	v := s.parts[i].matches(n, exact)
	if v && i > 0 {
		v = false
		switch s.combs[i-1] {
		case '>':
			if p := parentElement(n); p != nil {
				v = m.at(s, i-1, p, exact)
			}
		case ' ':
			for p := parentElement(n); p != nil && !v && !m.over; p = parentElement(p) {
				v = m.at(s, i-1, p, exact)
			}
		case '+':
			if p := previousElement(n); p != nil {
				v = m.at(s, i-1, p, exact)
			}
		case '~':
			for p := previousElement(n); p != nil && !v && !m.over; p = previousElement(p) {
				v = m.at(s, i-1, p, exact)
			}
		}
	}
	m.memo[k] = v
	return v
}

// matches says whether the compound matches the element: ids and classes as written when exact,
// in any ASCII case otherwise (quirks mode). HTML splits class on ASCII white space only.
func (c compound) matches(n *html.Node, exact bool) bool {
	if c.never || n.Type != html.ElementNode {
		return false
	}
	if c.tag != "" && c.tag != "*" && c.tag != n.Data {
		return false
	}
	same := asciiFold
	if exact {
		same = func(a, b string) bool { return a == b }
	}
	for _, id := range c.ids {
		if !same(attr(n, "id"), id) {
			return false
		}
	}
	if len(c.classes) > 0 {
		have := strings.FieldsFunc(attr(n, "class"), htmlSpace)
		for _, want := range c.classes {
			if !slices.ContainsFunc(have, func(h string) bool { return same(h, want) }) {
				return false
			}
		}
	}
	if c.root && parentElement(n) != nil {
		return false
	}
	for _, a := range c.attrs {
		if !a.matches(n) {
			return false
		}
	}
	if c.first && previousElement(n) != nil || c.last && nextElement(n) != nil {
		return false
	}
	if c.link && (n.Data != "a" && n.Data != "area" || !hasAttr(n, "href")) {
		return false
	}
	return true
}

func (a attrTest) matches(n *html.Node) bool {
	if !hasAttr(n, a.name) {
		return false
	}
	v, want := attr(n, a.name), a.value
	if a.fold || !a.sensitive && caseless[a.name] {
		v, want = asciiLower(v), asciiLower(want)
	}
	switch a.op {
	case "":
		return true
	case "=":
		return v == want
	case "~=":
		return contains(strings.FieldsFunc(v, htmlSpace), want)
	case "|=":
		return v == want || strings.HasPrefix(v, want+"-")
	case "^=":
		return want != "" && strings.HasPrefix(v, want)
	case "$=":
		return want != "" && strings.HasSuffix(v, want)
	case "*=":
		return want != "" && strings.Contains(v, want)
	}
	return false
}

// asciiLower lowers A to Z only, as HTML's ASCII case-insensitive comparisons do.
func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}

// asciiFold compares two strings in any ASCII case.
func asciiFold(a, b string) bool { return asciiLower(a) == asciiLower(b) }

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == key {
			return true
		}
	}
	return false
}

func parentElement(n *html.Node) *html.Node {
	if p := n.Parent; p != nil && p.Type == html.ElementNode {
		return p
	}
	return nil
}

func previousElement(n *html.Node) *html.Node {
	for p := n.PrevSibling; p != nil; p = p.PrevSibling {
		if p.Type == html.ElementNode {
			return p
		}
	}
	return nil
}

func nextElement(n *html.Node) *html.Node {
	for p := n.NextSibling; p != nil; p = p.NextSibling {
		if p.Type == html.ElementNode {
			return p
		}
	}
	return nil
}
