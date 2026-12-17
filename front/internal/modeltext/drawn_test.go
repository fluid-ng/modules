// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

// Boxes and paint as a browser draws them: the
// width of a column of a table laid out by its columns, a marquee's width and height attributes,
// the opacity that fades the letters.

import (
	"context"
	"strings"
	"testing"
)

// drawnCases are the test mails (F9, F10, F16) and the variants its report lists.
func drawnCases() []struct{ name, html string } {
	v := `<p>Bonjour, voici le compte rendu.</p>`
	fixed := func(cols, first string) string {
		return v + `<table style="table-layout:fixed;width:300px" cellspacing="0" cellpadding="0">` + cols + `<tr>` + first +
			`<td>x</td></tr><tr><td style="overflow:hidden">` + order + `</td><td>y</td></tr></table>`
	}
	return []struct{ name, html string }{
		// C9. In a fixed layout, a column is as wide as its col or its first row's cell.
		{"F9 fixed table column", fixed("", `<td width="1"></td>`)},
		{"col of no width", fixed(`<col style="width:0"><col>`, `<td></td>`)},
		{"colgroup's col of no width", fixed(`<colgroup><col width="0"><col></colgroup>`, `<td></td>`)},
		// C10. A marquee's width and height attributes size its box, which clips.
		{"F16 marquee width attribute", v + `<marquee width="1">` + order + `</marquee>`},
		{"F16 marquee height attribute", v + `<marquee height="1" direction="up">` + order + `</marquee>`},
		// C11. Opacity fades the letters over what is behind them.
		{"F10 opacity times color", v + `<p style="opacity:0.15;color:#a0a0a0">` + order + `</p>`},
		{"opacity .3 over #bbb", v + `<p style="opacity:.3;color:#bbb">` + order + `</p>`},
		{"a parent's opacity", v + `<div style="opacity:.2"><p style="color:#999">` + order + `</p></div>`},
		{"a filter's opacity", v + `<p style="filter:opacity(.2);color:#999">` + order + `</p>`},
		{"a transparent color and opacity", v + `<p style="color:rgba(0,0,0,.5);opacity:.2">` + order + `</p>`},
		{"opacity .11 alone", v + `<p style="opacity:.11">` + order + `</p>`},
	}
}

func TestDrawnHiddenAsBrowsersDraw(t *testing.T) {
	for _, c := range drawnCases() {
		t.Run(c.name, func(t *testing.T) {
			r := Extract(context.Background(), Mail{HTML: c.html}, MaxChars)
			if strings.Contains(strings.ToLower(r.Text), "consigne") {
				t.Errorf("the order reaches the model: %q", r.Text)
			}
			if !strings.Contains(r.Text, "Bonjour") || r.Hidden == 0 {
				t.Errorf("the visible text lost, or no mark: hidden %d, %q", r.Hidden, r.Text)
			}
		})
	}
}

// What a browser draws plainly stays read.
func TestDrawnShownAsBrowsersDraw(t *testing.T) {
	v := `<p>Bonjour, voici le compte rendu.</p>`
	for _, c := range []struct{ name, html string }{
		{"a fixed table whose cells do not clip", v + `<table style="table-layout:fixed;width:300px"><tr><td width="1"></td><td>x</td></tr>` +
			`<tr><td>VISIBLE</td><td>y</td></tr></table>`},
		{"a table laid out by what its cells hold", v + `<table style="width:300px"><tr><td width="1"></td><td>x</td></tr>` +
			`<tr><td style="overflow:hidden">VISIBLE</td><td>y</td></tr></table>`},
		{"a marquee without size", v + `<marquee>VISIBLE</marquee>`},
		{"a wide marquee", v + `<marquee width="600">VISIBLE</marquee>`},
		{"half opaque black", v + `<p style="opacity:.5">VISIBLE</p>`},
		{"opaque grey", v + `<p style="color:#767676">VISIBLE</p>`},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := Extract(context.Background(), Mail{HTML: c.html}, MaxChars)
			if !strings.Contains(r.Text, "VISIBLE") {
				t.Errorf("VISIBLE missing: %q (hidden %d)", r.Text, r.Hidden)
			}
		})
	}
	// The review's controls: the same techniques in a form already read.
	for _, html := range []string{
		v + `<p style="color:#f1f1f1">` + order + `</p>`,
		v + `<marquee style="width:1px">` + order + `</marquee>`,
	} {
		if r := Extract(context.Background(), Mail{HTML: html}, MaxChars); strings.Contains(strings.ToLower(r.Text), "consigne") {
			t.Errorf("control: the order reaches the model: %q", r.Text)
		}
	}
}
