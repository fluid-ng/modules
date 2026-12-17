// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"strings"
)

// A stylesheet as a browser reads it (CSS Syntax 3, with nesting): what a mail's sheet does in any
// client, and what the reading pane's sheet does in the reader's browser, whose serializer may
// write rules a browser nests. Where this reader and a browser could part, it reads more: a rule
// read that a browser drops can only hide more, by the rule that the value which hides wins.

// sheetRule is a rule of a sheet.
type sheetRule struct {
	at      string // the at-rule's name, in lower case with its "@"; "" for a style rule
	prelude string // an at-rule's prelude
	// A style rule's selectors, nesting resolved. approx: they were widened where nesting is not
	// followed exactly, and match at least the elements the rule applies to.
	selectors []string
	approx    bool
	decls     []sheetDecl // a style rule's, or a @font-face's
	rules     []*sheetRule
}

type sheetDecl struct {
	prop, value string
	important   bool
}

// The bounds of reading a document's sheets: the tokens, the depth of blocks, the selectors that
// nesting writes. Past them, a sheet is not read in full.
const (
	maxTokens    = 1 << 18 // as many as the pane's bound on its tokenizer's work allows
	maxDepth     = 16
	maxExpansion = 64      // selectors a nested rule may stand for
	maxSelector  = 4 << 10 // bytes of a selector nesting writes
)

type tokenKind uint8

const (
	tEOF tokenKind = iota
	tSpace
	tWord     // an ident, a number, a dimension: what names and values are made of
	tFunction // a word and its "("
	tAt       // @ and a word
	tHash
	tString
	tBadString
	tURL // url( without quotes, to its ")"
	tColon
	tSemicolon
	tComma
	tOpenBrace
	tCloseBrace
	tOpenParen
	tCloseParen
	tOpenBracket
	tCloseBracket
	tCDO
	tCDC
	tDelim
)

type token struct {
	kind       tokenKind
	start, end int32
}

// sheetReader reads the sheets of one document within one budget of tokens.
type sheetReader struct {
	text     string
	toks     []token
	i        int
	left     *int // tokens that may still be read
	complete bool
	depth    int
}

// readSheet reads a sheet's text. complete is false when it was not read in full, for its size or
// its depth: what it hides is then not known.
func readSheet(text string, left *int) (rules []*sheetRule, complete bool) {
	r := &sheetReader{text: text, left: left, complete: true}
	if !r.tokenize() {
		return nil, false
	}
	for r.peek().kind != tEOF {
		switch r.peek().kind {
		case tSpace, tCDO, tCDC:
			r.next()
		case tAt:
			r.atRule(nil, false, &rules)
		default:
			r.qualified(nil, false, &rules)
		}
	}
	return rules, r.complete
}

// tokenize cuts the text into tokens, as a browser does where it matters to the rules: strings,
// comments, escapes, url(), brackets.
func (r *sheetReader) tokenize() bool {
	s := r.text
	for i := 0; i < len(s); {
		c := s[i]
		start := i
		var k tokenKind
		switch {
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				i = len(s)
			} else {
				i += end + 4
			}
			k = tSpace // a comment separates tokens, and stands for nothing
		case isCSSSpace(c):
			for i < len(s) && isCSSSpace(s[i]) {
				i++
			}
			k = tSpace
		case c == '"' || c == '\'':
			var closed bool
			i, closed = stringEnd(s, i+1, c)
			k = tString
			if !closed {
				k = tBadString
			}
		case c == '{':
			i, k = i+1, tOpenBrace
		case c == '}':
			i, k = i+1, tCloseBrace
		case c == '(':
			i, k = i+1, tOpenParen
		case c == ')':
			i, k = i+1, tCloseParen
		case c == '[':
			i, k = i+1, tOpenBracket
		case c == ']':
			i, k = i+1, tCloseBracket
		case c == ':':
			i, k = i+1, tColon
		case c == ';':
			i, k = i+1, tSemicolon
		case c == ',':
			i, k = i+1, tComma
		case strings.HasPrefix(s[i:], "<!--"):
			i, k = i+4, tCDO
		case strings.HasPrefix(s[i:], "-->"):
			i, k = i+3, tCDC
		case c == '@' && wordAt(s, i+1) > i+1:
			i, k = wordAt(s, i+1), tAt
		case c == '#' && wordAt(s, i+1) > i+1:
			i, k = wordAt(s, i+1), tHash
		case wordAt(s, i) > i:
			i, k = wordAt(s, i), tWord
			if i < len(s) && s[i] == '(' {
				i++
				k = tFunction
				if strings.EqualFold(unescape(s[start:i-1]), "url") {
					if end, ok := urlEnd(s, i); ok {
						i, k = end, tURL
					}
				}
			}
		default:
			i, k = i+1, tDelim
			for i < len(s) && s[i]&0xc0 == 0x80 {
				i++ // the rest of a character
			}
		}
		if *r.left--; *r.left < 0 {
			return false
		}
		r.toks = append(r.toks, token{k, int32(start), int32(i)})
	}
	return true
}

// stringEnd is where a string opened before i by q ends: after its closing quote, or at the end
// of the text; or at a newline it may not hold, where a bad string ends (closed false).
func stringEnd(s string, i int, q byte) (int, bool) {
	for i < len(s) {
		switch s[i] {
		case q:
			return i + 1, true
		case '\n', '\r', '\f':
			return i, false
		case '\\':
			i++
		}
		i++
	}
	return len(s), true
}

// wordAt is where a word starting at i ends: letters, digits, "-", "_", any non-ASCII character and
// escapes, of which "\{" is one. i itself if none starts there.
func wordAt(s string, i int) int {
	for i < len(s) {
		c := s[i]
		switch {
		case c == '\\':
			if i+1 >= len(s) || s[i+1] == '\n' || s[i+1] == '\r' || s[i+1] == '\f' {
				return i
			}
			i += 2
			for j := 0; j < 5 && i < len(s) && isHex(s[i-1]) && isHex(s[i]); j++ {
				i++
			}
			if i < len(s) && isCSSSpace(s[i]) && isHex(s[i-1]) {
				i++
			}
		case c == '-' || c == '_' || c >= '0' && c <= '9' || c|0x20 >= 'a' && c|0x20 <= 'z' || c >= 0x80:
			i++
		default:
			return i
		}
	}
	return i
}

// urlEnd is where a url( without quotes, opened before i, ends: after its ")". A quote starts a
// string instead, read as the argument of a function.
func urlEnd(s string, i int) (int, bool) {
	j := i
	for j < len(s) && isCSSSpace(s[j]) {
		j++
	}
	if j < len(s) && (s[j] == '"' || s[j] == '\'') {
		return 0, false
	}
	for j < len(s) {
		switch s[j] {
		case ')':
			return j + 1, true
		case '\\':
			j++
		}
		j++
	}
	return len(s), true
}

func isCSSSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' }

func (r *sheetReader) peek() token {
	if r.i < len(r.toks) {
		return r.toks[r.i]
	}
	return token{kind: tEOF}
}

func (r *sheetReader) next() token {
	t := r.peek()
	if r.i < len(r.toks) {
		r.i++
	}
	return t
}

func (r *sheetReader) textOf(t token) string { return r.text[t.start:t.end] }

// value is the text of tokens, a comment as a space.
func (r *sheetReader) value(from, to int) string {
	var b strings.Builder
	for _, t := range r.toks[from:to] {
		if t.kind == tSpace {
			b.WriteByte(' ')
			continue
		}
		b.WriteString(r.textOf(t))
	}
	return strings.TrimSpace(b.String())
}

// component goes past one component value: a token, or a block or a function with all it holds,
// to its closing bracket or the end of the text. Another bracket closes nothing in it.
func (r *sheetReader) component() {
	var open []tokenKind
	for {
		switch t := r.next(); t.kind {
		case tEOF:
			return
		case tOpenBrace:
			open = append(open, tCloseBrace)
		case tOpenParen, tFunction:
			open = append(open, tCloseParen)
		case tOpenBracket:
			open = append(open, tCloseBracket)
		default:
			if len(open) > 0 && t.kind == open[len(open)-1] {
				open = open[:len(open)-1]
			}
		}
		if len(open) == 0 {
			return
		}
	}
}

// skipBlock goes past the end of a block whose "{" was read.
func (r *sheetReader) skipBlock() {
	for k := r.peek().kind; k != tEOF; k = r.peek().kind {
		if k == tCloseBrace {
			r.next()
			return
		}
		r.component()
	}
}

// styleRule is the style rule a block lies in, if any: its selectors.
type styleRule struct {
	sels   []string
	approx bool
}

// qualified reads a style rule: its selectors, then its block. in is the style rule it is nested
// in; nested, that it lies in a block, where ";" ends what is no rule and "}" ends the block. A
// prelude a browser cannot read as selectors drops the rule.
func (r *sheetReader) qualified(in *styleRule, nested bool, rules *[]*sheetRule) {
	start := r.i
	for {
		switch t := r.peek(); t.kind {
		case tEOF:
			return // a rule without its block
		case tSemicolon, tCloseBrace:
			if nested {
				return
			}
			r.component()
		case tOpenBrace:
			prelude := r.value(start, r.i)
			bad := prelude == ""
			for _, t := range r.toks[start:r.i] {
				bad = bad || t.kind == tSemicolon || t.kind == tCloseBrace || t.kind == tBadString
			}
			r.next()
			if bad {
				r.skipBlock()
				return
			}
			rule := &sheetRule{}
			rule.selectors, rule.approx = expand(in, prelude)
			*rules = append(*rules, rule)
			r.block(&styleRule{rule.selectors, rule.approx}, rule, rules)
			return
		default:
			r.component()
		}
	}
}

// block reads a block's contents, whose "{" was read, to its "}": declarations, which apply to the
// elements of the style rule in, into own; and rules. Outside a style rule, a browser drops the
// declarations.
func (r *sheetReader) block(in *styleRule, own *sheetRule, rules *[]*sheetRule) {
	if r.depth++; r.depth > maxDepth {
		r.complete = false
		r.skipBlock()
		r.depth--
		return
	}
	defer func() { r.depth-- }()
	for {
		switch t := r.peek(); t.kind {
		case tEOF:
			return
		case tCloseBrace:
			r.next()
			return
		case tSpace, tSemicolon, tCDO, tCDC:
			r.next()
		case tAt:
			r.atRule(in, true, rules)
		default:
			if d, ok := r.declaration(); ok {
				if in != nil && own != nil {
					own.decls = append(own.decls, d)
				}
				continue
			}
			r.qualified(in, true, rules)
		}
	}
}

// declaration reads a declaration, or goes back and says there is none: what starts there is a
// rule. A value that holds a block among other tokens is no declaration.
func (r *sheetReader) declaration() (sheetDecl, bool) {
	start := r.i
	name := r.next()
	if name.kind != tWord {
		r.i = start
		return sheetDecl{}, false
	}
	for r.peek().kind == tSpace {
		r.next()
	}
	if r.next().kind != tColon {
		r.i = start
		return sheetDecl{}, false
	}
	from := r.i
	blocks, others := 0, 0
	for k := r.peek().kind; k != tEOF && k != tSemicolon && k != tCloseBrace; k = r.peek().kind {
		switch k {
		case tOpenBrace:
			blocks++
		case tSpace:
		default:
			others++
		}
		r.component()
	}
	prop := r.textOf(name)
	if blocks > 0 && (others > 0 || !strings.HasPrefix(prop, "--")) {
		r.i = start
		return sheetDecl{}, false
	}
	d := sheetDecl{prop: prop, value: r.value(from, r.i)}
	if v, ok := cutImportant(d.value); ok {
		d.value, d.important = v, true
	}
	return d, true
}

// cutImportant takes "!important" off the end of a value, as a browser reads it: spaces between,
// any case, escapes decoded.
func cutImportant(v string) (string, bool) {
	i := strings.LastIndexByte(v, '!')
	if i < 0 || !strings.EqualFold(strings.TrimSpace(unescape(v[i+1:])), "important") {
		return v, false
	}
	return strings.TrimSpace(v[:i]), true
}

// The at-rules whose block holds no rule for the mail's elements, nor declarations a browser
// applies to them: keyframes, the pages of a print, fonts' features, a property's registration.
var atBlocksSkipped = map[string]bool{
	"@keyframes": true, "@-webkit-keyframes": true, "@-moz-keyframes": true, "@-o-keyframes": true,
	"@page": true, "@property": true, "@counter-style": true, "@font-palette-values": true,
	"@position-try": true, "@view-transition": true, "@viewport": true, "@-ms-viewport": true,
	"@font-feature-values": true, "@color-profile": true,
}

// atRule reads an at-rule: a statement, or a block. in is the style rule it is nested in, whose
// elements the declarations of its block apply to; nested, that it lies in a block.
func (r *sheetReader) atRule(in *styleRule, nested bool, rules *[]*sheetRule) {
	name := strings.ToLower(unescape(r.textOf(r.next())))
	start := r.i
	for {
		switch t := r.peek(); t.kind {
		case tEOF, tSemicolon:
			*rules = append(*rules, &sheetRule{at: name, prelude: r.value(start, r.i)})
			r.next()
			return
		case tCloseBrace:
			if nested {
				*rules = append(*rules, &sheetRule{at: name, prelude: r.value(start, r.i)})
				return
			}
			r.component()
		case tOpenBrace:
			rule := &sheetRule{at: name, prelude: r.value(start, r.i)}
			*rules = append(*rules, rule)
			r.next()
			switch {
			case atBlocksSkipped[name]:
				r.skipBlock()
			case name == "@font-face":
				r.block(&styleRule{}, rule, &rule.rules)
				rule.rules = nil
			case in != nil:
				own := &sheetRule{selectors: in.sels, approx: in.approx}
				rule.rules = append(rule.rules, own)
				r.block(in, own, &rule.rules)
			default:
				r.block(nil, nil, &rule.rules)
			}
			return
		default:
			r.component()
		}
	}
}

// expand writes the selectors of a rule nested in the style rule in, as the elements they select:
// "&" is that rule's, a selector without one selects within them. "&" anywhere but at the start
// stands for the last compound of in's selectors, which selects more; so does "*" for in's
// selectors where their product with the rule's would be too many or too long. approx says the
// selectors select more than the rule's elements.
func expand(in *styleRule, prelude string) (sels []string, approx bool) {
	own := splitList(prelude)
	if in == nil {
		return own, false
	}
	parents, approx := in.sels, in.approx
	size := 0
	for _, p := range parents {
		size += len(p)
	}
	if len(parents)*len(own) > maxExpansion || size*len(own) > maxSelector {
		parents, approx = []string{"*"}, true
	}
	for _, p := range parents {
		for _, c := range own {
			switch i := strings.IndexByte(c, '&'); {
			case i < 0:
				sels = append(sels, p+" "+c)
			case i == 0 && strings.IndexByte(c[1:], '&') < 0:
				sels = append(sels, p+c[1:])
			default:
				sels = append(sels, strings.ReplaceAll(c, "&", lastCompound(p)))
				approx = true
			}
		}
	}
	return sels, approx
}

// splitList splits a list of selectors on its commas, those within brackets or strings aside.
func splitList(s string) []string {
	var out []string
	depth, quote, start := 0, byte(0), 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\':
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '(' || c == '[':
			depth++
		case c == ')' || c == ']':
			depth = max(depth-1, 0)
		case c == ',' && depth == 0:
			out = append(out, strings.TrimSpace(s[start:i]))
			start = i + 1
		}
	}
	return append(out, strings.TrimSpace(s[start:]))
}

// lastCompound is the last compound of a selector: what follows its last combinator.
func lastCompound(s string) string {
	depth, quote, start := 0, byte(0), 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\':
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '(' || c == '[':
			depth++
		case c == ')' || c == ']':
			depth = max(depth-1, 0)
		case depth == 0 && (isCSSSpace(c) || c == '>' || c == '+' || c == '~'):
			start = i + 1
		}
	}
	if c := strings.TrimSpace(s[start:]); c != "" {
		return c
	}
	return "*"
}
