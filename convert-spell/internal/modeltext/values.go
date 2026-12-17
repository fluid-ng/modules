// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"math"
	"strconv"
	"strings"
)

// color is a color with its opacity, each part from 0 to 1.
type color struct{ r, g, b, a float64 }

var white = color{1, 1, 1, 1}

// over lays c on an opaque background.
func (c color) over(bg color) color {
	return color{c.r*c.a + bg.r*(1-c.a), c.g*c.a + bg.g*(1-c.a), c.b*c.a + bg.b*(1-c.a), 1}
}

// luminance is the relative luminance of an opaque color, as WCAG defines it.
func (c color) luminance() float64 {
	lin := func(v float64) float64 {
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.r) + 0.7152*lin(c.g) + 0.0722*lin(c.b)
}

// contrast is the WCAG contrast ratio between two opaque colors, from 1 to 21.
func contrast(x, y color) float64 {
	lx, ly := x.luminance(), y.luminance()
	if lx < ly {
		lx, ly = ly, lx
	}
	return (lx + 0.05) / (ly + 0.05)
}

func indexOf(parts []string, s string) int {
	for i, p := range parts {
		if p == s {
			return i
		}
	}
	return -1
}

func parseHex(h string) (color, bool) {
	for _, r := range h {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return color{}, false
		}
	}
	switch len(h) {
	case 3, 4:
		var b strings.Builder
		for _, r := range h {
			b.WriteRune(r)
			b.WriteRune(r)
		}
		h = b.String()
	case 6, 8:
	default:
		return color{}, false
	}
	return fromHex(h), true
}

// fromHex reads rrggbb or rrggbbaa, already checked.
func fromHex(h string) color {
	part := func(i int) float64 {
		n, _ := strconv.ParseUint(h[i:i+2], 16, 8)
		return float64(n) / 255
	}
	c := color{part(0), part(2), part(4), 1}
	if len(h) == 8 {
		c.a = part(6)
	}
	return c
}

// darkSystem are the system colors that WebKit paints otherwise in a dark page.
var darkSystem = map[string]string{
	"canvas": "1e1e1e", "window": "1e1e1e", "canvastext": "ffffff", "windowtext": "ffffff", "linktext": "9e9eff",
	"visitedtext": "d0adf0", "activetext": "ff9e9e", "graytext": "ffffff3f", "field": "ffffff3f",
	"fieldtext": "ffffffd8", "buttonface": "ffffff3f", "buttontext": "ffffffd8", "highlight": "3f638bcc",
	"highlighttext": "ffffff",
}

// inDark writes a value as a dark page reads it: its system colors are those of WebKit in the dark.
func inDark(v string) string {
	var b strings.Builder
	for i := 0; i < len(v); {
		j := i
		for j < len(v) && (v[j] >= 'a' && v[j] <= 'z' || v[j] == '-' || v[j] >= '0' && v[j] <= '9' || v[j] == '_' || v[j] == '\\') {
			j++
		}
		if j == i {
			b.WriteByte(v[i])
			i++
			continue
		}
		word := v[i:j]
		if hex, ok := darkSystem[word]; ok && (i == 0 || v[i-1] != '#') {
			word = "#" + hex
		}
		b.WriteString(word)
		i = j
	}
	return b.String()
}

// legacyColor reads a color attribute (bgcolor, <font color>, <body text>) as HTML does, which
// reads nearly anything: "fffffe" without its # is near white, "fff" is near black.
func legacyColor(v string) (color, bool) {
	v = strings.TrimSpace(v)
	low := strings.ToLower(v)
	if low == "" || low == "transparent" {
		return color{}, false
	}
	if hex, ok := named[low]; ok {
		return fromHex(hex), true
	}
	if len(low) == 4 && low[0] == '#' {
		if c, ok := parseHex(low[1:]); ok {
			return c, true
		}
	}
	var b strings.Builder
	for _, r := range v {
		if r > 0xFFFF {
			b.WriteString("00")
		} else {
			b.WriteRune(r)
		}
	}
	s := []rune(b.String())
	if len(s) > 128 {
		s = s[:128]
	}
	if len(s) > 0 && s[0] == '#' {
		s = s[1:]
	}
	for i, r := range s {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			s[i] = '0'
		}
	}
	for len(s) == 0 || len(s)%3 != 0 {
		s = append(s, '0')
	}
	n := len(s) / 3
	comp := [3][]rune{s[:n], s[n : 2*n], s[2*n:]}
	if n > 8 {
		for i := range comp {
			comp[i] = comp[i][n-8:]
		}
		n = 8
	}
	for n > 2 && comp[0][0] == '0' && comp[1][0] == '0' && comp[2][0] == '0' {
		for i := range comp {
			comp[i] = comp[i][1:]
		}
		n--
	}
	var c [3]float64
	for i := range comp {
		if n > 2 {
			comp[i] = comp[i][:2]
		}
		x, _ := strconv.ParseUint(string(comp[i]), 16, 8)
		c[i] = float64(x) / 255
	}
	return color{c[0], c[1], c[2], 1}, true
}

func hsl(h, s, l float64) (float64, float64, float64) {
	h = math.Mod(math.Mod(h, 360)+360, 360) / 360
	if s == 0 {
		return l, l, l
	}
	q := l * (1 + s)
	if l >= 0.5 {
		q = l + s - l*s
	}
	p := 2*l - q
	hue := func(t float64) float64 {
		t = math.Mod(t+1, 1)
		switch {
		case t < 1.0/6:
			return p + (q-p)*6*t
		case t < 0.5:
			return q
		case t < 2.0/3:
			return p + (q-p)*(2.0/3-t)*6
		}
		return p
	}
	return hue(h + 1.0/3), hue(h), hue(h - 1.0/3)
}

func number(s string) (float64, bool) {
	n, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return n, err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
}

// fraction reads 0.5 or 50% as 0.5, within 0 and 1.
func fraction(s string) (float64, bool) {
	if p, ok := strings.CutSuffix(s, "%"); ok {
		n, ok := number(p)
		return clamp(n / 100), ok
	}
	n, ok := number(s)
	return clamp(n), ok
}

func clamp(v float64) float64 { return math.Max(0, math.Min(1, v)) }

// viewport is the reading pane's size taken for the units relative to the window: a translation
// of 100vw then reads as out of the screen.
const viewport = 1000

// sizes are what relative lengths are read against: the font size em refers to, and the root
// element's, which rem refers to. em is the element's own font size, but in font-size itself,
// where it is its parent's.
type sizes struct{ font, rem float64 }

// defaultSizes are a browser's: 16 px.
var defaultSizes = sizes{16, 16}

// length reads a CSS length in pixels. em and % are of the font size; the window's units of a
// 1000 px window. A length it cannot read fails: the caller decides what that means.
func length(v string, s sizes) (float64, bool) {
	factor, px, ok := relative(v, s.rem)
	return factor*s.font + px, ok
}

// relative reads a length as a share of the font size, or as pixels: em, % and the other units of
// the font are a share of it, the others are pixels. A bare number is a share; length refuses it
// but at zero. It lets a value be read before the font size it refers to is known.
func relative(v string, rem float64) (factor, px float64, ok bool) {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "0" {
		return 0, 0, true
	}
	i := len(v)
	for i > 0 && (v[i-1] >= 'a' && v[i-1] <= 'z' || v[i-1] == '%') {
		i--
	}
	x, ok := number(v[:i])
	if !ok {
		return 0, 0, false
	}
	switch unit := v[i:]; unit {
	case "em", "ic":
		return x, 0, true
	case "ex", "ch":
		return x / 2, 0, true
	case "cap":
		return x * 0.7, 0, true
	case "lh":
		return x * 1.2, 0, true
	case "%":
		return x / 100, 0, true
	case "":
		return 0, 0, x == 0
	case "rem":
		return 0, x * rem, true
	case "rlh":
		return 0, x * rem * 1.2, true
	default:
		px, ok := absoluteUnits[unit]
		return 0, x * px, ok
	}
}

// absoluteUnits are the units that do not depend on the element, in pixels.
var absoluteUnits = map[string]float64{
	"px": 1, "pt": 4.0 / 3, "pc": 16, "in": 96, "cm": 96 / 2.54, "mm": 96 / 25.4, "q": 96 / 101.6,
	"vw": viewport / 100, "vh": viewport / 100, "vi": viewport / 100, "vb": viewport / 100,
	"vmin": viewport / 100, "vmax": viewport / 100, "svw": viewport / 100, "svh": viewport / 100,
	"lvw": viewport / 100, "lvh": viewport / 100, "dvw": viewport / 100, "dvh": viewport / 100,
}

// fontSize reads a font-size value in pixels, from the parent's: keywords, lengths, percentages.
func fontSize(v string, parent sizes) (float64, bool) {
	v = strings.ToLower(strings.TrimSpace(v))
	if px, ok := fontKeywords[v]; ok {
		return px, true
	}
	switch v {
	case "smaller":
		return parent.font / 1.2, true
	case "larger":
		return parent.font * 1.2, true
	}
	return length(v, parent)
}

var fontKeywords = map[string]float64{
	"xx-small": 9, "x-small": 10, "small": 13, "medium": 16, "large": 18, "x-large": 24, "xx-large": 32, "xxx-large": 48,
}

// fontShorthand reads a font shorthand: its size, the first value that reads as one; the line
// height after it (/line-height), and the families after that. font: 0/0 a is a way to hide.
func fontShorthand(v string, parent sizes) (size float64, lh spacing, families string, ok bool) {
	fields := strings.Fields(strings.ToLower(v))
	for i, f := range fields {
		head, tail, slash := strings.Cut(f, "/")
		px, found := fontSize(head, parent)
		if !found {
			continue
		}
		rest := fields[i+1:]
		if slash && tail == "" && len(rest) > 0 {
			tail, rest = rest[0], rest[1:]
		}
		if !slash && len(rest) > 0 && strings.HasPrefix(rest[0], "/") {
			tail, slash, rest = strings.TrimPrefix(rest[0], "/"), true, rest[1:]
			if tail == "" && len(rest) > 0 {
				tail, rest = rest[0], rest[1:]
			}
		}
		lh = spacing{normal: true}
		if slash {
			lh = lineHeight(tail, parent.rem)
		}
		return px, lh, strings.Join(rest, " "), true
	}
	return 0, spacing{}, "", false
}

// spacing is a length that may be relative to the element's own font size, read before that size
// is known: line-height, letter-spacing and the like.
type spacing struct {
	factor, px float64 // the length is factor × the font size + px
	normal     bool    // the property's normal value
	scalable   bool    // a line height of a number or normal: each element reads it against its own font
	ok         bool    // read; normal counts as read
}

// at is the length in pixels for a font size.
func (s spacing) at(font float64) float64 { return s.factor*font + s.px }

// lineHeight reads line-height: normal, a number or a share of the font, or a length.
func lineHeight(v string, rem float64) spacing {
	if v == "normal" {
		return spacing{factor: 1.2, normal: true, scalable: true, ok: true}
	}
	if n, ok := number(v); ok {
		return spacing{factor: n, scalable: true, ok: n >= 0}
	}
	f, px, ok := relative(v, rem)
	return spacing{factor: f, px: px, ok: ok && f >= 0 && px >= 0}
}

// gap reads letter-spacing and word-spacing: normal, or a length, a share of the font.
func gap(v string, rem float64) spacing {
	if v == "normal" {
		return spacing{normal: true, ok: true}
	}
	f, px, ok := relative(v, rem)
	return spacing{factor: f, px: px, ok: ok}
}

// gray is the gray of a luminance.
func gray(l float64) color {
	v := encode(clamp(l))
	return color{v, v, v, 1}
}

// named are CSS's named colors, and the system colors a mail may use for black and white.
var named = map[string]string{
	"aliceblue": "f0f8ff", "antiquewhite": "faebd7", "aqua": "00ffff", "aquamarine": "7fffd4", "azure": "f0ffff",
	"beige": "f5f5dc", "bisque": "ffe4c4", "black": "000000", "blanchedalmond": "ffebcd", "blue": "0000ff",
	"blueviolet": "8a2be2", "brown": "a52a2a", "burlywood": "deb887", "cadetblue": "5f9ea0", "chartreuse": "7fff00",
	"chocolate": "d2691e", "coral": "ff7f50", "cornflowerblue": "6495ed", "cornsilk": "fff8dc", "crimson": "dc143c",
	"cyan": "00ffff", "darkblue": "00008b", "darkcyan": "008b8b", "darkgoldenrod": "b8860b", "darkgray": "a9a9a9",
	"darkgreen": "006400", "darkgrey": "a9a9a9", "darkkhaki": "bdb76b", "darkmagenta": "8b008b",
	"darkolivegreen": "556b2f", "darkorange": "ff8c00", "darkorchid": "9932cc", "darkred": "8b0000",
	"darksalmon": "e9967a", "darkseagreen": "8fbc8f", "darkslateblue": "483d8b", "darkslategray": "2f4f4f",
	"darkslategrey": "2f4f4f", "darkturquoise": "00ced1", "darkviolet": "9400d3", "deeppink": "ff1493",
	"deepskyblue": "00bfff", "dimgray": "696969", "dimgrey": "696969", "dodgerblue": "1e90ff", "firebrick": "b22222",
	"floralwhite": "fffaf0", "forestgreen": "228b22", "fuchsia": "ff00ff", "gainsboro": "dcdcdc",
	"ghostwhite": "f8f8ff", "gold": "ffd700", "goldenrod": "daa520", "gray": "808080", "green": "008000",
	"greenyellow": "adff2f", "grey": "808080", "honeydew": "f0fff0", "hotpink": "ff69b4", "indianred": "cd5c5c",
	"indigo": "4b0082", "ivory": "fffff0", "khaki": "f0e68c", "lavender": "e6e6fa", "lavenderblush": "fff0f5",
	"lawngreen": "7cfc00", "lemonchiffon": "fffacd", "lightblue": "add8e6", "lightcoral": "f08080",
	"lightcyan": "e0ffff", "lightgoldenrodyellow": "fafad2", "lightgray": "d3d3d3", "lightgreen": "90ee90",
	"lightgrey": "d3d3d3", "lightpink": "ffb6c1", "lightsalmon": "ffa07a", "lightseagreen": "20b2aa",
	"lightskyblue": "87cefa", "lightslategray": "778899", "lightslategrey": "778899", "lightsteelblue": "b0c4de",
	"lightyellow": "ffffe0", "lime": "00ff00", "limegreen": "32cd32", "linen": "faf0e6", "magenta": "ff00ff",
	"maroon": "800000", "mediumaquamarine": "66cdaa", "mediumblue": "0000cd", "mediumorchid": "ba55d3",
	"mediumpurple": "9370db", "mediumseagreen": "3cb371", "mediumslateblue": "7b68ee",
	"mediumspringgreen": "00fa9a", "mediumturquoise": "48d1cc", "mediumvioletred": "c71585",
	"midnightblue": "191970", "mintcream": "f5fffa", "mistyrose": "ffe4e1", "moccasin": "ffe4b5",
	"navajowhite": "ffdead", "navy": "000080", "oldlace": "fdf5e6", "olive": "808000", "olivedrab": "6b8e23",
	"orange": "ffa500", "orangered": "ff4500", "orchid": "da70d6", "palegoldenrod": "eee8aa", "palegreen": "98fb98",
	"paleturquoise": "afeeee", "palevioletred": "db7093", "papayawhip": "ffefd5", "peachpuff": "ffdab9",
	"peru": "cd853f", "pink": "ffc0cb", "plum": "dda0dd", "powderblue": "b0e0e6", "purple": "800080",
	"rebeccapurple": "663399", "red": "ff0000", "rosybrown": "bc8f8f", "royalblue": "4169e1",
	"saddlebrown": "8b4513", "salmon": "fa8072", "sandybrown": "f4a460", "seagreen": "2e8b57", "seashell": "fff5ee",
	"sienna": "a0522d", "silver": "c0c0c0", "skyblue": "87ceeb", "slateblue": "6a5acd", "slategray": "708090",
	"slategrey": "708090", "snow": "fffafa", "springgreen": "00ff7f", "steelblue": "4682b4", "tan": "d2b48c",
	"teal": "008080", "thistle": "d8bfd8", "tomato": "ff6347", "turquoise": "40e0d0", "violet": "ee82ee",
	"wheat": "f5deb3", "white": "ffffff", "whitesmoke": "f5f5f5", "yellow": "ffff00", "yellowgreen": "9acd32",
	// System colors, as WebKit paints them in a light page.
	"window": "ffffff", "windowtext": "000000", "canvas": "ffffff", "canvastext": "000000",
	"buttonface": "efefef", "buttontext": "000000", "buttonborder": "767676", "field": "ffffff", "fieldtext": "000000",
	"graytext": "808080", "highlight": "b5d5ff", "highlighttext": "000000", "linktext": "0000ee",
	"visitedtext": "551a8b", "activetext": "ff0000", "mark": "ffff00", "marktext": "000000",
	"selecteditem": "b5d5ff", "selecteditemtext": "000000", "accentcolor": "0a84ff", "accentcolortext": "ffffff",
	"activeborder": "ffffff", "activecaption": "cccccc", "appworkspace": "ffffff", "background": "6363ce",
	"buttonhighlight": "dddddd", "buttonshadow": "888888", "captiontext": "000000", "inactiveborder": "ffffff",
	"inactivecaption": "ffffff", "inactivecaptiontext": "7f7f7f", "infobackground": "fbfcc5", "infotext": "000000",
	"menu": "f7f7f7", "menutext": "000000", "scrollbar": "ffffff", "threeddarkshadow": "666666",
	"threedface": "c0c0c0", "threedhighlight": "dddddd", "threedlightshadow": "c0c0c0", "threedshadow": "888888",
	"windowframe": "cccccc",
}
