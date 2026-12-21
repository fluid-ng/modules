// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// refusingStore fails the draft and the sending with what it is given: a server that answered a
// page, or a session that ended.
type refusingStore struct {
	*demo.Store
	err error
}

func (s refusingStore) Save(context.Context, *mail.Compose) (string, error) { return "", s.err }
func (s refusingStore) Send(context.Context, *mail.Compose) error           { return s.err }

func refusing(t *testing.T, err error) http.Handler {
	t.Helper()
	srv, e := New(refusingStore{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), err: err}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if e != nil {
		t.Fatal(e)
	}
	return srv.Handler()
}

// The composer asks with its own fetch (X-Front, no htmx header): what it reads on a refusal is
// the reason in a few words, never the error page.
func TestScriptedRefusalIsTheReasonAlone(t *testing.T) {
	h := refusing(t, fmt.Errorf("zimbra : réponse illisible à SendMsgRequest (HTTP 500) : <html>"))
	for _, c := range []struct {
		target string
		form   url.Values
	}{
		{"/ng/redaction/envoyer", url.Values{"a": {"compta@exemple.fr"}, "objet": {"Vu"}, "texte": {"Vu."}, "format": {"texte"}}},
		{"/ng/redaction/brouillon", url.Values{"a": {"compta@exemple.fr"}, "objet": {"Vu"}, "texte": {"Vu."}, "format": {"texte"}}},
		{"/ng/redaction/rapide", url.Values{"m": {"33"}, "type": {"r"}, "texte": {"Merci."}}},
	} {
		res, body := sendForm(t, h, c.target, c.form)
		if res.StatusCode != http.StatusInternalServerError || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/plain") ||
			strings.TrimSpace(body) != "Le serveur de messagerie n’a pas pu répondre" {
			t.Errorf("%s : %d %q %q", c.target, res.StatusCode, res.Header.Get("Content-Type"), body)
		}
	}
	// Without a script (an ordinary form), the page still comes.
	res, body := sendPlain(t, h, "/ng/redaction/envoyer", url.Values{"a": {"compta@exemple.fr"}, "objet": {"Vu"}, "texte": {"Vu."}, "format": {"texte"}})
	if res.StatusCode != http.StatusInternalServerError || !strings.Contains(body, "<html") {
		t.Errorf("sans script : %d, une page attendue", res.StatusCode)
	}
}

// A session that ended: the composer is told so (401), never sent to the login page, whose
// answer it would take for the sending's.
func TestScriptedSessionEndedIsRefused(t *testing.T) {
	h := refusing(t, mail.ErrSession)
	res, body := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"compta@exemple.fr"}, "objet": {"Vu"}, "texte": {"Vu."}, "format": {"texte"}})
	if res.StatusCode != http.StatusUnauthorized || res.Header.Get("Location") != "" || !strings.Contains(body, "session expirée") {
		t.Errorf("session échue : %d, Location %q, %q", res.StatusCode, res.Header.Get("Location"), body)
	}
}

// sendPlain posts a form as a browser without script does: no X-Front, no htmx header.
func sendPlain(t *testing.T, h http.Handler, target string, form url.Values) (*http.Response, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-CSRF-Token", tokenTest)
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body, _ := io.ReadAll(w.Result().Body)
	return w.Result(), string(body)
}

// A quick reply to a message that is gone says so in the words of a message, not those of a page.
func TestQuickReplyToVanishedMessage(t *testing.T) {
	h := refusing(t, mail.ErrExistsAlready)
	res, body := sendForm(t, h, "/ng/redaction/rapide", url.Values{"m": {"999999"}, "type": {"r"}, "texte": {"Merci."}})
	if res.StatusCode != http.StatusNotFound || strings.TrimSpace(body) != "Ce message n’existe plus." {
		t.Errorf("%d %q", res.StatusCode, body)
	}
}

// A message the server refuses, with a reason of the front's own words, is said as it is (422, in the reader's language) and
// names the draft that keeps its text: the composer takes it as its own, and the page without script says the sentence.
func TestARefusedMessageSaysWhyAndNamesItsDraft(t *testing.T) {
	h := refusing(t, &mail.SendRefused{Err: i18n.New("The account has reached its limit of recipients for the day."), Draft: "d9", Said: true})
	form := url.Values{"a": {"compta@exemple.fr"}, "objet": {"Vu"}, "texte": {"Vu."}, "format": {"texte"}}
	res, body := sendForm(t, h, "/ng/redaction/envoyer", form)
	if res.StatusCode != http.StatusUnprocessableEntity || res.Header.Get("X-Draft") != "d9" ||
		strings.TrimSpace(body) != "Le compte a atteint sa limite de destinataires pour la journée." {
		t.Errorf("scripted: %d %q %q", res.StatusCode, res.Header.Get("X-Draft"), body)
	}
	res, body = sendPlain(t, h, "/ng/redaction/envoyer", form)
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "limite de destinataires pour la journée") {
		t.Errorf("without script: %d, the sentence is expected in the page", res.StatusCode)
	}
	// What is not a sentence of the front's stays a failure of the server, and still names the draft.
	h = refusing(t, &mail.SendRefused{Err: fmt.Errorf("core: something"), Draft: "d9"})
	res, _ = sendForm(t, h, "/ng/redaction/envoyer", form)
	if res.StatusCode != http.StatusInternalServerError || res.Header.Get("X-Draft") != "d9" {
		t.Errorf("a failure: %d %q", res.StatusCode, res.Header.Get("X-Draft"))
	}
}

// A refusal in the front's own words (a file that is gone, a folder that is missing) is said as it is, in the reader's language,
// with a 422: it is what the person asked that is refused, not a failure of the server.
func TestARefusalInTheFrontsWordsIsSaid(t *testing.T) {
	h := refusing(t, mail.Say(i18n.New("A file of the message is no longer there: attach it again.")))
	form := url.Values{"a": {"compta@exemple.fr"}, "objet": {"Vu"}, "texte": {"Vu."}, "format": {"texte"}}
	for _, target := range []string{"/ng/redaction/envoyer", "/ng/redaction/brouillon"} {
		res, body := sendForm(t, h, target, form)
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "n’est plus là") {
			t.Errorf("%s: %d %q", target, res.StatusCode, body)
		}
	}
}
