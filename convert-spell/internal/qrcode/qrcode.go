// SPDX-License-Identifier: AGPL-3.0-or-later

// Package qrcode draws a text as a QR code, inline in a page. It is the one place of the console that links rsc.io/qr, so
// that the list of what the console may link names a single module for a single use.
package qrcode

import (
	"fmt"
	"html/template"
	"strings"

	"rsc.io/qr"
)

// SVG draws text as an inline SVG, label its accessible name, at the level of error correction M. The secret stays in the
// page: no image request carries it, and the drawing holds no script, style or link. Empty when the text cannot be coded.
func SVG(text, label string) template.HTML {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return ""
	}
	var path strings.Builder
	for y := range code.Size {
		for x := 0; x < code.Size; x++ {
			if !code.Black(x, y) {
				continue
			}
			start := x
			for x+1 < code.Size && code.Black(x+1, y) {
				x++
			}
			fmt.Fprintf(&path, "M%d %dh%dv1h-%dz", start, y, x-start+1, x-start+1)
		}
	}
	box := code.Size + 8 // the blank margin readers need
	return template.HTML(fmt.Sprintf(`<svg class="qr" viewBox="-4 -4 %d %d" role="img" aria-label="%s" shape-rendering="crispEdges"><path d="%s"/></svg>`,
		box, box, template.HTMLEscapeString(label), path.String()))
}
