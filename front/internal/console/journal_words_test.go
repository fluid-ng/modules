// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"testing"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// Every step and result the agent writes in its journal is said in words, in the reader's
// language.
func TestAgentStepsAndResultsInWords(t *testing.T) {
	fr := i18n.Choose("fr")
	for _, w := range []string{"request", "end", "domains", "names", "probes", "state", "key", "order", "challenge", "finalization",
		"chain", "history", "before", "deployment", "pending", "reload", "verification", "self-signed", "withdrawal", "restart",
		"alert", "drift", "choice", "refused", "error"} {
		if got := acmeWordIn(fr, w); got == w {
			t.Errorf("%q : en anglais dans le journal", w)
		}
	}
	if got := acmeWordIn(fr, "reload") + ", " + acmeWordIn(fr, "error") + ", " + acmeWordIn(fr, "end"); got != "rechargement, échec, fin" {
		t.Error(got)
	}
}
