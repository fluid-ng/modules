// SPDX-License-Identifier: AGPL-3.0-or-later

package grant

import (
	"syscall"
	"testing"
)

// RevokeAll stops on the first file it cannot remove, and returns the grants removed before it, and
// no other. A file its owner made immutable (chflags uchg) is one that unlink refuses, on darwin,
// without root.
func TestRevokeAllStopsOnAFile(t *testing.T) {
	const immutable = 0x2 // UF_IMMUTABLE
	for _, held := range []int{0, 1} {
		s, _ := testStore(t)
		s.OpenDomain("example.org", DefaultPolicy())
		terms := testTerms()
		create(t, s, terms)
		terms.Name = "Deux"
		create(t, s, terms)
		// Removed in the order the store lists them: by creation, then by name, two grants made in
		// different seconds keeping the order they were made in.
		listed, _, _ := s.List()
		a, b := listed[0], listed[1]
		path := s.path([]*Grant{a, b}[held].ID)
		if err := syscall.Chflags(path, immutable); err != nil {
			t.Skip(err)
		}
		t.Cleanup(func() { syscall.Chflags(path, 0) })
		all, err := s.RevokeAll()
		if err == nil || len(all) != held || held == 1 && all[0].ID != a.ID {
			t.Fatalf("held %d: %v %v", held, all, err)
		}
		if left, _, _ := s.List(); len(left) != 2-held {
			t.Fatalf("held %d: left %v", held, left)
		}
	}
}
