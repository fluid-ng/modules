// SPDX-License-Identifier: AGPL-3.0-or-later

// Package blocks checks what a module gives the webmail to show. A module describes its interface in
// blocks, and the front draws them with its own templates: a module never sends HTML nor script, and
// the page's policy does not change for it. Nothing here draws. Parse takes the JSON a module
// answered and gives back its blocks, or refuses the whole answer; a refusal says where, never what.
//
// This is blocks/1.0 of the plugin API: the format has its own version, and a client says the one it
// draws. What a renderer owes: every text drawn as text, and the restricted Markdown of a text or a
// chat message, an address never turned into a link; a link to a message opened only once the account
// says the message is there (otherwise the label is text); an outside link (the url block) drawn with
// its host and opened out of the page; a button or a form sent back to the plugin's point with its
// action.
package blocks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
	"golang.org/x/net/idna"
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
	MaxPath     = 256       // characters of the action of a button or a form
	maxNodes    = 1000      // nodes of one Markdown text
	maxNesting  = 12        // depth of one Markdown text: quotes and lists within each other
	maxLanguage = 32        // bytes of a code block's language
)

// The types of blocks.
const (
	Heading  = "heading"  // a title, in plain text
	Text     = "text"     // restricted Markdown, which a stream may go on with (its id)
	List     = "list"     // items, each a text, a link, a badge or a list
	Link     = "link"     // to a message of the account, by its JMAP identifier
	Badge    = "badge"    // a short label, with a tone
	Button   = "button"   // posts to the module's path
	Form     = "form"     // fields, posted to the module's path
	Table    = "table"    // columns and rows of plain text
	Proposal = "proposal" // a reply the plugin proposes: the user sends it with their own session
	URL      = "url"      // a link to an HTTPS address outside the webmail, drawn with its host
	Chat     = "chat"     // a message of a conversation, in restricted Markdown, from the user or the assistant
)

var (
	tones      = []string{"neutral", "info", "success", "warning", "danger"}
	fieldKinds = []string{"text", "textarea", "checkbox", "select"}
	roles      = []string{"user", "assistant"}
	listed     = []string{Text, Link, Badge, List} // what a list holds
)

// Block is one block, with the fields of its type.
type Block struct {
	Type    string     `json:"type"`
	Text    string     `json:"text,omitempty"`    // heading, badge, proposal: plain text; text, chat: Markdown
	Label   string     `json:"label,omitempty"`   // link, button
	Target  string     `json:"target,omitempty"`  // link: the JMAP identifier of a message
	Tone    string     `json:"tone,omitempty"`    // badge
	Action  string     `json:"action,omitempty"`  // button, form: what the plugin is told when it is used
	URL     string     `json:"url,omitempty"`     // url
	Items   []Block    `json:"items,omitempty"`   // list
	Columns []string   `json:"columns,omitempty"` // table
	Rows    [][]string `json:"rows,omitempty"`    // table
	Fields  []Field    `json:"fields,omitempty"`  // form
	Submit  string     `json:"submit,omitempty"`  // form: its button's label
	Role    string     `json:"role,omitempty"`    // chat
	ID      string     `json:"id,omitempty"`      // text, chat: the name the events of a stream give to go on with it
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
	Text:     {[]string{"text"}, []string{"id"}},
	List:     {[]string{"items"}, nil},
	Link:     {[]string{"target", "label"}, nil},
	Badge:    {[]string{"text"}, []string{"tone"}},
	Button:   {[]string{"label", "action"}, nil},
	Form:     {[]string{"action", "fields", "submit"}, nil},
	Table:    {[]string{"columns", "rows"}, nil},
	Proposal: {[]string{"text"}, nil},
	URL:      {[]string{"url", "label"}, nil},
	Chat:     {[]string{"role", "text"}, []string{"id"}},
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

// id reads the optional id of a text or a chat: 1 to 64 characters of the URL-safe alphabet, one answer holding it once.
func (p *parser) id(at string, raw json.RawMessage) (string, error) {
	if raw == nil {
		return "", nil
	}
	s, err := str(at, raw)
	if err != nil {
		return "", err
	}
	if s == "" || len(s) > 64 || !urlAlphabet(s) {
		return "", refused(at, "1 to 64 characters of letters, digits, - and _")
	}
	if p.ids[s] {
		return "", refused(at, "given twice")
	}
	if p.ids == nil {
		p.ids = map[string]bool{}
	}
	p.ids[s] = true
	return s, nil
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

// parser reads the blocks of one answer: how many, and which ids a text has taken (an id is unique in the answer).
type parser struct {
	count int
	ids   map[string]bool
}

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
		if b.Text, err = markdown(at+".text", o["text"]); err == nil {
			b.ID, err = p.id(at+".id", o["id"])
		}
	case Chat:
		if b.Role, err = oneOf(at+".role", o["role"], roles); err == nil {
			if b.Text, err = markdown(at+".text", o["text"]); err == nil {
				b.ID, err = p.id(at+".id", o["id"])
			}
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
			b.Action, err = action(at+".action", o["action"])
		}
	case Form:
		err = b.form(at, o)
	case Table:
		err = b.table(at, o)
	case Proposal:
		b.Text, err = reply(at+".text", o["text"])
	case URL:
		if b.URL, err = link(at+".url", o["url"]); err == nil {
			b.Label, err = plain(at+".label", o["label"], MaxLabel)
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
	if b.Action, err = action(at+".action", o["action"]); err != nil {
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

// target reads the target of a link: the JMAP identifier of a message (RFC 8620, 1.2). Whether it opens
// is the account's to say, when the link is drawn.
func target(at string, raw json.RawMessage) (string, error) {
	s, err := str(at, raw)
	if err == nil && !element(s) {
		err = refused(at, "the identifier of a message")
	}
	return s, err
}

// ValidID says whether s is an Id of RFC 8620, 1.2: what a client may give back as a message's identifier.
func ValidID(s string) bool { return element(s) }

// element says whether s is an Id of RFC 8620, 1.2: 1 to 255 characters of the URL-safe base64 alphabet.
func element(s string) bool { return s != "" && len(s) <= 255 && urlAlphabet(s) }

func urlAlphabet(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !('A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// reply reads the text of a proposal: what the user is offered to send as a reply, lines allowed, as plain text.
func reply(at string, raw json.RawMessage) (string, error) {
	s, err := str(at, raw)
	if err == nil && !clean(s, MaxMarkdown, true) {
		err = refused(at, "text of 1 to %d characters, without control", MaxMarkdown)
	}
	return s, err
}

// MaxURL is the most bytes of an address of a url block.
const MaxURL = 2048

// Normalize reads the address of a url block: HTTPS only, a host name (no address of numbers), no user name nor password (a link
// « https://bank.example@evil.example » is the host evil.example, and reads as the bank), no space nor control. It gives the address with its host
// as an ASCII name (an international name in its A-label form, which a reader cannot take for another), and that host, with the port when it is
// not 443: what the client draws beside the label.
func Normalize(addr string) (link, host string, ok bool) {
	if len(addr) > MaxURL || !strings.HasPrefix(addr, "https://") {
		return "", "", false
	}
	for _, r := range addr {
		if r <= ' ' || r == 0x7f || r == '\\' || unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return "", "", false
		}
	}
	u, err := url.Parse(addr)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.Hostname() == "" || net.ParseIP(u.Hostname()) != nil {
		return "", "", false // a host name: an address of numbers hides where a link goes
	}
	name, err := idna.Lookup.ToASCII(u.Hostname())
	if err != nil || name == "" || name == "." || endsInNumber(name) {
		return "", "", false
	}
	host = name
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", "", false
		}
		if port != "443" {
			host = net.JoinHostPort(name, port)
		}
		u.Host = net.JoinHostPort(name, port)
	} else if strings.Contains(u.Host, ":") {
		return "", "", false // a colon with no port
	} else {
		u.Host = name
	}
	return u.String(), host, true
}

// endsInNumber says whether a browser reads the host as an IPv4 address (WHATWG URL, 3.5): its last label is digits, or 0x and hexadecimal digits
// (2130706433, 0x7f.1, 127.1). A name that ends so is no name: it is an address of numbers, which hides where a link goes.
func endsInNumber(host string) bool {
	host = strings.TrimSuffix(host, ".")
	last := host[strings.LastIndexByte(host, '.')+1:]
	if last == "" {
		return false
	}
	if rest, ok := strings.CutPrefix(strings.ToLower(last), "0x"); ok {
		return strings.Trim(rest, "0123456789abcdef") == ""
	}
	return strings.Trim(last, "0123456789") == ""
}

// Host is the host a url block is drawn with: see Normalize.
func Host(addr string) (string, bool) {
	_, host, ok := Normalize(addr)
	return host, ok
}

func link(at string, raw json.RawMessage) (string, error) {
	s, err := str(at, raw)
	if err == nil {
		if _, ok := Host(s); !ok {
			err = refused(at, "an HTTPS address with a host name, without user name nor password")
		}
	}
	return s, err
}

// action reads what the plugin is told when a button or a form is used: a name of 1 to 256 printable ASCII characters (the API 1.0 takes
// ^[!-~]{1,256}$). The client sends it back as it is.
func action(at string, raw json.RawMessage) (string, error) {
	p, err := str(at, raw)
	if err != nil {
		return "", err
	}
	if !ValidAction(p) {
		return "", refused(at, "1 to %d printable ASCII characters", MaxPath)
	}
	return p, nil
}

// ValidAction says whether s is a name of action the API 1.0 takes: what a client may give back.
func ValidAction(s string) bool {
	if s == "" || len(s) > MaxPath {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '!' || s[i] > '~' {
			return false
		}
	}
	return true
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
// links to a message of the account. No HTML, no image, no heading (the heading block is
// there for it), no address made a link, no link elsewhere, and no link title.
func markdown(at string, raw json.RawMessage) (string, error) {
	s, err := str(at, raw)
	if err != nil {
		return "", err
	}
	return markdownText(at, s)
}

// markdownText judges a Markdown text already read as a string: a stream judges the text it has so far, at each delta.
func markdownText(at, s string) (string, error) {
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
				why = "a link goes to a message of the account, without title"
				return false
			}
		case *ast.LinkReferenceDefinition: // "[r]: msg_AAAA": a node since goldmark 1.8, rendered as nothing
			if len(n.Title) != 0 || !element(string(n.Destination)) {
				why = "a link goes to a message of the account, without title"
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
