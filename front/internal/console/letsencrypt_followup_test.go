// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
)

// The view of the DNS that decided for a name is said in the language of the page: public and internal only
// in each, and what an older agent wrote ("publique") as it was written.
func TestLetsEncryptSummaryViewCell(t *testing.T) {
	summary := leSummary()
	summary.Names = []acmeadmin.SummaryName{
		{Name: "a.exemple.test", Proposed: true, View: "public"},
		{Name: "b.exemple.test", Proposed: true, View: "internal only"},
		{Name: "c.exemple.test", Proposed: true, View: "publique"},
		{Name: "d.exemple.test"},
	}
	for _, c := range []struct{ accept, a, b, c, d string }{
		{"fr", "publique", "interne seulement", "publique", "—"},
		{"en", "public", "internal only", "publique", "—"},
	} {
		h := leHarness(t, &stubACME{summary: summary, command: leCommand})
		h.accept = c.accept
		h.later(confirmWindow + time.Minute)
		res, body := h.post(leControls, url.Values{"csrf": {h.csrf(lePage)}, "environnement": {"production"}, "taille": {"3072"}, "noms": {"a.exemple.test"}})
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s : %d", c.accept, res.StatusCode)
		}
		for name, want := range map[string]string{"a": c.a, "b": c.b, "c": c.c, "d": c.d} {
			cell := regexp.MustCompile(`(?s)` + name + `\.exemple\.test</td>.*?<td class="mot">(.*?)(<br>|</td>)`).FindStringSubmatch(body)
			if cell == nil || strings.TrimSpace(cell[1]) != want {
				t.Errorf("%s, name %s: the view cell is %q, want %q", c.accept, name, cell, want)
			}
		}
	}
}
