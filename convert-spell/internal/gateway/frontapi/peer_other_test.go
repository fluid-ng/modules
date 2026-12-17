// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !linux

package frontapi

import (
	"net"
	"testing"
)

// TestPeerOf: without SO_PEERCRED, no peer is known.
func TestPeerOf(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if p, err := peerOf(a); err == nil || err.Error() != "SO_PEERCRED: Linux only" {
		t.Errorf("%+v %v", p, err)
	}
}
