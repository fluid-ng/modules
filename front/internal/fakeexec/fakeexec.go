// SPDX-License-Identifier: AGPL-3.0-or-later

// Package fakeexec writes the executables of tests (fake tools, wrappers, binaries to vouch) so that they can be run at once.
package fakeexec

import (
	"os"
	"syscall"
)

// WriteFile writes an executable file, as os.WriteFile does, with no fork of this process while the file is open.
//
// A process forked while the file is open for writing holds it open until its own exec, and an exec of the file in that
// window fails with "text file busy" (golang/go#22315). A fork takes syscall.ForkLock for writing: held for reading from
// before the open to after the close, no child can have the file. Nothing is run to know it, so the content, the counters
// and the logs of a fake tool stay as the test wrote them.
func WriteFile(name string, data []byte, perm os.FileMode) error {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	return os.WriteFile(name, data, perm)
}
