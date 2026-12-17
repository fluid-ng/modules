// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build unix

package audit

import (
	"os"
	"syscall"
)

// lockFile waits for the log's lock: each writer holds it for one write only.
func lockFile(f *os.File) error {
	return uninterrupted(func() error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) })
}

// uninterrupted runs call again for as long as a signal interrupts it, as the os package does.
func uninterrupted(call func() error) error {
	for {
		if err := call(); err != syscall.EINTR {
			return err
		}
	}
}
