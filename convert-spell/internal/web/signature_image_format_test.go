// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// An image does not go in plain text: the signature's leaves nothing in the text, not even its alt.
func TestSignatureImageLeavesNothingInText(t *testing.T) {
	got := inText(`<p>Bonjour</p><div class="signature"><p>Camille</p><img src="cid:logo" alt="logo-small"></div>`)
	if got != "Bonjour\n-- \nCamille" {
		t.Errorf("signature avec logo en texte : %q", got)
	}
	if got := inText(`<p>Voir</p><p><img src="cid:schema" alt="Schéma"></p>`); strings.Contains(got, "Schéma") {
		t.Errorf("une image du corps ne laisse rien non plus : %q", got)
	}
}

// Back to HTML, the empty row on top is kept: it is where the person writes, above the signature.
func TestHTMLOfTextKeepsTheRowOnTop(t *testing.T) {
	got := htmlOfText("\n\n-- \nCamille")
	if got != rowEmpty+`<div class="signature"><p>Camille</p></div>` {
		t.Errorf("ligne vide de tête : %q", got)
	}
}

// To plain text, the blank line above the signature stays, and the text starts there: what the person
// types goes above the « -- », not into the signature.
func TestConvertToTextKeepsTheLineAboveTheSignature(t *testing.T) {
	_, h := serverAccount(t)
	_, body := sendForm(t, h, "/ng/redaction/format", url.Values{"vers": {"texte"},
		"corps": {`<div><br></div><div class="signature"><p>Camille</p><img src="cid:logo" alt="logo-small"></div>`}})
	var out map[string]string
	if json.Unmarshal([]byte(body), &out) != nil || out["texte"] != "\n\n-- \nCamille" {
		t.Errorf("vers le texte : %s", body)
	}
	_, body = sendForm(t, h, "/ng/redaction/format", url.Values{"vers": {"html"}, "texte": {out["texte"]}})
	if json.Unmarshal([]byte(body), &out) != nil || !strings.HasPrefix(out["html"], rowEmpty+`<div class="signature">`) {
		t.Errorf("de retour en HTML : %s", body)
	}
}

// A message opens in HTML when the signature it starts with has an image, whatever the account's
// format: the image only goes in HTML. Without an image, the account's format stays.
func TestComposeOpensInHTMLForASignatureWithAnImage(t *testing.T) {
	st := newRecording()
	h := serverWith(t, st)
	if err := st.WriteComposeFormat(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	htmx := map[string]string{"HX-Request": "true"}
	set := func(html string) {
		t.Helper()
		if err := st.SaveSignature(t.Context(), mail.Signature{ID: "sig-principale", Name: "Principale", HTML: html}); err != nil {
			t.Fatal(err)
		}
	}
	set(`<p>Camille</p>`)
	if _, body := get(t, h, "/ng/nouveau", htmx); !strings.Contains(body, `<option value="texte" selected>`) {
		t.Error("sans image, le format du compte reste : texte")
	}
	set(`<p>Camille</p><img src="https://exemple.fr/logo.png" alt="logo-small">`)
	_, body := get(t, h, "/ng/nouveau", htmx)
	if !strings.Contains(body, `<option value="html" selected>`) || !strings.Contains(body, `class="signature"`) || !strings.Contains(body, "logo-small") {
		t.Errorf("avec un logo, le message s'ouvre en HTML, avec la signature : %.2000s", body)
	}
	if strings.Contains(body, `<option value="texte" selected>`) {
		t.Error("le format texte est resté choisi")
	}
}

// The same for a reply, a forward, a forward as attachment and a forward of a conversation: the
// signature with an image opens them in HTML, the text of the account's format or not; without an
// image, the format stays.
func TestComposeKindsOpenInHTMLForASignatureWithAnImage(t *testing.T) {
	st := newRecording()
	h := serverWith(t, st)
	if err := st.WriteComposeFormat(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	htmx := map[string]string{"HX-Request": "true"}
	kinds := map[string]string{"r": "/ng/nouveau?type=r&m=33", "f": "/ng/nouveau?type=f&m=2", "fpj": "/ng/nouveau?type=fpj&m=2",
		"fconv": "/ng/nouveau?type=fconv&m=3"}
	set := func(html string) {
		t.Helper()
		if err := st.SaveSignature(t.Context(), mail.Signature{ID: "sig-principale", Name: "Principale", HTML: html}); err != nil {
			t.Fatal(err)
		}
	}
	for name, path := range kinds {
		set(`<p>Camille</p>`)
		if res, body := get(t, h, path, htmx); res.StatusCode != 200 || !strings.Contains(body, `<option value="texte" selected>`) {
			t.Errorf("%s sans image : le format du compte reste texte (%d)", name, res.StatusCode)
		}
		set(`<p>Camille</p><img src="https://exemple.fr/logo.png" alt="logo-small">`)
		res, body := get(t, h, path, htmx)
		if res.StatusCode != 200 || !strings.Contains(body, `<option value="html" selected>`) || strings.Contains(body, `<option value="texte" selected>`) ||
			!strings.Contains(body, `class="signature"`) {
			t.Errorf("%s avec un logo : ouvert en HTML, avec la signature (%d)", name, res.StatusCode)
		}
	}
}
