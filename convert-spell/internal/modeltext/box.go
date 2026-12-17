// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"math"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/net/html/atom"
	"golang.org/x/text/unicode/bidi"
)

// Boxes that clip. A box whose overflow does not show (overflow other than visible, or contain:
// paint) shows of its text only what fits in it. This package does not lay out the page: it
// bounds the width a line may take and the room a box leaves it, and where a line may not fit,
// the text is undecided. A box that clips cuts the lines it cannot hold when its height is
// definite; a line that does not wrap (nowrap, pre), or a word that cannot break, is cut at its
// edge; a box moved out of it (negative margins, offsets, translations, turns) loses what leaves.
// The page itself clips what lies left of it or above it: no scroll reaches there.

const (
	// narrowestPane and widestPane bound the width of the reading pane's text: a phone's, and a
	// large screen's. A box of no defined width is as wide as the pane.
	narrowestPane = 280.0
	widestPane    = 4096.0
	// The most a character takes on a line, in em. In the fonts of knownFaces, nearWidths for the
	// Latin letters, digits and signs (U+0020 to U+017F); farWidth for any other character, in
	// them or in the fonts the system falls back to (3.24 at most, among the fonts of a Mac);
	// wideWidth for the few wideRunes (« ﷽ » takes 6.49 in Geeza Pro). A font of another family
	// may draw letters of any width: Zapfino, on every Mac, draws « & » 2.21 em wide.
	// unknownWidth stands for them.
	farWidth     = 4.0
	wideWidth    = 8.0
	unknownWidth = 1e6
	// unboundedFont stands, in pixels, for a font size this package does not bound (font-size:
	// math, of a depth it does not read).
	unboundedFont = 1e4
	// shiftBound is, in em, how far a box may leave what clips it and lose less than a quarter of
	// a letter.
	shiftBound = 0.25
)

var inf = math.Inf(1)

// frame is what an element's box passes on to its children about the boxes it lies in. Widths
// are in pixels of the element's own zoom.
type frame struct {
	// avail is the narrowest the element's content may be: the widths defined above it, else the
	// narrowest pane. availWide is the widest: the widest pane where no width is defined.
	avail, availWide float64
	// room is how far a line of the element may run from its start before a box above clips it,
	// at the narrowest; roomWide, under the widths defined only. +Inf where nothing clips.
	room, roomWide float64
	// left and top are where the element's content starts in the box that clips it, or in the
	// page: below zero, the start of its text is cut.
	left, top float64
	// The indent of first lines, inherited: its most negative and its most positive.
	indentNeg, indentPos float64
	stretch              float64 // how much wider than normal the letters are drawn (font-stretch)
	// What bounds the width of the letters, inherited. faceUnknown: a family not among
	// knownFaces may draw them. featured: features, alternates or variations of the font change
	// its glyphs. cased: 1 their case changes (text-transform uppercase, capitalize), 2 they are
	// changed otherwise (full-width). smallCaps: a variant of capitals.
	faceUnknown, featured, smallCaps bool
	cased                            byte
	// adjust is the most font-size-adjust may multiply the font size by, 0 where it is none: the
	// adjustment is read against the aspect of a font, and the narrowest of a known font's is above
	// half the one assumed.
	adjust float64
	// White space, inherited. keepsTabs: a tab may be kept, of a width (tab-size) not read.
	// keepsBreaks: a newline is kept, and ends the line, under every value. Else they collapse
	// into a space.
	keepsTabs, keepsBreaks bool
	// noHyphens: a soft hyphen may not be a place where the line breaks (hyphens none).
	noHyphens bool
	// inside: list markers stand in the line (list-style-position inside), of a width a counter
	// or a string of the mail sets.
	inside bool
	// markerDrawn: the list marker is one the mail draws, of any size: a string, an image, a rule
	// of ::marker. Inherited, as list-style is.
	markerDrawn bool
	// blockDir is the direction of the paragraph the element's lines belong to, its block's: 'l',
	// 'r', or 'a' either.
	blockDir byte
	// fixedTable: the table the element lies in is laid out by the widths of its columns
	// (table-layout fixed), not by what its cells hold.
	fixedTable  bool
	clip        bool // a box at or above the element clips its overflow
	heightSized bool // the element's height is definite: a percentage height in it is too
	// crossFree: the element lays its items in a row as high as they are: an item aligned across
	// the row stays in it.
	crossFree bool
	items     bool // the element lays its children out as flex or grid items
	nowrap    bool // lines do not wrap: white-space nowrap or pre
	// unwrapped: a box at or above the element is as wide as its longest line (a width of
	// max-content): no line in it wraps.
	unwrapped    bool
	wrap         int  // overflow-wrap: 0 a word too long stays whole, 1 it breaks at the line's end, 2 anywhere
	breakAll     bool // word-break break-all: a word breaks between any letters
	keepAll      bool // word-break keep-all: no break between ideographs
	contentSized bool // a box at or above the element, under the clip, is as wide as its content: words do not break below it
	vertical     bool // writing-mode: lines run top to bottom
	// turned: a turn at or above the element may take part of its box off the page, or out of a
	// box that clips. Its text is undecided where it can be read: a turn that shrinks it to
	// nothing hides it.
	turned bool
	// overlays, the element's own and not passed on: its box may stand over text it does not hold
	// (overlays).
	overlays bool
	// short: a box at or above the element, other than the root and the body, has a set height:
	// what it holds may run past its bottom, under what follows, which is drawn after it. Where it
	// clips, what it holds is left out already, undecided.
	short bool
	// The element's own, not passed on: how it lies in a line, its horizontal margins, borders
	// and paddings, its defined outer width or -1 (the most, and the least it is in the narrowest
	// pane), and whether it has no box at all.
	flow           byte // 'b' a block, 'i' inline, 'a' a box in the line (inline-block, cell, item, float), 'o' out of the flow, 'c' no box
	insL, insR     float64
	width, widthLo float64
	boxless        bool // display:none
	grows          bool // a cell of a table laid out by what its cells hold: its width is the least it takes
	// unsized, unsizedLo: an image's own, drawn at a width not read: the most it takes, in the
	// widest pane and in the narrowest, inf where no max-width holds it; -1 for any other box.
	unsized, unsizedLo float64
	// empty: what it holds takes no room, by every value: a column's box, or one whose size is
	// contained that skips what it holds (content-visibility:hidden, of no effect inline or in a
	// table).
	empty bool
	// shrinks: a box in the line. Where what it holds may wrap, it is no wider than most, the room
	// what holds it leaves it, unless a run that does not break is wider. A flex item that does not
	// shrink may be wider, but what holds its container takes the least it needs, in Blink as in
	// WebKit: what it holds wraps there.
	shrinks bool
	// shrinkIn: the box, or one that holds it, shrinks to what it holds within a box that clips.
	// What it holds may widen it, and every line of it, those read before too, past the edge.
	shrinkIn bool
	most     float64
	// minWide is the least the box's outer width is in the widest pane, by its min-width; -1 where
	// none. widthLo counts the min-width too.
	minWide float64
	// widens: the element puts at the start and the end of what it holds content of a width this
	// package does not know: a list marker inside, quotes, generated content.
	widens bool
	// leftward: the box lies against the right edge of what holds it, and grows to the left: a
	// float right, a box placed from the right, a box in a container whose direction is right to
	// left. What runs past the width it has there is beyond the left edge of what clips it or of
	// the page, which does not scroll there: limit for what does not wrap (a width defined, a line
	// that does not wrap), in the narrowest pane; limitWide for a word, in the widest. line is the
	// width of the line it lies in, the most it takes where no width is defined.
	leftward               bool
	limit, limitWide, line float64
	// pushed, passed on: the room the boxes at or above the element take before its lines, on the
	// side they start from (the left, or the right of a box that grows to the left), margins,
	// borders and paddings, at most. A thousand pixels of it takes the text out of the pane, as one
	// offset of that length does, however many add up to it.
	pushed float64
}

// defaultFrame is the page's. A word too long stays whole (wrap 0), as a browser lays it; the
// reading pane's sheet breaks it, which its rendering reads (pane.go).
var defaultFrame = frame{avail: narrowestPane, availWide: widestPane, room: inf, roomWide: inf, stretch: 1,
	heightSized: true, flow: 'b', width: -1, widthLo: -1, minWide: -1, blockDir: 'l'}

// extent is a length of a box, in pixels or as a share of the containing block's width or of the
// window's.
type extent struct {
	x    float64
	unit byte // 0 pixels, '%' a share of the containing block, 'w' a share of the window
}

// at is the extent in pixels, for a containing block of cb pixels and a window of window pixels.
func (e extent) at(cb, window float64) float64 {
	switch e.unit {
	case '%':
		return e.x * cb
	case 'w':
		return e.x * window
	}
	return e.x
}

// edges are the lengths a declaration sets on the sides of a box, top, right, bottom and left, or
// its one length (a width, an indent, a translation) in the first.
type edges struct {
	side  [4]extent
	set   uint8 // the sides it sets, a bit each
	none  bool  // a width that defines none: auto, fit-content...
	known bool  // false: a value not read (calc(), inherit)
}

const (
	top = iota
	right
	bottom
	left
)

// boxProperties are those whose lengths frame reads.
var boxProperties = map[string]bool{
	"width": true, "max-width": true, "min-width": true, "inline-size": true, "max-inline-size": true,
	"min-inline-size": true, "height": true, "max-height": true, "block-size": true, "max-block-size": true,
	"text-indent": true, "translate": true, "flex": true, "flex-basis": true,
}

// backgrounds are the properties that may set a background, drawn behind the letters.
var backgrounds = map[string]bool{"background": true, "background-color": true, "background-image": true}

// tableDisplays are those of a table and its parts, whose set height is the least they take.
var tableDisplays = map[string]bool{"table": true, "inline-table": true, "table-row": true, "table-row-group": true,
	"table-header-group": true, "table-footer-group": true, "table-cell": true}

// placing says whether a property may move a box from its place in the flow, place it out of the
// flow, or paint it past its edges: its margins, offsets, translations and turns, its position, a
// reflection, a border image set out of it, an outline, a shadow.
func placing(prop string) bool {
	switch {
	case strings.HasPrefix(prop, "margin"), strings.HasPrefix(prop, "inset"):
		return true
	}
	switch prop {
	case "top", "right", "bottom", "left", "position", "translate", "transform", "rotate", "scale", "offset",
		"offset-path", "zoom", "-webkit-box-reflect", "border-image", "border-image-outset", "outline",
		"outline-style", "text-decoration", "text-decoration-thickness", "text-underline-offset",
		"text-underline-position", "box-shadow", "text-shadow":
		return true
	}
	return false
}

// sideOf says which sides a property of margins, paddings, borders or offsets sets: its
// shorthand order, top right bottom left, or the sides of one or two values.
var sideOf = map[string][]int{
	"": {top, right, bottom, left}, "-top": {top}, "-right": {right}, "-bottom": {bottom}, "-left": {left},
	"-block": {top, bottom}, "-inline": {left, right}, "-block-start": {top}, "-block-end": {bottom},
	"-inline-start": {left}, "-inline-end": {right},
}

func init() {
	for _, base := range []string{"margin", "padding", "inset", "border"} {
		for suffix := range sideOf {
			boxProperties[base+suffix] = true
			if base == "border" {
				boxProperties[base+suffix+"-width"] = true
			}
		}
	}
	for _, p := range []string{"top", "right", "bottom", "left"} {
		boxProperties[p] = true
	}
	for p := range boxProperties {
		relevant[p] = true
	}
	for _, p := range []string{"position", "float", "writing-mode", "overflow-wrap", "word-wrap", "word-break",
		"text-wrap", "text-wrap-mode", "aspect-ratio", "box-sizing", "font-stretch", "font-width",
		"font-variation-settings", "transform-origin", "transform-origin-x", "transform-origin-y", "transform-origin-z",
		"-webkit-transform-origin-x", "-webkit-transform-origin-y", "-webkit-transform-origin-z", "columns",
		"column-count", "column-width",
		"font-feature-settings", "font-variant", "font-variant-alternates", "font-variant-caps", "text-transform",
		"table-layout", "font-variant-east-asian", "font-variant-numeric", "font-variant-ligatures",
		"font-variant-position", "font-language-override", "white-space-collapse", "quotes", "list-style",
		"list-style-position", "content", "flex-direction", "flex-flow", "justify-content", "place-content",
		"-webkit-box-pack", "-webkit-box-direction", "-webkit-box-orient", "-webkit-box-align", "align-items",
		"align-content", "align-self", "place-items", "place-self", "justify-items", "justify-self", "flex-wrap",
		"hyphens", "initial-letter", "-widens", "-replaced", "flex-shrink", "list-style-type", "list-style-image",
		"-marker"} {
		relevant[p] = true
	}
	prefixed["-webkit-transform-origin"] = "transform-origin"
	prefixed["-webkit-writing-mode"] = "writing-mode"
	prefixed["-webkit-margin-after"] = "margin-block-end"
	prefixed["-webkit-padding-after"] = "padding-block-end"
	prefixed["-webkit-border-after"] = "border-block-end"
	prefixed["-webkit-box-sizing"] = "box-sizing"
	prefixed["-webkit-font-feature-settings"] = "font-feature-settings"
	prefixed["-moz-font-feature-settings"] = "font-feature-settings"
	prefixed["-webkit-flex-direction"] = "flex-direction"
	prefixed["-webkit-flex-flow"] = "flex-flow"
	prefixed["-webkit-justify-content"] = "justify-content"
	prefixed["-moz-box-pack"] = "-webkit-box-pack"
	prefixed["-moz-box-direction"] = "-webkit-box-direction"
	prefixed["-moz-box-orient"] = "-webkit-box-orient"
	prefixed["-moz-box-align"] = "-webkit-box-align"
	prefixed["-webkit-flex-wrap"] = "flex-wrap"
	prefixed["-webkit-flex"] = "flex"
	prefixed["-webkit-flex-basis"] = "flex-basis"
	prefixed["-webkit-flex-shrink"] = "flex-shrink"
	prefixed["-webkit-align-items"] = "align-items"
	prefixed["-webkit-align-content"] = "align-content"
	prefixed["-webkit-align-self"] = "align-self"
	prefixed["-webkit-hyphens"] = "hyphens"
	prefixed["-ms-hyphens"] = "hyphens"
	prefixed["-webkit-initial-letter"] = "initial-letter"
}

// readEdges reads the lengths of a box property.
func readEdges(prop, v string, s sizes) (e edges) {
	toks, ok := topLevel(v)
	if !ok || len(toks) == 0 {
		return e
	}
	if strings.HasPrefix(prop, "border") {
		return borderEdges(prop, toks, s)
	}
	var sides []int
	switch prop {
	case "flex":
		// The basis: the value that is not a number.
		basis := ""
		for _, t := range toks {
			if _, ok := number(t); !ok && t != "none" {
				basis = t
				break
			}
		}
		if basis == "" {
			e.none, e.known = true, true
			return e
		}
		toks = []string{basis}
	case "top", "right", "bottom", "left":
		sides = sideOf["-"+prop]
	case "translate":
		// x, y: read as the left and top sides.
		if len(toks) == 1 && (toks[0] == "none" || wide(toks[0])) {
			e.known = true
			return e
		}
		if len(toks) > 3 {
			return e
		}
		for i, t := range toks[:min(len(toks), 2)] {
			x, ok := extentOf(t, s)
			if !ok {
				return e
			}
			side := []int{left, top}[i]
			e.side[side], e.set = x, e.set|1<<side
		}
		e.known = true
		return e
	default:
		if !boxProperties[prop] {
			return e
		}
		if base, suffix, found := strings.Cut(prop, "-"); found && (base == "margin" || base == "padding" || base == "inset") {
			sides = sideOf["-"+suffix]
		} else if !found && (base == "margin" || base == "padding" || base == "inset") {
			sides = sideOf[""]
		}
	}
	if sides == nil { // a width, a height, an indent: one length
		if prop == "text-indent" {
			toks = slicesDelete(toks, "hanging", "each-line")
		}
		if len(toks) != 1 {
			return e
		}
		switch toks[0] {
		case "auto", "none", "fit-content", "min-content", "max-content", "stretch", "-webkit-fill-available",
			"-moz-available", "-webkit-fit-content", "-webkit-min-content", "-webkit-max-content", "content",
			"initial", "unset", "revert", "revert-layer":
			e.none, e.known = true, true
			return e
		}
		x, ok := extentOf(toks[0], s)
		if !ok {
			return e
		}
		e.side[0], e.set, e.known = x, 1, true
		return e
	}
	return spread(e, sides, toks, func(t string) (extent, bool) {
		if t == "auto" {
			return extent{}, true
		}
		return extentOf(t, s)
	})
}

// spread sets the sides of a shorthand from its values: one for all, two for each pair, four
// in order.
func spread(e edges, sides []int, toks []string, read func(string) (extent, bool)) edges {
	if len(toks) == 1 && wide(toks[0]) {
		return e
	}
	if len(toks) > len(sides) && !(len(sides) == 4 && len(toks) <= 4) {
		return e
	}
	var xs []extent
	for _, t := range toks {
		x, ok := read(t)
		if !ok {
			return e
		}
		xs = append(xs, x)
	}
	for i, side := range sides {
		var x extent
		switch {
		case len(sides) == 4:
			// top right bottom left: 1, 2 (vertical horizontal), 3 (top horizontal bottom), 4.
			x = xs[[][]int{nil, {0, 0, 0, 0}, {0, 1, 0, 1}, {0, 1, 2, 1}, {0, 1, 2, 3}}[len(xs)][i]]
		case len(xs) == 1:
			x = xs[0]
		default:
			x = xs[i]
		}
		e.side[side], e.set = x, e.set|1<<side
	}
	e.known = true
	return e
}

// borderEdges reads the widths of a border: its width values, or the width in a shorthand.
func borderEdges(prop string, toks []string, s sizes) (e edges) {
	name := strings.TrimSuffix(strings.TrimPrefix(prop, "border"), "-width")
	sides, ok := sideOf[name]
	if !ok {
		return e
	}
	width := func(t string) (extent, bool) {
		switch t {
		case "thin":
			return extent{x: 1}, true
		case "medium":
			return extent{x: 3}, true
		case "thick":
			return extent{x: 5}, true
		}
		x, ok := extentOf(t, s)
		return x, ok && x.unit == 0
	}
	if strings.HasSuffix(prop, "-width") {
		return spread(e, sides, toks, width)
	}
	// A shorthand: its width is the token that reads as one; none is 3 pixels, medium.
	w := extent{x: 3}
	for _, t := range toks {
		if x, ok := width(t); ok {
			w = x
		} else if t[0] >= '0' && t[0] <= '9' || t[0] == '.' || strings.HasPrefix(t, "calc(") {
			return e
		}
	}
	for _, side := range sides {
		e.side[side], e.set = w, e.set|1<<side
	}
	e.known = true
	return e
}

func slicesDelete(toks []string, drop ...string) []string {
	var out []string
	for _, t := range toks {
		keep := true
		for _, d := range drop {
			keep = keep && t != d
		}
		if keep {
			out = append(out, t)
		}
	}
	return out
}

// windowUnits are the units of the window's width, or height: the reading pane's.
var windowUnits = []string{"svmin", "svmax", "lvmin", "lvmax", "dvmin", "dvmax", "vmin", "vmax", "svw", "lvw",
	"dvw", "svh", "lvh", "dvh", "svi", "lvi", "dvi", "svb", "lvb", "dvb", "vw", "vh", "vi", "vb"}

// extentOf reads one length of a box.
func extentOf(t string, s sizes) (extent, bool) {
	if p, ok := strings.CutSuffix(t, "%"); ok {
		n, ok := number(p)
		return extent{x: n / 100, unit: '%'}, ok
	}
	for _, u := range windowUnits {
		if p, ok := strings.CutSuffix(t, u); ok {
			n, ok := number(p)
			return extent{x: n / 100, unit: 'w'}, ok
		}
	}
	px, ok := length(t, s)
	return extent{x: px}, ok
}

// widthProperties are those whose value the box weighs, inherit included: as a width not read.
var widthProperties = map[string]bool{
	"width": true, "inline-size": true, "max-width": true, "max-inline-size": true, "min-width": true,
	"min-inline-size": true,
}

// boxDecls gathers an element's declarations that place its box and its lines.
type boxDecls struct {
	displays, uaDisplays             []string
	visibilities                     []string // content-visibility
	spaces, uaSpaces                 []string // white-space, text-wrap, text-wrap-mode
	positions, floats, uaFloats      []string // uaFloats: from align, only where the mail sets none
	widths, uaWidths, maxes, mins    []edges
	bases                            []edges // flex-basis, the basis of flex
	rigid                            bool    // flex-shrink 0: an item that does not shrink
	unwrapped                        bool    // a width or min-width of max-content
	replaced                         bool    // an image: in the line, a box of its width
	imaged                           bool    // content draws an image in place of what it holds
	heights, maxHeights              []edges
	layouts                          []string // table-layout
	sizing                           []string // box-sizing
	aspect                           bool
	margins, paddings, borders, offs [4][]extent
	uaPaddings                       [4][]extent // the markup's: they take room, the cascade may drop them
	indents                          []extent
	indentKept                       bool // a value that keeps the parent's indent
	translations                     []edges
	clip, unknown                    bool
	unplaced                         bool // a value that places the box, not read: it may place it anywhere
	outside                          bool // painted past the box: a reflection, a border image set out of it, an outline, a filter
	paints                           bool // a background, or a border drawn: behind the letters, as high as they are
	marker                           bool // a list marker the mail draws: a string, an image, a rule of ::marker
	inset                            bool // an offset other than auto: a sticky box sticks by it
	// The turns: of transform, and of the scale and rotate properties, which come before it.
	askew, half, shrunk      bool
	growT, growP             float64
	moved, away, before      bool
	dx, dy                   float64
	origins                  []string // transform-origin
	columns                  bool     // lines laid in columns, narrower than the box
	zooms                    []float64
	wraps, wordBreaks, modes []string
	stretches                []float64
	// What bounds the width of the letters: font families, features, case, size adjustment.
	faces, features, cases, caps, adjusts []string
	whites, uaWhites, collapses           []string // white-space, white-space-collapse
	listStyles, hyphens                   []string // list-style, list-style-position; hyphens
	content                               bool     // the content property replaces what the element holds
	widens                                bool     // generated content, an initial letter
	// How a flex or grid container lays its items, and an item itself: direction and alignment.
	flexes, crosses []string // alignments along the line of items, and across it
}

// add files a declaration, with its reading if it was read.
func (b *boxDecls) add(d decl, r reading) {
	v := d.value
	// What is drawn behind the letters, as high as they are: a background, a border with a style.
	switch {
	case backgrounds[d.prop]:
		b.paints = b.paints || v != "transparent" && v != "none" && !wide(v)
	case styledBorder(d.prop):
		b.paints = b.paints || r.drawn
	}
	switch d.prop {
	case "display":
		if d.ua {
			b.uaDisplays = append(b.uaDisplays, v)
		} else {
			b.displays = append(b.displays, v)
		}
	case "white-space", "text-wrap", "text-wrap-mode":
		if d.ua {
			b.uaSpaces = append(b.uaSpaces, v)
		} else {
			b.spaces = append(b.spaces, v)
		}
		if d.prop == "white-space" && d.ua {
			b.uaWhites = append(b.uaWhites, v)
		} else if d.prop == "white-space" {
			b.whites = append(b.whites, v)
		}
	case "white-space-collapse":
		b.collapses = append(b.collapses, v)
	case "list-style", "list-style-position":
		b.listStyles = append(b.listStyles, v)
		b.marker = b.marker || d.prop == "list-style" && drawnMarker(v)
	case "list-style-type", "list-style-image":
		b.marker = b.marker || drawnMarker(v)
	case "-marker":
		b.marker = true
	case "content":
		b.content = b.content || v != "normal" && v != "none" && !wide(v)
		b.imaged = b.imaged || drawsImage(v)
	case "-widens":
		b.widens = true
	case "-replaced":
		b.replaced = true
	case "initial-letter":
		b.widens = b.widens || v != "normal" && v != "initial" && v != "unset" && v != "revert" && v != "revert-layer"
	case "hyphens":
		b.hyphens = append(b.hyphens, v)
	case "flex-direction", "flex-flow", "flex-wrap", "justify-content", "-webkit-box-pack", "-webkit-box-direction",
		"-webkit-box-orient", "justify-items", "justify-self":
		b.flexes = append(b.flexes, v)
	case "align-items", "align-content", "align-self", "-webkit-box-align":
		b.crosses = append(b.crosses, v)
	case "place-content", "place-items", "place-self":
		b.flexes, b.crosses = append(b.flexes, v), append(b.crosses, v)
	case "position":
		b.positions = append(b.positions, v)
	case "float":
		if d.ua {
			b.uaFloats = append(b.uaFloats, v)
		} else {
			b.floats = append(b.floats, v)
		}
	case "box-sizing":
		b.sizing = append(b.sizing, v)
	case "aspect-ratio":
		b.aspect = b.aspect || v != "auto" && !wide(v)
	case "overflow", "overflow-x", "overflow-y", "overflow-block", "overflow-inline":
		for t := range strings.FieldsSeq(v) {
			b.clip = b.clip || t != "visible" && !wide(t)
		}
	case "contain":
		for t := range strings.FieldsSeq(v) {
			b.clip = b.clip || t == "paint" || t == "content" || t == "strict"
			if t == "size" || t == "strict" {
				b.heights = append(b.heights, edges{}) // as high as if empty, or as contain-intrinsic-* says
			}
		}
	case "content-visibility":
		b.visibilities = append(b.visibilities, v)
		if v == "auto" {
			b.heights = append(b.heights, edges{}) // contained in size while out of sight
		}
	case "container-type", "container":
		// A container of a type in size is contained in size. The shorthand gives the type after
		// "/". A value filled in elsewhere does not come here: applied takes it for undecided.
		kind := v
		if d.prop == "container" {
			_, kind, _ = strings.Cut(v, "/")
		}
		if slices.ContainsFunc(strings.Fields(kind), func(t string) bool {
			return t != "normal" && t != "inline-size" && t != "scroll-state"
		}) {
			b.heights = append(b.heights, edges{})
		}
	case "width", "inline-size":
		if d.ua {
			b.uaWidths = append(b.uaWidths, r.e)
		} else {
			b.widths = append(b.widths, r.e)
		}
		b.unwrapped = b.unwrapped || strings.Contains(v, "max-content")
		// A width not read (inherit, a calc() this package does not follow) may be any: in a box
		// that clips, it may take the text past the edge.
		b.unknown = b.unknown || !r.e.known
	case "max-width", "max-inline-size":
		// One not read only narrows the lines, which the widths weigh at none.
		b.maxes = append(b.maxes, r.e)
	case "min-width", "min-inline-size":
		b.mins = append(b.mins, r.e)
		b.unwrapped = b.unwrapped || strings.Contains(v, "max-content")
		b.unknown = b.unknown || !r.e.known
	case "flex", "flex-basis":
		b.bases = append(b.bases, r.e)
		b.rigid = b.rigid || d.prop == "flex" && shrinkless(v)
	case "flex-shrink":
		n, ok := number(v)
		b.rigid = b.rigid || ok && n == 0 || !ok && !slicesContains([]string{"initial", "unset", "revert", "revert-layer"}, v)
	case "height", "block-size":
		b.heights = append(b.heights, r.e)
	case "max-height", "max-block-size":
		b.maxHeights = append(b.maxHeights, r.e)
	case "table-layout":
		b.layouts = append(b.layouts, v)
	case "text-indent":
		switch {
		case inherits(v):
			b.indentKept = true
		case v == "initial":
			b.indents = append(b.indents, extent{})
		case !r.e.known:
			b.unknown = true
		case !r.e.none:
			b.indents = append(b.indents, r.e.side[0])
		}
	case "translate":
		b.translations = append(b.translations, r.e)
	case "transform", "scale", "rotate":
		t := r.t
		b.askew, b.half, b.shrunk = b.askew || t.askew, b.half || t.half, b.shrunk || t.shrunk
		if d.prop == "transform" {
			b.growT = math.Max(b.growT, t.grow)
			b.moved, b.away = b.moved || t.moved, b.away || t.away
			b.dx, b.dy = math.Min(b.dx, t.dx), math.Min(b.dy, t.dy)
		} else {
			b.growP = math.Max(b.growP, t.grow)
			b.before = b.before || t.askew || t.half
		}
	case "transform-origin":
		b.origins = append(b.origins, v)
	case "transform-origin-x", "transform-origin-y", "transform-origin-z", "-webkit-transform-origin-x",
		"-webkit-transform-origin-y", "-webkit-transform-origin-z":
		// One coordinate of the origin, which this package does not read: the center of the turns
		// may be anywhere, as an origin without a value says (originValue).
		b.origins = append(b.origins, "")
	case "columns", "column-count", "column-width":
		b.columns = b.columns || v != "auto" && v != "auto auto" && !wide(v)
	case "zoom":
		if r.ok && r.x > 0 {
			b.zooms = append(b.zooms, r.x)
		}
	case "overflow-wrap", "word-wrap":
		b.wraps = append(b.wraps, v)
	case "word-break":
		b.wordBreaks = append(b.wordBreaks, v)
	case "writing-mode":
		b.modes = append(b.modes, v)
	case "font-stretch", "font-width":
		b.stretches = append(b.stretches, stretchOf(v))
	case "font":
		b.stretches = append(b.stretches, 1)
		if inherits(v) {
			b.stretches[len(b.stretches)-1] = -1
		}
		for t := range strings.FieldsSeq(v) {
			if x := stretchOf(t); x > 1 {
				b.stretches[len(b.stretches)-1] = x
			}
			if strings.Contains(t, "caps") {
				b.caps = append(b.caps, t)
			}
		}
		b.faces = append(b.faces, shorthandFaces(v))
	case "font-variation-settings":
		if strings.Contains(v, "wdth") {
			b.stretches = append(b.stretches, 2)
		}
		b.features = append(b.features, v)
	case "font-family":
		b.faces = append(b.faces, v)
	case "font-feature-settings", "font-variant-alternates", "font-variant-east-asian", "font-variant-numeric",
		"font-variant-position", "font-language-override":
		b.features = append(b.features, v)
	case "font-variant", "font-variant-ligatures":
		if d.prop == "font-variant" {
			b.caps = append(b.caps, v)
		}
		for t := range strings.FieldsSeq(v) {
			if !plainVariant[t] && !strings.Contains(t, "caps") && t != "unicase" {
				b.features = append(b.features, t)
			}
		}
	case "font-variant-caps":
		b.caps = append(b.caps, v)
	case "text-transform":
		b.cases = append(b.cases, v)
	case "font-size-adjust":
		b.adjusts = append(b.adjusts, v)
	default:
		if !boxProperties[d.prop] {
			return
		}
		if !r.e.known {
			b.unknown = b.unknown || !wide(v)
			return
		}
		var into *[4][]extent
		switch {
		case strings.HasPrefix(d.prop, "margin"):
			into = &b.margins
		case strings.HasPrefix(d.prop, "padding") && d.ua:
			into = &b.uaPaddings
		case strings.HasPrefix(d.prop, "padding"):
			into = &b.paddings
		case strings.HasPrefix(d.prop, "border"):
			into = &b.borders
		default:
			into = &b.offs
			for t := range strings.FieldsSeq(v) {
				b.inset = b.inset || t != "auto"
			}
		}
		for side := range 4 {
			if r.e.set&(1<<side) != 0 {
				into[side] = append(into[side], r.e.side[side])
			}
		}
	}
}

// padded says whether the box has a padding or a border above or below it, of any width.
func (b *boxDecls) padded() bool {
	some := func(e extent) bool { return e.x > 0 }
	return slices.ContainsFunc(b.paddings[top], some) || slices.ContainsFunc(b.paddings[bottom], some) ||
		slices.ContainsFunc(b.borders[top], some) || slices.ContainsFunc(b.borders[bottom], some)
}

// stretchOf reads a width of the letters: a keyword or a percentage; narrower than normal is 1.
// plainVariant are the words of font-variant that keep the font's own glyphs: its defaults, and
// ligatures turned off.
var plainVariant = map[string]bool{
	"normal": true, "none": true, "initial": true, "common-ligatures": true, "contextual": true,
	"no-common-ligatures": true, "no-discretionary-ligatures": true, "no-historical-ligatures": true,
	"no-contextual": true,
}

// keeps reads a value of white-space or white-space-collapse: whether it may keep tabs, and
// whether it keeps newlines. A value not read may keep tabs, and keeps no newline.
func keeps(v string, in frame) (tabs, breaks bool) {
	if inherits(v) {
		return in.keepsTabs, in.keepsBreaks
	}
	tabs = false
	for t := range strings.FieldsSeq(v) {
		switch t {
		case "normal", "nowrap", "collapse", "wrap", "initial", "discard", "auto", "balance", "pretty", "stable":
		case "pre-line", "preserve-breaks":
			breaks = true
		case "pre", "pre-wrap", "break-spaces", "preserve":
			tabs, breaks = true, true
		default:
			tabs = true
		}
	}
	return tabs, breaks
}

// shrinkless says whether a value of flex keeps an item from shrinking: none, a shrink factor of 0,
// a value not read.
func shrinkless(v string) bool {
	toks, ok := topLevel(v)
	if !ok || len(toks) == 0 {
		return true
	}
	if len(toks) == 1 {
		switch toks[0] {
		case "none", "inherit":
			return true
		}
	}
	n := 0
	for _, t := range toks {
		x, ok := number(t)
		switch {
		case ok:
			n++
			if n == 2 {
				return x == 0
			}
		case strings.Contains(t, "("):
			return true
		}
	}
	return false
}

// aligned says whether a value of the alignment or direction of a flex or grid container, or of
// an item, lays its items from the start edge: what runs past the box runs past its end. Else it
// may run past its start, beyond the page's left or what clips it.
func aligned(v string) bool {
	for t := range strings.FieldsSeq(v) {
		switch t {
		case "safe":
			return true // past the box, it falls back to the start
		case "normal", "stretch", "start", "flex-start", "self-start", "left", "baseline", "first",
			"space-between", "initial", "unset", "revert", "revert-layer", "row", "column", "nowrap", "wrap",
			"horizontal", "vertical", "inline-axis", "block-axis", "justify", "auto", "legacy", "unsafe":
		default:
			return false
		}
	}
	return true
}

// floatsRight says whether a value of float may lay the box against the right edge, in a line of
// direction dir.
func floatsRight(v string, dir byte) bool {
	switch v {
	case "left", "none", "initial", "unset":
		return false
	case "inline-start":
		return dir != 'l'
	case "inline-end":
		return dir != 'r'
	}
	return true
}

func stretchOf(v string) float64 {
	if inherits(v) {
		return -1 // what the parent has
	}
	if p, ok := strings.CutSuffix(v, "%"); ok {
		if n, ok := number(p); ok {
			return math.Max(1, n/100)
		}
		return 2
	}
	switch v {
	case "semi-expanded":
		return 1.125
	case "expanded":
		return 1.25
	case "extra-expanded":
		return 1.5
	case "ultra-expanded":
		return 2
	}
	return 1
}

// uaBlocks are the elements a browser lays on lines of their own; the others lie in the line. The
// reading pane keeps some of them, and drops the others with their tags, their text in the line
// (web/corps.go).
var uaBlocks = map[atom.Atom]bool{
	atom.P: true, atom.Div: true, atom.Center: true, atom.H1: true, atom.H2: true, atom.H3: true, atom.H4: true,
	atom.H5: true, atom.H6: true, atom.Blockquote: true, atom.Pre: true, atom.Ul: true, atom.Ol: true, atom.Li: true,
	atom.Dl: true, atom.Dt: true, atom.Dd: true, atom.Table: true, atom.Thead: true, atom.Tbody: true,
	atom.Tfoot: true, atom.Tr: true, atom.Caption: true, atom.Colgroup: true, atom.Col: true, atom.Section: true,
	atom.Article: true, atom.Header: true, atom.Footer: true, atom.Aside: true, atom.Main: true, atom.Nav: true,
	atom.Figure: true, atom.Figcaption: true, atom.Hr: true, atom.Html: true, atom.Body: true,
	atom.Address: true, atom.Details: true, atom.Summary: true, atom.Dialog: true, atom.Fieldset: true,
	atom.Legend: true, atom.Form: true, atom.Hgroup: true, atom.Menu: true, atom.Dir: true, atom.Listing: true,
	atom.Plaintext: true, atom.Xmp: true, atom.Optgroup: true, atom.Search: true,
}

// drawsImage says whether a value of content may draw an image, of a size this package does not
// read: one of the functions that paint an image or a gradient, or a value it cannot split.
func drawsImage(v string) bool {
	toks, ok := topLevel(v)
	return !ok || slices.ContainsFunc(toks, func(t string) bool {
		name, _, ok := call(t)
		return ok && (images[name] || gradients[name])
	})
}

// widthAttributes are the elements whose width attribute sizes them.
var widthAttributes = map[atom.Atom]bool{
	atom.Table: true, atom.Td: true, atom.Th: true, atom.Col: true, atom.Colgroup: true, atom.Img: true, atom.Hr: true,
	atom.Marquee: true,
}

// frame computes the element's frame from what it inherits and declares; undecided says its box
// may lose text to what clips it.
func (b *boxDecls) frame(in, out look) (f frame, undecided bool) {
	f = in.frame
	f.flow, f.insL, f.insR, f.width, f.widthLo, f.boxless, f.grows = 'b', 0, 0, -1, -1, false, false
	f.widens, f.leftward, f.limit, f.limitWide, f.line = false, false, inf, inf, inf
	f.shrinks, f.most, f.minWide, f.overlays = false, inf, -1, false
	f.unsized, f.unsizedLo = -1, -1
	font := out.font
	bound := shiftBound * font
	cbLo, cbHi := in.frame.avail, in.frame.availWide

	// What is inherited: wrapping, breaking, direction of lines, width of letters, indent.
	spaces := b.spaces
	if len(spaces) == 0 {
		spaces = b.uaSpaces
	}
	if len(spaces) > 0 {
		f.nowrap = false
		for _, v := range spaces {
			f.nowrap = f.nowrap || nowrapValue(v, in.frame.nowrap)
		}
	}
	// In a box as wide as its longest line, no line wraps: white-space does not change it.
	f.nowrap = f.nowrap || f.unwrapped
	if len(b.wraps) > 0 {
		f.wrap = 2
		for _, v := range b.wraps {
			switch v {
			case "anywhere":
			case "break-word":
				f.wrap = min(f.wrap, 1)
			case "inherit", "unset", "revert", "revert-layer":
				f.wrap = min(f.wrap, in.frame.wrap)
			default:
				f.wrap = 0
			}
		}
	}
	if len(b.wordBreaks) > 0 {
		f.breakAll, f.keepAll = true, false
		for _, v := range b.wordBreaks {
			switch v {
			case "break-all", "break-word":
			case "inherit", "unset", "revert", "revert-layer":
				f.breakAll = f.breakAll && in.frame.breakAll
				f.keepAll = f.keepAll || in.frame.keepAll
			default:
				f.breakAll = false
				f.keepAll = f.keepAll || v == "keep-all"
			}
		}
	}
	if len(b.modes) > 0 {
		f.vertical = false
		for _, v := range b.modes {
			f.vertical = f.vertical || strings.HasPrefix(v, "vertical") || strings.HasPrefix(v, "sideways") ||
				strings.HasPrefix(v, "tb") || inherits(v) && in.frame.vertical
		}
	}
	if len(b.stretches) > 0 {
		f.stretch = 1
		for _, x := range b.stretches {
			if x < 0 {
				x = in.frame.stretch
			}
			f.stretch = math.Max(f.stretch, x)
		}
	}
	b.letters(&f, in.frame)
	whites := append(slices.Clip(b.whites), b.collapses...)
	if len(whites) == 0 {
		whites = b.uaWhites
	}
	if len(whites) > 0 {
		f.keepsTabs, f.keepsBreaks = false, true
		for _, v := range whites {
			tabs, breaks := keeps(v, in.frame)
			f.keepsTabs, f.keepsBreaks = f.keepsTabs || tabs, f.keepsBreaks && breaks
		}
	}
	if len(b.hyphens) > 0 {
		f.noHyphens = false
		for _, v := range b.hyphens {
			f.noHyphens = f.noHyphens || v == "none" || inherits(v) && in.frame.noHyphens
		}
	}
	if len(b.listStyles) > 0 {
		f.inside = false
		for _, v := range b.listStyles {
			for t := range strings.FieldsSeq(v) {
				f.inside = f.inside || t == "inside" || inherits(t) && in.frame.inside
			}
		}
	}
	f.markerDrawn = in.frame.markerDrawn || b.marker
	if len(b.indents) > 0 || b.indentKept {
		f.indentNeg, f.indentPos = 0, 0
		if b.indentKept {
			f.indentNeg, f.indentPos = in.frame.indentNeg, in.frame.indentPos
		}
		for _, x := range b.indents {
			px := x.at(cbHi, widestPane)
			f.indentNeg, f.indentPos = math.Min(f.indentNeg, px), math.Max(f.indentPos, px)
		}
	}

	// How the box lies: a block, in the line, out of the flow, or no box.
	displays := b.displays
	if len(displays) == 0 || slicesContains(displays, "revert", "revert-layer") {
		// revert gives back the markup's display, which the other values may yet beat.
		displays = append(slicesDelete(displays, "revert", "revert-layer"), b.uaDisplays...)
	}
	f.boxless = len(displays) > 0
	columns, contained := len(displays) > 0, true // no display at all: a block of the markup's (hints)
	for _, v := range displays {
		f.boxless = f.boxless && v == "none"
		columns = columns && (v == "table-column" || v == "table-column-group")
		contained = contained && slices.Contains([]string{"block", "flow-root", "list-item", "inline-block", "flex", "grid",
			"inline-flex", "inline-grid"}, v)
	}
	skips := len(b.visibilities) > 0
	for _, v := range b.visibilities {
		skips = skips && v == "hidden"
	}
	f.empty = columns || contained && skips
	absolute, relative, sticky := false, false, false
	for _, p := range b.positions {
		absolute = absolute || p == "absolute" || p == "fixed"
		sticky = sticky || p == "sticky" || p == "-webkit-sticky"
		relative = relative || p == "relative" || sticky
	}
	floats := b.floats
	if len(floats) == 0 {
		floats = b.uaFloats
	}
	floating := false
	for _, v := range floats {
		floating = floating || v != "none" && !wide(v)
	}
	f.flow = flowOf(displays)
	switch {
	case f.flow == 'c':
		f.items, f.crossFree = in.frame.items, in.frame.crossFree
		return f, false
	case absolute:
		f.flow = 'o'
	case floating || in.frame.items || b.replaced && f.flow == 'i':
		f.flow = 'a'
	}
	container := f.flow != 'i'
	f.shrinks = f.flow == 'a'
	f.shrinkIn = in.frame.shrinkIn || f.shrinks && in.frame.clip
	if b.unwrapped && container {
		f.unwrapped, f.nowrap = true, true
	}
	// A min-width, and the basis of a flex item that does not shrink: the least its width is. A
	// basis in percent is of a width not known when the box that holds the container takes its
	// own: it does not widen it.
	mins := b.mins
	if in.frame.items && b.rigid {
		for _, w := range b.bases {
			undecided = undecided || !w.known
			if w.known && !w.none && w.side[0].unit != '%' {
				mins = append(slices.Clip(mins), w)
			}
		}
	}
	sized := f.flow == 'a' || f.flow == 'o' || slicesContains(displays, "table", "inline-table", "table-cell")
	// A table cell (a float or an item is a block): its height, and its row's, are the least they
	// take, the row grows to what it holds. In a table laid out by what its cells hold, so is its
	// width: no line it holds is cut at its edge.
	cell := !absolute && !floating && !in.frame.items && len(displays) > 0
	for _, v := range displays {
		cell = cell && v == "table-cell"
	}
	f.grows = cell && !in.frame.fixedTable
	// In a table laid out by the widths of its columns, a cell is as wide as its column, which the
	// columns' elements or the first row set, not the cell (CSS 2.1, 17.5.2.1): this package does
	// not follow them. A cell there that clips may cut any of what it holds.
	if cell && in.frame.fixedTable && b.clip {
		undecided = true
	}
	if slicesContains(displays, "table", "inline-table") {
		f.fixedTable = false
		for _, v := range b.layouts {
			switch v {
			case "auto", "initial", "unset", "revert", "revert-layer":
			case "inherit":
				f.fixedTable = f.fixedTable || in.frame.fixedTable
			default:
				f.fixedTable = true
			}
		}
	}
	f.items = false
	grid := false
	for _, v := range displays {
		f.items = f.items || strings.Contains(v, "flex") || strings.Contains(v, "grid") || strings.HasSuffix(v, "-box")
		grid = grid || strings.Contains(v, "grid")
	}
	clipBox := b.clip && container
	if container {
		f.blockDir = out.dir
	}
	// What the content property puts in place of what the element holds is not what it reads.
	// Generated content, quotes and a list marker inside stand in its lines, of a width not known.
	if b.content {
		undecided = true
	}
	f.widens = b.widens || f.inside && slicesContains(displays, "list-item", "inline list-item", "list-item block")
	// A box laid against the right edge of what holds it grows to the left: in a container whose
	// lines run right to left, floated right, placed from the right.
	rightward := false
	for _, v := range floats {
		rightward = rightward || floating && floatsRight(v, in.frame.blockDir)
	}
	if container && (in.frame.blockDir != 'l' || rightward || absolute && len(b.offs[right]) > 0) {
		f.leftward, f.limit, f.limitWide = true, in.frame.avail, in.frame.availWide
		if in.frame.clip {
			f.limit, f.limitWide = math.Min(f.limit, in.frame.room), math.Min(f.limitWide, in.frame.roomWide)
		}
		f.line = f.limitWide
	}

	// Margins, borders and paddings: the most each side may take, and the least.
	most := func(xs []extent, cb float64) float64 {
		m := 0.0
		for _, x := range xs {
			m = math.Max(m, x.at(cb, widestPane))
		}
		return m
	}
	least := func(xs []extent, cb float64) float64 {
		m := 0.0
		for _, x := range xs {
			m = math.Min(m, x.at(cb, widestPane))
		}
		return m
	}
	// low is the least a margin may be, signed.
	low := func(xs []extent) float64 {
		if len(xs) == 0 {
			return 0
		}
		m := inf
		for _, x := range xs {
			m = math.Min(m, math.Min(x.at(cbLo, narrowestPane), x.at(cbHi, widestPane)))
		}
		return m
	}
	// What the sides take at most, and the paddings at least: a border's style is not read, and
	// none draws no border.
	var ins, slack [4]float64
	for side := range 4 {
		ins[side] = most(b.margins[side], cbHi) + most(b.borders[side], cbHi) +
			math.Max(most(b.paddings[side], cbHi), most(b.uaPaddings[side], cbHi))
		if xs := b.paddings[side]; len(xs) > 0 {
			slack[side] = inf
			for _, x := range xs {
				slack[side] = math.Min(slack[side], math.Max(0, x.at(cbLo, narrowestPane)))
			}
		}
	}
	bp := ins[left] + ins[right] - most(b.margins[left], cbHi) - most(b.margins[right], cbHi)
	// box-sizing: of several values, border-box leaves the lines the least room, content-box makes
	// the box take the most.
	anyBorder, allBorder := false, len(b.sizing) > 0
	for _, v := range b.sizing {
		anyBorder = anyBorder || v == "border-box"
		allBorder = allBorder && v == "border-box"
	}
	inner := func(w float64) float64 {
		if anyBorder {
			return w - bp
		}
		return w
	}
	outer := func(w float64) float64 {
		if allBorder {
			return w - bp
		}
		return w
	}
	at := func(e extent, i int) float64 {
		if i == 0 {
			return e.at(cbLo, narrowestPane)
		}
		return e.at(cbHi, widestPane)
	}

	// The content's width, in the narrowest pane and in the widest: defined, or what the containing
	// block leaves. Of several values of width, max-width and min-width, any may be the one drawn:
	// the narrowest they give is the room of the lines, the widest the room the box takes. auto is
	// what the containing block leaves; a value not read may be none at all, or any width.
	zoom := 1.0
	for _, z := range b.zooms {
		zoom = math.Max(zoom, z)
	}
	auto := [2]float64{cbLo - ins[left] - ins[right], cbHi - ins[left] - ins[right]}
	inside, outside := auto, auto
	widths := b.widths
	if len(widths) == 0 {
		widths = b.uaWidths
	}
	defined, unread := false, false
	if f.flow != 'i' {
		for k, w := range widths {
			for i := range 2 {
				n, x := auto[i], auto[i]
				switch {
				case !w.known:
					n = 0
				case !w.none:
					n, x = inner(at(w.side[0], i)), outer(at(w.side[0], i))
				}
				if k > 0 {
					n, x = math.Min(inside[i], n), math.Max(outside[i], x)
				}
				inside[i], outside[i] = n, x
			}
			defined, unread = defined || !w.none, unread || !w.known
		}
		capped, uncapped := false, false
		caps := [2]float64{0, 0}
		for _, w := range b.maxes {
			defined = defined || !w.none
			switch {
			case !w.known:
				inside, uncapped = [2]float64{0, 0}, true
			case w.none:
				uncapped = true
			default:
				capped = true
				for i := range 2 {
					inside[i] = math.Min(inside[i], inner(at(w.side[0], i)))
					caps[i] = math.Max(caps[i], outer(at(w.side[0], i)))
				}
			}
		}
		if capped && !uncapped {
			outside[0], outside[1] = math.Min(outside[0], caps[0]), math.Min(outside[1], caps[1])
		}
		// A min-width widens the box; the lines have its room in the widest pane only where every
		// value sets one.
		floor := inf
		for _, w := range mins {
			unread = unread || !w.known
			if !w.known || w.none {
				floor = 0
				continue
			}
			floor = math.Min(floor, inner(at(w.side[0], 1)))
			outside[0], outside[1] = math.Max(outside[0], outer(at(w.side[0], 0))), math.Max(outside[1], outer(at(w.side[0], 1)))
		}
		if len(mins) > 0 {
			inside[1] = math.Max(inside[1], floor)
		}
	}
	lo, hi := math.Max(0, inside[0]), math.Max(0, inside[1])
	f.avail, f.availWide = lo/zoom, math.Max(lo, hi)/zoom
	outLo, outHi := math.Max(0, outside[0]), math.Max(0, outside[1])
	if defined {
		f.width = math.Max(outLo, outHi) + bp + most(b.margins[left], cbHi) + most(b.margins[right], cbHi)
		f.widthLo = outLo + bp + most(b.margins[left], cbLo) + most(b.margins[right], cbLo)
	}
	// An image drawn at a width not read, none set, auto, or inline, where this package reads none:
	// as wide as the image, which it does not read, unless each max-width it may have holds it.
	// unsized and unsizedLo are the most it then takes, in the widest pane and in the narrowest,
	// inf where nothing holds it; -1 otherwise.
	unsized, unsizedLo := -1.0, -1.0
	if (b.replaced || b.imaged) && (len(widths) == 0 || f.flow == 'i' ||
		slices.ContainsFunc(widths, func(w edges) bool { return w.none || !w.known })) {
		unsized, unsizedLo = 0, 0
		for _, w := range b.maxes {
			if !w.known || w.none {
				unsized, unsizedLo = inf, inf
				break
			}
			unsized = math.Max(unsized, outer(at(w.side[0], 1))+bp+most(b.margins[left], cbHi)+most(b.margins[right], cbHi))
			unsizedLo = math.Max(unsizedLo, outer(at(w.side[0], 0))+bp+most(b.margins[left], cbLo)+most(b.margins[right], cbLo))
		}
		if len(b.maxes) == 0 {
			unsized, unsizedLo = inf, inf
		}
	}
	f.unsized, f.unsizedLo = unsized, unsizedLo
	if f.flow != 'i' {
		// What its min-width makes it take at least, in the narrowest pane and in the widest.
		for _, w := range mins {
			if w.known && !w.none {
				f.widthLo = math.Max(f.widthLo, outer(at(w.side[0], 0))+bp+
					most(b.margins[left], cbLo)+most(b.margins[right], cbLo))
				f.minWide = math.Max(f.minWide, outer(at(w.side[0], 1))+bp+
					most(b.margins[left], cbHi)+most(b.margins[right], cbHi))
			}
		}
	}
	f.insL, f.insR = ins[left], ins[right]
	if f.leftward {
		f.pushed += ins[right]
	} else {
		f.pushed += ins[left]
	}
	// The most it takes in the line: its width, or what the containing block leaves, its min-width
	// counted, in pixels of what holds it. A cell of a table laid out by what its cells hold shares
	// the table's width, not less than its own.
	f.most = math.Max(outLo, outHi) + ins[left] + ins[right]
	if f.grows {
		f.most = math.Max(cbHi, f.width)
	}
	if f.leftward {
		// A width not read may be any: it may start past the left edge.
		wider := f.widthLo > f.limit+1 || f.width > f.limitWide+1 || unread
		for _, w := range mins {
			wider = wider || w.known && !w.none && (w.side[0].at(cbLo, narrowestPane) > f.limit+1 ||
				w.side[0].at(cbHi, widestPane) > f.limitWide+1)
		}
		if wider {
			undecided = true // its start is past the left edge
		}
	}

	// Heights: a box that clips and whose height is set, or given by a flex or grid container,
	// cuts the lines it cannot hold; a cell's height is the least it takes, only its max-height
	// counts. Lines that run top to bottom are cut by its width.
	definite, cuts := b.aspect, b.aspect && !cell
	for i, h := range append(b.maxHeights, b.heights...) {
		set := false
		switch {
		case !h.known:
			set = true
		case h.none:
		case h.side[0].unit != '%' || in.frame.heightSized || absolute:
			// A percentage of a definite height, as a cell's set height is to what it holds.
			set = true
		}
		definite = definite || set
		cuts = cuts || set && (!cell || i < len(b.maxHeights))
	}
	f.heightSized = definite || absolute || in.frame.items || !container && in.frame.heightSized
	// A set height, but of a table, a row or a cell, which grow to what they hold, or of an inline
	// box, which has none. A box that may clip is short all the same: the text it holds, of a
	// height not known, is left out already, undecided.
	table := !absolute && !floating && !in.frame.items && len(displays) > 0
	for _, v := range displays {
		table = table && tableDisplays[v]
	}
	f.short = f.short || definite && !table && f.flow != 'i'

	// Flex and grid: a container that may lay its items from elsewhere than its start edge (end,
	// center, reversed), or an item that aligns itself so; a grid, whose items may stand over one
	// another; items in what clips or from the right, whose order and shrinking are not followed.
	// What goes past the start edge, or under another item, is not known. Across a row whose
	// height is what its items take, an item aligned anyhow stays inside it.
	unaligned, across, column := false, false, f.vertical
	for _, v := range b.flexes {
		unaligned = unaligned || !aligned(v)
		for t := range strings.FieldsSeq(v) {
			column = column || t == "column" || t == "column-reverse" || t == "vertical" || t == "block-axis"
		}
	}
	for _, v := range b.crosses {
		across = across || !aligned(v)
	}
	f.crossFree = f.items && !grid && !column && !definite
	if f.items && container && (grid || unaligned || across && !f.crossFree || clipBox || in.frame.clip ||
		in.frame.blockDir != 'l' || f.blockDir != 'l') ||
		in.frame.items && container && (unaligned || across && !in.frame.crossFree) {
		undecided = true
	}
	if clipBox && (cuts || in.frame.items) || f.vertical && (clipBox || in.frame.clip) {
		undecided = true
	}

	// Where the box starts: after its margins, moved by offsets and translations.
	moveL := low(b.margins[left])
	moveT := low(b.margins[top])
	if relative || absolute {
		moveL += math.Min(least(b.offs[left], cbHi), -most(b.offs[right], cbHi))
		moveT += math.Min(least(b.offs[top], cbHi), -most(b.offs[bottom], cbHi))
	}
	growP, grow := math.Max(1, b.growP), math.Max(1, b.growP)*math.Max(1, b.growT)
	moveL += b.dx * growP
	moveT += b.dy * growP
	shifted := b.away || b.before && b.moved || in.frame.clip && b.moved
	for _, t := range b.translations {
		switch {
		case !t.known:
			shifted = true
		default:
			x, y := t.side[left], t.side[top]
			if x.unit == '%' || y.unit == '%' {
				shifted = shifted || x.x < 0 || y.x < 0 || in.frame.clip && (x.x != 0 || y.x != 0)
				continue
			}
			moveL += math.Min(0, x.at(cbHi, widestPane))
			moveT += math.Min(0, y.at(cbHi, widestPane))
			shifted = shifted || in.frame.clip && (math.Abs(x.x) >= bound || math.Abs(y.x) >= bound)
		}
	}
	boxL, boxT := in.frame.left+moveL, in.frame.top+moveT
	f.left = boxL + slack[left]
	f.top = boxT + slack[top]
	// The start of its text: its first line pulled left by a negative indent.
	start := f.left
	if f.flow != 'i' {
		start += f.indentNeg
	}
	if start < -bound || shifted || b.unknown && in.frame.clip {
		undecided = true
	}

	// Turns: one off the axes, a magnification, or a half turn about another point than the box's
	// center, moves part of the box by what its size gives, which this package does not know. The
	// page clips what goes left or up; a box that clips, what goes anywhere.
	origin := originOf(b.origins)
	if b.askew || grow > 1.01 && (origin != 'z' || in.frame.clip) || b.half && origin != 'c' ||
		b.shrunk && (origin == 'o' || in.frame.clip && origin == 'n') {
		f.turned = true
	}
	// What is drawn behind the letters of an inline box rises as high as they do: in a family that
	// may rise far, past a line height set. It rises further by the box's paddings and borders
	// above and below, which take no room in the line: over the line before and the line after.
	f.overlays = absolute || sticky && b.inset || overlays(b, relative, grow, origin) || b.paints && tight(out) ||
		b.paints && f.flow == 'i' && (out.tallFont && !out.lineHeight.normal || b.unknown || b.padded())
	// A first line pulled left by a negative indent is drawn before the start of its box: what is
	// painted in it, an inline's background or border, an image, a box in the line, may stand over
	// the text there, of the cell before. Letters do not hide letters: a list's hanging indent, of
	// text, stands.
	f.overlays = f.overlays || in.frame.indentNeg < 0 && (f.flow == 'a' || f.flow == 'i' && b.paints)
	// A list marker the mail draws, a string of blocks, an image, is of any size: outside, it is
	// drawn before the item's box, over the text there, of the cell before. Inside, it is taken
	// out the same: which of the two holds is not followed apart.
	f.overlays = f.overlays || f.markerDrawn && slices.ContainsFunc(displays, func(v string) bool {
		return strings.Contains(v, "list-item")
	})
	if in.frame.clip {
		// In what clips, what moves or grows leaves it: a turn, a magnification, a box placed
		// anywhere, a box wider than the room, a margin that pulls the lines' end out.
		offs := false
		for side := range 4 {
			offs = offs || least(b.offs[side], cbHi) <= -bound || most(b.offs[side], cbHi) >= bound
		}
		over := f.width >= 0 && f.width > in.frame.roomWide+1
		for _, w := range mins {
			over = over || w.known && !w.none && w.side[0].at(cbLo, narrowestPane) > in.frame.roomWide+1
		}
		// Wider than the room, in a box that shrinks to what it holds within one that clips: it
		// widens that box, and the lines read before it, whose ends the edge then cuts. They are
		// not taken back: the whole text is undecided, as under a box that stands over it. So
		// does an image of a width not read that no max-width holds in the room.
		if (over || unsized > in.frame.roomWide+1) && in.frame.shrinkIn {
			f.overlays = true
		}
		if zoom > 1.01 || absolute || relative && offs || over ||
			f.top < -bound || least(b.margins[right], cbHi) <= -bound || least(b.margins[bottom], cbHi) <= -bound {
			undecided = true
		}
	}

	// The room of the lines.
	switch {
	case f.flow == 'i':
		// Its text is in its parent's lines: the room is theirs.
	case clipBox:
		f.clip = true
		f.left, f.top = slack[left], slack[top]
		switch {
		case f.grows:
			f.room, f.roomWide = inf, inf // as wide as what it holds
		case sized && !defined && (slicesContains(displays, "table-cell") || in.frame.items):
			// A table cell, a flex or grid item: its width may be a share of the table's or the
			// container's, which this package does not read.
			f.room, f.roomWide = 0, f.availWide
		case sized && !defined:
			f.room, f.roomWide = inf, inf // as wide as what it holds
		default:
			f.room, f.roomWide = f.avail, f.availWide
		}
		if in.frame.clip {
			f.room = math.Min(f.room, (in.frame.room-ins[left]-ins[right])/zoom)
			f.roomWide = math.Min(f.roomWide, (in.frame.roomWide-ins[left]-ins[right])/zoom)
		}
	case in.frame.clip:
		f.room, f.roomWide = (in.frame.room-ins[left]-ins[right])/zoom, (in.frame.roomWide-ins[left]-ins[right])/zoom
		if defined && !f.grows {
			f.room, f.roomWide = math.Min(f.room, f.avail), math.Min(f.roomWide, f.availWide)
		}
	}
	if b.columns {
		f.room = 0 // a column's width, a share of the box's, is not read
	}
	f.contentSized = in.frame.contentSized || sized
	if clipBox && !in.frame.clip {
		f.contentSized = sized
	}
	return f, undecided
}

// overlays says whether a box placed in the flow may stand over text it does not hold, which it may
// cover: moved by offsets or a translation, pulled by a negative margin, turned or magnified past
// its own place, or painted past it, by a reflection or a border image set out of it. Which text it covers depends on a layout this package does not do. Any move
// counts, however small: moves add up through nested boxes, and through boxes that follow one
// another, which this package does not follow; a bound on each box would not bound their sum. A
// box placed out of the flow, or that sticks to the edge of what scrolls, may stand anywhere: the
// caller says so before.
func overlays(b *boxDecls, relative bool, grow float64, origin byte) bool {
	// A value that places the box, not read, may place it anywhere (unplaced, style.go). A
	// translation in transform moves the box (moved), however far (away).
	if b.unplaced || b.outside || b.askew || b.moved || b.half && origin != 'c' || grow > 1.01 {
		return true
	}
	// An extent is its number times pixels, or a width, which is never negative: its sign is the
	// number's.
	for side := range 4 {
		for _, e := range b.margins[side] {
			if e.x < 0 {
				return true
			}
		}
		for _, e := range b.offs[side] {
			if relative && e.x != 0 {
				return true
			}
		}
	}
	for _, t := range b.translations {
		if t.side[left].x != 0 || t.side[top].x != 0 {
			return true
		}
	}
	return false
}

// originOf places the center of the turns, transform-origin, the furthest of its values: 'c' the
// box's center, 'z' its start corner, 'i' elsewhere in the box, 'n' right of and below its start,
// 'o' elsewhere.
func originOf(values []string) byte {
	if len(values) == 0 {
		return 'c'
	}
	worst := originValue(values[0])
	for _, v := range values[1:] {
		o := originValue(v)
		switch {
		case o == worst:
		case (o == 'c' || o == 'z' || o == 'i') && (worst == 'c' || worst == 'z' || worst == 'i'):
			worst = 'i'
		case o == 'o' || worst == 'o':
			worst = 'o'
		default:
			worst = 'n'
		}
	}
	return worst
}

func originValue(v string) byte {
	switch v {
	case "initial", "unset", "revert", "revert-layer":
		return 'c'
	case "inherit":
		return 'o'
	}
	toks := strings.Fields(v)
	if len(toks) == 0 || len(toks) > 3 {
		return 'o'
	}
	if len(toks) == 3 {
		if toks[2] != "0" && toks[2] != "0px" {
			return 'o'
		}
		toks = toks[:2]
	}
	// One value places x, or y for top and bottom; the other stays at the center.
	x, y := "center", "center"
	switch {
	case len(toks) == 1 && (toks[0] == "top" || toks[0] == "bottom"):
		y = toks[0]
	case len(toks) == 1:
		x = toks[0]
	case toks[0] == "top" || toks[0] == "bottom" || toks[1] == "left" || toks[1] == "right":
		x, y = toks[1], toks[0]
	default:
		x, y = toks[0], toks[1]
	}
	cx, cy := originPart(x), originPart(y)
	switch {
	case cx == 'c' && cy == 'c':
		return 'c'
	case cx == 'z' && cy == 'z':
		return 'z'
	case cx != 'n' && cx != 'o' && cy != 'n' && cy != 'o':
		return 'i'
	case cx != 'o' && cy != 'o':
		return 'n'
	}
	return 'o'
}

// originPart places one coordinate of transform-origin: 'c' the center, 'z' the start, 'i' within
// the box, 'n' past its start by a length, 'o' before its start or not read.
func originPart(t string) byte {
	switch t {
	case "center", "50%":
		return 'c'
	case "left", "top", "0", "0%", "0px":
		return 'z'
	case "right", "bottom":
		return 'i'
	}
	if p, ok := strings.CutSuffix(t, "%"); ok {
		n, ok := number(p)
		switch {
		case !ok || n < 0:
			return 'o'
		case n <= 100:
			return 'i'
		}
		return 'n'
	}
	if _, ok := length(t, sizes{font: 16, rem: 16}); !ok || strings.HasPrefix(t, "-") {
		return 'o'
	}
	return 'n'
}

// nowrapValue says whether a value of white-space or text-wrap keeps the lines from wrapping.
func nowrapValue(v string, inherited bool) bool {
	switch v {
	case "inherit", "unset", "revert", "revert-layer":
		return inherited
	case "pre", "-webkit-nowrap":
		return true
	}
	for t := range strings.FieldsSeq(v) {
		if t == "nowrap" {
			return true
		}
	}
	return false
}

// flowOf says how a box of these displays lies. Where they disagree, the cascade picks one, which
// this package does not know: a box in the line ('a'), which both clips what it holds and keeps
// the line going.
func flowOf(displays []string) byte {
	inline, block, box := false, false, false
	allContents := len(displays) > 0
	for _, v := range displays {
		allContents = allContents && v == "contents"
		switch {
		case v == "inline" || v == "ruby" || v == "inline flow" || v == "initial" || v == "unset" || v == "contents":
			inline = true
		case strings.HasPrefix(v, "inline") || v == "table-cell" || v == "-webkit-inline-box" || v == "inherit":
			box = true
		case v == "none" || wide(v):
		case slicesContains([]string{"block", "flow-root", "list-item", "flex", "grid", "table", "table-row",
			"table-row-group", "table-header-group", "table-footer-group", "table-caption", "table-column",
			"table-column-group", "-webkit-box", "block flow", "block flow-root", "block flex", "block grid"}, v):
			block = true
		default:
			box = true // a display this package does not know
		}
	}
	switch {
	case allContents:
		return 'c'
	case box || inline && block:
		return 'a'
	case inline:
		return 'i'
	}
	return 'b'
}

// inherits says whether a value of an inherited property gives the parent's: revert does where
// the markup gives none, and the markup's is then another of the values.
func inherits(v string) bool {
	switch v {
	case "inherit", "unset", "revert", "revert-layer":
		return true
	}
	return false
}

func slicesContains(xs []string, want ...string) bool {
	for _, x := range xs {
		for _, w := range want {
			if x == w {
				return true
			}
		}
	}
	return false
}

// letters reads what bounds the width of the letters. Of several values, the widest counts.
func (b *boxDecls) letters(f *frame, in frame) {
	if len(b.faces) > 0 {
		f.faceUnknown = false
		for _, v := range b.faces {
			switch v {
			case "inherit", "unset", "revert", "revert-layer":
				f.faceUnknown = f.faceUnknown || in.faceUnknown
			case "initial":
			default:
				f.faceUnknown = f.faceUnknown || !knownFamilies(v)
			}
		}
	}
	if len(b.features) > 0 {
		f.featured = false
		for _, v := range b.features {
			switch v {
			case "inherit", "unset", "revert", "revert-layer":
				f.featured = f.featured || in.featured
			case "normal", "initial":
			default:
				f.featured = true
			}
		}
	}
	if len(b.caps) > 0 {
		f.smallCaps = false
		for _, v := range b.caps {
			switch v {
			case "inherit", "unset", "revert", "revert-layer":
				f.smallCaps = f.smallCaps || in.smallCaps
			case "normal", "none", "initial":
			default:
				f.smallCaps = f.smallCaps || strings.Contains(v, "caps") || strings.Contains(v, "unicase")
			}
		}
	}
	if len(b.cases) > 0 {
		f.cased = 0
		for _, v := range b.cases {
			switch v {
			case "inherit", "unset", "revert", "revert-layer":
				f.cased = max(f.cased, in.cased)
			case "none", "lowercase", "initial", "full-size-kana":
			case "uppercase", "capitalize":
				f.cased = max(f.cased, 1)
			default:
				f.cased = 2
			}
		}
	}
	if len(b.adjusts) > 0 {
		f.adjust = 0
		for _, v := range b.adjusts {
			switch v {
			case "inherit", "unset", "revert", "revert-layer":
				f.adjust = math.Max(f.adjust, in.adjust)
			case "none", "initial":
			case "from-font":
				f.adjust = math.Max(f.adjust, 2)
			default:
				if a, ok := sizeAdjust(v); ok {
					f.adjust = math.Max(f.adjust, 2*a)
				} else {
					f.adjust = unknownWidth
				}
			}
		}
	}
}

// knownFaces are the families whose letters were measured, in their weights and styles, or
// whose metrics a measured font copies (Carlito Calibri's, Caladea Cambria's), and the generic
// families, drawn in a system's text fonts. Fonts of display, of hands, of ornaments are left out,
// and Baskerville, whose bold italic gives a combining mark 31.9 em.
var knownFaces = map[string]bool{
	"serif": true, "sans-serif": true, "monospace": true, "system-ui": true, "ui-serif": true,
	"ui-sans-serif": true, "ui-monospace": true, "ui-rounded": true, "-apple-system": true,
	"blinkmacsystemfont": true, "arial": true, "arial narrow": true, "arial black": true, "helvetica": true,
	"helvetica neue": true, "verdana": true, "tahoma": true, "trebuchet ms": true, "georgia": true,
	"times": true, "times new roman": true, "courier": true, "courier new": true, "lucida grande": true,
	"menlo": true, "monaco": true, "andale mono": true, "avenir": true, "avenir next": true, "gill sans": true,
	"futura": true, "optima": true, "palatino": true, "didot": true, "impact": true, "comic sans ms": true,
	"american typewriter": true, "rockwell": true, "cochin": true, "bodoni 72": true, "inter": true,
	"roboto": true, "open sans": true, "lato": true, "montserrat": true, "poppins": true, "source sans 3": true,
	"noto sans": true, "carlito": true, "calibri": true, "caladea": true, "cambria": true, "gelasio": true,
	"segoe ui": true, "consolas": true,
}

// knownFamilies says whether every family of a list is known: any of them may be the one drawn.
func knownFamilies(list string) bool {
	if strings.ContainsAny(list, "()") {
		return false // var(), a function: not read
	}
	any := false
	for _, f := range strings.Split(list, ",") {
		f = strings.Join(strings.Fields(strings.Trim(strings.TrimSpace(f), `"'`)), " ")
		if !knownFaces[f] {
			return false
		}
		any = true
	}
	return any
}

// shorthandFaces is the list of families of a font shorthand: none read is unknown, and so is a
// system font (caption, menu), of the system's face and size.
func shorthandFaces(v string) string {
	switch v {
	case "inherit", "unset", "revert", "revert-layer", "initial":
		return v
	}
	_, _, families, ok := fontShorthand(v, defaultSizes)
	if !ok {
		return "("
	}
	return families
}

// letterWidth is the most a character takes on a line, in em, in the frame's font.
func (f frame) letterWidth(r rune) float64 {
	switch {
	case f.faceUnknown || f.featured:
		return unknownWidth
	case wideRune(r):
		return wideWidth
	case zeroWidth(r):
		return 0
	case r < 0x20 || r > 0x17F || nearWidths[r-0x20] == 0:
		if f.adjust > 0 {
			return unknownWidth // drawn by a fallback font, adjusted to its own aspect
		}
		return farWidth
	case f.cased == 0 && !f.smallCaps:
		return float64(nearWidths[r-0x20]) / 100
	case r < 0x7F && f.cased < 2:
		// A change of case keeps an ASCII letter to one, drawn as itself or as its capital.
		return float64(max(nearWidths[r-0x20], nearWidths[unicode.ToUpper(r)-0x20])) / 100
	}
	return farWidth // ß in capitals is SS
}

// zeroWidth says whether a character takes no room on a line: a combining mark of the Latin
// diacritics, a joiner, a mark of direction, a selector of variation, a tag. Other marks and
// format characters may take room: the Arabic number signs, the vowels of some fonts.
func zeroWidth(r rune) bool {
	return r >= 0x300 && r <= 0x36F || r >= 0x1AB0 && r <= 0x1AFF || r >= 0x1DC0 && r <= 0x1DFF ||
		r >= 0x20D0 && r <= 0x20FF || r >= 0xFE20 && r <= 0xFE2F || r >= 0x200B && r <= 0x200F ||
		r >= 0x202A && r <= 0x202E || r >= 0x2060 && r <= 0x206F || r == 0xFEFF ||
		r >= 0xFE00 && r <= 0xFE0F || r >= 0xE0000 && r <= 0xE01EF
}

// wideRune says whether a character may take more than farWidth: the long dashes, the Arabic
// ligatures of whole words, cuneiform and hieroglyphs.
func wideRune(r rune) bool {
	return r == 0x2E3A || r == 0x2E3B || r >= 0xFDFA && r <= 0xFDFD || r >= 0x12000 && r <= 0x1254F ||
		r >= 0x13000 && r <= 0x1345F
}

// ideograph says whether a line may break before and after a character, as between ideographs.
func ideograph(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) || r >= 0x3000 && r <= 0x303F ||
		r >= 0xFF00 && r <= 0xFFEF
}

// edges are the room of the frame's lines: what the boxes that clip leave them and, where they run
// right to left and end at the left, where the page does not scroll, the frame's width.
func (f frame) edges() (room, roomWide float64) {
	room, roomWide = f.room, f.roomWide
	if f.blockDir != 'l' {
		room, roomWide = math.Min(room, f.avail), math.Min(roomWide, f.availWide)
	}
	return room, roomWide
}

// cut follows a text along its line and says whether an edge may cut part of it: a run that
// cannot break, longer than the room. run is how far the line has run since it may last have
// broken; total, all the text read, which bounds the width of a box in the line. Widths are the
// most they may be: the largest font, spacing, and letter.
func (x *extractor) cut(s string, l look) bool {
	f := l.frame
	room, roomWide := f.edges()
	limited := room < inf || roomWide < inf
	room, roomWide = room-f.indentPos, roomWide-f.indentPos
	em := l.fontHi * f.stretch
	if f.adjust > 0 {
		em *= f.adjust
	}
	letter, word := math.Max(0, l.letterHi), math.Max(0, l.wordHi)
	// A word breaks at the line's end where overflow-wrap allows it, but in a box as wide as its
	// content: there, its width is the longest word's.
	words := !f.breakAll && (f.wrap == 0 || f.wrap == 1 && f.contentSized)
	// Where directions mix, the line is not drawn in the order of the text: what runs past the
	// edge may be any part of it, written already. From where they mix, what was written of the
	// line, or of the word that does not break, is taken back if it runs over.
	follows := limited && (f.nowrap || words)
	if follows && (l.dir != f.blockDir || f.blockDir == 'a' || l.override != 0) {
		x.mix()
	}
	// Content of a width not known stands somewhere in the lines (a rule for generated content
	// whose element is not known).
	over := follows && x.widens && meaningful(s)
	for _, r := range s {
		if r == '\t' && !f.keepsTabs || (r == '\n' || r == '\r') && !f.keepsBreaks {
			r = ' ' // white space that collapses
		}
		w := 0.0
		switch r {
		case '\n', '\r':
			x.endRun()
			continue
		case '\t':
			w = unknownWidth // a tab, of a tab-size not read
		default:
			w = em*f.letterWidth(r) + letter
		}
		if wordSeparator(r) {
			w += word
		}
		if follows && mixes(r, f.blockDir) {
			x.mix()
		}
		if !f.nowrap && (r == ' ' || r == '\t' || r == '\u200b' || r == '\u00ad' && !f.noHyphens) {
			// The line may break after it: it takes room in the box, not in the run.
			x.total += w
			x.endRun()
			continue
		}
		breaks := !f.nowrap && !f.keepAll && ideograph(r)
		if breaks {
			x.endRun()
		}
		x.run += w
		x.total += w
		x.widest = math.Max(x.widest, x.run)
		if f.nowrap {
			x.stiff = math.Max(x.stiff, x.run)
		}
		if f.nowrap && x.run > room+0.5 || !f.nowrap && words && x.run > roomWide+0.5 {
			over = true
			x.takeBack()
		}
		if breaks || f.breakAll && !f.nowrap {
			x.endRun()
		}
	}
	if over {
		x.takeBack()
	}
	return over
}

// wordSeparator says whether word-spacing widens a character: the spaces, white space, and the
// separators of words of some scripts.
func wordSeparator(r rune) bool {
	switch r {
	case '\t', '\n', '\r', '\f', 0x1361, 0x10100, 0x10101, 0x1039F, 0x1091F:
		return true
	}
	return unicode.Is(unicode.Zs, r)
}

// mixes says whether a character, in a paragraph of direction dir, makes the line run in more
// than one direction: a letter or a number of the other, an Arabic number, a mark that embeds,
// overrides or isolates.
func mixes(r rune, dir byte) bool {
	var c bidi.Class
	switch {
	case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z':
		c = bidi.L
	case r >= '0' && r <= '9':
		c = bidi.EN
	case r < 0x80:
		return false
	default:
		p, _ := bidi.LookupRune(r)
		c = p.Class()
	}
	switch c {
	case bidi.L, bidi.EN:
		return dir != 'l'
	case bidi.R, bidi.AL:
		return dir != 'r'
	case bidi.AN, bidi.LRE, bidi.RLE, bidi.LRO, bidi.RLO, bidi.PDF, bidi.LRI, bidi.RLI, bidi.FSI, bidi.PDI:
		return true
	}
	return false
}

// drawnMarker says whether a value of list-style, list-style-type or list-style-image draws a
// marker the mail sets: a string, an image, symbols(). A name the browser does not know is a
// decimal; one an @counter-style of the mail defines leaves the whole text undecided (extract.go).
func drawnMarker(v string) bool {
	return strings.ContainsAny(v, `"'`) || strings.Contains(v, "(")
}
