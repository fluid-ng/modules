// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"strings"
	"testing"
)

// A Content-ID without a usable domain is at « fluid-ng »; one with a domain keeps it. Nothing depends on the
// domain from one message to the next: a Content-ID written before, at « zcs-ng », is read as any other.
func TestContentIDDefaultDomain(t *testing.T) {
	for _, domain := range []string{"", "pas un nom !"} {
		if got := newContentID(domain); !strings.HasSuffix(got, "@fluid-ng") || len(got) != 24+len("@fluid-ng") {
			t.Errorf("%q : %s", domain, got)
		}
	}
	if got := newContentID("Exemple.FR"); !strings.HasSuffix(got, "@exemple.fr") {
		t.Error(got)
	}
}
