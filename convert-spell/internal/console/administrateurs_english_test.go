// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"regexp"
	"strings"
	"testing"
)

// The pages of the administrators and of the rights, for a browser that asks for English, have no French in
// them: no accented letter outside a tag.
func TestAdministratorPagesInEnglishHaveNoFrench(t *testing.T) {
	h := newHarness(t)
	h.accept = "en"
	h.signIn("admin@exemple.test")
	accented := regexp.MustCompile(`[^<>]*[éèêàùçôîÉ][^<>]*`)
	for _, path := range []string{"/ngadmin/administrateurs", "/ngadmin/administrateurs/nouveau", "/ngadmin/roles/nouveau",
		"/ngadmin/administrateurs/assistance@exemple.test", "/ngadmin/administrateurs/domaine@filiale.test",
		"/ngadmin/roles/support@exemple.test", "/ngadmin/droits", "/ngadmin/domaines/exemple.test/droits",
		"/ngadmin/cos/default/droits"} {
		res, body := h.get(path)
		if res.StatusCode != 200 {
			t.Errorf("%s : %d", path, res.StatusCode)
			continue
		}
		for _, m := range accented.FindAllString(body, -1) {
			if s := strings.TrimSpace(m); s != "" && !demoData(s) {
				t.Errorf("%s says %.100q", path, s)
			}
		}
	}
}

// demoData says whether a text is what the demo directory holds, in French: the names and descriptions of its
// roles, the descriptions of the server's rights, the names of the demo authority and a note of a stub agent:
// words of the data, not the console's.
func demoData(s string) bool {
	for _, d := range []string{"Assistance du siège", "Rôle Assistance", "Réinitialiser un mot de passe, débloquer un compte", " — ",
		"Une note de la règle.", "Racine de démonstration", "Intermédiaire de démonstration", "Démo Fluid-NG"} {
		if strings.Contains(s, d) {
			return true
		}
	}
	return false
}
