// SPDX-License-Identifier: AGPL-3.0-or-later

// Package blocks checks what a module gives the webmail to show. A module describes its interface in
// blocks, and the front draws them with its own templates: a module never sends HTML nor script, and
// the page's policy does not change for it. Nothing here draws. Parse takes the JSON a module
// answered and gives back its blocks, or refuses the whole answer; a refusal says where, never what.
//
// What the renderer still owes: every text drawn as text, and the restricted Markdown of a text or a
// chat message through the front's templates, an address never turned into a link; a link to a
// message or a thread opened only once the user's session opens its identifier; a button or a form
// sent to the module's path under /m/<module>, with the front's CSRF token.
package blocks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"

	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
)

// The bounds of an answer.
const (
	MaxInput    = 256 << 10 // bytes of the JSON
	MaxBlocks   = 200       // blocks, at every depth
	MaxDepth    = 4         // lists within lists
	MaxItems    = 50        // items of a list, rows of a table
	MaxColumns  = 8         // columns of a table
	MaxFields   = 20        // fields of a form
	MaxOptions  = 50        // choices of a select
	MaxLabel    = 200       // characters of a title, a label, a badge, a cell, a field's value
	MaxMarkdown = 4000      // characters of a text or a chat message
	MaxPath     = 256       // bytes of a path under /m/<module>
	maxNodes    = 1000      // nodes of one Markdown text
	maxNesting  = 12        // depth of one Markdown text: quotes and lists within each other
	maxLanguage = 32        // bytes of a code block's language
)

// The types of blocks.
const (
	Heading  = "heading"  // a title, in plain text
	Text     = "text"     // restricted Markdown
	List     = "list"     // items, each a text, a link, a badge or a list
	Link     = "link"     // to a message or a thread of the webmail
	Badge    = "badge"    // a short label, with a tone
	Button   = "button"   // posts to the module's path
	Form     = "form"     // fields, posted to the module's path
	Table    = "table"    // columns and rows of plain text
	Proposal = "proposal" // a proposal the module made at the gateway, for the user to confirm
	Chat     = "chat"     // a message of a conversation, in restricted Markdown, from the user or the assistant
)

var (
	tones      = []string{"neutral", "info", "success", "warning", "danger"}
	fieldKinds = []string{"text", "textarea", "checkbox", "select"}
	roles      = []string{"user", "assistant"}
	listed     = []string{Text, Link, Badge, List} // what a list holds
	targets    = []opaque.Kind{opaque.Message, opaque.Thread}
)

// Block is one block, with the fields of its type.
type Block struct {
	Type    string     `json:"type"`
	Text    string     `json:"text,omitempty"`    // heading, badge, proposal: plain text; text, chat: Markdown
	Label   string     `json:"label,omitempty"`   // link, button
	Target  string     `json:"target,omitempty"`  // link: the identifier of a message (msg_) or a thread (thr_)
	Tone    string     `json:"tone,omitempty"`    // badge
	Path    string     `json:"path,omitempty"`    // button, form
	Items   []Block    `json:"items,omitempty"`   // list
	Columns []string   `json:"columns,omitempty"` // table
	Rows    [][]string `json:"rows,omitempty"`    // table
	Fields  []Field    `json:"fields,omitempty"`  // form
	Submit  string     `json:"submit,omitempty"`  // form: its button's label
	ID      string     `json:"id,omitempty"`      // proposal
	Role    string     `json:"role,omitempty"`    // chat
}

// Field is one field of a form.
type Field struct {
	Name     string   `json:"name"`
	Label    string   `json:"label"`
	Kind     string   `json:"kind"`
	Value    string   `json:"value,omitempty"`
	Required bool     `json:"required,omitempty"`
	Options  []Option `json:"options,omitempty"` // select
}

// Option is one choice of a select.
type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type shape struct{ required, optional []string }

// shapes are the names each type takes besides "type".
var shapes = map[string]shape{
	Heading:  {[]string{"text"}, nil},
	Text:     {[]string{"text"}, nil},
	List:     {[]string{"items"}, nil},
	Link:     {[]string{"target", "label"}, nil},
	Badge:    {[]string{"text"}, []string{"tone"}},
	Button:   {[]string{"label", "path"}, nil},
	Form:     {[]string{"path", "fields", "submit"}, nil},
	Table:    {[]string{"columns", "rows"}, nil},
	Proposal: {[]string{"id", "text"}, nil},
	Chat:     {[]string{"role", "text"}, nil},
}

var (
	fieldShape  = shape{[]string{"name", "label", "kind"}, []string{"value", "required", "options"}}
	optionShape = shape{[]string{"value", "label"}, nil}
)

// ErrRefused is every refusal.
var ErrRefused = errors.New("blocks: refused")

func refused(at, format string, args ...any) error {
	return fmt.Errorf("%w: %s: %s", ErrRefused, at, fmt.Sprintf(format, args...))
}

// Parse reads a module's answer: a JSON array of blocks.
func Parse(b []byte) ([]Block, error) {
	if len(b) > MaxInput {
		return nil, refused("answer", "past %d bytes", MaxInput)
	}
	if !utf8.Valid(b) {
		return nil, refused("answer", "not UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	var raw []json.RawMessage
	if err := dec.Decode(&raw); err != nil || raw == nil {
		return nil, refused("answer", "an array of blocks")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, refused("answer", "data after the array")
	}
	var p parser
	return p.blocks("blocks", raw, 1, nil)
}

type parser struct{ count int }

// blocks reads the blocks of an array, at that depth; of those types only, when some are named.
func (p *parser) blocks(at string, raw []json.RawMessage, depth int, only []string) ([]Block, error) {
	out := make([]Block, 0, len(raw))
	for i, r := range raw {
		b, err := p.block(fmt.Sprintf("%s[%d]", at, i), r, depth, only)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

func (p *parser) block(at string, raw json.RawMessage, depth int, only []string) (Block, error) {
	if p.count++; p.count > MaxBlocks {
		return Block{}, refused(at, "past %d blocks", MaxBlocks)
	}
	o, err := object(at, raw)
	if err != nil {
		return Block{}, err
	}
	var b Block
	if b.Type, err = str(at+".type", o["type"]); err != nil {
		return Block{}, err
	}
	s, known := shapes[b.Type]
	switch {
	case !known:
		return Block{}, refused(at+".type", "unknown")
	case only != nil && !slices.Contains(only, b.Type):
		return Block{}, refused(at+".type", "a list holds %s only", strings.Join(only, ", "))
	}
	delete(o, "type")
	if err := names(at, o, s); err != nil {
		return Block{}, err
	}
	switch b.Type {
	case Heading:
		b.Text, err = plain(at+".text", o["text"], MaxLabel)
	case Text:
		b.Text, err = markdown(at+".text", o["text"])
	case Chat:
		if b.Role, err = oneOf(at+".role", o["role"], roles); err == nil {
			b.Text, err = markdown(at+".text", o["text"])
		}
	case List:
		b.Items, err = p.list(at+".items", o["items"], depth)
	case Link:
		if b.Target, err = target(at+".target", o["target"]); err == nil {
			b.Label, err = plain(at+".label", o["label"], MaxLabel)
		}
	case Badge:
		b.Text, err = plain(at+".text", o["text"], MaxLabel)
		if raw, ok := o["tone"]; ok && err == nil {
			b.Tone, err = oneOf(at+".tone", raw, tones)
		}
	case Button:
		if b.Label, err = plain(at+".label", o["label"], MaxLabel); err == nil {
			b.Path, err = modulePath(at+".path", o["path"])
		}
	case Form:
		err = b.form(at, o)
	case Table:
		err = b.table(at, o)
	case Proposal:
		if b.ID, err = proposalID(at+".id", o["id"]); err == nil {
			b.Text, err = plain(at+".text", o["text"], MaxLabel)
		}
	}
	return b, err
}

func (p *parser) list(at string, raw json.RawMessage, depth int) ([]Block, error) {
	if depth > MaxDepth {
		return nil, refused(at, "lists within lists, %d deep at most", MaxDepth)
	}
	items, err := array(at, raw, MaxItems)
	if err != nil {
		return nil, err
	}
	return p.blocks(at, items, depth+1, listed)
}

func (b *Block) form(at string, o map[string]json.RawMessage) error {
	var err error
	if b.Path, err = modulePath(at+".path", o["path"]); err != nil {
		return err
	}
	if b.Submit, err = plain(at+".submit", o["submit"], MaxLabel); err != nil {
		return err
	}
	fields, err := array(at+".fields", o["fields"], MaxFields)
	if err != nil {
		return err
	}
	for i, raw := range fields {
		f, err := field(fmt.Sprintf("%s.fields[%d]", at, i), raw)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(b.Fields, func(g Field) bool { return g.Name == f.Name }) {
			return refused(fmt.Sprintf("%s.fields[%d].name", at, i), "given twice")
		}
		b.Fields = append(b.Fields, f)
	}
	return nil
}

func field(at string, raw json.RawMessage) (Field, error) {
	o, err := object(at, raw)
	if err != nil {
		return Field{}, err
	}
	if err := names(at, o, fieldShape); err != nil {
		return Field{}, err
	}
	var f Field
	if f.Name, err = str(at+".name", o["name"]); err != nil {
		return Field{}, err
	}
	if !fieldName(f.Name) {
		return Field{}, refused(at+".name", "lower-case letters, digits and _, a letter first, 64 at most")
	}
	if f.Label, err = plain(at+".label", o["label"], MaxLabel); err != nil {
		return Field{}, err
	}
	if f.Kind, err = oneOf(at+".kind", o["kind"], fieldKinds); err != nil {
		return Field{}, err
	}
	if raw, ok := o["value"]; ok {
		if f.Value, err = str(at+".value", raw); err != nil {
			return Field{}, err
		}
		if f.Value != "" && !clean(f.Value, MaxLabel, f.Kind == "textarea") {
			return Field{}, refused(at+".value", "text of %d characters at most, without control", MaxLabel)
		}
	}
	if raw, ok := o["required"]; ok {
		if err := json.Unmarshal(raw, &f.Required); err != nil || string(raw) == "null" {
			return Field{}, refused(at+".required", "true or false")
		}
	}
	raw, ok := o["options"]
	if ok != (f.Kind == "select") {
		return Field{}, refused(at+".options", "given for a select, and only then")
	}
	if !ok {
		return f, nil
	}
	options, err := array(at+".options", raw, MaxOptions)
	if err != nil {
		return Field{}, err
	}
	for i, raw := range options {
		in := fmt.Sprintf("%s.options[%d]", at, i)
		o, err := object(in, raw)
		if err != nil {
			return Field{}, err
		}
		if err := names(in, o, optionShape); err != nil {
			return Field{}, err
		}
		var c Option
		if c.Value, err = plain(in+".value", o["value"], MaxLabel); err != nil {
			return Field{}, err
		}
		if c.Label, err = plain(in+".label", o["label"], MaxLabel); err != nil {
			return Field{}, err
		}
		if slices.ContainsFunc(f.Options, func(d Option) bool { return d.Value == c.Value }) {
			return Field{}, refused(in+".value", "given twice")
		}
		f.Options = append(f.Options, c)
	}
	return f, nil
}

func (b *Block) table(at string, o map[string]json.RawMessage) error {
	columns, err := array(at+".columns", o["columns"], MaxColumns)
	if err != nil {
		return err
	}
	for i, raw := range columns {
		c, err := plain(fmt.Sprintf("%s.columns[%d]", at, i), raw, MaxLabel)
		if err != nil {
			return err
		}
		b.Columns = append(b.Columns, c)
	}
	rows, err := array(at+".rows", o["rows"], MaxItems)
	if err != nil {
		return err
	}
	for i, raw := range rows {
		in := fmt.Sprintf("%s.rows[%d]", at, i)
		cells, err := array(in, raw, MaxColumns)
		if err != nil {
			return err
		}
		if len(cells) != len(b.Columns) {
			return refused(in, "as many cells as columns")
		}
		row := make([]string, 0, len(cells))
		for j, raw := range cells {
			c, err := cell(fmt.Sprintf("%s[%d]", in, j), raw)
			if err != nil {
				return err
			}
			row = append(row, c)
		}
		b.Rows = append(b.Rows, row)
	}
	return nil
}

// cell is a table's cell: plain text, empty allowed.
func cell(at string, raw json.RawMessage) (string, error) {
	s, err := str(at, raw)
	if err == nil && s != "" && !clean(s, MaxLabel, false) {
		err = refused(at, "plain text of %d characters at most, without control", MaxLabel)
	}
	return s, err
}

// object reads a JSON object whose names are each given once.
func object(at string, raw json.RawMessage) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, refused(at, "an object")
	}
	o := map[string]json.RawMessage{}
	for dec.More() {
		t, err := dec.Token()
		name, ok := t.(string)
		if err != nil || !ok {
			return nil, refused(at, "an object")
		}
		if _, twice := o[name]; twice {
			return nil, refused(at, "a name given twice")
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, refused(at, "an object")
		}
		o[name] = v
	}
	return o, nil
}

// names checks that an object has the names of its shape, the required ones all, and no other.
func names(at string, o map[string]json.RawMessage, s shape) error {
	for name := range o {
		if !slices.Contains(s.required, name) && !slices.Contains(s.optional, name) {
			return refused(at, "a name its type does not take")
		}
	}
	for _, name := range s.required {
		if _, ok := o[name]; !ok {
			return refused(at, "%s missing", name)
		}
	}
	return nil
}

// array reads a JSON array of one to most values.
func array(at string, raw json.RawMessage, most int) ([]json.RawMessage, error) {
	var a []json.RawMessage
	if err := json.Unmarshal(raw, &a); err != nil || len(a) == 0 || len(a) > most {
		return nil, refused(at, "an array of 1 to %d values", most)
	}
	return a, nil
}

// str reads a JSON string; null is not one.
func str(at string, raw json.RawMessage) (string, error) {
	var s string
	if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &s) != nil {
		return "", refused(at, "a string")
	}
	return s, nil
}

func oneOf(at string, raw json.RawMessage, values []string) (string, error) {
	s, err := str(at, raw)
	if err == nil && !slices.Contains(values, s) {
		err = refused(at, "one of %s", strings.Join(values, ", "))
	}
	return s, err
}

// plain reads plain text: one line, not blank, without control.
func plain(at string, raw json.RawMessage, most int) (string, error) {
	s, err := str(at, raw)
	if err == nil && !clean(s, most, false) {
		err = refused(at, "plain text of 1 to %d characters, without control", most)
	}
	return s, err
}

// UserText says whether s is text a module may give its user to read, as a block holds it: not blank,
// of most characters at most, line feeds and tabs allowed, without another control nor a bidi
// control. The gateway judges a proposal's text by it.
func UserText(s string, most int) bool { return clean(s, most, true) }

// clean says whether s is not blank, of most characters at most, without a control or a bidi
// control; with lines, line feeds and tabs are allowed.
func clean(s string, most int, lines bool) bool {
	if strings.TrimSpace(s) == "" || utf8.RuneCountInString(s) > most {
		return false
	}
	for _, r := range s {
		switch {
		case lines && (r == '\n' || r == '\t'):
		case unicode.IsControl(r), unicode.Is(unicode.Bidi_Control, r):
			return false
		}
	}
	return true
}

// target reads the target of a link: the identifier of a message or a thread, by its form. Whether
// it opens is the user's session's to say, when the link is drawn.
func target(at string, raw json.RawMessage) (string, error) {
	s, err := str(at, raw)
	if err == nil && !element(s) {
		err = refused(at, "the identifier of a message or a thread")
	}
	return s, err
}

func element(s string) bool {
	for _, k := range targets {
		if enc, ok := strings.CutPrefix(s, string(k)+"_"); ok {
			return enc != "" && len(s) <= opaque.MaxLen(k) && urlAlphabet(enc)
		}
	}
	return false
}

func urlAlphabet(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !('A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// proposalID reads the identifier the gateway gave a proposal: base64url, 16 to 64 characters.
func proposalID(at string, raw json.RawMessage) (string, error) {
	s, err := str(at, raw)
	if err == nil && (len(s) < 16 || len(s) > 64 || !urlAlphabet(s)) {
		err = refused(at, "a proposal's identifier")
	}
	return s, err
}

// modulePath reads a path of the module: absolute and clean, without query, fragment or escape. The
// front prefixes it with /m/<module>.
func modulePath(at string, raw json.RawMessage) (string, error) {
	p, err := str(at, raw)
	if err != nil {
		return "", err
	}
	ok := p != "" && len(p) <= MaxPath && p[0] == '/' && p != "/" && path.Clean(p) == p &&
		!strings.ContainsAny(p, "?#%\\")
	for i := 0; ok && i < len(p); i++ {
		ok = p[i] > ' ' && p[i] < 0x7f
	}
	if !ok {
		return "", refused(at, "a clean absolute path, without query or escape")
	}
	return p, nil
}

func fieldName(s string) bool {
	if s == "" || len(s) > 64 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !('a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// md parses the restricted Markdown, CommonMark and strikethrough. Without the linkify extension, an
// address in a text stays text.
var md = goldmark.New(goldmark.WithExtensions(extension.Strikethrough)).Parser()

// markdown reads a restricted Markdown text: paragraphs, emphasis, code, lists, quotes, breaks, and
// links to a message or a thread of the webmail. No HTML, no image, no heading (the heading block is
// there for it), no address made a link, no link elsewhere, and no link title.
func markdown(at string, raw json.RawMessage) (string, error) {
	s, err := str(at, raw)
	if err != nil {
		return "", err
	}
	if !clean(s, MaxMarkdown, true) {
		return "", refused(at, "text of 1 to %d characters, without control", MaxMarkdown)
	}
	src := []byte(s)
	nodes := 0
	var why string
	var walk func(n ast.Node, depth int) bool
	walk = func(n ast.Node, depth int) bool {
		if nodes++; nodes > maxNodes || depth > maxNesting {
			why = "too many parts, or too deep"
			return false
		}
		switch n := n.(type) {
		case *ast.Document, *ast.Paragraph, *ast.TextBlock, *ast.Text, *ast.String, *ast.Emphasis, *ast.CodeSpan,
			*ast.CodeBlock, *ast.List, *ast.ListItem, *ast.Blockquote, *ast.ThematicBreak, *east.Strikethrough:
		case *ast.FencedCodeBlock:
			if n.Info != nil && !language(n.Info.Segment.Value(src)) {
				why = "a code block's language: letters, digits and +#._- only"
				return false
			}
		case *ast.Link:
			if len(n.Title) != 0 || !element(string(n.Destination)) {
				why = "a link goes to a message or a thread of the webmail, without title"
				return false
			}
		case *ast.LinkReferenceDefinition: // "[r]: msg_AAAA": a node since goldmark 1.8, rendered as nothing
			if len(n.Title) != 0 || !element(string(n.Destination)) {
				why = "a link goes to a message or a thread of the webmail, without title"
				return false
			}
		default:
			why = n.Kind().String() + " is not taken"
			return false
		}
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			if !walk(c, depth+1) {
				return false
			}
		}
		return true
	}
	if !walk(md.Parse(text.NewReader(src)), 0) {
		return "", refused(at, "%s", why)
	}
	return s, nil
}

func language(info []byte) bool {
	if len(info) == 0 || len(info) > maxLanguage {
		return false
	}
	for _, c := range info {
		if !('A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' ||
			strings.IndexByte("+#._-", c) >= 0) {
			return false
		}
	}
	return true
}
