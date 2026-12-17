// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build linux

package console2

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
)

// peerUID reads the uid of the process on the other end of a Unix socket (SO_PEERCRED).
func peerUID(c net.Conn) (int, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return 0, fmt.Errorf("not a Unix socket")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *syscall.Ucred
	var cerr error
	if err := raw.Control(func(fd uintptr) {
		cred, cerr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if cerr != nil {
		return 0, cerr
	}
	return int(cred.Uid), nil
}

// ownerOf is the uid that owns a file, and its mode.
func ownerOf(path string) (int, os.FileMode, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, 0, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, fmt.Errorf("no owner for %s", path)
	}
	return int(st.Uid), fi.Mode(), nil
}

// CheckSocketDir says whether the directory of a socket can be trusted: it is the server's own (its uid) and nobody else
// can write in it, so that no other account can put its own socket in the place of the server's.
func CheckSocketDir(path string, uid int) error {
	dir := filepath.Dir(path)
	owner, mode, err := ownerOf(dir)
	if err != nil {
		return err
	}
	if owner != uid || mode.Perm()&0o022 != 0 {
		return fmt.Errorf("the directory %s of the socket is not the server's alone (owner %d, mode %v)", dir, owner, mode.Perm())
	}
	return nil
}
