// SPDX-License-Identifier: AGPL-3.0-or-later

// Package sieverules reads and writes the sorting rules of the webmail as a Sieve script (RFC 5228): the rules the screen can
// represent are written in one form, and read back from it; whatever else a script holds is kept as it is, to the character.
//
// It is the front's own reader, on the standard library alone, and it judges nothing of what the script means: the core
// checks a script when it is written (SieveScript/set, RFC 9661), and runs it at delivery. Its bounds are the script's own:
// a script is cut in the commands of its top level, each as long as its text.
package sieverules

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ErrSyntax is a script that does not read as Sieve: it is kept as one block that is not touched.
var ErrSyntax = errors.New("sieverules: not a Sieve script")

// The bounds of what the reader accepts, so that no script makes it recurse or loop without end.
const (
	maxDepth    = 64
	maxCommands = 20000
)

type tokenKind int

const (
	tokEOF tokenKind = iota
	tokIdent
	tokTag
	tokNumber
	tokString
	tokPunct
)

type token struct {
	kind       tokenKind
	text       string // an identifier or a tag as written (a tag without its colon), the value of a string, a punctuation
	start, end int    // the span in the script
	line       int
}

// lexer cuts a script in tokens; the comments and the white space between are given apart (comments: the text before a token).
type lexer struct {
	src  string
	pos  int
	line int
}

func (l *lexer) skip() (comments []string, err error) {
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		switch {
		case c == '\n':
			l.line++
			l.pos++
		case c == ' ' || c == '\t' || c == '\r':
			l.pos++
		case c == '#':
			end := strings.IndexByte(l.src[l.pos:], '\n')
			if end < 0 {
				end = len(l.src) - l.pos
			}
			comments = append(comments, l.src[l.pos:l.pos+end])
			l.pos += end
		case strings.HasPrefix(l.src[l.pos:], "/*"):
			end := strings.Index(l.src[l.pos+2:], "*/")
			if end < 0 {
				return comments, fmt.Errorf("%w: a comment that does not end, line %d", ErrSyntax, l.line)
			}
			text := l.src[l.pos : l.pos+2+end+2]
			l.line += strings.Count(text, "\n")
			comments = append(comments, text)
			l.pos += len(text)
		default:
			return comments, nil
		}
	}
	return comments, nil
}

func isIdentStart(c byte) bool { return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isIdentChar(c byte) bool  { return isIdentStart(c) || c >= '0' && c <= '9' }

func (l *lexer) next() (token, []string, error) {
	comments, err := l.skip()
	if err != nil {
		return token{}, comments, err
	}
	if l.pos >= len(l.src) {
		return token{kind: tokEOF, start: l.pos, end: l.pos, line: l.line}, comments, nil
	}
	start, line, c := l.pos, l.line, l.src[l.pos]
	switch {
	case c == '"':
		var b strings.Builder
		i := l.pos + 1
		for ; ; i++ {
			if i >= len(l.src) {
				return token{}, comments, fmt.Errorf("%w: a string that does not end, line %d", ErrSyntax, line)
			}
			if l.src[i] == '"' {
				break
			}
			if l.src[i] == '\\' && i+1 < len(l.src) {
				i++
			}
			if l.src[i] == '\n' {
				l.line++
			}
			b.WriteByte(l.src[i])
		}
		l.pos = i + 1
		return token{kind: tokString, text: b.String(), start: start, end: l.pos, line: line}, comments, nil
	case isIdentStart(c):
		i := l.pos
		for i < len(l.src) && isIdentChar(l.src[i]) {
			i++
		}
		word := l.src[l.pos:i]
		// text: introduces a multi-line string, up to a line that holds a single dot (RFC 5228, 2.4.2).
		if strings.EqualFold(word, "text") && i < len(l.src) && l.src[i] == ':' {
			rest := l.src[i+1:]
			eol := strings.IndexByte(rest, '\n')
			if eol >= 0 && strings.TrimSpace(rest[:eol]) == "" || eol >= 0 && strings.HasPrefix(strings.TrimSpace(rest[:eol]), "#") {
				body := rest[eol+1:]
				end := -1
				for off := 0; off <= len(body); {
					nl := strings.IndexByte(body[off:], '\n')
					lineText := body[off:]
					if nl >= 0 {
						lineText = body[off : off+nl]
					}
					if strings.TrimRight(lineText, "\r") == "." {
						end = off
						break
					}
					if nl < 0 {
						break
					}
					off += nl + 1
				}
				if end < 0 {
					return token{}, comments, fmt.Errorf("%w: a text: string that does not end, line %d", ErrSyntax, line)
				}
				text := body[:end]
				consumed := (i - l.pos) + 1 + eol + 1 + end
				tail := body[end:]
				if nl := strings.IndexByte(tail, '\n'); nl >= 0 {
					consumed += nl + 1
				} else {
					consumed += len(tail)
				}
				l.line += strings.Count(l.src[l.pos:l.pos+consumed], "\n")
				l.pos += consumed
				return token{kind: tokString, text: dotUnstuff(text), start: start, end: l.pos, line: line}, comments, nil
			}
		}
		l.pos = i
		return token{kind: tokIdent, text: strings.ToLower(word), start: start, end: l.pos, line: line}, comments, nil
	case c == ':' && l.pos+1 < len(l.src) && isIdentStart(l.src[l.pos+1]):
		i := l.pos + 1
		for i < len(l.src) && isIdentChar(l.src[i]) {
			i++
		}
		l.pos = i
		return token{kind: tokTag, text: strings.ToLower(l.src[start+1 : i]), start: start, end: l.pos, line: line}, comments, nil
	case c >= '0' && c <= '9':
		i := l.pos
		for i < len(l.src) && l.src[i] >= '0' && l.src[i] <= '9' {
			i++
		}
		if i < len(l.src) && strings.IndexByte("KkMmGg", l.src[i]) >= 0 {
			i++
		}
		l.pos = i
		return token{kind: tokNumber, text: l.src[start:i], start: start, end: i, line: line}, comments, nil
	case strings.IndexByte("[](){},;", c) >= 0:
		l.pos++
		return token{kind: tokPunct, text: string(c), start: start, end: l.pos, line: line}, comments, nil
	}
	_, size := utf8.DecodeRuneInString(l.src[l.pos:])
	return token{}, comments, fmt.Errorf("%w: %q, line %d", ErrSyntax, l.src[l.pos:l.pos+size], line)
}

// dotUnstuff undoes the dot a text: string doubles at the start of a line.
func dotUnstuff(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, "..") {
			lines[i] = l[1:]
		}
	}
	return strings.Join(lines, "\n")
}

// Arg is an argument of a command or a test: a tag, a number, or a string or a list of them.
type Arg struct {
	Tag    string   // :name, without the colon
	Number string   // as written, 10K
	Strs   []string // a string, or the strings of a list
	List   bool     // written as a list
	kind   byte     // 't', 'n' or 's'
}

// Test is a test of a command: its name, its arguments and, for allof, anyof and not, the tests it holds.
type Test struct {
	Name  string
	Args  []Arg
	Tests []*Test
}

// Command is a command of a script: if, require, fileinto, keep...; an if holds its test and its block.
type Command struct {
	Name  string
	Args  []Arg
	Test  *Test
	Block []Command
	// Start and End are the span of the command in the script, from its name to its ; or its closing brace.
	Start, End int
	// Lead is what stands between the previous command and this one: the comments, the white space.
	Lead     string
	Comments []string
}

type parser struct {
	lx       lexer
	tok      token
	comments []string
	n        int
}

func (p *parser) advance() error {
	t, c, err := p.lx.next()
	if err != nil {
		return err
	}
	p.tok, p.comments = t, c
	return nil
}

func (p *parser) is(punct string) bool { return p.tok.kind == tokPunct && p.tok.text == punct }

func (p *parser) fail(msg string) error {
	return fmt.Errorf("%w: %s, line %d", ErrSyntax, msg, p.tok.line)
}

func (p *parser) args() ([]Arg, error) {
	var out []Arg
	for {
		switch {
		case p.tok.kind == tokTag:
			out = append(out, Arg{Tag: p.tok.text, kind: 't'})
		case p.tok.kind == tokNumber:
			out = append(out, Arg{Number: p.tok.text, kind: 'n'})
		case p.tok.kind == tokString:
			out = append(out, Arg{Strs: []string{p.tok.text}, kind: 's'})
		case p.is("["):
			a := Arg{List: true, kind: 's'}
			if err := p.advance(); err != nil {
				return nil, err
			}
			for !p.is("]") {
				if p.tok.kind != tokString {
					return nil, p.fail("a list holds strings")
				}
				a.Strs = append(a.Strs, p.tok.text)
				if err := p.advance(); err != nil {
					return nil, err
				}
				if p.is(",") {
					if err := p.advance(); err != nil {
						return nil, err
					}
				} else if !p.is("]") {
					return nil, p.fail("a list is closed by ]")
				}
			}
			out = append(out, a)
		default:
			return out, nil
		}
		if err := p.advance(); err != nil {
			return nil, err
		}
	}
}

func (p *parser) test(depth int) (*Test, error) {
	if depth > maxDepth {
		return nil, p.fail("tests nested too deep")
	}
	if p.tok.kind != tokIdent {
		return nil, p.fail("a test is expected")
	}
	t := &Test{Name: p.tok.text}
	if err := p.advance(); err != nil {
		return nil, err
	}
	var err error
	if t.Args, err = p.args(); err != nil {
		return nil, err
	}
	switch {
	case p.is("("):
		if err := p.advance(); err != nil {
			return nil, err
		}
		for {
			sub, err := p.test(depth + 1)
			if err != nil {
				return nil, err
			}
			t.Tests = append(t.Tests, sub)
			if p.is(",") {
				if err := p.advance(); err != nil {
					return nil, err
				}
				continue
			}
			break
		}
		if !p.is(")") {
			return nil, p.fail("a test list is closed by )")
		}
		if err := p.advance(); err != nil {
			return nil, err
		}
	case p.tok.kind == tokIdent && t.Name == "not":
		sub, err := p.test(depth + 1)
		if err != nil {
			return nil, err
		}
		t.Tests = append(t.Tests, sub)
	}
	return t, nil
}

func (p *parser) command(depth int) (Command, error) {
	if depth > maxDepth {
		return Command{}, p.fail("blocks nested too deep")
	}
	if p.n++; p.n > maxCommands {
		return Command{}, p.fail("too many commands")
	}
	if p.tok.kind != tokIdent {
		return Command{}, p.fail("a command is expected")
	}
	c := Command{Name: p.tok.text, Start: p.tok.start, Comments: p.comments}
	if err := p.advance(); err != nil {
		return c, err
	}
	var err error
	if c.Args, err = p.args(); err != nil {
		return c, err
	}
	if c.Name == "if" || c.Name == "elsif" {
		if c.Test, err = p.test(0); err != nil {
			return c, err
		}
	}
	switch {
	case p.is(";"):
		c.End = p.tok.end
		return c, p.advance()
	case p.is("{"):
		if err := p.advance(); err != nil {
			return c, err
		}
		for !p.is("}") {
			if p.tok.kind == tokEOF {
				return c, p.fail("a block that does not end")
			}
			sub, err := p.command(depth + 1)
			if err != nil {
				return c, err
			}
			c.Block = append(c.Block, sub)
		}
		c.End = p.tok.end
		return c, p.advance()
	}
	return c, p.fail("a command ends with ; or a block")
}

// Commands cuts a script in the commands of its top level.
func Commands(src string) ([]Command, error) {
	p := &parser{lx: lexer{src: src, line: 1}}
	if err := p.advance(); err != nil {
		return nil, err
	}
	var out []Command
	prev := 0
	for p.tok.kind != tokEOF {
		c, err := p.command(0)
		if err != nil {
			return nil, err
		}
		c.Lead = src[prev:c.Start]
		prev = c.End
		out = append(out, c)
	}
	return out, nil
}

// numberValue reads a number of Sieve with its K, M or G (RFC 5228, 2.4.1) as octets.
func numberValue(s string) (int64, bool) {
	mult := int64(1)
	if n := len(s); n > 0 {
		switch s[n-1] {
		case 'K', 'k':
			mult, s = 1<<10, s[:n-1]
		case 'M', 'm':
			mult, s = 1<<20, s[:n-1]
		case 'G', 'g':
			mult, s = 1<<30, s[:n-1]
		}
	}
	if len(s) > 12 { // a number of the core's sizes has no more than that
		return 0, false
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || v < 0 || v > (1<<62)/mult {
		return 0, false
	}
	return v * mult, true
}
