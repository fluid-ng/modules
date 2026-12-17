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

	// The modules the console does not probe have their former name as an empty package too, and it is no more a module
	// than the others: one rule for every pair of the packages without files (nine on a server: the exporter has no former
	// package, the test gives it one all the same, to see that the rule does not depend on a list).
	nine := map[string]string{}
	for _, m := range []string{"admin", "2fa", "convert", "eas", "exporter", "gateway", "office", "office-ds", "spell", "front"} {
		nine["fluid-ng-"+m], nine["zcs-ng-"+m] = "1.0.0-fluidng1", "1.0.0-zcsng1"
	}
	all := rows(t, nine)
	if !strings.Contains(strings.Join(all, ""), "Paquets de transition sans fichiers, aux anciens noms zcs-ng-* : 10") {
		t.Error("la ligne sous le tableau ne compte pas les dix paquets vides")
	}
	if two := rows(t, map[string]string{"fluid-ng-front": "1-a", "zcs-ng-front": "1-b", "fluid-ng-convert": "1-c", "zcs-ng-convert": "1-d"}); !strings.Contains(strings.Join(two, ""), "anciens noms zcs-ng-* : 2") {
		t.Error("un connu et un inconnu : deux")
	}
	if none := rows(t, map[string]string{"fluid-ng-front": "1-a"}); strings.Contains(strings.Join(none, ""), "Paquets de transition") {
		t.Error("sans paquet vide, pas de ligne")
	}
	if count(all, "1.0.0-zcsng1") != 0 {
		t.Errorf("l'ancien nom vide est montré comme un module (%d lignes)", count(all, "1.0.0-zcsng1"))
	}
	for _, m := range []string{"convert", "gateway", "office", "office-ds"} {
		if n := count(all, "<code class=\"sous\">fluid-ng-"+m+"</code>"); n != 1 {
			t.Errorf("fluid-ng-%s est listé %d fois", m, n)
		}
		if n := count(all, "<code class=\"sous\">zcs-ng-"+m+"</code>"); n != 0 {
			t.Errorf("zcs-ng-%s est listé", m)
		}
	}
	// An old package that is really installed, whose new one is not, still serves as what it is.
	lone := rows(t, map[string]string{"zcs-ng-convert": "0.2.0-zcsng1", "fluid-ng-gateway": "0.5.0-fluidng1", "zcs-ng-gateway": "0.5.0-zcsng1"})
	if count(lone, "<code class=\"sous\">zcs-ng-convert</code>") != 1 || count(lone, "<code class=\"sous\">zcs-ng-gateway</code>") != 0 {
		t.Error("un ancien paquet sans le neuf se lit, un ancien nom vide se tait")
	}

	onlyFormer := rows(t, map[string]string{"zcs-ng-front": "0.4.7-zcsng1"})
	if count(onlyFormer, "0.4.7-zcsng1") != 1 {
		t.Errorf("seul l'ancien nom est installé : il sert, une fois (%d)", count(onlyFormer, "0.4.7-zcsng1"))
	}
	if count(onlyFormer, `locked">non installé sur ce serveur`) == 0 || !strings.Contains(strings.Join(onlyFormer, ""), "Webmail") {
		t.Error("le webmail d'avant n'est pas lu, ou les autres modules ne disent pas qu'ils manquent")
	}
}
