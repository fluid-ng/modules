// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build unix

package grant

import (
	"os"
	"syscall"
)

// lockFile takes the store's lock: every change to a grant or to the door holds it, so that a
// revocation and a use cannot cross, and a revoked grant is never written back.
func lockFile(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) }

func unlockFile(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }

// ownerOf gives the owner of the state directory, to whom the files root writes are handed: the
// gateway's system user, which must go on reading and writing them.
func ownerOf(info os.FileInfo) (uid, gid int, ok bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, false
	}
	return int(st.Uid), int(st.Gid), true
}

// noFollow refuses a link at the end of a name; noBlock opens a named pipe without waiting for its
// other end, so that the check of what was opened refuses it.
const (
	noFollow = syscall.O_NOFOLLOW
	noBlock  = syscall.O_NONBLOCK
)

// links counts a file's names: a file of the store has one.
func links(info os.FileInfo) uint64 {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 1
	}
	return uint64(st.Nlink)
}
