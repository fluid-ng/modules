// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build unix

package modules

import (
	"os"
	"syscall"
)

// ownerOf gives the uid that owns a file.
func ownerOf(info os.FileInfo) (int, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}

// noFollow refuses a link at the end of a name; noBlock opens a named pipe without waiting for its
// other end, so that the check of what was opened refuses it.
const (
	noFollow = syscall.O_NOFOLLOW
	noBlock  = syscall.O_NONBLOCK
)
