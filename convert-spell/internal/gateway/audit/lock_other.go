// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !unix

package audit

import (
	"errors"
	"os"
)

// lockFile: the gateway runs on Linux; elsewhere it builds, and its log refuses to write.
func lockFile(*os.File) error { return errors.New("no file lock on this system") }
