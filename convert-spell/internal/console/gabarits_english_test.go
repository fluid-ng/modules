// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"regexp"
	"strings"
	"testing"
)

// The pages of the modules, of the sessions, of the devices and of the new domain, for a browser that asks
// for English, have no French in them: no accented letter outside a tag. Each page answers 200.
func TestModulesSessionsDevicesPagesInEnglishHaveNoFrench(t *testing.T) {
	h := newHarness(t)
	h.accept = "en"
	h.signIn("admin@exemple.test")
	h.withEAS()
	account, _ := h.withDevice("exemple.test")
	accented := regexp.MustCompile(`[^<>]*[éèêàùçôîÉ][^<>]*`)
	for _, path := range []string{"/ngadmin/modules", "/ngadmin/comptes/camille.bernard@exemple.test/sessions", "/ngadmin/domaines/nouveau",
		"/ngadmin/comptes/" + account + "/appareils", "/ngadmin/domaines/exemple.test/appareils"} {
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
