// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import "syscall"

const ioctlGetState, ioctlSetState = syscall.TIOCGETA, syscall.TIOCSETA
