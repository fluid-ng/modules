// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// A reply includes what the account says, as Classic lays it out: nothing; the message attached;
// its text under its headers (the server's default), or under « a écrit », quoted or not; its last
// message only, without what it quotes itself.
func TestReplyQuoting(t *testing.T) {
	account, h := serverAccount(t)
	htmx := map[string]string{"HX-Request": "true"}
	reply := func(value string) string {
		t.Helper()
		if err := account.WriteQuoting(t.Context(), mail.ReadQuoting(value), mail.ReadForwardQuoting(""), ">"); err != nil {
			t.Fatal(err)
		}
		_, body := get(t, h, "/ng/nouveau?type=r&m=33", htmx)
		return body
	}
	const headers = `<hr id="zwchr"><p><b>De :</b> Julien Roux &lt;julien.roux@exemple.fr&gt;<br><b>À :</b> Camille Bernard &lt;camille.bernard@exemple.fr&gt;<br><b>Envoyé :</b> 4 novembre 2026 à 08:58<br>`
	const own, older = "je réserve la salle du premier étage", "Jeudi après-midi me conviendrait"
	for value, want := range map[string]struct{ in, out []string }{
		"includeNone":         {in: []string{`class="signature"`}, out: []string{own, "zwchr", "a écrit", `name="message"`}},
		"includeAsAttachment": {in: []string{`name="message" value="33"`, ".eml</span>", `class="signature"`}, out: []string{own, "zwchr", "a écrit"}},
		"includeBodyAndHeaders": {in: []string{headers, "<b>Objet :</b> Formation sécurité au travail</p><div><p>Ça me va", older},
			out: []string{"<blockquote>", "Julien Roux a écrit"}},
		"includeBodyAndHeadersWithPrefix": {in: []string{`<hr id="zwchr"><blockquote><p><b>De :</b> Julien Roux`, older}},
		"includeBodyWithPrefix":           {in: []string{"Julien Roux a écrit :</p><blockquote><div><p>Ça me va", older}, out: []string{"zwchr"}},
		"includeBodyOnly":                 {in: []string{"Julien Roux a écrit :</p><div><p>Ça me va", older}, out: []string{"zwchr", "<blockquote>"}},
		"includeSmart":                    {in: []string{"Julien Roux a écrit :</p><div><p>Ça me va", own}, out: []string{older, "zwchr", "<blockquote>"}},
		"includeSmartAndHeadersWithPrefix": {in: []string{`<hr id="zwchr"><blockquote><p><b>De :</b> Julien Roux`, own},
			out: []string{older}},
	} {
		body := reply(value)
		for _, s := range want.in {
			if !strings.Contains(body, s) {
				t.Errorf("%s : absent %q", value, s)
			}
		}
		for _, s := range want.out {
			if strings.Contains(body, s) {
				t.Errorf("%s : de trop %q", value, s)
			}
		}
	}
}

// The last message only: what it wrote, without what it quotes, its « a écrit » line included,
// whatever the client that marked it.
func TestQuotingSmartHTML(t *testing.T) {
	q := quoting{Quoting: mail.Quoting{What: mail.QuoteSmart}}
	for name, source := range map[string]string{
		"apple": `<div>Ma réponse.</div><div>Le 3 nov. à 10:00, Marc a écrit :</div><blockquote>Avant</blockquote>`,
		"gmail": `<div>Ma réponse.</div><div class="gmail_quote"><div class="gmail_attr">Le 3 nov., Marc a écrit :</div><blockquote>Avant</blockquote></div>`,
	} {
		got := q.html(inFrench(), &mail.Message{HTML: source, From: "Lou", Email: "lou@exemple.fr", Date: time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)}, "")
		if !strings.Contains(got, "Ma réponse.") || strings.Contains(got, "Avant") || strings.Contains(got, "Marc a écrit") || !strings.Contains(got, "Lou a écrit") {
			t.Errorf("%s : %s", name, got)
		}
	}
	// Nothing quoted: the whole message.
	if got := q.html(inFrench(), &mail.Message{HTML: `<p>Seul.</p>`, From: "Lou"}, ""); !strings.Contains(got, "<p>Seul.</p>") {
		t.Errorf("sans citation : %s", got)
	}
}

// The quoted headers: a name with its address, an address alone, empty ones left out.
func TestQuotedRows(t *testing.T) {
	m := &mail.Message{Email: "a@exemple.fr", ListTo: []mail.Address{{Name: "Bea", Email: "b@exemple.fr"}, {Email: "c@exemple.fr"}, {Name: "d@exemple.fr", Email: "d@exemple.fr"}},
		Subject: "Point", Date: time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)}
	got := ""
	for _, r := range quotedRows(french, m) {
		got += r[0] + "=" + r[1] + ";"
	}
	if got != "De=a@exemple.fr;À=Bea <b@exemple.fr>, c@exemple.fr, d@exemple.fr;Envoyé=3 novembre 2026 à 10:00;Objet=Point;" {
		t.Errorf("%s", got)
	}
}

// In plain text: the headers under Classic's divider, the account's prefix before each row.
func TestReplyQuotingText(t *testing.T) {
	account, h := serverAccount(t)
	if err := account.WriteComposeFormat(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	q := mail.ReadQuoting("includeBodyAndHeadersWithPrefix")
	if err := account.WriteQuoting(t.Context(), q, q, "|"); err != nil {
		t.Fatal(err)
	}
	_, body := get(t, h, "/ng/nouveau?type=r&m=33", map[string]string{"HX-Request": "true"})
	if body = html.UnescapeString(body); !strings.Contains(body, "----- Mail d’origine -----\n| De : Julien Roux <julien.roux@exemple.fr>\n") ||
		!strings.Contains(body, "|\n| Ça me va pour jeudi 14 h") {
		t.Errorf("texte : %s", body)
	}
	_, body = get(t, h, "/ng/nouveau?type=f&m=33", map[string]string{"HX-Request": "true"})
	if body = html.UnescapeString(body); !strings.Contains(body, "----- Mail transféré -----\n| De : Julien Roux") {
		t.Errorf("transfert en texte : %s", body)
	}
	// The last message only, in plain text too.
	if err := account.WriteQuoting(t.Context(), mail.ReadQuoting("includeSmart"), q, ">"); err != nil {
		t.Fatal(err)
	}
	_, body = get(t, h, "/ng/nouveau?type=r&m=33", map[string]string{"HX-Request": "true"})
	if body = html.UnescapeString(body); !strings.Contains(body, "a écrit :\nÇa me va pour jeudi 14 h") || strings.Contains(body, "Jeudi après-midi me conviendrait") {
		t.Errorf("dernier mail en texte : %s", body)
	}
	// Nothing included: the text is a new message's, the signature alone.
	_, fresh := get(t, h, "/ng/nouveau", map[string]string{"HX-Request": "true"})
	if err := account.WriteQuoting(t.Context(), mail.ReadQuoting("includeNone"), q, ">"); err != nil {
		t.Fatal(err)
	}
	_, body = get(t, h, "/ng/nouveau?type=r&m=33", map[string]string{"HX-Request": "true"})
	if textarea(body) == "" || textarea(body) != textarea(fresh) {
		t.Errorf("sans citation : %q, nouveau : %q", textarea(body), textarea(fresh))
	}
}

// textarea is the plain-text editor's content.
func textarea(body string) string {
	_, after, _ := strings.Cut(body, `id="r-brut"`)
	_, after, _ = strings.Cut(after, ">")
	text, _, _ := strings.Cut(after, "</textarea>")
	return text
}

// A forward includes the text, under its headers by default, or the message attached, as « Transférer
// en pièce jointe » does.
func TestForwardQuoting(t *testing.T) {
	account, h := serverAccount(t)
	htmx := map[string]string{"HX-Request": "true"}
	_, body := get(t, h, "/ng/nouveau?type=f&m=2", htmx)
	if !strings.Contains(body, "<p>----- Mail transféré -----</p><p><b>De :</b> ") || strings.Contains(body, "<blockquote>") || !strings.Contains(body, `name="reprise"`) {
		t.Errorf("par défaut : %s", body)
	}
	if err := account.WriteQuoting(t.Context(), mail.ReadQuoting(""), mail.ReadForwardQuoting("includeBodyWithPrefix"), ">"); err != nil {
		t.Fatal(err)
	}
	if _, body = get(t, h, "/ng/nouveau?type=f&m=2", htmx); !strings.Contains(body, "a écrit :</p><blockquote><div>") {
		t.Errorf("avec préfixe, sans en-têtes : %s", body)
	}
	if err := account.WriteQuoting(t.Context(), mail.ReadQuoting(""), mail.ReadForwardQuoting("includeAsAttachment"), ">"); err != nil {
		t.Fatal(err)
	}
	if _, body = get(t, h, "/ng/nouveau?type=f&m=2", htmx); !strings.Contains(body, `name="message" value="2"`) || strings.Contains(body, "Mail transféré") ||
		strings.Contains(body, `name="reprise"`) || !strings.Contains(body, `aria-label="Transférer"`) {
		t.Errorf("en pièce jointe : %s", body)
	}
}

// The quick reply follows the preference too: with the message attached, it leaves with it.
func TestQuickReplyAttached(t *testing.T) {
	account, h := serverAccount(t)
	if err := account.WriteQuoting(t.Context(), mail.ReadQuoting("includeAsAttachment"), mail.ReadForwardQuoting(""), ">"); err != nil {
		t.Fatal(err)
	}
	if res, _ := sendForm(t, h, "/ng/redaction/rapide", url.Values{"m": {"33"}, "type": {"r"}, "texte": {"Entendu."}}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("envoi : %d", res.StatusCode)
	}
	f, err := account.Thread(t.Context(), "3", "2")
	if err != nil {
		t.Fatal(err)
	}
	sent := f.Messages[len(f.Messages)-1]
	if len(sent.Attachments) != 1 || sent.Attachments[0].Ext != "EML" || strings.Contains(sent.HTML, "zwchr") {
		t.Errorf("réponse rapide : %+v", sent)
	}
}

// unreadableInfo cannot read the account's preferences.
type unreadableInfo struct{ *demo.Store }

func (unreadableInfo) Info(context.Context) (mail.Info, error) {
	return mail.Info{}, errors.New("GetInfo")
}

// The preferences unread, a reply quotes as the server's default does: the text under its headers.
func TestQuotingUnread(t *testing.T) {
	s, err := New(unreadableInfo{demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if _, body := get(t, s.Handler(), "/ng/nouveau?type=r&m=33", map[string]string{"HX-Request": "true"}); !strings.Contains(body, `<hr id="zwchr"><p><b>De :</b>`) {
		t.Errorf("réponse : %s", body)
	}
	if _, body := get(t, s.Handler(), "/ng/nouveau?type=f&m=2", map[string]string{"HX-Request": "true"}); !strings.Contains(body, "<p>----- Mail transféré -----</p><p><b>De :</b>") {
		t.Errorf("transfert : %s", body)
	}
}

// Réglages › Général › Citation: the server's default read, Classic's choices only, written together.
func TestQuotingSetting(t *testing.T) {
	account, h := serverAccount(t)
	_, page := get(t, h, "/ng/reglages/general", nil)
	for _, want := range []string{`name="reponse" value="texte" checked`, `name="reponse-entetes" value="1" checked`, `name="reponse-prefixe" value="1">`,
		`name="transfert" value="texte" checked`, `name="transfert-entetes" value="1" checked`, `name="prefixe" value="&gt;" checked`} {
		if !strings.Contains(page, want) {
			t.Errorf("par défaut : absent %q", want)
		}
	}
	form := url.Values{"reponse": {"dernier"}, "reponse-prefixe": {"1"}, "transfert": {"texte"}, "transfert-prefixe": {"1"}, "prefixe": {"|"}}
	res, _ := settingsPost(t, h, "citation", form)
	info, _ := account.Info(t.Context())
	if res.StatusCode != http.StatusSeeOther || !strings.HasSuffix(res.Header.Get("Location"), "/reglages/general?ok=citation") ||
		info.ReplyQuoting != (mail.Quoting{What: mail.QuoteSmart, Prefix: true}) || info.ForwardQuoting != (mail.Quoting{What: mail.QuoteBody, Prefix: true}) || info.QuotePrefix != "|" {
		t.Fatalf("enregistrement : %d %q %+v %+v %q", res.StatusCode, res.Header.Get("Location"), info.ReplyQuoting, info.ForwardQuoting, info.QuotePrefix)
	}
	_, page = get(t, h, "/ng/reglages/general?ok=citation", nil)
	for _, want := range []string{`name="reponse" value="dernier" checked`, `name="reponse-prefixe" value="1" checked`, `name="reponse-entetes" value="1">`,
		`name="transfert" value="texte" checked`, `name="transfert-prefixe" value="1" checked`, `name="transfert-entetes" value="1">`, `name="prefixe" value="|" checked`, "Citation enregistrée."} {
		if !strings.Contains(page, want) {
			t.Errorf("relu : absent %q", want)
		}
	}
	form.Set("transfert", "piece")
	if res, _ = settingsPost(t, h, "citation", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("en pièce jointe : %d", res.StatusCode)
	}
	if _, page = get(t, h, "/ng/reglages/general", nil); !strings.Contains(page, `name="transfert" value="piece" checked`) {
		t.Error("transfert en pièce jointe non relu")
	}
	info, _ = account.Info(t.Context())
	for name, bad := range map[string]url.Values{
		"réponse inconnue":  {"reponse": {"includeBody"}, "transfert": {"texte"}, "prefixe": {">"}},
		"transfert sans":    {"reponse": {"texte"}, "transfert": {"rien"}, "prefixe": {">"}},
		"transfert dernier": {"reponse": {"texte"}, "transfert": {"dernier"}, "prefixe": {">"}},
		"préfixe inconnu":   {"reponse": {"texte"}, "transfert": {"texte"}, "prefixe": {"#"}},
		"préfixe absent":    {"reponse": {"texte"}, "transfert": {"texte"}},
		"réponse absente":   {"transfert": {"texte"}, "prefixe": {">"}},
		"transfert absent":  {"reponse": {"texte"}, "prefixe": {">"}},
	} {
		if res, _ := settingsPost(t, h, "citation", bad); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s : %d", name, res.StatusCode)
		}
	}
	if after, _ := account.Info(t.Context()); after.ReplyQuoting != info.ReplyQuoting || after.ForwardQuoting != info.ForwardQuoting || after.QuotePrefix != "|" {
		t.Error("un refus a écrit")
	}
}
