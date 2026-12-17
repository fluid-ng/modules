// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// The preview renders what is posted, as the file page renders a file: only its content, to go
// inside the pane.
func TestMarkdownPreviewRendersTheTypedText(t *testing.T) {
	_, h := serverAccount(t)
	res, body := sendForm(t, h, "/ng/fichiers/apercu", url.Values{"texte": {"# Titre\r\n\r\n**gras** et ~~barré~~\r\n\r\n| a | b |\r\n|--|--|\r\n| 1 | 2 |\r\n\r\n- [x] fait\r\n"}})
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	for _, expected := range []string{"<h1>Titre</h1>", "<strong>gras</strong>", "<del>barré</del>", "<td>1</td>", `<input checked="" disabled="" type="checkbox"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q absent:\n%s", expected, body)
		}
	}
	if strings.Contains(body, "<html") || strings.Contains(body, `id="apercu-md"`) || strings.Contains(body, "\r") {
		t.Errorf("the pane's content only:\n%s", body)
	}
	if _, body := sendForm(t, h, "/ng/fichiers/apercu", url.Values{"texte": {" \n\n"}}); !strings.Contains(body, "Le texte est vide") {
		t.Errorf("an empty text says so: %s", body)
	}
	if _, body := sendForm(t, h, "/ng/fichiers/apercu", url.Values{"texte": {"caf\xe9"}}); !strings.Contains(body, "<p>caf\uFFFD</p>") {
		t.Errorf("a text that is not UTF-8 is rendered with what it holds: %s", body)
	}
}

// The preview is the file page's renderer: no raw HTML, no image fetched, links to the web or to
// mail only.
func TestMarkdownPreviewIsSafe(t *testing.T) {
	_, h := serverAccount(t)
	src := "<script>alert(1)</script>\n\n<img src=https://traceur.example/p.png onerror=alert(1)>\n\n" +
		"<p style=\"color:red\" class=\"x\" id=\"y\">z</p>\n\n<form action=https://ailleurs.example><input name=a></form>\n\n" +
		"![logo](https://traceur.example/q.png) [piège](javascript:alert(1)) [donnée](data:text/html,x) [relatif](autre.md)\n"
	_, body := sendForm(t, h, "/ng/fichiers/apercu", url.Values{"texte": {src}})
	for _, forbidden := range []string{"<script", "<img", "onerror", "style=", "class=", "id=", "<form", "<input", "javascript:", "data:text", `href="autre.md"`} {
		if strings.Contains(body, forbidden) {
			t.Errorf("%q must not get through:\n%s", forbidden, body)
		}
	}
	if !strings.Contains(body, `<a href="https://traceur.example/q.png" rel="noreferrer noopener" target="_blank">logo</a>`) {
		t.Errorf("an image becomes a link to it:\n%s", body)
	}
}

func TestMarkdownPreviewBounds(t *testing.T) {
	_, h := serverAccount(t)
	_, body := sendForm(t, h, "/ng/fichiers/apercu", url.Values{"texte": {strings.Repeat("é", maxTextPreview)}}) // twice the bound, in bytes
	if shown := between(body, "<p>", "</p>"); !strings.Contains(body, "Seuls les 256 premiers Ko") || shown != strings.Repeat("é", maxTextPreview/2) {
		t.Errorf("a long text shows its beginning only, whole characters: %d bytes", len(shown))
	}
	if _, body := sendForm(t, h, "/ng/fichiers/apercu", url.Values{"texte": {"# court"}}); strings.Contains(body, "Seuls les") {
		t.Error("a short text is shown whole")
	}
	res, _ := sendForm(t, h, "/ng/fichiers/apercu", url.Values{"texte": {strings.Repeat("x", 6*maxTextEdit+formSmall)}})
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("past the editor's bound: %d", res.StatusCode)
	}
}

func TestMarkdownPreviewRefusals(t *testing.T) {
	_, h := serverAccount(t)
	post := func(headers map[string]string, csrfCookie bool) int {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/ng/fichiers/apercu", strings.NewReader("texte=x"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		if csrfCookie {
			r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if code := post(nil, true); code != http.StatusForbidden {
		t.Errorf("without the token: %d", code)
	}
	if code := post(map[string]string{"X-CSRF-Token": tokenTest, "Sec-Fetch-Site": "cross-site"}, true); code != http.StatusForbidden {
		t.Errorf("from another site: %d", code)
	}
	if code := post(map[string]string{"X-CSRF-Token": tokenTest}, true); code != http.StatusOK {
		t.Errorf("the same request, from the page: %d", code)
	}
	if res, _ := get(t, h, "/ng/fichiers/apercu", nil); res.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d", res.StatusCode)
	}

	hs, _ := serverSession(t)
	res, _ := submit(t, hs, http.MethodPost, "/ng/fichiers/apercu", map[string]string{cookieCSRF: tokenCSRFTest},
		url.Values{"texte": {"# secret"}}, map[string]string{"X-CSRF-Token": tokenCSRFTest, "HX-Request": "true"})
	if res.StatusCode != http.StatusUnauthorized || res.Header.Get("HX-Redirect") != "/ng/connexion" {
		t.Errorf("without a session: %d, HX-Redirect %q", res.StatusCode, res.Header.Get("HX-Redirect"))
	}
}

// A Markdown file opens in the editor with its preview, already rendered, beside the text; saved or
// in conflict, the preview is of the text kept. A plain-text file keeps the editor alone.
func TestMarkdownEditorShowsItsPreview(t *testing.T) {
	_, h := serverAccount(t)
	pane := map[string]string{"HX-Request": "true", "HX-Target": "lecture"}
	editor := createdAt(t, h, "markdown", "Plan.md")
	_, body := get(t, h, editor, pane)
	for _, expected := range []string{`class="editeur-texte editeur-md"`, `data-vue="texte"`, `hx-post="/ng/fichiers/apercu"`,
		`hx-trigger="input changed delay:300ms"`, `hx-target="#apercu-md"`, `hx-params="texte"`, `hx-sync="this:replace"`,
		`id="apercu-md" role="region" aria-label="Aperçu"><h1>Plan</h1>`, `data-vue-md="texte" aria-pressed="true"`, `data-vue-md="apercu" aria-pressed="false"`,
		"\n# Plan\n</textarea>"} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q absent from the editor:\n%s", expected, body)
		}
	}

	res, body := sendForm(t, h, editor, url.Values{"texte": {"# Plan\r\n\r\n*deux*\r\n"}, "ver": {"1"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `name="ver" value="2"`) || !strings.Contains(body, `aria-label="Aperçu"><h1>Plan</h1>`) || !strings.Contains(body, "<em>deux</em>") {
		t.Errorf("saved, the preview is of the saved text: %d\n%s", res.StatusCode, body)
	}
	_, body = sendForm(t, h, editor, url.Values{"texte": {"# Tardif\r\n"}, "ver": {"1"}})
	if !strings.Contains(body, "version 2 entre-temps") || !strings.Contains(body, `aria-label="Aperçu"><h1>Tardif</h1>`) {
		t.Errorf("in conflict, the preview is of the typed text:\n%s", body)
	}

	_, body = get(t, h, createdAt(t, h, "texte", "Liste.txt"), pane)
	if !strings.Contains(body, `<textarea class="editeur-texte-zone" name="texte"`) {
		t.Fatalf("the text editor:\n%s", body)
	}
	for _, absent := range []string{`id="apercu-md"`, "editeur-md", "data-vue", "/fichiers/apercu", "hx-trigger"} {
		if strings.Contains(body, absent) {
			t.Errorf("%q in a plain-text editor", absent)
		}
	}
}
