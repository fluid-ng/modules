// SPDX-License-Identifier: AGPL-3.0-or-later

package acmeadmin

import (
	// The former words are those of package acmewords: this program has all of them, whatever else it links.
	_ "github.com/fluid-ng/modules/front/internal/acmewords"
	"github.com/fluid-ng/modules/front/internal/dialect"
)

// WordOf gives the present word of a step, a mode, a result, a reason, an environment or a withdrawal target that an agent that was not updated, or
// a line of its journal, says in the former words; any other word is given back as it is.
func WordOf(w string) string {
	for _, v := range []string{"step", "mode", "result", "reason", "env", "to"} {
		if p := dialect.PresentWord(v, w); p != w {
			return p
		}
	}
	return w
}
