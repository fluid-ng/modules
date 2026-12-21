// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import "testing"

// The core announces its sharing under the product's own namespace, and the front looks it up under that name: a name
// of the old domain finds nothing, and the shares stay hidden without an error.
func TestTheSharingCapabilityIsOfTheProductsNamespace(t *testing.T) {
	if capSharing != "https://fluid-ng.com/ns/jmap/sharing" {
		t.Errorf("capSharing = %q", capSharing)
	}
	if !(&jmapSession{Capabilities: map[string]any{"https://fluid-ng.com/ns/jmap/sharing": map[string]any{}}}).sharing() {
		t.Error("the core's capability is not found")
	}
	if (&jmapSession{Capabilities: map[string]any{"https://eyona.com/ns/jmap/sharing": map[string]any{}}}).sharing() {
		t.Error("the old name is still found")
	}
}
