// SPDX-License-Identifier: AGPL-3.0-or-later

package marque

import (
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Both files must be plain SVG drawings: the pages draw them inline, under a policy that refuses
// scripts and inline styles, and the interface loads nothing for them.
func TestFilesArePlainDrawings(t *testing.T) {
	for name, b := range map[string][]byte{"logo.svg": logo, "nom.svg": nom} {
		s := string(b)
		for _, bad := range []string{"<script", "<style", "style=", "<image", "<use", "<text", "font-family", "href", "url(", "on"} {
			if bad == "on" { // an event attribute: onload=, onclick=…
				if strings.Contains(s, " on") {
					t.Errorf("%s : un attribut d'événement", name)
				}
				continue
			}
			if strings.Contains(s, bad) {
				t.Errorf("%s contient %q", name, bad)
			}
		}
		dec := xml.NewDecoder(strings.NewReader(s))
		root := ""
		for {
			tok, err := dec.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("%s n'est pas du XML : %v", name, err)
			}
			if se, ok := tok.(xml.StartElement); ok && root == "" {
				root = se.Name.Local
			}
		}
		if root != "svg" {
			t.Errorf("%s : racine %q", name, root)
		}
		if !strings.Contains(s, `aria-hidden="true"`) {
			t.Errorf("%s : le dessin doit se cacher aux lecteurs d'écran", name)
		}
	}
}

// The logo has the classes the stylesheets color; the name is read « Fluid-NG ».
func TestHTML(t *testing.T) {
	h := string(HTML())
	for _, want := range []string{`class="logo"`, `class="cadre"`, `class="vague-a"`, `class="vague-b"`, `class="nom"`, `aria-label="Fluid-NG"`} {
		if !strings.Contains(h, want) {
			t.Errorf("HTML sans %s", want)
		}
	}
	if strings.Count(h, "<svg") != 2 {
		t.Errorf("deux dessins attendus : %s", h)
	}
}

// The favicon is the logo, and only the logo: swapping logo.svg swaps it.
func TestFaviconIsTheLogo(t *testing.T) {
	rec := httptest.NewRecorder()
	ServeFavicon(rec, httptest.NewRequest(http.MethodGet, "/static/logo.svg", nil))
	got := rec.Body.String()
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/svg+xml" {
		t.Fatalf("réponse %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("nosniff manque")
	}
	if rec.Header().Get("Content-Security-Policy") != "default-src 'none'; style-src 'unsafe-inline'" {
		t.Errorf("politique : %q", rec.Header().Get("Content-Security-Policy"))
	}
	if strings.Replace(got, faviconDark, "", 1) != string(logo) {
		t.Errorf("le favicon n'est pas le logo plus ses couleurs sombres : %s", got)
	}
	if !strings.Contains(got, "prefers-color-scheme: dark") {
		t.Error("le favicon n'a pas ses couleurs sombres")
	}
}

// The style goes after the opening tag of the logo, whatever it draws first: a replacement logo that does not
// start with a <rect> still has its dark colors as favicon.
func TestWithStyleAfterOpeningTag(t *testing.T) {
	got := string(withStyle([]byte(`<svg viewBox="0 0 1 1"><path class="cadre"/></svg>`), "<style>x</style>"))
	if got != `<svg viewBox="0 0 1 1"><style>x</style><path class="cadre"/></svg>` {
		t.Error(got)
	}
	if got := string(withStyle([]byte("pas de dessin"), "<style>x</style>")); got != "pas de dessin" {
		t.Error(got)
	}
}
