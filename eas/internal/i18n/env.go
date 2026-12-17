// SPDX-License-Identifier: AGPL-3.0-or-later

package i18n

import (
	"os"
	"sync"
)

// EnvVar is the variable that picks the language of a command: FLUID_NG_ followed by what the modules'
// names start with (fluid-ng-<module>).
const EnvVar = "FLUID_NG_LANG"

// FromEnv is the language of a command, and the only place that reads the environment for it: English,
// unless EnvVar names a language we have ("fr", "fr_CA"). LANG and LC_* are not read: a server or an ssh
// session set to French does not turn the output of its commands into French by itself. Anything else,
// a language we do not have or a value that is not a locale name, is English.
func FromEnv(getenv func(string) string) *Lang {
	return Choose(getenv(EnvVar))
}

var (
	processOnce sync.Once
	process     *Lang
)

// Process is the language of this process's environment, read the first time it is asked and then kept:
// a command asks it once, at start, and hands it to what it calls.
func Process() *Lang {
	processOnce.Do(func() { process = FromEnv(os.Getenv) })
	return process
}
