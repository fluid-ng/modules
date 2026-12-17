// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func partsOf(t *testing.T, account *demo.Store, msg string) []string {
	t.Helper()
	m, err := account.Message(t.Context(), msg)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, a := range m.Attachments {
		out = append(out, a.Part)
	}
	return out
}

// Each attachment of a received message can be taken out, and all of them at once, as in Classic;
// the button asks twice, and the message opens again without them.
func TestRemoveAttachments(t *testing.T) {
	account, h := serverAccount(t)
	before := partsOf(t, account, "2")
	if len(before) < 3 {
		t.Fatalf("the demo's message 2 has %d attachments", len(before))
	}
	_, page := get(t, h, "/ng/d/2/m/2", nil)
	for _, want := range []string{`<form class="pj-retirer" hx-post="/ng/d/2/m/2/msg/2/pj/retirer" hx-target="#lecture"><input type="hidden" name="pj" value="` + before[0] + `">`,
		`data-confirme="Retirer ?"`, `data-confirme="Les retirer toutes, définitivement ?">Retirer toutes les pièces jointes</button>`} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %s", want)
		}
	}
	res, _ := sendScript(t, h, "/ng/d/2/m/2/msg/2/pj/retirer", "/ng/d/2/m/2", url.Values{"pj": {before[0]}})
	if res.StatusCode != http.StatusOK || res.Header.Get("HX-Push-Url") != "/ng/d/2/m/2" || !strings.Contains(res.Header.Get("HX-Trigger"), `Pi\u00e8ce jointe retir\u00e9e.`) {
		t.Fatalf("%d %q %q", res.StatusCode, res.Header.Get("HX-Push-Url"), res.Header.Get("HX-Trigger"))
	}
	if got := partsOf(t, account, "2"); len(got) != len(before)-1 || got[0] == before[0] {
		t.Errorf("%v → %v", before, got)
	}
	rest := partsOf(t, account, "2")
	res, _ = sendScript(t, h, "/ng/d/2/m/2/msg/2/pj/retirer", "/ng/d/2/m/2", url.Values{"pj": append(rest, rest[0])})
	if res.StatusCode != http.StatusOK || !strings.Contains(res.Header.Get("HX-Trigger"), `Pi\u00e8ces jointes retir\u00e9es.`) || len(partsOf(t, account, "2")) != 0 {
		t.Errorf("all: %d %v", res.StatusCode, partsOf(t, account, "2"))
	}
	if _, page = get(t, h, "/ng/d/2/m/2", nil); strings.Contains(page, "pj-retirer") {
		t.Error("nothing left to take out")
	}
}

// Only the message's own attachments go, never a draft's, and never without the token.
func TestRemoveAttachmentsRefused(t *testing.T) {
	account, h := serverAccount(t)
	parts := partsOf(t, account, "2")
	for name, form := range map[string]url.Values{"aucune": {}, "inconnue": {"pj": {"99"}}, "mêlée": {"pj": {parts[0], "1"}}} {
		if res, _ := sendScript(t, h, "/ng/d/2/m/2/msg/2/pj/retirer", "/ng/d/2/m/2", form); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	res, _ := submit(t, h, http.MethodPost, "/ng/d/2/m/2/msg/2/pj/retirer", nil, url.Values{"pj": {parts[0]}}, nil)
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("without the token: %d", res.StatusCode)
	}
	if len(partsOf(t, account, "2")) != len(parts) {
		t.Error("taken out anyway")
	}
}

// moved writes the message anew, as Zimbra does, and may refuse.
type moved struct {
	*demo.Store
	refused bool
	draft   bool
	asked   *[]string // the parts the server was given
}

func (m moved) Message(ctx context.Context, id string) (*mail.Message, error) {
	msg, err := m.Store.Message(ctx, id)
	if msg != nil && m.draft {
		msg.Draft = true
	}
	return msg, err
}

func (m moved) RemoveAttachments(ctx context.Context, msg string, parts []string) (string, string, error) {
	if m.refused {
		return "", "", mail.ErrRefused
	}
	if m.asked != nil {
		*m.asked = append(*m.asked, parts...)
	}
	if _, _, err := m.Store.RemoveAttachments(ctx, msg, parts); err != nil {
		return "", "", err
	}
	return "12", "1", nil // another message and conversation of the inbox stand for the new ones
}

// The message the server wrote anew is the one that opens: its conversation, or itself in a list
// by message. A refusal, or a draft, says why.
func TestRemoveAttachmentsOpensTheNewMessage(t *testing.T) {
	var asked []string
	_, h, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return moved{Store: s, asked: &asked} })
	res, _ := sendScript(t, h, "/ng/d/2/m/2/msg/2/pj/retirer", "/ng/d/2/m/2", url.Values{"pj": {"2", "2"}})
	if res.Header.Get("HX-Push-Url") != "/ng/d/2/m/1" || len(asked) != 1 {
		t.Errorf("conversation: %d %q, parts %v", res.StatusCode, res.Header.Get("HX-Push-Url"), asked)
	}
	// By message, the message itself.
	res, _ = submit(t, h, http.MethodPost, "/ng/d/2/m/2/msg/2/pj/retirer", map[string]string{cookieView: "message", cookieCSRF: tokenTest},
		url.Values{"pj": {"3"}}, map[string]string{"X-CSRF-Token": tokenTest, "HX-Request": "true"})
	if res.Header.Get("HX-Push-Url") != "/ng/d/2/m/12" {
		t.Errorf("by message: %d %q", res.StatusCode, res.Header.Get("HX-Push-Url"))
	}
	for name, st := range map[string]moved{"refusé": {refused: true}, "brouillon": {draft: true}} {
		_, h, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { st.Store = s; return st })
		res, body := sendScript(t, h, "/ng/d/2/m/2/msg/2/pj/retirer", "/ng/d/2/m/2", url.Values{"pj": {"2"}})
		want := map[string]string{"refusé": "ne vous permet pas de modifier ce message", "brouillon": "se retirent dans la rédaction"}[name]
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, want) {
			t.Errorf("%s: %d %.200s", name, res.StatusCode, body)
		}
	}
}
