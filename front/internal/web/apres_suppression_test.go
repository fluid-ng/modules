// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func TestAfterLeaving(t *testing.T) {
	l := []mail.Conversation{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	for _, c := range []struct {
		id, rule string
		up       bool
		want     string
	}{
		{"b", mail.SelectNext, true, "c"}, {"b", mail.SelectPrevious, false, "a"}, {"b", mail.SelectAdaptive, true, "a"},
		{"b", mail.SelectAdaptive, false, "c"}, {"a", mail.SelectPrevious, false, "b"}, {"c", mail.SelectNext, false, "b"},
		{"z", mail.SelectPrevious, true, "a"}, {"a", "", true, "b"},
	} {
		if got := afterLeaving(l, c.id, c.rule, c.up); got != c.want {
			t.Errorf("%s, %s, haut %v : %q, attendu %q", c.id, c.rule, c.up, got, c.want)
		}
	}
}

// Archived from the inbox, conversation 3 leaves 2 above it and 7 below: what opens follows the
// account's choice, kept in its cookie, and for « adaptive » the way the reading went.
func TestAfterDeleteOpens(t *testing.T) {
	_, h := serverAccount(t)
	for _, c := range []struct{ rule, way, want string }{
		{"", "", "7"}, {"next", "haut", "7"}, {"previous", "", "2"}, {"adaptive", "haut", "2"}, {"adaptive", "bas", "7"}, {"adaptive", "", "7"},
	} {
		_, h = serverAccount(t)
		cookies := map[string]string{cookieCSRF: tokenTest}
		if c.rule != "" {
			cookies[cookieAfter] = c.rule
		}
		form := url.Values{"op": {"archive"}, "csrf": {tokenTest}}
		if c.way != "" {
			form.Set("sens", c.way)
		}
		res, _ := submit(t, h, http.MethodPost, "/ng/d/2/m/3/action", cookies, form, map[string]string{"HX-Request": "true"})
		if got := res.Header.Get("HX-Push-Url"); got != "/ng/d/2/m/"+c.want {
			t.Errorf("%s, %s : %q, attendu %s", c.rule, c.way, got, c.want)
		}
	}
}

// Réglages › Général › Après une suppression: written for Classic too, and kept in the cookie;
// an unknown choice is refused.
func TestAfterDeleteSetting(t *testing.T) {
	account, h := serverAccount(t)
	if _, page := get(t, h, "/ng/reglages/general", nil); !strings.Contains(page, `name="apres" value="next" checked`) {
		t.Fatal("carte absente, ou sans le choix par défaut")
	}
	res, _ := settingsPost(t, h, "apres", url.Values{"apres": {"previous"}})
	info, _ := account.Info(t.Context())
	if c, _ := cookieOf(res, cookieAfter); res.StatusCode != http.StatusSeeOther || c != "previous" || info.AfterDelete != mail.SelectPrevious ||
		!strings.HasSuffix(res.Header.Get("Location"), "/reglages/general?ok=apres") {
		t.Errorf("enregistrement : %d, cookie %q, %q", res.StatusCode, c, info.AfterDelete)
	}
	if _, page := get(t, h, "/ng/reglages/general", nil); !strings.Contains(page, `name="apres" value="previous" checked`) {
		t.Error("relu sans le choix enregistré")
	}
	if res, _ = settingsPost(t, h, "apres", url.Values{"apres": {"rien"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("choix inconnu : %d", res.StatusCode)
	}
	if info, _ = account.Info(t.Context()); info.AfterDelete != mail.SelectPrevious {
		t.Errorf("un refus a écrit : %q", info.AfterDelete)
	}
}

// A session opened before the choice was kept reads it once, and keeps the view it has.
func TestAfterDeleteReadOnce(t *testing.T) {
	account, h := serverAccount(t)
	if err := account.WriteAfterDelete(t.Context(), mail.SelectAdaptive); err != nil {
		t.Fatal(err)
	}
	res, _ := submit(t, h, http.MethodGet, "/ng/d/2", map[string]string{cookieView: "message", cookieOrder: "recent"}, nil, nil)
	after, _ := cookieOf(res, cookieAfter)
	if _, set := cookieOf(res, cookieView); set || after != mail.SelectAdaptive {
		t.Errorf("vue réécrite : %v ; après : %q", set, after)
	}
	res, _ = submit(t, h, http.MethodGet, "/ng/d/2", map[string]string{cookieView: "message", cookieAfter: "next", cookieOrder: "recent"}, nil, nil)
	_, view := cookieOf(res, cookieView)
	if _, set := cookieOf(res, cookieAfter); set || view {
		t.Error("les deux connus, rien n'est relu")
	}
}
