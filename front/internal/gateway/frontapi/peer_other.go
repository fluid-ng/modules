// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !linux

package frontapi

import (
	"errors"
	"net"
)

// peerOf: SO_PEERCRED is Linux's. Elsewhere no peer is known, and every connection is refused.
func peerOf(net.Conn) (Peer, error) {
	return Peer{}, errors.New("SO_PEERCRED: Linux only")
}
