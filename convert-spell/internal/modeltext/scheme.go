// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"slices"
	"strings"
)

// Color schemes. An element is drawn light or dark as its color-scheme says, the page's where it
// says nothing (<meta name="color-scheme">), and where it allows both, as the reader prefers. The
// system colors it declares are those of its scheme: CanvasText, the color of the root's text
// where none is set, is black in a light page and white in a dark one. A child of another scheme
// than its parent keeps the color it inherits, or may draw it in its own (style.go). A text of the
// mail is judged in each scheme the reader may have.
const (
	schemeLight  = 'l'
	schemeDark   = 'd'
	schemeEither = '?' // the reader's preference decides, and is not known
)

// systemColors are the system colors whose keyword an element's color may hold, which a child of
// another scheme may draw again in its own; a look keeps them as bits.
var systemColors = func() []string {
	var ks []string
	for k := range darkSystem {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}()

func systemBit(k string) uint32 {
	if i, ok := slices.BinarySearch(systemColors, k); ok {
		return 1 << i
	}
	return 0
}

// inScheme is a system color in a scheme: of both where it is not known.
func inScheme(k string, scheme byte) []color {
	light := fromHex(named[k])
	dark := light
	if h, ok := darkSystem[k]; ok {
		dark = fromHex(h)
	}
	switch scheme {
	case schemeLight:
		return []color{light}
	case schemeDark:
		return []color{dark}
	}
	return distinct([]color{light, dark})
}

// systemIn draws system colors, as bits, in a scheme.
func systemIn(bits uint32, scheme byte) []color {
	var out []color
	for i, k := range systemColors {
		if bits&(1<<i) != 0 {
			out = append(out, inScheme(k, scheme)...)
		}
	}
	return out
}

// systemOf is the system color a whole value names, or "".
func systemOf(v string) string {
	if _, ok := darkSystem[v]; ok {
		return v
	}
	return ""
}

// schemed says whether a value reads otherwise in a dark element: it names a system color that
// changes, or picks with light-dark().
func schemed(v string) bool {
	if strings.Contains(v, "light-dark(") {
		return true
	}
	// The words as inDark reads them.
	for i := 0; i < len(v); {
		j := i
		for j < len(v) && (v[j] >= 'a' && v[j] <= 'z' || v[j] == '-' || v[j] >= '0' && v[j] <= '9' || v[j] == '_' || v[j] == '\\') {
			j++
		}
		if j == i {
			i++
			continue
		}
		if _, ok := darkSystem[v[i:j]]; ok && (i == 0 || v[i-1] != '#') {
			return true
		}
		i = j
	}
	return false
}

// schemeValue reads a value of color-scheme for an element that inherits in: the scheme it is
// drawn in. ok is false for a value a browser drops.
func schemeValue(v string, in look) (byte, bool) {
	switch v {
	case "normal", "initial":
		return in.normal, true
	case "inherit", "unset", "revert", "revert-layer":
		return in.scheme, true
	}
	return listScheme(v, in.prefers, in.normal)
}

// listScheme reads a list of schemes, of color-scheme or of the page's <meta>: the scheme drawn,
// where the reader prefers prefers. normal is what the page draws where the list names neither.
func listScheme(v string, prefers, normal byte) (byte, bool) {
	light, dark, names := false, false, 0
	words := strings.Fields(v)
	for i, w := range words {
		switch {
		case w == "only" && (i == 0 || i == len(words)-1):
			continue
		case w == "light":
			light = true
		case w == "dark":
			dark = true
		case w == "normal" || w == "only" || wide(w) || !isIdent(w):
			return 0, false
		}
		names++
	}
	switch {
	case names == 0:
		return 0, false
	case light && dark:
		return prefers, true
	case light:
		return schemeLight, true
	case dark:
		return schemeDark, true
	}
	return normal, true
}

func isIdent(w string) bool {
	for i := 0; i < len(w); i++ {
		c := w[i]
		if !(c == '-' || c == '_' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' && i > 0 || c >= 0x80) {
			return false
		}
	}
	return w != "" && w != "-"
}

// elementScheme is the scheme an element is drawn in, of its declarations of color-scheme: its
// parent's where none applies; of either where they disagree, or one is not read.
func elementScheme(decls []decl, in look) byte {
	var got []byte
	for _, d := range decls {
		if d.prop != "color-scheme" {
			continue
		}
		if d.filled {
			return schemeEither
		}
		if s, ok := schemeValue(d.value, in); ok && !slices.Contains(got, s) {
			got = append(got, s)
		}
	}
	switch {
	case len(got) == 0:
		return in.scheme
	case len(got) == 1:
		return got[0]
	}
	return schemeEither
}

// drawnIn writes declarations as an element of a scheme reads them: system colors, and the
// choices of light-dark(), are those of its scheme; where it is not known, each declaration that
// reads otherwise is there in both, either of which may apply.
func drawnIn(decls []decl, scheme byte) []decl {
	if !slices.ContainsFunc(decls, func(d decl) bool { return d.schemed }) {
		return decls
	}
	out := make([]decl, 0, len(decls)+1)
	for _, d := range decls {
		if !d.schemed {
			out = append(out, d)
			continue
		}
		if scheme != schemeDark {
			l := d
			if strings.Contains(d.value, "light-dark(") {
				l.value, l.memo = lightDark(d.value, false), nil
			}
			out = append(out, l)
		}
		if scheme != schemeLight {
			dk := d
			dk.value, dk.memo = inDark(lightDark(d.value, true)), nil
			out = append(out, dk)
		}
	}
	return out
}

// lightDark replaces each light-dark(a, b) of a value by a, or by b in a dark element. One that
// cannot be read is left: the value is then undecided.
func lightDark(v string, dark bool) string {
	for range 16 {
		i := strings.Index(v, "light-dark(")
		if i < 0 {
			return v
		}
		start := i + len("light-dark(")
		depth, comma, end := 0, -1, -1
		for j := start; j < len(v) && end < 0; j++ {
			switch v[j] {
			case '(':
				depth++
			case ')':
				if depth == 0 {
					end = j
				}
				depth--
			case ',':
				if depth == 0 && comma < 0 {
					comma = j
				}
			}
		}
		if comma < 0 || end < 0 {
			return v
		}
		pick := v[start:comma]
		if dark {
			pick = v[comma+1 : end]
		}
		v = v[:i] + strings.TrimSpace(pick) + v[end+1:]
	}
	return v
}

// rootLook is the look the root element inherits, where the reader prefers prefers and the page is
// drawn in normal: the text in its CanvasText.
func rootLook(prefers, normal byte) look {
	l := defaultLook
	l.prefers, l.normal, l.scheme = prefers, normal, normal
	l.colors, l.bgs = inScheme("canvastext", normal), canvas(normal)
	return l
}

// canvas is what lies behind the root element of a scheme: the canvas's color, WebKit's,
// Blink's and Gecko's in the dark.
func canvas(scheme byte) []paint {
	light := []paint{{c: white}}
	dark := []paint{{c: fromHex("1e1e1e")}, {c: fromHex("121212")}, {c: fromHex("1c1b22")}}
	switch scheme {
	case schemeLight:
		return light
	case schemeDark:
		return dark
	}
	return append(light, dark...)
}
