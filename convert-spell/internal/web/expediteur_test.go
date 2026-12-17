// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// recorder is the demo account behind a session, as with Zimbra, and notes what would reach it.
type recorder struct {
	*withSession
	sent        []*mail.Compose
	saved       []*mail.Compose
	events      []mail.Event
	identityErr error
}

func (s *recorder) Send(_ context.Context, c *mail.Compose) error {
	s.sent = append(s.sent, c)
	return nil
}

func (s *recorder) Save(_ context.Context, c *mail.Compose) (string, error) {
	s.saved = append(s.saved, c)
	return "99", nil
}

func (s *recorder) CreateEvent(_ context.Context, e mail.Event) error {
	s.events = append(s.events, e)
	return nil
}

func (s *recorder) Identity(ctx context.Context) (mail.Identity, error) {
	if s.identityErr != nil {
		return mail.Identity{}, s.identityErr
	}
	return s.withSession.Identity(ctx)
}

func serverRecorder(t *testing.T) (http.Handler, *recorder) {
	t.Helper()
	st := &recorder{withSession: &withSession{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}}
	s, err := New(st, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return s.Handler(), st
}

// forged posts as the session of camille.bernard@exemple.fr, with an account cookie rewritten in
// the browser.
func forged(t *testing.T, h http.Handler, target string, form url.Values) *http.Response {
	t.Helper()
	cookies := map[string]string{cookieSession: sealedSession("jeton-camille.bernard@exemple.fr"), cookieAccount: "pdg@exemple.fr", cookieCSRF: tokenCSRFTest}
	res, _ := submit(t, h, http.MethodPost, target, cookies, form, map[string]string{"X-CSRF-Token": tokenCSRFTest, "X-Front": "1", "HX-Request": "true"})
	return res
}

// Who sends comes from the server: a rewritten cookie names no one, and a From that the server
// does not list for the account is refused before anything reaches Zimbra.
func TestForgedCookieChoosesNoSender(t *testing.T) {
	const me = "camille.bernard@exemple.fr"
	message := func(from string) url.Values {
		return url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Essai"}, "corps": {"<p>Bonjour</p>"}, "de": {from}}
	}
	for name, c := range map[string]struct {
		from               string
		sent               bool
		wantFrom, wantName string
		delegate           bool
	}{
		"no choice":                   {from: "", sent: true},
		"the account":                 {from: me + "|Camille|", sent: true},
		"an alias":                    {from: "accueil@exemple.fr|Accueil|", sent: true, wantFrom: "accueil@exemple.fr"},
		"a persona":                   {from: "pdg@exemple.fr|PDG||persona-remplacement", sent: true, wantFrom: "remplacement@exemple.fr", wantName: "Service de remplacement"},
		"a delegation":                {from: "direction@exemple.fr|Le PDG|d|", sent: true, wantFrom: "direction@exemple.fr", wantName: "Direction", delegate: true},
		"the cookie's address":        {from: "pdg@exemple.fr|PDG|"},
		"on behalf of the cookie":     {from: "pdg@exemple.fr|PDG|d|"},
		"an unknown persona":          {from: "pdg@exemple.fr|PDG||p-inconnu"},
		"a delegation sent as itself": {from: "direction@exemple.fr|Direction||"},
	} {
		t.Run(name, func(t *testing.T) {
			h, st := serverRecorder(t)
			res := forged(t, h, "/ng/redaction/envoyer", message(c.from))
			if !c.sent {
				if res.StatusCode != http.StatusUnprocessableEntity || len(st.sent) != 0 {
					t.Fatalf("code %d, %d envoi(s) : le serveur ne liste pas cette adresse", res.StatusCode, len(st.sent))
				}
				if res = forged(t, h, "/ng/redaction/brouillon", message(c.from)); res.StatusCode != http.StatusUnprocessableEntity || len(st.saved) != 0 {
					t.Errorf("brouillon : code %d, %d enregistrement(s)", res.StatusCode, len(st.saved))
				}
				return
			}
			if res.StatusCode != http.StatusNoContent || len(st.sent) != 1 {
				t.Fatalf("code %d, %d envoi(s)", res.StatusCode, len(st.sent))
			}
			red := st.sent[0]
			if red.Me != me {
				t.Errorf("émetteur réel %q, attendu celui du serveur", red.Me)
			}
			if c.wantFrom == "" {
				if red.From != nil {
					t.Errorf("le compte part sous son adresse par défaut : %+v", red.From)
				}
				return
			}
			if red.From == nil || red.From.Email != c.wantFrom || red.From.Delegate != c.delegate || (c.wantName != "" && red.From.Name != c.wantName) {
				t.Errorf("expéditeur %+v", red.From)
			}
		})
	}
}

// The organizer of an event is the account the server names, not the cookie; without the
// server's answer, nothing is written.
func TestForgedCookieOrganizesNothing(t *testing.T) {
	h, st := serverRecorder(t)
	if res := forged(t, h, "/ng/agenda/evenements", formEvent("Comité")); res.StatusCode != http.StatusNoContent || len(st.events) != 1 {
		t.Fatalf("code %d, %d événement(s)", res.StatusCode, len(st.events))
	}
	if e := st.events[0]; e.OrganizerEmail != "camille.bernard@exemple.fr" {
		t.Errorf("organisateur %q", e.OrganizerEmail)
	}
	st.identityErr = errors.New("GetInfo en échec")
	if res := forged(t, h, "/ng/agenda/evenements", formEvent("Comité")); len(st.events) != 1 {
		t.Errorf("code %d : un événement sans organisateur confirmé est parti", res.StatusCode)
	}
}

// A forward keeps the body images of the message it forwards. The composer shows them from the
// front, and the send gives Zimbra their cid: and the parts to copy.
func TestForwardKeepsInlineImages(t *testing.T) {
	h, st := serverRecorder(t)
	cookies := map[string]string{cookieSession: sealedSession("jeton-camille.bernard@exemple.fr"), cookieAccount: "camille.bernard@exemple.fr", cookieCSRF: tokenCSRFTest}
	_, body := submit(t, h, http.MethodGet, "/ng/nouveau?type=f&m=7", cookies, nil, map[string]string{"HX-Request": "true"})
	shown := regexp.MustCompile(`<img[^>]* src="(/ng/enligne/7/pj/3)"`).FindStringSubmatch(body)
	if shown == nil || strings.Contains(body, "cid:") {
		t.Fatalf("le logo s'affiche depuis le front dans l'éditeur : %s", body)
	}
	field := regexp.MustCompile(`name="enligne" value="([^"]+)"`).FindStringSubmatch(body)
	if field == nil {
		t.Fatalf("pas de champ pour le logo : %s", body)
	}
	value := strings.ReplaceAll(field[1], "&amp;", "&")
	send := func(corps string, fields ...string) *mail.Compose {
		t.Helper()
		before := len(st.sent)
		form := url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Fwd: Lettre"}, "corps": {corps}, "origine": {"7"}, "rt": {"w"}, inlineField: fields}
		res, _ := submit(t, h, http.MethodPost, "/ng/redaction/envoyer", cookies, form, map[string]string{"X-CSRF-Token": tokenCSRFTest, "X-Front": "1"})
		if res.StatusCode != http.StatusNoContent || len(st.sent) != before+1 {
			t.Fatalf("code %d", res.StatusCode)
		}
		return st.sent[len(st.sent)-1]
	}
	red := send(`<p>Pour info</p><p><img src="`+shown[1]+`" alt="Logo"></p>`, value)
	if len(red.Inline) != 1 || red.Inline[0] != (mail.InlineReuse{Reuse: mail.Reuse{Msg: "7", Part: "3"}, CID: "logo@exemple"}) {
		t.Errorf("image à reprendre : %+v", red.Inline)
	}
	if !strings.Contains(red.HTML, `src="cid:logo@exemple"`) || strings.Contains(red.HTML, "/pj/") {
		t.Errorf("le corps envoyé appelle le logo par cid: : %s", red.HTML)
	}
	// Removed in the editor, the image does not leave.
	if red = send(`<p>Pour info</p>`, value); len(red.Inline) != 0 {
		t.Errorf("image retirée : %+v", red.Inline)
	}
	// A field the composer did not make: an unreadable Content-ID, or one the body does not call.
	for _, forged := range []string{`c=logo"onerror&m=7&p=3`, "c=autre@exemple&m=7&p=4", "m=7&p=3", "%zz"} {
		if red = send(`<p><img src="`+shown[1]+`"></p>`, forged); len(red.Inline) != 0 || strings.Contains(red.HTML, "onerror") {
			t.Errorf("%q : %+v %s", forged, red.Inline, red.HTML)
		}
	}
}
