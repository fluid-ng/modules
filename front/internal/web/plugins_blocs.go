// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"html/template"
	"net/url"
	"slices"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"

	"github.com/fluid-ng/modules/front/internal/blocks"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The drawing of the blocks of a plugin (blocks/1.0, which the plugin API fixes and the other clients draw too): every text is text; the restricted
// Markdown of a text or a chat message is drawn from its tree, never from what it says; a link to a message is a link only when the account says the
// message is there; an outside link is drawn with its host; nothing the plugin wrote is HTML, and nothing in it runs.

// blockView is a block as the template draws it.
type blockView struct {
	Type, Text, Label, Tone, Role string
	ID                            string        // a text or a chat a stream goes on with: a data attribute of its element, never its id
	HTML                          template.HTML // the Markdown of a text or a chat message, drawn
	Href                          string        // a link to a message that is there; empty: the label is text
	URL, Host                     string        // an outside link, and the host it is drawn with
	Action, Submit                string
	Items                         []blockView
	Columns                       []string
	Rows                          [][]string
	Fields                        []fieldView
}

type fieldView struct {
	blocks.Field
	Name string // as the form sends it: f_<name>, so that no field is taken for what the page itself sends
}

// blockMarkdown is the parser and the renderer the validator and the page share: CommonMark and strikethrough, no raw HTML kept, no address made a link.
var blockMarkdown = goldmark.New(goldmark.WithExtensions(extension.Strikethrough))

// messageIDs are the identifiers of the messages the blocks link to, in their links and in their Markdown.
func messageIDs(bs []blocks.Block) []string {
	seen := map[string]bool{}
	var out []string
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	var walk func(bs []blocks.Block)
	walk = func(bs []blocks.Block) {
		for _, b := range bs {
			switch b.Type {
			case blocks.Link:
				add(b.Target)
			case blocks.Text, blocks.Chat:
				src := []byte(b.Text)
				_ = ast.Walk(blockMarkdown.Parser().Parse(text.NewReader(src)), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
					if l, ok := n.(*ast.Link); ok && entering {
						add(string(l.Destination))
					}
					return ast.WalkContinue, nil
				})
			case blocks.List:
				walk(b.Items)
			}
		}
	}
	walk(bs)
	return out
}

// hrefOf is the address of a message of the account, the one the conversation view gives it.
func hrefOf(prefix string, r mail.MessageRef) string {
	return prefix + "/d/" + url.PathEscape(r.FolderID) + "/m/" + url.PathEscape(r.ConvID) + "/msg/" + url.PathEscape(r.ID)
}

// blockOf is what the template of a block is given: the block, and the message the call was about (a proposal of a reply is a reply to it).
type blockOf struct {
	Msg   string
	Block blockView
}

func blocde(msg string, b blockView) blockOf { return blockOf{Msg: msg, Block: b} }

// viewOf makes the view of a block: the messages it links to are those the account has (the cache asks once for the whole answer), the others
// stay text.
func (s *Server) viewOf(b blocks.Block, links *linkCache) blockView {
	v := blockView{Type: b.Type, Text: b.Text, Label: b.Label, Tone: tone(b.Tone), Role: role(b.Role), Action: b.Action, Submit: b.Submit,
		Columns: b.Columns, Rows: b.Rows, ID: b.ID}
	switch b.Type {
	case blocks.Text, blocks.Chat:
		v.HTML = drawMarkdown(b.Text, links.href)
	case blocks.Link:
		v.Href = links.href(b.Target)
	case blocks.URL:
		if link, host, ok := blocks.Normalize(b.URL); ok {
			v.URL, v.Host = link, host
		}
	case blocks.List:
		for _, in := range b.Items {
			v.Items = append(v.Items, s.viewOf(in, links))
		}
	case blocks.Form:
		for _, f := range b.Fields {
			v.Fields = append(v.Fields, fieldView{Field: f, Name: "f_" + f.Name})
		}
	}
	return v
}

// drawMarkdown draws a Markdown the validator took: its links go to messages, and each is the account's link or, when the message is not there, its own
// words as text.
func drawMarkdown(src string, href func(id string) string) template.HTML {
	b := []byte(src)
	doc := blockMarkdown.Parser().Parse(text.NewReader(b))
	var unlink []*ast.Link
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if l, ok := n.(*ast.Link); ok && entering {
			if h := href(string(l.Destination)); h != "" {
				l.Destination = []byte(h)
			} else {
				unlink = append(unlink, l)
			}
		}
		return ast.WalkContinue, nil
	})
	for _, l := range unlink {
		parent := l.Parent()
		for c := l.FirstChild(); c != nil; c = l.FirstChild() {
			l.RemoveChild(l, c)
			parent.InsertBefore(parent, l, c)
		}
		parent.RemoveChild(parent, l)
	}
	var out bytes.Buffer
	if err := blockMarkdown.Renderer().Render(&out, b, doc); err != nil {
		return template.HTML(template.HTMLEscapeString(src))
	}
	return template.HTML(strings.TrimSpace(out.String())) //nolint:gosec // drawn from the tree of a text the validator took: no raw HTML, links of the front's own
}

// tone and role are the words of the format and nothing else: a class of the page is never what a plugin wrote.
func tone(t string) string {
	if slices.Contains([]string{"neutral", "info", "success", "warning", "danger"}, t) {
		return t
	}
	return "neutral"
}

func role(r string) string {
	if r == "user" {
		return r
	}
	return "assistant"
}
