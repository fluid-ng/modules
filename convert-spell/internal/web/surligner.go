// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"html/template"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The words of the search a message was opened from are marked in its body, as Classic's search
// highlighter does: in an HTML body, in its text only, never in a tag, an attribute or a link's
// address; in a plain text body, in its paragraphs. A quote that holds one opens.
const classFound = "trouve"

// markFound marks h's words in the text of a sanitized body. It says whether it marked one.
func markFound(body *html.Node, h mail.Highlight) bool {
	var texts []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.DataAtom {
			case atom.Style, atom.Script, atom.Title, atom.Textarea, atom.Mark, atom.Summary:
				return
			}
		}
		if n.Type == html.TextNode {
			texts = append(texts, n)
		}
		for e := n.FirstChild; e != nil; e = e.NextSibling {
			walk(e)
		}
	}
	walk(body)
	marked := false
	for _, n := range texts {
		found := h.Find(n.Data)
		if len(found) == 0 {
			continue
		}
		// The text around the marks; an empty one writes nothing.
		parent, text, last := n.Parent, n.Data, 0
		for _, f := range found {
			parent.InsertBefore(&html.Node{Type: html.TextNode, Data: text[last:f[0]]}, n)
			mark := &html.Node{Type: html.ElementNode, Data: "mark", DataAtom: atom.Mark,
				Attr: []html.Attribute{{Key: "class", Val: classFound}}}
			mark.AppendChild(&html.Node{Type: html.TextNode, Data: text[f[0]:f[1]]})
			parent.InsertBefore(mark, n)
			last = f[1]
		}
		parent.InsertBefore(&html.Node{Type: html.TextNode, Data: text[last:]}, n)
		parent.RemoveChild(n)
		openAround(parent)
		marked = true
	}
	return marked
}

// openAround opens the folded parts (the quote, a message's own <details>) that hold n.
func openAround(n *html.Node) {
	for ; n != nil; n = n.Parent {
		if n.Type == html.ElementNode && n.DataAtom == atom.Details && !hasAttr(n, "open") {
			n.Attr = append(n.Attr, html.Attribute{Key: "open"})
		}
	}
}

func hasAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if a.Key == key {
			return true
		}
	}
	return false
}

// markText is a plain text paragraph, escaped, h's words in <mark>.
func markText(h mail.Highlight, text string) template.HTML {
	found := h.Find(text)
	if len(found) == 0 {
		return template.HTML(template.HTMLEscapeString(text))
	}
	var b strings.Builder
	last := 0
	for _, f := range found {
		b.WriteString(template.HTMLEscapeString(text[last:f[0]]))
		b.WriteString(`<mark class="` + classFound + `">`)
		b.WriteString(template.HTMLEscapeString(text[f[0]:f[1]]))
		b.WriteString("</mark>")
		last = f[1]
	}
	b.WriteString(template.HTMLEscapeString(text[last:]))
	return template.HTML(b.String())
}
