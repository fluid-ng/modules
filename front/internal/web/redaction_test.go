// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/lecture"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func TestInText(t *testing.T) {
	scenario := []struct{ html, expected string }{
		{`<p>Bonjour,</p><p>Ligne <b>grasse</b>.</p>`, "Bonjour,\nLigne grasse."},
		{`<div>Un</div><div><br></div><div>Deux</div>`, "Un\n\nDeux"},
		{`<ul><li>Pomme</li><li>Poire</li></ul>`, "- Pomme\n- Poire"},
		{`<p>Ok.</p><p>Le 3 a écrit :</p><blockquote><p>Tu valides ?</p></blockquote>`, "Ok.\nLe 3 a écrit :\n> Tu valides ?"},
		{`<p>Fin<br>de ligne</p>`, "Fin\nde ligne"},
		{`<p><b>Un</b> <i>deux</i>, <u>trois</u> </p>`, "Un deux, trois"},
		{`<div> Début</div><div>  </div><div>Fin </div>`, "Début\nFin"},
	}
	for _, c := range scenario {
		if got := inText(c.html); got != c.expected {
			t.Errorf("%s : %q, attendu %q", c.html, got, c.expected)
		}
	}
}

func TestPrefix(t *testing.T) {
	scenario := map[[2]string]string{
		{"Planning", "Re:"}:      "Re: Planning",
		{"Re: Planning", "Re:"}:  "Re: Planning",
		{"RE: Planning", "Re:"}:  "RE: Planning",
		{"Fwd: Planning", "Re:"}: "Re: Fwd: Planning",
	}
	for e, expected := range scenario {
		if got := prefix(e[0], e[1]); got != expected {
			t.Errorf("%v : %q, attendu %q", e, got, expected)
		}
	}
}

func withoutMeNames(l []mail.Address) string {
	var n []string
	for _, a := range l {
		n = append(n, a.Email)
	}
	return strings.Join(n, " ")
}

func TestWithoutMe(t *testing.T) {
	l := []mail.Address{{Email: "moi@x.fr"}, {Email: "A@x.fr"}, {Email: "a@x.fr"}, {Email: "b@x.fr"}}
	if got := withoutMeNames(withoutMe(l, "MOI@x.fr", map[string]bool{"b@x.fr": true})); got != "A@x.fr" {
		t.Errorf("le compte, les doublons et ceux qui sont déjà servis sortent : %q", got)
	}
}

func TestReplyPanel(t *testing.T) {
	h := server(t)
	in := map[string]string{"HX-Request": "true"}
	_, body := get(t, h, "/ng/nouveau?type=r&m=33", in)
	for _, expected := range []string{`aria-label="Répondre"`, `value="julien.roux@exemple.fr|Julien Roux"`, `value="Re: Formation sécurité au travail"`,
		`name="origine" value="33"`, `name="rt" value="r"`, `<hr id="zwchr"><p><b>De :</b> Julien Roux &lt;julien.roux@exemple.fr&gt;<br>`, `class="signature"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("réponse : absent %q", expected)
		}
	}
	if strings.Contains(body, "<!doctype html>") {
		t.Error("htmx attend le panneau seul")
	}
	if _, body = get(t, h, "/ng/nouveau?type=f&m=2", in); !strings.Contains(body, `value="Fwd: Facture d’octobre à valider"`) ||
		!strings.Contains(body, `name="reprise" value="m=2&amp;n=facture-2026-1031.pdf&amp;p=2&amp;s=212&#43;Ko"`) || !strings.Contains(body, "Mail transféré") || strings.Contains(body, `name="a"`) {
		t.Errorf("transfert : %s", body)
	}
	if _, body = get(t, h, "/ng/nouveau", in); !strings.Contains(body, `aria-label="Nouveau message"`) || !strings.Contains(body, `class="signature"`) {
		t.Error("nouveau message")
	}
	if _, body = get(t, h, "/ng/nouveau?a=compta@exemple.fr|Comptabilité", in); !strings.Contains(body, `value="compta@exemple.fr|Comptabilité"`) {
		t.Error("destinataire prérempli")
	}
	if res, _ := get(t, h, "/ng/nouveau?type=r&m=999", in); res.StatusCode != http.StatusNotFound {
		t.Errorf("message inconnu : %d", res.StatusCode)
	}
	if _, body = get(t, h, "/ng/nouveau", nil); !strings.Contains(body, "<!doctype html>") || !strings.Contains(body, `id="redaction"`) {
		t.Error("sans JavaScript, le lien ouvre la page avec le panneau")
	}
}

func sendForm(t *testing.T, h http.Handler, target string, form url.Values) (*http.Response, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-CSRF-Token", tokenTest)
	r.Header.Set("X-Front", "1")
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body, _ := io.ReadAll(w.Result().Body)
	return w.Result(), withoutWords(string(body))
}

func TestSendReply(t *testing.T) {
	account, h := serverAccount(t)
	res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Re: Formation"},
		"corps": {`<p>Merci <script>alert(1)</script><b>beaucoup</b></p>`}, "origine": {"33"}, "rt": {"r"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("code %d", res.StatusCode)
	}
	f, err := account.Thread(t.Context(), "3", "2")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Messages) != 4 {
		t.Fatalf("la réponse doit rejoindre le fil : %d messages", len(f.Messages))
	}
	d := f.Messages[3]
	if d.From != "Camille Bernard" || strings.Contains(d.HTML, "alert") || !strings.Contains(d.HTML, "<b>beaucoup</b>") {
		t.Errorf("le HTML part nettoyé, sa mise en forme gardée : %+v", d)
	}
}

// The quick reply's label announces the real recipient, who is not oneself when the last message of
// the thread is one's own.
func TestQuickReplyAnnouncesItsRecipient(t *testing.T) {
	_, h := serverAccount(t)
	if _, body := get(t, h, "/ng/d/2/m/3", nil); !strings.Contains(body, "Réponse rapide à Julien Roux") {
		t.Errorf("fil reçu : auteur du dernier message attendu")
	}
	res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"sarah.benali@exemple.fr|Sarah Benali"}, "objet": {"Re: Formation"},
		"corps": {"<p>Merci</p>"}, "origine": {"33"}, "rt": {"r"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("code %d", res.StatusCode)
	}
	if _, body := get(t, h, "/ng/d/2/m/3", nil); !strings.Contains(body, "Réponse rapide à Sarah Benali") {
		t.Errorf("son propre message en dernier : le destinataire de ce message est attendu")
	}
}

func TestSendRefused(t *testing.T) {
	h := server(t)
	if res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"objet": {"Sans destinataire"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("sans destinataire : %d", res.StatusCode)
	}
	if res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a-libre": {"pas une adresse"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("adresse illisible : %d", res.StatusCode)
	}
	r := httptest.NewRequest(http.MethodPost, "/ng/redaction/envoyer", strings.NewReader("a=x@y.fr"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Errorf("sans jeton CSRF : %d", w.Code)
	}
}

func TestAddressFreeWithoutJavaScript(t *testing.T) {
	account, h := serverAccount(t)
	res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a-libre": {"Marc <marc@exemple.fr>, compta@exemple.fr"}, "objet": {"Bonjour"}, "texte": {"Une ligne\n\nDeux"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("code %d", res.StatusCode)
	}
	list, _ := account.List(t.Context(), "5", mail.WithoutFilter, 0, 10)
	if len(list) == 0 || list[0].Subject != "Bonjour" {
		t.Fatalf("le message doit être dans les envoyés : %+v", list)
	}
	if f, _ := account.Thread(t.Context(), list[0].ID, "5"); len(f.Messages[0].ListTo) != 2 {
		t.Errorf("destinataires : %+v", f.Messages[0].ListTo)
	}
}

func TestDraftThenReuse(t *testing.T) {
	h := server(t)
	res, body := sendForm(t, h, "/ng/redaction/brouillon", url.Values{"a": {"compta@exemple.fr|Comptabilité"}, "objet": {"Note de frais"}, "corps": {"<p>À finir</p>"}})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("code %d : %s", res.StatusCode, body)
	}
	var rep struct {
		ID   string
		Hour string `json:"heure"`
	}
	if err := json.Unmarshal([]byte(body), &rep); err != nil || rep.ID == "" || rep.Hour == "" {
		t.Fatalf("réponse : %q (%v)", body, err)
	}
	if _, page := get(t, h, "/ng/d/6", nil); !strings.Contains(page, "Note de frais") {
		t.Error("le brouillon doit être dans son dossier")
	}
	_, page := get(t, h, "/ng/nouveau?type=brouillon&m="+rep.ID, map[string]string{"HX-Request": "true"})
	for _, expected := range []string{`name="id" value="` + rep.ID + `"`, `value="Note de frais"`, "À finir", `value="compta@exemple.fr|Comptabilité"`} {
		if !strings.Contains(page, expected) {
			t.Errorf("reprise : absent %q", expected)
		}
	}
	// Saving again does not create a second draft.
	sendForm(t, h, "/ng/redaction/brouillon", url.Values{"id": {rep.ID}, "objet": {"Note de frais v2"}})
	if _, list := get(t, h, "/ng/d/6", nil); strings.Contains(list, ">Note de frais<") || !strings.Contains(list, "Note de frais v2") {
		t.Error("le brouillon doit être remplacé")
	}
	if res, _ = sendForm(t, h, "/ng/redaction/brouillon", url.Values{"quand": {"2000-01-01T08:00"}, "objet": {"x"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("date passée : %d", res.StatusCode)
	}
}

func TestContacts(t *testing.T) {
	h := server(t)
	_, body := get(t, h, "/ng/suggestions?q=equ", nil)
	if !strings.Contains(body, "Équipe planning") || !strings.Contains(body, "Liste ·") || !strings.Contains(body, `data-email="planning@exemple.fr"`) {
		t.Errorf("complétion : %s", body)
	}
	if _, body = get(t, h, "/ng/suggestions?q=", nil); strings.Contains(body, "sug") {
		t.Error("rien à compléter")
	}
}

func TestAttach(t *testing.T) {
	h := server(t)
	r := httptest.NewRequest(http.MethodPost, "/ng/redaction/joindre", strings.NewReader("contenu"))
	r.Header.Set(headerFileName, "note.txt")
	r.Header.Set("Content-Type", "text/plain")
	r.Header.Set("X-CSRF-Token", tokenTest)
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"aid"`) {
		t.Errorf("code %d : %s", w.Code, w.Body.String())
	}
	without := httptest.NewRequest(http.MethodPost, "/ng/redaction/joindre", strings.NewReader("contenu"))
	without.Header.Set(headerFileName, "note.txt")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, without)
	if w.Code != http.StatusForbidden {
		t.Errorf("sans jeton CSRF : %d", w.Code)
	}
}

func TestQuickReply(t *testing.T) {
	account, h := serverAccount(t)
	res, _ := sendForm(t, h, "/ng/redaction/rapide", url.Values{"m": {"33"}, "type": {"r"}, "texte": {"Parfait, merci."}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("code %d", res.StatusCode)
	}
	f, _ := account.Thread(t.Context(), "3", "2")
	if d := f.Last(); len(f.Messages) != 4 || !strings.Contains(d.Snippet, "Parfait") {
		t.Errorf("réponse rapide : %+v", d)
	}
	if res, _ = sendForm(t, h, "/ng/redaction/rapide", url.Values{"m": {"33"}, "type": {"r"}, "texte": {"  "}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("message vide : %d", res.StatusCode)
	}
}

func TestNext(t *testing.T) {
	l := []mail.Conversation{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	for id, expected := range map[string]string{"a": "b", "b": "c", "c": "b", "z": "a"} {
		if got := next(l, id); got != expected {
			t.Errorf("%s : %q, attendu %q", id, got, expected)
		}
	}
	if got := next(l[:1], "a"); got != "" {
		t.Errorf("dernière de la liste : %q", got)
	}
	if got := next(nil, "a"); got != "" {
		t.Errorf("liste vide : %q", got)
	}
}

func TestArchiveOpensTheOneBelow(t *testing.T) {
	h := server(t)
	res, _ := post(t, h, "/ng/d/2/m/3/action", "archive", tokenTest, map[string]string{"HX-Request": "true"})
	if got := res.Header.Get("HX-Push-Url"); got != "/ng/d/2/m/7" {
		t.Errorf("après la conversation 3 vient la 7, pas la première de la liste : %q", got)
	}
}

func TestRefreshAfterSend(t *testing.T) {
	h := server(t)
	in := map[string]string{"HX-Request": "true", "HX-Target": "lecture"}
	_, body := get(t, h, "/ng/d/2/m/3?maj=1", in)
	if !strings.Contains(body, `id="lignes"`) || !strings.Contains(body, `id="filtres"`) || !strings.Contains(body, `class="fil"`) {
		t.Error("maj=1 : la lecture, la liste et les compteurs reviennent ensemble")
	}
	if _, body = get(t, h, "/ng/d/2?maj=1", in); !strings.Contains(body, `id="lignes"`) || strings.Contains(body, "<!doctype") {
		t.Error("sans conversation ouverte, pas de page entière dans le panneau")
	}
	res, body := get(t, h, "/ng/d/6/m/999?maj=1", in)
	if res.StatusCode != http.StatusOK || res.Header.Get("HX-Push-Url") != "/ng/d/6" || strings.Contains(body, `class="fil"`) {
		t.Errorf("le brouillon parti : retour au dossier, pas une erreur (code %d)", res.StatusCode)
	}
	if res, _ = get(t, h, "/ng/d/6/m/999", in); res.StatusCode != http.StatusNotFound {
		t.Errorf("hors rafraîchissement, une conversation inconnue reste une erreur : %d", res.StatusCode)
	}
}

func TestEditorAndQuote(t *testing.T) {
	h := server(t)
	in := map[string]string{"HX-Request": "true"}
	_, body := get(t, h, "/ng/nouveau", in)
	if !strings.Contains(body, "<div><br></div>") || strings.Contains(body, "<p><br></p>") {
		t.Error("une liste ne peut pas vivre dans un <p> : l'éditeur part d'un <div>")
	}
	_, body = get(t, h, "/ng/nouveau?type=r&m=33", in)
	if strings.Contains(strings.ToLower(body), "aujourd") || !strings.Contains(body, " novembre 2026 à 08:58<br><b>Objet :</b>") {
		t.Errorf("formule de citation : %s", body)
	}
}

func TestDraftWithoutReply(t *testing.T) {
	h := server(t)
	_, c := sendForm(t, h, "/ng/redaction/brouillon", url.Values{"objet": {"Note"}, "corps": {"<p>x</p>"}})
	var rep struct{ ID string }
	if err := json.Unmarshal([]byte(c), &rep); err != nil {
		t.Fatal(err)
	}
	_, body := get(t, h, "/ng/d/6/m/"+rep.ID, nil)
	if strings.Contains(body, `data-touche="r"`) || strings.Contains(body, `data-envoi="rapide"`) {
		t.Error("on ne répond pas à son propre brouillon")
	}
	if !strings.Contains(body, "Reprendre ce brouillon") {
		t.Error("il doit pouvoir être repris")
	}
}

func TestPageError(t *testing.T) {
	res, body := get(t, server(t), "/ng/d/2/m/999", nil)
	if res.StatusCode != http.StatusNotFound || !strings.Contains(body, "Cette page n’existe plus") || !strings.Contains(body, `href="/ng/"`) {
		t.Errorf("code %d : %s", res.StatusCode, body)
	}
	if strings.Contains(body, "Not Found") {
		t.Error("l'erreur doit être écrite en français, dans l'interface")
	}
}

func TestOnlySideIsReplaced(t *testing.T) {
	_, body := post(t, server(t), "/ng/d/2/m/1/action", "flag", tokenTest, map[string]string{"HX-Request": "true"})
	if strings.Contains(body, `<nav id="lateral" class="lateral"`) {
		t.Error("hors bande, la navigation ne doit pas reprendre la classe du panneau qui la contient")
	}
	if !strings.Contains(body, `id="filtres"`) {
		t.Error("les compteurs des filtres doivent suivre")
	}
}

func TestPlainTextHelpers(t *testing.T) {
	if got := quotedText("Un\n\n> deux"); got != "> Un\n>\n> > deux" {
		t.Errorf("citation : %q", got)
	}
	if got := inText(`<p>Bonjour</p><div class="signature"><p>Alice</p></div>`); got != "Bonjour\n-- \nAlice" {
		t.Errorf("le délimiteur garde son espace : %q", got)
	}
	if got := inText(`<p>Ok</p><blockquote><div class="signature"><p>Bob</p></div></blockquote>`); got != "Ok\n> -- \n> Bob" {
		t.Errorf("délimiteur cité : %q", got)
	}
	if got := htmlOfText("Bonjour\n\n-- \nAlice"); got != `<p>Bonjour</p><div class="signature"><p>Alice</p></div>` {
		t.Errorf("retour en HTML : %q", got)
	}
}

func TestComposePlainText(t *testing.T) {
	account, h := serverAccount(t)
	in := map[string]string{"HX-Request": "true"}
	_, body := get(t, h, "/ng/nouveau", in)
	for _, expected := range []string{`id="r-format"`, `<option value="html" selected>`, `id="r-brut"`, `data-action="enregistrer-brouillon"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("HTML par défaut : absent %q", expected)
		}
	}
	if !strings.Contains(body, `spellcheck="true" hidden disabled>`) {
		t.Error("en HTML, la zone de texte est cachée et hors du formulaire")
	}
	if err := account.WriteComposeFormat(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	_, body = get(t, h, "/ng/nouveau?type=r&m=33", in)
	for _, expected := range []string{`<option value="texte" selected>`, "----- Mail d’origine -----\nDe : Julien Roux &lt;julien.roux@exemple.fr&gt;\n", "-- \n", `data-couleur="#000000" hidden></iframe>`, `id="r-outils" role="toolbar" aria-label="Mise en forme" hidden`} {
		if !strings.Contains(body, expected) {
			t.Errorf("réponse en texte : absent %q", expected)
		}
	}
	if strings.Contains(body, "<blockquote>") || strings.Contains(body, `spellcheck="true" hidden disabled>`) {
		t.Error("réponse en texte : ni citation HTML ni zone de texte cachée")
	}
	if _, body = get(t, h, "/ng/nouveau?type=f&m=2", in); !strings.Contains(body, "----- Mail transféré -----\nDe : ") || strings.Contains(body, "\n&gt; ") {
		t.Error("transfert en texte : sous ses en-têtes, sans préfixe")
	}
	res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Re: Formation"},
		"format": {"texte"}, "texte": {"\r\nMerci.\r\n\r\n-- \r\nCamille\r\n\r\nLe 3 a écrit :\r\n> Tu valides ?\r\n"}, "corps": {"<p>ignoré</p>"},
		"origine": {"33"}, "rt": {"r"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("code %d", res.StatusCode)
	}
	f, err := account.Thread(t.Context(), "3", "2")
	if err != nil {
		t.Fatal(err)
	}
	d := f.Messages[len(f.Messages)-1]
	whole := strings.Join(append(d.Paragraphs, d.Quoted...), "\n\n")
	if d.HTML != "" || !strings.HasPrefix(whole, "Merci.") || !strings.Contains(whole, "-- \nCamille") || !strings.Contains(whole, "> Tu valides ?") {
		t.Errorf("envoi en texte : HTML %q, texte %q", d.HTML, whole)
	}
}

func TestConvertFormat(t *testing.T) {
	_, h := serverAccount(t)
	res, body := sendForm(t, h, "/ng/redaction/format", url.Values{"vers": {"texte"}, "corps": {`<p>Bonjour <script>x</script></p><div class="signature"><p>Alice</p></div>`}})
	var out map[string]string
	if res.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &out) != nil || out["texte"] != "Bonjour\n-- \nAlice" {
		t.Errorf("vers le texte : %d %s", res.StatusCode, body)
	}
	_, body = sendForm(t, h, "/ng/redaction/format", url.Values{"vers": {"html"}, "texte": {"Un <b>\r\n\r\n-- \r\nAlice"}})
	if json.Unmarshal([]byte(body), &out) != nil || out["html"] != `<p>Un &lt;b&gt;</p><div class="signature"><p>Alice</p></div>` {
		t.Errorf("vers le HTML : %s", body)
	}
}

func TestComposeFormatSetting(t *testing.T) {
	account, h := serverAccount(t)
	res, _ := sendForm(t, h, "/ng/reglages/redaction", url.Values{"format": {"texte"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/general?ok=redaction" {
		t.Fatalf("code %d, %s", res.StatusCode, res.Header.Get("Location"))
	}
	if info, _ := account.Info(t.Context()); !info.ComposeText {
		t.Error("préférence non écrite")
	}
	if _, body := get(t, h, "/ng/reglages/general", nil); !strings.Contains(body, `value="texte" checked`) {
		t.Error("la page des réglages montre le format choisi")
	}
}

// The quote of an HTML reply leaves out the signatures that clients mark, the cid: images and the
// images of what the message answered quotes itself (trimQuote).
func TestQuoteWithoutSignatures(t *testing.T) {
	const logo = `<img src="data:image/png;base64,TE9HTw==" alt="Logo">`
	scenario := []struct {
		name, html string
		kept, left []string // kept: in the quote; left: absent from it
	}{
		{name: "gmail",
			html: `<div dir="ltr">Merci pour le devis.</div><br clear="all"><div><br></div><span class="gmail_signature_prefix">-- </span><br>` +
				`<div dir="ltr" class="gmail_signature" data-smartmail="gmail_signature"><div>Paul Durand<br>Directeur</div>` + logo + `</div>`,
			kept: []string{"Merci pour le devis."}, left: []string{"Paul Durand", "-- ", "TE9HTw"}},
		{name: "gmail cité par Outlook",
			html: `<p>Ok pour moi.</p><div class="x_gmail_signature">Paul Durand</div>`,
			kept: []string{"Ok pour moi."}, left: []string{"Paul Durand"}},
		{name: "thunderbird",
			html: `<p>Voici le compte rendu.</p><div class="moz-signature">-- <br>Anne Petit<br>` + logo + `</div>`,
			kept: []string{"Voici le compte rendu."}, left: []string{"Anne Petit", "TE9HTw"}},
		{name: "thunderbird en texte",
			html: `<p>Voici le compte rendu.</p><pre class="moz-signature" cols="72">-- ` + "\n" + `Anne Petit</pre>`,
			kept: []string{"Voici le compte rendu."}, left: []string{"Anne Petit"}},
		{name: "outlook sur le web",
			html: `<div id="divtagdefaultwrapper"><p>Bien reçu.</p><div id="Signature"><div id="divtagdefaultwrapper"><p>Luc Moreau | Achats</p>` +
				logo + `</div></div></div>`,
			kept: []string{"Bien reçu."}, left: []string{"Luc Moreau", "TE9HTw"}},
		{name: "outlook, signature déjà citée",
			html: `<p>Je relance.</p><div id="appendonsend"></div><hr><div id="divRplyFwdMsg">De : Luc Moreau</div>` +
				`<div><p>Avant</p><div id="x_x_Signature"><p>Luc Moreau | Achats</p></div></div>`,
			kept: []string{"Je relance.", "Avant", "De : Luc Moreau"}, left: []string{"Achats"}},
		{name: "outlook sur téléphone",
			html: `<div>Je regarde ce soir.</div><div id="ms-outlook-mobile-signature">Envoyé depuis Outlook pour Android</div>`,
			kept: []string{"Je regarde ce soir."}, left: []string{"Outlook pour Android"}},
		{name: "le front",
			html: `<div>Je confirme.</div><div class="signature"><p>Camille Bernard<br>Service de remplacement</p>` + logo + `</div>`,
			kept: []string{"Je confirme."}, left: []string{"Service de remplacement", "TE9HTw"}},
		{name: "zimbra classic, signature au-dessus",
			html: `<div>Réponse.</div><div data-marker="__SIG_PRE__"><div>Jean Dupont</div></div>` +
				`<hr id="zwchr" data-marker="__DIVIDER__"><div data-marker="__QUOTED_TEXT__">Avant</div>`,
			kept: []string{"Réponse.", "Avant"}, left: []string{"Jean Dupont"}},
		{name: "zimbra classic, signature en dessous",
			html: `<div>Réponse.</div><div data-marker="__SIG_POST__">-- </div>` + "\n" + `<div>Jean Dupont</div>`,
			kept: []string{"Réponse."}, left: []string{"Jean Dupont", "-- "}},
		{name: "citation imbriquée",
			html: `<div>Ma réponse.</div><div><img src="data:image/png;base64,Tk9VVkVBVQ==" alt="capture"></div>` +
				`<div class="gmail_quote"><div class="gmail_attr">Le lun. 2 nov., Marc a écrit :</div>` +
				`<blockquote class="gmail_quote"><div>Voici la capture.</div><img src="data:image/png;base64,QU5DSUVO" alt="ancienne"></blockquote></div>`,
			kept: []string{"Ma réponse.", "Tk9VVkVBVQ", "Voici la capture.", "Marc a écrit"}, left: []string{"QU5DSUVO"}},
		{name: "cid",
			html: `<p>Voir le schéma :</p><p><img src="cid:schema@exemple" alt="Schéma"><img src="CID:autre@exemple"></p>`,
			kept: []string{"Voir le schéma :"}, left: []string{"cid:", "CID:", "Schéma\""}},
	}
	for _, c := range scenario {
		t.Run(c.name, func(t *testing.T) {
			got := quotePrefixed.html(context.Background(), &mail.Message{HTML: c.html, Date: time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC), From: "Marc"}, "")
			for _, s := range c.kept {
				if !strings.Contains(got, s) {
					t.Errorf("absent %q : %s", s, got)
				}
			}
			for _, s := range c.left {
				if strings.Contains(got, s) {
					t.Errorf("%q devait partir : %s", s, got)
				}
			}
		})
	}
}

// Without any of it, the quote is the message as it was quoted before: a blockquote in the
// middle of the text and a forwarded message keep their images, as the reader shows them.
func TestQuoteUnchangedWithoutSignature(t *testing.T) {
	for _, source := range []string{
		`<p>Bonjour,</p><p>Le rapport est <b>prêt</b>.</p><p><img src="data:image/png;base64,R1JBUEg=" alt="graphique"></p>`,
		`<p>Il a dit :</p><blockquote>Une phrase<img src="data:image/png;base64,UEhSQVNF"></blockquote><p>Je ne suis pas d'accord.</p>`,
		`<div>Pour info</div><div class="gmail_quote">---------- Forwarded message ---------<br>De: x<br><img src="data:image/png;base64,RldE"></div>`,
		`<div id="divtagdefaultwrapper"><p>Tout le texte d'Outlook sur le web.</p></div>`,
		`<p class="signature">Une classe signature ailleurs que sur un div.</p>`,
	} {
		if got := trimQuote(context.Background(), source, ""); got != source {
			t.Errorf("la source change : %s\n→ %s", source, got)
		}
	}
}

// unmarked is what the filter of GetMsg does to a Classic message: data-marker leaves the <div>.
func unmarked(original string) string {
	return regexp.MustCompile(`<div data-marker="__[A-Z_]+__">`).ReplaceAllString(original, "<div>")
}

// A Classic reply, as Classic sends it. Only the HTML as sent still marks the signature, and
// trimQuote finds it there, then removes it from the filtered version.
func TestQuoteFindsClassicSignatures(t *testing.T) {
	const quoted = `<hr id="zwchr" data-marker="__DIVIDER__"><div data-marker="__HEADERS__"><b>De: </b>"Marc Petit" &lt;marc.petit@exemple.fr&gt;<br>` +
		`<b>À: </b>"Jean Dupont" &lt;jean.dupont@exemple.fr&gt;<br><b>Envoyé: </b>Lundi 2 Novembre 2026 10:00:00<br><b>Objet: </b>Réunion<br></div><br>` +
		`<div data-marker="__QUOTED_TEXT__"><div>Peux-tu venir jeudi ?</div></div>`
	scenario := []struct {
		name, original string
		kept, left     []string
	}{
		{name: "au-dessus",
			original: `<html><body><div style="font-family: arial, helvetica, sans-serif; font-size: 12pt; color: #000000"><div>Bonjour Marc,</div><div><br></div>` +
				`<div>Noté pour jeudi.</div><div><br></div><div data-marker="__SIG_PRE__"><div>Jean Dupont<br>Service informatique<br>01 23 45 67 89</div></div>` +
				`<div><br></div>` + quoted + `</div></body></html>`,
			kept: []string{"Bonjour Marc,", "Noté pour jeudi.", "Marc Petit", "Peux-tu venir jeudi ?"}, left: []string{"Service informatique", "01 23 45 67 89"}},
		{name: "en dessous",
			original: `<html><body><div style="font-family: arial, helvetica, sans-serif; font-size: 12pt; color: #000000"><div>Noté pour jeudi.</div><div><br></div>` +
				quoted + `<div><br></div><div data-marker="__SIG_POST__">-- </div>` + "\n" + `<div><div>Jean Dupont<br>Service informatique</div></div></div></body></html>`,
			kept: []string{"Noté pour jeudi.", "Peux-tu venir jeudi ?"}, left: []string{"Service informatique", "-- "}},
	}
	for _, c := range scenario {
		t.Run(c.name, func(t *testing.T) {
			filtered := unmarked(c.original)
			if strings.Contains(filtered, "__SIG_") {
				t.Fatal("le filtre simulé laisse les marques")
			}
			got := trimQuote(context.Background(), filtered, c.original)
			for _, s := range c.kept {
				if !strings.Contains(got, s) {
					t.Errorf("absent %q : %s", s, got)
				}
			}
			for _, s := range c.left {
				if strings.Contains(got, s) {
					t.Errorf("%q devait partir : %s", s, got)
				}
			}
			if strings.Contains(got, "__SIG_") || strings.Contains(got, "<html") {
				t.Errorf("la citation reprend le HTML d'origine : %s", got)
			}
			if trimQuote(context.Background(), filtered, "") != filtered {
				t.Error("sans le HTML d'origine, rien ne marque la signature")
			}
		})
	}
}

// When the filter changed what leads to the signature, or what it holds, nothing goes: better a
// signature too many than a line of the message lost.
func TestQuoteKeepsClassicSignatureInDoubt(t *testing.T) {
	for _, c := range []struct{ name, original, filtered string }{
		{name: "un élément retiré avant",
			original: `<div>Réponse.</div><form><input name="q"></form><div data-marker="__SIG_PRE__"><div>Jean Dupont</div></div><div>Suite du message</div>`,
			filtered: `<div>Réponse.</div><div><div>Jean Dupont</div></div><div>Suite du message</div>`},
		{name: "un élément ajouté avant",
			original: `<div>Réponse.</div><div data-marker="__SIG_PRE__"><div>Jean Dupont</div></div>`,
			filtered: `<p></p><div>Réponse.</div><div><div>Jean Dupont</div></div>`},
		{name: "une autre balise",
			original: `<div>Réponse.</div><div data-marker="__SIG_PRE__">Jean Dupont</div>`,
			filtered: `<div>Réponse.</div><p>Jean Dupont</p>`},
		{name: "un autre texte",
			original: `<div>Réponse.</div><div data-marker="__SIG_PRE__"><div>Jean Dupont</div><div><a href="https://exemple.fr">Notre site</a></div></div>`,
			filtered: `<div>Réponse.</div><div><div>Jean Dupont</div><div></div></div>`},
		{name: "une autre image",
			original: `<div>Réponse.</div><div data-marker="__SIG_PRE__"><div>Jean Dupont</div><img src="https://exemple.fr/logo.png"></div>`,
			filtered: `<div>Réponse.</div><div><div>Jean Dupont</div></div>`},
		{name: "rien que le logo",
			original: `<div>Réponse.</div><div data-marker="__SIG_PRE__"><img src="https://exemple.fr/logo.png"></div>`,
			filtered: `<div>Réponse.</div><div><img dfsrc="https://exemple.fr/logo.png"></div>`},
		{name: "le « -- » sans la signature",
			original: `<div>Réponse.</div><div data-marker="__SIG_POST__">-- </div><div>Jean Dupont</div>`,
			filtered: `<div>Réponse.</div><div>-- </div><div>Jean Dupont, et la suite</div>`},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := trimQuote(context.Background(), c.filtered, c.original); got != c.filtered {
				t.Errorf("la version filtrée change : %s\n→ %s", c.filtered, got)
			}
		})
	}
}

// The HTML as sent shows where a signature is, never what is quoted: what the filter took out
// stays out. (A <script> beside the signature would shift its path: it would then stay.)
func TestQuoteTakesNothingFromTheOriginal(t *testing.T) {
	original := `<div>Réponse <span onclick="alert(1)" style="position:fixed">piège</span><script>alert(2)</script></div>` +
		`<div data-marker="__SIG_PRE__"><div>Jean Dupont</div></div>`
	filtered := `<div>Réponse <span>piège</span></div><div><div>Jean Dupont</div></div>`
	got := trimQuote(context.Background(), filtered, original)
	if strings.Contains(got, "Jean Dupont") || !strings.Contains(got, "piège") {
		t.Errorf("la signature part, le texte reste : %s", got)
	}
	for _, s := range []string{"onclick", "position", "script", "alert", "data-marker"} {
		if strings.Contains(got, s) {
			t.Errorf("%q vient du HTML d'origine : %s", s, got)
		}
	}
}

// From the composer: the reply reads the message as it was sent, and quotes the filtered version
// without Classic's signature. If that read fails, the quote is made as before.
func TestReplyToClassicMessage(t *testing.T) {
	original := `<html><body><div style="font-family: arial"><div>Noté pour jeudi.</div><div><br></div>` +
		`<div data-marker="__SIG_PRE__"><div>Jean Dupont<br>Service informatique</div></div></div></body></html>`
	for name, c := range map[string]struct {
		err       error
		signature bool
	}{
		"lu":        {signature: false},
		"illisible": {err: errors.New("no"), signature: true},
	} {
		store := &originalStore{Store: demo.New(time.Now()), ctype: "text/html; charset=utf-8", body: []byte(original), filtered: unmarked(original), err: c.err}
		s, err := New(store, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil {
			t.Fatal(err)
		}
		_, body := get(t, s.Handler(), "/ng/nouveau?type=r&m=7", map[string]string{"HX-Request": "true"})
		if !strings.Contains(body, "Noté pour jeudi.") || strings.Contains(body, "Service informatique") != c.signature {
			t.Errorf("%s : %s", name, body)
		}
		if strings.Contains(body, "data-marker") || strings.Contains(body, "__SIG_PRE__") {
			t.Errorf("%s : la citation reprend le HTML d'origine : %s", name, body)
		}
	}
}

// The reply's own signature stays: only the quoted one goes.
func TestReplyKeepsItsOwnSignature(t *testing.T) {
	account, h := serverAccount(t)
	res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Re: Formation"},
		"corps": {`<div>Je confirme.</div><div class="signature"><p>Ligne directe 01 02 03 04 05</p></div>`}, "origine": {"33"}, "rt": {"r"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("code %d", res.StatusCode)
	}
	f, err := account.Thread(t.Context(), "3", "2")
	if err != nil {
		t.Fatal(err)
	}
	sent := f.Messages[len(f.Messages)-1]
	if !strings.Contains(sent.HTML, `class="signature"`) {
		t.Fatalf("le message envoyé garde sa marque de signature : %s", sent.HTML)
	}
	_, body := get(t, h, "/ng/nouveau?type=r&m="+sent.ID, map[string]string{"HX-Request": "true"})
	if !strings.Contains(body, "Je confirme.") || strings.Contains(body, "Ligne directe") || !strings.Contains(body, `<div class="signature">`) {
		t.Errorf("la signature citée part, celle de la réponse reste : %s", body)
	}
	// The demonstration letter calls its logo by cid: the reply would not carry it.
	if _, body = get(t, h, "/ng/nouveau?type=r&m=7", map[string]string{"HX-Request": "true"}); strings.Contains(body, "cid:") ||
		!strings.Contains(body, "nouvelle convention") {
		t.Errorf("réponse à la lettre : %s", body)
	}
}

// In the composer, a quoted block cannot leave the flow: it would cover what the user types. The
// reading, inside its iframe, keeps the layout.
func TestComposerKeepsStylesInTheFlow(t *testing.T) {
	src := `<div style="position:fixed;top:0;right:0;bottom:0;left:0;z-index:9;color:red;margin:4px">x</div>`
	for name, got := range map[string]string{"rédaction": sanitize(lecture.PolicyCompose, src), "brouillon": sanitize(lecture.PolicyDraft, src)} {
		for _, gone := range []string{"position", "top", "right", "bottom", "left", "z-index"} {
			if strings.Contains(got, gone) {
				t.Errorf("%s : %s reste : %s", name, gone, got)
			}
		}
		if !strings.Contains(got, "red") || !strings.Contains(got, "margin") {
			t.Errorf("%s : le reste du style se perd : %s", name, got)
		}
	}
	read, _ := lecture.Clean(src, false)
	for _, kept := range []string{"position", "top", "right", "bottom", "left", "z-index"} {
		if !strings.Contains(read, kept) {
			t.Errorf("lecture : %s se perd : %s", kept, read)
		}
	}
}

// A message too large to be read as a tree still gives its text.
func TestInTextOfAMessagePastTheBound(t *testing.T) {
	got := inText("<p>BONJOUR</p>" + strings.Repeat("<p>x</p>", 220000))
	if !strings.HasPrefix(got, "BONJOUR\n") || strings.Count(got, "x") != 220000 {
		t.Errorf("the text of the message: %d bytes, %.40q", len(got), got)
	}
}
