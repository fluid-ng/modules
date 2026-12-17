// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// accentedText finds the text of a page that holds an accented letter, outside a tag.
var accentedText = regexp.MustCompile(`[^<>]*[éèêàùçôîÉ][^<>]*`)

// The summary of a batch, in both languages: the quality of an administrator among its entries (global,
// delegated) is said in the language of the page, as the French page always said it.
func TestLotSummarySaysTheAdministratorQuality(t *testing.T) {
	for _, c := range []struct{ accept, global, delegated string }{
		{"en", "global admin", "delegated admin"},
		{"fr", "admin global", "admin délégué"},
	} {
		h := newHarness(t)
		h.accept = c.accept
		h.signIn("admin@exemple.test")
		lot := h.prepare("exemple.test", "sans2fa@exemple.test")
		_, body := h.get(lot)
		if !strings.Contains(body, `<span class="etiquette admin">`+c.global+`</span>`) {
			t.Errorf("%s : %q absent de %s", c.accept, c.global, body)
		}
		lot = h.prepare("filiale.test", "domaine@filiale.test")
		_, body = h.get(lot)
		if !strings.Contains(body, `<span class="etiquette admin">`+c.delegated+`</span>`) {
			t.Errorf("%s : %q absent de %s", c.accept, c.delegated, body)
		}
		if c.accept == "en" {
			for _, m := range accentedText.FindAllString(body, -1) {
				if x := strings.TrimSpace(m); x != "" && !demoData(x) {
					t.Errorf("the English page of a batch says %.100q", x)
				}
			}
		}
	}
}

// The probe of a module refuses an address that is not a loopback IP, and the detail the page shows says why
// in the language of the request (the addresses the console is given are filtered before, so this is the
// probe's own guard).
func TestModuleDetailSaysTheRefusalInTheLanguage(t *testing.T) {
	h := newHarness(t)
	h.server.demo = false
	for _, c := range []struct{ code, want string }{
		{"en", "non-local address refused: 198.51.100.7:10062"},
		{"fr", "adresse non locale refusée : 198.51.100.7:10062"},
	} {
		ctx := i18n.With(context.Background(), i18n.Choose(c.code))
		if row := h.server.tcpModule(ctx, "exporteur", "label", "198.51.100.7:10062", "fluid-ng-exporter"); row.Detail != c.want {
			t.Errorf("%s : detail %q, want %q", c.code, row.Detail, c.want)
		}
	}
}
