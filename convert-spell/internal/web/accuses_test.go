// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// receiptPost sends the gesture of the banner, as htmx does.
func receiptPost(t *testing.T, h http.Handler, msg string, form url.Values) (*http.Response, string) {
	t.Helper()
	form.Set("csrf", tokenCSRFTest)
	return submit(t, h, http.MethodPost, "/ng/d/2/m/"+msg, map[string]string{cookieCSRF: tokenCSRFTest}, form, map[string]string{"HX-Request": "true"})
}

const askedByMarc = "Marc Lefèvre demande un accusé de lecture."

// With « prompt », the pane asks, and says where a receipt would go when it is not the author.
func TestReceiptAsked(t *testing.T) {
	account, h := serverAccount(t)
	_, body := get(t, h, "/ng/d/2/m/4", nil)
	if !strings.Contains(body, askedByMarc) || !strings.Contains(body, `hx-post="/ng/d/2/m/4/msg/42/accuse" hx-vals='{"op":"envoyer"}'`) ||
		!strings.Contains(body, `hx-vals='{"op":"ignorer"}'`) || strings.Contains(body, `hx-trigger="load"`) {
		t.Errorf("bandeau : %s", body)
	}
	_, body = get(t, h, "/ng/d/2/m/2", nil)
	if !strings.Contains(body, "à envoyer à <strong>suivi.factures@exemple.fr</strong>, qui n’est pas son adresse") {
		t.Error("l'adresse étrangère n'est pas dite")
	}
	if len(account.ReceiptsSent()) != 0 {
		t.Fatal("un accusé est parti sans geste")
	}
	res, body := receiptPost(t, h, "4/msg/42/accuse", url.Values{"op": {"envoyer"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Accusé de lecture envoyé à marc.lefevre@exemple.fr.") {
		t.Errorf("%d %s", res.StatusCode, body)
	}
	if sent := account.ReceiptsSent(); !slices.Equal(sent, []string{"42"}) {
		t.Errorf("envoyés : %v", sent)
	}
	// Done: no more banner, and a second gesture (an older page) sends nothing.
	if _, body = get(t, h, "/ng/d/2/m/4", nil); strings.Contains(body, askedByMarc) {
		t.Error("le bandeau revient")
	}
	if _, body = receiptPost(t, h, "4/msg/42/accuse", url.Values{"op": {"envoyer"}}); body != "" || len(account.ReceiptsSent()) != 1 {
		t.Errorf("second envoi : %q %v", body, account.ReceiptsSent())
	}
	// Declined: marked, never sent, not asked again.
	if res, body = receiptPost(t, h, "2/msg/2/accuse", url.Values{"op": {"ignorer"}}); res.StatusCode != http.StatusOK || body != "" {
		t.Errorf("refus : %d %q", res.StatusCode, body)
	}
	if _, body = get(t, h, "/ng/d/2/m/2", nil); strings.Contains(body, "demande un accusé") || len(account.ReceiptsSent()) != 1 {
		t.Error("le refus n'est pas retenu, ou un accusé est parti")
	}
}

// With « always », a receipt to the author goes as the pane opens, and the pane says so; one asked
// elsewhere is still asked. The server checks again: auto=1 sends only what « always » allows.
func TestReceiptAlways(t *testing.T) {
	account, h := serverAccount(t)
	_ = account.WriteReceiptPolicy(t.Context(), mail.ReceiptPolicy{Send: mail.ReceiptsAlways})
	_, body := get(t, h, "/ng/d/2/m/4", nil)
	if !strings.Contains(body, `hx-vals='{"op":"envoyer","auto":"1"}' hx-trigger="load"`) || !strings.Contains(body, "Envoi de l’accusé de lecture à marc.lefevre@exemple.fr, comme le veut votre réglage") {
		t.Errorf("envoi annoncé : %s", body)
	}
	if len(account.ReceiptsSent()) != 0 {
		t.Fatal("l'ouverture seule a envoyé : seul le geste de la page le fait")
	}
	if _, body = get(t, h, "/ng/d/2/m/2", nil); !strings.Contains(body, "suivi.factures@exemple.fr") || strings.Contains(body, `"auto":"1"`) {
		t.Error("ailleurs que chez l'auteur, la question est posée")
	}
	if _, body = receiptPost(t, h, "2/msg/2/accuse", url.Values{"op": {"envoyer"}, "auto": {"1"}}); body != "" || len(account.ReceiptsSent()) != 0 {
		t.Errorf("auto=1 vers une autre adresse : %q", body)
	}
	if _, body = receiptPost(t, h, "4/msg/42/accuse", url.Values{"op": {"envoyer"}, "auto": {"1"}}); !strings.Contains(body, "Accusé de lecture envoyé") {
		t.Errorf("auto : %q", body)
	}
	if !slices.Equal(account.ReceiptsSent(), []string{"42"}) {
		t.Errorf("%v", account.ReceiptsSent())
	}
}

// « never », or the feature closed: nothing shown, nothing sent, whatever is posted.
func TestReceiptNever(t *testing.T) {
	account, h := serverAccount(t)
	_ = account.WriteReceiptPolicy(t.Context(), mail.ReceiptPolicy{Send: mail.ReceiptsNever})
	if _, body := get(t, h, "/ng/d/2/m/4", nil); strings.Contains(body, "accusé de lecture") {
		t.Error("bandeau malgré « jamais »")
	}
	for _, form := range []url.Values{{"op": {"envoyer"}}, {"op": {"envoyer"}, "auto": {"1"}}} {
		if _, body := receiptPost(t, h, "4/msg/42/accuse", form); body != "" {
			t.Errorf("%v : %q", form, body)
		}
	}
	if len(account.ReceiptsSent()) != 0 {
		t.Errorf("parti malgré « jamais » : %v", account.ReceiptsSent())
	}
	if res, _ := submit(t, h, http.MethodPost, "/ng/d/2/m/4/msg/42/accuse", nil, url.Values{"op": {"envoyer"}}, nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("sans jeton CSRF : %d", res.StatusCode)
	}
}

func TestReceiptDecision(t *testing.T) {
	asks := mail.Message{Email: "a@exemple.fr", ReceiptTo: []mail.Address{{Email: "A@exemple.fr"}}, Charge: true, FolderID: "2"}
	always := mail.ReceiptPolicy{Enabled: true, Send: mail.ReceiptsAlways}
	for _, c := range []struct {
		name   string
		p      mail.ReceiptPolicy
		change func(*mail.Message)
		want   string
	}{
		{"à l'auteur", always, func(*mail.Message) {}, receiptAuto},
		{"demander", mail.ReceiptPolicy{Enabled: true, Send: mail.ReceiptsAsk}, func(*mail.Message) {}, receiptAsk},
		{"fonction fermée", mail.ReceiptPolicy{Send: mail.ReceiptsAlways}, func(*mail.Message) {}, ""},
		{"indésirables", always, func(m *mail.Message) { m.FolderID = mail.FolderSpam }, ""},
		{"déjà fait", always, func(m *mail.Message) { m.ReceiptDone = true }, ""},
		{"de moi", always, func(m *mail.Message) { m.FromMe = true }, ""},
		{"brouillon", always, func(m *mail.Message) { m.Draft = true }, ""},
		{"replié", always, func(m *mail.Message) { m.Charge = false }, ""},
		{"ailleurs", always, func(m *mail.Message) { m.ReceiptTo = append(m.ReceiptTo, mail.Address{Email: "b@exemple.fr"}) }, receiptAsk},
	} {
		m := asks
		m.ReceiptTo = slices.Clone(asks.ReceiptTo)
		c.change(&m)
		if got := receiptFor(c.p, m); got != c.want {
			t.Errorf("%s : %q", c.name, got)
		}
	}
}

func TestReceiptSettings(t *testing.T) {
	account, h := serverAccount(t)
	_, body := get(t, h, "/ng/reglages/general", nil)
	if !strings.Contains(body, `name="envoi" value="prompt" checked`) || strings.Contains(body, `name="demander" value="1" checked`) {
		t.Errorf("carte : %s", body)
	}
	res, _ := sendForm(t, h, "/ng/reglages/accuses", url.Values{"envoi": {"always"}, "demander": {"1"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/general?ok=accuses" {
		t.Fatalf("%d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if p, _ := account.ReceiptPolicy(t.Context()); p.Send != mail.ReceiptsAlways || !p.Request {
		t.Errorf("%+v", p)
	}
	if res, _ = sendForm(t, h, "/ng/reglages/accuses", url.Values{"envoi": {"parfois"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("valeur inconnue : %d", res.StatusCode)
	}
	// The composer ticks the box as the preference says, and a reply sent with it asks for one.
	if _, body = get(t, h, "/ng/nouveau", nil); !strings.Contains(body, `name="accuse" value="1" checked`) {
		t.Error("case non cochée malgré la préférence")
	}
	res, _ = sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Re: Formation"},
		"corps": {"<p>Merci</p>"}, "origine": {"33"}, "rt": {"r"}, "accuse": {"1"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("envoi : %d", res.StatusCode)
	}
	f, _ := account.Thread(t.Context(), "3", "2")
	if d := f.Messages[len(f.Messages)-1]; len(d.ReceiptTo) != 1 || d.ReceiptTo[0].Email != "camille.bernard@exemple.fr" {
		t.Errorf("accusé demandé : %+v", d.ReceiptTo)
	}
}
