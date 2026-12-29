// SPDX-License-Identifier: AGPL-3.0-or-later

package lecture

import (
	"fmt"
	"html/template"
	"regexp"
	"slices"
	"strings"

	"github.com/aymerick/douceur/css"
	"github.com/aymerick/douceur/parser"
	"github.com/gorilla/css/scanner"
	"github.com/microcosm-cc/bluemonday"
	"golang.org/x/net/html"
)

var (
	nameCSS     = regexp.MustCompile(`^[\w\- ]*$`)
	linkSafe    = regexp.MustCompile(`^(?i)(https?://|mailto:|` + telForm + `)`)
	imageLocal  = regexp.MustCompile(`^(?i)(data:image/(png|gif|jpe?g|webp);base64,|cid:)`)
	imageRemote = regexp.MustCompile(`^(?i)(https?://|data:image/(png|gif|jpe?g|webp);base64,|cid:)`)
)

// allowedStyles are the inline properties kept. A stylesheet goes through ruleSafe, which has no
// such list: the two only differ by what a mail can reach, and the iframe bounds both.
var allowedStyles = []string{
	"color", "opacity", "visibility", "direction", "unicode-bidi", "cursor",
	"font", "font-family", "font-size", "font-weight", "font-style", "font-variant", "font-stretch",
	"line-height", "letter-spacing", "word-spacing",
	"text-align", "text-align-last", "text-decoration", "text-decoration-line", "text-decoration-color",
	"text-decoration-style", "text-indent", "text-overflow", "text-shadow", "text-transform", "text-wrap",
	"white-space", "word-break", "word-wrap", "overflow-wrap", "hyphens", "line-clamp", "box-orient",
	"background", "background-color", "background-image", "background-position", "background-repeat",
	"background-size", "background-attachment", "background-clip", "background-origin",
	"margin", "margin-top", "margin-bottom", "margin-left", "margin-right",
	"padding", "padding-top", "padding-bottom", "padding-left", "padding-right",
	"border", "border-top", "border-bottom", "border-left", "border-right",
	"border-color", "border-top-color", "border-bottom-color", "border-left-color", "border-right-color",
	"border-style", "border-top-style", "border-bottom-style", "border-left-style", "border-right-style",
	"border-width", "border-top-width", "border-bottom-width", "border-left-width", "border-right-width",
	"border-radius", "border-top-left-radius", "border-top-right-radius", "border-bottom-left-radius",
	"border-bottom-right-radius", "border-collapse", "border-spacing", "outline", "outline-color",
	"outline-style", "outline-width", "outline-offset", "box-shadow", "box-sizing",
	"display", "width", "min-width", "max-width", "height", "min-height", "max-height", "aspect-ratio",
	"vertical-align", "float", "clear", "overflow", "overflow-x", "overflow-y", "object-fit", "object-position",
	"position", "top", "right", "bottom", "left", "z-index",
	"flex", "flex-basis", "flex-direction", "flex-flow", "flex-grow", "flex-shrink", "flex-wrap", "order",
	"align-content", "align-items", "align-self", "justify-content", "gap", "row-gap", "column-gap",
	"grid-template-columns", "grid-template-rows", "grid-column", "grid-row",
	"table-layout", "caption-side", "empty-cells", "list-style", "list-style-type", "list-style-position",
}

// inFlowStyles are allowedStyles without what takes a block out of the flow. In the composer, a
// quoted block in position:fixed would cover what the user types, and leave with the reply: like
// Classic, the composer keeps none of them.
var inFlowStyles = slices.DeleteFunc(slices.Clone(allowedStyles), func(p string) bool {
	return slices.Contains([]string{"position", "top", "right", "bottom", "left", "z-index"}, p)
})

// styleValueAllowed is the rule for values, the same as in a stylesheet. Bluemonday's own check
// refuses what mail really uses: calc(), rgba(0,0,0,.5), transparent, -webkit-box.
func styleValueAllowed(images bool) func(string) bool {
	return func(value string) bool {
		return !declarationsForbidden.MatchString(value) && loadsAllowed(value, images)
	}
}

// Policy builds the allowlist from zero (and not from UGCPolicy, which already allows
// all remote images): what is not listed there disappears.
func Policy(imagesRemote bool) *bluemonday.Policy {
	p := basePolicy(imagesRemote, allowedStyles)
	// Any class name goes: it only reaches the message's own stylesheet, inside the sandbox, and
	// bluemonday escapes the value. Utility classes (w-[512px], !hidden, md:flex) carry punctuation,
	// and a filter here would drop the whole attribute, and with it what hides or lays out the element.
	p.AllowAttrs("class").Globally()
	p.AllowAttrs("id").Matching(nameCSS).Globally()
	return p
}

// composerPolicy is for what enters the composer, in the application's own page and not in the
// iframe. There, an id or a class could pass for one of ours, which is why Classic drops them too
// from HTML it shows outside an iframe. Remote images stay out: the page's CSP would refuse them
// anyway. data: and cid: ones pass; in a reply, trimQuote has already chosen which remain. Styles
// stay in the flow (inFlowStyles).
func composerPolicy() *bluemonday.Policy { return basePolicy(false, inFlowStyles) }

// draftPolicy reopens a draft: quoted text lost its classes on the way in, so what is left of the
// signature mark is the composer's own.
func draftPolicy() *bluemonday.Policy {
	p := basePolicy(false, inFlowStyles)
	p.AllowAttrs("class").Matching(ownClass).OnElements("div")
	return p
}

func basePolicy(imagesRemote bool, styles []string) *bluemonday.Policy {
	p := bluemonday.NewPolicy()
	p.AllowElements("p", "br", "hr", "div", "span", "center", "font", "h1", "h2", "h3", "h4", "h5", "h6",
		"b", "strong", "i", "em", "u", "s", "strike", "del", "ins", "sub", "sup", "small", "big", "mark",
		"blockquote", "pre", "code", "kbd", "q", "cite", "abbr",
		"ul", "ol", "li", "dl", "dt", "dd",
		"table", "thead", "tbody", "tfoot", "tr", "td", "th", "caption", "colgroup", "col",
		"section", "article", "header", "footer", "aside", "main", "nav", "figure", "figcaption")
	p.AllowAttrs("title", "dir", "lang").Globally()
	p.AllowAttrs("width", "height", "align", "valign", "colspan", "rowspan", "cellpadding", "cellspacing",
		"border", "bgcolor").OnElements("table", "thead", "tbody", "tfoot", "tr", "td", "th", "col", "colgroup", "img", "div", "p", "hr")
	p.AllowAttrs("align").OnElements("h1", "h2", "h3", "h4", "h5", "h6", "caption", "center", "span")
	p.AllowAttrs("nowrap").OnElements("td", "th")
	p.AllowAttrs("hspace", "vspace").OnElements("img")
	p.AllowAttrs("color", "face", "size").OnElements("font")
	p.AllowStyles(styles...).MatchingHandler(styleValueAllowed(imagesRemote)).Globally()
	p.AllowURLSchemes("http", "https", "mailto", "tel", "cid", "data")
	p.AllowAttrs("href").Matching(linkSafe).OnElements("a")
	p.RequireNoReferrerOnLinks(true)
	p.RequireNoFollowOnLinks(true)
	p.AddTargetBlankToFullyQualifiedLinks(true)
	p.AllowAttrs("alt").OnElements("img")
	if imagesRemote {
		p.AllowAttrs("src").Matching(imageRemote).OnElements("img")
	} else {
		p.AllowAttrs("src").Matching(imageLocal).OnElements("img")
	}
	return p
}

var (
	PolicyWithoutImages = Policy(false)
	PolicyWithImages    = Policy(true)
	PolicyCompose       = composerPolicy()
	PolicyDraft         = draftPolicy()
	PolicySignature     = signaturePolicy()                 // the account's own text: a logo in it must reach the message
	ownClass            = regexp.MustCompile(`^signature$`) // the composer's own mark
)

// Clean returns a message's HTML, safe to display in the iframe, without its tracking pixels
// (pixels.go), and says what became of its remote images: held back beyond the pixels, and how
// many pixels went. The pixels are only looked for in a mail with remote images.
func Clean(rawSource string, imagesRemote bool) (string, RemoteImages) {
	rawSource = BoundInlineStyles(rawSource)
	with := PolicyWithImages.Sanitize(rawSource)
	if imagesRemote {
		kept, n := WithoutPixels(with)
		return kept, RemoteImages{Pixels: n}
	}
	propre := PolicyWithoutImages.Sanitize(rawSource)
	if propre == with {
		return propre, RemoteImages{}
	}
	kept, n := WithoutPixels(with)
	if n == 0 {
		return propre, RemoteImages{Blocked: true}
	}
	// Pixels gone, does anything remote remain?
	return propre, RemoteImages{Blocked: PolicyWithImages.Sanitize(kept) != PolicyWithoutImages.Sanitize(kept), Pixels: n}
}

// maximum size of the CSS kept for a message.
const maxSheets = 256 << 10

// Limits on what the CSS reading is given: a budget per message, checked before the reading
// starts, so that the cost of one mail stays bounded whatever its styles. Real mail stays far
// below these.
const (
	MaxCSSWork = 16 << 20 // per message, in the unit of cssWork
	tokenWork  = 64       // what one token costs in that unit, measured on rare tokens
	maxPrelude = 4 << 10  // selector, or what stands before a block
	maxNesting = 4
)

// cssWork estimates what the CSS reading will spend on text, before calling it. The unit is a
// byte read by one of the tokenizer's patterns, and the estimate adds up what each kind of
// input weighs:
// - a token weighs more than the byte it reads;
// - a url( weighs by what follows it in the run;
// - a declaration weighs by the length of its value;
// - an escape weighs by the length of its value.
// The weights are bounds, not measures.
// A mail over the budget is shown without its styles;
// real mail stays far below it.
func cssWork(text string) int {
	work := 4 * len(text)
	value := 0               // bytes of the current value
	runEnd, runClose := 0, 0 // the run of URL bytes reached so far, and its last ")"
	for i := 0; i < len(text) && work <= MaxCSSWork; {
		switch c := text[i]; {
		case startsURL(text[i:]):
			// The run is found once: this function must not repeat the cost it measures.
			if i >= runEnd {
				runEnd = urlEnd(text, i)
				runClose = i + strings.LastIndexByte(text[i:runEnd], ')')
			}
			if runClose > i {
				// One token, however much it holds, but its escapes still count.
				value += runClose + 1 - i
				work += value * strings.Count(text[i:runClose], `\`)
				i = runClose + 1
			} else {
				work += runEnd - i
				i += len("url(")
				value += len("url(")
			}
		case c == ':' || c == ';' || c == '}':
			i++
			value = 0
			continue
		case isWordByte(c):
			start := i
			for i < len(text) && isWordByte(text[i]) && !startsURL(text[i:]) {
				i++
			}
			value += i - start
		default:
			if c == '\\' {
				work += value
			}
			i++
			value++
		}
		work += tokenWork + value>>11
	}
	return work
}

// CSSWork is cssWork for the gateway's extractor, which weighs a mail's styles with it before it
// gives the mail to the pane (internal/modeltext).
func CSSWork(text string) int { return cssWork(text) }

func startsURL(s string) bool {
	return len(s) >= 4 && s[0]|0x20 == 'u' && s[1]|0x20 == 'r' && s[2]|0x20 == 'l' && s[3] == '('
}

// isWordByte tells what a single token can run over. Some bytes always end a token; counting a
// word as several tokens only makes the estimate stricter.
func isWordByte(c byte) bool {
	return c >= 0x80 && c != 0xef || c == '_' || '0' <= c && c <= '9' || 'a' <= c|0x20 && c|0x20 <= 'z'
}

// urlEnd finds where a url( value ends in text from i, for the estimate. An escape holds the
// byte after it, or up to six hex digits and the space that ends them.
func urlEnd(text string, i int) int {
	for i < len(text) {
		switch c := text[i]; {
		case c == '\\':
			i++
			digits := 0
			for i < len(text) && digits < 6 && isHexByte(text[i]) {
				i++
				digits++
			}
			if digits == 0 {
				i++
			}
			for digits > 0 && i < len(text) && isCSSSpace(text[i]) {
				i++
			}
		case c == '\t' || c > ' ' && c != '"' && c != 0x7f:
			i++
		default:
			return i
		}
	}
	return len(text)
}

func isHexByte(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c|0x20 && c|0x20 <= 'f'
}

func isCSSSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f'
}

// NormalizeURL writes an address as a browser reads it, before the sanitizer, which refuses any
// address with a raw space (RequireParseableURLs) where a browser follows it (URL Standard, basic URL
// parser): spaces and C0 controls at either end go, tabs and line breaks go wherever they stand, and
// in an http(s) address's path, query and fragment a space or a control becomes its %XX. A space in
// the host is no browser's: the address stays as it is, and the sanitizer refuses it.
func NormalizeURL(v string) string {
	v = strings.TrimFunc(v, func(r rune) bool { return r <= 0x20 })
	v = strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return -1
		}
		return r
	}, v)
	lower := strings.ToLower(v)
	var rest string
	switch {
	case strings.HasPrefix(lower, "mailto:"):
		// An opaque path keeps its spaces, a query has them as %20 (unsubscribe links: ?subject=Se désabonner).
		path, query, hasQuery := strings.Cut(v, "?")
		if !hasQuery {
			return v
		}
		return path + "?" + encodeControls(query)
	case strings.HasPrefix(lower, "http://"):
		rest = v[len("http://"):]
	case strings.HasPrefix(lower, "https://"):
		rest = v[len("https://"):]
	default:
		return v
	}
	host := len(rest)
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		host = i
	}
	if strings.ContainsFunc(rest[:host], func(r rune) bool { return r <= 0x20 || r == 0x7f }) {
		return v
	}
	return v[:len(v)-len(rest)+host] + encodeControls(rest[host:])
}

// encodeControls writes a space or a control character of an address's path, query or fragment as its %XX.
func encodeControls(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if c <= 0x20 || c == 0x7f {
			fmt.Fprintf(&b, "%%%02X", c)
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// BoundInlineStyles takes out the style attributes the budget does not cover, before the sanitizer
// reads them, and the declarations a browser drops (validDeclarations). A
// mail within the budget, and without such declarations, comes out untouched.
// no such declaration and no such address, comes out untouched.
func BoundInlineStyles(text string) string {
	var out strings.Builder
	budget, offset, copied := MaxCSSWork, 0, 0
	z := html.NewTokenizer(strings.NewReader(text))
	for {
		kind := z.Next()
		end := offset + len(z.Raw())
		if kind == html.ErrorToken {
			break
		}
		if kind == html.StartTagToken || kind == html.SelfClosingTagToken {
			t := z.Token()
			kept := make([]html.Attribute, 0, len(t.Attr))
			rewritten := false
			for _, a := range t.Attr {
				switch a.Key {
				case "style":
					if budget -= CSSWork(a.Val); budget < 0 {
						continue
					}
					if v, changed := ValidDeclarations(a.Val); changed {
						a.Val, rewritten = v, true
					}
				case "href", "src":
					if v := NormalizeURL(a.Val); v != a.Val {
						a.Val, rewritten = v, true
					}
				}
				kept = append(kept, a)
			}
			if rewritten || len(kept) != len(t.Attr) {
				t.Attr = kept
				out.WriteString(text[copied:offset])
				out.WriteString(t.String())
				copied = end
			}
		}
		offset = end
	}
	if copied == 0 {
		return text
	}
	out.WriteString(text[copied:])
	return out.String()
}

var cssComment = regexp.MustCompile(`(?s)/\*.*?\*/`)

// ValidDeclarations keeps, of a list of declarations (a style attribute, the body of a rule), those
// a browser reads. Our rule: a declaration whose value holds a ":" outside parentheses and strings
// is invalid, and dropped, as a browser does; so is one whose name is not an identifier, one that a
// line ends inside a string, and one without a name that holds a ":" anywhere. One that leaves a
// parenthesis, a bracket, a brace or a string open, which only the end of the list closes, is
// dropped as well: no mail needs it. Comments count for nothing, as in a browser. The list comes
// back untouched when no declaration is dropped; otherwise it is written again with the
// declarations kept, empty ones left out.
func ValidDeclarations(list string) (string, bool) {
	var kept []string
	dropped := false
	var closers []byte // the blocks open, the innermost last
	start, colon, parens, quote, invalid := 0, -1, 0, byte(0), false
	declaration := func(end int) {
		d := list[start:end]
		switch {
		case colon < 0 && strings.Trim(withoutComments(d), cssSpace) == "":
			// empty
		case colon < 0 && !invalid && !strings.Contains(withoutComments(d), ":"):
			kept = append(kept, d) // no declaration, and nothing a reading could take for one
		case invalid || colon < 0 || !cssIdent.MatchString(strings.Trim(withoutComments(list[start:colon]), cssSpace)):
			dropped = true
		default:
			kept = append(kept, d)
		}
		start, colon, invalid = end+1, -1, false
	}
	for i := 0; i < len(list); i++ {
		c := list[i]
		switch {
		case quote != 0:
			switch c {
			case '\\':
				i++
			case quote:
				quote = 0
			case '\n', '\r', '\f':
				quote, invalid = 0, true
			}
		case c == '\\':
			i++
		case c == '/' && strings.HasPrefix(list[i:], "/*"):
			if e := strings.Index(list[i+2:], "*/"); e >= 0 {
				i += e + 3
			} else {
				i = len(list)
			}
		case c == '"' || c == '\'':
			quote = c
		case strings.IndexByte("([{", c) >= 0:
			closers = append(closers, ")]}"[strings.IndexByte("([{", c)])
			if c == '(' {
				parens++
			}
		case len(closers) > 0 && c == closers[len(closers)-1]:
			closers = closers[:len(closers)-1]
			if c == ')' {
				parens--
			}
		case c == ';' && len(closers) == 0:
			declaration(i)
		case c == ':':
			if len(closers) == 0 && colon < 0 {
				colon = i
			} else if parens == 0 {
				invalid = true
			}
		}
	}
	invalid = invalid || quote != 0 || len(closers) > 0
	declaration(len(list))
	if !dropped {
		return list, false
	}
	return strings.Join(kept, ";"), true
}

// cssSpace is what CSS counts as white space; cssIdent, a property's name.
const cssSpace = " \t\n\r\f"

var cssIdent = regexp.MustCompile(`^(--|-?([A-Za-z_]|[^\x00-\x7F]|\\[^\n\r\f]))([A-Za-z0-9_-]|[^\x00-\x7F]|\\[^\n\r\f])*$`)

// withoutComments writes a space in place of each comment, as a browser reads them: one left open
// lasts to the end.
func withoutComments(s string) string {
	s = cssComment.ReplaceAllString(s, " ")
	if i := strings.Index(s, "/*"); i >= 0 {
		s = s[:i]
	}
	return s
}

// reasonableSheet looks over a stylesheet before the parser does. Blocks are only counted, not read:
// a brace in a string can only make it stricter.
func reasonableSheet(text string) bool {
	depth, start := 0, 0
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '{':
			if depth++; depth > maxNesting || i-start > maxPrelude {
				return false
			}
			start = i + 1
		case '}':
			depth = max(depth-1, 0)
			start = i + 1
		}
	}
	return len(text)-start <= maxPrelude
}

// declarationsForbidden: what loads or executes something. The CSP would block it anyway;
// better not to let it through. A backslash writes any word
// without naming it (« ur\\6c( » is « url( »), and is useless in a readable mail.
var declarationsForbidden = regexp.MustCompile(`(?i)expression\(|javascript:|@import|behavior|-moz-binding|\\`)

// loads: everything that fetches a resource from a CSS value. url() is not alone.
// Images shown, a value may load only a remote image or a data: image. A relative address would
// load from the front itself, with the reader's cookies: url(/ng/d/2/m/5) would open a
// conversation, and mark it as read. The other functions that load (image-set, image,
// cross-fade, element, paint, src) take URLs as strings, and are refused: rare in mail.
var (
	otherLoaders = regexp.MustCompile(`(?i)(image-set|image|cross-fade|element|paint|src)\(`)
	urlArgument  = regexp.MustCompile(`(?i)url\(\s*['"]?([^'"()]*?)['"]?\s*\)`)
	remoteImage  = regexp.MustCompile(`(?i)^(https?://[^\s/'"()]+|data:image/)`)
)

// loadsAllowed says whether a CSS value loads only what it may: nothing without images; a url()
// of http(s) or data:image with them, and no other function that loads.
func loadsAllowed(value string, images bool) bool {
	if !images {
		return !Loads.MatchString(value)
	}
	if otherLoaders.MatchString(value) {
		return false
	}
	found := urlArgument.FindAllStringSubmatch(value, -1)
	if len(found) != strings.Count(strings.ToLower(value), "url(") {
		return false // a url( that cannot be read
	}
	for _, m := range found {
		if !remoteImage.MatchString(strings.TrimSpace(m[1])) {
			return false
		}
	}
	return true
}

var Loads = regexp.MustCompile(`(?i)url\(|image-set\(|image\(|cross-fade\(|element\(|paint\(|src\(|https?:|//`)

// darkScheme marks rules for a dark client. The frame of a mail with its own design stays light
// and is dimmed as a whole: half a dark design on it would be unreadable.
var darkScheme = regexp.MustCompile(`(?i)prefers-color-scheme\s*:\s*dark`)

// Sheets re-reads the message's <style> elements and keeps only presentation rules and
// @media, written by the parser and not copied. Without images requested, nothing loads a url.
func Sheets(rawSource string, images bool) string {
	sheet, _ := SheetsCounted(rawSource, images)
	return sheet
}

// SheetsCounted is sheets, and the opening counters it took out of the url() of the rules kept,
// images shown (pixels.go).
func SheetsCounted(rawSource string, images bool) (string, int) {
	counters := 0
	var b strings.Builder
	budget := MaxCSSWork
	z := html.NewTokenizer(strings.NewReader(rawSource))
	for {
		t := z.Next()
		if t == html.ErrorToken {
			break
		}
		if name, _ := z.TagName(); t != html.StartTagToken || string(name) != "style" {
			continue
		}
		if z.Next() != html.TextToken {
			continue
		}
		text := strings.NewReplacer("<!--", "", "-->", "").Replace(string(z.Text()))
		text = cssComment.ReplaceAllString(text, " ")
		if budget -= CSSWork(text); budget < 0 {
			break
		}
		if !reasonableSheet(text) {
			continue
		}
		for _, r := range parseRules(text) {
			if propre := ruleSafe(r, images); propre != nil {
				e := propre.String()
				n := 0
				if images {
					e, n = WithoutTrackerURLs(e) // the opening counters stay out, images shown or not
				}
				if !strings.Contains(e, "<") && b.Len()+len(e) < maxSheets {
					b.WriteString(e)
					b.WriteByte('\n')
					counters += n
				}
			}
		}
	}
	return b.String(), counters
}

// parseRules reads a stylesheet. The reading stops at what cannot be tokenized, and a mail without
// its stylesheet falls apart: in that case each top-level rule is read on its own, and only the bad
// ones are lost.
func parseRules(text string) []*css.Rule {
	if rules, ok := readSheet(text); ok {
		return rules
	}
	var rules []*css.Rule
	depth, start := 0, 0
	for i, c := range text {
		switch c {
		case '{':
			depth++
		case '}':
			if depth > 0 {
				depth--
			}
			if depth == 0 {
				if chunk, ok := readSheet(text[start : i+1]); ok {
					rules = append(rules, chunk...)
				}
				start = i + 1
			}
		}
	}
	return rules
}

var atKeyword = regexp.MustCompile(`^@[\w-]+`)

// readSheet uses the library's tokenizer and its declaration parser, and reads the rules itself,
// as CSS Syntax Level 3 does: what does not start a rule is skipped up to the next one, and the
// rest of the sheet is read.
func readSheet(text string) ([]*css.Rule, bool) {
	s := scanner.New(text)
	rules := readRules(s, false)
	return rules, s.Next().Type == scanner.TokenEOF
}

// readRules reads rules up to the end of their block. Only what ruleSafe keeps is built.
func readRules(s *scanner.Scanner, inBlock bool) []*css.Rule {
	var rules []*css.Rule
	for {
		head, end := readTo(s, ";{}")
		head = strings.TrimSpace(head)
		name := atKeyword.FindString(head)
		switch {
		case end == "" || (end == "}" && inBlock):
			return rules
		case end != "{":
			// A statement, or something that is no rule.
		case name == "@media":
			rules = append(rules, &css.Rule{Kind: css.AtRule, Name: name, Prelude: strings.TrimSpace(head[len(name):]),
				Rules: readRules(s, true)})
		case name != "":
			skipBlock(s)
		default:
			// The parser needs the closing brace to take the last value.
			body, _ := readTo(s, "}")
			body, _ = ValidDeclarations(body)
			if declarations, err := parser.ParseDeclarations(body + "}"); err == nil && head != "" {
				rule := css.NewRule(css.QualifiedRule)
				rule.Prelude, rule.Declarations = head, declarations
				for _, selector := range strings.Split(head, ",") {
					rule.Selectors = append(rule.Selectors, strings.TrimSpace(selector))
				}
				rules = append(rules, rule)
			}
		}
	}
}

// readTo returns the text up to the first of stops, and that character: "" at the end of the text.
func readTo(s *scanner.Scanner, stops string) (string, string) {
	var text strings.Builder
	for {
		t := s.Next()
		switch {
		case t.Type == scanner.TokenEOF || t.Type == scanner.TokenError:
			return text.String(), ""
		case t.Type == scanner.TokenChar && strings.Contains(stops, t.Value):
			return text.String(), t.Value
		}
		text.WriteString(t.Value)
	}
}

func skipBlock(s *scanner.Scanner) {
	for depth := 1; depth > 0; {
		switch _, end := readTo(s, "{}"); end {
		case "":
			return
		case "{":
			depth++
		default:
			depth--
		}
	}
}

func ruleSafe(r *css.Rule, images bool) *css.Rule {
	switch {
	case r.Kind == css.AtRule && r.Name == "@media":
		if darkScheme.MatchString(r.Prelude) {
			return nil
		}
		duplicate := *r
		duplicate.Rules = nil
		for _, child := range r.Rules {
			if e := ruleSafe(child, images); e != nil {
				duplicate.Rules = append(duplicate.Rules, e)
			}
		}
		if len(duplicate.Rules) == 0 {
			return nil
		}
		return &duplicate
	case r.Kind != css.QualifiedRule:
		return nil
	}
	duplicate := *r
	duplicate.Declarations = nil
	for _, d := range r.Declarations {
		value := strings.ToLower(d.Value)
		if strings.HasPrefix(d.Property, "mso-") || declarationsForbidden.MatchString(d.Property+":"+value) ||
			!loadsAllowed(value, images) {
			continue
		}
		duplicate.Declarations = append(duplicate.Declarations, d)
	}
	if len(duplicate.Declarations) == 0 {
		return nil
	}
	return &duplicate
}

// EmptyHeader: the empty blocks a message starts with.
var EmptyHeader = regexp.MustCompile(`(?i)^(\s*<(div|p)\b[^>]*>(\s|&nbsp;|\x{a0}|<br\s*/?>)*</(div|p)>|\s*<br\s*/?>)+`)

// colorNeutral: black or dark gray text (« color: #000000 ») is not a layout
// choice, and must not deprive an ordinary mail of the theme.
var (
	ColorNeutral = regexp.MustCompile(`(?i)(^|[^-\w])color:\s*(([#](000000|000|111111|111|222222|222|333333|333|444444|444))\b|(black|windowtext|inherit)\b|rgb\(\s*(\d|[1-6]\d),\s*(\d|[1-6]\d),\s*(\d|[1-6]\d)\s*\))`)
	// fontNeutral: the same black, as an attribute. Apple Mail wraps its forward headers in it.
	fontNeutral = regexp.MustCompile(`(?i)(<font\b[^>]*?)\s+color\s*=\s*["']?(#(000000|000|111111|111|222222|222|333333|333|444444|444)|black)["']?`)
	// colors: only in tags and CSS. A message's text may talk about
	// « background », and a font be called « Apple Color Emoji ».
	colors    = regexp.MustCompile(`(?i)bgcolor|background|(^|[^-\w])color\s*:|<font\b[^>]*\scolor\s*=`)
	markupTag = regexp.MustCompile(`<[^>]+>`)
)

// Simple says whether an HTML message imposes no color: it then follows the interface theme.
// An image or a table change nothing: only colors impose a stylesheet.
func Simple(propre, css string) bool {
	mise := strings.Join(markupTag.FindAllString(propre, -1), " ") + css
	return !colors.MatchString(ColorNeutral.ReplaceAllString(fontNeutral.ReplaceAllString(mise, "$1"), ""))
}

// PaneParts filters a message's HTML for the reading pane: the HTML it shows, and the
// message's own stylesheet. The gateway's extractor judges the same (Pane).
func PaneParts(original string, images bool) (propre, sheet string) {
	propre, _ = Clean(original, images)
	return EmptyHeader.ReplaceAllString(propre, ""), Sheets(original, images)
}

// BodyView is what the iframe's document receives.
type BodyView struct {
	CSS    template.CSS
	HTML   template.HTML
	Simple bool
	Theme  string // chosen in the interface; empty, the body follows the system
}
