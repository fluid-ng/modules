// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"strings"
	"testing"
)

// The console carries the brand as favicon on the sign-in page, which no session guards, and on a page behind it, with the logo
// drawn inline and the name read « Fluid-NG »; the favicon is served by the route of the static files.
func TestBrand(t *testing.T) {
	h := newHarness(t)
	for _, page := range []string{"/ngadmin/connexion"} {
		res, body := h.get(page)
		if res.StatusCode != 200 {
			t.Fatalf("%s : %d", page, res.StatusCode)
		}
		if want := `<link rel="icon" type="image/svg+xml" href="/ngadmin/static/logo.svg">`; !strings.Contains(body, want) {
			t.Errorf("%s sans %s", page, want)
		}
	}
	// The favicon is asked before any session: the browser asks for it on the sign-in page.
	res, icon := h.get("/ngadmin/static/logo.svg")
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/svg+xml" || !strings.Contains(icon, `class="vague-a"`) {
		t.Errorf("favicon : %d %q", res.StatusCode, res.Header.Get("Content-Type"))
	}
	if res.Header.Get("Content-Security-Policy") != "default-src 'none'; style-src 'unsafe-inline'" {
		t.Error("favicon sans sa politique propre")
	}
	h.signIn("admin@exemple.test")
	_, body := h.get("/ngadmin/modules")
	for _, want := range []string{`aria-label="Fluid-NG"`, `class="administration">Administration<`} {
		if !strings.Contains(body, want) {
			t.Errorf("page connectée sans %s", want)
		}
	}
}
