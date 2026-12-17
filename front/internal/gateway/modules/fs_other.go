// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !unix

package modules

import "os"

// ownerOf cannot tell a file's owner here: every binary is refused.
func ownerOf(os.FileInfo) (int, bool) { return 0, false }

const (
	noFollow = 0
	noBlock  = 0
)
