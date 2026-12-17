// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/netip"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/httpsec"
)

// The console's limiter is internal/httpsec's, with the console's rules: five attempts for an
// address and an account, then a wait of the pair's window.
func TestConsoleLoginRules(t *testing.T) {
	h := newHarness(t)
	addr := netip.MustParseAddr("192.0.2.10")
	for range loginRules.Pair.Limit {
		if w := h.server.logins.Reserve(addr, "admin@exemple.test"); w != 0 {
			t.Fatalf("essai refusé trop tôt : %v", w)
		}
	}
	w := h.server.logins.Reserve(addr, "admin@exemple.test")
	if w <= 0 || w > loginRules.Pair.Window {
		t.Errorf("après %d essais : attente %v", loginRules.Pair.Limit, w)
	}
	if loginRules.Pair != (httpsec.Rule{Limit: 5, Window: 15 * time.Minute}) {
		t.Errorf("règle du couple : %+v", loginRules.Pair)
	}
}
