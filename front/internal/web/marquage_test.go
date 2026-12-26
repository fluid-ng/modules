// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/lecture"
)

// A mail that tries to mark another conversation as read, by every way a body loads something,
// once its images are shown. Nothing that names the front itself may remain; a remote image does.
func TestMailCannotNameTheFront(t *testing.T) {
	const target = "/ng/d/2/m/1"
	mail := `<html><head>
<style>
td { background: url(/ng/d/2/m/1) }
.a { background-image: url('/ng/d/2/m/1') }
.b { list-style: url("../m/1") }
.c { cursor: url(/ng/d/2/m/1), auto }
.d { background-image: image-set("/ng/d/2/m/1" 1x) }
.e { background: url(//ng/d/2/m/1) }
.f { content: url(m/1) }
.g { background: url(https://images.exemple.fr/fond.png) }
.h { background: url(data:image/png;base64,iVBORw0KGgo=) }
@import url(/ng/d/2/m/1);
</style>
<link rel="stylesheet" href="/ng/d/2/m/1">
</head><body>
<p style="background:url(/ng/d/2/m/1)">style en ligne</p>
<p style="background-image:URL( '/ng/d/2/m/1' )">casse et espaces</p>
<p style="background:url(https://images.exemple.fr/a.png), url(/ng/d/2/m/1)">mélange</p>
<table background="/ng/d/2/m/1"><tr><td background="/ng/d/2/m/1">attribut</td></tr></table>
<img src="/ng/d/2/m/1" alt="relative"><img src="m/1" alt="sans barre"><img srcset="/ng/d/2/m/1 1x">
<picture><source srcset="/ng/d/2/m/1"><img src="https://images.exemple.fr/b.png" alt="distante"></picture>
<video poster="/ng/d/2/m/1"></video><input type="image" src="/ng/d/2/m/1">
<svg><image href="/ng/d/2/m/1"/></svg>
<p style="background:url(https://images.exemple.fr/c.png)">distante en ligne</p>
</body></html>`
	propre, _ := lecture.Clean(mail, true)
	sheet := lecture.Sheets(mail, true)
	for name, got := range map[string]string{"corps": propre, "feuille": sheet} {
		for _, bad := range []string{target, "m/1", "image-set"} {
			if strings.Contains(got, bad) {
				t.Errorf("%s : %q reste dans %s", name, bad, got)
			}
		}
	}
	for _, want := range []string{`src="https://images.exemple.fr/b.png"`, "https://images.exemple.fr/c.png"} {
		if !strings.Contains(propre, want) {
			t.Errorf("corps : %s manque : %s", want, propre)
		}
	}
	for _, want := range []string{"https://images.exemple.fr/fond.png", "data:image/png;base64,iVBORw0KGgo="} {
		if !strings.Contains(sheet, want) {
			t.Errorf("feuille : %s manque : %s", want, sheet)
		}
	}
}

// The cause: opening a conversation marks it as read. A request the user did not make (an image,
// a stylesheet) leaves it unread; a page opened, or the interface's script, marks it.
func TestOnlyTheUserMarksRead(t *testing.T) {
	for _, c := range []struct {
		dest, site string
		read       bool
	}{
		{"image", "", false}, {"style", "", false}, {"script", "", false}, {"iframe", "", false}, {"font", "", false},
		{"document", "", true}, {"empty", "", true}, {"", "", true},
		{"document", "same-origin", true}, {"document", "none", true}, {"empty", "same-origin", true},
		{"document", "cross-site", false}, {"document", "same-site", false}, {"empty", "cross-site", false}, {"", "cross-site", false},
	} {
		account, h := serverAccount(t)
		headers := map[string]string{}
		if c.dest != "" {
			headers["Sec-Fetch-Dest"] = c.dest
		}
		if c.site != "" {
			headers["Sec-Fetch-Site"] = c.site
		}
		res, body := get(t, h, "/ng/d/2/m/1", headers)
		f, err := account.Thread(t.Context(), "1", "2")
		if err != nil {
			t.Fatal(err)
		}
		if f.Unread == c.read {
			t.Errorf("Sec-Fetch-Dest %q, Sec-Fetch-Site %q : non lu %v", c.dest, c.site, f.Unread)
		}
		if c.site == "cross-site" && (res.StatusCode != 200 || !strings.Contains(body, `id="lecture"`)) {
			t.Errorf("a link from elsewhere still shows the conversation: %d", res.StatusCode)
		}
	}
}

// A GET that makes the server work answers only the user, from the front itself: never an image
// or a stylesheet that names it, nor a link from another site.
func TestCostlyGetsOnlyForTheUser(t *testing.T) {
	_, h := serverAccount(t)
	for _, target := range []string{
		"/ng/d/2/m/2/msg/2/pj.zip", "/ng/d/2/m/2/msg/2/pj/2/apercu", "/ng/reglages/archive/exporter",
		"/ng/contacts/c/7/export.vcf", "/ng/contacts/c/7/export.csv", "/ng/agenda/a/10/export.ics",
	} {
		for _, c := range []struct {
			dest, site string
			runs       bool
		}{
			{"", "", true}, {"document", "same-origin", true}, {"empty", "same-origin", true}, {"iframe", "same-origin", true},
			{"document", "none", true},
			{"image", "same-origin", false}, {"style", "same-origin", false}, {"image", "", false},
			{"document", "cross-site", false}, {"document", "same-site", false}, {"", "cross-site", false},
		} {
			headers := map[string]string{"Sec-Fetch-Dest": c.dest, "Sec-Fetch-Site": c.site}
			res, body := get(t, h, target, headers)
			refused := res.StatusCode == http.StatusForbidden && strings.Contains(body, "s’ouvre depuis le webmail")
			if refused == c.runs {
				t.Errorf("%s, %q %q : %d", target, c.dest, c.site, res.StatusCode)
			}
		}
	}
}
