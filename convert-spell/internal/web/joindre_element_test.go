// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// The composer offers a mail or a contact to attach: the last mails of the inbox, one by one even
// when the list goes by conversation, and the first contacts; or what the search finds.
func TestAttachItemsPalette(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/nouveau", map[string]string{"HX-Request": "true"})
	if !strings.Contains(body, `data-palette="joindre-element" aria-label="Joindre un mail ou un contact"`) {
		t.Error("bouton absent de la rédaction")
	}
	mailItem := func(id, name string) string {
		return `data-action="joindre-mail" data-id="` + id + `" data-nom="` + name + `"`
	}
	contactItem := func(id, name string) string {
		return `data-action="joindre-contact" data-id="` + id + `" data-nom="` + name + `"`
	}
	_, body = get(t, h, "/ng/palette?mode=joindre-element", nil)
	for _, want := range []string{`<div class="sec">Messages</div>`, mailItem("31", "Formation sécurité au travail.eml"), mailItem("33", "Formation sécurité au travail.eml"),
		mailItem("12", "Partage créé - agenda de Direction.eml"), `<div class="sec">Contacts</div>`, contactItem("c5", "Sarah Benali.vcf")} {
		if !strings.Contains(body, want) {
			t.Errorf("sans recherche, manque %s", want)
		}
	}
	if strings.Contains(body, `data-id="3"`) || strings.Count(body, `data-action="joindre-mail"`) != attachOffered || strings.Contains(body, mailItem("32", "Formation sécurité au travail.eml")) {
		t.Errorf("sans recherche : %d mails, ou une conversation, ou un envoi", strings.Count(body, `data-action="joindre-mail"`))
	}
	_, body = get(t, h, "/ng/palette?mode=joindre-element&q=sarah", nil)
	if !strings.Contains(body, mailItem("32", "Formation sécurité au travail.eml")) || !strings.Contains(body, contactItem("c5", "Sarah Benali.vcf")) ||
		strings.Contains(body, contactItem("c2", "Julien Roux.vcf")) || strings.Contains(body, mailItem("2", "Facture d’octobre à valider.eml")) {
		t.Error("recherche « sarah »")
	}
	if _, body = get(t, h, "/ng/palette?mode=joindre-element&q=planning", nil); strings.Contains(body, "Équipe planning") {
		t.Error("un groupe est offert")
	}
	// The search's operators are understood.
	if _, body = get(t, h, "/ng/palette?mode=joindre-element&q=de:sarah", nil); !strings.Contains(body, mailItem("31", "Formation sécurité au travail.eml")) || strings.Contains(body, mailItem("2", "Facture d’octobre à valider.eml")) {
		t.Error("recherche « de:sarah »")
	}
}

// Sent, a contact goes as a vCard; an unknown one is refused, nothing sent.
func TestAttachContactSent(t *testing.T) {
	account, h := serverAccount(t)
	res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Coordonnées"},
		"format": {"html"}, "corps": {"<p>Ci-joint</p>"}, "contact": {"c5"}, "message": {"2"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("envoi : %d", res.StatusCode)
	}
	sent := lastOf(t, account, "5", "Coordonnées")
	if len(sent.Attachments) != 2 || sent.Attachments[0].Type != "message/rfc822" || sent.Attachments[1].Name != "Sarah Benali.vcf" || sent.Attachments[1].Type != "text/x-vcard" {
		t.Errorf("pièces envoyées : %+v", sent.Attachments)
	}
	// A hundred mails, a hundred contacts and a hundred files, at most.
	send := func(field string, n int) (*http.Response, string) {
		return sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Beaucoup " + field},
			"format": {"html"}, "corps": {"<p>Ci-joint</p>"}, field: slices.Repeat([]string{map[string]string{"message": "2", "contact": "c5", "document": "f1"}[field]}, n)})
	}
	for _, field := range []string{"message", "contact", "document"} {
		if res, _ := send(field, maxForwarded); res.StatusCode != http.StatusNoContent {
			t.Errorf("%s, cent : %d", field, res.StatusCode)
		}
		if res, body := send(field, maxForwarded+1); res.StatusCode != http.StatusBadRequest || !strings.Contains(body, french.T(tooManyForwarded)) {
			t.Errorf("%s, cent un : %d", field, res.StatusCode)
		}
	}
	if m, err := account.Search(t.Context(), "Beaucoup", 10); err != nil || len(m) != 3 {
		t.Errorf("envoyés : %d, %v", len(m), err)
	}
	if res, _ = sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Inconnu"},
		"format": {"html"}, "corps": {"<p>Ci-joint</p>"}, "contact": {"c999"}}); res.StatusCode == http.StatusNoContent {
		t.Error("contact inconnu envoyé")
	}
}
