// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import "testing"

// The core says what it does not hold for the webmail yet, so that the menus leave it out; what it holds is not on that list.
func TestTheCoreSaysWhatItDoesNotHoldYet(t *testing.T) {
	s, _, _ := loggedIn(t)
	for _, key := range []string{"files", "tasks", "accounts", "forwarding", "blocked", "archive", "calendar-new-event", "calendar-rights", "invitation-settings", "shared-search"} {
		if !s.Unoffered(key) {
			t.Errorf("%s is offered by the menus, the core does not hold it", key)
		}
	}
	for _, key := range []string{"agenda", "contacts", "general", "personas", "signatures", "filtres", "absence", "delegues", "partages", "confiance", "securite", "aide"} {
		if s.Unoffered(key) {
			t.Errorf("%s is left out of the menus, the core holds it", key)
		}
	}
}
