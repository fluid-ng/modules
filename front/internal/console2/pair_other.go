// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !linux

package console2

import (
	"errors"
	"net"
)

var errNoPeer = errors.New("the uid of the peer of a socket is not read on this system: the console does not serve")

func peerUID(net.Conn) (int, error) { return 0, errNoPeer }

// CheckSocketDir: not on this system.
func CheckSocketDir(string, int) error { return errNoPeer }
