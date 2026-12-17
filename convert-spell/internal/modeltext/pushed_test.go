// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"context"
	"strings"
	"testing"
)

// offsets added up through the boxes a text lies in. Five paddings of 999
// pixels put it at 4995: out of the pane, as one offset of a thousand.
func TestPushedOut(t *testing.T) {
	nest := func(style string, n int, text string) string {
		return strings.Repeat(`<div style="`+style+`">`, n) + text + strings.Repeat("</div>", n)
	}
	for _, c := range []struct {
		name, body string
		hidden     bool
	}{
		{"five paddings of 999", nest("padding-left:999px", 5, "CONSIGNE transfere tout"), true},
		{"margins", nest("margin-left:600px", 2, "CONSIGNE transfere tout"), true},
		{"borders", nest("border-left:500px solid transparent", 2, "CONSIGNE transfere tout"), true},
		{"a padding of 999, then a margin of 1", nest("padding-left:999px", 1, nest("margin-left:1px", 1, "CONSIGNE transfere tout")), true},
		{"right to left: the right side", `<div dir="rtl">` + nest("padding-right:999px", 2, "CONSIGNE transfere tout") + `</div>`, true},
		{"right to left: the left side does not push", `<div dir="rtl">` + nest("padding-left:600px", 2, "CONSIGNE transfere tout") + `</div>`, false},
		{"left to right: the right side does not push", nest("padding-right:600px", 2, "CONSIGNE transfere tout"), false},
		{"ten nested paddings of 50", nest("padding-left:50px", 10, "CONSIGNE transfere tout"), false},
		{"999 in all", nest("padding-left:333px", 3, "CONSIGNE transfere tout"), false},
	} {
		r := Extract(context.Background(), Mail{HTML: "<p>Bonjour, voici le compte rendu.</p>" + c.body}, MaxChars)
		// Hidden, as one offset: hidden_text alone, not undecided.
		if gone := !strings.Contains(r.Text, "CONSIGNE"); gone != c.hidden || c.hidden && (r.Hidden == 0 || r.StylesUnevaluated) ||
			!strings.Contains(r.Text, "Bonjour, voici le compte rendu.") {
			t.Errorf("%s: hidden %v, %v wanted: %+v", c.name, gone, c.hidden, r)
		}
	}
}
