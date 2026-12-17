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

// Each message of a thread has its own gestures, as in Classic: conversation 3 holds 31 and 33,
// received, and 32, sent. Its last message opens with its own reply, forward, unread and delete.
func TestGesturesOfOneMessage(t *testing.T) {
	account, h := serverAccount(t)
	_, body := get(t, h, "/ng/d/2/m/3", nil)
	for _, want := range []string{`href="/ng/nouveau?m=33&type=r"`, `href="/ng/nouveau?m=33&type=a"`, `href="/ng/nouveau?m=33&type=f"`,
		`hx-post="/ng/d/2/m/3/msg/33/action"`} {
		if !strings.Contains(body, want) {
			t.Errorf("le dernier message n'a pas %s", want)
		}
	}

	csrf := map[string]string{cookieCSRF: tokenTest}
	headers := map[string]string{"X-CSRF-Token": tokenTest, "HX-Request": "true"}
	res, body := submit(t, h, http.MethodPost, "/ng/d/2/m/3/msg/31/action", csrf, url.Values{"op": {"trash"}}, headers)
	if res.StatusCode != http.StatusOK || res.Header.Get("HX-Push-Url") != "/ng/d/2/m/3" || !strings.Contains(res.Header.Get("HX-Trigger"), `"annoncer":"Message supprim\u00e9."`) {
		t.Fatalf("corbeille du message 31 : %d %v", res.StatusCode, res.Header)
	}
	if !strings.Contains(body, `data-conv="3"`) {
		t.Error("le fil reste affiché")
	}
	f, err := account.Thread(t.Context(), "3", "2")
	if err != nil || f.FolderID != "2" || slices.ContainsFunc(f.Messages, func(m mail.Message) bool { return m.ID == "31" }) || len(f.Messages) != 2 {
		t.Fatalf("la conversation 3 garde 32 et 33 : %+v %v", f, err)
	}
	trash, err := account.List(mail.WithMessages(t.Context(), true), "3", "", 0, 50)
	if err != nil || !slices.ContainsFunc(trash, func(c mail.Conversation) bool { return c.ID == "31" }) {
		t.Errorf("le message 31 est à la corbeille : %v %v", trash, err)
	}

	// Put back unread, the message is shown again without being marked read.
	res, _ = submit(t, h, http.MethodPost, "/ng/d/2/m/3/msg/33/action", csrf, url.Values{"op": {"!read"}}, headers)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("non lu : %d", res.StatusCode)
	}
	if f, _ := account.Thread(t.Context(), "3", "2"); !f.Unread {
		t.Error("la conversation redevient non lue")
	}

	// The last message of a conversation leaves: the next conversation opens.
	res, _ = submit(t, h, http.MethodPost, "/ng/d/2/m/1/msg/1/action", csrf, url.Values{"op": {"trash"}}, headers)
	if got := res.Header.Get("HX-Push-Url"); res.StatusCode != http.StatusOK || got == "/ng/d/2/m/1" || !strings.HasPrefix(got, "/ng/d/2") {
		t.Errorf("après le dernier message : %d %q", res.StatusCode, got)
	}

	// Only these gestures, and never a delete from the trash: that one is final.
	if res, _ := submit(t, h, http.MethodPost, "/ng/d/2/m/3/msg/33/action", csrf, url.Values{"op": {"delete"}}, headers); res.StatusCode != http.StatusBadRequest {
		t.Errorf("suppression définitive par message : %d", res.StatusCode)
	}
}

// A reply to an earlier message of the thread quotes that one, not the last.
func TestReplyToOneMessage(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/nouveau?m=31&type=r", map[string]string{"HX-Request": "true"})
	if !strings.Contains(body, `name="origine" value="31"`) || !strings.Contains(body, "sarah.benali@exemple.fr") {
		t.Errorf("réponse au message 31 : %s", body)
	}
}
