// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !unix

package grant

import (
	"errors"
	"os"
)

var errNoLock = errors.New("grant: the store needs a Unix system")

func lockFile(*os.File) error   { return errNoLock }
func unlockFile(*os.File) error { return errNoLock }

func ownerOf(os.FileInfo) (uid, gid int, ok bool) { return 0, 0, false }

const (
	noFollow = 0
	noBlock  = 0
)

func links(os.FileInfo) uint64 { return 1 }
