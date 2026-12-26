// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"testing"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
)

// The console as delivered does not link the agent's package: the former words of a line of the agent's
// journal, step and result included, must still be read as the present ones.
func TestConsoleReadsTheFormerWordsOfTheAgent(t *testing.T) {
	for former, present := range map[string]string{
		"fin": "end", "deploiement": "deployment", "erreur": "error", "refuse": "refused",
		"droit": "right", "essai": "staging", "automatique": "automatic", "auto-signe": "self-signed",
	} {
		if got := acmeadmin.WordOf(former); got != present {
			t.Errorf("WordOf(%q) = %q, want %q", former, got, present)
		}
	}
}
