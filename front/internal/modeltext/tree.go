// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// The tree this package reads may not be the one a client draws. Where it may not, which text
// shows is not known, and the model reads the whole text undecided (readHTML):
//
//   - a tree flattened to be read at all (lecture.BodyOf): a client keeps the tags this package cut,
//     a display:none among them;
//   - a template that declares a shadow root: the parser of a browser that reads a whole document
//     (Chrome 111, Safari 16.4, Firefox 123 and later) attaches it to the template's parent, whose
//     other children show only through a slot;
//   - a noscript that a client without scripts reads otherwise: this package parses as a browser
//     with scripts does, where noscript holds raw text up to its first end tag; a mail client,
//     without scripts, reads that text as markup, which may open an element that hides what
//     follows.

// shadowRoot says whether the body holds a template that declares a shadow root.
func shadowRoot(n *html.Node) bool {
	if n.Type == html.ElementNode && n.DataAtom == atom.Template {
		for _, a := range n.Attr {
			if a.Key == "shadowrootmode" || a.Key == "shadowroot" {
				return true
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if shadowRoot(c) {
			return true
		}
	}
	return false
}

// scriptingDiffers says whether a client without scripts may read the mail into another tree than
// the one read here: the mail holds a noscript, and the document parsed without scripts differs,
// outside its noscript elements, from the one parsed with them, or one of them cannot be parsed. A
// noscript whose content is balanced markup changes nothing.
func scriptingDiffers(source string) bool {
	if !strings.Contains(strings.ToLower(source), "noscript") {
		return false
	}
	with, err := html.Parse(strings.NewReader(source))
	if err != nil {
		return true
	}
	without, err := html.ParseWithOptions(strings.NewReader(source), html.ParseOptionEnableScripting(false))
	if err != nil {
		return true
	}
	var a, b strings.Builder
	outline(&a, with)
	outline(&b, without)
	return a.String() != b.String()
}

// outline writes a tree, its noscript elements left out: each element with its attributes, each
// text, each comment, each with what nests in it.
func outline(b *strings.Builder, n *html.Node) {
	switch n.Type {
	case html.ElementNode:
		if n.DataAtom == atom.Noscript {
			return
		}
		b.WriteString("<" + n.Namespace + ":" + n.Data)
		for _, a := range n.Attr {
			b.WriteString(" " + a.Namespace + ":" + a.Key + "=" + a.Val)
		}
		b.WriteString(">")
	case html.TextNode:
		b.WriteString("t:" + n.Data + "\x00")
	case html.CommentNode:
		b.WriteString("c:" + n.Data + "\x00")
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		outline(b, c)
	}
	if n.Type == html.ElementNode {
		b.WriteString("</>")
	}
}
