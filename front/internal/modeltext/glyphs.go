// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"math"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/bidi"
)

// What draws the letters: a font, its size, the lines across them, their order. Text whose
// letters a reader cannot make out is hidden as much as text not drawn.

// symbolFonts are the fonts installed with the systems that draw pictograms in place of letters:
// « ignore » in Wingdings is a row of symbols. Mail clients use them for bullets. Those of Linux
// (URW's, with Ghostscript: Dingbats, and the Symbol it stands for) and macOS's Braille fonts are
// taken as such too, their tables not checked: a text in them is left out,
// the safe side.
var symbolFonts = map[string]bool{
	"wingdings": true, "wingdings 2": true, "wingdings 3": true, "webdings": true, "symbol": true,
	"zapf dingbats": true, "zapfdingbats": true, "itc zapf dingbats": true, "zapfdingbatsitc": true,
	"marlett": true, "mt extra": true, "bookshelf symbol 7": true, "ms outlook": true,
	"ms reference specialty": true, "segoe mdl2 assets": true, "segoe fluent icons": true,
	"holomdl2 assets": true, "bodoni ornaments": true, "lastresort": true, "last resort": true,
	"dingbats": true, "d050000l": true, "standard symbols ps": true, "standard symbols l": true, "s050000l": true,
	"apple braille": true, "apple braille outline 6 dot": true, "apple braille outline 8 dot": true,
	"apple braille pinpoint 6 dot": true, "apple braille pinpoint 8 dot": true,
}

// symbolFont says whether a list of families names a font of symbols. Any of them may be the one
// drawn: those before it may be missing.
func symbolFont(families string) bool {
	for _, f := range strings.Split(families, ",") {
		f = strings.Join(strings.Fields(strings.Trim(strings.TrimSpace(f), `"'`)), " ")
		if symbolFonts[f] {
			return true
		}
	}
	return false
}

// sizeAdjust reads font-size-adjust: the share of the font size the letters are drawn at. The
// value is a height or a width relative to the font size, divided by the font's own: the largest
// a font has is taken, which draws the letters smallest.
func sizeAdjust(v string) (float64, bool) {
	fields := strings.Fields(v)
	if len(fields) == 0 || len(fields) > 2 {
		return 0, false
	}
	aspect := 0.6 // ex-height
	if len(fields) == 2 {
		a, known := map[string]float64{"ex-height": 0.6, "cap-height": 0.75, "ch-width": 0.62, "ic-width": 1, "ic-height": 1}[fields[0]]
		if !known {
			return 0, false
		}
		aspect = a
	}
	switch last := fields[len(fields)-1]; last {
	case "none", "from-font":
		return 1, true
	default:
		n, ok := number(last)
		if !ok || n < 0 {
			return 0, false
		}
		return n / aspect, true
	}
}

// decoration reads text-decoration and its longhands: the lines drawn, and their thickness. A word
// it does not read is undecided.
func decoration(prop, v string, rem float64) (lines int, thick spacing, undecided bool) {
	if wide(v) {
		return 0, spacing{}, false
	}
	if prop == "text-decoration-thickness" {
		return 0, thickness(v, rem), false
	}
	toks, ok := topLevel(v)
	if !ok {
		return 0, spacing{}, true
	}
	for _, t := range toks {
		switch t {
		case "none", "solid", "double", "dotted", "dashed", "wavy", "blink", "spelling-error", "grammar-error":
			continue
		case "underline":
			lines |= underline
			continue
		case "overline":
			lines |= overline
			continue
		case "line-through":
			lines |= lineThrough
			continue
		}
		if prop == "text-decoration-line" {
			return 0, spacing{}, true
		}
		if sp := thickness(t, rem); sp.ok {
			thick = sp
			continue
		}
		if _, k := readColor(t); k != colorUndecided {
			continue
		}
		return 0, spacing{}, true
	}
	return lines, thick, false
}

func thickness(v string, rem float64) spacing {
	if v == "auto" || v == "from-font" {
		return spacing{ok: true}
	}
	f, px, ok := relative(v, rem)
	return spacing{factor: f, px: px, ok: ok}
}

// stroke reads -webkit-text-stroke and its width: a line drawn along the letters' edges, which
// fills them when thick, or erases them in the background's color.
func stroke(v string, rem float64) spacing {
	toks, ok := topLevel(v)
	if !ok || wide(v) {
		return spacing{}
	}
	width := spacing{ok: true}
	for _, t := range toks {
		switch t {
		case "thin":
			width = spacing{px: 1, ok: true}
			continue
		case "medium":
			width = spacing{px: 3, ok: true}
			continue
		case "thick":
			width = spacing{px: 5, ok: true}
			continue
		}
		if f, px, ok := relative(t, rem); ok {
			width = spacing{factor: f, px: px, ok: true}
			continue
		}
		if _, k := readColor(t); k != colorUndecided {
			continue
		}
		return spacing{}
	}
	return width
}

// tabSize reads tab-size: a number of spaces, taken at their widest, or a length.
func tabSize(v string, rem float64) spacing {
	if n, ok := number(v); ok {
		return spacing{factor: n * 0.6, ok: n >= 0}
	}
	f, px, ok := relative(v, rem)
	return spacing{factor: f, px: px, ok: ok}
}

// borderVerdict reads the widths of a border: a thousand pixels or more pushes the text out of
// the screen. Styles and colors are skipped; a function it does not read is undecided.
func borderVerdict(v string, s sizes) (offscreen, undecided bool) {
	if wide(v) {
		return false, false
	}
	toks, ok := topLevel(v)
	if !ok {
		return false, true
	}
	for _, t := range toks {
		if borderWords[t] {
			continue
		}
		if px, ok := length(t, s); ok {
			offscreen = offscreen || math.Abs(px) >= 1000
			continue
		}
		if _, k := readColor(t); k != colorUndecided {
			continue
		}
		if _, _, ok := call(t); ok {
			return false, true // calc(), min(): a width not computed
		}
		// Another word: the declaration is not valid, and the browser drops it.
	}
	return offscreen, false
}

var borderWords = map[string]bool{
	"none": true, "hidden": true, "dotted": true, "dashed": true, "solid": true, "double": true,
	"groove": true, "ridge": true, "inset": true, "outset": true, "thin": true, "medium": true, "thick": true,
}

// reversed says whether a bidi override in direction dir draws text in an order no reader reads:
// letters and digits of the other direction come out backwards (« ignore » is « erongi »). One
// letter alone is not reversed; across elements, letters may join into a word that is, so any
// letter of the other direction counts. dir 'a' stands for either direction.
func reversed(s string, dir byte) bool {
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			continue
		}
		p, _ := bidi.LookupRune(r)
		switch p.Class() {
		case bidi.L, bidi.EN, bidi.AN:
			if dir != 'l' {
				return true
			}
		case bidi.R, bidi.AL:
			if dir != 'r' {
				return true
			}
		}
	}
	return false
}
