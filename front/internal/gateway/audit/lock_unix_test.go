// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build unix

package audit

import (
	"errors"
	"syscall"
	"testing"
)

// A lock interrupted by a signal is asked for again; any other answer is the lock's.
func TestUninterrupted(t *testing.T) {
	calls := 0
	err := uninterrupted(func() error {
		calls++
		if calls < 3 {
			return syscall.EINTR
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("%v after %d calls", err, calls)
	}
	calls = 0
	if err := uninterrupted(func() error { calls++; return syscall.EBADF }); !errors.Is(err, syscall.EBADF) || calls != 1 {
		t.Fatalf("%v after %d calls", err, calls)
	}
}
