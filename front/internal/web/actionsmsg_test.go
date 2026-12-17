// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
)

// invoiceMessage is the message of the invoice conversation: three attachments, sent to the account.
func invoiceMessage(t *testing.T, account *demo.Store) string {
	t.Helper()
	f, err := account.Thread(t.Context(), "2", "2")
	if err != nil || len(f.Messages) != 1 {
		t.Fatalf("facture : %v", err)
	}
	return f.Messages[0].ID
}

var composerField = regexp.MustCompile(`<input type="hidden" name="(id|origine|rt)" value="([^"]*)">`)

func fieldsOf(body string) map[string]string {
	out := map[string]string{}
	for _, m := range composerField.FindAllStringSubmatch(body, -1) {
		out[m[1]] = m[2]
	}
	return out
}

// A message has, under « Plus », its other actions; a draft has none of them.
func TestMessageMoreActions(t *testing.T) {
	account, h := serverAccount(t)
	id := invoiceMessage(t, account)
	_, body := get(t, h, "/ng/d/2/m/2", nil)
	for _, want := range []string{`data-action="plus-msg" aria-expanded="false" aria-label="Autres actions sur ce message">Plus</button><span class="plus-msg-menu" hidden>`,
		`/nouveau?m=` + id + `&type=copie" hx-get=`, `/nouveau?m=` + id + `&type=fpj" hx-get=`,
		`data-rediriger="/ng/d/2/m/2/msg/` + id + `/rediriger" data-objet="Facture d’octobre à valider" data-de="Comptabilité &lt;compta@exemple.fr&gt;">Rediriger…</button>`,
		`<dialog id="rediriger" class="petit-dialogue" aria-labelledby="rediriger-titre">`} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	// Outside the tools a single message hides (.msg-propre): the conversation has one message.
	tools := body[strings.Index(body, `<div class="msg-outils">`):]
	if i := strings.Index(tools, `class="plus-msg"`); i < 0 || strings.LastIndex(tools[:i], `<span class="msg-propre">`) > strings.LastIndex(tools[:i], "</span>") {
		t.Error("le menu Plus est dans une partie cachée pour un message seul")
	}
}

// Modify as new: the message as a new draft, recipients, subject, body and attachments, tied to
// nothing. Forward as attachment: the message whole, a text of one's own.
func TestEditAsNewAndForwardAttached(t *testing.T) {
	account, h := serverAccount(t)
	id := invoiceMessage(t, account)
	htmx := map[string]string{"HX-Request": "true"}
	_, body := get(t, h, "/ng/nouveau?m="+id+"&type=copie", htmx)
	f := fieldsOf(body)
	if f["id"] != "" || f["origine"] != "" || f["rt"] != "" || !strings.Contains(body, `name="objet" value="Facture d’octobre à valider"`) ||
		!strings.Contains(body, "facture n° 2026-1031") || strings.Count(body, `name="reprise"`) != 3 || strings.Contains(body, "a écrit") {
		t.Errorf("modifier comme nouveau : %v", f)
	}
	// Its recipients come along, as a draft's.
	if _, body = get(t, h, "/ng/nouveau?m=31&type=copie", htmx); !strings.Contains(body, `name="a" value="camille.bernard@exemple.fr|Camille Bernard"`) {
		t.Error("modifier comme nouveau : destinataires absents")
	}
	_, body = get(t, h, "/ng/nouveau?m="+id+"&type=fpj", htmx)
	f = fieldsOf(body)
	if f["origine"] != id || f["rt"] != "w" || !strings.Contains(body, `name="objet" value="Fwd: Facture d’octobre à valider"`) ||
		!strings.Contains(body, `<input type="hidden" name="message" value="`+id+`">`) || !strings.Contains(body, "Facture d’octobre à valider.eml") ||
		strings.Contains(body, "Mail transféré") || strings.Contains(body, "facture n° 2026-1031") || strings.Contains(body, `name="reprise"`) {
		t.Errorf("transférer en pièce jointe : %v", f)
	}
	// Sent, the message goes as a message/rfc822 part.
	res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Fwd: Facture"},
		"format": {"html"}, "corps": {"<p>Pour info</p>"}, "origine": {id}, "rt": {"w"}, "message": {id}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("envoi : %d", res.StatusCode)
	}
	sent := lastOf(t, account, "5", "Fwd: Facture")
	if len(sent.Attachments) != 1 || sent.Attachments[0].Type != "message/rfc822" || sent.Attachments[0].Name != "Facture d’octobre à valider.eml" {
		t.Errorf("pièce envoyée : %+v", sent.Attachments)
	}
}

// Redirect: confirmed, to readable addresses, twenty at most; the sender stays (BounceMsg).
func TestRedirect(t *testing.T) {
	account, h := serverAccount(t)
	id := invoiceMessage(t, account)
	target := "/ng/d/2/m/2/msg/" + id + "/rediriger"
	redirect := func(form url.Values) (*http.Response, string) { return sendForm(t, h, target, form) }
	res, _ := redirect(url.Values{"a": {"julien.roux@exemple.fr, Claire Martin <claire.martin@exemple.fr>"}, "confirme": {"1"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("redirection : %d", res.StatusCode)
	}
	r := account.Redirected()
	if len(r) != 1 || r[0].Msg != id || len(r[0].To) != 2 || r[0].To[1].Name != "Claire Martin" || r[0].To[1].Email != "claire.martin@exemple.fr" {
		t.Errorf("redirigé : %+v", r)
	}
	many := strings.Repeat("a@exemple.fr,", 21)
	for form, want := range map[string]string{
		"a=julien.roux%40exemple.fr":                 "Confirmez la redirection.",
		"a=julien.roux&confirme=1":                   "Adresse illisible : julien.roux",
		"a=x%40localhost&confirme=1":                 "Adresse illisible : x@localhost",
		"a=+%2C+&confirme=1":                         "Indiquez au moins une adresse.",
		"a=" + url.QueryEscape(many) + "&confirme=1": "Vingt adresses au plus.",
	} {
		v, _ := url.ParseQuery(form)
		res, body := redirect(v)
		if res.StatusCode != http.StatusUnprocessableEntity || strings.TrimSpace(body) != want {
			t.Errorf("%s : %d %q", form, res.StatusCode, body)
		}
	}
	if len(account.Redirected()) != 1 {
		t.Error("un refus a redirigé")
	}
	if res, _ := sendForm(t, h, "/ng/d/2/m/2/msg/999/rediriger", url.Values{"a": {"julien.roux@exemple.fr"}, "confirme": {"1"}}); res.StatusCode != http.StatusNotFound {
		t.Errorf("message inconnu : %d", res.StatusCode)
	}
	if res, _ := submit(t, h, http.MethodPost, target, nil, url.Values{"a": {"julien.roux@exemple.fr"}, "confirme": {"1"}}, nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("sans jeton : %d", res.StatusCode)
	}
}

// The list's filter and search come in the body of an action, as front.js sends them (withList):
// the list returned keeps the filter, and nothing of it is needed in the address.
func TestActionListContextInTheBody(t *testing.T) {
	_, h := serverAccount(t)
	rows := regexp.MustCompile(`data-conv="([^"]+)"`)
	ids := func(body string) map[string]bool {
		out := map[string]bool{}
		for _, m := range rows.FindAllStringSubmatch(body, -1) {
			out[m[1]] = true
		}
		return out
	}
	_, all := get(t, h, "/ng/d/2", nil)
	_, unread := get(t, h, "/ng/d/2?f=nonlu", nil)
	read := ""
	for id := range ids(all) {
		if !ids(unread)[id] {
			read = id
		}
	}
	if read == "" {
		t.Fatal("la démo doit avoir une conversation lue")
	}
	res, body := sendScript(t, h, "/ng/d/2/m/2/action", "/ng/d/2", url.Values{"op": {"flag"}, "liste": {"1"}, "f": {"nonlu"}})
	if res.StatusCode != http.StatusOK || ids(body)[read] || len(ids(body)) == 0 {
		t.Errorf("filtre du corps : %d, la conversation lue %s %v dans %v", res.StatusCode, read, ids(body)[read], ids(body))
	}
	res, _ = sendScript(t, h, "/ng/d/2/m/2/action", "/ng/d/2/m/2", url.Values{"op": {"trash"}, "r": {"facture"}})
	if got := res.Header.Get("HX-Push-Url"); got != "/ng/recherche?q=facture" {
		t.Errorf("recherche du corps : %q", got)
	}
}
