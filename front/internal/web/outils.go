// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import "github.com/fluid-ng/modules/front/internal/i18n"

// The choices of the composer's formatting bar (docs/editeur-html.md). The fonts and sizes are
// Classic's, so that a message keeps its look from one to the other.

// choice is an option of the bar: the value the editor applies, and its name.
type choice struct{ Value, Name string }

// named is a list of choices with their names in the language of the page.
func named(l *i18n.Lang, list []choice) []choice {
	out := make([]choice, len(list))
	for i, c := range list {
		out[i] = choice{c.Value, l.T(c.Name)}
	}
	return out
}

// composeFonts are Classic's families (AjxMsg fontFamilyBase1 to 12), under Classic's names,
// which its French translation keeps too.
var composeFonts = []choice{
	{"arial, helvetica, sans-serif", "Sans Serif"},
	{"times new roman, new york, times, serif", "Serif"},
	{"arial black, avant garde", "Wide Block"},
	{"courier new, courier, monaco, monospace, sans-serif", "Monospaced"},
	{"comic sans ms, comic sans, sans-serif", "Comic"},
	{"lucida console, sans-serif", "Console"},
	{"garamond, new york, times, serif", "Garamond"},
	{"georgia, serif", "Elegant"},
	{"tahoma, new york, times, serif", "Professional"},
	{"terminal, monaco", "Terminal"},
	{"trebuchet ms, sans-serif", "Modern"},
	{"verdana, helvetica, sans-serif", "Wide"},
}

// composeSizes are Classic's, in points (AjxMsg.fontSizes).
var composeSizes = []string{"8", "9", "10", "11", "12", "13", "14", "16", "18", "24", "36", "48"}

// composePalette is closed: dark tones for the text, light ones for a background. front.css draws
// each swatch from its value.
var composePalette = []choice{
	{"#000000", i18n.Mark("Black")}, {"#666666", i18n.Mark("Grey")}, {"#cc0000", i18n.Mark("Red")}, {"#e67700", i18n.Mark("Orange")},
	{"#2e7d32", i18n.Mark("Green")}, {"#00838f", i18n.Mark("Teal")}, {"#1565c0", i18n.Mark("Blue")}, {"#6a1b9a", i18n.Mark("Purple")},
	{"#ffffff", i18n.Mark("White")}, {"#cccccc", i18n.Mark("Light grey")}, {"#f8bbd0", i18n.Mark("Pink")}, {"#ffe0b2", i18n.Mark("Peach")},
	{"#ffff00", i18n.Mark("Yellow")}, {"#c8e6c9", i18n.Mark("Pale green")}, {"#bbdefb", i18n.Mark("Pale blue")}, {"#e1bee7", i18n.Mark("Lavender")},
}
