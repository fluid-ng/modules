// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"sort"
	"strings"
	"sync"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// scriptKeys is the keys the interface's scripts hand to T, Tf, N and Nf, read once from the scripts the binary
// carries (static/*.js, the minified libraries and i18n.js, which defines the functions, apart). A page gives its scripts the translations of these keys.
var scriptKeys = sync.OnceValue(func() []string {
	entries, err := staticFS.ReadDir("static")
	if err != nil {
		panic("web: " + err.Error())
	}
	seen := map[string]bool{}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".js") || strings.HasSuffix(name, ".min.js") || name == "i18n.js" {
			continue
		}
		src, err := staticFS.ReadFile("static/" + name)
		if err != nil {
			panic("web: " + err.Error())
		}
		keys, _ := i18n.JSKeys(string(src))
		for _, k := range keys {
			if !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
	}
	sort.Strings(out)
	return out
})
