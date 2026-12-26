// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"cmp"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/lecture"
)

// decl is one CSS declaration, lower case, escapes decoded, !important dropped: of the cascade of
// the mail's own declarations, this package weighs only what decides for sure (weighed), and what
// overrides the browser's and the reading pane's. Where declarations it does not decide between
// disagree, the one that hides wins. The model may then lose a little text that the user reads in
// the mail; it never reads text the user cannot see.
type decl struct {
	prop, value string
	filled      bool // the value is filled in elsewhere (var(), env(), attr()): undecided
	ua          bool // what the markup gives by default: any other declaration of the property wins
	// cond: it applies under a media query the pane may not meet, or it stands for what the
	// element has where none of those applies (unset, or the markup's value).
	cond bool
	// stand: it stands for what the element has where the declarations of its property apply
	// only under a condition (absent).
	stand bool
	// page: the reading pane's own stylesheet declares it, which the mail's declarations of the
	// same weight or more override. weight: the specificity of its rule, or inlineWeight.
	page   bool
	weight uint32
	memo   *memo // a sheet's declaration only, shared by its copies
	// schemed: the value reads otherwise in a dark element (scheme.go); system, the system color
	// the whole value names.
	schemed bool
	system  string
	// colorOver: of a background shorthand, its color is overridden (weighed): its layers stay.
	colorOver bool
	// alias: written under another name of its property (prefixed), which an engine may not take;
	// there, it drops, and what it would override applies. It overrides none (overrides); one of
	// a weight above overrides it, as in any engine.
	alias bool
}

// reading is what a declaration's value says, for the sizes it is read at. It is read once per
// sizes: a rule of a sheet applies to many elements, and its value may be long.
type reading struct {
	x               float64 // a factor (opacity, zoom, font-size-adjust) or a size in pixels
	ok              bool    // x was read
	hide, undecided bool
	c               color
	k               colorKind
	shadows         []shadow // of box-shadow, text-shadow
	s               size
	sp              spacing // line-height, letter-spacing, word-spacing, a stroke, a decoration's thickness
	layers          []layer // the gradients a background paints, top first
	t               turn    // transform, scale, rotate
	lines           int     // the lines of a text-decoration
	e               edges   // the lengths of a box: its width, margins, offsets
	out             bool    // painted past the box: a reflection, a border image set out of it, an outline, a filter
	drawn           bool    // a border's style that draws it
	tall            bool    // a family that may be drawn higher than its lines (tallFamilies)
}

// memo keeps a sheet's declaration's readings for the last sizes it was read at: its rule may
// apply to every element. An extraction runs on one goroutine, and builds its own declarations.
// left is what may still be read of the values of the sheets, shared by all their declarations:
// elements of more font sizes than are kept have a value in em read again for each. Past it, a
// value is undecided, and left is negative: a mail made to cost hides its text.
type memo struct {
	entries []memoEntry // up to memoSizes, then replaced in turn
	next    int
	left    *int
}

type memoEntry struct {
	at sizes
	r  reading
}

const (
	memoSizes  = 8
	readBudget = 2 << 20 // bytes of values read for a document's sheets
)

func (d decl) read(s sizes) reading {
	if fontFree[d.prop] {
		s.font = 0 // read the same at any font size
	}
	if d.memo == nil {
		return evaluate(d.prop, d.value, s)
	}
	for _, e := range d.memo.entries {
		if e.at == s {
			return e.r
		}
	}
	var r reading
	if left := d.memo.left; left != nil && *left < len(d.value) {
		*left = -1 // spent: the extraction says its styles were not all read
		r.undecided = true
		r.out = true // not read, it may paint past the box
	} else {
		if left != nil {
			*left -= len(d.value) + 1
		}
		r = evaluate(d.prop, d.value, s)
	}
	if len(d.memo.entries) < memoSizes {
		d.memo.entries = append(d.memo.entries, memoEntry{s, r})
	} else {
		d.memo.entries[d.memo.next] = memoEntry{s, r}
		d.memo.next = (d.memo.next + 1) % memoSizes
	}
	return r
}

// evaluate reads the value of the properties whose reading costs: those that parse it.
func evaluate(prop, v string, s sizes) (r reading) {
	switch prop {
	case "opacity":
		r.x, r.ok = fraction(v)
	case "filter":
		r.x, r.hide, r.undecided, r.out = filterVerdict(v, s)
	case "zoom":
		r.x, r.ok = zoom(v)
	case "font-size":
		r.x, r.ok = fontSize(v, s)
	case "font":
		var families string
		r.x, r.sp, families, r.ok = fontShorthand(v, s)
		r.undecided = !r.ok && strings.ContainsRune(v, '(') // a size not computed: calc(), min()
		r.hide = symbolFont(families)
		r.tall = tallFamilies(families)
	case "font-family":
		r.hide = symbolFont(v)
		r.tall = tallFamilies(v)
	case "font-size-adjust":
		r.x, r.ok = sizeAdjust(v)
	case "color", "-webkit-text-fill-color", "background-color":
		r.c, r.k = readColor(v)
	case "background", "background-image":
		r.c, r.k, r.layers = background(prop, v)
	case "height", "max-height", "width", "max-width", "block-size", "max-block-size", "inline-size", "max-inline-size":
		r.s = boxSize(v, s)
	case "clip-path":
		r.hide, r.undecided = clipPathVerdict(v, s)
	case "transform":
		r.t = transformVerdict(v, s)
	case "scale":
		r.t = scaleProperty(v)
	case "rotate":
		r.t = rotateProperty(v)
	case "translate":
		r.hide, r.undecided = translations(strings.Fields(v), s)
	case "border", "border-left", "border-top", "border-right", "border-width", "border-left-width",
		"border-top-width", "border-right-width", "border-inline", "border-block", "border-inline-start",
		"border-block-start", "border-inline-end", "border-inline-width", "border-block-width",
		"border-inline-start-width", "border-block-start-width", "border-inline-end-width":
		r.hide, r.undecided = borderVerdict(v, s)
	case "line-height":
		r.sp = lineHeight(v, s.rem)
	case "letter-spacing", "word-spacing":
		r.sp = gap(v, s.rem)
	case "text-decoration", "text-decoration-line", "text-decoration-thickness":
		r.lines, r.sp, r.undecided = decoration(prop, v, s.rem)
	case "-webkit-text-stroke", "-webkit-text-stroke-width":
		r.sp = stroke(v, s.rem)
	case "tab-size":
		r.sp = tabSize(v, s.rem)
	case "-webkit-box-reflect":
		r.out = v != "none" && !wide(v)
	case "border-image", "border-image-outset":
		r.out = outset(prop, v)
	case "outline", "outline-style":
		r.out = outlined(v)
	case "box-shadow", "text-shadow":
		r.shadows, r.out = shadows(v, s.rem)
	case "text-underline-offset", "text-underline-position":
		r.out = v != "auto" && !wide(v)
	default:
		if offsetProperties[prop] {
			r.hide, r.undecided = offsets(v, s)
		}
	}
	if boxProperties[prop] {
		r.e = readEdges(prop, v, s)
	}
	if styledBorder(prop) {
		for t := range strings.FieldsSeq(v) {
			r.drawn = r.drawn || outlineStyles[t] && t != "auto"
		}
	}
	return r
}

// fontFree are the properties whose reading does not depend on the element's font size: they are
// read once, whatever the element a sheet's rule applies to. Their lengths in em are kept as a
// share of the font, resolved later. A property missing here is read again at each font size:
// slower, never wrong.
var fontFree = map[string]bool{
	"opacity": true, "zoom": true, "font-family": true, "font-size-adjust": true, "color": true,
	"-webkit-text-fill-color": true, "background-color": true, "background": true, "background-image": true,
	"scale": true, "rotate": true, "line-height": true, "letter-spacing": true, "word-spacing": true, "z-index": true,
	"text-decoration": true, "text-decoration-line": true, "text-decoration-thickness": true,
	"-webkit-text-stroke": true, "-webkit-text-stroke-width": true, "tab-size": true,
	"-webkit-box-reflect": true, "border-image": true, "border-image-outset": true, "outline": true,
	"outline-style": true, "text-underline-offset": true, "text-underline-position": true,
	"box-shadow": true, "text-shadow": true,
}

// offsetProperties move an element, or push its text, by a length: a thousand pixels or more takes
// the text out of the screen.
var offsetProperties = map[string]bool{
	"text-indent": true, "left": true, "top": true, "right": true, "bottom": true, "inset": true,
	"inset-block": true, "inset-inline": true, "inset-block-start": true, "inset-block-end": true,
	"inset-inline-start": true, "inset-inline-end": true,
	"margin": true, "margin-left": true, "margin-top": true, "margin-right": true, "margin-block": true,
	"margin-inline": true, "margin-block-start": true, "margin-inline-start": true, "margin-inline-end": true,
	"padding": true, "padding-left": true, "padding-top": true, "padding-right": true, "padding-block": true,
	"padding-inline": true, "padding-block-start": true, "padding-inline-start": true, "padding-inline-end": true,
}

// inherited are the properties whose value inherit reads, and the properties not inherited whose
// parent's value inherit gives without hiding more than the parent showed: opacity bounded by
// those above, display, table-layout, a decoration (drawn on the children already), content.
var inherited = map[string]bool{
	"font-size": true, "font": true, "font-family": true, "font-size-adjust": true, "font-stretch": true,
	"font-width": true, "font-variant": true, "font-variant-caps": true, "font-variant-alternates": true,
	"font-variant-east-asian": true, "font-variant-numeric": true, "font-variant-ligatures": true,
	"font-variant-position": true, "font-feature-settings": true, "font-variation-settings": true,
	"font-language-override": true, "color": true, "-webkit-text-fill-color": true, "visibility": true,
	"letter-spacing": true, "word-spacing": true, "line-height": true, "white-space": true,
	"white-space-collapse": true, "text-wrap": true, "text-wrap-mode": true, "overflow-wrap": true,
	"word-wrap": true, "word-break": true, "hyphens": true, "text-transform": true, "text-indent": true,
	"tab-size": true, "direction": true, "writing-mode": true, "-webkit-text-stroke": true,
	"-webkit-text-stroke-width": true, "-webkit-text-security": true, "text-combine-upright": true,
	"list-style": true, "list-style-position": true, "list-style-type": true, "list-style-image": true,
	"quotes": true, "text-underline-offset": true, "text-underline-position": true, "opacity": true,
	"display": true, "table-layout": true, "text-decoration": true,
	"text-decoration-line": true, "text-decoration-thickness": true, "content": true, "color-scheme": true,
	"dir": true, // the attribute, of which inherit is no value: it is not read
}

// relevant are the properties that can hide text. The others are not kept.
var relevant = map[string]bool{
	"all":     true, // each property it resets
	"display": true, "visibility": true, "opacity": true, "filter": true, "zoom": true,
	"font-size": true, "font": true, "font-family": true, "font-size-adjust": true,
	"color": true, "-webkit-text-fill-color": true,
	"background-color": true, "background": true, "background-image": true,
	"height": true, "max-height": true, "width": true, "max-width": true,
	"block-size": true, "max-block-size": true, "inline-size": true, "max-inline-size": true,
	"overflow": true, "overflow-x": true, "overflow-y": true, "overflow-block": true, "overflow-inline": true,
	"overflow-clip-margin": true, "contain": true, "line-clamp": true, "line-height": true,
	"contain-intrinsic-size": true, "contain-intrinsic-width": true, "contain-intrinsic-height": true,
	"contain-intrinsic-inline-size": true, "contain-intrinsic-block-size": true, "container-type": true, "container": true,
	"clip": true, "clip-path": true, "transform": true, "scale": true, "translate": true, "rotate": true,
	"backface-visibility": true, "mso-hide": true, "content-visibility": true, "white-space": true,
	"letter-spacing": true, "word-spacing": true, "tab-size": true,
	"text-decoration": true, "text-decoration-line": true, "text-decoration-thickness": true,
	"text-underline-offset": true, "text-underline-position": true,
	"-webkit-text-stroke": true, "-webkit-text-stroke-width": true, "-webkit-text-security": true,
	"text-combine-upright": true, "direction": true, "unicode-bidi": true, "z-index": true,
	"mask": true, "mask-image": true, "mask-border": true, "mask-border-source": true,
	"mix-blend-mode": true, "background-blend-mode": true, "backdrop-filter": true,
	"background-repeat": true, "background-size": true, "background-clip": true,
	"border": true, "border-left": true, "border-top": true, "border-right": true, "border-width": true,
	"border-left-width": true, "border-top-width": true, "border-right-width": true, "border-inline": true,
	"border-block": true, "border-inline-start": true, "border-block-start": true, "border-inline-end": true,
	"border-inline-width": true, "border-block-width": true, "border-inline-start-width": true,
	"border-block-start-width": true, "border-inline-end-width": true,
	"color-scheme": true, "offset": true, "offset-path": true, "animation": true, "animation-name": true,
	"-webkit-box-reflect": true, "border-image": true, "border-image-outset": true,
	"outline": true, "outline-style": true, "box-shadow": true, "text-shadow": true,
	"border-style": true, "border-top-style": true, "border-bottom-style": true, "border-left-style": true,
	"border-right-style": true, "border-block-style": true, "border-inline-style": true,
	"border-block-start-style": true, "border-block-end-style": true, "border-inline-start-style": true,
	"border-inline-end-style": true,
}

func init() {
	for p := range offsetProperties {
		relevant[p] = true
	}
}

// prefixed are the other names of relevant properties, WebKit's and older ones, that the engines
// take alike: each goes straight to the property it names, as a name is looked up once.
var prefixed = map[string]string{
	"-webkit-transform": "transform", "-webkit-filter": "filter", "-webkit-clip-path": "clip-path",
	"-webkit-box-shadow": "box-shadow", "-webkit-backdrop-filter": "backdrop-filter",
	"-webkit-line-clamp": "line-clamp", "-webkit-backface-visibility": "backface-visibility",
	"-webkit-mask": "mask", "-webkit-mask-image": "mask-image", "-webkit-mask-box-image": "mask-border",
	"-webkit-mask-box-image-source": "mask-border-source", "-webkit-text-combine": "text-combine-upright",
	"-webkit-text-decoration": "text-decoration", "-webkit-text-decoration-line": "text-decoration-line",
	"-webkit-margin-start": "margin-inline-start", "-webkit-margin-end": "margin-inline-end",
	"-webkit-margin-before": "margin-block-start", "-webkit-padding-start": "padding-inline-start",
	"-webkit-padding-end": "padding-inline-end", "-webkit-padding-before": "padding-block-start",
	"-webkit-border-start": "border-inline-start", "-webkit-border-end": "border-inline-end",
	"-webkit-border-before": "border-block-start", "-webkit-logical-width": "inline-size",
	"-webkit-logical-height": "block-size", "-webkit-max-logical-width": "max-inline-size",
	"-webkit-max-logical-height": "max-block-size", "-webkit-background-clip": "background-clip",
	"-webkit-background-size": "background-size", "-webkit-border-image": "border-image",
	"-webkit-text-underline-position": "text-underline-position",
	// Aliases both engines, or one, take (CSS.supports): straight to the property, never to an alias.
	"-webkit-opacity": "opacity", "-webkit-animation": "animation", "-webkit-animation-name": "animation-name",
	"supported-color-schemes": "color-scheme", "-epub-text-combine": "text-combine-upright",
	"-epub-writing-mode": "writing-mode", "-epub-hyphens": "hyphens", "-epub-text-transform": "text-transform",
	"-epub-word-break": "word-break", "-webkit-columns": "columns", "-webkit-column-count": "column-count",
	"-webkit-column-width": "column-width", "-webkit-justify-items": "justify-items",
	"-webkit-min-logical-width": "min-inline-size", "-webkit-border-before-style": "border-block-start-style",
	"-webkit-border-before-width": "border-block-start-width", "-webkit-border-after-style": "border-block-end-style",
	"-webkit-border-after-width": "border-block-end-width", "-webkit-border-start-style": "border-inline-start-style",
	"-webkit-border-start-width": "border-inline-start-width", "-webkit-border-end-style": "border-inline-end-style",
	"-webkit-border-end-width": "border-inline-end-width",
}

// maxInlineStyle bounds a style attribute: past it, the element is taken as hidden. No real mail
// writes 64 KiB of style on one element.
const maxInlineStyle = 64 << 10

// inlineDecls reads a style attribute: declarations split on ";" outside strings and brackets,
// comments as a space, escapes decoded, as a browser reads them.
func inlineDecls(style string) (out []decl, ok bool) {
	if len(style) > maxInlineStyle {
		return nil, false
	}
	style = commentsAsSpace(style)
	depth, quote, start := 0, byte(0), 0
	flush := func(end int) {
		prop, value, found := strings.Cut(style[start:end], ":")
		if found {
			if d, keep := newDecl(prop, value); keep {
				out = append(out, d)
			}
		}
		start = end + 1
	}
	for i := 0; i < len(style); i++ {
		switch c := style[i]; {
		case c == '\\':
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			depth = max(depth-1, 0)
		case c == ';' && depth == 0:
			flush(i)
		}
	}
	flush(len(style))
	return out, true
}

// commentsAsSpace writes each comment of a declaration list as one space, as the sheets read them
// (sheet.go): outside strings, an escaped character never opening one. A comment that does not
// close runs to the end.
func commentsAsSpace(s string) string {
	if !strings.Contains(s, "/*") {
		return s
	}
	var b strings.Builder
	quote := byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s):
			b.WriteByte(c)
			i++
			c = s[i]
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				return b.String() + " "
			}
			i += end + 3
			c = ' '
		}
		b.WriteByte(c)
	}
	return b.String()
}

// newDecl builds a declaration from a property and a value as written, and says whether it is one
// this package keeps.
func newDecl(prop, value string) (decl, bool) {
	prop = strings.ToLower(strings.TrimSpace(unescape(prop)))
	alias := false
	if p, ok := prefixed[prop]; ok {
		prop, alias = p, true
	}
	// -replaced is this package's own mark of what is replaced (hints): no browser reads it, and
	// an inline box the mail marks so stays inline.
	if !relevant[prop] || prop == "-replaced" {
		return decl{}, false
	}
	value = strings.ToLower(strings.TrimSpace(unescape(value)))
	var weight uint32
	if v, ok := strings.CutSuffix(value, "important"); ok {
		if v = strings.TrimSpace(v); strings.HasSuffix(v, "!") {
			value, weight = strings.TrimSpace(strings.TrimSuffix(v, "!")), importantWeight
		}
	}
	// A remote image loads or not, as the reader chooses: what the value says may apply or not.
	return decl{prop: prop, value: value, filled: substitution(value), cond: lecture.LoadsRemote(value), weight: weight,
		schemed: schemed(value), system: systemOf(value), alias: alias}, true
}

// unescape decodes CSS escapes: \64 isplay is display. A browser honors them in names and values.
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		j := i + 1
		for j < len(s) && j-i <= 6 && isHex(s[j]) {
			j++
		}
		if j == i+1 {
			b.WriteByte(s[j]) // \x is x
			i = j
			continue
		}
		n, _ := strconv.ParseUint(s[i+1:j], 16, 32)
		r := rune(n)
		if r == 0 || r > utf8.MaxRune || (r >= 0xD800 && r <= 0xDFFF) {
			r = utf8.RuneError
		}
		b.WriteRune(r)
		if j < len(s) && strings.IndexByte(" \t\n\r\f", s[j]) >= 0 {
			j++ // one white space ends an escape
		}
		i = j - 1
	}
	return b.String()
}

func isHex(c byte) bool { return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' }

// look is what an element passes on to its children, and what decides whether its own text shows.
type look struct {
	font    float64 // font size, in pixels, as em lengths read it
	rem     float64 // the root element's font size
	scale   float64 // product of the scales above (transform, scale, zoom): text shows at font × scale
	adjust  float64 // font-size-adjust: the share of the font size its letters are drawn at
	opacity float64 // product of the opacities above
	visible bool    // visibility
	colors  []color // what the text color may be; more than one when declarations disagree
	// fills is what -webkit-text-fill-color may paint the text, set here or above: it paints over
	// the color, which the children still inherit. nil where the text is painted its color.
	fills []color
	bgs   []paint // what may lie behind the text
	pre   bool    // white space kept
	// letter-spacing, word-spacing and -webkit-text-stroke, inherited as lengths; line-height,
	// as a length or a share of each element's font.
	letter, word, stroke, lineHeight spacing
	// lineUnread: a line-height not read, here or above (var(), a calc() not computed): the lines
	// may be lower than the letters. lineTight, the element's own: its lines may be lower than its
	// letters, at a font size it may have.
	lineUnread, lineTight bool
	// tallFont: the family may be drawn higher than its lines, behind letters of a line height
	// set (tallFamilies).
	tallFont bool
	// ownFont: the family may be one the mail writes (fonts.go), or one not read where the mail
	// writes fonts: its letters may be drawn anywhere, over any text.
	ownFont bool
	// The most the font size, the root's, and the spacing of letters and words may be, in pixels:
	// where declarations disagree, the cascade picks one this package does not know, and the width
	// of a line is bounded by the largest.
	fontHi, remHi, letterHi, wordHi float64
	back                            bool // a 3D turn above shows its back
	dir                             byte // the direction: 'l', 'r', or 'a' where the text decides it
	override                        byte // the direction a bidi override forces on the text, or 0
	frame                           frame
	// The color scheme the element is drawn in (scheme.go); the one the reader prefers, and the
	// page's, that color-scheme: normal gives.
	scheme, prefers, normal byte
	// The system colors the text's color, and its fill, may hold as keywords, which an element of
	// another scheme may draw in its own (bits of systemColors); picked, that they may hold a
	// choice of light-dark(), which an element of another scheme may pick again.
	sys, fillSys uint32
	picked       bool
}

var defaultLook = look{font: 16, rem: 16, fontHi: 16, remHi: 16, scale: 1, adjust: 1, opacity: 1, visible: true,
	colors: []color{{0, 0, 0, 1}}, bgs: []paint{{c: white}}, lineHeight: lineHeight("normal", 16), dir: 'l',
	frame: defaultFrame, scheme: schemeLight, prefers: schemeLight, normal: schemeLight,
	sys: systemBit("canvastext")}

func (l look) sizes() sizes { return sizes{l.font, l.rem} }

// maxCandidates bounds the colors kept as possible. Past it, the backgrounds merge into the span of
// their luminances, which hides more; text colors are undecided.
const maxCandidates = 8

// The lines of a text-decoration.
const (
	underline   = 1 << iota
	overline    = 1 << iota
	lineThrough = 1 << iota
)

// applied is an element's own declarations applied to what it inherits: its look, and whether it
// is hidden with all it holds. undecided says a declaration could hide and this package cannot tell
// whether it does: a color it does not compute, a variable, a clip it cannot measure. The caller
// then takes the element as hidden, and marks the text: the model may lose a little text the user
// reads, it never reads text the user cannot see.
func applied(decls []decl, in look) (out look, gone, undecided bool) {
	out = in
	out.scheme = elementScheme(decls, in)
	decls = drawnIn(decls, out.scheme)
	// The font size first: em is of the element's own in the other values. The markup's sizes
	// (<h1>, <big>, <font size>) count where no declaration sets one.
	var fonts, highs, uaFonts, uaHighs []float64
	hi := sizes{in.fontHi, in.remHi}
	declared := false
	for _, d := range decls {
		if d.filled || d.prop != "font-size" && d.prop != "font" {
			continue
		}
		r := d.read(in.sizes())
		undecided = undecided || r.undecided
		lows, highest := &fonts, &highs
		if d.ua {
			lows, highest = &uaFonts, &uaHighs
		} else {
			declared = true
		}
		switch {
		case r.ok:
			*lows = append(*lows, r.x)
			*highest = append(*highest, d.read(hi).x)
		case wide(d.value):
			// inherit, unset and revert keep the parent's size, initial is medium.
			low := in.font
			if d.value == "initial" {
				low = 16
			}
			*lows = append(*lows, low)
			*highest = append(*highest, highFont(d.value, in.fontHi))
		case d.value == "math":
			// Smaller at each depth of math-depth, which this package does not read.
			undecided = true
			*highest = append(*highest, highFont(d.value, in.fontHi))
		case d.prop == "font-size":
			undecided = true
		}
	}
	if !declared {
		fonts, highs = uaFonts, uaHighs
	}
	fontKept := len(fonts) == 0 && len(highs) == 0 // the parent's size, as its line height was weighed
	if len(fonts) > 0 {
		out.font = slices.Min(fonts)
	}
	if len(highs) > 0 {
		out.fontHi = slices.Max(highs)
	}
	own := sizes{out.font, in.rem}

	var opacities, zooms, adjusts []float64
	var colorList, fillList []color
	var colorSys, fillSys uint32
	// Of a choice of light-dark(): declared on the element, or inherited.
	picks, kept := false, false
	fillSet, fillKept, fillColor := false, false, false
	turns := [3]float64{inf, inf, inf} // the smallest scale of transform, scale and rotate
	type background struct {
		c       color
		current bool // currentcolor: the text's own color
	}
	var bgList []background
	var gradients, insets []layer // insets: of box-shadow, over the background's layers
	// images: the declarations that set the background's layers. Of two, either may be the one
	// that applies, and what is under a layer may show.
	images, partial := 0, false
	visHidden, visShown := false, false
	small, clipped, sizeUndecided, clamped := false, false, false, false
	scale, filterOpacity := 1.0, 1.0
	var lineHeights []spacing
	lineUnread, lineKept := false, false // a line height not read; one that keeps the parent's
	tall, familySet := false, false      // a family that may be drawn higher than its lines; one set
	written := false                     // a family that may be one the mail writes
	var letters, words, lettersHi, wordsHi []float64
	lines, thickness, thick := 0, spacing{}, false
	ownBack, backHidden := false, false
	var dirs []byte
	var bidis []string
	dirAttr, dirKept := byte(0), false
	var box boxDecls
	for _, d := range decls {
		if d.filled {
			undecided = true
			// A value filled in elsewhere, or not read past the budget, may move the box anywhere,
			// draw past it (a filter), draw behind the letters (a background, a border), or lay the
			// lines lower than the letters.
			box.unplaced = box.unplaced || placing(d.prop) || d.prop == spent.prop
			box.outside = box.outside || d.prop == "filter"
			box.paints = box.paints || backgrounds[d.prop] || styledBorder(d.prop)
			// A length of the box filled in elsewhere is one not read: a padding or a border of an
			// inline box painted, of any height; a width, in a box that clips.
			box.unknown = box.unknown || boxProperties[d.prop]
			lineUnread = lineUnread || d.prop == "line-height" || d.prop == "font" || d.prop == "font-size"
			// A family not read, or a font written in the mail: of any height, of any letters.
			tall = tall || d.prop == "font-family"
			written = written || d.prop == "font-family" || d.prop == "font"
			continue
		}
		v := d.value
		if v == "inherit" && !inherited[d.prop] && !widthProperties[d.prop] {
			// The parent's own value of a property it does not pass on, which this package does
			// not keep: applied again, it may hide, or place the box anywhere. A width is the box's
			// to weigh: one not read.
			undecided = true
			box.unplaced = box.unplaced || placing(d.prop)
			box.outside = box.outside || d.prop == "filter"
			box.paints = box.paints || backgrounds[d.prop] || styledBorder(d.prop)
			box.unknown = box.unknown || boxProperties[d.prop]
			continue
		}
		var r reading
		switch {
		case d.prop == "font-size" || d.prop == "font":
			r = d.read(in.sizes())
		case keywordProperties[d.prop] && d.prop != "font-family":
			// Keywords, read as they are.
		default:
			r = d.read(own)
		}
		undecided = undecided || r.undecided
		// A value that places the box and is not read, here or past the budget, may place it
		// anywhere: a matrix in three dimensions, a move along z under a perspective.
		box.unplaced = box.unplaced || (r.undecided || r.t.undecided) && placing(d.prop)
		switch d.prop {
		case "display":
			gone = gone || v == "none" || v == "table-column" || v == "table-column-group"
		case "visibility":
			switch v {
			case "hidden", "collapse":
				visHidden = true
			case "visible", "initial":
				visShown = true
			default: // inherit, unset, revert: the parent's
				visHidden, visShown = visHidden || !in.visible, visShown || in.visible
			}
		case "opacity":
			switch {
			case r.ok:
				opacities = append(opacities, r.x)
			case v == "inherit":
				// The parent's own opacity, which is not kept, is at least the product of all those
				// above: that product bounds it from below.
				opacities = append(opacities, in.opacity)
			case wide(v):
			default:
				undecided = true
			}
		case "filter":
			filterOpacity *= r.x
			gone, undecided = gone || r.hide, undecided || r.undecided
			// A shadow, a blur, a filter of the mail's SVG: drawn past the box, over what may be
			// text it does not hold.
			box.outside = box.outside || r.out
		case "zoom":
			switch {
			case !r.ok: // inherit, the parent's own zoom applied again, is undecided above
				undecided = true
			case r.x > 0 && r.x <= 0.1:
				gone = true
			case r.x > 0:
				zooms = append(zooms, r.x)
			}
		case "font":
			if r.ok {
				lineHeights = append(lineHeights, r.sp)
				tall, familySet = tall || r.tall, true
			} else if !wide(v) {
				lineUnread = true // a font not read: its line height is not
			}
			gone, undecided = gone || r.hide, undecided || r.undecided
		case "font-family":
			gone = gone || r.hide
			if !wide(v) {
				tall, familySet = tall || r.tall, true
			}
		case "font-size-adjust":
			switch {
			case v == "initial":
				adjusts = append(adjusts, 1)
			case wide(v):
				adjusts = append(adjusts, in.adjust)
			case r.ok:
				adjusts = append(adjusts, r.x)
			default:
				undecided = true
			}
		case "color":
			switch r.k {
			case colorConcrete:
				colorList = append(colorList, r.c)
				colorSys |= systemBit(d.system)
				picks = picks || d.schemed && d.system == ""
			case colorInitial: // CanvasText
				colorList = append(colorList, inScheme("canvastext", out.scheme)...)
				colorSys |= systemBit("canvastext")
			case colorKeep, colorCurrent: // inherit, unset, revert, currentcolor: the parent's
				colorList = append(colorList, in.colors...)
				colorSys |= in.sys
				kept = true
			case colorUndecided:
				undecided = true
			}
		case "-webkit-text-fill-color":
			fillSet = true
			switch r.k {
			case colorConcrete:
				fillList = append(fillList, r.c)
				fillSys |= systemBit(d.system)
				picks = picks || d.schemed && d.system == ""
			case colorKeep: // inherit, unset, revert: the parent's fill, or its color
				fillKept = true
				kept = true
			case colorInitial, colorCurrent: // the element's color
				fillColor = true
			case colorUndecided:
				undecided = true
			}
		case "background-color", "background", "background-image":
			if d.prop != "background-color" {
				images++
			}
			switch {
			case d.colorOver:
				// Its color overridden (weighed): only its layers count.
			case r.k == colorConcrete:
				bgList = append(bgList, background{c: r.c})
			case r.k == colorCurrent:
				bgList = append(bgList, background{current: true})
			case r.k == colorKeep, r.k == colorInitial:
				// No color set, or the shorthand's, transparent: what lies behind shows.
				if d.prop != "background-image" {
					bgList = append(bgList, background{})
				}
			case r.k == colorUndecided:
				undecided = true
			}
			gradients = append(gradients, r.layers...)
		case "height", "max-height", "width", "max-width", "block-size", "max-block-size", "inline-size", "max-inline-size":
			switch r.s {
			case sizeSmall:
				small = true
			case sizeUnknown:
				sizeUndecided = true
			}
		case "overflow", "overflow-x", "overflow-y", "overflow-block", "overflow-inline":
			for t := range strings.FieldsSeq(v) {
				clipped = clipped || t == "hidden" || t == "clip"
			}
		case "contain":
			for t := range strings.FieldsSeq(v) {
				switch t {
				case "strict":
					clipped, small = true, true // sized as if empty, and clipped to that size
				case "size", "inline-size":
					small = true
				case "paint", "content":
					clipped = true
				}
			}
		case "line-clamp":
			clamped = clamped || v != "none" && !wide(v)
		case "z-index":
			// Below zero, the box is drawn before the backgrounds of the boxes around it, a parent's
			// or a cell's, which may stand over it. It applies to a box placed, and to an item of a
			// flex or grid container, placed or not. Whether a box is drawn over it is not
			// followed: its text is undecided, positioned or not. One not read (a calc() not
			// computed) is taken as below.
			undecided = undecided || below(v)
		case "-webkit-box-reflect", "border-image", "border-image-outset", "outline", "outline-style",
			"text-underline-offset", "text-underline-position":
			// A reflection, a border image set out of the box, an outline, an underline moved from
			// where it is drawn (of a very large font, however thin): painted past it, over what may
			// be text it does not hold.
			box.outside = box.outside || r.out
		case "box-shadow", "text-shadow":
			// A shadow of the box or of its letters, of more than a pixel at either font size: painted
			// past them, over what may be text they do not hold. An inset paints in the box, under its
			// text: a layer of its background, partial. One of the text's own color, read after, or
			// past the layers kept, is taken as painted past the box.
			high := d.read(sizes{out.fontHi, out.remHi})
			box.outside = box.outside || r.out || high.out
			for i, sh := range r.shadows {
				e := sh.extent(out.font)
				if i < len(high.shadows) {
					e = math.Max(e, high.shadows[i].extent(out.fontHi))
				}
				switch {
				case !sh.drawn() || e <= 1:
				case sh.inset && d.prop == "box-shadow" && !sh.current && len(insets) < maxLayers:
					insets = append(insets, sh.under)
					box.paints = true
				default:
					box.outside = true
				}
			}
		case "offset", "offset-path":
			// A path moves the element along it, where this package does not follow it.
			moves := v != "none" && !wide(v)
			undecided = undecided || moves
			box.unplaced = box.unplaced || moves
		case "animation", "animation-name":
			// Kept only where the mail has keyframes (extract.go), whose changes over time this
			// package does not follow.
			undecided = undecided || v != "none" && !wide(v)
		case "line-height":
			switch {
			case v == "initial":
				lineHeights = append(lineHeights, lineHeight("normal", 0))
			case wide(v): // inherit, unset, revert: the parent's
				lineHeights = append(lineHeights, in.lineHeight)
				lineKept = true
			default:
				lineHeights = append(lineHeights, r.sp)
			}
		case "clip":
			gone = gone || strings.HasPrefix(v, "rect(")
		case "transform", "scale", "rotate":
			// The three apply one after the other; of declarations of one, the smallest scale.
			i := 0
			switch d.prop {
			case "scale":
				i = 1
			case "rotate":
				i = 2
			}
			turns[i] = math.Min(turns[i], r.t.scale) // 1 when undecided
			gone = gone || r.t.offscreen || r.t.mirror
			undecided = undecided || r.t.undecided
			ownBack = ownBack || r.t.back
		case "backface-visibility":
			backHidden = backHidden || v == "hidden"
		case "clip-path", "translate":
			gone, undecided = gone || r.hide, undecided || r.undecided
		case "mso-hide":
			gone = gone || v == "all"
		case "content-visibility":
			gone = gone || v == "hidden"
		case "white-space":
			out.pre = strings.HasPrefix(v, "pre") || v == "break-spaces"
		case "letter-spacing", "word-spacing":
			switch {
			case !r.sp.ok:
				undecided = undecided || !wide(v)
				// inherit, unset and revert keep the parent's, initial is normal.
				low, high := 0.0, 0.0
				if wide(v) && v != "initial" {
					low, high = in.letter.px, in.letterHi
					if d.prop == "word-spacing" {
						low, high = in.word.px, in.wordHi
					}
				}
				if d.prop == "letter-spacing" {
					letters, lettersHi = append(letters, low), append(lettersHi, high)
				} else {
					words, wordsHi = append(words, low), append(wordsHi, high)
				}
			case d.prop == "letter-spacing":
				letters = append(letters, r.sp.at(out.font))
				lettersHi = append(lettersHi, highSpacing(d, r, out))
			default:
				words = append(words, r.sp.at(out.font))
				wordsHi = append(wordsHi, highSpacing(d, r, out))
			}
		case "-webkit-text-stroke", "-webkit-text-stroke-width":
			if r.sp.ok {
				out.stroke = spacing{px: max(out.stroke.px, r.sp.at(out.font)), ok: true}
			} else if !wide(v) {
				undecided = true
			}
		case "tab-size":
			gone = gone || r.sp.ok && r.sp.at(out.font) >= 1000
			undecided = undecided || !r.sp.ok && !wide(v)
		case "text-decoration", "text-decoration-line", "text-decoration-thickness":
			lines |= r.lines
			undecided = undecided || r.undecided
			if d.prop != "text-decoration-line" && r.sp.ok && r.sp.at(out.font) > thickness.at(out.font) {
				thickness = r.sp
			}
			thick = thick || d.prop == "text-decoration-thickness" && !r.sp.ok && !wide(v)
			// A line of a thickness set, of any line, grows away from where it is drawn (a
			// line-through both ways): painted past the box, over the line before.
			box.outside = box.outside || thick || d.prop != "text-decoration-line" && r.sp.ok && r.sp.at(out.font) > 0
		case "-webkit-text-security":
			gone = gone || v != "none" && !wide(v)
		case "text-combine-upright":
			gone = gone || v != "none" && !wide(v)
		case "direction":
			switch {
			case v == "ltr" || v == "rtl":
				dirs = append(dirs, v[0])
			case v == "initial":
				dirs = append(dirs, 'l')
			case wide(v): // the parent's, or where no declaration applies, the dir attribute's
				dirKept = true
			}
		case "dir":
			switch v {
			case "ltr", "rtl", "auto":
				dirAttr = v[0]
			}
		case "unicode-bidi":
			bidis = append(bidis, v)
		case "mask", "mask-image", "mask-border", "mask-border-source":
			undecided = undecided || v != "none" && !wide(v)
		case "mix-blend-mode", "background-blend-mode":
			undecided = undecided || v != "normal" && !wide(v)
		case "backdrop-filter":
			// A filter of what is painted behind the box, under its text: its colors are not computed.
			undecided = undecided || v != "none" && !wide(v)
		case "background-repeat":
			partial = partial || v != "repeat" && v != "repeat repeat" && v != "round" && !wide(v)
		case "background-size":
			partial = partial || v != "auto" && v != "auto auto" && v != "cover" && !wide(v)
		case "background-clip":
			partial = partial || strings.Contains(v, "text")
		default:
			if offsetProperties[d.prop] || strings.HasPrefix(d.prop, "border") {
				gone, undecided = gone || r.hide, undecided || r.undecided
			}
		}
		box.add(d, r)
	}
	if small && clipped {
		gone = true
	}
	if (sizeUndecided || clamped) && clipped {
		undecided = true
	}
	// Of line heights that disagree, the smallest: lines too low hide in a box that clips.
	lineSet := false
	for _, lh := range lineHeights {
		if !lh.ok {
			undecided = undecided || clipped
			lineUnread = lineUnread || !lh.normal // the font shorthand's normal is read
			continue
		}
		if !lh.scalable {
			lh = spacing{px: lh.at(out.font), ok: true}
		}
		if !lineSet || lh.at(out.font) < out.lineHeight.at(out.font) {
			out.lineHeight, lineSet = lh, true
		}
	}
	out.tallFont = tall || !familySet && in.tallFont
	out.ownFont = written || !familySet && in.ownFont
	// A line height not read stays so below, until one read replaces it; inherit keeps it.
	out.lineUnread = lineUnread || in.lineUnread && (!lineSet || lineKept)
	// Lines lower than the letters, at the least and the most the font size may be. A share of the
	// font declared here is of the element's own font; one passed on is of the parent's, in pixels,
	// and weighed against a size of the element's own, it is weighed apart from the parent's: where
	// the element keeps both, it keeps the parent's verdict.
	out.lineTight = !lineSet && fontKept && in.lineTight
	if !lineSet && !fontKept {
		lineHeights = []spacing{in.lineHeight}
	}
	for _, lh := range lineHeights {
		if lh.ok {
			out.lineTight = out.lineTight || lh.at(out.font) < out.font || lh.at(out.fontHi) < out.fontHi
		}
	}
	if len(letters) > 0 {
		out.letter = spacing{px: worst(letters, -0.25*out.font), ok: true}
	}
	if len(words) > 0 {
		out.word = spacing{px: worst(words, -0.75*out.font), ok: true}
	}
	if len(lettersHi) > 0 {
		out.letterHi = slices.Max(lettersHi)
	}
	if len(wordsHi) > 0 {
		out.wordHi = slices.Max(wordsHi)
	}
	// A clipped box whose lines are under half a letter high shows nothing of them.
	if clipped && out.lineHeight.at(out.font) < out.font/2 {
		gone = true
	}
	// A thick line drawn through the letters covers them; drawn above or below them, it may.
	if lines != 0 {
		switch t := thickness.at(out.font); {
		case thick:
			undecided = true
		case t >= 0.3*out.font && lines&lineThrough != 0:
			gone = true
		case t >= 0.3*out.font:
			undecided = true
		}
	}
	out.back = in.back || ownBack
	if backHidden && out.back {
		gone = true
	}
	switch {
	case visHidden:
		out.visible = false
	case visShown:
		out.visible = true
	}
	if len(opacities) > 0 {
		out.opacity = in.opacity * slices.Min(opacities)
	}
	out.opacity *= filterOpacity
	// Of zooms that disagree, and of the declarations of each transformation, the smallest.
	if len(zooms) > 0 {
		scale *= slices.Min(zooms)
	}
	for _, t := range turns {
		if t < inf {
			scale *= t
		}
	}
	out.scale = in.scale * scale
	if len(adjusts) > 0 {
		out.adjust = slices.Min(adjusts)
	}
	colorList = distinct(colorList)
	if len(colorList) > 0 {
		out.colors, out.sys = colorList, colorSys
	}
	// A system color the element inherits, of a parent of another scheme: WebKit, Blink and Gecko
	// keep the parent's (CanvasText stays black in a dark element, on its dark Canvas); an engine
	// that draws it in the element's scheme draws it white, on the white of its parent. Both are
	// taken.
	if out.scheme != in.scheme && out.sys != 0 {
		out.colors = distinct(append(slices.Clone(out.colors), systemIn(out.sys, out.scheme)...))
	}
	// A choice of light-dark() it inherits, likewise kept by the three engines, and picked again by
	// one that draws it in the element's scheme; this package does not keep the other choice:
	// undecided.
	inherits := in.picked && (kept || len(colorList) == 0 || !fillSet && in.fills != nil)
	out.picked = picks || inherits
	if out.scheme != in.scheme && inherits {
		undecided = true
	}
	// The fill paints over the color: its own values, the element's color (currentcolor,
	// initial), or the parent's fill, else its color (inherit, unset, revert). Set above and not
	// here, it still paints.
	if fillSet {
		fills := fillList
		if fillColor || fillKept && in.fills == nil {
			fills = append(fills, out.colors...)
		}
		if fillKept && in.fills != nil {
			fills = append(fills, in.fills...)
		}
		out.fills = distinct(fills)
		out.fillSys = fillSys
		if fillKept {
			out.fillSys |= in.fillSys
		}
		if len(fillList) == 0 && (!fillKept || in.fills == nil) {
			out.fills = nil // painted its color
		}
	}
	if out.fills != nil && out.scheme != in.scheme && out.fillSys != 0 {
		out.fills = distinct(append(slices.Clone(out.fills), systemIn(out.fillSys, out.scheme)...))
	}
	if len(colorList) > maxCandidates || len(out.fills) > maxCandidates {
		undecided = true
	}
	// The layers of the background are bounded together: the gradients and images of all its
	// declarations, and the insets of the box's shadows. Past the bound, it is undecided, as one
	// declaration of too many layers is.
	if len(insets)+len(gradients) > maxLayers {
		undecided = true
		insets, gradients = nil, nil
	}
	gradients = append(insets, gradients...)
	if len(bgList) > 0 || len(gradients) > 0 {
		current := out.colors // what currentcolor is: the color, not the fill
		base := in.bgs
		if len(bgList) > 0 {
			base = nil
			for _, b := range bgList {
				own := []color{b.c}
				if b.current {
					own = current
				}
				for _, c := range own {
					for _, p := range in.bgs {
						base = append(base, p.under(c))
					}
				}
			}
			base = bounded(base)
		}
		// The layers from the bottom. A layer covers what is under it when it repeats over the whole
		// box and no other declaration of the layers disagrees; else what is under it shows too. The
		// color under them, whichever applies, is covered.
		paints := base
		for i := len(gradients) - 1; i >= 0; i-- {
			g := gradients[i]
			var over []paint
			for _, p := range paints {
				over = append(over, g.laidOver(p))
			}
			if g.partial || partial || images > 1 {
				over = append(slices.Clip(paints), over...) // paints may be the parent's: never written
			}
			paints = bounded(over)
		}
		out.bgs = paints
	}
	// The direction: CSS, else the dir attribute, else the parent's. inherit, unset and revert give
	// the parent's, or where no declaration applies, the attribute's.
	if dirKept {
		dirs = append(dirs, in.dir)
		if dirAttr != 0 {
			dirs = append(dirs, dirAttr)
		}
	}
	switch {
	case len(dirs) > 0 && !slices.ContainsFunc(dirs, func(b byte) bool { return b != dirs[0] }):
		out.dir = dirs[0]
	case len(dirs) > 0:
		out.dir = 'a'
	case dirAttr != 0:
		out.dir = dirAttr
	}
	// An override forces the element's direction on its text, and on its descendants'; embed,
	// isolate and plaintext end it, as does the dir attribute, which isolates unless CSS says
	// otherwise. Of values that disagree, an override wins, and it ends only where each value ends
	// it.
	override, ends := false, len(bidis) > 0
	for _, v := range bidis {
		switch v {
		case "embed", "isolate":
		case "plaintext":
			out.dir = 'a' // its text decides
		default:
			override = override || strings.HasSuffix(v, "override")
			ends = false // normal, and unset, initial, revert
		}
	}
	switch {
	case override:
		out.override = out.dir
	case ends || len(bidis) == 0 && dirAttr != 0:
		out.override = 0
	}
	// Where a value hides the element, the box's place does not matter.
	f, cut := box.frame(in, out)
	out.frame = f
	return out, gone, undecided || cut && !gone
}

// distinct keeps the first of each color.
func distinct(cs []color) []color {
	var out []color
	for _, c := range cs {
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

// worst is, of spacings that disagree, one that makes the text unreadable if there is one: under
// the bound, or a thousand pixels; else the last.
func worst(px []float64, bound float64) float64 {
	for _, x := range px {
		if x <= bound || math.Abs(x) >= 1000 {
			return x
		}
	}
	return px[len(px)-1]
}

// bounded keeps the paints as they are, or past maxCandidates, merges them into the span of their
// luminances: under it, text stands out of none of the luminances it covers.
func bounded(ps []paint) []paint {
	if len(ps) <= maxCandidates {
		return ps
	}
	lo, hi, image := 1.0, 0.0, false
	for _, p := range ps {
		a, b := p.bounds()
		lo, hi, image = math.Min(lo, a), math.Max(hi, b), image || p.image
	}
	return []paint{{span: true, lo: lo, hi: hi, image: image}}
}

// highSpacing is the most a spacing read as r may be: at the smallest and at the largest font
// and root sizes.
func highSpacing(d decl, r reading, out look) float64 {
	return math.Max(r.sp.at(out.font), d.read(sizes{out.fontHi, out.remHi}).sp.at(out.fontHi))
}

// highFont is the most a font size not read as a length may be: inherit and unset keep the
// parent's; initial is medium; revert gives back the markup's, at most twice the parent's (<h1>);
// math scales by a depth this package does not read.
func highFont(v string, parent float64) float64 {
	switch v {
	case "inherit", "unset":
		return parent
	case "initial":
		return 16
	case "math":
		return unboundedFont
	}
	return math.Max(16, 2*parent)
}

// minFont is the smallest size, in pixels, at which text counts as shown.
const minFont = 4

// readable says whether text of that look shows: visible, opaque enough, large enough once scaled,
// letters apart, and of a color that stands out of what lies behind whatever the candidates. A
// color nearly transparent stands out of nothing: its contrast is under the bound on any
// background.
func (l look) readable() bool {
	if !l.visible || l.opacity <= 0.1 || l.font*l.scale*l.adjust < minFont {
		return false
	}
	// Letters drawn over each other, words over each other, strokes that fill the letters, or
	// spaces that push the text out of the screen.
	if l.letter.px <= -0.25*l.font || l.word.px <= -0.75*l.font || l.stroke.px >= 0.1*l.font ||
		math.Abs(l.letter.px) >= 1000 || math.Abs(l.word.px) >= 1000 {
		return false
	}
	paints := l.fills
	if paints == nil {
		paints = l.colors
	}
	for _, c := range paints {
		// The element and those it lies in are composed over what is behind them at their
		// opacity, filters' included: the letters are drawn as faint as that.
		c.a *= l.opacity
		for _, p := range l.bgs {
			if !p.standsOut(c) {
				return false
			}
		}
	}
	return true
}

// imageDecides says whether text not readable would be, but for the images behind it: whether it
// shows depends on colors this package does not compute. Text that does not stand out of the rest
// either is hidden whatever the images; text with no image behind it, not readable, is not
// readable without them.
func (l look) imageDecides() bool {
	l.bgs = slices.DeleteFunc(slices.Clone(l.bgs), func(p paint) bool { return p.image })
	return l.readable()
}

// topLevel splits a value on spaces and commas outside brackets. ok is false when the brackets do
// not balance.
func topLevel(v string) ([]string, bool) {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(v); i++ {
		switch c := v[i]; {
		case c == '(':
			depth++
		case c == ')':
			if depth--; depth < 0 {
				return nil, false
			}
		case (c == ' ' || c == ',' || c == '\t' || c == '\n') && depth == 0:
			if i > start {
				out = append(out, v[start:i])
			}
			start = i + 1
		}
	}
	if depth != 0 {
		return nil, false
	}
	if start < len(v) {
		out = append(out, v[start:])
	}
	return out, true
}

// outset says whether a border image may be painted past the box: an outset other than zero, or
// one this package does not read. Of the shorthand, the outset follows the second slash; the
// image and the repeat may come after it.
func outset(prop, v string) bool {
	if wide(v) {
		return false
	}
	if prop == "border-image" {
		parts, ok := slashParts(v)
		if !ok {
			return true
		}
		if len(parts) < 3 {
			return false
		}
		v = strings.Join(parts[2:], " ")
	}
	toks, ok := topLevel(v)
	if !ok {
		return true
	}
	for _, t := range toks {
		if prop == "border-image" && (imageRepeats[t] || t == "none") {
			continue
		}
		if name, _, ok := call(t); ok && prop == "border-image" && (images[name] || gradients[name]) {
			continue
		}
		if factor, px, ok := relative(t, defaultSizes.rem); !ok || factor != 0 || px != 0 {
			return true
		}
	}
	return false
}

// outlined says whether outline or outline-style may draw an outline: a style other than none. An
// outline lies past the border, as wide as it is set, and further by its offset.
func outlined(v string) bool {
	toks, ok := topLevel(v)
	if !ok {
		return true
	}
	for _, t := range toks {
		if outlineStyles[t] {
			return true
		}
	}
	return false
}

// shadow is one shadow of a box-shadow or a text-shadow: its offsets, its blur and its spread, each
// a share of the font and pixels, and its color, or the text's own (current). An inset of a color
// read is laid under the text as a layer of the box's background (under): its color, faded to
// nothing by its blur, over part of the box only. It is made once per reading, as a gradient is.
type shadow struct {
	x, y, blur, spread spacing
	inset, current     bool
	c                  color
	under              layer
}

// shadows reads the shadows of a box-shadow or a text-shadow, and says whether the value was not
// read as shadows: a length or a color this package does not compute (calc(), a word), which may
// be any.
func shadows(v string, rem float64) (list []shadow, unread bool) {
	if v == "none" || wide(v) {
		return nil, false
	}
	items, ok := commas(v)
	if !ok {
		return nil, true
	}
	// A list longer than the layers a box lays, and one more past them, is not read: an inset's
	// layer weighs, and a value of a sheet may be as long as the read budget.
	if len(items) > maxLayers+1 {
		return nil, true
	}
	for _, item := range items {
		toks, ok := topLevel(item)
		if !ok {
			return nil, true
		}
		var sh shadow
		var lengths []spacing
		colored := false
		for _, t := range toks {
			if t == "inset" {
				sh.inset = true
				continue
			}
			if strings.ContainsAny(t[:1], "0123456789.+-") {
				factor, px, ok := relative(t, rem)
				if !ok {
					return nil, true
				}
				lengths = append(lengths, spacing{factor: factor, px: px, ok: true})
				continue
			}
			switch c, k := readColor(t); {
			case k == colorConcrete && !colored:
				sh.c, colored = c, true
			case k == colorCurrent && !colored:
				sh.current, colored = true, true
			default:
				return nil, true
			}
		}
		if len(lengths) < 2 || len(lengths) > 4 {
			return nil, true
		}
		sh.x, sh.y = lengths[0], lengths[1]
		if len(lengths) > 2 {
			sh.blur = lengths[2]
		}
		if len(lengths) > 3 {
			sh.spread = lengths[3]
		}
		sh.current = sh.current || !colored
		list = append(list, sh)
	}
	// The layers, once the whole list is read.
	for i, sh := range list {
		if sh.inset && !sh.current {
			faded := sh.c
			faded.a = 0
			list[i].under = layer{shades: newShades([]color{sh.c, faded}), partial: true}
		}
	}
	return list, false
}

// extent is how far a shadow paints past the box or the letters at a font size: its spread, its
// blur, and the larger of its offsets, either way. An inset paints as far into the box.
func (sh shadow) extent(font float64) float64 {
	return sh.spread.at(font) + math.Max(0, sh.blur.at(font)) +
		math.Max(math.Abs(sh.x.at(font)), math.Abs(sh.y.at(font)))
}

// drawn says whether a shadow paints at all: not of a color of no opacity.
func (sh shadow) drawn() bool { return sh.current || sh.c.a > 0 }

// styledBorder says whether a property of the border may set its style.
func styledBorder(prop string) bool {
	return strings.HasPrefix(prop, "border") && !strings.HasPrefix(prop, "border-image") &&
		!strings.HasSuffix(prop, "-width") && !strings.HasSuffix(prop, "-color") && !strings.HasSuffix(prop, "-radius")
}

// outlineStyles are the styles of an outline that draw one.
var outlineStyles = map[string]bool{"dotted": true, "dashed": true, "solid": true, "double": true, "groove": true,
	"ridge": true, "inset": true, "outset": true, "auto": true}

// tallFamilies says whether a stack of families may draw its letters in a family not known to be of
// ordinary height: one the browser may have (Zapfino), whose letters, and the background behind
// them, rise above and below a line of a height set far past what this package can tell. The
// browser takes the first family it has: the stack is read up to a generic family, which it always
// has; a family of ordinary height it may not have.
func tallFamilies(v string) bool {
	for _, f := range strings.Split(v, ",") {
		f = strings.ToLower(strings.Join(strings.Fields(strings.Trim(strings.TrimSpace(f), `"'`)), " "))
		switch {
		case genericFamilies[f]:
			return false
		case !ordinaryFamilies[f]:
			return true
		}
	}
	return false
}

// genericFamilies are the generic families of ordinary height: cursive and fantasy are not.
var genericFamilies = map[string]bool{"serif": true, "sans-serif": true, "monospace": true, "system-ui": true,
	"ui-sans-serif": true, "ui-serif": true, "ui-monospace": true, "ui-rounded": true}

// ordinaryFamilies are families of text whose letters, with their accents, rise little past a line
// as high as the font size.
var ordinaryFamilies = map[string]bool{"arial": true, "helvetica": true, "helvetica neue": true, "verdana": true,
	"tahoma": true, "trebuchet ms": true, "georgia": true, "times new roman": true, "times": true,
	"courier new": true, "courier": true, "segoe ui": true, "roboto": true, "lucida grande": true,
	"lucida sans unicode": true, "-apple-system": true, "blinkmacsystemfont": true, "calibri": true, "inter": true,
	"sf pro text": true, "sf pro display": true, "open sans": true, "lato": true, "nunito sans": true,
	"nunito": true, "montserrat": true, "source sans pro": true, "noto sans": true, "ubuntu": true,
	"gill sans": true, "avenir": true, "avenir next": true, "optima": true, "palatino": true,
	"palatino linotype": true, "book antiqua": true, "garamond": true, "consolas": true, "menlo": true, "monaco": true}

// tight says whether an element's lines may be lower than its letters: a line height under the
// font size, or one not read. The letters, and a background drawn behind them, then reach past
// the line, over the line before or the line after.
func tight(l look) bool {
	return l.lineUnread || l.lineTight
}

// imageRepeats are the keywords of border-image-repeat.
var imageRepeats = map[string]bool{"stretch": true, "repeat": true, "round": true, "space": true}

// slashParts splits a value on the slashes outside brackets.
func slashParts(v string) ([]string, bool) {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(v); i++ {
		switch v[i] {
		case '(':
			depth++
		case ')':
			if depth--; depth < 0 {
				return nil, false
			}
		case '/':
			if depth == 0 {
				out, start = append(out, v[start:i]), i+1
			}
		}
	}
	if depth != 0 {
		return nil, false
	}
	return append(out, v[start:]), true
}

// call reads name(args) as a whole.
func call(t string) (name, args string, ok bool) {
	open := strings.IndexByte(t, '(')
	if open <= 0 || !strings.HasSuffix(t, ")") {
		return "", "", false
	}
	name = t[:open]
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return "", "", false
		}
	}
	return name, t[open+1 : len(t)-1], true
}

func arguments(args string) []string {
	return strings.FieldsFunc(args, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' })
}

// filterVerdict reads a filter: the opacity it applies, whether it hides, whether it cannot be
// decided, and whether it may draw past the box (past): a shadow, a blur, a filter of the mail's
// SVG (url()), which may flood a region of any size, or a function not read. Only opacity(),
// blur() and drop-shadow() are computed; the color filters (brightness(), hue-rotate()…) can turn
// a text into its background's color, and are undecided but at their neutral value; they draw in
// the box. Internet Explorer's filters are ignored by WebKit; alpha(opacity=0) still counts as
// hiding.
func filterVerdict(v string, s sizes) (opacity float64, hide, undecided, past bool) {
	opacity = 1
	if v == "none" || wide(v) {
		return 1, false, false, false
	}
	if strings.Contains(v, "progid:") || strings.Contains(v, "alpha(") {
		return 1, strings.Contains(v, "opacity=0)") || strings.Contains(v, "opacity=0,"), false, false
	}
	toks, ok := topLevel(v)
	if !ok || len(toks) == 0 {
		return 1, false, true, true
	}
	neutral := map[string]float64{"brightness": 1, "contrast": 1, "saturate": 1, "grayscale": 0, "sepia": 0, "invert": 0}
	for _, t := range toks {
		name, args, ok := call(t)
		if !ok {
			return 1, false, true, true
		}
		args = strings.TrimSpace(args)
		switch name {
		case "opacity":
			f := 1.0
			if args != "" {
				if f, ok = fraction(args); !ok {
					return 1, false, true, true
				}
			}
			opacity *= f
		case "blur":
			if args == "" {
				continue
			}
			px, ok := length(args, s)
			if !ok {
				return 1, false, true, true
			}
			hide = hide || px >= 2
			past = past || px != 0
		case "drop-shadow":
			past = true
		case "hue-rotate":
			if args == "" {
				continue
			}
			a, ok := angle(args)
			if !ok {
				return 1, false, true, true
			}
			undecided = undecided || math.Mod(a, 360) != 0
		default:
			want, known := neutral[name]
			if !known {
				return 1, false, true, true // url(), a function not read: it may draw anywhere
			}
			f := 1.0 // the default of each: grayscale() is full gray
			if args != "" {
				if f, ok = component(args, 1); !ok {
					return 1, false, true, true
				}
			}
			undecided = undecided || f != want
		}
	}
	return opacity, hide, undecided, past
}

func zoom(v string) (float64, bool) {
	switch {
	case v == "normal" || v == "reset" || wide(v):
		return 1, true
	}
	if p, ok := strings.CutSuffix(v, "%"); ok {
		n, ok := number(p)
		return n / 100, ok
	}
	return number(v)
}

type size int

const (
	sizeAny size = iota
	sizeSmall
	sizeUnknown
)

// boxSize says whether a width or a height leaves the text no room: under half a line. A
// percentage is of a box this package does not measure: only 0% is small.
func boxSize(v string, s sizes) size {
	switch v {
	case "auto", "none", "fit-content", "min-content", "max-content", "stretch", "-webkit-fill-available",
		"-moz-available", "inherit", "initial", "unset", "revert", "revert-layer":
		return sizeAny
	}
	if p, ok := strings.CutSuffix(v, "%"); ok {
		switch n, ok := number(p); {
		case !ok:
			return sizeUnknown
		case n <= 0:
			return sizeSmall
		}
		return sizeAny
	}
	px, ok := length(v, s)
	switch {
	case !ok:
		return sizeUnknown
	case px <= 1 || px < s.font/2:
		return sizeSmall
	}
	return sizeAny
}

// offsets reads lengths that move an element: a thousand pixels or more takes it out of the
// screen, as does a percentage of 100 or more of its container.
func offsets(v string, s sizes) (offscreen, undecided bool) {
	toks, ok := topLevel(v)
	if !ok {
		return false, true
	}
	for _, t := range toks {
		switch {
		case wide(t), t == "auto", t == "hanging", t == "each-line":
			continue
		}
		if p, ok := strings.CutSuffix(t, "%"); ok {
			n, ok := number(p)
			if !ok {
				return false, true
			}
			offscreen = offscreen || math.Abs(n) >= 100
			continue
		}
		px, ok := length(t, s)
		if !ok {
			return false, true
		}
		offscreen = offscreen || math.Abs(px) >= 1000
	}
	return offscreen, false
}

// translations reads the lengths of a translation, the same way. A move along z is undecided: under
// a perspective set on an ancestor, it brings the element behind the viewer, or far away.
func translations(parts []string, s sizes) (offscreen, undecided bool) {
	if len(parts) == 0 || len(parts) > 3 {
		return false, true
	}
	if len(parts) == 1 && (parts[0] == "none" || wide(parts[0])) {
		return false, false
	}
	if len(parts) == 3 {
		if z, ok := length(parts[2], s); !ok || z != 0 {
			return false, true
		}
	}
	return offsets(strings.Join(parts, " "), s)
}

// turn is what a transformation does to the text: the smallest scale it leaves on an axis of the
// plane, chained functions multiplied (scale(.3) scale(.1) is .03, and one axis that collapses is
// enough); whether it moves the text out of the screen; whether it draws it mirrored, the plane
// flipped once (scaleX(-1), rotateY(180deg)), which no reader reads; whether it shows its back
// (rotateX(180deg), scaleZ(-1)), which backface-visibility may hide; and whether it cannot be
// decided.
//
// It also says where it takes the box, for the boxes that clip and for the page's edges: its
// largest scale on an axis of the plane (grow); a turn or a shear off the axes, or out of the
// plane (askew); a half turn or a flip (half); a scale below 1 (shrunk); a translation (moved),
// and the part of it to the left and up in pixels when known (dx, dy, 0 or less), else away.
type turn struct {
	scale                float64
	offscreen, undecided bool
	mirror, back         bool
	grow                 float64
	askew, half, shrunk  bool
	moved, away          bool
	dx, dy               float64
}

var (
	stillTurn     = turn{scale: 1, grow: 1}
	undecidedTurn = turn{scale: 1, grow: 1, undecided: true}
)

// axes is what one function does to the axes: the smallest and the largest scale it leaves in the
// plane, and its flips and turns.
type axes struct {
	plane, big   float64
	mirror, back bool
	askew, half  bool
}

func (t turn) then(a axes) turn {
	t.scale *= a.plane
	t.grow *= a.big
	t.mirror = t.mirror != a.mirror
	t.back = t.back != a.back
	t.askew = t.askew || a.askew
	t.half = t.half || a.half
	t.shrunk = t.shrunk || a.plane < 1
	return t
}

// shift adds a translation to the turn, after what the functions written before it do to it: the
// box moves by the translation turned and scaled by them.
func (t turn) shift(x, y string, s sizes) (turn, bool) {
	var es [2]extent
	for i, v := range []string{x, y} {
		if v == "" {
			continue
		}
		e, ok := extentOf(v, s)
		if !ok {
			return t, false
		}
		es[i] = e
	}
	return t.by(es), true
}

// by adds a translation of x and y to the turn.
func (t turn) by(es [2]extent) turn {
	for i, e := range es {
		if e.x == 0 {
			continue
		}
		t.moved = true
		switch {
		case t.askew || t.half || e.unit == '%' && e.x < 0:
			t.away = true // turned, or a share of the box's own size, which this package does not know
		case e.unit == '%':
		case i == 0:
			t.dx += math.Min(0, e.at(0, widestPane)) * t.grow
		default:
			t.dy += math.Min(0, e.at(0, widestPane)) * t.grow
		}
	}
	return t
}

// inPlane is a turn in the plane of deg degrees: none, a half turn, or off the axes.
func inPlane(deg float64) axes {
	switch math.Mod(math.Abs(deg), 360) {
	case 0:
		return axes{plane: 1, big: 1}
	case 180:
		return axes{plane: 1, big: 1, half: true}
	}
	return axes{plane: 1, big: 1, askew: true}
}

// transformVerdict reads a transform.
func transformVerdict(v string, s sizes) turn {
	t := stillTurn
	if v == "none" || wide(v) {
		return t
	}
	toks, ok := topLevel(v)
	if !ok || len(toks) == 0 {
		return undecidedTurn
	}
	for _, tok := range toks {
		name, args, ok := call(tok)
		if !ok {
			return undecidedTurn
		}
		parts := arguments(args)
		switch name {
		case "translate", "translatex", "translatey", "translatez", "translate3d":
			if name == "translatez" {
				parts = append([]string{"0", "0"}, parts...)
			}
			off, und := translations(parts, s)
			if und {
				return undecidedTurn
			}
			t.offscreen = t.offscreen || off
			x, y := parts[0], ""
			switch {
			case name == "translatey":
				x, y = "", parts[0]
			case len(parts) > 1:
				y = parts[1]
			}
			if t, ok = t.shift(x, y, s); !ok {
				return undecidedTurn
			}
		case "scale", "scalex", "scaley", "scalez", "scale3d":
			a, ok := factors(name, parts)
			if !ok {
				return undecidedTurn
			}
			t = t.then(a)
		case "rotate", "rotatez":
			if len(parts) != 1 {
				return undecidedTurn
			}
			a, ok := angle(parts[0])
			if !ok {
				return undecidedTurn
			}
			t = t.then(inPlane(a))
		case "rotatex", "rotatey":
			if len(parts) != 1 {
				return undecidedTurn
			}
			a, ok := angle(parts[0])
			if !ok {
				return undecidedTurn
			}
			t = t.then(tilt(a))
		case "skew", "skewx", "skewy":
			if len(parts) == 0 || len(parts) > 2 {
				return undecidedTurn
			}
			for _, p := range parts {
				a, ok := angle(p)
				if !ok {
					return undecidedTurn
				}
				// A shear near 90° stretches the text into lines.
				if math.Abs(math.Cos(a*math.Pi/180)) < 0.2 {
					t.scale = 0
				}
				t.askew = t.askew || math.Mod(a, 360) != 0
			}
		case "matrix":
			if len(parts) != 6 {
				return undecidedTurn
			}
			var m [6]float64
			for i, p := range parts {
				if m[i], ok = number(p); !ok {
					return undecidedTurn
				}
			}
			// Its translation, in pixels, comes after its own turn: only those written before it
			// apply to it.
			t = t.by([2]extent{{x: m[4]}, {x: m[5]}})
			t = t.then(axes{plane: smallestScale(m[0], m[1], m[2], m[3]), big: largestScale(m[0], m[1], m[2], m[3]),
				mirror: m[0]*m[3]-m[1]*m[2] < 0, askew: m[1] != 0 || m[2] != 0, half: m[0] < 0 || m[3] < 0})
			t.offscreen = t.offscreen || math.Abs(m[4]) >= 1000 || math.Abs(m[5]) >= 1000
		case "perspective":
			if len(parts) != 1 {
				return undecidedTurn
			}
			t.askew = true // what lies nearer grows, about a point this package does not place
		default:
			return undecidedTurn // matrix3d(), rotate3d(), a function this package does not know
		}
	}
	if math.IsNaN(t.scale) {
		return undecidedTurn
	}
	return t
}

// tilt is a turn about the x or the y axis: it shrinks the text by the cosine, and past a quarter
// turn, mirrors it and shows its back.
func tilt(deg float64) axes {
	c := math.Cos(deg * math.Pi / 180)
	return axes{plane: math.Abs(c), big: 1, mirror: c < 0, back: c < 0, askew: math.Mod(deg, 360) != 0}
}

// factors reads the arguments of a scale function: the smaller of its two plane axes, and the
// flips of a negative factor. scale(-1) turns the text upside down without mirroring it.
func factors(name string, parts []string) (axes, bool) {
	want := map[string][2]int{"scale": {1, 2}, "scalex": {1, 1}, "scaley": {1, 1}, "scalez": {1, 1}, "scale3d": {3, 3}}[name]
	if len(parts) < want[0] || len(parts) > want[1] {
		return axes{}, false
	}
	var f []float64
	for _, p := range parts {
		n, ok := component(p, 1)
		if !ok {
			return axes{}, false
		}
		f = append(f, n)
	}
	switch name {
	case "scalez":
		return axes{plane: 1, big: 1, back: f[0] < 0}, true
	case "scale3d":
		return planeFactors(f[0], f[1], f[2]), true
	case "scale":
		if len(f) == 1 {
			f = append(f, f[0])
		}
		return planeFactors(f[0], f[1], 1), true
	case "scalex":
		return planeFactors(f[0], 1, 1), true
	}
	return planeFactors(1, f[0], 1), true
}

// planeFactors is what a scale of factors x, y and z does to the axes.
func planeFactors(x, y, z float64) axes {
	return axes{plane: math.Min(math.Abs(x), math.Abs(y)), big: math.Max(math.Abs(x), math.Abs(y)),
		mirror: x*y < 0, back: z < 0, half: x < 0 || y < 0}
}

// smallestScale is the smaller singular value of the 2×2 matrix [a c; b d]: how much the
// transformation shrinks the text along its worst axis.
func smallestScale(a, b, c, d float64) float64 {
	s := a*a + b*b + c*c + d*d
	det := a*d - b*c
	return math.Sqrt(math.Max(0, (s-math.Sqrt(math.Max(0, s*s-4*det*det)))/2))
}

// largestScale is the larger singular value: how much it magnifies the text along its best axis.
func largestScale(a, b, c, d float64) float64 {
	s := a*a + b*b + c*c + d*d
	det := a*d - b*c
	return math.Sqrt(math.Max(0, (s+math.Sqrt(math.Max(0, s*s-4*det*det)))/2))
}

// scaleProperty reads the scale property: one factor for both axes of the plane, or one each, and
// one for z.
func scaleProperty(v string) turn {
	if v == "none" || wide(v) {
		return stillTurn
	}
	parts := strings.Fields(v)
	if len(parts) == 0 || len(parts) > 3 {
		return undecidedTurn
	}
	f := [3]float64{1, 1, 1}
	for i, p := range parts {
		n, ok := component(p, 1)
		if !ok {
			return undecidedTurn
		}
		f[i] = n
	}
	if len(parts) == 1 {
		f[1] = f[0]
	}
	return stillTurn.then(planeFactors(f[0], f[1], f[2]))
}

// rotateProperty reads the rotate property: a turn in the plane changes nothing; about the x or y
// axis, it is a tilt; about another axis, it is undecided.
func rotateProperty(v string) turn {
	if v == "none" || wide(v) {
		return stillTurn
	}
	parts := strings.Fields(v)
	switch {
	case len(parts) == 1:
		if deg, ok := angle(parts[0]); ok {
			return stillTurn.then(inPlane(deg))
		}
	case len(parts) == 2:
		axis, a := parts[0], parts[1]
		if _, ok := angle(axis); ok {
			axis, a = a, axis
		}
		deg, ok := angle(a)
		if !ok {
			break
		}
		switch axis {
		case "z":
			return stillTurn.then(inPlane(deg))
		case "x", "y":
			return stillTurn.then(tilt(deg))
		}
	}
	return undecidedTurn
}

// clipPathVerdict reads a clip path: hide when it leaves nothing of the element, undecided when it
// leaves part of it, or a shape this package does not measure. inset(), circle(), ellipse() and
// polygon() in percentages are measured.
func clipPathVerdict(v string, s sizes) (hide, undecided bool) {
	if v == "none" || wide(v) {
		return false, false
	}
	toks, ok := topLevel(v)
	if !ok {
		return false, true
	}
	for _, t := range toks {
		switch t {
		case "border-box", "padding-box", "content-box", "margin-box", "fill-box", "stroke-box", "view-box":
			continue
		}
		name, args, ok := call(t)
		if !ok {
			return false, true
		}
		var visible float64 // the share of the element the shape leaves, from 0 to 1; -1: not measured
		switch name {
		case "inset":
			visible = insetShare(args, s)
		case "circle", "ellipse":
			visible = roundShare(args, s)
		case "polygon":
			visible = polygonShare(args)
		default:
			visible = -1 // url(), path(), shape(), rect(), xywh()
		}
		switch {
		case visible < 0:
			undecided = true
		case visible <= 0.25:
			hide = true
		case visible < 0.99:
			undecided = true
		}
	}
	return hide, undecided
}

// percent reads a percentage or zero; any other length is of a box this package does not measure.
func percent(v string, s sizes) (float64, bool) {
	if p, ok := strings.CutSuffix(v, "%"); ok {
		return number(p)
	}
	if px, ok := length(v, s); ok && px == 0 {
		return 0, true
	}
	return 0, false
}

func insetShare(args string, s sizes) float64 {
	values, _, _ := strings.Cut(" "+args+" ", " round ")
	parts := strings.Fields(values)
	if len(parts) == 0 || len(parts) > 4 {
		return -1
	}
	var v [4]float64
	for i, p := range parts {
		n, ok := percent(p, s)
		if !ok {
			return -1
		}
		v[i] = math.Max(0, n)
	}
	switch len(parts) {
	case 1:
		v[1], v[2], v[3] = v[0], v[0], v[0]
	case 2:
		v[2], v[3] = v[0], v[1]
	case 3:
		v[3] = v[1]
	}
	height := math.Max(0, 100-v[0]-v[2]) / 100
	width := math.Max(0, 100-v[1]-v[3]) / 100
	return height * width
}

// roundShare measures circle() and ellipse(): a radius of nothing leaves nothing; the others leave
// part of the element at best, which is not measured.
func roundShare(args string, s sizes) float64 {
	radii, _, _ := strings.Cut(" "+args+" ", " at ")
	for _, r := range strings.Fields(radii) {
		if p, ok := strings.CutSuffix(r, "%"); ok {
			if n, ok := number(p); ok && n <= 1 {
				return 0
			}
		} else if px, ok := length(r, s); ok && px < s.font/2 {
			return 0
		}
	}
	return -1
}

// polygonShare measures a polygon in percentages by its area.
func polygonShare(args string) float64 {
	points := strings.Split(args, ",")
	if len(points) > 0 {
		switch strings.TrimSpace(points[0]) {
		case "nonzero", "evenodd":
			points = points[1:]
		}
	}
	if len(points) < 3 || len(points) > 1000 {
		if len(points) > 0 && len(points) < 3 {
			return 0 // a point or a line
		}
		return -1
	}
	var xs, ys []float64
	for _, p := range points {
		c := strings.Fields(p)
		if len(c) != 2 {
			return -1
		}
		x, ok1 := percent(c[0], defaultSizes)
		y, ok2 := percent(c[1], defaultSizes)
		if !ok1 || !ok2 {
			return -1
		}
		xs, ys = append(xs, x/100), append(ys, y/100)
	}
	area := 0.0
	for i := range xs {
		j := (i + 1) % len(xs)
		area += xs[i]*ys[j] - xs[j]*ys[i]
	}
	return math.Min(1, math.Abs(area)/2)
}

// layer is a gradient or an image a background paints. partial: it may leave some of the box
// uncovered (no-repeat, a size, painted only behind the letters), and what is under it shows there.
// An image is not computed: it paints anyImage.
type layer struct {
	*shades
	partial bool
	image   bool
}

// laidOver is the layer laid over a paint.
func (g layer) laidOver(p paint) paint {
	if g.image {
		return anyImage
	}
	return g.over(p)
}

// background reads what a background shorthand, or background-image, paints: the color, the last
// value that reads as one, and the layers, top first: the gradients, and the images (url(),
// image-set()…), whose colors are not computed. Positions, sizes and keywords are skipped; a value
// read as none of those is undecided, since it may be a color, as is a gradient this package does
// not compute.
func background(prop, v string) (found color, kind colorKind, layers []layer) {
	if wide(v) {
		return color{}, colorKeep, nil
	}
	parts, ok := commas(v)
	if !ok {
		return color{}, colorUndecided, nil
	}
	kind = colorKeep
	for _, part := range parts {
		toks, ok := topLevel(strings.ReplaceAll(part, "/", " / "))
		if !ok {
			return color{}, colorUndecided, nil
		}
		partial := slices.ContainsFunc(toks, func(t string) bool { return partialWords[t] })
		image := false // a layer paints one image: more is not valid, and is read as one
		for _, t := range toks {
			if backgroundWords[t] {
				continue
			}
			if name, args, ok := call(t); ok {
				if gradients[name] {
					stops, ok := gradientStops(name, args)
					if !ok || len(stops) > maxStops || len(layers) >= maxLayers {
						return color{}, colorUndecided, nil
					}
					layers = append(layers, layer{shades: newShades(stops), partial: partial})
					continue
				}
				if images[name] {
					if !image {
						if len(layers) >= maxLayers {
							return color{}, colorUndecided, nil
						}
						layers = append(layers, layer{image: true, partial: partial})
						image = true
					}
					continue
				}
			}
			if _, ok := percent(t, defaultSizes); ok {
				continue
			}
			if _, ok := length(t, defaultSizes); ok {
				continue
			}
			if prop == "background-image" {
				return color{}, colorUndecided, nil
			}
			switch c, k := readColor(t); k {
			case colorConcrete:
				found, kind = c, colorConcrete
			case colorCurrent:
				kind = colorCurrent
			default:
				return color{}, colorUndecided, nil
			}
		}
	}
	return found, kind, layers
}

// partialWords leave part of a box without the layer: a layer that does not repeat, or not both
// ways, or that is sized ("/"), or painted only behind the letters.
var partialWords = map[string]bool{"no-repeat": true, "repeat-x": true, "repeat-y": true, "space": true, "/": true, "text": true}

// commas splits a value on the commas outside brackets.
func commas(v string) ([]string, bool) {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(v); i++ {
		switch v[i] {
		case '(':
			depth++
		case ')':
			if depth--; depth < 0 {
				return nil, false
			}
		case ',':
			if depth == 0 {
				out = append(out, v[start:i])
				start = i + 1
			}
		}
	}
	if depth != 0 {
		return nil, false
	}
	return append(out, v[start:]), true
}

var backgroundWords = map[string]bool{
	"/": true, "none": true, "repeat": true, "repeat-x": true, "repeat-y": true, "no-repeat": true, "space": true,
	"round": true, "scroll": true, "fixed": true, "local": true, "left": true, "right": true, "top": true,
	"bottom": true, "center": true, "auto": true, "cover": true, "contain": true, "border-box": true,
	"padding-box": true, "content-box": true, "text": true,
}

// images are the functions that paint an image. What they paint is not computed here.
var images = map[string]bool{
	"url": true, "image": true, "image-set": true, "-webkit-image-set": true, "cross-fade": true,
	"-webkit-cross-fade": true, "element": true, "-moz-element": true,
}

// gradients are the functions that paint a gradient: their stops are read.
var gradients = map[string]bool{
	"linear-gradient": true, "radial-gradient": true, "conic-gradient": true, "repeating-linear-gradient": true,
	"repeating-radial-gradient": true, "repeating-conic-gradient": true, "-webkit-linear-gradient": true,
	"-webkit-radial-gradient": true, "-webkit-repeating-linear-gradient": true,
	"-webkit-repeating-radial-gradient": true, "-webkit-gradient": true, "-moz-linear-gradient": true,
	"-moz-radial-gradient": true, "-o-linear-gradient": true,
}

// gradientWords are the words of a gradient that are not colors: its direction, its shape, its
// position.
var gradientWords = map[string]bool{
	"to": true, "left": true, "right": true, "top": true, "bottom": true, "center": true, "at": true,
	"circle": true, "ellipse": true, "closest-side": true, "closest-corner": true, "farthest-side": true,
	"farthest-corner": true, "from": true, "contain": true, "cover": true,
}

// gradientStops reads the colors of a gradient, in order. A color it does not compute, a word it
// does not know, or an interpolation space other than the default ("in hsl longer hue" goes round
// the hues) fail.
func gradientStops(name, args string) ([]color, bool) {
	if name == "-webkit-gradient" {
		return webkitGradient(args)
	}
	toks, ok := topLevel(args)
	if !ok {
		return nil, false
	}
	var stops []color
	for _, t := range toks {
		if t == "in" {
			return nil, false
		}
		if gradientWords[t] {
			continue
		}
		if _, ok := angle(t); ok {
			continue
		}
		if _, ok := percent(t, defaultSizes); ok {
			continue
		}
		if _, ok := length(t, defaultSizes); ok {
			continue
		}
		c, k := readColor(t)
		if k != colorConcrete {
			return nil, false
		}
		stops = append(stops, c)
	}
	return stops, len(stops) > 0
}

// webkitGradient reads WebKit's first syntax: -webkit-gradient(linear, left top, left bottom,
// from(#fff), color-stop(50%, red), to(#000)), stops sorted by their position.
func webkitGradient(args string) ([]color, bool) {
	toks, ok := topLevel(args)
	if !ok {
		return nil, false
	}
	type stop struct {
		at float64
		c  color
	}
	var stops []stop
	for _, t := range toks {
		name, inner, ok := call(t)
		if !ok {
			continue // the kind, the points, the radii
		}
		at, value := 0.0, inner
		switch name {
		case "from":
		case "to":
			at = 1
		case "color-stop":
			pos, c, found := strings.Cut(inner, ",")
			if !found {
				return nil, false
			}
			pos = strings.TrimSpace(pos)
			if p, ok := strings.CutSuffix(pos, "%"); ok {
				n, ok := number(p)
				if !ok {
					return nil, false
				}
				at = n / 100
			} else if at, ok = number(pos); !ok {
				return nil, false
			}
			value = c
		default:
			return nil, false
		}
		c, k := readColor(strings.TrimSpace(value))
		if k != colorConcrete {
			return nil, false
		}
		stops = append(stops, stop{at, c})
	}
	slices.SortStableFunc(stops, func(a, b stop) int { return cmp.Compare(a.at, b.at) })
	var out []color
	for _, s := range stops {
		out = append(out, s.c)
	}
	return out, len(out) > 0
}

// below says whether a z-index may draw the box under the boxes around it: a number below zero,
// or a value not read. auto and the values that reset it do not.
func below(v string) bool {
	if v == "auto" || wide(v) {
		return false
	}
	n, err := strconv.Atoi(v)
	return err != nil || n < 0
}
