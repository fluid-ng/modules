// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"context"
	"math"
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/fluid-ng/modules/front/internal/lecture"
)

// The reader may read a mail in the webmail's reading pane, which filters it and adds its own
// stylesheet, or in any other client, which draws the mail as sent by the rules of HTML and CSS. A
// text hidden in either is hidden: the model does not read it. The extractor reads the mail as
// sent; first, it reads each rendering of the pane, the very document its iframe receives
// (lecture.Pane), and judges there each text: shown, hidden, or undecided. A text of the mail is then
// written only if each rendering shows it too.

// sight is what a rendering shows of a text, from the best to the worst.
type sight uint8

const (
	seen   sight = iota // written, and not taken back
	unsure              // it may be hidden: undecided
	unseen              // hidden
)

// view records, in a rendering of the pane, what the extractor does with each text.
type view struct {
	sights  map[*html.Node]sight // of a text, or of an element hidden with all it holds
	written []span               // the texts written, in order
	unread  bool                 // something that may hide could not be read
}

// span is where a text was written in the extractor's output.
type span struct {
	n          *html.Node
	start, end int
}

// judge records a text, or an element with all it holds, as hidden, or undecided.
func (v *view) judge(n *html.Node, undecided bool) {
	s := unseen
	if undecided {
		s = unsure
	}
	v.sights[n] = max(v.sights[n], s)
}

// wrote records a text written from start to end.
func (v *view) wrote(n *html.Node, start, end int) {
	if end <= start {
		return // nothing written: past the budget, or the context done; not seen
	}
	if _, ok := v.sights[n]; !ok {
		v.sights[n] = seen
	}
	v.written = append(v.written, span{n, start, end})
}

// takeBack records that what was written from at is taken back: the texts written there, in all
// or in part, may not show.
func (v *view) takeBack(at int) {
	for len(v.written) > 0 && v.written[len(v.written)-1].end > at {
		s := v.written[len(v.written)-1]
		v.written = v.written[:len(v.written)-1]
		v.sights[s.n] = max(v.sights[s.n], unsure)
	}
}

// judged is a rendering of the pane, judged: what it shows of its texts, and which of them holds
// each text of the mail as sent.
type judged struct {
	of     map[*html.Node]*html.Node
	failed bool // the texts do not align: each text of the mail is undecided
	view   *view
	same   bool // a rendering of the mail as sent, whose texts are the mail's own
	// covered: a box of the rendering may stand over text it does not hold (box.go, overlays).
	covered bool
}

// sight is what the rendering shows of a text of the mail as sent.
func (j judged) sight(n *html.Node) sight {
	if j.failed {
		return unsure
	}
	p, ok := n, true
	if !j.same {
		p, ok = j.of[n]
	}
	if !ok {
		return unseen // the pane drops it with its element (lecture.KeepsText)
	}
	for ; p != nil; p = p.Parent {
		if s, ok := j.view.sights[p]; ok {
			return s
		}
	}
	return unsure // not reached
}

// doubt says that the rendering may hide what was not read: a sheet, a budget spent.
func (j judged) doubt() bool { return j.failed || j.view.unread }

// paneSight is what the renderings of the pane show of a text of the mail as sent: hidden in one
// is hidden; else undecided in one is undecided.
func (x *extractor) paneSight(n *html.Node) sight {
	s := seen
	for _, p := range x.panes {
		s = max(s, p.sight(n))
	}
	return s
}

// panes renders the mail in the reading pane and judges each rendering: in the light theme, and
// in the dark one too for a mail that imposes no color, which the pane draws in the theme, or
// whose sheet tests the theme, which the document's root names; and for a mail that knows color
// schemes, the mail as sent where the reader prefers the dark. body is
// the mail as sent; budget, the characters the model reads of it. The mail as sent is the
// readings' last.
func panes(ctx context.Context, source string, body *html.Node, budget int) []judged {
	raw := texts(documentOf(body), true)
	v := lecture.Pane(source)
	themes := []string{"light"}
	if v.Simple || themed(v.Sheet) {
		themes = append(themes, "dark")
	}
	dark := schemeAware(documentOf(body))
	readings := 2 + len(themes)
	if !dark {
		readings--
	}
	var out []judged
	for _, theme := range themes {
		out = append(out, judge(ctx, v.Document(theme), v.Sheet, theme, v.Simple, raw, budget, newBudgets(readings)))
	}
	if dark {
		out = append(out, rawDark(ctx, body, budget, newBudgets(readings)))
	}
	return out
}

// themed says whether a stylesheet tests the theme the pane names on its document's root: a mail
// the pane draws light in either theme may be drawn otherwise in the dark one.
func themed(sheet string) bool {
	if strings.Contains(sheet, `\`) {
		sheet = unescape(sheet)
	}
	return strings.Contains(strings.ToLower(sheet), "data-theme")
}

// judge reads a rendering of the pane with the extractor, which records there what it shows, and
// aligns its texts on those of the mail as sent. It reads as far as the model does, and on, by
// paneReach: past that, a text is not reached, and so undecided.
func judge(ctx context.Context, document, sheet, theme string, simple bool, raw []*html.Node, budget int, b *budgets) judged {
	j := judged{view: &view{sights: map[*html.Node]sight{}}}
	body, _ := lecture.BodyOf(document)
	if body == nil || document == "" {
		j.failed = true
		return j
	}
	x := newExtractor(ctx, min(budget, math.MaxInt/paneReach)*paneReach, &Result{}, b)
	x.view, x.pane, x.mailSheet = j.view, true, sheet
	switch {
	case simple && theme == "dark":
		// The surface of the interface in the dark (front.css, --surface).
		x.theme, x.surface, x.root = schemeDark, []paint{{c: fromHex("16161b")}}, rootLook(schemeDark, schemeLight)
	case simple:
		x.theme, x.surface, x.root = schemeLight, []paint{{c: white}}, rootLook(schemeLight, schemeLight)
	default:
		// Drawn light in either theme: the interface around, and what the iframe's document
		// prefers, may be dark.
		x.theme, x.surface, x.root = schemeLight, []paint{{c: white}}, rootLook(schemeEither, schemeLight)
	}
	// A quoted reply is folded as the model reads it: what it holds is judged, not written.
	x.folds = lecture.QuoteFolds(ctx, body)
	x.read(body)
	of, ok := align(raw, texts(body, false))
	j.of, j.failed, j.covered = of, !ok, x.covered
	return j
}

// rawDark reads the mail as sent where the reader prefers the dark: its rules for a dark scheme
// apply, and its elements that allow both schemes are drawn dark.
func rawDark(ctx context.Context, body *html.Node, budget int, b *budgets) judged {
	j := judged{view: &view{sights: map[*html.Node]sight{}}, same: true}
	x := newExtractor(ctx, min(budget, math.MaxInt/paneReach)*paneReach, &Result{}, b)
	x.view, x.root = j.view, rootLook(schemeDark, schemeLight)
	x.folds = lecture.QuoteFolds(ctx, body)
	x.read(body)
	j.covered = x.covered
	return j
}

// schemeAware says whether a mail may be drawn otherwise where the reader prefers the dark: it
// names color schemes, in its markup or its styles, escapes decoded; or it holds a sheet in an
// address, which may.
func schemeAware(root *html.Node) bool {
	names := func(s string) bool {
		s = strings.ToLower(s)
		if strings.Contains(s, "\\") {
			s = unescape(s)
		}
		return strings.Contains(s, "color-scheme") || strings.Contains(s, "light-dark") || strings.Contains(s, "data:")
	}
	var walk func(*html.Node) bool
	walk = func(n *html.Node) bool {
		switch n.Type {
		case html.ElementNode:
			for _, a := range n.Attr {
				if (a.Key == "style" || n.DataAtom == atom.Style || n.DataAtom == atom.Link || n.DataAtom == atom.Meta) && names(a.Val) {
					return true
				}
			}
		case html.TextNode:
			if p := n.Parent; p != nil && (p.DataAtom == atom.Style || p.DataAtom == atom.Noscript) && names(n.Data) {
				return true
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if walk(c) {
				return true
			}
		}
		return false
	}
	return walk(root)
}

// texts are the texts of a tree, in order. Of the mail as sent (raw), not those the pane drops
// with their element: a script's, a style's, a title's.
func texts(root *html.Node, raw bool) []*html.Node {
	var out []*html.Node
	keeps := map[string]bool{}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			out = append(out, n)
			return
		}
		if raw && n.Type == html.ElementNode {
			k, ok := keeps[n.Data]
			if !ok {
				k = lecture.KeepsText(n.Data)
				keeps[n.Data] = k
			}
			if !k {
				return
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return out
}

// align finds the text of the rendering that holds each text of the mail as sent. The pane takes
// tags out and keeps the text: spaces aside, the two hold the same characters in the same order,
// and each text of the mail lies within one of the rendering. ok is false where they do not.
func align(raw, pane []*html.Node) (of map[*html.Node]*html.Node, ok bool) {
	of = map[*html.Node]*html.Node{}
	i, rest := 0, ""
	for _, n := range raw {
		s := unspaced(n.Data)
		if s == "" {
			continue
		}
		for rest == "" {
			if i == len(pane) {
				return nil, false
			}
			rest = unspaced(pane[i].Data)
			i++
		}
		if !strings.HasPrefix(rest, s) {
			return nil, false
		}
		of[n], rest = pane[i-1], rest[len(s):]
	}
	for rest == "" && i < len(pane) {
		rest = unspaced(pane[i].Data)
		i++
	}
	return of, rest == ""
}

// paneReach is how much farther than the model a rendering of the pane reads: it does not write
// the names of the links' sites the model reads, and may show a text the mail as sent hides.
const paneReach = 2

// unspaced is a text without its spaces, which the pane may change.
func unspaced(s string) string {
	if strings.IndexFunc(s, unicode.IsSpace) < 0 {
		return s
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

// documentOf is the document a node lies in.
func documentOf(n *html.Node) *html.Node {
	for n.Parent != nil {
		n = n.Parent
	}
	return n
}
