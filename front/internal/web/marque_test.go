// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
)

// The login page, which no session guards, carries the brand: the logo drawn inline, the name read
// « Fluid-NG », and the favicon, served without a session by the same route as the static files.
func TestBrandOnLoginPage(t *testing.T) {
	s, err := New(&withSession{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	res, body := submit(t, s.Handler(), http.MethodGet, "/ng/connexion", nil, nil, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("connexion : %d", res.StatusCode)
	}
	for _, want := range []string{`class="vague-a"`, `aria-label="Fluid-NG"`, `<link rel="icon" type="image/svg+xml" href="/ng/static/logo.svg">`} {
		if !strings.Contains(body, want) {
			t.Errorf("connexion sans %s", want)
		}
	}
	res, icon := submit(t, s.Handler(), http.MethodGet, "/ng/static/logo.svg", nil, nil, nil)
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "image/svg+xml" || !strings.Contains(icon, `class="vague-a"`) {
		t.Errorf("favicon : %d %q", res.StatusCode, res.Header.Get("Content-Type"))
	}
	if res.Header.Get("Content-Security-Policy") != "default-src 'none'; style-src 'unsafe-inline'" {
		t.Error("favicon sans sa politique propre, qui permet son style")
	}
}
