// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"strings"
	"testing"
)

// After the renaming to Fluid-NG, dpkg holds the new package and, with it, the former name as a package without
// files. The page reads the new one, lists nothing twice, and does not show the empty one as a module it does not
// know. While only the former name is installed, it serves.
func TestModulesFollowTheRenaming(t *testing.T) {
	rows := func(t *testing.T, pkgs map[string]string) []string {
		t.Helper()
		h := newHarness(t)
		h.server.packages = func() (map[string]string, error) { return pkgs, nil }
		h.server.UseModules("127.0.0.1:10062", "127.0.0.1:7780")
		h.signIn("admin@exemple.test")
		_, body := h.get("/ngadmin/modules")
		return strings.Split(body, "<tr>")
	}
	count := func(rows []string, word string) int {
		n := 0
		for _, r := range rows {
			if strings.Contains(r, word) {
				n++
			}
		}
		return n
	}

	both := rows(t, map[string]string{"fluid-ng-front": "0.5.0-fluidng1", "zcs-ng-front": "0.5.0-zcsng1",
		"fluid-ng-eas": "0.2.0-fluidng1", "zcs-ng-eas": "0.2.0-zcsng1"})
	if count(both, "0.5.0-fluidng1") != 1 || count(both, "0.5.0-zcsng1") != 0 || count(both, "0.2.0-zcsng1") != 0 {
		t.Errorf("le paquet neuf et l'ancien nom vide : le neuf seul se lit, une fois (%d, %d, %d)",
			count(both, "0.5.0-fluidng1"), count(both, "0.5.0-zcsng1"), count(both, "0.2.0-zcsng1"))
	}
	if count(both, "<code class=\"sous\">zcs-ng-front</code>") != 0 || count(both, "<code class=\"sous\">zcs-ng-eas</code>") != 0 {
		t.Error("l'ancien nom vide est montré comme un module inconnu")
	}

	onlyFormer := rows(t, map[string]string{"zcs-ng-front": "0.4.7-zcsng1"})
	if count(onlyFormer, "0.4.7-zcsng1") != 1 {
		t.Errorf("seul l'ancien nom est installé : il sert, une fois (%d)", count(onlyFormer, "0.4.7-zcsng1"))
	}
	if count(onlyFormer, `locked">non installé sur ce serveur`) == 0 || !strings.Contains(strings.Join(onlyFormer, ""), "Webmail") {
		t.Error("le webmail d'avant n'est pas lu, ou les autres modules ne disent pas qu'ils manquent")
	}
}
