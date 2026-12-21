// SPDX-License-Identifier: AGPL-3.0-or-later

package easadmin

import (
	"context"
	"testing"
)

// The requests go to a Unix socket: the host of their address is only a name, which the module does not
// check, and the one the code and the test agree on is the module's own name, not the one it had before the
// renaming to Fluid-NG.
func TestVirtualHostIsFluidNg(t *testing.T) {
	f, c, _ := serve(t)
	f.allowed = true
	if !c.Available() {
		t.Fatal("socket present, and unavailable")
	}
	if _, err := c.Devices(context.Background(), caller, "camille.bernard@exemple.test"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.seen) == 0 {
		t.Fatal("no request seen")
	}
	for _, r := range f.seen {
		if r.Host != "fluid-ng-eas" {
			t.Errorf("%s %s: host %q, want fluid-ng-eas", r.Method, r.URL.Path, r.Host)
		}
	}
}
