// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// After a delay, the opened conversation stays unread, and the pane says how long the browser
// waits; never, it stays unread with nothing to count. A read conversation has no count.
func TestMarkReadDelayed(t *testing.T) {
	reading := map[string]string{"HX-Request": "true", "HX-Target": "lecture"}
	for _, c := range []struct {
		delay int
		attr  string
	}{{5, `data-lire-apres="5"`}, {mail.MarkReadNever, ""}} {
		account, h := serverAccount(t)
		if err := account.WriteMarkReadDelay(t.Context(), c.delay); err != nil {
			t.Fatal(err)
		}
		_, body := get(t, h, "/ng/d/2/m/1", reading)
		if f, _ := account.Thread(t.Context(), "1", "2"); !f.Unread {
			t.Errorf("%d : la conversation est lue à l'ouverture", c.delay)
		}
		if c.attr != "" && !strings.Contains(body, c.attr) || c.attr == "" && strings.Contains(body, "data-lire-apres") {
			t.Errorf("%d : décompte mal annoncé", c.delay)
		}
		if !strings.Contains(body, `data-touche="u" data-nonlu="1"`) || strings.Contains(body, `id="lignes"`) {
			t.Errorf("%d : le bouton U ne dit pas non lu, ou la liste est renvoyée", c.delay)
		}
		// The U button, or the browser at the end of the delay, marks it.
		res, _ := submit(t, h, http.MethodPost, "/ng/d/2/m/1/action", map[string]string{cookieCSRF: tokenTest},
			url.Values{"csrf": {tokenTest}, "op": {"read"}}, map[string]string{"HX-Request": "true"})
		if f, _ := account.Thread(t.Context(), "1", "2"); res.StatusCode != http.StatusOK || f.Unread {
			t.Errorf("%d : marquer lu : %d", c.delay, res.StatusCode)
		}
		if _, body = get(t, h, "/ng/d/2/m/1", reading); strings.Contains(body, "data-lire-apres") {
			t.Errorf("%d : une conversation lue a un décompte", c.delay)
		}
	}
}

// The Lecture card writes the preference: at once, a delay, never; a delay out of bounds is refused.
func TestMarkReadSetting(t *testing.T) {
	account, h := serverAccount(t)
	if _, body := get(t, h, "/ng/reglages/general", nil); !strings.Contains(body, `name="lu" value="0" checked`) ||
		!strings.Contains(body, `name="secondes" min="1" max="3600" value="5"`) {
		t.Error("carte Lecture : dès l'ouverture par défaut")
	}
	send := func(form url.Values) *http.Response {
		res, _ := sendForm(t, h, "/ng/reglages/lecture", form)
		return res
	}
	for _, c := range []struct {
		form url.Values
		want int
	}{
		{url.Values{"lu": {"delai"}, "secondes": {"8"}}, 8},
		{url.Values{"lu": {"-1"}, "secondes": {"8"}}, mail.MarkReadNever},
		{url.Values{"lu": {"0"}}, 0},
	} {
		res := send(c.form)
		if res.StatusCode != http.StatusSeeOther || !strings.HasSuffix(res.Header.Get("Location"), "/reglages/general?ok=lecture") {
			t.Fatalf("%v : %d %s", c.form, res.StatusCode, res.Header.Get("Location"))
		}
		if n, _ := account.MarkReadDelay(t.Context()); n != c.want {
			t.Errorf("%v : %d", c.form, n)
		}
	}
	send(url.Values{"lu": {"delai"}, "secondes": {"8"}})
	if _, body := get(t, h, "/ng/reglages/general?ok=lecture", nil); !strings.Contains(body, `name="lu" value="delai" checked`) ||
		!strings.Contains(body, `value="8"`) || !strings.Contains(body, "Lecture enregistrée.") {
		t.Error("délai mal affiché")
	}
	for _, bad := range []url.Values{{"lu": {"delai"}, "secondes": {"0"}}, {"lu": {"delai"}, "secondes": {"3601"}},
		{"lu": {"delai"}, "secondes": {"cinq"}}, {"lu": {"bientot"}}} {
		if res := send(bad); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%v : %d", bad, res.StatusCode)
		}
		if n, _ := account.MarkReadDelay(t.Context()); n != 8 {
			t.Errorf("%v a changé le délai : %d", bad, n)
		}
	}
}
