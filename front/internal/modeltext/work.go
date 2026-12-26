// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/fluid-ng/modules/front/internal/lecture"
)

// The work bound. Reading a mail costs work that no budget bounds: it is parsed, the reading pane
// filters it (internal/web), and each reading goes through all of it, its boxes laid. That work
// grows with the mail's elements, its styles and its text: it is weighed on the source before it
// is parsed, then on the tree, before the pane, and a mail that weighs more than maxWork is not
// read. Its text is withheld and its formatting not evaluated, as under a sheet from elsewhere.
//
// The unit is the pane's own, lecture.CSSWork's: about a byte that one of the patterns of its CSS
// reading goes over. A style weighs what lecture.CSSWork says; an element elementWork, a byte of text
// or of an attribute textWork: as much as each cost, in the time of that unit, in the dearest
// mails measured. The mail weighed is the one read, cut at MaxInput.
//
// The source holds what the tree may not: a body nested past the depth the pane keeps is read
// flattened (lecture.BodyOf), the tags past that depth out of its tree, which the pane's filter still
// goes through in the source. A repeated html or body tag that carries attributes weighs besides
// the attributes its element holds: all those given to it before, counted each time, the same name
// given again too. End tags, comments and the names of attributes are read in the source, the
// same name given again in one tag too, and the attributes of an end tag, which no tree holds: a
// tag's bytes outside its values weigh as text, and a comment or a doctype, read to its end in one
// go, markupWork. 8 MiB of the shortest of each weigh past maxWork. The tree holds what the source
// may not: the elements the parser adds.
const (
	maxWork     = 4_000_000
	elementWork = 200
	textWork    = 2
	// markupWork is what a comment or a doctype weighs, whatever its length: as much as the
	// shortest end tag, four bytes of text.
	markupWork = 4 * textWork
)

// weigh is the work of reading a document, counted up to past maxWork.
func weigh(doc *html.Node) int {
	work := 0
	for n := range doc.Descendants() {
		switch n.Type {
		case html.ElementNode:
			work += elementWork
			for _, a := range n.Attr {
				if a.Key == "style" {
					work += lecture.CSSWork(a.Val)
				} else {
					work += textWork * len(a.Val)
				}
			}
		case html.TextNode:
			if p := n.Parent; p != nil && p.DataAtom == atom.Style {
				work += lecture.CSSWork(n.Data)
			} else {
				work += textWork * len(n.Data)
			}
		}
		if work > maxWork {
			break
		}
	}
	return work
}

// weighSource is the work of reading a source as its tokens come, before it is parsed, counted up
// to past maxWork: each start tag an element, and a repeated html or body tag with attributes the
// attributes its element holds, all those given to it before, each time. Unlike weigh, it counts
// what the tokenizer reads and the tree does not hold: the bytes of a tag outside its values, the
// names of its attributes, given again or not, as text; an end tag's, its attributes with them,
// as text; a comment or a doctype, markupWork; a tag the source ends within, which the tokenizer
// reads, its attributes one by one, then gives as an error, its bytes as text. It says too whether
// the source has text that reads (meaningful), raw text left out, which it looks for to the end
// when the work is past maxWork.
func weighSource(source string) (int, bool) {
	work, text := 0, false
	z := html.NewTokenizer(strings.NewReader(source))
	var in atom.Atom // the element read raw whose content the next token is, if any
	// The attributes given to the document's html and body elements, counted each time.
	held := map[atom.Atom]int{atom.Html: 0, atom.Body: 0}
	for {
		t := z.Next()
		if t == html.ErrorToken {
			// The source ends: within a tag, its bytes from its "<" on; else after a token,
			// none.
			return work + textWork*len(z.Raw()), text
		}
		if work > maxWork && text {
			return work, text
		}
		raw := in
		in = 0
		switch t {
		case html.StartTagToken, html.SelfClosingTagToken:
			// The tag's bytes but its "<", its name and its ">": its attributes, as written. The
			// tokenizer reads each name, the same given again too, which it then leaves out.
			markup := len(z.Raw()) - 2
			name, more := z.TagName()
			markup -= len(name)
			a := atom.Lookup(name)
			if rawText[a] {
				in = a
			}
			if work > maxWork {
				continue
			}
			work += elementWork
			n, ok := held[a]
			if ok && more {
				work += textWork * n
			}
			for more {
				var key, val []byte
				key, val, more = z.TagAttr()
				if ok {
					held[a]++
				}
				markup -= len(val)
				if string(key) == "style" {
					work += lecture.CSSWork(string(val))
				} else {
					work += textWork * len(val)
				}
			}
			// The names, and what parts them from the values and from each other.
			work += textWork * max(0, markup)
		case html.EndTagToken:
			// Its attributes are read one by one, as a start tag's, and left out.
			if work <= maxWork {
				work += textWork * len(z.Raw())
			}
		case html.CommentToken, html.DoctypeToken:
			if work <= maxWork {
				work += markupWork
			}
		case html.TextToken:
			text = text || !rawText[raw] && meaningful(string(z.Text()))
			if work > maxWork {
				continue
			}
			if raw == atom.Style {
				work += lecture.CSSWork(string(z.Text()))
			} else {
				work += textWork * len(z.Raw())
			}
		}
	}
}

// rawText are the elements whose content the tokenizer gives raw, as one text token: none is read
// as prose (unrendered).
var rawText = map[atom.Atom]bool{
	atom.Iframe: true, atom.Noembed: true, atom.Noframes: true, atom.Noscript: true, atom.Plaintext: true,
	atom.Script: true, atom.Style: true, atom.Textarea: true, atom.Title: true, atom.Xmp: true,
}
