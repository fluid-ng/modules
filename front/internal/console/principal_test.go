// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"os"
	"testing"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

var (
	french  = i18n.Choose("fr")
	english = i18n.Choose("")
)

// The pages are tested in French, as they were written: a request that names no language is French
// here. The tests of the English default set it back for their length.
func TestMain(m *testing.M) {
	otherwiseLanguage = "fr"
	os.Exit(m.Run())
}

// noOtherwise puts the default back to English for a test.
func noOtherwise(t *testing.T) {
	t.Helper()
	was := otherwiseLanguage
	otherwiseLanguage = ""
	t.Cleanup(func() { otherwiseLanguage = was })
}
