// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// A draft reopened keeps its body images, saved again and again. Zimbra numbers the parts of a
// draft anew at each SaveDraft: the composer names them by their Content-ID, and the server finds
// their part just before writing. The demo numbers anew too, and refuses a part that is gone.
func TestReopenedDraftKeepsItsImages(t *testing.T) {
	account, h := serverAccount(t)
	ajax := map[string]string{"HX-Request": "true"}
	shown := regexp.MustCompile(`<img[^>]* src="(/ng/enligne/([^/"]+)/pj/[^/"]+)"`)
	field := regexp.MustCompile(`name="enligne" value="([^"]+)"`)
	open := func(path string) (src, msg, value string) {
		t.Helper()
		_, body := get(t, h, path, ajax)
		s, f := shown.FindStringSubmatch(body), field.FindStringSubmatch(body)
		if s == nil || f == nil {
			t.Fatalf("%s : le logo et son champ manquent : %s", path, body)
		}
		return s[1], s[2], strings.ReplaceAll(f[1], "&amp;", "&")
	}
	save := func(id, src, value string) string {
		t.Helper()
		res, body := sendForm(t, h, "/ng/redaction/brouillon", url.Values{"id": {id}, "objet": {"Fwd: Lettre"},
			"corps": {`<p>À relire</p><p><img src="` + src + `" alt="Logo"></p>`}, "origine": {"7"}, "rt": {"w"}, inlineField: {value}})
		var out map[string]string
		if res.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &out) != nil {
			t.Fatalf("brouillon non enregistré : %d %s", res.StatusCode, body)
		}
		m, err := account.Message(t.Context(), out["id"])
		if err != nil || m.Inline["logo@exemple"] == "" || !mail.CalledCIDs(m.HTML)["logo@exemple"] {
			t.Fatalf("le brouillon a perdu son logo : %+v %v", m, err)
		}
		return out["id"]
	}

	src, msg, value := open("/ng/nouveau?type=f&m=7")
	if msg != "7" {
		t.Fatalf("le transfert montre le logo de la lettre : %s", src)
	}
	draft := save("", src, value)

	src, msg, value = open("/ng/nouveau?type=brouillon&m=" + draft)
	if msg != draft {
		t.Fatalf("rouvert, le brouillon montre son propre logo : %s", src)
	}
	for range 3 {
		if id := save(draft, src, value); id != draft {
			t.Fatalf("le brouillon change d'identifiant : %s", id)
		}
	}
	res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"id": {draft}, "a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Fwd: Lettre"},
		"corps": {`<p>À relire</p><p><img src="` + src + `" alt="Logo"></p>`}, "origine": {"7"}, "rt": {"w"}, inlineField: {value}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("envoi : %d", res.StatusCode)
	}
}

// A draft reopened keeps its attachments when one is removed. Its parts are numbered by their
// place: the next ones move up at the first write, and the composer, still naming the old part,
// would then ask for one the draft no longer has, or copy another. Here the invoice's three
// attachments, parts 3 to 5 when the draft is opened, are parts 2 to 4 after the first save.
func TestReopenedDraftKeepsItsAttachments(t *testing.T) {
	account, h := serverAccount(t)
	ajax := map[string]string{"HX-Request": "true"}
	field := regexp.MustCompile(`name="reprise" value="([^"]+)"`)
	reprises := func(path string) []string {
		t.Helper()
		_, body := get(t, h, path, ajax)
		var out []string
		for _, f := range field.FindAllStringSubmatch(body, -1) {
			out = append(out, html.UnescapeString(f[1]))
		}
		return out
	}
	names := func(id string) string {
		t.Helper()
		m, err := account.Message(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		var n []string
		for _, a := range m.Attachments {
			n = append(n, a.Name)
		}
		return strings.Join(n, ", ")
	}
	form := func(id string, reprise []string, documents ...string) url.Values {
		return url.Values{"id": {id}, "a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Fwd: Facture"}, "corps": {"<p>À valider</p>"},
			"origine": {"2"}, "rt": {"w"}, "reprise": reprise, "document": documents}
	}
	save := func(id string, reprise []string, documents ...string) string {
		t.Helper()
		res, body := sendForm(t, h, "/ng/redaction/brouillon", form(id, reprise, documents...))
		var out map[string]string
		if res.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &out) != nil {
			t.Fatalf("brouillon non enregistré : %d %s", res.StatusCode, body)
		}
		return out["id"]
	}

	forward := reprises("/ng/nouveau?type=f&m=2")
	if len(forward) != 3 {
		t.Fatalf("le transfert reprend les trois pièces de la facture : %q", forward)
	}
	draft := save("", forward, "f3")
	invoice := "facture-2026-1031.pdf, detail-prestations.xlsx, bon-de-livraison.png"
	if got := names(draft); got != "Note de service.docx, "+invoice {
		t.Fatalf("pièces du brouillon : %s", got)
	}

	reopened := reprises("/ng/nouveau?type=brouillon&m=" + draft)
	if len(reopened) != 4 {
		t.Fatalf("rouvert, le brouillon reprend ses quatre pièces : %q", reopened)
	}
	kept := reopened[1:] // the note is removed, the invoice's three move up
	for i := range 3 {
		if id := save(draft, kept); id != draft {
			t.Fatalf("le brouillon change d'identifiant : %s", id)
		}
		if got := names(draft); got != invoice {
			t.Fatalf("enregistrement %d : pièces du brouillon : %q", i+1, got)
		}
	}
	res, body := sendForm(t, h, "/ng/redaction/envoyer", form(draft, kept))
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("envoi : %d %s", res.StatusCode, body)
	}
	sent, err := account.List(t.Context(), "5", "", 0, 1)
	if err != nil || len(sent) == 0 {
		t.Fatalf("envoyés : %v", err)
	}
	thread, err := account.Thread(t.Context(), sent[0].ID, "")
	if err != nil || len(thread.Messages) != 1 {
		t.Fatalf("message envoyé : %v", err)
	}
	if got := names(thread.Messages[0].ID); got != invoice {
		t.Fatalf("le message envoyé porte : %q", got)
	}
}

// Two attachments of a draft may share a name: the size tells them apart, then the part.
func TestSameAttachment(t *testing.T) {
	draft := []mail.Attachment{{Name: "scan.pdf", Size: "80 Ko", Part: "2"}, {Name: "scan.pdf", Size: "120 Ko", Part: "3"}, {Name: "note.txt", Size: "1 Ko", Part: "4"}}
	cases := []struct {
		x     mail.Reuse
		taken string
		want  string
	}{
		{mail.Reuse{Name: "scan.pdf", Size: "120 Ko", Part: "4"}, "", "3"},
		{mail.Reuse{Name: "scan.pdf", Size: "80 Ko", Part: "3"}, "", "2"},
		{mail.Reuse{Name: "scan.pdf", Size: "81 Ko", Part: "3"}, "", "3"},
		{mail.Reuse{Name: "scan.pdf", Size: "80 Ko", Part: "2"}, "2", "3"},
		{mail.Reuse{Name: "note.txt", Size: "1 Ko", Part: "4"}, "4", ""},
		{mail.Reuse{Name: "autre.txt", Size: "1 Ko", Part: "4"}, "", ""},
	}
	for _, c := range cases {
		a, ok := sameAttachment(draft, c.x, map[string]bool{c.taken: c.taken != ""})
		if got := map[bool]string{true: a.Part, false: ""}[ok]; got != c.want {
			t.Errorf("%+v, prise %q : partie %q, attendue %q", c.x, c.taken, got, c.want)
		}
	}
}
