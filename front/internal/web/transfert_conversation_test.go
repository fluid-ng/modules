// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// draftInThread adds a draft to the conversations it gives, or keeps only drafts, and remembers the
// folder each was read in.
type draftInThread struct {
	*demo.Store
	onlyDrafts bool
	extra      int // received messages added to the conversation
	folders    []string
}

func (s *draftInThread) Thread(ctx context.Context, id, folderID string) (*mail.Thread, error) {
	s.folders = append(s.folders, folderID)
	t, err := s.Store.Thread(ctx, id, folderID)
	if err != nil {
		return nil, err
	}
	draft := mail.Message{ID: "990", FolderID: "6", Subject: t.Subject, Draft: true}
	if s.onlyDrafts {
		t.Messages = nil
	}
	t.Messages = append(t.Messages, draft)
	for i := range s.extra {
		t.Messages = append(t.Messages, mail.Message{ID: strconv.Itoa(5000 + i), FolderID: "2", Subject: t.Subject})
	}
	return t, nil
}

// Forward the conversation: each of its messages, whole, drafts left out, in a message of one's
// own, tied to none of them; offered for one conversation, never for a selection nor by message.
func TestForwardConversation(t *testing.T) {
	account := &draftInThread{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}
	s, err := New(account, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	htmx := map[string]string{"HX-Request": "true"}

	_, body := get(t, h, "/ng/palette?mode=plus&dossier=2&conv=3", nil)
	if !strings.Contains(body, `href="/ng/nouveau?d=2&amp;m=3&amp;type=fconv" hx-get="/ng/nouveau?d=2&amp;m=3&amp;type=fconv" hx-target="#redaction-zone"`) ||
		!strings.Contains(body, "Transférer la conversation") {
		t.Error("palette : « Transférer la conversation » absent")
	}
	if _, body = get(t, h, "/ng/palette?mode=plus&dossier=2&conv=3,4", nil); strings.Contains(body, "type=fconv") {
		t.Error("offert pour une sélection")
	}

	res, body := get(t, h, "/ng/nouveau?type=fconv&m=3&d=2", htmx)
	f := fieldsOf(body)
	if res.StatusCode != http.StatusOK || f["origine"] != "" || f["rt"] != "" || !strings.Contains(body, "Transférer la conversation") ||
		!strings.Contains(body, `name="objet" value="Fwd: Formation sécurité au travail"`) ||
		strings.Count(body, `<span class="pj-nom">Formation sécurité au travail.eml</span>`) != 3 || strings.Contains(body, "Mail transféré") || strings.Contains(body, `name="reprise"`) {
		t.Errorf("rédaction : %d %v", res.StatusCode, f)
	}
	for _, id := range []string{"31", "32", "33"} {
		if !strings.Contains(body, `<input type="hidden" name="message" value="`+id+`">`) {
			t.Errorf("message %s absent", id)
		}
	}
	if strings.Contains(body, `name="message" value="990"`) {
		t.Error("le brouillon est transféré")
	}
	if len(account.folders) != 1 || account.folders[0] != "2" {
		t.Errorf("conversation lue dans %v", account.folders)
	}

	// Sent, each goes as a message/rfc822 part.
	res, _ = sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Fwd: Formation"},
		"format": {"html"}, "corps": {"<p>Pour info</p>"}, "message": {"31", "32", "33"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("envoi : %d", res.StatusCode)
	}
	sent := lastOf(t, account.Store, "5", "Fwd: Formation")
	if len(sent.Attachments) != 3 {
		t.Fatalf("pièces envoyées : %+v", sent.Attachments)
	}
	for _, a := range sent.Attachments {
		if a.Type != "message/rfc822" || a.Name != "Formation sécurité au travail.eml" {
			t.Errorf("pièce envoyée : %+v", a)
		}
	}

	// Nothing but drafts: nothing to forward.
	account.onlyDrafts = true
	if res, _ = get(t, h, "/ng/nouveau?type=fconv&m=3&d=2", htmx); res.StatusCode != http.StatusNotFound {
		t.Errorf("que des brouillons : %d", res.StatusCode)
	}
	account.onlyDrafts = false

	// A hundred messages at most, said on screen.
	account.extra = 97 // three of the conversation, and these
	if res, body = get(t, h, "/ng/nouveau?type=fconv&m=3&d=2", htmx); res.StatusCode != http.StatusOK || strings.Count(body, `name="message"`) != maxForwarded {
		t.Errorf("cent messages : %d, %d joints", res.StatusCode, strings.Count(body, `name="message"`))
	}
	account.extra = 98
	if res, body = get(t, h, "/ng/nouveau?type=fconv&m=3&d=2", htmx); res.StatusCode != http.StatusUnprocessableEntity ||
		strings.TrimSpace(body) != "Cette conversation compte 101 messages : elle ne se transfère pas en une fois, 100 au plus." {
		t.Errorf("cent un messages : %d %q", res.StatusCode, body)
	}
	account.extra = 0

	// One by one, the list has no conversation to forward.
	res, body = submit(t, h, http.MethodGet, "/ng/palette?mode=plus&dossier=2&conv=31", map[string]string{cookieView: "message"}, nil, nil)
	if res.StatusCode != http.StatusOK || strings.Contains(body, "type=fconv") || !strings.Contains(body, "Créer une tâche") {
		t.Errorf("offert pour un message seul : %d", res.StatusCode)
	}
}

// In plain text, the account's signature opens the text, and nothing else.
func TestForwardConversationPlain(t *testing.T) {
	account, h := serverAccount(t)
	if err := account.WriteComposeFormat(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	ps, err := account.Personas(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ps[0].ReplySignatureID = "sig-remplacement"
	if err := account.SavePersona(t.Context(), ps[0]); err != nil {
		t.Fatal(err)
	}
	_, body := get(t, h, "/ng/nouveau?type=fconv&m=4&d=2", map[string]string{"HX-Request": "true"})
	if strings.Count(body, `name="message" value="4`) != 2 || strings.Contains(body, "a écrit") || strings.Contains(body, "Mail transféré") {
		t.Errorf("texte brut : messages %d", strings.Count(body, `name="message"`))
	}
	text := body[strings.Index(body, `id="r-brut"`):]
	text = text[:strings.Index(text, "</textarea>")]
	if !strings.Contains(text, "-- \nService de remplacement") || strings.Contains(body, `<div class="signature"><p>Service de remplacement`) {
		t.Errorf("texte brut : %q", text)
	}
}

// The signature is the one for replies, as for any forward.
func TestForwardConversationSignature(t *testing.T) {
	account, h := serverAccount(t)
	ps, err := account.Personas(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	p := ps[0]
	p.ReplySignatureID = "sig-remplacement"
	if err := account.SavePersona(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	_, body := get(t, h, "/ng/nouveau?type=fconv&m=4&d=2", map[string]string{"HX-Request": "true"})
	editor := body[strings.Index(body, `name="corps"`):]
	if !strings.Contains(editor, `<div class="signature"><p>Service de remplacement<br>Tours</p></div>`) {
		t.Error("signature des réponses absente")
	}
}
