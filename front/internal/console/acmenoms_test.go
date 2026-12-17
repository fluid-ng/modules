// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"testing"

	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

// The gestures of the Let's Encrypt agent check names by the commercial flow's rule: one rule for
// both, or a name the console offers could be refused there, or the reverse.
func TestDNSNameRuleSharedWithGestures(t *testing.T) {
	if dnsName.String() != acmegestes.DNSNamePattern {
		t.Fatalf("règle des noms de la console %q, des gestes %q", dnsName.String(), acmegestes.DNSNamePattern)
	}
}
