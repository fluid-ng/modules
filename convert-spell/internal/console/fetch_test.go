// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// getWith reads a page with the Fetch Metadata a browser would send.
func (h *harness) getWith(path string, site, mode, dest, user string) (*http.Response, string) {
	h.t.Helper()
	req, err := http.NewRequest(http.MethodGet, h.srv.URL+path, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	for k, v := range map[string]string{"Sec-Fetch-Site": site, "Sec-Fetch-Mode": mode, "Sec-Fetch-Dest": dest, "Sec-Fetch-User": user} {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	res, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	return res, string(b)
}

// A page of the console is read from the console, or opened by the administrator. What another
// site, or a page as one of its resources, asks gets nothing, and no reading goes to the journal.
func TestPageReadsFollowFetchMetadata(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	path := "/ngadmin/comptes/camille.bernard@exemple.test"
	for _, c := range []struct {
		site, mode, dest, user string
		want                   int
	}{
		{"same-site", "no-cors", "image", "", http.StatusForbidden},
		{"cross-site", "no-cors", "image", "", http.StatusForbidden},
		{"same-site", "navigate", "iframe", "", http.StatusForbidden},
		{"cross-site", "navigate", "document", "", http.StatusForbidden},
		{"same-origin", "no-cors", "image", "", http.StatusForbidden},
		{"same-origin", "no-cors", "script", "", http.StatusForbidden},
		{"cross-site", "navigate", "document", "?1", http.StatusOK},
		{"same-site", "navigate", "document", "?1", http.StatusOK},
		{"none", "navigate", "document", "?1", http.StatusOK},
		{"same-origin", "cors", "empty", "", http.StatusOK},
		{"same-origin", "navigate", "document", "", http.StatusOK},
		{"", "", "", "", http.StatusOK},
	} {
		before := strings.Count(h.auditLines(), `"action":"account.view"`)
		res, body := h.getWith(path, c.site, c.mode, c.dest, c.user)
		after := strings.Count(h.auditLines(), `"action":"account.view"`)
		if res.StatusCode != c.want {
			t.Errorf("%v : %d, attendu %d", c, res.StatusCode, c.want)
		}
		if c.want == http.StatusForbidden {
			if after != before || !strings.Contains(body, `href="`+path+`"`) {
				t.Errorf("%v : lecture au journal, ou lien absent", c)
			}
		} else if after != before+1 {
			t.Errorf("%v : la lecture doit être au journal", c)
		}
	}
}

// The grants of an object, a role and a page of a queue are readings, written in the journal; the
// queue's with its filter.
func TestReadingsJournaled(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	for _, c := range []struct{ path, line string }{
		{"/ngadmin/domaines/exemple.test/droits", `"action":"rights.view","cible":{"type":"domain","nom":"exemple.test"}`},
		{"/ngadmin/roles/support@exemple.test", `"action":"role.view","cible":{"type":"dl"`},
		{"/ngadmin/files/mail.exemple.test/deferred?champ=todomain&valeur=exemple.test",
			`"action":"queue.view","cible":{"type":"server","nom":"mail.exemple.test"},"resultat":"ok","detail":"queue deferred, from 0, filter todomain = exemple.test"`},
	} {
		if res, _ := h.get(c.path); res.StatusCode != http.StatusOK {
			t.Fatalf("%s : %d", c.path, res.StatusCode)
		}
		if !strings.Contains(h.auditLines(), c.line) {
			lines := strings.Split(strings.TrimSpace(h.auditLines()), "\n")
			t.Errorf("%s : %s absent du journal ; dernière ligne : %s", c.path, c.line, lines[len(lines)-1])
		}
	}
}

// The static files are served, never their directory's listing; every answer says its origin
// policies.
func TestStaticAndHeaders(t *testing.T) {
	h := newHarness(t)
	if res, _ := h.get("/ngadmin/static/"); res.StatusCode != http.StatusNotFound {
		t.Errorf("liste du répertoire : %d", res.StatusCode)
	}
	res, _ := h.get("/ngadmin/static/htmx.min.js")
	if res.StatusCode != http.StatusOK {
		t.Errorf("htmx : %d", res.StatusCode)
	}
	for k, v := range map[string]string{"Cross-Origin-Opener-Policy": "same-origin", "Cross-Origin-Resource-Policy": "same-origin",
		"X-Frame-Options": "DENY"} {
		if res.Header.Get(k) != v {
			t.Errorf("%s : %q", k, res.Header.Get(k))
		}
	}
}
