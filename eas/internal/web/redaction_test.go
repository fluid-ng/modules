package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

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
		`name="origine" value="33"`, `name="rt" value="r"`, "a écrit :", "<blockquote>", `class="signature"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("réponse : absent %q", expected)
		}
	}
	if strings.Contains(body, "<!doctype html>") {
		t.Error("htmx attend le panneau seul")
	}
	if _, body = get(t, h, "/ng/nouveau?type=f&m=2", in); !strings.Contains(body, `value="Fwd: Facture d’octobre à valider"`) ||
		!strings.Contains(body, `name="reprise" value="2:2"`) || !strings.Contains(body, "Mail transféré") || strings.Contains(body, `name="a"`) {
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
	return w.Result(), string(body)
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
	r := httptest.NewRequest(http.MethodPost, "/ng/redaction/joindre?nom=note.txt", strings.NewReader("contenu"))
	r.Header.Set("Content-Type", "text/plain")
	r.Header.Set("X-CSRF-Token", tokenTest)
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"aid"`) {
		t.Errorf("code %d : %s", w.Code, w.Body.String())
	}
	without := httptest.NewRequest(http.MethodPost, "/ng/redaction/joindre?nom=note.txt", strings.NewReader("contenu"))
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
	if strings.Contains(strings.ToLower(body), "le aujourd") || !strings.Contains(body, "novembre 2026 à 08:58, Julien Roux a écrit :") {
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
