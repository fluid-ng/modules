// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import "strings"

// Importance is a message's priority, as Classic sets it on sending: a flag, « ! » high and « ? »
// low (ZmItem.FLAG_HIGH_PRIORITY, FLAG_LOW_PRIORITY), from which the server writes the headers
// (X-Priority, Importance) and which it reads from them on delivery. Classic offers it only under
// zimbraFeatureMailPriorityEnabled (Info.Priority).
type Importance string

const (
	ImportanceNormal Importance = ""
	ImportanceHigh   Importance = "haute"
	ImportanceLow    Importance = "basse"
)

// ImportanceOfFlags reads a message's flags.
func ImportanceOfFlags(flags string) Importance {
	switch {
	case strings.Contains(flags, "!"):
		return ImportanceHigh
	case strings.Contains(flags, "?"):
		return ImportanceLow
	}
	return ImportanceNormal
}

// ReadImportance reads the composer's choice; what it does not know is normal.
func ReadImportance(v string) Importance {
	if p := Importance(v); p == ImportanceHigh || p == ImportanceLow {
		return p
	}
	return ImportanceNormal
}

// Flag is the flag a message goes out with.
func (p Importance) Flag() string {
	switch p {
	case ImportanceHigh:
		return "!"
	case ImportanceLow:
		return "?"
	}
	return ""
}
