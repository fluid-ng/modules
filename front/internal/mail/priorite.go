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

// ImportanceOfFields reads a message's importance from its header fields, for a source that has no flag (the core): X-Priority when
// its first token is a digit from 1 to 5 (the words after it, as « (Highest) », are not read): 1 and 2 are high, 4 and 5 low, 3
// normal; else Importance (RFC 2156), without its case or its blanks: high or low, anything else normal. When the two disagree
// X-Priority wins, if it can be read: it is the one the front writes, with Importance and in agreement, and the one Classic reads.
func ImportanceOfFields(xPriority, importance string) Importance {
	if f := strings.Fields(xPriority); len(f) > 0 && len(f[0]) >= 1 && f[0][0] >= '1' && f[0][0] <= '5' && (len(f[0]) == 1 || f[0][1] < '0' || f[0][1] > '9') {
		switch f[0][0] {
		case '1', '2':
			return ImportanceHigh
		case '4', '5':
			return ImportanceLow
		}
		return ImportanceNormal
	}
	switch strings.ToLower(strings.TrimSpace(importance)) {
	case "high":
		return ImportanceHigh
	case "low":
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
