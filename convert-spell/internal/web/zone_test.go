// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The editing frame allows the styles of the text and nothing else: no script, no font, no
// connection, and as images only data: and the composer's own path.
func TestZoneFramePolicy(t *testing.T) {
	_, h := serverAccount(t)
	res, body := get(t, h, "/ng/redaction/zone", nil)
	want := "default-src 'none'; style-src 'unsafe-inline'; img-src data: http://example.com/ng/enligne/; font-src 'none'; " +
		"connect-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'"
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Security-Policy") != want {
		t.Errorf("%d %q", res.StatusCode, res.Header.Get("Content-Security-Policy"))
	}
	if !strings.Contains(body, `<body class="zone" contenteditable="true"`) || strings.Contains(body, "<script") || strings.Contains(body, "<link") {
		t.Errorf("page du cadre : %s", body)
	}
	// A Host that cannot be written in a policy allows data: alone.
	r := httptest.NewRequest(http.MethodGet, "/ng/redaction/zone", nil)
	r.Host = "exemple.fr; img-src *"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if csp := w.Result().Header.Get("Content-Security-Policy"); !strings.Contains(csp, "img-src data:; ") || strings.Contains(csp, "*") {
		t.Errorf("hôte douteux : %q", csp)
	}
}

// The frame is sandboxed with allow-same-origin alone: the page drives it, nothing runs in it,
// no form leaves it, no window opens from it. The text it opens with waits in an inert template.
func TestComposerFrame(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/nouveau?type=r&m=33", map[string]string{"HX-Request": "true"})
	frame := regexp.MustCompile(`<iframe id="r-cadre"[^>]*>`).FindString(body)
	if frame != `<iframe id="r-cadre" class="r-cadre" src="/ng/redaction/zone" sandbox="allow-same-origin" title="Message" `+
		`data-police="arial, helvetica, sans-serif" data-taille="12pt" data-couleur="#000000">` {
		t.Errorf("cadre : %s", frame)
	}
	if !regexp.MustCompile(`(?s)<template id="r-initial">.*a écrit.*</template>`).MatchString(body) || strings.Contains(body, "contenteditable") {
		t.Error("le texte attend le cadre dans un template inerte")
	}
	// The body images are served from the composer's own path, the only one the frame loads.
	if res, _ := get(t, h, "/ng/enligne/7/pj/3", nil); res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "image/png" {
		t.Errorf("image du brouillon : %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
}

// A quoted message enters the frame cleaned as for reading: its url() go, whether they name the
// front itself or another site, so that nothing is fetched when the composer opens.
func TestQuotedStylesLoadNothing(t *testing.T) {
	account, h := serverAccount(t)
	err := account.Send(t.Context(), &mail.Compose{To: []mail.Address{{Email: "camille.bernard@exemple.fr"}}, Subject: "Styles",
		HTML: `<p style="color:#c00;background:url(/ng/d/2/m/3)">rouge</p><div style="background-image:url(https://pixel.exemple/x.gif)">pixel</div>` +
			`<p style="background: image-set('/ng/d/2/m/1' 1x)">ensemble</p>`})
	if err != nil {
		t.Fatal(err)
	}
	sent, _ := account.List(t.Context(), "5", "", 0, 50)
	i := slices.IndexFunc(sent, func(c mail.Conversation) bool { return c.Subject == "Styles" })
	if i < 0 {
		t.Fatal("message envoyé introuvable")
	}
	f, _ := account.Thread(t.Context(), sent[i].ID, "5")
	_, body := get(t, h, "/ng/nouveau?type=r&m="+f.Messages[0].ID, map[string]string{"HX-Request": "true"})
	initial := regexp.MustCompile(`(?s)<template id="r-initial">(.*?)</template>`).FindStringSubmatch(body)
	if initial == nil || !strings.Contains(initial[1], "rouge") || !strings.Contains(initial[1], "color: #c00") {
		t.Fatalf("la citation manque, ou sa couleur : %v", initial)
	}
	for _, gone := range []string{"url(", "pixel.exemple", "image-set", "/ng/d/2/m/"} {
		if strings.Contains(initial[1], gone) {
			t.Errorf("reste %s : %s", gone, initial[1])
		}
	}
}
