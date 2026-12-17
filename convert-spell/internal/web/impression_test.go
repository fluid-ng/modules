// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"strings"
	"testing"
)

// A conversation prints whole, each message with its headers, the collapsed ones too: conversation
// 3 holds three messages in plain text, of which the reading pane opens only the last.
func TestPrintConversation(t *testing.T) {
	_, h := serverAccount(t)
	res, body := get(t, h, "/ng/d/2/m/3/imprimer", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("impression : %d", res.StatusCode)
	}
	if n := strings.Count(body, `<article class="imp-msg">`); n != 3 {
		t.Errorf("%d messages imprimés, attendu 3", n)
	}
	for _, want := range []string{"<h1>Formation sécurité au travail</h1>", `<th scope="row">De</th><td>Sarah Benali &lt;sarah.benali@exemple.fr&gt;</td>`,
		`<th scope="row">Date</th>`, "Il faut caler la formation sécurité", "je réserve la salle du premier étage", `data-auto="1"`,
		`<script src="/ng/static/imprimer.js" defer></script>`} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	if strings.Contains(body, "<iframe") {
		t.Error("un message en texte brut s'imprime sans cadre")
	}
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe-inline") {
		t.Errorf("CSP : %s", csp)
	}
	if _, body = get(t, h, "/ng/d/2/m/3/imprimer?auto=0", nil); strings.Contains(body, `data-auto`) {
		t.Error("?auto=0 n'imprime pas d'office")
	}
}

// One message prints alone. An HTML body stays in its sandboxed frame, the one of the reading pane:
// its CSP, its sanitizing, its images.
func TestPrintOneMessage(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/d/2/m/7/msg/7/imprimer", nil)
	if n := strings.Count(body, `<article class="imp-msg">`); n != 1 {
		t.Errorf("%d messages", n)
	}
	if !strings.Contains(body, `<iframe class="imp-corps" src="/ng/d/2/m/7/msg/7/corps" sandbox="allow-same-origin"`) || strings.Contains(body, "<script>alert") {
		t.Errorf("corps HTML : %s", body)
	}
	if res, _ := get(t, h, "/ng/d/2/m/3/msg/999/imprimer", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("message absent du fil : %d", res.StatusCode)
	}
	_, body = get(t, h, "/ng/d/2/m/3", nil)
	if !strings.Contains(body, `href="/ng/d/2/m/3/imprimer"`) || !strings.Contains(body, `href="/ng/d/2/m/3/msg/33/imprimer"`) {
		t.Error("la lecture propose d'imprimer le fil et chaque message")
	}
}
