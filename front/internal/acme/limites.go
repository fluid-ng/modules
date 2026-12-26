// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// The limit the agent sets itself below Let's Encrypt's (docs/admin/certificats.md, § 6.4 and § 8):
// 4 certificates for the same set of names in 7 days, where Let's Encrypt allows 5. The one left is
// for a renewal that must not wait.

const (
	// SameSetMax: certificates for one set of names within SameSetPeriod.
	SameSetMax = 4
	// SameSetPeriod is Let's Encrypt's: a sliding 7 days.
	SameSetPeriod = 7 * 24 * time.Hour
)

// Issued is one certificate the agent obtained: its names, and when.
type Issued struct {
	Names []string  `json:"names" former:"noms"`
	At    time.Time `json:"at" former:"le"`
}

// sameSet: the names as Let's Encrypt compares them, without case, order or repetition.
func sameSet(names []string) string {
	set := make([]string, 0, len(names))
	for _, n := range names {
		set = append(set, strings.ToLower(n))
	}
	slices.Sort(set)
	return strings.Join(slices.Compact(set), ",")
}

// CheckSameSet: nil when another certificate for names may be ordered at now. Otherwise the error
// says when it may again, and that time is returned.
func CheckSameSet(history []Issued, names []string, now time.Time) (time.Time, error) {
	want := sameSet(names)
	var within []time.Time
	for _, h := range history {
		if sameSet(h.Names) == want && h.At.After(now.Add(-SameSetPeriod)) && !h.At.After(now) {
			within = append(within, h.At)
		}
	}
	if len(within) < SameSetMax {
		return time.Time{}, nil
	}
	slices.SortFunc(within, time.Time.Compare)
	// Once the oldest of the last SameSetMax leaves the period, fewer than SameSetMax remain.
	again := within[len(within)-SameSetMax].Add(SameSetPeriod)
	return again, fmt.Errorf("Already %d certificates for these names in 7 days: the agent stops there, Let's Encrypt allows "+
		"%d. A new one will be possible on %s.", len(within), SameSetMax+1, day(again.In(now.Location())))
}
