// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// repliesKept is an account that keeps how each answer went.
type repliesKept struct {
	*demo.Store
	replies []mail.InviteReply
}

func (s *repliesKept) RespondInvitation(ctx context.Context, id, occurrence, verb string, r mail.InviteReply) error {
	s.replies = append(s.replies, r)
	return s.Store.RespondInvitation(ctx, id, occurrence, verb, r)
}

// An answer with a note to the organizer, or without telling them, from the calendar's record and
// from the invitation in the mail: both offer it, and both pass it on.
func TestReplyWithNote(t *testing.T) {
	account := &repliesKept{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}
	s, err := New(account, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	for _, page := range []string{"/ng/d/2/m/8", "/ng/agenda/e/8"} {
		_, body := get(t, h, page, map[string]string{"HX-Request": "true"})
		if !strings.Contains(body, `<summary>Ajouter un mot, ou ne pas prévenir</summary>`) || !strings.Contains(body, `name="mot"`) || !strings.Contains(body, `name="silence" value="1"`) {
			t.Errorf("%s : pas de mot ni de réponse silencieuse", page)
		}
	}
	_, mailPage := get(t, h, "/ng/d/2/m/8", nil)
	if !strings.Contains(mailPage, `hx-include="closest .invitation"`) {
		t.Error("les boutons de l'invitation n'emportent pas le mot")
	}
	long := strings.Repeat("é", maxReplyNote+10)
	for _, c := range []struct {
		path string
		form url.Values
		want mail.InviteReply
	}{
		{"/ng/d/2/m/8/msg/8/invitation", url.Values{"verbe": {"ACCEPT"}, "mot": {"  Je viendrai,\r\navec le dossier.  "}}, mail.InviteReply{Note: "Je viendrai,\navec le dossier."}},
		{"/ng/agenda/e/8/reponse", url.Values{"verbe": {"DECLINE"}, "silence": {"1"}, "mot": {"rien"}}, mail.InviteReply{Silent: true, Note: "rien"}},
		{"/ng/agenda/e/8/reponse", url.Values{"verbe": {"TENTATIVE"}, "mot": {long}}, mail.InviteReply{Note: long[:2*maxReplyNote]}},
		{"/ng/agenda/e/8/reponse", url.Values{"verbe": {"ACCEPT"}}, mail.InviteReply{}},
	} {
		before := len(account.replies)
		if res, body := sendScript(t, h, c.path, "/ng/agenda", c.form); res.StatusCode >= 400 {
			t.Fatalf("%s : %d %.300s", c.path, res.StatusCode, body)
		}
		if len(account.replies) != before+1 || account.replies[before] != c.want {
			t.Errorf("%s %v : %+v", c.path, c.form.Get("verbe"), account.replies[before:])
		}
	}
}
