// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/aymerick/douceur/css"
	"github.com/aymerick/douceur/parser"
	"github.com/gorilla/css/scanner"
	"github.com/microcosm-cc/bluemonday"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The body shown is the original HTML, not what GetMsg returns: Zimbra's filter (AntiSamy on
// stylesheets, OWASP on inline styles) takes out rem units, class selectors with punctuation,
// opacity, border-radius, and a whole stylesheet if it fails to parse or exceeds 200 KB. That
// breaks newsletters. Two barriers remain:
// 1. an allowlist here (bluemonday): no script, no event handler, no javascript:
// link, no form, styles limited to presentation;
// 2. display in a sandboxed iframe (without allow-scripts), under a CSP that allows
// no script and, by default, no remote image.
//
// Remote images are often used to track reading: they are removed until
// the user has asked for them.
//
// The message's <style> elements are kept, re-read and filtered (stylesheets): many clients
// put in them what is needed to read the mail (p{margin:0}, .MsoNormal{margin:0}), and without them
// each line
// takes the default margins of a paragraph.

var (
	nameCSS     = regexp.MustCompile(`^[\w\- ]*$`)
	linkSafe    = regexp.MustCompile(`^(?i)(https?://|mailto:)`)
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

// policy builds the allowlist from zero (and not from UGCPolicy, which already allows
// all remote images): what is not listed there disappears.
func policy(imagesRemote bool) *bluemonday.Policy {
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
	p.AllowURLSchemes("http", "https", "mailto", "cid", "data")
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
	policyWithoutImages = policy(false)
	policyWithImages    = policy(true)
	policyCompose       = composerPolicy()
	policyDraft         = draftPolicy()
	policySignature     = signaturePolicy()                 // the account's own text: a logo in it must reach the message
	ownClass            = regexp.MustCompile(`^signature$`) // the composer's own mark
)

// clean returns a message's HTML, safe to display in the iframe, without its tracking pixels
// (pixels.go), and says what became of its remote images: held back beyond the pixels, and how
// many pixels went. The pixels are only looked for in a mail with remote images.
func clean(rawSource string, imagesRemote bool) (string, RemoteImages) {
	rawSource = boundInlineStyles(rawSource)
	with := policyWithImages.Sanitize(rawSource)
	if imagesRemote {
		kept, n := withoutPixels(with)
		return kept, RemoteImages{Pixels: n}
	}
	propre := policyWithoutImages.Sanitize(rawSource)
	if propre == with {
		return propre, RemoteImages{}
	}
	kept, n := withoutPixels(with)
	if n == 0 {
		return propre, RemoteImages{Blocked: true}
	}
	// Pixels gone, does anything remote remain?
	return propre, RemoteImages{Blocked: policyWithImages.Sanitize(kept) != policyWithoutImages.Sanitize(kept), Pixels: n}
}

// sanitize is the only way to give HTML to a policy: see boundInlineStyles.
func sanitize(policy *bluemonday.Policy, text string) string {
	return policy.Sanitize(boundInlineStyles(text))
}

// maximum size of the CSS kept for a message.
const maxSheets = 256 << 10

// Limits on what the CSS reading is given: a budget per message, checked before the reading
// starts, so that the cost of one mail stays bounded whatever its styles. Real mail stays far
// below these.
const (
	maxCSSWork = 16 << 20 // per message, in the unit of cssWork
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
	for i := 0; i < len(text) && work <= maxCSSWork; {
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

// normalizeURL writes an address as a browser reads it, before the sanitizer, which refuses any
// address with a raw space (RequireParseableURLs) where a browser follows it (URL Standard, basic URL
// parser): spaces and C0 controls at either end go, tabs and line breaks go wherever they stand, and
// in an http(s) address's path, query and fragment a space or a control becomes its %XX. A space in
// the host is no browser's: the address stays as it is, and the sanitizer refuses it.
func normalizeURL(v string) string {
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

// boundInlineStyles takes out the style attributes the budget does not cover, before the sanitizer
// reads them, and the declarations a browser drops (validDeclarations). A
// mail within the budget, and without such declarations, comes out untouched.
// no such declaration and no such address, comes out untouched.
func boundInlineStyles(text string) string {
	var out strings.Builder
	budget, offset, copied := maxCSSWork, 0, 0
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
					if budget -= cssWork(a.Val); budget < 0 {
						continue
					}
					if v, changed := validDeclarations(a.Val); changed {
						a.Val, rewritten = v, true
					}
				case "href", "src":
					if v := normalizeURL(a.Val); v != a.Val {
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

// validDeclarations keeps, of a list of declarations (a style attribute, the body of a rule), those
// a browser reads. Our rule: a declaration whose value holds a ":" outside parentheses and strings
// is invalid, and dropped, as a browser does; so is one whose name is not an identifier, one that a
// line ends inside a string, and one without a name that holds a ":" anywhere. One that leaves a
// parenthesis, a bracket, a brace or a string open, which only the end of the list closes, is
// dropped as well: no mail needs it. Comments count for nothing, as in a browser. The list comes
// back untouched when no declaration is dropped; otherwise it is written again with the
// declarations kept, empty ones left out.
func validDeclarations(list string) (string, bool) {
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
		return !loads.MatchString(value)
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

var loads = regexp.MustCompile(`(?i)url\(|image-set\(|image\(|cross-fade\(|element\(|paint\(|src\(|https?:|//`)

// darkScheme marks rules for a dark client. The frame of a mail with its own design stays light
// and is dimmed as a whole: half a dark design on it would be unreadable.
var darkScheme = regexp.MustCompile(`(?i)prefers-color-scheme\s*:\s*dark`)

// sheets re-reads the message's <style> elements and keeps only presentation rules and
// @media, written by the parser and not copied. Without images requested, nothing loads a url.
func sheets(rawSource string, images bool) string {
	sheet, _ := sheetsCounted(rawSource, images)
	return sheet
}

// sheetsCounted is sheets, and the opening counters it took out of the url() of the rules kept,
// images shown (pixels.go).
func sheetsCounted(rawSource string, images bool) (string, int) {
	counters := 0
	var b strings.Builder
	budget := maxCSSWork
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
		if budget -= cssWork(text); budget < 0 {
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
					e, n = withoutTrackerURLs(e) // the opening counters stay out, images shown or not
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
			body, _ = validDeclarations(body)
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

// emptyHeader: the empty blocks a message starts with.
var emptyHeader = regexp.MustCompile(`(?i)^(\s*<(div|p)\b[^>]*>(\s|&nbsp;|\x{a0}|<br\s*/?>)*</(div|p)>|\s*<br\s*/?>)+`)

// colorNeutral: black or dark gray text (« color: #000000 ») is not a layout
// choice, and must not deprive an ordinary mail of the theme.
var (
	colorNeutral = regexp.MustCompile(`(?i)(^|[^-\w])color:\s*(([#](000000|000|111111|111|222222|222|333333|333|444444|444))\b|(black|windowtext|inherit)\b|rgb\(\s*(\d|[1-6]\d),\s*(\d|[1-6]\d),\s*(\d|[1-6]\d)\s*\))`)
	// fontNeutral: the same black, as an attribute. Apple Mail wraps its forward headers in it.
	fontNeutral = regexp.MustCompile(`(?i)(<font\b[^>]*?)\s+color\s*=\s*["']?(#(000000|000|111111|111|222222|222|333333|333|444444|444)|black)["']?`)
	// colors: only in tags and CSS. A message's text may talk about
	// « background », and a font be called « Apple Color Emoji ».
	colors    = regexp.MustCompile(`(?i)bgcolor|background|(^|[^-\w])color\s*:|<font\b[^>]*\scolor\s*=`)
	markupTag = regexp.MustCompile(`<[^>]+>`)
)

// simple says whether an HTML message imposes no color: it then follows the interface theme.
// An image or a table change nothing: only colors impose a stylesheet.
func simple(propre, css string) bool {
	mise := strings.Join(markupTag.FindAllString(propre, -1), " ") + css
	return !colors.MatchString(colorNeutral.ReplaceAllString(fontNeutral.ReplaceAllString(mise, "$1"), ""))
}

// hasItsSheet says whether the body keeps its own colors. In dark theme, that sheet is
// dimmed: a white page in the middle of the screen dazzles.
func hasItsSheet(rawSource string) bool {
	propre, _ := clean(rawSource, false)
	return !simple(propre, sheets(rawSource, false))
}

// paneParts filters a message's HTML for the reading pane: the HTML it shows, and the
// message's own stylesheet. The gateway's extractor judges the same (Pane).
func paneParts(original string, images bool) (propre, sheet string) {
	propre, _ = clean(original, images)
	return emptyHeader.ReplaceAllString(propre, ""), sheets(original, images)
}

// BodyView is what the iframe's document receives.
type BodyView struct {
	CSS    template.CSS
	HTML   template.HTML
	Simple bool
	Theme  string // chosen in the interface; empty, the body follows the system
}

// body serves a message's HTML body, for the reading pane's iframe.
func (s *Server) body(w http.ResponseWriter, r *http.Request) {
	m, err := s.store.Message(mail.WithBody(r.Context()), r.PathValue("msg"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	images := r.URL.Query().Get("images") == "1"
	if !images {
		p, err := s.store.ImagePolicy(r.Context())
		images = err == nil && p.Shows(*m)
	}
	s.serveBody(w, r, m, images)
}

// serveBody serves the HTML body of m, the message {msg} of the address or one attached to it, whose
// parts are read from {msg}; images says whether its remote images show. The body of a message read and
// that of a message attached to it go through here alike: same filter, same CSP, same frame.
func (s *Server) serveBody(w http.ResponseWriter, r *http.Request, m *mail.Message, images bool) {
	original := s.originalHTML(r.Context(), r.PathValue("msg"), m)
	propre, sheet := paneParts(original, images)
	h := w.Header()
	img := "'self' data:"
	switch {
	case images && s.images != nil:
		// Through the proxy, and nothing else: what the rewriting misses loads nothing.
		proxied := s.proxied(r)
		propre, sheet = proxyBody(propre, proxied), proxyCSS(sheet, proxied)
	case images:
		img += " https: http:"
	}
	// Replaces the interface's CSP: here, no script or connection, only the message's
	// styles, images according to the user's choice; framing allowed on our side.
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src "+img+"; "+
		"font-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'; sandbox allow-popups allow-popups-to-escape-sandbox allow-same-origin")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "private, no-store")
	// These values come from the address and end up in an attribute of the body.
	link := s.prefix + "/d/" + url.PathEscape(r.PathValue("dossier")) + "/m/" + url.PathEscape(r.PathValue("id")) + "/msg/" + url.PathEscape(r.PathValue("msg"))
	found := mail.HighlightOf(strings.TrimSpace(r.URL.Query().Get("r")))
	s.render(w, r, "corps", BodyView{CSS: template.CSS(sheet), HTML: template.HTML(forReading(r.Context(), linkImages(propre, link, m.Inline), found,
		s.detection(lang(r), *m, r.PathValue("dossier"), r.PathValue("id")))),
		Simple: simple(propre, sheet), Theme: chosenTheme(r)})
}

// maxOriginalBody bounds what is read of one body. Past it, the filtered version is good enough.
const maxOriginalBody = 8 << 20

// originalHTML reads a message's HTML as it was sent. It falls back on Zimbra's filtered version:
// a mail shown less faithfully is better than no mail.
func (s *Server) originalHTML(ctx context.Context, msg string, m *mail.Message) string {
	if len(m.HTMLParts) == 0 {
		return m.HTML
	}
	bodies := make([]string, len(m.HTMLParts))
	for i, part := range m.HTMLParts {
		body, err := s.readBody(ctx, msg, part)
		if err != nil {
			s.log.Info("original body unavailable", "err", err)
			return m.HTML
		}
		bodies[i] = body
	}
	return strings.Join(bodies, "\n<hr>\n")
}

// readBody reads one HTML part, in UTF-8 whatever it was sent in. The order is the HTML's own, as in a
// browser: the Content-Type, then the document's <meta> in its first kibibyte, then the detection. A part
// whose Content-Type says no charset, or US-ASCII (the default of a MIME text, RFC 2046, 4.1.2), and
// whose first kibibyte has no <meta> charset, that has bytes above 127 and whose bytes form valid UTF-8,
// is read as UTF-8: the browser would take it for windows-1252 and show « gÃ©rer », and US-ASCII is read
// as its superset (valid UTF-8 above 127 is almost never anything else). A part that declares its
// charset, in its header or in its <meta>, is not touched, nor is one that is all 7 bits (a 7-bit text can
// be ISO-2022-JP, said by its <meta>) or invalid UTF-8: it is read as it always was, else as windows-1252.
// Past maxOriginalBody, in bytes or decoded, the part is refused.
func (s *Server) readBody(ctx context.Context, msg, part string) (string, error) {
	p, err := s.store.AttachmentBlob(ctx, msg, part)
	if err != nil {
		return "", err
	}
	defer p.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(p.Body, maxOriginalBody+1))
	if err != nil {
		return "", err
	}
	if len(raw) > maxOriginalBody {
		return "", errors.New("body too large")
	}
	if cs := declaredCharset(p.Type); (cs == "" || cs == "us-ascii" || cs == "ascii") && !metaCharset(raw) && hasHighBit(raw) && utf8.Valid(raw) {
		return string(raw), nil
	}
	ctype := p.Type
	if cs := declaredCharset(ctype); cs == "us-ascii" || cs == "ascii" {
		// US-ASCII says no more than a part with no charset: the <meta> then speaks, as for the shortcut above (htmlindex reads
		// "us-ascii" as windows-1252, which would show « gÃ©rer » for a <meta charset="utf-8"> over UTF-8 bytes).
		ctype = "text/html"
	}
	decoded, err := charset.NewReader(bytes.NewReader(raw), ctype)
	if err != nil {
		return "", err
	}
	body, err := io.ReadAll(io.LimitReader(decoded, maxOriginalBody+1)) // a byte of windows-1252 can take three once decoded
	if err != nil {
		return "", err
	}
	if len(body) > maxOriginalBody {
		return "", errors.New("body too large")
	}
	return string(body), nil
}

// metaCharsetRE finds a charset in a <meta>: <meta charset=…> or <meta http-equiv="Content-Type" content="…; charset=…">.
var metaCharsetRE = regexp.MustCompile(`(?i)<meta[^>]*charset\s*=`)

// metaCharset says whether the first kibibyte of the part (where a browser looks) holds a <meta> that gives a charset.
func metaCharset(raw []byte) bool {
	if len(raw) > 1024 {
		raw = raw[:1024]
	}
	return metaCharsetRE.Match(raw)
}

// hasHighBit says whether a byte is above 127.
func hasHighBit(b []byte) bool {
	for _, c := range b {
		if c >= 0x80 {
			return true
		}
	}
	return false
}

// declaredCharset is the charset a Content-Type says, in lower case; "" when it says none.
func declaredCharset(contentType string) string {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(params["charset"]))
}

var sourceCID = regexp.MustCompile(`src="cid:([^"]+)"`)

// linkImages replaces the body's cid: references, which the browser cannot load, with the address
// of the corresponding part. The others remain, and will load nothing.
func linkImages(propre, link string, inline map[string]string) string {
	return sourceCID.ReplaceAllStringFunc(propre, func(src string) string {
		if part, ok := inline[mail.DecodeCID(sourceCID.FindStringSubmatch(src)[1])]; ok {
			return `src="` + link + "/pj/" + url.PathEscape(part) + `"`
		}
		return src
	})
}

// typesDisplayable: what can open in the browser. Everything else goes to download:
// an attachment is served from the interface's origin, and an HTML or SVG opened as
// is would run its scripts there.
var typesDisplayable = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "application/pdf": true}

// attachment serves an attachment or a body image.
func (s *Server) attachment(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.AttachmentBlob(r.Context(), r.PathValue("msg"), r.PathValue("part"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.serveAttachment(w, r, p)
}
