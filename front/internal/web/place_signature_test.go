// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// before says whether a comes before b in s, both there.
func before(s, a, b string) bool {
	i, j := strings.Index(s, a), strings.Index(s, b)
	return i >= 0 && j >= 0 && i < j
}

// In a reply and a forward, the signature goes above the text answered, or below for the account
// that says so (zimbraPrefMailSignatureStyle), in HTML as in plain text.
func TestSignaturePlace(t *testing.T) {
	account, h := serverAccount(t)
	htmx := map[string]string{"HX-Request": "true"}
	id := invoiceMessage(t, account)
	compose := func(kind string) string {
		_, body := get(t, h, "/ng/nouveau?m="+id+"&type="+kind, htmx)
		return html.UnescapeString(body)
	}
	for _, below := range []bool{false, true} {
		if err := account.WriteSignatureBelow(t.Context(), below); err != nil {
			t.Fatal(err)
		}
		for kind, marker := range map[string]string{"r": "Envoyé :", "f": "Mail transféré"} {
			for _, plain := range []bool{false, true} {
				if err := account.WriteComposeFormat(t.Context(), plain); err != nil {
					t.Fatal(err)
				}
				body := compose(kind)
				sig := `<div class="signature">`
				if plain {
					body = body[strings.Index(body, `id="r-brut"`):]
					sig = "-- \n"
				}
				if got := before(body, marker, sig); got != below {
					t.Errorf("%s, texte %v, dessous %v : signature après le cité %v", kind, plain, below, got)
				}
			}
		}
	}
}

// Réglages › Signatures › Dans une réponse: written for Classic too; refused unknown.
func TestSignaturePlaceSetting(t *testing.T) {
	account, h := serverAccount(t)
	if _, page := get(t, h, "/ng/reglages/signatures", nil); !strings.Contains(page, `name="place" value="dessus" checked`) {
		t.Fatal("carte absente, ou sans le défaut du serveur")
	}
	res, _ := settingsPost(t, h, "place-signature", url.Values{"place": {"dessous"}})
	info, _ := account.Info(t.Context())
	if res.StatusCode != http.StatusSeeOther || !strings.HasSuffix(res.Header.Get("Location"), "/reglages/signatures?ok=place-signature") || !info.SignatureBelow {
		t.Fatalf("enregistrement : %d %q %v", res.StatusCode, res.Header.Get("Location"), info.SignatureBelow)
	}
	if _, page := get(t, h, "/ng/reglages/signatures", nil); !strings.Contains(page, `name="place" value="dessous" checked`) {
		t.Error("relu sans le choix enregistré")
	}
	if res, _ = settingsPost(t, h, "place-signature", url.Values{"place": {"internet"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("choix inconnu : %d", res.StatusCode)
	}
	if info, _ = account.Info(t.Context()); !info.SignatureBelow {
		t.Error("un refus a écrit")
	}
	if res, _ = settingsPost(t, h, "place-signature", url.Values{"place": {"dessus"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("retour au-dessus : %d", res.StatusCode)
	}
	if info, _ = account.Info(t.Context()); info.SignatureBelow {
		t.Error("retour au-dessus non écrit")
	}
}

// Below the text answered, a plain-text signature comes after a blank line; none, nothing is added.
func TestSignatureBelowText(t *testing.T) {
	if got := signatureBelow("-- \nCamille\n\n"); got != "\n\n-- \nCamille" {
		t.Errorf("%q", got)
	}
	if got := signatureBelow(""); got != "" {
		t.Errorf("sans signature : %q", got)
	}
}
