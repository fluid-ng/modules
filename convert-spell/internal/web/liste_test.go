// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func cookieOf(res *http.Response, name string) (string, bool) {
	for _, c := range res.Cookies() {
		if c.Name == name {
			return c.Value, true
		}
	}
	return "", false
}

var rowIDs = regexp.MustCompile(`data-conv="([^"]+)"`)

func rows(body string) []string {
	var out []string
	for _, m := range rowIDs.FindAllStringSubmatch(body, -1) {
		out = append(out, m[1])
	}
	return out
}

// The list by message. The setting writes the account's preference, which Classic reads too, and
// keeps it for the browser. Each message is then a row of its own, opens alone, and an action
// touches it alone: conversation 3 has two received messages (31, 33) and a sent one (32).
func TestListByMessage(t *testing.T) {
	account, h := serverAccount(t)
	csrf := map[string]string{"X-CSRF-Token": tokenTest}
	res, _ := submit(t, h, http.MethodPost, "/ng/reglages/liste", map[string]string{cookieCSRF: tokenTest}, url.Values{"par": {"message"}}, csrf)
	if v, _ := cookieOf(res, cookieView); res.StatusCode != http.StatusSeeOther || v != "message" {
		t.Fatalf("réglage : %d, cookie %q", res.StatusCode, v)
	}
	if info, _ := account.Info(t.Context()); !info.ByMessage {
		t.Fatal("la préférence du compte n'est pas écrite")
	}

	byMessage := map[string]string{cookieView: "message", cookieCSRF: tokenTest}
	_, body := submit(t, h, http.MethodGet, "/ng/d/2", byMessage, nil, nil)
	inbox := rows(body)
	if !slices.Contains(inbox, "31") || !slices.Contains(inbox, "33") || slices.Contains(inbox, "3") || slices.Contains(inbox, "32") {
		t.Errorf("réception par message : %v", inbox)
	}
	_, body = submit(t, h, http.MethodGet, "/ng/d/5", byMessage, nil, nil)
	if sent := rows(body); !slices.Contains(sent, "32") {
		t.Errorf("envoyés par message : %v", sent)
	}

	reading := map[string]string{"HX-Request": "true", "HX-Target": "lecture"}
	_, body = submit(t, h, http.MethodGet, "/ng/d/2/m/31", byMessage, nil, reading)
	if strings.Count(body, `<details class="msg`) != 1 || !strings.Contains(body, "Sarah Benali") {
		t.Errorf("le message 31 s'ouvre seul : %d messages", strings.Count(body, `<details class="msg`))
	}

	headers := map[string]string{"X-CSRF-Token": tokenTest, "HX-Request": "true"}
	res, _ = submit(t, h, http.MethodPost, "/ng/d/2/m/31/action", byMessage, url.Values{"op": {"trash"}}, headers)
	if res.StatusCode >= 400 {
		t.Fatalf("corbeille : %d", res.StatusCode)
	}
	_, body = submit(t, h, http.MethodGet, "/ng/d/3", byMessage, nil, nil)
	if trash := rows(body); !slices.Contains(trash, "31") || slices.Contains(trash, "33") {
		t.Errorf("corbeille par message : %v", trash)
	}
	_, body = submit(t, h, http.MethodGet, "/ng/d/2", byMessage, nil, nil)
	if inbox := rows(body); slices.Contains(inbox, "31") || !slices.Contains(inbox, "33") {
		t.Errorf("réception après la corbeille : %v", inbox)
	}

	// By conversation, conversation 3 stays in the inbox, without the message put in the trash.
	f, err := account.Thread(t.Context(), "3", "2")
	if err != nil || f.FolderID != "2" || slices.ContainsFunc(f.Messages, func(m mail.Message) bool { return m.ID == "31" }) {
		t.Errorf("la conversation 3 : %v %v", f, err)
	}
}

// Without the cookie, the view is read once from the account, and kept.
func TestViewReadFromAccount(t *testing.T) {
	account, h := serverAccount(t)
	if err := account.WriteByMessage(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	res, body := get(t, h, "/ng/d/2", nil)
	if v, _ := cookieOf(res, cookieView); v != "message" {
		t.Errorf("cookie : %q", v)
	}
	if inbox := rows(body); !slices.Contains(inbox, "31") {
		t.Errorf("dès la première page, la liste est par message : %v", inbox)
	}
	// Then the cookie decides: another request reads no preference.
	res, _ = submit(t, h, http.MethodGet, "/ng/d/2", map[string]string{cookieView: "conversation"}, nil, nil)
	if _, set := cookieOf(res, cookieView); set {
		t.Error("le cookie présent est relu à chaque page")
	}
}

// From the palette, the setting answers by sending back to the folder, without a selection: an
// identifier does not name the same thing in the other view.
func TestPaletteSwitchesView(t *testing.T) {
	_, h := serverAccount(t)
	_, body := submit(t, h, http.MethodGet, "/ng/palette?dossier=2", nil, nil, map[string]string{"HX-Request": "true"})
	if !strings.Contains(body, "Afficher un message par ligne") {
		t.Errorf("palette par conversation : %s", body)
	}
	_, body = submit(t, h, http.MethodGet, "/ng/palette?dossier=2", map[string]string{cookieView: "message"}, nil, map[string]string{"HX-Request": "true"})
	if !strings.Contains(body, "Regrouper par conversation") {
		t.Error("palette par message")
	}
	res, _ := submit(t, h, http.MethodPost, "/ng/reglages/liste", map[string]string{cookieCSRF: tokenTest},
		url.Values{"par": {"message"}, "dossier": {"257"}}, map[string]string{"X-CSRF-Token": tokenTest, "HX-Request": "true"})
	if got := res.Header.Get("HX-Redirect"); got != "/ng/d/257" {
		t.Errorf("retour au dossier : %q", got)
	}
}
