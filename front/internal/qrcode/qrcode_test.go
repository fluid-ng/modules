// SPDX-License-Identifier: AGPL-3.0-or-later

package qrcode

import (
	"encoding/xml"
	"io"
	"strings"
	"testing"
)

// The drawing is plain SVG of one path: nothing in it runs, loads or links, and the label is its name, escaped.
func TestTheDrawingIsAPlainSVGWithAnEscapedLabel(t *testing.T) {
	svg := string(SVG("otpauth://totp/Fluid-NG:root@example.test?secret=ABCDEFGH&issuer=Fluid-NG", `QR "code" <b>`))
	if !strings.HasPrefix(svg, "<svg ") || !strings.HasSuffix(svg, "</svg>") || strings.Count(svg, "<path ") != 1 {
		t.Fatalf("not one svg with one path: %.200s", svg)
	}
	for _, bad := range []string{"<script", "<style", "style=", "<image", "<use", "href", "url(", "onload", "<b>"} {
		if strings.Contains(svg, bad) {
			t.Errorf("the drawing holds %q", bad)
		}
	}
	if !strings.Contains(svg, `aria-label="QR &#34;code&#34; &lt;b&gt;"`) {
		t.Errorf("label: %.200s", svg)
	}
	d := xml.NewDecoder(strings.NewReader(svg))
	for {
		if _, err := d.Token(); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("not well-formed: %v", err)
		}
	}
	if again := string(SVG("otpauth://totp/Fluid-NG:root@example.test?secret=ABCDEFGH&issuer=Fluid-NG", `QR "code" <b>`)); again != svg {
		t.Errorf("the same text drew two different codes")
	}
}

// A text too long for a code is nothing: the page shows the address alone, as it did.
func TestATextTooLongForACodeDrawsNothing(t *testing.T) {
	if got := SVG(strings.Repeat("x", 5000), "QR"); got != "" {
		t.Errorf("drew %d bytes", len(got))
	}
}
