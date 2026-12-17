// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"os/exec"
	"strings"
	"testing"
)

// TestConsoleLinksNoGateway: the console reads the gateway's administration socket through internal/gwadmin and the wire types
// of internal/gateway/wire; it must not link the gateway, the webmail, the text model or the HTML sanitizer behind them. The
// package of fluid-ng-admin lists what its binary may link, and refuses more.
func TestConsoleLinksNoGateway(t *testing.T) {
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go tool")
	}
	out, err := exec.Command(goTool, "list", "-deps", "-f", "{{.ImportPath}}", "../../cmd/admin").CombinedOutput()
	if err != nil {
		t.Skipf("go list: %v: %s", err, out)
	}
	const mod = "github.com/fluid-ng/modules/front/internal/"
	for _, p := range strings.Fields(string(out)) {
		for _, banned := range []string{mod + "web", mod + "modeltext", mod + "gateway/admin", mod + "gateway/adminapi",
			mod + "gateway/grant", "github.com/microcosm-cc/bluemonday", "github.com/aymerick/douceur", "github.com/gorilla/css"} {
			if p == banned || strings.HasPrefix(p, banned+"/") {
				t.Errorf("cmd/admin links %s", p)
			}
		}
	}
}
