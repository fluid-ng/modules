// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// A plain-text reply does not quote what follows the last « -- » line of the message answered,
// when it is a signature's size.
func TestWithoutSignature(t *testing.T) {
	long := strings.Repeat("ligne\n", maxSignatureRows+1)
	for name, c := range map[string]struct{ text, want string }{
		"signature":           {"Bonjour,\nJe confirme.\n\n-- \nJean Dupont\nPoste 4242", "Bonjour,\nJe confirme."},
		"blank rows after":    {"Merci.\n-- \nJean\n\n\n", "Merci."},
		"the last one only":   {"Avant\n-- \nUn\nMilieu\n-- \nDeux", "Avant\n-- \nUn\nMilieu"},
		"too long to be one":  {"Texte\n-- \n" + long, "Texte\n-- \n" + long},
		"the last, too long":  {"Texte\n-- \nJean\nSuite\n-- \n" + long, "Texte\n-- \nJean\nSuite\n-- \n" + long},
		"without the space":   {"Texte\n--\nJean", "Texte\n--\nJean"},
		"within a line":       {"Texte -- \nJean", "Texte -- \nJean"},
		"already quoted":      {"Réponse\n> -- \n> Jean", "Réponse\n> -- \n> Jean"},
		"nothing else":        {"-- \nJean Dupont", "-- \nJean Dupont"},
		"no delimiter at all": {"Un\n\nDeux", "Un\n\nDeux"},
	} {
		if got := withoutSignature(c.text); got != c.want {
			t.Errorf("%s : %q, attendu %q", name, got, c.want)
		}
	}
}

// quotePrefixed quotes under a « a écrit » line, the text in a <blockquote> or after « > »
// (includeBodyWithPrefix).
var quotePrefixed = quoting{Quoting: mail.Quoting{What: mail.QuoteBody, Prefix: true}, prefix: ">"}

func TestQuoteTextWithoutSignature(t *testing.T) {
	date := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	text := &mail.Message{Date: date, From: "Jean", Paragraphs: []string{"Je confirme.", "-- \nJean Dupont\nPoste 4242"}}
	if got := quotePrefixed.text(inFrench(), text, ""); got != "Le 3 novembre 2026 à 10:00, Jean a écrit :\n> Je confirme." {
		t.Errorf("texte : %q", got)
	}
	// An HTML message answered in plain text loses its marked signature, as in HTML.
	marked := &mail.Message{Date: date, From: "Paul",
		HTML: `<div>Merci pour le devis.</div><div class="gmail_signature"><div>Paul Durand</div><div>Directeur</div></div>`}
	if got := quotePrefixed.text(inFrench(), marked, ""); strings.Contains(got, "Paul Durand") || !strings.Contains(got, "> Merci pour le devis.") {
		t.Errorf("HTML : %q", got)
	}
}

// From the composer: a reply in plain text to a message signed after « -- ».
func TestPlainReplyLeavesTheSignature(t *testing.T) {
	account, h := serverAccount(t)
	if res, _ := sendForm(t, h, "/ng/reglages/redaction", url.Values{"format": {"texte"}}); res.StatusCode >= 400 {
		t.Fatalf("préférence : %d", res.StatusCode)
	}
	res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Re: Formation"},
		"format": {"texte"}, "texte": {"Je confirme pour jeudi.\r\n\r\n-- \r\nCamille Bernard\r\nPoste 4242"}, "origine": {"33"}, "rt": {"r"}})
	if res.StatusCode != 204 {
		t.Fatalf("envoi : %d", res.StatusCode)
	}
	f, err := account.Thread(t.Context(), "3", "2")
	if err != nil {
		t.Fatal(err)
	}
	sent := f.Messages[len(f.Messages)-1]
	_, body := get(t, h, "/ng/nouveau?type=r&m="+sent.ID, map[string]string{"HX-Request": "true"})
	if !strings.Contains(body, "\n\nJe confirme pour jeudi.") || strings.Contains(body, "Poste 4242") {
		t.Errorf("réponse en texte : %s", body)
	}
}

// A reply under the quote, in a plain-text message, stays where it was written: the quote shows in its place, and the
// reply is not folded with it.
func TestPlainReplyUnderTheQuoteShowsInPlace(t *testing.T) {
	_, h := serverAccount(t)
	if res, _ := sendForm(t, h, "/ng/reglages/redaction", url.Values{"format": {"texte"}}); res.StatusCode >= 400 {
		t.Fatalf("préférence : %d", res.StatusCode)
	}
	text := "Le 3 nov. 2026, Marc a écrit :\r\n> Première question ?\r\n\r\nRéponse intercalée.\r\n\r\n> Seconde question ?\r\n\r\nRéponse finale."
	res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Re: Formation"},
		"format": {"texte"}, "texte": {text}, "origine": {"33"}, "rt": {"r"}})
	if res.StatusCode != 204 {
		t.Fatalf("envoi : %d", res.StatusCode)
	}
	_, page := get(t, h, "/ng/d/2/m/3", nil)
	i := strings.Index(page, "Réponse intercalée.")
	j := strings.Index(page, "Réponse finale.")
	if i < 0 || j < i {
		t.Fatalf("les réponses manquent ou sont dans le désordre : %d %d", i, j)
	}
	before := page[:i]
	if k := strings.LastIndex(before, `<div class="cite-texte cite-ici">`); k < 0 || strings.Contains(before[k:], "</div>") && !strings.Contains(before[k:], "</p></div>") {
		t.Errorf("la première citation n'est pas en place avant la réponse")
	}
	if d := strings.LastIndex(before, `<details class="cite"`); d >= 0 && !strings.Contains(before[d:], "</details>") {
		t.Errorf("la réponse est dans un « Texte cité » plié")
	}
}
