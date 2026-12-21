// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
)

// Send again: a message sent, as a new draft with its recipients (the blind copies too), subject,
// body and files, tied to nothing; first among a sent message's actions, in the palette for a
// conversation, never for a selection.
func TestSendAgain(t *testing.T) {
	account, h := serverAccount(t)
	htmx := map[string]string{"HX-Request": "true"}
	res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "cc": {"claire.martin@exemple.fr|Claire Martin"},
		"cci": {"marc.petit@exemple.fr|Marc Petit"}, "objet": {"Compte rendu"}, "format": {"html"}, "corps": {"<p>Le texte du compte rendu</p>"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("envoi : %d", res.StatusCode)
	}
	sent := lastOf(t, account, "5", "Compte rendu")
	before := folderSizes(t, account)
	if len(sent.ListBcc) != 1 || sent.ListBcc[0].Email != "marc.petit@exemple.fr" {
		t.Fatalf("copie cachée du message envoyé : %+v", sent.ListBcc)
	}

	// In Sent, it comes first; elsewhere, under « Plus ».
	list, err := account.List(t.Context(), "5", "", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	conv := ""
	for _, c := range list {
		if c.Subject == "Compte rendu" {
			conv = c.ID
		}
	}
	res, page := get(t, h, "/ng/d/5/m/"+conv, nil)
	i := strings.Index(page, `<div class="msg-outils">`)
	if res.StatusCode != http.StatusOK || i < 0 {
		t.Fatalf("message envoyé : %d, outils absents (conversation %q)", res.StatusCode, conv)
	}
	tools := page[i:]
	again, reply := strings.Index(tools, "Envoyer à nouveau"), strings.Index(tools, ">Répondre<")
	if again < 0 || reply < 0 || again > reply || strings.Count(tools, "Envoyer à nouveau") != 1 {
		t.Errorf("dans Envoyés, « Envoyer à nouveau » doit venir avant « Répondre », une fois : %d %d", again, reply)
	}
	id := invoiceMessage(t, account)
	_, page = get(t, h, "/ng/d/2/m/2", nil)
	tools = page[strings.Index(page, `<div class="msg-outils">`):]
	if more := strings.Index(tools, `class="plus-msg-menu"`); more < 0 || strings.Index(tools, "Envoyer à nouveau") < more || strings.Contains(page, "Modifier comme nouveau") {
		t.Error("hors Envoyés, « Envoyer à nouveau » est sous « Plus »")
	}

	// The draft: all its fields, the blind copy shown, nothing that ties it to the message.
	_, body := get(t, h, "/ng/nouveau?m="+sent.ID+"&type=copie", htmx)
	f := fieldsOf(body)
	if f["id"] != "" || f["origine"] != "" || f["rt"] != "" || !strings.Contains(body, `name="irt" value=""`) ||
		!strings.Contains(body, `name="a" value="julien.roux@exemple.fr|Julien Roux"`) || !strings.Contains(body, `name="cc" value="claire.martin@exemple.fr|Claire Martin"`) ||
		!strings.Contains(body, `name="cci" value="marc.petit@exemple.fr|Marc Petit"`) || !strings.Contains(body, `name="objet" value="Compte rendu"`) ||
		!strings.Contains(body, "Le texte du compte rendu") || strings.Contains(body, `data-champ="cci" hidden`) {
		t.Errorf("brouillon : %v", f)
	}
	// The mail received: the same fields, and no blind copy where it had none.
	if _, body = get(t, h, "/ng/nouveau?m="+id+"&type=copie", htmx); !strings.Contains(body, `data-champ="cci" hidden`) || strings.Count(body, `name="reprise"`) != 3 {
		t.Error("message reçu : champs ou pièces jointes manquants")
	}
	// The sender chosen is the account's own, for a message received as for a message sent.
	if !regexp.MustCompile(`<option value="[^"]*camille\.bernard@exemple\.fr[^"]*"[^>]* selected`).MatchString(body) {
		t.Errorf("l'expéditeur choisi n'est pas le compte : %.300s", regexp.MustCompile(`(?s)<select id="r-de".*?</select>`).FindString(body))
	}
	// Nothing left, nothing changed: opening the draft sent nothing, and wrote none.
	if n := len(account.Redirected()); n != 0 {
		t.Errorf("%d redirections", n)
	}
	if after := folderSizes(t, account); after != before {
		t.Errorf("ouvrir le brouillon a changé les dossiers : %v puis %v", before, after)
	}

	// The palette: the conversation's latest message, the message itself by message; first in Sent.
	_, pal := get(t, h, "/ng/palette?mode=plus&dossier=5&conv="+conv, nil)
	if i := strings.Index(pal, "Envoyer à nouveau"); i < 0 || !strings.Contains(pal, "type=copieconv") || i > strings.Index(pal, "Archiver") {
		t.Errorf("palette : « Envoyer à nouveau » absent ou pas en premier dans Envoyés")
	}
	if _, pal = get(t, h, "/ng/palette?mode=plus&dossier=2&conv=2", nil); !strings.Contains(pal, "Envoyer à nouveau") || strings.Index(pal, "Envoyer à nouveau") < strings.Index(pal, "Archiver") {
		t.Error("palette : « Envoyer à nouveau » absent, ou avant les autres hors Envoyés")
	}
	if _, pal = get(t, h, "/ng/palette?mode=plus&dossier=2&conv=2,3", nil); strings.Contains(pal, "Envoyer à nouveau") {
		t.Error("palette : offert pour une sélection")
	}
	_, body = get(t, h, "/ng/nouveau?type=copieconv&m="+conv+"&d=5", htmx)
	if !strings.Contains(body, `name="objet" value="Compte rendu"`) || !strings.Contains(body, `name="cci" value="marc.petit@exemple.fr|Marc Petit"`) {
		t.Error("depuis la conversation : le dernier message n'est pas repris")
	}
}

// W sends the message again: the key is the toolbar's, and it opens what the palette's action opens, the latest message of the
// conversation in the folder it is read from, not the latest of all: in Sent, the reply received after a message sent is not what
// W reopens. TestHelpListsEveryKey has the help say it, and the letter is no other key of the pages (the keys act without a
// modifier, never with ⌘, Ctrl or Alt: the browser's own are left alone).
func TestSendAgainKey(t *testing.T) {
	store := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	account := &draftInThread{Store: store, extra: 1} // a reply received (folder 2) after the message, and a draft
	s, err := New(account, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	htmx := map[string]string{"HX-Request": "true"}
	res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Pour la touche W"},
		"format": {"html"}, "corps": {"<p>Le message envoyé</p>"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("envoi : %d", res.StatusCode)
	}
	list, err := store.List(t.Context(), "5", "", 0, 100)
	conv := ""
	for _, c := range list {
		if c.Subject == "Pour la touche W" {
			conv = c.ID
		}
	}
	if err != nil || conv == "" {
		t.Fatalf("la conversation envoyée : %q %v", conv, err)
	}
	_, page := get(t, h, "/ng/d/5/m/"+conv, nil)
	want := `<a hidden href="/ng/nouveau?type=copieconv&amp;m=` + conv + `&amp;d=5" hx-get="/ng/nouveau?type=copieconv&amp;m=` + conv + `&amp;d=5" hx-target="#redaction-zone" data-touche="w"`
	if !strings.Contains(page, want) || strings.Count(page, `data-touche="w"`) != 1 {
		t.Fatalf("la barre d'outils n'a pas la touche W de la conversation : %d", strings.Count(page, `data-touche="w"`))
	}
	_, body := get(t, h, "/ng/nouveau?type=copieconv&m="+conv+"&d=5", htmx)
	if !strings.Contains(body, `name="objet" value="Pour la touche W"`) || !strings.Contains(body, "Le message envoyé") {
		t.Errorf("W a rouvert la réponse reçue, non le message envoyé : %.300s", body)
	}
	for _, path := range []string{"/ng/", "/ng/agenda", "/ng/contacts", "/ng/fichiers", "/ng/taches"} {
		if _, p := get(t, h, path, nil); strings.Contains(p, `data-touche="w"`) {
			t.Errorf("%s : la touche W est prise ailleurs", path)
		}
	}
}

// Sending the copy: the message it comes from is as it was, and the message sent is a new one, tied to nothing (the Message-ID
// is the draft's own, from its token, and has its tests in the core's store).
func TestSendAgainSendsANewMessage(t *testing.T) {
	account, h := serverAccount(t)
	htmx := map[string]string{"HX-Request": "true"}
	res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "cci": {"marc.petit@exemple.fr|Marc Petit"},
		"objet": {"Annonce"}, "format": {"html"}, "corps": {"<p>Le texte de l'annonce</p>"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("envoi : %d", res.StatusCode)
	}
	original := lastOf(t, account, "5", "Annonce")
	_, body := get(t, h, "/ng/nouveau?m="+original.ID+"&type=copie", htmx)
	form := url.Values{"a": {"claire.martin@exemple.fr|Claire Martin"}, "cci": {"marc.petit@exemple.fr|Marc Petit"}, "objet": {"Annonce"},
		"format": {"html"}, "corps": {"<p>Le texte de l'annonce</p>"}}
	for _, m := range regexp.MustCompile(`name="(jeton|id|origine|rt|irt)" value="([^"]*)"`).FindAllStringSubmatch(body, -1) {
		form.Set(m[1], m[2])
	}
	if res, _ = sendForm(t, h, "/ng/redaction/envoyer", form); res.StatusCode != http.StatusNoContent {
		t.Fatalf("envoi de la copie : %d", res.StatusCode)
	}
	list, err := account.List(t.Context(), "5", "", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, c := range list {
		if c.Subject == "Annonce" {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d conversations « Annonce » dans Envoyés, 2 attendues (l'original et la copie)", n)
	}
	if again, err := account.Message(t.Context(), original.ID); err != nil || again.Subject != original.Subject || len(again.ListTo) != 1 ||
		again.ListTo[0].Email != "julien.roux@exemple.fr" || len(again.ListBcc) != 1 || again.Origin != "" || again.InReplyTo != "" {
		t.Errorf("le message d'origine a changé : %+v %v", again, err)
	}
	// The one sent: a new message, to the address given, with no tie to the first.
	for _, c := range list {
		if c.Subject != "Annonce" || c.ID == original.ID {
			continue
		}
		sent := lastOf(t, account, "5", "Annonce")
		if sent.ID == original.ID {
			continue
		}
		if sent.Origin != "" || sent.OriginType != "" || sent.InReplyTo != "" || len(sent.ListTo) != 1 || sent.ListTo[0].Email != "claire.martin@exemple.fr" {
			t.Errorf("la copie envoyée garde un lien avec l'original ou une autre adresse : %+v", sent)
		}
	}
}

// folderSizes counts what Sent and Drafts hold.
func folderSizes(t *testing.T, account *demo.Store) [2]int {
	t.Helper()
	var out [2]int
	for i, f := range []string{"5", "6"} {
		list, err := account.List(t.Context(), f, "", 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		out[i] = len(list)
	}
	return out
}

// A draft saved with a blind copy reopens with it, visible, and saves it again.
func TestADraftKeepsItsBlindCopy(t *testing.T) {
	account, h := serverAccount(t)
	htmx := map[string]string{"HX-Request": "true"}
	res, body := sendForm(t, h, "/ng/redaction/brouillon", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "cci": {"marc.petit@exemple.fr|Marc Petit"},
		"objet": {"Brouillon avec Cci"}, "format": {"html"}, "corps": {"<p>À finir</p>"}})
	var out map[string]string
	if res.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &out) != nil || out["id"] == "" {
		t.Fatalf("brouillon non enregistré : %d %s", res.StatusCode, body)
	}
	if m, err := account.Message(t.Context(), out["id"]); err != nil || len(m.ListBcc) != 1 {
		t.Fatalf("le brouillon enregistré n'a pas sa copie cachée : %+v %v", m.ListBcc, err)
	}
	_, page := get(t, h, "/ng/nouveau?type=brouillon&m="+out["id"], htmx)
	if !strings.Contains(page, `name="cci" value="marc.petit@exemple.fr|Marc Petit"`) || strings.Contains(page, `data-champ="cci" hidden`) {
		t.Errorf("rouvert, le brouillon a perdu sa copie cachée ou la cache")
	}
}
