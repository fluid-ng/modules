// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
)

var anyForm = regexp.MustCompile(`(?s)<form\b((?:[^>"]|"[^"]*")*)>(.*?)</form>`)

// Every form of a slow action answers to the click: its button stops, and a line says what is
// awaited. htmx gives the form the class that shows the line.
func TestSlowFormsAnswerTheClick(t *testing.T) {
	a := &stubACME{account: acmeadmin.Account{TermsNow: leTerms}, command: leCommand}
	h := leHarness(t, a)
	check := func(body, contains, words string) {
		t.Helper()
		n := 0
		for _, m := range anyForm.FindAllStringSubmatch(body, -1) {
			if !strings.Contains(m[1], contains) {
				continue
			}
			n++
			if !strings.Contains(m[1], `hx-disabled-elt="find button`) || !strings.Contains(m[2], "htmx-indicator") ||
				!strings.Contains(m[2], `role="status"`) || !strings.Contains(m[2], words) {
				t.Errorf("%s : sans réponse au clic : %s %s", contains, m[1], m[2])
			}
		}
		if n == 0 {
			t.Errorf("%s : pas de formulaire", contains)
		}
	}
	_, body := h.get(lePage)
	check(body, `id="controles"`, "Contrôles en cours")
	check(body, `id="redemarrer"`, "Redémarrage demandé")
	check(body, `id="recharger"`, "Rechargement en cours")
	check(body, `id="autosigne"`, "Certificat auto-signé en cours")
	if !strings.Contains(body, `hx-indicator="#retirer-en-cours"`) || !strings.Contains(body, `id="retirer-en-cours"`) {
		t.Error("le lien du retrait ne dit rien")
	}
	_, body = h.get(leStart)
	check(body, `id="obtenir"`, "Contrôles en cours")
	_, body = h.get(lePage + "/compte?environnement=production")
	check(body, `id="compte"`, "Enregistrement en cours")
	// The confirmation, which carries the wait of the action.
	h.later(confirmWindow + 1)
	_, body = h.post(lePage+"/recharger", url.Values{"csrf": {h.csrf(lePage)}})
	check(body, `action="`+lePage+`/recharger"`, "Rechargement en cours")
	_, body = h.postStart(startForm())
	check(body, `action="`+leStart+`"`, "Contrôles en cours")
}
