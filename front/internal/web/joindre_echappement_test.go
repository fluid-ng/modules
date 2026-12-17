// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// A mail to attach shows its subject and its sender as text, wherever the composer names it: in
// the palette that offers it, on the piece of a conversation forwarded as attachments, on the
// piece of a draft opened again. Both are the sender's to write, and here both try to close what
// carries them and to open markup of their own.
func TestAttachMailHostileName(t *testing.T) {
	account, h := serverAccount(t)
	const subject = `<img src=x onerror=alert(1)>"><svg onload=alert(2)>`
	const from = `"><script>alert(3)</script>`
	id := account.AddMessageFrom(subject, from, "piege@exemple.fr")
	name := mail.EmlName(subject)
	ajax := map[string]string{"HX-Request": "true"}
	check := func(where, body string, want ...string) {
		t.Helper()
		for _, active := range []string{"<img src=x", "<svg onload", "<script>alert(3)"} {
			if strings.Contains(body, active) {
				t.Errorf("%s : %q passe tel quel", where, active)
			}
		}
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("%s : manque %s", where, w)
			}
		}
	}
	piece := `<span class="pj-nom">` + html.EscapeString(name) + `</span>`

	// The newest mail of the inbox comes first in the palette, without a search.
	_, body := get(t, h, "/ng/palette?mode=joindre-element", nil)
	check("palette", body, html.EscapeString(subject), html.EscapeString(from),
		`data-action="joindre-mail" data-id="`+id+`" data-nom="`+html.EscapeString(name)+`"`)

	_, body = get(t, h, "/ng/nouveau?type=fconv&m="+id+"&d=2", ajax)
	check("transfert en pièces jointes", body, piece, `<input type="hidden" name="message" value="`+id+`">`)

	res, body := sendForm(t, h, "/ng/redaction/brouillon", url.Values{"objet": {"Avec un mail joint"}, "format": {"html"},
		"corps": {"<p>Ci-joint</p>"}, "message": {id}})
	var out map[string]string
	if res.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &out) != nil || out["id"] == "" {
		t.Fatalf("brouillon non enregistré : %d %s", res.StatusCode, body)
	}
	_, body = get(t, h, "/ng/nouveau?type=brouillon&m="+out["id"], ajax)
	check("brouillon rouvert", body, piece)
}
