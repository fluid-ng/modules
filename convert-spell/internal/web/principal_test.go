// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"os"
	"testing"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

var (
	french  = i18n.Choose("fr")
	english = i18n.Choose("")
)

// The pages are tested in French, as they were written: a request that names no language is French
// here. The tests of the English default, and of the chain of languages, set it back for their length.
// The package's tests also build their requests by hand, without the account that a page carries: the
// rule of the tab is put down for them, and the tests of the rule put it back.
func TestMain(m *testing.M) {
	otherwiseLanguage = "fr"
	strictTab = false
	os.Exit(m.Run())
}

// noOtherwise puts the default back to English for a test.
func noOtherwise(t *testing.T) {
	t.Helper()
	was := otherwiseLanguage
	otherwiseLanguage = ""
	t.Cleanup(func() { otherwiseLanguage = was })
}

// inFrench is a context that carries the French language, for what reads it from the context.
func inFrench() context.Context { return i18n.With(context.Background(), french) }
