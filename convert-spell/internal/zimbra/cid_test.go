// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"encoding/json"
	"testing"
)

// GetMsg (html=1) writes the @ of a Content-ID as &#64; in the HTML, and keeps it in clear in ci:
// the image is still the body's, not an attachment. The response is the one of a real Zimbra
// 10.1.21, for a message with an image in line.
func TestInlineImageWithAt(t *testing.T) {
	for _, c := range []struct{ name, src string }{
		{"entité", `cid:logo-45e831f1&#64;essai`},
		{"pourcent", `cid:logo-45e831f1%40essai`},
		{"en clair", `cid:logo-45e831f1@essai`},
	} {
		t.Run(c.name, func(t *testing.T) {
			var response map[string]any
			raw := `{"m": [{"id": "300", "l": "2", "mp": [{"part": "TEXT", "ct": "multipart/related", "mp": [
  {"part": "1", "ct": "text/html", "body": true, "content": "<p>Logo :</p><p><img src=\"` + c.src + `\" alt=\"logo\" /></p>"},
  {"part": "2", "ct": "image/png", "s": 69, "cd": "inline", "filename": "logo.png", "ci": "<logo-45e831f1@essai>"}]}]}]}`
			if err := json.Unmarshal([]byte(raw), &response); err != nil {
				t.Fatal(err)
			}
			s, _ := mount(t, map[string]func(map[string]any) any{"GetMsg": fixed(response)})
			m, err := s.Message(ctxSession, "300")
			if err != nil {
				t.Fatal(err)
			}
			if m.Inline["logo-45e831f1@essai"] != "2" || len(m.Attachments) != 0 {
				t.Errorf("image du corps : %v, pièces jointes : %+v", m.Inline, m.Attachments)
			}
		})
	}
}
