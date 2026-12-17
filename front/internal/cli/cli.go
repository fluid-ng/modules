// SPDX-License-Identifier: AGPL-3.0-or-later

// Package cli helps the commands with their flags. A renamed flag keeps its old name as a hidden alias:
// the same variable, still accepted on the command line, left out of the help, so that a unit or a
// script written for the old name keeps working until it is updated. The help translates the flags'
// descriptions, which are English keys of i18n.
package cli

import (
	"flag"
	"fmt"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// alias is the Value of an old name. It hands everything to the Value of the new name, and its type
// is what tells Usage to leave it out: no table to keep, global or per FlagSet.
type alias struct {
	flag.Value
}

// String is safe on the zero alias, which flag.PrintDefaults builds to find a flag's zero value.
func (a alias) String() string {
	if a.Value == nil {
		return ""
	}
	return a.Value.String()
}

// IsBoolFlag keeps the old name of a boolean usable without a value: -old as well as -old=false.
func (a alias) IsBoolFlag() bool {
	b, ok := a.Value.(interface{ IsBoolFlag() bool })
	return ok && b.IsBoolFlag()
}

// Alias makes old a hidden name of fs's flag name: setting either sets the same variable, and the help
// that Usage prints shows name only. It panics if fs has no flag name, or already has a flag old: both
// are mistakes of the program, not of its user.
func Alias(fs *flag.FlagSet, name, old string) {
	f := fs.Lookup(name)
	if f == nil {
		panic("cli: no flag -" + name + " to give the alias -" + old)
	}
	if fs.Lookup(old) != nil {
		panic("cli: flag -" + old + " is already defined")
	}
	fs.Var(alias{f.Value}, old, "")
}

// Usage returns a function for fs.Usage. It prints header, unless it is empty, then the flags as
// flag.PrintDefaults does, byte for byte, with each description translated into l and the aliases
// left out. The caller translates header.
func Usage(fs *flag.FlagSet, l *i18n.Lang, header string) func() {
	return func() {
		out := fs.Output()
		if header != "" {
			fmt.Fprintln(out, header)
		}
		shown := flag.NewFlagSet(fs.Name(), flag.ContinueOnError)
		shown.SetOutput(out)
		fs.VisitAll(func(f *flag.Flag) {
			if _, ok := f.Value.(alias); ok {
				return
			}
			shown.Var(f.Value, f.Name, l.T(f.Usage))
			// Var takes the value of the moment as the default; the help shows the one of the program.
			shown.Lookup(f.Name).DefValue = f.DefValue
		})
		shown.PrintDefaults()
	}
}
