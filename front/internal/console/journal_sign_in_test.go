// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/url"
	"strings"
	"testing"
)

// Signing in and signing out are written to the audit under English names, like the rest of its actions.
func TestSignInAndOutAreAuditedInEnglish(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	if !strings.Contains(h.auditLines(), `"action":"sign_in"`) {
		t.Fatalf("the sign-in is not in the audit: %s", h.auditLines())
	}
	tok := h.csrf("/ngadmin/domaines")
	h.post("/ngadmin/deconnexion", url.Values{"csrf": {tok}})
	lines := h.auditLines()
	if !strings.Contains(lines, `"action":"sign_out"`) {
		t.Errorf("the sign-out is not in the audit: %s", lines)
	}
	for _, old := range []string{`"action":"connexion"`, `"action":"deconnexion"`} {
		if strings.Contains(lines, old) {
			t.Errorf("the audit has the former name %s", old)
		}
	}
}
