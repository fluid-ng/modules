// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

var (
	classesQuote = []string{"gmail_quote", "gmail_quote_container", "moz-cite-prefix", "OutlookMessageHeader"}
	idsQuote     = []string{"zwchr", "divRplyFwdMsg", "appendonsend"}
	// attribution: « a écrit : », with the spaces of French typography before the colon (the no-break space, the narrow
	// no-break space, the thin space), which Go's \s does not read.
	attribution = regexp.MustCompile(strings.ReplaceAll(`(?i)(a\s+écrit|wrote)\s*:\s*$`, `\s`, `[\s\x{00A0}\x{202F}\x{2009}]`))
	transfer    = regexp.MustCompile(`(?i)(mail transféré|message transféré|forwarded message)`)
)

func attr(n *html.Node, lookupKey string) string {
	for _, a := range n.Attr {
		if a.Key == lookupKey {
			return a.Val
		}
	}
	return ""
}

func textOf(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		if x.Type == html.TextNode {
			b.WriteString(x.Data)
		}
		for e := x.FirstChild; e != nil; e = e.NextSibling {
			walk(e)
		}
	}
	walk(n)
	return strings.TrimSpace(b.String())
}

// isMarker says whether the node opens a quote, from the trace each client leaves there.
func isMarker(n *html.Node) bool {
	for _, c := range strings.Fields(attr(n, "class")) {
		for _, r := range classesQuote {
			if c == r {
				return true
			}
		}
	}
	id := attr(n, "id")
	for _, r := range idsQuote {
		if id == r {
			return true
		}
	}
	return false
}

// isOpenMarker says whether the node opens a quote that runs to the end of the message, as the mark of a client that
// writes the quoted message after it, not inside it (Zimbra's rule, Outlook's header block).
func isOpenMarker(n *html.Node) bool {
	if slices.Contains(idsQuote, attr(n, "id")) {
		return true
	}
	return slices.Contains(strings.Fields(attr(n, "class")), "OutlookMessageHeader")
}

// quoteBudget bounds the nodes the search for a quote looks at, all passes together: a message made
// of tens of thousands of empty blocks is shown unfolded rather than make the front work for it.
// A long real message holds a few thousand.
const quoteBudget = 200_000

// quoteSearch looks for where the quote starts, within its budget and while the reader waits. What
// it learns of a subtree, whether it holds text, it keeps: each level asks of the next one, and
// nested blocks would otherwise be read again at every level.
type quoteSearch struct {
	ctx    context.Context
	left   int
	over   bool // the budget is spent, or the reader gone: no quote, nothing folded
	texted map[*html.Node]bool
}

func newQuoteSearch(ctx context.Context, budget int) *quoteSearch {
	return &quoteSearch{ctx: ctx, left: budget, texted: map[*html.Node]bool{}}
}

// spend counts a node, and says whether to stop.
func (q *quoteSearch) spend() bool {
	if q.over {
		return true
	}
	if q.left--; q.left <= 0 || (q.left%4096 == 0 && q.ctx.Err() != nil) {
		q.over = true
	}
	return q.over
}

// hasText says whether n holds anything to read, as textOf(n) != "" would, stopping at the first.
func (q *quoteSearch) hasText(n *html.Node) bool {
	if known, ok := q.texted[n]; ok {
		return known
	}
	if q.spend() {
		return false
	}
	if n.Type == html.TextNode {
		return strings.TrimSpace(n.Data) != ""
	}
	found := false
	for e := n.FirstChild; e != nil && !found; e = e.NextSibling {
		found = q.hasText(e)
	}
	if !q.over {
		q.texted[n] = found
	}
	return found
}

// search finds the first node that opens a quote: one a client marked, or a <blockquote> with
// nothing more to read after it at its level. A <blockquote> in the middle of a message is a real
// quote in the text, not a quoted reply. The last child that holds text is found once per level,
// from the end: whatever comes from it on is last of its parent.
func (q *quoteSearch) search(n *html.Node) *html.Node {
	var last *html.Node
	for e := n.LastChild; e != nil && last == nil; e = e.PrevSibling {
		if q.hasText(e) {
			last = e
		}
	}
	before := last != nil
	for e := n.FirstChild; e != nil; e = e.NextSibling {
		if e == last {
			before = false
		}
		if q.spend() {
			return nil
		}
		if e.Type != html.ElementNode {
			continue
		}
		if isMarker(e) || (e.DataAtom == atom.Blockquote && !before) {
			return e
		}
		if t := q.search(e); t != nil {
			return t
		}
	}
	return nil
}

// withAttribution goes back up to the « Le … a écrit : » line that precedes a <blockquote>.
func withAttribution(n *html.Node) *html.Node {
	for p := n.PrevSibling; p != nil; p = p.PrevSibling {
		t := textOf(p)
		if t == "" {
			continue
		}
		if attribution.MatchString(t) {
			return p
		}
		break
	}
	return n
}

// contentBefore says whether anything is left to read before the quote.
func contentBefore(root, target *html.Node) bool {
	found, plein := false, false
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		if x == target {
			found = true
		}
		if found {
			return
		}
		if (x.Type == html.TextNode && strings.TrimSpace(x.Data) != "") || x.DataAtom == atom.Img {
			plein = true
		}
		for e := x.FirstChild; e != nil && !found; e = e.NextSibling {
			walk(e)
		}
	}
	walk(root)
	return plein
}

// parseBody parses an HTML message and returns its <body>, nil if it cannot be read.
func parseBody(text string) *html.Node {
	body, _ := bodyOf(text)
	return body
}

// maxBodyDepth is how deep a body may nest before its tags go and only their text stays: x/net
// refuses a document past 512 open elements, and what the front marks in a body must still be.
// The parser adds elements a tag implies (a table's tbody and tr): half of 512 leaves them room.
const maxBodyDepth = 128

// bodyOf parses an HTML message and returns its <body>, and whether its tags had to be cut at
// maxBodyDepth levels to be read (flattened).
func bodyOf(text string) (*html.Node, bool) {
	doc, err := html.Parse(strings.NewReader(text))
	flat := err != nil
	if flat {
		if doc, err = html.Parse(strings.NewReader(flattened(text))); err != nil {
			return nil, true
		}
	}
	var body *html.Node
	var find func(*html.Node)
	find = func(n *html.Node) {
		if n.DataAtom == atom.Body {
			body = n
		}
		for e := n.FirstChild; e != nil && body == nil; e = e.NextSibling {
			find(e)
		}
	}
	find(doc)
	return body, flat
}

// flattened keeps a body's text and its first maxBodyDepth levels of elements: a tag opened deeper
// goes, and so does the next closing tag, which is taken for its own.
func flattened(text string) string {
	z := html.NewTokenizer(strings.NewReader(text))
	var b strings.Builder
	depth, dropped := 0, 0
	for {
		switch z.Next() {
		case html.ErrorToken:
			return b.String()
		case html.StartTagToken:
			if name, _ := z.TagName(); voidElement[atom.Lookup(name)] {
				break
			}
			if depth >= maxBodyDepth {
				dropped++
				continue
			}
			depth++
		case html.EndTagToken:
			if dropped > 0 {
				dropped--
				continue
			}
			depth = max(depth-1, 0)
		}
		b.Write(z.Raw())
	}
}

// voidElement are the elements without content: they open nothing.
var voidElement = map[atom.Atom]bool{atom.Area: true, atom.Base: true, atom.Br: true, atom.Col: true, atom.Embed: true,
	atom.Hr: true, atom.Img: true, atom.Input: true, atom.Link: true, atom.Meta: true, atom.Source: true, atom.Track: true, atom.Wbr: true}

// renderChildren writes back what the body holds, without the document around it.
func renderChildren(body *html.Node) (string, error) {
	var b strings.Builder
	for e := body.FirstChild; e != nil; e = e.NextSibling {
		if err := html.Render(&b, e); err != nil {
			return "", err
		}
	}
	return b.String(), nil
}

// quotedStart is where the quoted part of a message starts: that node and the siblings after it
// are the quote. nil when there is none, and when a forwarded message or one reduced to its quote
// stays whole: it is what one came to read. nil too beyond quoteBudget, or once ctx is done.
func quotedStart(ctx context.Context, body *html.Node) *html.Node {
	return quotedStartWithin(ctx, body, quoteBudget)
}

func quotedStartWithin(ctx context.Context, body *html.Node, budget int) *html.Node {
	// Once the budget is spent, the search finds nothing: no fold rather than half a search.
	target := newQuoteSearch(ctx, budget).search(body)
	if target == nil {
		return nil
	}
	target = withAttribution(target)
	var header strings.Builder
	for n := target; n != nil && header.Len() < 300; n = n.NextSibling {
		header.WriteString(textOf(n))
	}
	if !contentBefore(body, target) || transfer.MatchString(header.String()) {
		return nil
	}
	return target
}

// foldQuoted puts the quoted part of an already sanitized HTML message (quotedStart) into a
// <details>, which opens without script.
func foldQuoted(ctx context.Context, propre string) string {
	body := parseBody(propre)
	if body == nil || !fold(ctx, body) {
		return propre
	}
	out, err := renderChildren(body)
	if err != nil {
		return propre
	}
	return out
}

// foldAfter: a quote of more lines than this folds where it stands, when a reply follows it.
const foldAfter = 5

// span is a run of siblings the pane folds: from start up to end (exclusive), end nil when it goes to the last
// sibling. last: the quote nothing readable follows, folded whole as « Texte cité »; otherwise a long quote that a
// reply follows, folded where it stands, with its lines.
type span struct {
	start, end *html.Node
	last       bool
	lines      int
	foot       bool // not a fold: the foot of a mailing list, shown muted outside the quote
}

// quoteKind of a sibling after the first quote: nothing to read (blank text, a line break, an empty block), part of
// a quote (a client's marker, a <blockquote>, the « a écrit : » line that leads to one), a signature a client marked,
// or a reply, which is what the author wrote there.
const (
	kindNeutral = iota
	kindQuote
	kindSignature
	kindReply
)

// quotePlan says what the pane folds of a body: from the first quote, the quotes and the replies written between
// and under them are told apart. A quote a reply follows stays where it is, folded there if it is long; the
// last quote, which only a signature or nothing follows, folds with what comes after it, as the whole quoted part did.
// Without a reply after the first quote, the plan is the whole quoted part in one fold. nil when nothing folds.
// Gmail writes the replies between the lines inside its container: when nothing readable follows the container, and
// what it holds is a quote with replies, the plan reads its children.
func quotePlan(ctx context.Context, body *html.Node) []span {
	target := quotedStart(ctx, body)
	if target == nil {
		return nil
	}
	search := newQuoteSearch(ctx, quoteBudget)
	plan, interleaved := planSiblings(search, siblingsFrom(target))
	if interleaved || search.over || !isMarker(target) || isOpenMarker(target) || target.FirstChild == nil {
		return plan
	}
	tail := siblingsFrom(target.NextSibling)
	foot := footStart(tail, 0)
	quiet := tail
	if foot >= 0 {
		quiet = tail[:foot]
	}
	for _, k := range classify(search, quiet) {
		if k == kindReply || k == kindQuote {
			return plan
		}
	}
	inner, innerInterleaved := planSiblings(search, siblingsFrom(target.FirstChild))
	if !innerInterleaved || search.over {
		return plan
	}
	if foot >= 0 {
		inner = append(inner, span{start: tail[foot], foot: true})
	}
	return inner
}

func siblingsFrom(n *html.Node) []*html.Node {
	var sib []*html.Node
	for ; n != nil; n = n.NextSibling {
		sib = append(sib, n)
	}
	return sib
}

// classify gives the kind of each sibling: nothing to read, a quote, a signature of a client, a reply.
func classify(search *quoteSearch, sib []*html.Node) []int {
	kinds := make([]int, len(sib))
	for i, n := range sib {
		switch {
		case n.Type != html.ElementNode && !(n.Type == html.TextNode && strings.TrimSpace(n.Data) != ""):
			kinds[i] = kindNeutral
		case isMarker(n) || (n.Type == html.ElementNode && n.DataAtom == atom.Blockquote):
			kinds[i] = kindQuote
		case n.Type == html.ElementNode && isSignature(n):
			kinds[i] = kindSignature
		case n.Type == html.ElementNode && (n.DataAtom == atom.Img || search.hasText(n)) || n.Type == html.TextNode:
			kinds[i] = kindReply
		}
		if search.over {
			return kinds
		}
	}
	return kinds
}

// planSiblings is the plan for a run of siblings that opens with a quote. interleaved: a reply follows a quote.
func planSiblings(search *quoteSearch, sib []*html.Node) (plan []span, interleaved bool) {
	if len(sib) == 0 {
		return nil, false
	}
	whole := []span{{start: sib[0], last: true}}
	kinds := classify(search, sib)
	if search.over {
		return whole, false
	}
	// Zimbra's rule, Outlook's header block and its « appendonsend » only open the quoted message: all that follows
	// them is the quote, and it has no foot of its own to read here.
	openEnded := false
	for i, n := range sib {
		if n.Type == html.ElementNode && isOpenMarker(n) {
			for k := i; k < len(sib); k++ {
				kinds[k] = kindQuote
			}
			openEnded = true
			break
		}
	}
	// The foot of a mailing list, after the last quote: not a reply.
	footAt := -1
	if !openEnded {
		footAt = footStart(sib, 1)
		for k := footAt; footAt >= 0 && k < len(sib); k++ {
			kinds[k] = kindSignature
		}
	}
	// A line « a écrit : » that leads to a quote is part of it.
	for i := range sib {
		if kinds[i] != kindReply || sib[i].Type != html.ElementNode || !attribution.MatchString(textOf(sib[i])) {
			continue
		}
		for k := i + 1; k < len(sib); k++ {
			if kinds[k] == kindNeutral {
				continue
			}
			if kinds[k] == kindQuote {
				kinds[i] = kindQuote
			}
			break
		}
	}
	// The runs of quote, neutral nodes between two of its nodes included.
	replyAfter := make([]bool, len(sib)+1)
	for i := len(sib) - 1; i >= 0; i-- {
		replyAfter[i] = replyAfter[i+1] || kinds[i] == kindReply
	}
	for i := 0; i < len(sib); {
		if kinds[i] != kindQuote {
			i++
			continue
		}
		end := i + 1 // exclusive: just after the last node of quote in the run
		for k := i + 1; k < len(sib); k++ {
			if kinds[k] == kindQuote {
				end = k + 1
			} else if kinds[k] != kindNeutral {
				break
			}
		}
		if !replyAfter[end] {
			last := span{start: sib[i], last: true}
			if footAt > i {
				last.end = sib[footAt]
			}
			plan = append(plan, last)
			break
		}
		interleaved = true
		if lines := linesOf(sib[i:end]); lines > foldAfter {
			plan = append(plan, span{start: sib[i], end: sib[end], lines: lines})
		}
		i = end
	}
	if len(plan) == 0 && !replyAfter[0] {
		plan = whole
		if footAt > 0 {
			plan[0].end = sib[footAt]
		}
	}
	if footAt > 0 && len(plan) > 0 {
		plan = append(plan, span{start: sib[footAt], foot: true})
	}
	return plan, interleaved
}

// footRule: a line of dashes, underscores or equal signs, the rule above the foot of a list.
var footRule = regexp.MustCompile(`^\s*[-_=]{8,}\s*$`)

// footMark: what the foot of a list holds, an address or a link; two such lines make it (mailman's foot has the
// address of the list and the link to its page, or two addresses).
var footMark = regexp.MustCompile(`@|://`)

// footLines are the lines of text the nodes show, a link followed by its target, a <hr> as a rule.
func footLines(nodes []*html.Node) []string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		switch {
		case x.Type == html.TextNode:
			b.WriteString(x.Data)
		case x.Type == html.ElementNode:
			if x.DataAtom == atom.Hr {
				b.WriteString("\n________\n")
				return
			}
			if lineEnd[x.DataAtom] {
				b.WriteByte('\n')
			}
			for e := x.FirstChild; e != nil; e = e.NextSibling {
				walk(e)
			}
			if x.DataAtom == atom.A {
				b.WriteString(" " + attr(x, "href"))
			}
			if lineEnd[x.DataAtom] {
				b.WriteByte('\n')
			}
		}
	}
	for _, n := range nodes {
		walk(n)
	}
	var out []string
	for l := range strings.SplitSeq(b.String(), "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

// footStart is the index of the sibling that opens the foot of a mailing list at the end of the siblings: a rule, then
// at most six lines, two of them with an address or a link. -1 when there is none. Only the last rule is looked at.
func footStart(sib []*html.Node, from int) int {
	for r := len(sib) - 1; r >= from; r-- {
		if first := footLines(sib[r : r+1]); len(first) == 0 || !footRule.MatchString(first[0]) {
			continue
		}
		lines := footLines(sib[r:])
		marked := 0
		for _, l := range lines[1:] {
			if footMark.MatchString(l) {
				marked++
			}
		}
		if len(lines) > 7 || marked < 2 {
			return -1
		}
		return r
	}
	return -1
}

// linesOf counts the lines of text the nodes show: a line break or a block ends one.
func linesOf(nodes []*html.Node) int {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		switch {
		case x.Type == html.TextNode:
			b.WriteString(x.Data)
		case x.Type == html.ElementNode:
			if lineEnd[x.DataAtom] {
				b.WriteByte('\n')
			}
			for e := x.FirstChild; e != nil; e = e.NextSibling {
				walk(e)
			}
			if lineEnd[x.DataAtom] {
				b.WriteByte('\n')
			}
		}
	}
	for _, n := range nodes {
		walk(n)
	}
	lines := 0
	for l := range strings.SplitSeq(b.String(), "\n") {
		if strings.TrimSpace(l) != "" {
			lines++
		}
	}
	return lines
}

var lineEnd = map[atom.Atom]bool{atom.Br: true, atom.P: true, atom.Div: true, atom.Li: true, atom.Tr: true,
	atom.Blockquote: true, atom.H1: true, atom.H2: true, atom.H3: true, atom.Pre: true, atom.Ul: true, atom.Ol: true}

// QuoteFolds are the folds of a body, for what reads it as the pane shows it: the first node of each, up to the node
// where it ends (nil: the last sibling).
func quoteFolds(ctx context.Context, body *html.Node) map[*html.Node]*html.Node {
	plan := quotePlan(ctx, body)
	if len(plan) == 0 {
		return nil
	}
	out := make(map[*html.Node]*html.Node, len(plan))
	for _, s := range plan {
		if !s.foot {
			out[s.start] = s.end
		}
	}
	return out
}

// fold is foldQuoted on the parsed body. It says whether there was a quote to fold.
func fold(ctx context.Context, body *html.Node) bool {
	plan := quotePlan(ctx, body)
	if len(plan) == 0 {
		return false
	}
	for _, s := range plan {
		parent := s.start.Parent
		if s.foot {
			div := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div, Attr: []html.Attribute{{Key: "class", Val: "pied-texte"}}}
			parent.InsertBefore(div, s.start)
			for n := s.start; n != nil; {
				next := n.NextSibling
				parent.RemoveChild(n)
				div.AppendChild(n)
				n = next
			}
			continue
		}
		label := i18n.From(ctx).T("Quoted text")
		if !s.last {
			label = i18n.From(ctx).Nf(s.lines, "%d quoted line", "%d quoted lines")
		}
		details := &html.Node{Type: html.ElementNode, Data: "details", DataAtom: atom.Details,
			Attr: []html.Attribute{{Key: "class", Val: "cite"}}}
		summary := &html.Node{Type: html.ElementNode, Data: "summary", DataAtom: atom.Summary}
		summary.AppendChild(&html.Node{Type: html.TextNode, Data: label})
		details.AppendChild(summary)
		parent.InsertBefore(details, s.start)
		for n := s.start; n != nil && n != s.end; {
			next := n.NextSibling
			parent.RemoveChild(n)
			details.AppendChild(n)
			n = next
		}
	}
	return true
}

// Signature blocks, as mail clients mark them. Outlook on the web puts « x_ » before the classes
// and ids of the text it quotes, once per round: they are compared without it. Its id
// « divtagdefaultwrapper » is not a signature: it wraps the whole text, the signature's included.
var (
	classesSignature = []string{"gmail_signature", "gmail_signature_prefix", "moz-signature"} // Gmail, Gmail's « -- », Thunderbird
	idsSignature     = []string{"Signature", "ms-outlook-mobile-signature"}                   // Outlook on the web, Outlook on a phone
)

// Zimbra Classic marks its signature with data-marker: __SIG_PRE__ on the block when it goes
// above the quote, __SIG_POST__ on the « -- » line that comes before it otherwise. It removes the
// block's id on sending, and the filter of GetMsg drops data-marker from a <div>: in the HTML the
// store gives (Message.HTML), nothing marks a Classic signature any more, only an HTML read as it
// was sent does. trimQuote reads that one to find where the signatures are (signatureSpots), and
// takes nothing else from it. Their images, called by cid:, go all the same.
const (
	markerSignatureAbove = "__SIG_PRE__"
	markerSignatureBelow = "__SIG_POST__"
)

// isSignature says whether the node is a signature block that a mail client marked, the
// composer's own included (div.signature, see ownClass).
func isSignature(n *html.Node) bool {
	for _, c := range strings.Fields(attr(n, "class")) {
		c = withoutQuotePrefix(c)
		if slices.Contains(classesSignature, c) || (c == "signature" && n.DataAtom == atom.Div) {
			return true
		}
	}
	if slices.Contains(idsSignature, withoutQuotePrefix(attr(n, "id"))) {
		return true
	}
	marker := attr(n, "data-marker")
	return marker == markerSignatureAbove || marker == markerSignatureBelow
}

// withoutQuotePrefix removes the « x_ » that Outlook on the web puts before the classes and ids
// of what it quotes.
func withoutQuotePrefix(name string) string {
	for strings.HasPrefix(name, "x_") {
		name = name[2:]
	}
	return name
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
	body := parseBody(original)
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
			if !isSignature(e) {
				walk(e)
				path = path[:len(path)-1]
				continue
			}
			group := []spot{spotOf(e, slices.Clone(path))}
			path = path[:len(path)-1]
			if attr(e, "data-marker") == markerSignatureBelow {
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
	return strings.Join(strings.Fields(textOf(n)), " ")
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
	body := parseBody(source)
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
			case isSignature(e):
				leave(e)
				// Classic's « -- » line: the signature is the block after it.
				if attr(e, "data-marker") == markerSignatureBelow {
					if next := nextElement(e); next != nil {
						leave(next)
						e = next
					}
				}
			case e.DataAtom == atom.Img && isCID(attr(e, "src")):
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
	if start := quotedStart(ctx, body); start != nil {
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
	out, err := renderChildren(body)
	if err != nil {
		return source
	}
	return out
}
