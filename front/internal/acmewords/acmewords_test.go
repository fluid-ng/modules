// SPDX-License-Identifier: AGPL-3.0-or-later

package acmewords

import (
	"testing"

	"github.com/fluid-ng/modules/front/internal/dialect"
)

// Every vocabulary reads its former words as the present ones and gives them back, and no two present words
// share a former one.
func TestTablesAreBijective(t *testing.T) {
	for _, name := range []string{"reason", "step", "result", "mode", "env", "to"} {
		seen := map[string]string{}
		for p, f := range tableOf(t, name) {
			if o, dup := seen[f]; dup {
				t.Errorf("%s: %q and %q both say %q", name, o, p, f)
			}
			seen[f] = p
			if dialect.PresentWord(name, f) != p || dialect.FormerWord(name, p) != f {
				t.Errorf("%s: %q <-> %q", name, p, f)
			}
		}
	}
}

func tableOf(t *testing.T, name string) map[string]string {
	t.Helper()
	m := dialect.VocabularyOf(name)
	if len(m) == 0 {
		t.Fatalf("no vocabulary %s", name)
	}
	return m
}

// A second registration of a name is refused.
func TestRegisteredTwiceIsRefused(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("a vocabulary registered twice must panic")
		}
	}()
	dialect.Vocabulary("step", map[string]string{"x": "y"})
}
