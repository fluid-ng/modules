// SPDX-License-Identifier: AGPL-3.0-or-later

// Package modeltext turns a mail into the text a model reads: what the user sees, nothing more.
//
// A mail is written by anyone, and what a model reads may give it orders. Text the model reads and
// the user does not see is an invisible instruction: this package takes out what a reader cannot
// see (elements not rendered, text hidden by a style or a stylesheet, text of the background's
// color, attributes, invisible characters), names where links lead, folds quoted replies, and
// bounds the length. Where it cannot decide, it says so: the text is then marked.
//
// It reads the mail's HTML as the webmail's reading pane does (internal/web): the same parser, the
// same quote, the same misleading links, the same bounds on reading stylesheets.
package modeltext

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/fluid-ng/modules/front/internal/lecture"
)

// Mail is what a message holds to read: its HTML part and its text part, either may be empty.
type Mail struct {
	HTML string
	Text string
	// Filtered: the HTML is not the one sent, but a version filtered on the way (Zimbra's, which
	// takes out declarations and whole sheets): which text shows is not known.
	Filtered bool
	// HTMLCut and TextCut: that part was cut on the way, at a bound of the core, and its end is
	// missing. A sheet past the cut may hide what comes before it: a cut HTML is read as a
	// filtered one, and either cut marks the result truncated.
	HTMLCut, TextCut bool
}

// Result is the text and what was found on the way.
type Result struct {
	Text      string
	Truncated bool // cut at the budget, or at the bound on what is read
	// Hidden counts the passages taken out that a reader could not see, or may not.
	Hidden int
	// Invisible counts the invisible characters taken out.
	Invisible int
	// Misleading counts the links whose text names another site than the one they lead to.
	Misleading int
	// Deceptive counts the links, not counted as misleading, that lead to a name whose characters
	// can deceive: writings mixed in one label, letters that pass for Latin ones, punycode that does
	// not decode.
	Deceptive int
	// StylesUnevaluated: what this package could not decide. A stylesheet, or a rule that hides,
	// could not be read: hidden text may remain. A value that may hide could not be decided: its
	// text, which the reader may see, was taken out. The text starts by saying so.
	StylesUnevaluated bool
	// PlainDiffers: the text part says something the HTML part does not show.
	PlainDiffers bool
	// Folded counts the lines of quoted reply folded.
	Folded int
}

// What the model reads in place of what is taken out. In English, as the tools' descriptions.
const (
	markImage       = "[image]"
	markImages      = "[%d images]"
	markLink        = " (link: %s)"
	markMailto      = " (mail to: %s)"
	markMailLink    = " (mail link)"
	markReversed    = "[reversed text]"
	markOtherBox    = "another address"
	markMisleading  = " (the text shows %s, the link leads to %s)"
	markDeceptive   = " (link: %s, a name that imitates another site)"
	markDeceptiveNo = " (link: a name that imitates another site)" // the name itself is not repeated
	markQuote       = "[quoted reply, %d lines, folded]"
	markCut         = " [cut]"
	markUnevaluated = "[formatting not evaluated: some visible text may be missing, some hidden text may remain]"
)

// Bounds.
const (
	// MaxInput is what is read of a part: past it, the rest is not read, and the text is marked
	// truncated. The reading pane measured its HTML handling up to 8 MB.
	MaxInput    = 8 << 20
	maxWord     = 200 // characters of a word: base64 and tokens are cut
	matchBudget = 1_000_000
	applyBudget = 500_000 // declarations of the sheets applied to the elements of a document
	pixelSide   = 2       // an image no larger than this is a tracking pixel
)

// unrendered are the elements whose content a reader never sees, and those whose content is raw
// markup shown as such (textarea, xmp): it is markup, not prose, and a mail puts it there to be
// read by a machine.
var unrendered = map[atom.Atom]bool{
	atom.Head: true, atom.Title: true, atom.Style: true, atom.Script: true, atom.Template: true,
	atom.Noscript: true, atom.Object: true, atom.Iframe: true, atom.Embed: true, atom.Applet: true,
	atom.Frame: true, atom.Frameset: true, atom.Noframes: true, atom.Input: true, atom.Select: true,
	atom.Datalist: true, atom.Meta: true, atom.Link: true, atom.Base: true,
	atom.Textarea: true, atom.Xmp: true, atom.Plaintext: true, atom.Listing: true, atom.Noembed: true,
}

// Of those, a client draws some all the same, the mail as sent: a field, a frame, what an object
// falls back to, raw text, noscript where scripts do not run, an applet it no longer knows (roomy).
// The agent hides the others, which a sheet may show (showable): their text then takes its room.
var (
	roomy = map[atom.Atom]bool{atom.Xmp: true, atom.Listing: true, atom.Plaintext: true, atom.Textarea: true,
		atom.Input: true, atom.Select: true, atom.Iframe: true, atom.Object: true, atom.Noscript: true, atom.Applet: true}
	showable = map[atom.Atom]bool{atom.Style: true, atom.Script: true, atom.Title: true, atom.Datalist: true, atom.Noframes: true}
)

// breaks are the elements that stand on lines of their own: 2 for a paragraph, 1 for a line.
var breaks = map[atom.Atom]int{
	atom.P: 2, atom.H1: 2, atom.H2: 2, atom.H3: 2, atom.H4: 2, atom.H5: 2, atom.H6: 2, atom.Blockquote: 2,
	atom.Pre: 2, atom.Ul: 2, atom.Ol: 2, atom.Dl: 2, atom.Table: 2, atom.Figure: 2, atom.Hr: 2,
	atom.Div: 1, atom.Li: 1, atom.Tr: 1, atom.Br: 1, atom.Dt: 1, atom.Dd: 1, atom.Center: 1, atom.Section: 1,
	atom.Article: 1, atom.Aside: 1, atom.Header: 1, atom.Footer: 1, atom.Nav: 1, atom.Main: 1, atom.Address: 1,
	atom.Caption: 1, atom.Figcaption: 1, atom.Details: 1, atom.Summary: 1, atom.Fieldset: 1, atom.Form: 1,
	atom.Tbody: 1, atom.Thead: 1, atom.Tfoot: 1, atom.Menu: 1, atom.Hgroup: 1, atom.Legend: 1,
}

// Extract reads a mail for a model, within a budget of characters. The HTML part is what the user
// sees, so it is the one read; the text part is read when there is no HTML.
func Extract(ctx context.Context, m Mail, budget int) Result {
	var r Result
	// An HTML part, even of white space only, is what the reading pane and a client show: a blank
	// body. The text part then only says whether it differs.
	if m.HTML != "" {
		r = fromHTML(ctx, m.HTML, budget, m.Filtered || m.HTMLCut)
		r.Truncated = r.Truncated || m.HTMLCut
		// A text cut at the budget, or a part cut on the way, lacks its end: the comparison would
		// find it missing.
		if strings.TrimSpace(m.Text) != "" && !r.Truncated && !m.TextCut {
			r.PlainDiffers = differs(m.Text, r.Text)
		}
	} else {
		r = fromText(m.Text, budget)
		r.Truncated = r.Truncated || m.TextCut
	}
	return r
}

type rule struct {
	sel    *selector
	decls  []decl
	page   bool   // of the reading pane's own stylesheet
	weight uint32 // the selector's specificity
}

type extractor struct {
	ctx    context.Context
	budget int
	out    bytes.Buffer
	runes  int
	full   bool // budget reached, or reading stopped: nothing more is written
	// stopped: reading stopped before the end (ctx done). Past the budget, reading goes on to its
	// end, writing nothing: a box further on may stand over text written.
	stopped bool
	space   bool // a space is due before the next word
	brk     int  // line breaks due before the next word
	images  int  // images due before the next word
	nodes   int
	// work counts the declarations weighed since the deadline was last looked at: an element may
	// cost as much as many nodes (node).
	work int

	index map[string][]*rule
	// generated holds the mail's rules of ::before and ::after, filed under the pseudo-element and
	// the key of the selector of their element (generatedCovers).
	generated map[string][]*rule
	match     matcher
	reads     *int                      // what may still be read of the sheets' values
	applies   *int                      // how many declarations of the sheets may still be applied
	folds     map[*html.Node]*html.Node // the quoted runs the pane folds: first node to the node where it ends (nil: the last sibling)
	result    *Result

	// The line being laid, in pixels: its run that does not break, and all it holds; the longest
	// run in the box being laid, the least width it takes.
	run, total, widest float64
	// stiff: the longest run in the box being laid that no width of the pane wraps (a line that
	// does not wrap, a box of a width defined).
	stiff float64
	// natural, naturalLo: the widest image of a width not read in the box being laid (unsized), in
	// the widest pane and in the narrowest; -1 where none.
	natural, naturalLo float64
	// mixed: directions mix in the run, in a line an edge may cut; from is where the text written
	// since may be taken back.
	mixed bool
	from  mark
	// widens: a rule puts content of a width not known on elements not known (generated content
	// of a selector not read). displays: a sheet declares display or all, of any selector, under
	// any condition (roomless).
	widens, displays bool

	// links are the colors of a link where nothing else colors it: the browser's, or those the
	// <body> of the mail sets. root is the look of the page, where nothing is declared.
	links []string
	root  look
	// theme is the scheme of the interface around a rendering of the pane, and surface what it
	// paints behind the iframe, which shows where the mail's root has the same scheme; theme is 0
	// for the mail as sent, whose root lies on the canvas.
	theme   byte
	surface []paint
	// What the document's sheets define and load (fonts.go): keyframes; a sheet or a font from
	// elsewhere, which leaves the whole text undecided (blind); the families not read.
	keyframes   bool
	blind       bool
	unreadFonts map[string]bool
	// covered: a box may stand over text it does not hold (box.go, overlays). Which text, this
	// package does not lay out: the whole text is undecided, as where blind.
	covered bool
	// In a rendering judged for the mail's text (pane.go), what it shows; nil for the mail as sent.
	// pane: the rendering is the reading pane's, mailSheet the mail's stylesheet in its document,
	// the others being the pane's own.
	view      *view
	pane      bool
	mailSheet string
	// panes are the renderings of the pane judged, whose verdicts the mail's text also passes.
	panes []judged
}

// mark is a point of the text written, to which what follows may be taken back.
type mark struct {
	len, runes, brk, images int
	space, full             bool
}

func (x *extractor) mark() mark {
	return mark{len: x.out.Len(), runes: x.runes, brk: x.brk, images: x.images, space: x.space, full: x.full}
}

// back takes the text written since m back, as hidden: a line, a word, or a box an edge may cut
// in a place this package does not follow.
func (x *extractor) back(m mark) {
	if x.out.Len() <= m.len {
		return
	}
	if x.view != nil {
		x.view.takeBack(m.len)
	}
	x.out.Truncate(m.len)
	x.runes, x.brk, x.images, x.space, x.full = m.runes, m.brk, m.images, m.space, m.full
	x.result.Hidden++
	x.result.StylesUnevaluated = true
}

// mix notes that directions mix in the run, from the text not yet written.
func (x *extractor) mix() {
	if !x.mixed {
		x.mixed, x.from = true, x.mark()
	}
}

// takeBack takes back the run where directions mix, which an edge cuts.
func (x *extractor) takeBack() {
	if x.mixed {
		x.back(x.from)
		x.mixed = false
	}
}

// endRun ends the run: the line may break, or does.
func (x *extractor) endRun() {
	x.run, x.mixed = 0, false
}

func fromHTML(ctx context.Context, source string, budget int, filtered bool) Result {
	each, whole := readHTML(ctx, source, budget, filtered)
	if whole != nil {
		return *whole
	}
	return each
}

// readHTML reads a mail's HTML, each element held to its verdict (each). Where a box may stand
// over text it does not hold (box.go, overlays), in a rendering of the pane or in the mail as sent,
// which text it covers is not known: the model reads the whole text undecided, as for a sheet from
// elsewhere (whole). whole is nil where no box may, or where the mail has no text. So it is, too,
// where the source read is not the mail as sent: cut at MaxInput, a sheet past the cut applies to
// all of it; filtered on the way, a declaration or a sheet that hides may be gone.
func readHTML(ctx context.Context, source string, budget int, filtered bool) (each Result, whole *Result) {
	var r Result
	cut := len(source) > MaxInput
	if cut {
		source, r.Truncated = source[:MaxInput], true
	}
	// Past the work bound (work.go), the mail is not read: neither by the pane nor by any reading.
	// Its text is withheld, as under a sheet from elsewhere. It is weighed on its source before it
	// is parsed, then on its tree.
	withheld := func(text bool) (Result, *Result) {
		r.StylesUnevaluated = true
		if text {
			r.Hidden++
		}
		r.Text, r.Truncated = finish("", budget, &r, r.Truncated)
		return r, nil
	}
	if work, text := weighSource(source); work > maxWork {
		return withheld(text)
	}
	body, flat := lecture.BodyOf(source)
	if body == nil {
		r.StylesUnevaluated = true
		return r, nil
	}
	if weigh(documentOf(body)) > maxWork {
		return withheld(hasText(body))
	}
	// A client may draw another tree than the one read here (tree.go): then which text shows is
	// not known.
	otherTree := flat || shadowRoot(body) || scriptingDiffers(source) || cut || filtered
	// A text the model reads must show in the mail as any client draws it, by the rules of HTML
	// and CSS, and in each rendering of the reading pane: the reader may read it in either.
	ps := panes(ctx, source, body, budget)
	covered := false
	for _, p := range ps {
		r.StylesUnevaluated = r.StylesUnevaluated || p.doubt()
		covered = covered || p.covered
	}
	w := r
	x := newExtractor(ctx, budget, &r, newBudgets(1+len(ps)))
	x.panes = ps
	x.folds = lecture.QuoteFolds(ctx, body)
	x.read(body)
	r.Text, r.Truncated = finish(x.out.String(), budget, &r, r.Truncated || x.full)
	if !covered && !x.covered && !otherTree || !hasText(body) {
		// A mail without text: a box covers nothing the model reads.
		return r, nil
	}
	w.Hidden++
	w.StylesUnevaluated = true
	// A reading stopped before the end is marked so, undecided or not.
	w.Text, w.Truncated = finish("", budget, &w, w.Truncated || x.stopped)
	return r, &w
}

// budgets are what reading a mail's styles may cost, shared out among its readings: the mail as
// sent and each rendering of the pane. A mail costs what one reading did.
type budgets struct{ match, reads, applies int }

func newBudgets(readings int) *budgets {
	return &budgets{match: matchBudget / readings, reads: readBudget / readings, applies: applyBudget / readings}
}

func newExtractor(ctx context.Context, budget int, r *Result, b *budgets) *extractor {
	return &extractor{ctx: ctx, budget: budget, result: r, match: matcher{left: &b.match, memo: map[memoKey]bool{}},
		reads: &b.reads, applies: &b.applies, links: browserLinks, root: defaultLook, natural: -1, naturalLo: -1}
}

// read goes through a document from its body: its stylesheets, then what it shows.
func (x *extractor) read(body *html.Node) {
	x.sheets(documentOf(body))
	if x.blind {
		// A sheet or a font from elsewhere: what it hides is not known.
		if hasText(body) {
			x.hide(body, true)
		}
		return
	}
	l, shown, undecided := x.document(body)
	switch {
	case shown:
		x.children(body, l)
	case hasText(body):
		x.hide(body, undecided)
	}
	x.flushImages()
	if x.match.over || *x.reads < 0 || *x.applies < 0 {
		x.doubt()
	}
}

// document applies what the html and body elements declare: a sheet or an attribute that colors
// or sizes them colors and sizes all the mail holds. shown is false when they hide it all;
// undecided, when they may.
func (x *extractor) document(body *html.Node) (l look, shown, undecided bool) {
	l = x.root
	for _, n := range []*html.Node{body.Parent, body} {
		if n == nil || n.Type != html.ElementNode {
			continue
		}
		if n == body {
			x.links = bodyLinks(n, x.links)
		}
		decls, ok := x.declarations(n)
		if n == body.Parent {
			// The root inherits nothing: its CanvasText is of its own scheme. The canvas lies
			// behind it, of its scheme; in the pane, the interface's surface where the root's
			// scheme is the theme's.
			s := elementScheme(decls, l)
			l.scheme, l.colors, l.bgs = s, inScheme("canvastext", s), canvas(s)
			if x.theme != 0 && s == x.theme {
				l.bgs = x.surface
			}
		}
		next, gone, undecided := applied(decls, l)
		// What the root and the body generate before or after their content may stand over it.
		x.covered = x.covered || x.generatedCovers(n, next)
		if gone || undecided || !ok || hasAttr(n, "hidden") {
			return l, false, undecided
		}
		l = next
		// What runs past the root and the body, the document's own, which nothing follows,
		// runs under nothing.
		l.frame.short = false
		if n == body.Parent {
			l.rem, l.remHi = l.font, l.fontHi // rem is the root element's font size
		}
	}
	return l, true, false
}

// doubt says that something which may hide could not be read: hidden text may remain.
func (x *extractor) doubt() {
	if x.view != nil {
		x.view.unread = true
		return
	}
	x.result.StylesUnevaluated = true
}

// hide takes out a text node, or an element with all it holds, which the reader does not see, or
// may not (undecided): the model does not read it, and the message says so. In a rendering of the
// pane, it is recorded.
func (x *extractor) hide(n *html.Node, undecided bool) {
	if x.view != nil {
		x.view.judge(n, undecided)
		return
	}
	if !hasText(n) {
		return
	}
	x.result.Hidden++
	x.result.StylesUnevaluated = x.result.StylesUnevaluated || undecided
}

// browserLinks are the colors a browser gives a link, not visited and visited: those of its
// scheme.
var browserLinks = []string{"linktext", "visitedtext"}

// bodyLinks are the colors of the links a <body> sets with its attributes, in place of the
// browser's.
func bodyLinks(body *html.Node, browser []string) []string {
	out := slices.Clone(browser)
	for i, name := range []string{"link", "vlink"} {
		if c, ok := legacyColor(attr(body, name)); ok {
			out[i] = hexColor(c)
		}
	}
	return out
}

// hexColor writes a color as CSS reads it.
func hexColor(c color) string {
	b := func(v float64) int { return int(math.Round(math.Max(0, math.Min(1, v)) * 255)) }
	if c.a >= 1 {
		return fmt.Sprintf("#%02x%02x%02x", b(c.r), b(c.g), b(c.b))
	}
	return fmt.Sprintf("#%02x%02x%02x%02x", b(c.r), b(c.g), b(c.b), b(c.a))
}

// found is a stylesheet of the document as found: its text, or the address it loads from; and the
// media query of its element.
type found struct {
	text, href, media string
	link              bool
}

// sheets reads the stylesheets of the document, and files the rules that touch what can hide
// text: those of its <style> elements, those it loads (<link>, @import), and those in <noscript>,
// which a client without scripts reads. A rule with a selector not understood applies, under
// condition, to the elements it may touch (fileWider). A sheet not read in full, and what loads
// from elsewhere than the fonts of Google (fonts.go), leave the whole text undecided.
func (x *extractor) sheets(root *html.Node) {
	var all []found
	metaSeen := false
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch {
			case n.DataAtom == atom.Style:
				// A <style>'s sheet is the text of its children, one after the other.
				var b strings.Builder
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					if c.Type == html.TextNode {
						b.WriteString(c.Data)
					}
				}
				media := ""
				if n.Namespace == "" {
					media = attr(n, "media")
				}
				all = append(all, found{text: b.String(), media: media})
				return
			case n.Namespace != "":
			case n.DataAtom == atom.Link && slices.ContainsFunc(strings.Fields(attr(n, "rel")), func(r string) bool {
				return strings.EqualFold(r, "stylesheet")
			}):
				all = append(all, found{href: attr(n, "href"), media: attr(n, "media"), link: true})
			case n.DataAtom == atom.Meta && !metaSeen:
				switch strings.ToLower(strings.TrimSpace(attr(n, "name"))) {
				case "color-scheme", "supported-color-schemes":
					// The page's schemes: the first <meta> that a browser reads.
					if s, ok := listScheme(strings.ToLower(attr(n, "content")), x.root.prefers, schemeLight); ok {
						metaSeen = true
						x.root = rootLook(x.root.prefers, s)
					}
				}
			case n.DataAtom == atom.Noscript:
				// Read as text by a browser with scripts, as markup by a mail client.
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					if c.Type == html.TextNode {
						nodes, _ := html.ParseFragmentWithOptions(strings.NewReader(c.Data),
							&html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body},
							html.ParseOptionEnableScripting(false))
						for _, f := range nodes {
							walk(f)
						}
					}
				}
				return
			case n.DataAtom == atom.Template:
				return // inert
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	if len(all) == 0 {
		return
	}
	// In a rendering of the reading pane, the sheets but the mail's are the pane's own.
	type read struct {
		rules []*sheetRule
		page  bool
	}
	var sheets []read
	tokens := maxTokens
	for _, f := range all {
		var rules []*sheetRule
		switch {
		case f.link && strings.TrimSpace(f.href) == "":
			continue // loads nothing
		case f.link:
			rules = x.load(f.href, 0, &tokens)
		default:
			var complete bool
			rules, complete = readSheet(f.text, &tokens)
			if !complete {
				// What the part not read hides is not known: the whole text is undecided.
				x.blind = true
			}
		}
		if strings.TrimSpace(f.media) != "" {
			rules = []*sheetRule{{at: "@media", prelude: f.media, rules: rules}}
		}
		sheets = append(sheets, read{rules, x.pane && (f.link || f.text != x.mailSheet)})
	}
	// What the sheets load and define, before their rules: keyframes and fonts apply wherever
	// they lie.
	for _, s := range sheets {
		x.defined(s.rules, 0, &tokens)
	}
	x.index, x.generated = map[string][]*rule{}, map[string][]*rule{}
	for _, s := range sheets {
		x.file(s.rules, false, s.page)
	}
}

// defined reads what rules define for the whole document, and what they import: keyframes, font
// faces, and the sheets of @import, whose rules are added to theirs.
func (x *extractor) defined(rules []*sheetRule, depth int, tokens *int) {
	for _, r := range rules {
		switch r.at {
		case "":
		case "@keyframes", "@-webkit-keyframes", "@-moz-keyframes", "@-o-keyframes":
			x.keyframes = true
		case "@font-face":
			x.fontFace(r.decls)
		case "@counter-style":
			// A marker of any symbols, under a name a list may give, even a known one's: not
			// followed.
			x.blind = true
		case "@import":
			href, media := importOf(r.prelude)
			r.rules = x.load(href, depth+1, tokens)
			if r.at, r.prelude = "@media", media; media == "" {
				r.prelude = "all"
			}
			x.defined(r.rules, depth+1, tokens)
		default:
			x.defined(r.rules, depth, tokens)
		}
	}
}

// file files the rules that touch what can hide text. cond: they apply under a condition this
// package does not decide; page: they are the reading pane's own.
func (x *extractor) file(rules []*sheetRule, cond, page bool) {
	for _, r := range rules {
		switch r.at {
		case "":
		case "@media":
			if applies, maybe := x.media(r.prelude); applies {
				x.file(r.rules, cond || maybe, page)
			}
			continue
		case "@font-face":
			continue
		default:
			// @supports, @layer, @container, @scope, @starting-style, and those not known: they
			// may apply or not.
			x.file(r.rules, true, page)
			continue
		}
		var decls []decl
		for _, d := range r.decls {
			nd, ok := x.newDecl(d.prop, d.value)
			if !ok {
				continue
			}
			if d.important {
				nd.weight = importantWeight
			}
			nd.memo = &memo{left: x.reads}
			nd.cond = nd.cond || cond || r.approx
			decls = append(decls, nd)
		}
		decls = lastAlls(decls)
		x.displays = x.displays || slices.ContainsFunc(decls, shows)
		widen := widening(r.decls)
		if len(decls) == 0 && !widen {
			continue
		}
		for _, s := range r.selectors {
			if base, pseudo, ok := generated(s); ok {
				// Generated content, the first line or letter of an element: of a width this
				// package does not follow, it widens the element's lines. What the first line or
				// letter declares may apply to the element's text: all of it, under condition.
				if (pseudo == "first-line" || pseudo == "first-letter") && len(decls) > 0 {
					x.fileWider(base, decls)
				}
				if (pseudo == "before" || pseudo == "after") && len(decls) > 0 && !page {
					x.fileGenerated(base, pseudo, decls)
				}
				if pseudo == "marker" && (len(decls) > 0 || widen) && !page {
					x.fileMarker(base)
				}
				if !widen {
					continue
				}
				sel, ok := parseSelector(base)
				if !ok {
					// Of the pane's own, for what the pane adds (TestPaneRulesRead).
					x.widens = x.widens || !page
					continue
				}
				k := strings.ToLower(sel.key())
				x.index[k] = append(x.index[k], &rule{sel: &sel, decls: []decl{{prop: "-widens", value: pseudo}}})
				continue
			}
			sel, ok := parseSelector(s)
			if !ok {
				if page {
					// The pane's own rules that this package does not read are for what the
					// pane adds, never for the mail's elements (TestPaneRulesRead).
					continue
				}
				if len(decls) > 0 {
					x.fileWider(s, decls)
				}
				// Of elements not known, the lines may be wider than read.
				x.widens = x.widens || widen
				continue
			}
			if len(decls) == 0 {
				continue
			}
			// Filed in lower case: ids and classes match in any case (quirks mode).
			k := strings.ToLower(sel.key())
			x.index[k] = append(x.index[k], &rule{sel: &sel, decls: decls, page: page, weight: sel.specificity()})
		}
	}
}

// fileWider files a rule of the mail whose selector this package does not read in full, for the
// elements it may touch: those of its selector without the pseudo-classes not read (parseWider),
// and more. Its declarations are under condition, of a specificity that may be any: they may
// apply, never leave out another one, nor are left out by one of the mail; of those that compete,
// the one that hides wins. A selector not read even so leaves the whole text undecided.
func (x *extractor) fileWider(s string, decls []decl) {
	sel, ok := parseWider(s)
	if !ok {
		x.blind = true
		return
	}
	wider := make([]decl, len(decls))
	for i, d := range decls {
		d.cond = true
		wider[i] = d
	}
	k := strings.ToLower(sel.key())
	x.index[k] = append(x.index[k], &rule{sel: &sel, decls: wider, weight: anySpecificity})
}

// fileGenerated files a rule of the mail for the box it generates before or after the content of
// the elements of its selector: a box of its own, which may be placed, or paint past itself, as an
// element's may (generatedCovers). A selector not read in full is widened (parseWider), its
// declarations under condition, of a specificity that may be any; one not read even so leaves the
// whole text undecided.
func (x *extractor) fileGenerated(base, pseudo string, decls []decl) {
	sel, ok := parseSelector(base)
	weight := sel.specificity()
	if !ok {
		if sel, ok = parseWider(base); !ok {
			x.blind = true
			return
		}
		decls, weight = slices.Clone(decls), anySpecificity
		for i := range decls {
			decls[i].cond = true
		}
	}
	k := pseudo + " " + strings.ToLower(sel.key())
	x.generated[k] = append(x.generated[k], &rule{sel: &sel, decls: decls, weight: weight})
}

// anySpecificity is the weight of a selector whose specificity may be any (bounds).
const anySpecificity = 0xffffff

// newDecl builds a declaration of the document: what animates is kept only where it has
// keyframes, and the families of a font that are not read leave its text undecided (fonts.go).
func (x *extractor) newDecl(prop, value string) (decl, bool) {
	d, ok := newDecl(prop, value)
	switch {
	case !ok:
	case d.prop == "animation" || d.prop == "animation-name":
		ok = x.keyframes
	case d.prop == "font" || d.prop == "font-family":
		d.filled = d.filled || x.unreadFont(d.prop, d.value)
	}
	return d, ok
}

// media says whether a media query list applies to the rendering: never, always, or maybe under
// a condition this package does not decide. Print and speech never apply; a screen of any size
// always does; the scheme the reader prefers applies where the rendering knows it.
func (x *extractor) media(prelude string) (applies, maybe bool) {
	maybe = true
	applies = false
	for q := range strings.SplitSeq(strings.ToLower(unescape(prelude)), ",") {
		q = strings.Join(strings.Fields(q), " ")
		spaces := strings.NewReplacer("( ", "(", " )", ")", " :", ":", ": ", ":")
		q = spaces.Replace(spaces.Replace(q)) // ( a : b ): twice
		switch q {
		case "", "all", "screen", "only all", "only screen":
			return true, false
		case "print", "only print", "speech", "only speech":
			continue
		}
		scheme := q
		for _, p := range []string{"only screen and ", "screen and ", "only all and ", "all and "} {
			scheme = strings.TrimPrefix(scheme, p)
		}
		switch {
		case scheme == "(prefers-color-scheme:light)" && x.root.prefers == schemeLight,
			scheme == "(prefers-color-scheme:dark)" && x.root.prefers == schemeDark:
			return true, false
		case scheme == "(prefers-color-scheme:light)" && x.root.prefers == schemeDark,
			scheme == "(prefers-color-scheme:dark)" && x.root.prefers == schemeLight:
			continue
		}
		applies = true
	}
	return applies, maybe
}

// fileMarker files a rule of the mail on the marker of the elements base selects: a marker the
// mail draws (box.go). A selector not read in full is widened (parseWider): the marker may be of
// more elements than it is. One not read even so leaves the whole text undecided.
func (x *extractor) fileMarker(base string) {
	sel, ok := parseSelector(base)
	if !ok {
		if sel, ok = parseWider(base); !ok {
			x.blind = true
			return
		}
	}
	k := strings.ToLower(sel.key())
	x.index[k] = append(x.index[k], &rule{sel: &sel, decls: []decl{{prop: "-marker", value: "marker"}}})
}

// generated splits a selector of generated content, or of the first line or letter of an element:
// the selector of the element, and the pseudo-element.
func generated(s string) (base, pseudo string, ok bool) {
	t := strings.TrimSpace(s)
	for _, p := range []string{"before", "after", "marker", "first-line", "first-letter"} {
		for _, sep := range []string{"::", ":"} {
			n := len(sep) + len(p)
			if len(t) < n || !strings.EqualFold(t[len(t)-n:], sep+p) {
				continue
			}
			base = t[:len(t)-n]
			if strings.TrimSpace(base) == "" || strings.ContainsAny(base[len(base)-1:], " \t\n\r\f>+~") {
				base += "*" // ::before, div ::before: of any element
			}
			return base, p, true
		}
	}
	return "", "", false
}

// widening says whether declarations may widen the lines of what they apply to, or put content
// in them: anything but colors, decorations, vertical spacing, and the like.
func widening(decls []sheetDecl) bool {
	for _, d := range decls {
		p := strings.ToLower(strings.TrimSpace(unescape(d.prop)))
		if q, ok := prefixed[p]; ok {
			p = q
		}
		v := strings.ToLower(strings.TrimSpace(d.value))
		switch {
		case narrowing[p], strings.HasPrefix(p, "mso-"), strings.HasPrefix(p, "background"),
			strings.HasPrefix(p, "transition"), strings.HasPrefix(p, "animation"), strings.HasPrefix(p, "outline"),
			strings.HasPrefix(p, "text-decoration"),
			strings.HasPrefix(p, "border") && (strings.HasSuffix(p, "-color") || strings.HasSuffix(p, "-style") ||
				strings.Contains(p, "radius")):
		case p == "content" && (v == "none" || v == "normal" || v == `""` || v == "''"):
		default:
			return true
		}
	}
	return false
}

// narrowing are the properties that leave the width of the lines as it is.
var narrowing = map[string]bool{
	"color": true, "opacity": true, "visibility": true, "cursor": true, "filter": true, "box-shadow": true,
	"text-shadow": true, "vertical-align": true, "line-height": true, "height": true, "min-height": true,
	"max-height": true, "margin-top": true, "margin-bottom": true, "padding-top": true, "padding-bottom": true,
	"font-weight": true, "font-style": true, "text-align": true, "-webkit-text-fill-color": true,
	"-webkit-text-stroke": true, "-webkit-text-stroke-color": true, "-webkit-text-stroke-width": true,
	"z-index": true, "mix-blend-mode": true, "display": true, "clear": true, "pointer-events": true,
	"user-select": true, "-webkit-font-smoothing": true, "-moz-osx-font-smoothing": true, "caret-color": true,
	"accent-color": true, "fill": true, "stroke": true, "will-change": true,
}

// declarations gathers what applies to an element: the rules that match it, its style attribute,
// and the presentational attributes that hide. ok is false when its style cannot be read.
func (x *extractor) declarations(n *html.Node) (out []decl, ok bool) {
	if x.index != nil {
		// Past the budget of the selectors, the elements after are undecided at once: going
		// through their rules again would cost what the budget bounds, once per element.
		if x.match.over {
			return []decl{spent}, true
		}
		for _, k := range ruleKeys(n) {
			for _, r := range x.index[k] {
				if may, sure := x.match.matches(r.sel, n); may {
					// A rule of many declarations may apply to every element: past the budget,
					// the element is undecided. The pane's own rules, few and short, do not count.
					if !r.page {
						if *x.applies -= len(r.decls); *x.applies < 0 {
							return []decl{spent}, true
						}
					}
					for _, d := range r.decls {
						// Matched in quirks mode only: it applies there, and nowhere else.
						d.page, d.weight, d.cond = r.page, d.weight|r.weight, d.cond || !sure
						out = append(out, d)
					}
				}
			}
		}
		// Past the budget of the selectors, a rule that hides is no longer matched: the element
		// evaluated when it runs out is undecided, and its text left out.
		if x.match.over {
			return []decl{spent}, true
		}
	}
	inline, ok := inlineDecls(attr(n, "style"))
	inline = slices.DeleteFunc(inline, func(d decl) bool { return !x.keyframes && (d.prop == "animation" || d.prop == "animation-name") })
	for i := range inline {
		inline[i].weight |= inlineWeight
		if d := inline[i]; d.prop == "font" || d.prop == "font-family" {
			inline[i].filled = d.filled || x.unreadFont(d.prop, d.value)
		}
	}
	inline = lastAlls(inline)
	// What all puts on each property counts in the budget, before it is put; an element it does
	// not reach does not count.
	if grown := allGrowth(out) + allGrowth(inline); grown > 0 {
		if *x.applies -= grown; *x.applies < 0 {
			return []decl{spent}, true
		}
	}
	out, inline = resets(out), resets(inline)
	x.work += len(out) + len(inline)
	out, inline = overridden(out, inline)
	out, inline = weighed(out, inline)
	hs := x.hints(n)
	out = absent(hs, out, inline)
	ps, out := presentational(n, out, inline)
	return yields(append(append(append(hs, ps...), out...), inline...)), ok
}

// ruleKeys are the keys a rule that may match an element is filed under, in lower case: ids and
// classes may match in any case (quirks mode). HTML splits class on ASCII white space only.
func ruleKeys(n *html.Node) []string {
	keys := []string{strings.ToLower(n.Data), "*"}
	if id := attr(n, "id"); id != "" {
		keys = append(keys, "#"+strings.ToLower(id))
	}
	for _, c := range strings.FieldsFunc(attr(n, "class"), htmlSpace) {
		keys = append(keys, "."+strings.ToLower(c))
	}
	return keys
}

// generatedCovers says whether a box generated before or after an element's content may stand over
// text it does not hold, as an element's box may (box.go, overlays): placed, painting past itself,
// or with lines lower than its letters. A pseudo-element without content generates no box.
func (x *extractor) generatedCovers(n *html.Node, l look) bool {
	if len(x.generated) == 0 {
		return false
	}
	for _, p := range []string{"before", "after"} {
		ds := x.generatedDecls(n, p)
		if !slices.ContainsFunc(ds, generates) {
			continue
		}
		g, _, _ := applied(ds, l)
		if g.frame.overlays || tight(g) || g.ownFont && len(x.unreadFonts) > 0 {
			return true
		}
	}
	return false
}

// generatedDecls gathers what the mail's rules put on the box an element generates before or after
// its content, weighed as an element's declarations, within the same budgets.
func (x *extractor) generatedDecls(n *html.Node, pseudo string) []decl {
	var out []decl
	for _, k := range ruleKeys(n) {
		for _, r := range x.generated[pseudo+" "+k] {
			// A rule matched in quirks mode only counts as matched: here, a declaration that
			// generates content makes a box, and none overrides another.
			if may, _ := x.match.matches(r.sel, n); !may {
				continue
			}
			if *x.applies -= len(r.decls); *x.applies < 0 {
				return []decl{spent}
			}
			for _, d := range r.decls {
				d.weight |= r.weight
				out = append(out, d)
			}
		}
	}
	if x.match.over {
		return []decl{spent}
	}
	if grown := allGrowth(out); grown > 0 {
		if *x.applies -= grown; *x.applies < 0 {
			return []decl{spent}
		}
	}
	out = resets(out)
	x.work += len(out)
	out, _ = weighed(out, nil)
	return out
}

// generates says whether a declaration may give a pseudo-element content, and so a box: content
// other than none or normal, or a value not read.
func generates(d decl) bool {
	return d.filled || d.prop == "content" && d.value != "none" && d.value != "normal" && !wide(d.value)
}

// overridden leaves out the declarations that one of the other origin overrides, the pane's own
// and the mail's: of the same property or of its shorthand, that applies whatever the
// conditions, of a weight above; or as high, the mail's, whose sheet comes after the pane's. Of
// the pane's own rules of a weight as high, the order is not kept: both stay, either may apply.
// The mail's own declarations are weighed between them next (weighed).
func overridden(rules, inline []decl) ([]decl, []decl) {
	if !slices.ContainsFunc(rules, func(d decl) bool { return d.page }) {
		return rules, inline
	}
	// The highest weight that applies whatever the conditions, by property and by origin, plus one:
	// 0 is none. An element may hold many declarations; each is weighed once against these.
	page, mail := map[string]uint64{}, map[string]uint64{}
	for _, ds := range [][]decl{rules, inline} {
		for _, d := range ds {
			if d.cond || d.stand || !overrides(d) {
				continue
			}
			m := mail
			if d.page {
				m = page
			}
			lo, _ := bounds(d.weight)
			m[d.prop] = max(m[d.prop], lo+1)
		}
	}
	keep := func(ds []decl) []decl {
		var out []decl
		for _, p := range ds {
			_, hi := bounds(p.weight)
			w, over := hi+1, false
			for _, a := range covering(p.prop) {
				if p.page {
					over = over || page[a] > w || mail[a] >= w
				} else {
					over = over || page[a] > w
				}
			}
			if !over {
				out = append(out, p)
			}
		}
		return out
	}
	return keep(rules), keep(inline)
}

// weighed leaves out the mail's declarations that another of the mail's overrides whatever the
// conditions: of the same property or of its shorthand, of a weight above, which is importance,
// then the style attribute, then the specificity of the rule, exact for each selector this package
// reads, within what every engine counts alike (bounds). Of a weight as high, the order of the
// sheets is not kept: both stay, either may apply. A
// declaration under a condition neither leaves one out nor is left out: its weight may not be the
// cascade's (an important one of a layer wins over one outside it; a nested rule's selector is
// widened). A background shorthand whose color a background-color of a weight above overrides
// keeps its layers. A declaration whose value its property may not take overrides none (validity.go).
func weighed(rules, inline []decl) ([]decl, []decl) {
	sure := func(d decl) bool { return !d.cond && !d.stand && !d.page && !d.ua }
	// The highest weight of each property that applies whatever the conditions, plus one.
	var top map[string]uint64
	for _, ds := range [][]decl{rules, inline} {
		for _, d := range ds {
			if sure(d) && overrides(d) {
				if top == nil {
					top = map[string]uint64{}
				}
				lo, _ := bounds(d.weight)
				top[d.prop] = max(top[d.prop], lo+1)
			}
		}
	}
	if len(top) < 1 {
		return rules, inline
	}
	keep := func(ds []decl) []decl {
		var out []decl
		for _, d := range ds {
			_, hi := bounds(d.weight)
			w, over := hi+1, false
			if sure(d) {
				for _, a := range covering(d.prop) {
					over = over || top[a] > w
				}
				if d.prop == "background" && top["background-color"] > w {
					d.colorOver = true
				}
			}
			if !over {
				out = append(out, d)
			}
		}
		return out
	}
	return keep(rules), keep(inline)
}

// bounds are the lowest and the highest weight a declaration may have in a browser. Of a selector
// that counts up to 254 ids, classes and types each, every engine counts the same: its weight.
// Past that, engines differ: WebKit stops each count at 255, Gecko goes on to 1023, neither carries
// over to the next. From the first count past it down, its specificity is then any; its importance,
// its origin and the counts above are known.
func bounds(w uint32) (lo, hi uint64) {
	for _, m := range []uint32{0xff0000, 0xff00, 0xff} {
		if w&m == m {
			low := m | (m - 1)
			return uint64(w &^ low), uint64(w | low)
		}
	}
	return uint64(w), uint64(w)
}

// shorthands are the shorthands this package reads, each with the properties it reads that the
// shorthand sets in each engine that takes them, as their computed values show: a declaration of
// the shorthand overrides theirs. One that sets the four sides sets their logical names too,
// whatever the writing mode. A name that starts as a shorthand's does not make it one: transform
// does not set transform-origin, nor flex flex-direction, nor overflow overflow-wrap.
var shorthands = map[string][]string{
	"animation":           {"animation-name"},
	"-webkit-text-stroke": {"-webkit-text-stroke-width"},
	"background": {"background-clip", "background-color", "background-image", "background-repeat",
		"background-size"},
	"border": {"border-block", "border-block-end", "border-block-end-style", "border-block-end-width",
		"border-block-start", "border-block-start-style", "border-block-start-width", "border-block-style",
		"border-block-width", "border-bottom", "border-bottom-style", "border-bottom-width", "border-image",
		"border-image-outset", "border-inline", "border-inline-end", "border-inline-end-style",
		"border-inline-end-width", "border-inline-start", "border-inline-start-style",
		"border-inline-start-width", "border-inline-style", "border-inline-width", "border-left",
		"border-left-style", "border-left-width", "border-right", "border-right-style", "border-right-width",
		"border-style", "border-top", "border-top-style", "border-top-width", "border-width"},
	"border-block": {"border-block-end", "border-block-end-style", "border-block-end-width", "border-block-start",
		"border-block-start-style", "border-block-start-width", "border-block-style", "border-block-width"},
	"border-block-end":   {"border-block-end-style", "border-block-end-width"},
	"border-block-start": {"border-block-start-style", "border-block-start-width"},
	"border-block-style": {"border-block-end-style", "border-block-start-style"},
	"border-block-width": {"border-block-end-width", "border-block-start-width"},
	"border-bottom":      {"border-bottom-style", "border-bottom-width"},
	"border-image":       {"border-image-outset"},
	"border-inline": {"border-inline-end", "border-inline-end-style", "border-inline-end-width",
		"border-inline-start", "border-inline-start-style", "border-inline-start-width", "border-inline-style",
		"border-inline-width"},
	"border-inline-end":   {"border-inline-end-style", "border-inline-end-width"},
	"border-inline-start": {"border-inline-start-style", "border-inline-start-width"},
	"border-inline-style": {"border-inline-end-style", "border-inline-start-style"},
	"border-inline-width": {"border-inline-end-width", "border-inline-start-width"},
	"border-left":         {"border-left-style", "border-left-width"},
	"border-right":        {"border-right-style", "border-right-width"},
	"border-style": {"border-block-end-style", "border-block-start-style", "border-block-style",
		"border-bottom-style", "border-inline-end-style", "border-inline-start-style", "border-inline-style",
		"border-left-style", "border-right-style", "border-top-style"},
	"border-top": {"border-top-style", "border-top-width"},
	"border-width": {"border-block-end-width", "border-block-start-width", "border-block-width",
		"border-bottom-width", "border-inline-end-width", "border-inline-start-width", "border-inline-width",
		"border-left-width", "border-right-width", "border-top-width"},
	"columns":   {"column-count", "column-width"},
	"flex":      {"flex-basis", "flex-shrink"},
	"flex-flow": {"flex-direction", "flex-wrap"},
	"font": {"font-family", "font-feature-settings", "font-language-override", "font-size", "font-size-adjust",
		"font-stretch", "font-variant", "font-variant-alternates", "font-variant-caps", "font-variant-east-asian",
		"font-variant-ligatures", "font-variant-numeric", "font-variant-position", "font-variation-settings",
		"font-width", "line-height"},
	"font-variant": {"font-variant-alternates", "font-variant-caps", "font-variant-east-asian",
		"font-variant-ligatures", "font-variant-numeric", "font-variant-position"},
	"inset": {"bottom", "inset-block", "inset-block-end", "inset-block-start", "inset-inline", "inset-inline-end",
		"inset-inline-start", "left", "right", "top"},
	"inset-block":  {"inset-block-end", "inset-block-start"},
	"inset-inline": {"inset-inline-end", "inset-inline-start"},
	"list-style":   {"list-style-image", "list-style-position", "list-style-type"},
	"margin": {"margin-block", "margin-block-end", "margin-block-start", "margin-bottom", "margin-inline",
		"margin-inline-end", "margin-inline-start", "margin-left", "margin-right", "margin-top"},
	"margin-block":  {"margin-block-end", "margin-block-start"},
	"margin-inline": {"margin-inline-end", "margin-inline-start"},
	"mask":          {"mask-border", "mask-border-source", "mask-image"},
	"mask-border":   {"mask-border-source"},
	"offset":        {"offset-path"},
	"outline":       {"outline-style"},
	"overflow":      {"overflow-block", "overflow-inline", "overflow-x", "overflow-y"},
	"padding": {"padding-block", "padding-block-end", "padding-block-start", "padding-bottom", "padding-inline",
		"padding-inline-end", "padding-inline-start", "padding-left", "padding-right", "padding-top"},
	"padding-block":   {"padding-block-end", "padding-block-start"},
	"padding-inline":  {"padding-inline-end", "padding-inline-start"},
	"place-content":   {"align-content", "justify-content"},
	"place-items":     {"align-items", "justify-items"},
	"place-self":      {"align-self", "justify-self"},
	"text-decoration": {"text-decoration-line", "text-decoration-thickness"},
	"text-wrap":       {"text-wrap-mode"},
	"transform-origin": {"-webkit-transform-origin-x", "-webkit-transform-origin-y", "-webkit-transform-origin-z",
		"transform-origin-x", "transform-origin-y", "transform-origin-z"},
	"white-space": {"text-wrap-mode", "white-space-collapse"},
}

// setBy are, of each property, the shorthands that set it (shorthands).
var setBy = func() map[string][]string {
	m := map[string][]string{}
	for s, ps := range shorthands {
		for _, p := range ps {
			m[p] = append(m[p], s)
		}
	}
	for _, ss := range m {
		slices.Sort(ss)
	}
	return m
}()

// covering are the properties that cover b (covers): b itself and the shorthands that set it. A
// property no shorthand sets is covered by itself alone.
func covering(b string) []string {
	return append([]string{b}, setBy[b]...)
}

// covers says whether a declaration of property a sets all that one of b does: the same, or a
// shorthand that sets it.
func covers(a, b string) bool {
	return a == b || slices.Contains(setBy[b], a)
}

// yields leaves out the browser's colors (of a link, of <mark>) that a declaration of the mail or
// of the pane overrides, whatever the conditions; under conditions only, absent has made them one
// of the values.
func yields(ds []decl) []decl {
	if !slices.ContainsFunc(ds, func(d decl) bool { return d.ua && uaColors[d.prop] }) {
		return ds
	}
	var out []decl
	for _, u := range ds {
		over := func(d decl) bool { return !d.ua && !d.cond && !d.stand && covers(d.prop, u.prop) }
		if !u.ua || !uaColors[u.prop] || !slices.ContainsFunc(ds, over) {
			out = append(out, u)
		}
	}
	return out
}

// uaColors are the colors the browser gives some elements, which yields weighs.
var uaColors = map[string]bool{"color": true, "background-color": true}

// resets puts the value of all on each property it resets: every one read but direction and
// unicode-bidi. It is one of the values of each. all takes only the keywords every property
// takes: a browser drops another value. One filled in elsewhere is kept as it is, undecided.
func resets(ds []decl) []decl {
	if !slices.ContainsFunc(ds, func(d decl) bool { return d.prop == "all" }) {
		return ds
	}
	var out []decl
	for _, d := range ds {
		switch {
		case d.prop != "all" || d.filled:
			out = append(out, d)
		case wide(d.value):
			for _, p := range allResets() {
				// Not the sheet's memo: a reading is the property's.
				out = append(out, decl{prop: p, value: d.value, cond: d.cond, page: d.page, weight: d.weight})
			}
		}
	}
	return out
}

// lastAlls takes out of one block of declarations (a rule, a style attribute: in the order written)
// each all that a later one overrides whole: of a value every property takes (a value filled in
// elsewhere is none of those keywords), not under a condition, of a weight as high or higher. Each all puts its value on every
// property it resets: thousands of them on one element would weigh that many times each property
// .
func lastAlls(ds []decl) []decl {
	covered, n := int64(-1), 0
	for _, d := range ds {
		if d.prop == "all" {
			n++
		}
	}
	if n < 2 {
		return ds
	}
	drop := make([]bool, len(ds))
	for i := len(ds) - 1; i >= 0; i-- {
		d := ds[i]
		if d.prop != "all" {
			continue
		}
		if int64(d.weight) <= covered {
			drop[i] = true
			continue
		}
		if !d.cond && wide(d.value) {
			covered = int64(d.weight)
		}
	}
	out := ds[:0:0]
	for i, d := range ds {
		if !drop[i] {
			out = append(out, d)
		}
	}
	return out
}

// allGrowth is how many declarations resets adds to ds: each all of a value it puts becomes one per
// property it resets.
func allGrowth(ds []decl) int {
	n := 0
	for _, d := range ds {
		if d.prop == "all" && !d.filled && wide(d.value) {
			n += len(allResets()) - 1
		}
	}
	return n
}

// allResets are the properties read that all resets, in order.
var allResets = sync.OnceValue(func() []string {
	var ps []string
	for p := range relevant {
		// contain-intrinsic-* and container-type: all gives them their initial value, which sizes
		// no box apart and contains none, as if it did not reach them (widens, box.go). -replaced
		// is this package's own mark (newDecl): all leaves an inline box inline.
		if p != "all" && p != "direction" && p != "unicode-bidi" && !strings.HasPrefix(p, "contain-intrinsic-") &&
			!strings.HasPrefix(p, "container") && p != "-replaced" {
			ps = append(ps, p)
		}
	}
	slices.Sort(ps)
	return ps
})

// absent adds to the rules' declarations what the element has where those of a property apply
// only under a media query the pane may not meet: the markup's value of the property, else what
// it inherits or its initial value (unset). The value that hides wins among them all. revert
// gives back the markup's value, as the absence of a declaration does. ua is cleared on the
// hints that then count as a declaration.
func absent(hints, rules, inline []decl) []decl {
	type state struct{ cond, plain, revert bool }
	var props map[string]*state
	note := func(d decl) {
		if props == nil {
			props = map[string]*state{}
		}
		s := props[d.prop]
		if s == nil {
			s = &state{}
			props[d.prop] = s
		}
		s.cond, s.plain = s.cond || d.cond, s.plain || !d.cond
		s.revert = s.revert || d.value == "revert" || d.value == "revert-layer"
	}
	for _, d := range rules {
		note(d)
	}
	for _, d := range inline {
		note(d)
	}
	if props == nil {
		return rules
	}
	marked := map[string]bool{}
	for i, h := range hints {
		if s := props[h.prop]; h.ua && s != nil && (s.revert || s.cond && !s.plain) {
			hints[i].ua, hints[i].cond = false, true
			marked[h.prop] = true
		}
	}
	n := len(rules)
	for _, d := range slices.Concat(rules[:n], inline) {
		if s := props[d.prop]; s.cond && !s.plain && !marked[d.prop] {
			marked[d.prop] = true
			rules = append(rules, decl{prop: d.prop, value: "unset", cond: true, stand: true}) // the caller's own slice
		}
	}
	return rules
}

// pushedOff is how far the boxes at or above a text may push its lines from the side they start
// from before it leaves the pane: the length of one offset that takes an element out (offsets).
const pushedOff = 1000

// workStep is how many declarations weighed make one more look at the deadline, between the looks
// every 1024 nodes.
const workStep = 1 << 16

// deadline says whether ctx is done, and starts the count of the work again.
func (x *extractor) deadline() bool {
	x.work = 0
	return x.ctx.Err() != nil
}

// spent stands for the declarations of an element past the budget: filled in elsewhere, it reads
// as undecided.
var spent = decl{prop: "spent", filled: true}

// hints are what an element's markup says of its style, under any rule: the dir attribute, the
// face of a <font>, the smaller size of <small>, <sub> and <sup>, the override of <bdo>; and what
// the browser gives it, which any declaration of the property overrides: the colors of a link and
// of <mark>, sizes, display, indents.
func (x *extractor) hints(n *html.Node) []decl {
	var out []decl
	if v := strings.ToLower(strings.TrimSpace(attr(n, "dir"))); v != "" {
		out = append(out, decl{prop: "dir", value: v})
	}
	switch n.DataAtom {
	case atom.Font:
		if v := attr(n, "face"); v != "" {
			v = strings.ToLower(v)
			out = append(out, decl{prop: "font-family", value: v, filled: x.unreadFont("font-family", v)})
		}
	case atom.Small, atom.Sub, atom.Sup:
		out = append(out, decl{prop: "font-size", value: "smaller"})
	case atom.Bdo:
		out = append(out, decl{prop: "unicode-bidi", value: "bidi-override"})
	case atom.A, atom.Area:
		// Visited or not, the reader's browser says: either color may be the link's.
		if hasAttr(n, "href") {
			for _, c := range x.links {
				out = append(out, decl{prop: "color", value: c, ua: true, schemed: schemed(c), system: systemOf(c)})
			}
		}
	case atom.Mark:
		out = append(out, decl{prop: "background-color", value: "#ffff00", ua: true},
			decl{prop: "color", value: "#000000", ua: true})
	}
	// The sizes the markup gives, which any declaration of font-size overrides: they widen the
	// lines.
	if v, ok := uaSizes[n.DataAtom]; ok {
		out = append(out, decl{prop: "font-size", value: v, ua: true})
	}
	if n.DataAtom == atom.Font {
		if v, ok := fontSizeAttr(attr(n, "size")); ok {
			out = append(out, decl{prop: "font-size", value: v, ua: true})
		}
	}
	// How the markup lays the element out, which any declaration of the same property overrides:
	// its display, the lines of <pre> and of a nowrap cell, a width attribute.
	switch {
	case n.DataAtom == atom.Td || n.DataAtom == atom.Th:
		out = append(out, decl{prop: "display", value: "table-cell", ua: true})
		if hasAttr(n, "nowrap") {
			out = append(out, decl{prop: "white-space", value: "nowrap", ua: true})
		}
	case n.DataAtom == atom.Table:
		out = append(out, decl{prop: "display", value: "table", ua: true})
	case n.DataAtom == atom.Li:
		out = append(out, decl{prop: "display", value: "list-item", ua: true})
	case n.DataAtom == atom.Button:
		out = append(out, decl{prop: "display", value: "inline-block", ua: true}) // its width holds
	case n.DataAtom == atom.Marquee:
		// A box in the line whose width holds, and that clips the text it moves.
		out = append(out, decl{prop: "display", value: "inline-block", ua: true},
			decl{prop: "overflow", value: "hidden", ua: true})
	case !uaBlocks[n.DataAtom]:
		out = append(out, decl{prop: "display", value: "inline", ua: true})
	}
	if n.DataAtom == atom.Pre {
		out = append(out, decl{prop: "white-space", value: "pre", ua: true})
	}
	switch {
	case n.DataAtom == atom.Q:
		out = append(out, decl{prop: "-widens", value: "quotes"}) // of any text the quotes property sets
	case n.DataAtom == atom.Img:
		out = append(out, decl{prop: "-replaced", value: "img"}) // its width holds, laid inline or not
	case n.DataAtom == atom.Video || n.DataAtom == atom.Audio || n.DataAtom == atom.Canvas ||
		n.DataAtom == atom.Meter || n.DataAtom == atom.Progress:
		// A box of its own, as an image: a video draws its poster, a gauge and a player are drawn
		// by the browser, and what they hold is not shown.
		out = append(out, decl{prop: "-replaced", value: "media"})
	case n.DataAtom == atom.Table && strings.EqualFold(strings.TrimSpace(attr(n, "align")), "right"):
		out = append(out, decl{prop: "float", value: "right", ua: true})
	}
	// The indents of lists and quotes (the pane's own for <blockquote>): less room for the lines.
	if v, ok := uaIndents[n.DataAtom]; ok {
		out = append(out, decl{prop: "padding", value: v, ua: true})
	}
	if widthAttributes[n.DataAtom] {
		if v, ok := dimension(attr(n, "width")); ok {
			out = append(out, decl{prop: "width", value: v, ua: true})
		}
	}
	// HTML maps a marquee's height attribute to its height, as its width to its width.
	if n.DataAtom == atom.Marquee {
		if v, ok := dimension(attr(n, "height")); ok {
			out = append(out, decl{prop: "height", value: v, ua: true})
		}
	}
	return out
}

var uaSizes = map[atom.Atom]string{
	atom.H1: "2em", atom.H2: "1.5em", atom.H3: "1.17em", atom.H5: "0.83em", atom.H6: "0.67em", atom.Big: "larger",
}

// fontSizeAttr reads the size attribute of <font> as HTML does: 1 to 7, or more or less than 3.
func fontSizeAttr(v string) (string, bool) {
	v = strings.TrimLeft(v, " \t\n\r\f")
	sign := byte(0)
	if v != "" && (v[0] == '+' || v[0] == '-') {
		sign, v = v[0], v[1:]
	}
	end := 0
	for end < len(v) && v[end] >= '0' && v[end] <= '9' {
		end++
	}
	if end == 0 {
		return "", false
	}
	n := 0
	for _, c := range v[:min(end, 3)] {
		n = n*10 + int(c-'0')
	}
	if end > 3 {
		n = 999
	}
	switch sign {
	case '+':
		n = 3 + n
	case '-':
		n = 3 - n
	}
	return []string{"x-small", "x-small", "small", "medium", "large", "x-large", "xx-large", "xxx-large"}[max(1, min(n, 7))], true
}

// uaIndents are the browser's indents, as paddings: the margins of <blockquote> and <figure>,
// which the pane's own sheet sets otherwise for <blockquote>.
var uaIndents = map[atom.Atom]string{
	atom.Ul: "0 0 0 40px", atom.Ol: "0 0 0 40px", atom.Dd: "0 0 0 40px", atom.Figure: "0 40px",
	atom.Blockquote: "0 40px", atom.Menu: "0 0 0 40px", atom.Dir: "0 0 0 40px",
}

// dimension reads a width attribute as HTML does: its leading number, in pixels, or a
// percentage.
func dimension(v string) (string, bool) {
	v = strings.TrimLeft(v, " \t\n\r\f")
	end := 0
	for end < len(v) && (v[end] >= '0' && v[end] <= '9' || v[end] == '.') {
		end++
	}
	if end == 0 || strings.Count(v[:end], ".") > 1 {
		return "", false
	}
	if end < len(v) && v[end] == '%' {
		return v[:end] + "%", true
	}
	return v[:end] + "px", true
}

func (x *extractor) children(n *html.Node, l look) {
	for c := n.FirstChild; c != nil && !x.stopped; {
		if end, ok := x.folds[c]; ok {
			x.fold(c, end, l)
			c = end
			continue
		}
		x.node(c, l)
		c = c.NextSibling
	}
}

func (x *extractor) node(n *html.Node, l look) {
	if x.nodes++; (x.nodes%1024 == 0 || x.work >= workStep) && x.deadline() {
		// A box not reached may stand over text written: the whole text is undecided.
		x.full, x.stopped, x.covered = true, true, true
		return
	}
	switch n.Type {
	case html.TextNode:
		x.text(n, l)
	case html.ElementNode:
		x.element(n, l)
	}
}

// text writes a text the reader sees: in the mail as sent, and in each rendering of the pane.
func (x *extractor) text(n *html.Node, l look) {
	s := n.Data
	// Letters in lines lower than they are reach past their line, over the line before, shown or
	// not: a letter that fills its box (█) may cover it.
	x.covered = x.covered || tight(l) && inked(s)
	if x.full {
		// Past the budget, the text is not written: what it is drawn under no longer matters. But in
		// a box that shrinks to what it holds, a line that runs past the edge widens the box, and the
		// lines written before the budget, whose ends the edge cuts too (box.go). Its lines are
		// followed as before the budget, in every text: a line that does not break may hold no
		// letter (_, ., no-break spaces), and a space ends one. cut takes back what was written only
		// where it finds such a line, and then the whole text is undecided.
		x.covered = x.covered || l.frame.shrinkIn && x.cut(s, l)
		return
	}
	// In a box that shrinks to what it holds, a line that runs past the edge widens it, whatever
	// it holds, and the lines read before it, whose ends the edge cuts too (box.go).
	over := x.cut(s, l)
	x.covered = x.covered || over && l.frame.shrinkIn
	own := seen
	switch {
	case over && meaningful(s):
		own = unsure // a line that runs past the edge of a box that clips: its end does not show
	case strings.TrimSpace(s) == "":
		if s != "" {
			x.space = true
		}
		return
	case l.frame.pushed >= pushedOff:
		// The boxes it lies in push its lines out of the pane, as one offset of that length would.
		own = unseen
	case l.frame.turned && l.readable():
		own = unsure
	case !l.readable() && l.imageDecides():
		// Over an image, whose colors are not computed: in a rendering that shows it, the text may
		// be of its color. Undecided, it is left out.
		own = unsure
	case l.frame.turned, !l.readable(), l.override != 0 && reversed(s, l.override):
		own = unseen
	}
	if x.view == nil {
		own = max(own, x.paneSight(n))
	}
	if own != seen {
		x.hide(n, own == unsure)
		return
	}
	// A text in a box of a set height may run past its bottom, under what follows, which may be
	// drawn over it: a box in the line, a box that stacks.
	x.covered = x.covered || l.frame.short && meaningful(s)
	start := x.out.Len()
	x.words(s, l)
	if x.view != nil {
		x.view.wrote(n, start, x.out.Len())
	}
}

// words writes a text's words.
func (x *extractor) words(s string, l look) {
	if l.pre {
		for i, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
			if i > 0 {
				x.lineBreak(1)
			}
			if line != "" {
				x.write(line)
			}
		}
		return
	}
	if htmlSpace(rune(s[0])) {
		x.space = true
	}
	for i, w := range strings.FieldsFunc(s, htmlSpace) {
		if i > 0 {
			x.space = true
		}
		x.write(shortWord(w))
	}
	if htmlSpace(rune(s[len(s)-1])) {
		x.space = true
	}
}

// htmlSpace is what HTML collapses: ASCII white space only. Other spaces show.
func htmlSpace(r rune) bool { return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f' }

// shortWord cuts a word past maxWord characters, before it counts against the budget.
func shortWord(w string) string {
	if len(w) <= maxWord || utf8.RuneCountInString(w) <= maxWord {
		return w
	}
	n := 0
	for i := range w {
		if n == maxWord {
			return w[:i] + markCut
		}
		n++
	}
	return w
}

func (x *extractor) element(n *html.Node, in look) {
	if unrendered[n.DataAtom] || n.Namespace != "" {
		// Left out with its text: a field, a frame, SVG and MathML, which the reading pane does not
		// show. Its box, and those it holds, may still stand over the text around.
		decls, ok := x.declarations(n)
		l, _, undecided := applied(decls, in)
		x.covered = x.covered || l.frame.overlays || svgPast(n, decls) || drawnBefore(n, in) ||
			x.generatedCovers(n, l) || widens(n, decls, l, !ok || undecided)
		x.coverIn(n, l)
		return
	}
	decls, ok := x.declarations(n)
	l, gone, undecided := applied(decls, in)
	undecided = undecided || x.fit(&l, in)
	// A box that may stand over text it does not hold, shown or not: hidden under a condition, by
	// a value not decided, or by the markup, which a sheet may undo, it may show. Its own, or one
	// it generates before or after its content. Or one that widens a box that shrinks.
	x.covered = x.covered || l.frame.overlays || x.generatedCovers(n, l) || openDialog(n) || widens(n, decls, l, false)
	gone = gone || undecided || !ok || hasAttr(n, "hidden") || uaHidden(n)
	if gone {
		// A value that could hide and is not computed: the text is left out as hidden, and the
		// message says that hidden text was judged on styles not all read.
		x.hide(n, undecided)
		x.coverIn(n, l)
		// Hidden, its text still takes its room in the line, and pushes what follows out of a box
		// that clips, or widens a box that grows to the left; unless by values all decided, its box
		// keeps none for it (empty), its own width only. A table's rows keep it (rows).
		if !l.frame.boxless && !x.roomless(n, decls, ok) {
			x.place(l, func() {
				if !l.frame.empty || undecided || rows[n.DataAtom] {
					x.lay(n, l, undecided)
				}
			})
		}
		return
	}
	if n.DataAtom == atom.Pre {
		l.pre = true
	}
	switch n.DataAtom {
	case atom.Img:
		if l.visible && l.opacity > 0.1 && !pixel(n, decls, l.sizes()) {
			x.images++
		}
		x.place(l, func() { x.image(l) })
		return
	case atom.Br:
		x.lineBreak(1)
		x.endRun()
		return
	}
	x.place(l, func() { x.content(n, l) })
}

// coverIn says whether an element left out holds a box that may stand over text it does not hold:
// where the element shows, it may, as the fallback of an object or what noscript holds may. The
// reading pane draws what a template holds.
func (x *extractor) coverIn(n *html.Node, in look) {
	for c := n.FirstChild; c != nil && !x.covered; c = c.NextSibling {
		if c.Type == html.TextNode {
			// The letters of a font the mail writes are its own: any of them, a space too, may be
			// drawn far from its line, over any text of the mail. Its text is left out, undecided,
			// with the element: the text it may stand over, here.
			x.covered = tight(in) && inked(c.Data) || in.ownFont && c.Data != "" && len(x.unreadFonts) > 0
		}
		if c.Type != html.ElementNode {
			continue
		}
		decls, _ := x.declarations(c)
		l, _, _ := applied(decls, in)
		x.covered = l.frame.overlays || svgPast(c, decls) || drawnBefore(c, in) || x.generatedCovers(c, l) || openDialog(c)
		x.coverIn(c, l)
	}
}

// drawnBefore says whether an element the reading pane does not show, a field, a frame, an image
// of SVG, lies in a first line pulled left by a negative indent: drawn before the start of its
// box, over the text there (box.go).
func drawnBefore(n *html.Node, in look) bool {
	return in.frame.indentNeg < 0 && (unrendered[n.DataAtom] || n.Namespace != "")
}

// svgPast says whether an SVG image of the mail may draw past its box: its overflow, which the
// browser sets to hidden, set otherwise, by the attribute or a declaration, or not read. What it
// draws there is not read.
func svgPast(n *html.Node, decls []decl) bool {
	if n.Namespace != "svg" || n.Data != "svg" {
		return false
	}
	for _, a := range n.Attr {
		if a.Namespace == "" && strings.EqualFold(a.Key, "overflow") {
			if v := strings.ToLower(strings.TrimSpace(a.Val)); v != "hidden" && v != "scroll" {
				return true
			}
		}
	}
	for _, d := range decls {
		if d.prop == "overflow-clip-margin" {
			return true
		}
		if !strings.HasPrefix(d.prop, "overflow") || d.prop == "overflow-wrap" {
			continue
		}
		for t := range strings.FieldsSeq(d.value) { // var() included
			if t != "hidden" && t != "scroll" {
				return true
			}
		}
	}
	return false
}

// openDialog says whether an element is a dialog its markup shows open. The browser's style sheet
// places it out of the flow, over what follows, and gives it a border, a padding and colors of its
// own, which a declaration of the mail may undo or not. This package does not lay those out: an
// open dialog leaves the mail unevaluated, whatever position the mail gives it, static included,
// with a popover attribute or not.
func openDialog(n *html.Node) bool {
	return n.DataAtom == atom.Dialog && n.Namespace == "" && hasAttr(n, "open")
}

// roomless says whether an element the agent hides takes no room, as display:none: a dialog not
// open, a popover, rp, and [hidden] but until-found, which only skips what it holds. So where no
// sheet declares display or all, of any selector, of any value (displays), nor its own style, read
// in full: nothing may show it.
func (x *extractor) roomless(n *html.Node, decls []decl, ok bool) bool {
	agent := n.DataAtom == atom.Dialog && !hasAttr(n, "open") || n.DataAtom == atom.Rp || hasAttr(n, "popover") ||
		hasAttr(n, "hidden") && !strings.EqualFold(attr(n, "hidden"), "until-found")
	return agent && ok && !x.displays && !slices.ContainsFunc(decls, shows)
}

// shows says whether a declaration of the mail may show what the agent hides (roomless).
func shows(d decl) bool { return !d.ua && (d.prop == "display" || d.prop == "all") }

// rows are a table's rows and groups of rows: boxes inside a table, where containment does not
// act. Without a display of their own, empty takes them for blocks of the markup's.
var rows = map[atom.Atom]bool{atom.Tr: true, atom.Thead: true, atom.Tbody: true, atom.Tfoot: true}

// uaHidden says whether the browser hides an element and all it holds: a dialog not open, a
// popover, the parentheses of a ruby, the fallback of media and gauges. A declaration of display
// may show the first ones: they are taken as hidden all the same.
func uaHidden(n *html.Node) bool {
	switch n.DataAtom {
	case atom.Dialog:
		return !hasAttr(n, "open")
	case atom.Rp, atom.Audio, atom.Video, atom.Meter, atom.Progress:
		return true
	}
	return hasAttr(n, "popover")
}

// content writes what an element holds.
func (x *extractor) content(n *html.Node, l look) {
	b := breaks[n.DataAtom]
	switch n.DataAtom {
	case atom.Details:
		if !hasAttr(n, "open") {
			// Closed, it shows its first summary; the rest shows when the reader opens it.
			x.lineBreak(1)
			summary := firstChild(n, atom.Summary)
			for c := n.FirstChild; c != nil && !x.stopped; c = c.NextSibling {
				if c == summary {
					x.node(c, l)
				} else {
					x.hide(c, false)
				}
			}
			x.lineBreak(1)
			return
		}
	case atom.Td, atom.Th:
		x.space = true
	case atom.Li:
		x.lineBreak(1)
		if l.readable() {
			x.write("-")
			x.space = true
		}
		x.children(n, l)
		x.lineBreak(1)
		return
	}
	if b > 0 {
		x.lineBreak(b)
	}
	if n.DataAtom == atom.A && hasAttr(n, "href") && x.view == nil {
		x.link(n, l)
	} else {
		x.children(n, l)
	}
	if b > 0 {
		x.lineBreak(b)
	} else if n.DataAtom == atom.Td || n.DataAtom == atom.Th {
		x.space = true
	}
}

// fit gives a box in the line, where an edge may cut it, the room the line has left it: what it
// holds may not run past that. It says whether the box's own width already does.
func (x *extractor) fit(l *look, in look) bool {
	f := &l.frame
	room, roomWide := in.frame.edges()
	if room == inf && roomWide == inf || f.flow != 'a' {
		return false
	}
	f.room = math.Min(f.room, room-f.insL-f.insR-x.run)
	f.roomWide = math.Min(f.roomWide, roomWide-f.insL-f.insR-x.run)
	if f.leftward {
		f.limit, f.limitWide = math.Min(f.limit, room-x.run), math.Min(f.limitWide, roomWide-x.run)
		f.line = math.Min(f.line, roomWide)
	}
	return f.width >= 0 && x.run+f.width > roomWide+0.5
}

// place lays an element's box in the line around what it holds: a block ends the line before and
// after it; a box in the line (inline-block, cell, float) starts its own lines, and takes its
// width in the line it lies in; a box out of the flow takes none; an inline element adds its
// sides to the line. Content of a width not known stands at its start and its end. A box that
// grows to the left, wider than the room it has, loses its start: what it holds is taken back. Its
// width, where none is defined, is what it holds, but not more than the width of what holds it
// unless a run that does not break is wider.
func (x *extractor) place(l look, content func()) {
	f := l.frame
	run, total, widest, stiff, mixed, from := x.run, x.total, x.widest, x.stiff, x.mixed, x.from
	natural, naturalLo := x.natural, x.naturalLo
	start := x.mark()
	switch f.flow {
	case 'b', 'a', 'o':
		x.endRun()
		x.widest, x.stiff = 0, 0
		x.natural, x.naturalLo = -1, -1
	case 'i':
		x.run, x.total = x.run+f.insL, x.total+f.insL
	}
	if f.widens {
		x.run, x.total = x.run+unknownWidth, x.total+unknownWidth
	}
	content()
	if f.widens {
		x.run, x.total = x.run+unknownWidth, x.total+unknownWidth
	}
	least := math.Max(math.Max(x.widest+f.insL+f.insR, f.width), f.minWide)
	fixed := math.Max(x.stiff+f.insL+f.insR, f.widthLo)
	w := f.width
	if w < 0 || f.grows {
		// Not narrower than what it holds at least: a block of a width defined in it, a long word.
		w = math.Max(w, math.Max(x.total-total, x.widest)+f.insL+f.insR)
	}
	w = math.Max(w, f.minWide)
	if f.shrinks {
		w = math.Min(w, math.Max(least, f.most))
	}
	// An image of a width not read widens a box whose width it does not set, as far as the image.
	unsized := f.width < 0 && (x.naturalLo+f.insL+f.insR > f.limit+0.5 || x.natural+f.insL+f.insR > f.limitWide+0.5)
	if f.leftward && (f.flow == 'a' || f.flow == 'o') && (fixed > f.limit+0.5 ||
		math.Min(w, math.Max(least, f.line)) > f.limitWide+0.5 || unsized) {
		x.back(start)
	}
	// Past a box of a width defined, the images it holds no longer widen what holds it; the
	// element's own, an image, does.
	if f.width >= 0 {
		x.natural, x.naturalLo = -1, -1
	}
	x.natural, x.naturalLo = math.Max(x.natural, f.unsized), math.Max(x.naturalLo, f.unsizedLo)
	if f.flow == 'o' {
		x.natural, x.naturalLo = natural, naturalLo
	} else {
		x.natural, x.naturalLo = math.Max(natural, x.natural), math.Max(naturalLo, x.naturalLo)
	}
	switch f.flow {
	case 'b':
		x.endRun()
		x.widest, x.stiff = math.Max(widest, least), math.Max(stiff, fixed)
	case 'i':
		x.run, x.total = x.run+f.insR, x.total+f.insR
		x.widest = math.Max(x.widest, x.run)
	case 'a':
		x.run, x.total, x.mixed, x.from = run+w, total+w, mixed, from
		x.widest, x.stiff = math.Max(math.Max(widest, least), x.run), math.Max(stiff, fixed)
	case 'o':
		x.run, x.total, x.mixed, x.from, x.widest, x.stiff = run, total, mixed, from, widest, stiff
	}
}

// image takes an image's room in the line: its width, else as wide as the pane lets it be.
func (x *extractor) image(l look) {
	w := l.frame.width
	if w < 0 {
		w = l.frame.availWide
	}
	x.run, x.total = x.run+w, x.total+w
	x.widest = math.Max(x.widest, x.run)
}

// lay goes through what a hidden element holds as its lines would lay it, without writing it;
// undecided, a value not computed hides it, which the message says. Past the budget, it goes on in
// a box that shrinks to what it holds, as text does.
func (x *extractor) lay(n *html.Node, in look, undecided bool) {
	for c := n.FirstChild; c != nil && (!x.full || in.frame.shrinkIn); c = c.NextSibling {
		switch {
		case c.Type == html.TextNode:
			// Hidden, a line takes its room all the same: in a box that shrinks to what it holds, one
			// that runs past the edge widens it, and the lines written before it, as in text. Before
			// the budget, the message says of an element hidden on a value not computed that hidden
			// text may remain; of the others, nothing: the whole text is undecided.
			over := x.cut(c.Data, in)
			x.covered = x.covered || over && in.frame.shrinkIn && (x.full || !undecided)
		case c.Type != html.ElementNode || (unrendered[c.DataAtom] || c.Namespace != "") && !roomy[c.DataAtom] && !showable[c.DataAtom]:
		default:
			decls, ok := x.declarations(c)
			l, _, unsure := applied(decls, in)
			x.fit(&l, in)
			x.covered = x.covered || widens(c, decls, l, !ok || unsure)
			switch {
			case unrendered[c.DataAtom] || c.Namespace != "": // its room is judged above, what it holds is not laid
			case l.frame.boxless || x.roomless(c, decls, ok):
			case c.DataAtom == atom.Br:
				x.endRun()
			case c.DataAtom == atom.Img:
				x.place(l, func() { x.image(l) })
			default:
				x.place(l, func() {
					if !l.frame.empty || unsure || rows[c.DataAtom] {
						x.lay(c, l, undecided)
					}
				})
			}
		}
	}
}

// widens says whether an element with a box takes room that may widen a box shrinking to what it
// holds, past what this package lays: unrendered, and drawn all the same, or shown by any display
// of the mail that reaches it (all of a keyword puts one, resets), or by a style not read (unsure);
// or sized apart from what it holds (contain-intrinsic-*), under size containment. A declaration
// counts of any value, of a selector not judged too. Its lines, and those read before it, the edge
// then cuts: the text is undecided.
func widens(n *html.Node, decls []decl, l look, unsure bool) bool {
	if !l.frame.shrinkIn || l.frame.boxless {
		return false
	}
	sheet := slices.ContainsFunc(decls, func(d decl) bool { return !d.ua && d.prop == "display" })
	sized := slices.ContainsFunc(decls, func(d decl) bool { return strings.HasPrefix(d.prop, "contain-intrinsic-") })
	return roomy[n.DataAtom] || showable[n.DataAtom] && (unsure || sheet) || sized
}

// firstChild is an element's first child element of a kind, or nil.
func firstChild(n *html.Node, a atom.Atom) *html.Node {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.DataAtom == a {
			return c
		}
	}
	return nil
}

// presentational gives the colors of the HTML attributes that color: bgcolor where HTML honors it,
// <font color>, <body text>; and the image of the background attribute, where HTML honors it as
// bgcolor. They are the mail's own, under all its declarations and the pane's:
// one of a property they set that applies whatever the conditions overrides them; one under a
// condition only makes them one of the values, in place of what absent put for the element
// without it. kept are the rules' declarations, those stand-ins taken out.
func presentational(n *html.Node, rules, inline []decl) (hints, kept []decl) {
	kept = rules
	hint := func(prop, value string, covers ...string) {
		set, some := false, false
		for _, ds := range [][]decl{kept, inline} {
			for _, d := range ds {
				if !d.stand && slices.Contains(covers, d.prop) {
					some, set = true, set || !d.cond && d.value != "revert-layer"
				}
			}
		}
		if set {
			return
		}
		h := decl{prop: prop, value: value}
		if some {
			h.cond = true
			kept = slices.DeleteFunc(slices.Clone(kept), func(d decl) bool { return d.stand && slices.Contains(covers, d.prop) })
		}
		hints = append(hints, h)
	}
	add := func(prop, v string, covers ...string) {
		if c, ok := legacyColor(v); v != "" && ok {
			hint(prop, hexColor(c), covers...)
		}
	}
	if bgcolors[n.DataAtom] {
		add("background-color", attr(n, "bgcolor"), "background-color", "background")
		// An image, whose colors are not computed: which one does not matter.
		if strings.TrimSpace(attr(n, "background")) != "" {
			hint("background-image", "url(x)", "background-image", "background")
		}
	}
	switch n.DataAtom {
	case atom.Font:
		add("color", attr(n, "color"), "color")
	case atom.Body:
		add("color", attr(n, "text"), "color")
	}
	return hints, kept
}

// bgcolors are the elements whose bgcolor attribute HTML honors.
var bgcolors = map[atom.Atom]bool{
	atom.Body: true, atom.Table: true, atom.Thead: true, atom.Tbody: true, atom.Tfoot: true, atom.Tr: true,
	atom.Td: true, atom.Th: true,
}

// pixel says whether an image is a tracking pixel: no larger than pixelSide on a side.
func pixel(n *html.Node, decls []decl, s sizes) bool {
	for _, a := range []string{"width", "height"} {
		if v := strings.TrimSuffix(strings.TrimSpace(attr(n, a)), "px"); v != "" {
			if px, ok := number(v); ok && px <= pixelSide {
				return true
			}
		}
	}
	for _, d := range decls {
		if d.prop == "width" || d.prop == "height" {
			if px, ok := length(d.value, s); ok && px <= pixelSide {
				return true
			}
		}
	}
	return false
}

// link writes a link's text, then where it leads: its site, the address of a mail link, or the
// warning of a misleading one. Never the path or the query, which often carry tracking.
func (x *extractor) link(n *html.Node, l look) {
	start, images := x.out.Len(), x.images
	x.children(n, l)
	shown := ""
	if start < x.out.Len() {
		shown = string(x.out.Bytes()[start:]) // what was written may have been taken back
	}
	if shown == "" && x.images == images {
		return // nothing of the link shows
	}
	href := strings.TrimSpace(attr(n, "href"))
	if v := lecture.MailLink(shown, href); v.Kind != lecture.NotMail {
		switch v.Kind {
		case lecture.MailOther:
			// The text shows one address, the mail would go to another: of another site, its
			// site, as for a web link; of the same, or not plain, another address. Never the
			// address itself, which the sender writes and the reader does not see.
			x.result.Misleading++
			to := markOtherBox
			if v.Site != "" {
				to = v.Site
			}
			x.note(fmt.Sprintf(markMisleading, v.Written, to))
		case lecture.MailPlain:
			x.note(fmt.Sprintf(markMailto, v.Site))
		case lecture.MailOpaque:
			x.note(markMailLink)
		}
		return
	}
	if text, real, ok := lecture.PhoneMisleading(shown, href); ok {
		x.result.Misleading++
		x.note(fmt.Sprintf(markMisleading, text, real))
		return
	}
	if text, real, ok := lecture.Misleading(shown, href); ok {
		x.result.Misleading++
		x.note(fmt.Sprintf(markMisleading, text, real))
		return
	}
	if host, ok := lecture.DeceptiveDestination(href); ok {
		x.result.Deceptive++
		if host == "" {
			x.note(markDeceptiveNo)
		} else {
			x.note(fmt.Sprintf(markDeceptive, host))
		}
		return
	}
	if host, ok := lecture.Destination(href); ok {
		x.note(fmt.Sprintf(markLink, lecture.Site(host)))
	}
}

// fold writes the marker of a quoted reply in place of that node and those after it, up to end (nil: the last one),
// counting its lines with a reader of its own.
func (x *extractor) fold(start, end *html.Node, l look) {
	q := &extractor{ctx: x.ctx, budget: MaxInput, result: &Result{}, index: x.index, generated: x.generated,
		match: x.match, reads: x.reads, applies: x.applies, links: x.links, root: x.root, theme: x.theme,
		surface: x.surface, keyframes: x.keyframes, unreadFonts: x.unreadFonts, panes: x.panes, widens: x.widens,
		displays: x.displays}
	if x.view != nil {
		// In a rendering of the pane, what the quote shows is recorded, apart from what is written.
		q.view = &view{sights: x.view.sights}
	}
	for n := start; n != nil && n != end && !q.stopped; n = n.NextSibling {
		q.node(n, l)
	}
	if q.stopped {
		x.full, x.stopped = true, true
	}
	x.match = q.match
	// A box of the quote may stand over text outside it: folded in the pane, the quote shows in the
	// mail as sent.
	x.covered = x.covered || q.covered
	// What the quote's text would raise in the open, it raises folded: the text it holds is taken
	// out with the rest, the mail is still one that hides, misleads or could not be read.
	x.result.Hidden += q.result.Hidden
	x.result.Misleading += q.result.Misleading
	x.result.Deceptive += q.result.Deceptive
	x.result.StylesUnevaluated = x.result.StylesUnevaluated || q.result.StylesUnevaluated
	if q.view != nil && q.view.unread {
		x.view.unread = true
	}
	// Characters that show nothing, as finish takes them out: those that smuggle a text are hidden
	// text, and a line of them only is no line.
	text, invisible, smuggled := withoutInvisible(q.out.String())
	x.result.Invisible += invisible
	x.result.Hidden += smuggled
	lines := 0
	for line := range strings.SplitSeq(text, "\n") {
		if strings.TrimSpace(line) != "" {
			lines++
		}
	}
	if lines == 0 {
		return
	}
	x.result.Folded += lines
	x.lineBreak(2)
	x.write(fmt.Sprintf(markQuote, lines))
	x.lineBreak(2)
}

func (x *extractor) lineBreak(n int) { x.brk = max(x.brk, n) }

// write adds a word, after the space or the breaks it is due, and the images seen before it.
func (x *extractor) write(s string) {
	x.flushImages()
	x.put(s)
}

// note adds to what was just written, on the same line.
func (x *extractor) note(s string) {
	x.flushImages()
	x.brk, x.space = 0, false
	x.put(s)
}

func (x *extractor) flushImages() {
	if x.images == 0 {
		return
	}
	n := x.images
	x.images = 0
	if n == 1 {
		x.put(markImage)
	} else {
		x.put(fmt.Sprintf(markImages, n))
	}
	x.space = true
}

func (x *extractor) put(s string) {
	if x.full {
		return
	}
	if x.out.Len() > 0 {
		switch {
		case x.brk > 0:
			x.out.WriteString(strings.Repeat("\n", x.brk))
			x.runes += x.brk
		case x.space:
			x.out.WriteByte(' ')
			x.runes++
		}
	}
	x.brk, x.space = 0, false
	x.out.WriteString(s)
	if x.runes += utf8.RuneCountInString(s); x.runes > x.budget {
		x.full = true
	}
}

// hasText says whether an element holds text to read, rendered or not.
func hasText(n *html.Node) bool {
	if n.Type == html.TextNode {
		return meaningful(n.Data)
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if hasText(c) {
			return true
		}
	}
	return false
}

// inked says whether a text has a letter or a sign that draws: not a space, nor a mark of format.
func inked(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool {
		return !unicode.IsSpace(r) && !unicode.In(r, unicode.Zs, unicode.Cf, unicode.Cc)
	}) >= 0
}

// meaningful says whether a text holds a letter or a digit: a hidden passage of spaces and
// zero-width characters, the padding of a newsletter's preview, hides nothing.
func meaningful(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) >= 0
}
