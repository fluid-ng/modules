// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"slices"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/fluid-ng/modules/front/internal/lecture"
)

// foldQuoted puts the quoted part of an already sanitized HTML message (quotedStart) into a
// <details>, which opens without script.
func foldQuoted(ctx context.Context, propre string) string {
	body := lecture.ParseBody(propre)
	if body == nil || !lecture.Fold(ctx, body) {
		return propre
	}
	out, err := lecture.RenderChildren(body)
	if err != nil {
		return propre
	}
	return out
}

// nextElement is the element right after n, blank text skipped. nil if text comes first.
func nextElement(n *html.Node) *html.Node {
	for e := n.NextSibling; e != nil; e = e.NextSibling {
		switch {
		case e.Type == html.ElementNode:
			return e
		case e.Type == html.TextNode && strings.TrimSpace(e.Data) != "":
			return nil
		}
	}
	return nil
}

// isCID: the image is a part of the same message, called by its Content-ID.
func isCID(src string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(src)), "cid:")
}

// imagesIn lists the images of n, n included, in one pass.
func imagesIn(n *html.Node) []*html.Node {
	var out []*html.Node
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		if x.Type == html.ElementNode && x.DataAtom == atom.Img {
			out = append(out, x)
			return
		}
		for e := x.FirstChild; e != nil; e = e.NextSibling {
			walk(e)
		}
	}
	walk(n)
	return out
}

// step is one move down the tree: the index of an element among its parent's elements, text and
// comments not counted, and its tag.
type step struct {
	index int
	tag   string
}

// spot is a signature block of a message as it was sent: where it is, and what it holds.
type spot struct {
	path   []step
	text   string // normalized: what a filter that keeps the text cannot change
	images int
}

// signatureSpots lists the signatures that a mail client marked in a message as it was sent
// (isSignature). Classic's « -- » line and the block after it come as one group: both go, or
// neither does.
func signatureSpots(original string) [][]spot {
	body := lecture.ParseBody(original)
	if body == nil {
		return nil
	}
	var groups [][]spot
	// One path for the whole walk, copied only for a signature: copying it at every node would cost
	// the depth of the tree each time.
	var path []step
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		i := -1
		for e := n.FirstChild; e != nil; e = e.NextSibling {
			if e.Type != html.ElementNode {
				continue
			}
			i++
			path = append(path, step{i, e.Data})
			if !lecture.IsSignature(e) {
				walk(e)
				path = path[:len(path)-1]
				continue
			}
			group := []spot{spotOf(e, slices.Clone(path))}
			path = path[:len(path)-1]
			if lecture.Attr(e, "data-marker") == lecture.MarkerSignatureBelow {
				if next := nextElement(e); next != nil {
					i++
					group = append(group, spotOf(next, append(slices.Clone(path), step{i, next.Data})))
					e = next
				}
			}
			groups = append(groups, group)
		}
	}
	walk(body)
	return groups
}

func spotOf(n *html.Node, path []step) spot {
	return spot{path: path, text: normalized(n), images: len(imagesIn(n))}
}

// normalized is the text of n, its blanks reduced to one space.
func normalized(n *html.Node) string {
	return strings.Join(strings.Fields(lecture.TextOf(n)), " ")
}

// elements are the element children of each node a path went through: listed once, so that
// signatures side by side do not each walk their siblings again.
type elements map[*html.Node][]*html.Node

func (l elements) of(n *html.Node) []*html.Node {
	children, ok := l[n]
	if !ok {
		for e := n.FirstChild; e != nil; e = e.NextSibling {
			if e.Type == html.ElementNode {
				children = append(children, e)
			}
		}
		l[n] = children
	}
	return children
}

// at follows path from body. nil when an element is missing or has another tag.
func (l elements) at(body *html.Node, path []step) *html.Node {
	n := body
	for _, s := range path {
		children := l.of(n)
		if s.index >= len(children) || children[s.index].Data != s.tag {
			return nil
		}
		n = children[s.index]
	}
	return n
}

// signaturesFound finds in body, a filtered version of original, the signatures that only
// original still marks. A block goes only if the filtered tree has, at the same path and under
// the same tags, a block with the same text and as many images. A filter that moved anything
// before it shifts the path: the block then stays, as it would without the original. So does a
// block without text: telling a logo from an image of the message would rest on its position
// only.
func signaturesFound(body *html.Node, original string) []*html.Node {
	var found []*html.Node
	children := elements{}
	for _, group := range signatureSpots(original) {
		var nodes []*html.Node
		for _, s := range group {
			n := children.at(body, s.path)
			if s.text == "" || n == nil || normalized(n) != s.text || len(imagesIn(n)) != s.images {
				nodes = nil
				break
			}
			nodes = append(nodes, n)
		}
		found = append(found, nodes...)
	}
	return found
}

// trimQuote prepares the HTML of the message being answered, before it is quoted. The rule:
//   - the signature blocks that mail clients mark (isSignature) are left out, at every level: the
//     reply brings its author's own, and the one quoted is in the message answered already;
//   - so are the images called by cid:. They are parts of the message answered, which the reply
//     does not carry: the recipient would get a broken image;
//   - in what that message quotes itself (quotedStart: what the reader folds under « Texte
//     cité »), no image is left.
//
// source is the HTML that Zimbra filtered, and the only one quoted. original is the same message
// as it was sent, or empty: it serves only to find the signatures that the filter unmarked
// (signaturesFound). Not a byte of it reaches the quote: the composer is no sandboxed frame.
//
// A reply thus carries at most the images of the message it answers, never those of the rounds
// before: otherwise each reply of a thread adds a copy of every logo, and its weight. When none
// of this is found, the source comes back as it was. The composer's own signature is not in the
// source: prepare adds it next to the quote.
func trimQuote(ctx context.Context, source, original string) string {
	body := lecture.ParseBody(source)
	if body == nil {
		return source
	}
	var gone []*html.Node
	seen := map[*html.Node]bool{}
	leave := func(n *html.Node) {
		if !seen[n] {
			seen[n] = true
			gone = append(gone, n)
		}
	}
	if original != "" && original != source {
		for _, n := range signaturesFound(body, original) {
			leave(n)
		}
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		for e := n.FirstChild; e != nil; e = e.NextSibling {
			switch {
			case e.Type != html.ElementNode, seen[e]:
			case lecture.IsSignature(e):
				leave(e)
				// Classic's « -- » line: the signature is the block after it.
				if lecture.Attr(e, "data-marker") == lecture.MarkerSignatureBelow {
					if next := nextElement(e); next != nil {
						leave(next)
						e = next
					}
				}
			case e.DataAtom == atom.Img && isCID(lecture.Attr(e, "src")):
				leave(e)
			default:
				walk(e)
			}
		}
	}
	walk(body)
	removed := len(gone) > 0
	for _, n := range gone {
		n.Parent.RemoveChild(n)
	}
	// Then the quote, found once the signatures are out: a logo is not text written above it.
	if start := lecture.QuotedStart(ctx, body); start != nil {
		var images []*html.Node
		for n := start; n != nil; n = n.NextSibling {
			images = append(images, imagesIn(n)...)
		}
		removed = removed || len(images) > 0
		for _, n := range images {
			n.Parent.RemoveChild(n)
		}
	}
	if !removed {
		return source
	}
	out, err := lecture.RenderChildren(body)
	if err != nil {
		return source
	}
	return out
}
