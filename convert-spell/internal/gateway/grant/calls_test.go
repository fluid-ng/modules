// SPDX-License-Identifier: AGPL-3.0-or-later

package grant

import (
	"bytes"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"testing"
	"time"
)

// month is n days of one call each, from start.
func month(n int) []DayCalls {
	var out []DayCalls
	for i := range n {
		out = append(out, DayCalls{start.AddDate(0, 0, i).Format(time.DateOnly), 1})
	}
	return out
}

// A file whose counts are not as a gateway that counts writes them is not read.
func TestCallsReadStrictly(t *testing.T) {
	for _, calls := range [][]DayCalls{nil, {{"2026-11-14", 1}}, {{"2026-11-14", maxDayCalls}}, month(callDays)} {
		if !callsValid(calls) {
			t.Errorf("refused: %+v", calls)
		}
	}
	bad := [][]DayCalls{
		{{"2026-11-14", 0}}, {{"2026-11-14", -1}}, {{"2026-11-14", maxDayCalls + 1}},
		{{"2026-11-15", 1}, {"2026-11-14", 1}}, {{"2026-11-14", 1}, {"2026-11-14", 2}},
		{{"2026-11-4", 1}}, {{"14/11/2026", 1}}, {{"2026-02-30", 1}}, {{"", 1}}, month(callDays + 1),
	}
	s, _ := testStore(t)
	for i, calls := range bad {
		if callsValid(calls) {
			t.Errorf("taken: %+v", calls)
		}
		_, g := create(t, s, func() Terms { tr := testTerms(); tr.Name = fmt.Sprint("n", i); return tr }())
		g.Calls = calls
		if err := s.save(g); err == nil || errors.Is(err, ErrCorrupt) {
			t.Errorf("%+v saved: %v", calls, err)
		}
		// Written all the same, past save: the reader refuses it.
		data, err := g.encode()
		if err != nil {
			t.Fatal(err)
		}
		if err := s.write(grantFile(g.ID), data); err != nil {
			t.Fatal(err)
		}
		if _, err := s.load(g.ID); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%+v read: %v", calls, err)
		}
	}
}

// This gateway does not count, but a later one does: the counts of a file are read, and written back
// as they are when the file is written again (Touch, MarkDead). Any other field it does not know
// still makes the file corrupt.
func TestCallsKeptThroughWrites(t *testing.T) {
	s, c := testStore(t)
	_, g := create(t, s, testTerms())
	written := []DayCalls{{"2026-11-13", 4}, {"2026-11-14", 2}}
	g.Calls = written
	if err := s.save(g); err != nil {
		t.Fatal(err)
	}
	c.t = start.Add(time.Hour)
	if err := s.Touch(g.ID, netip.MustParseAddr("192.0.2.1")); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkDead(g.ID, DeadRefused); err != nil {
		t.Fatal(err)
	}
	r, err := s.load(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.LastFrom != "192.0.2.1" || r.Dead != DeadRefused || !slices.Equal(r.Calls, written) {
		t.Fatalf("%+v", r)
	}
	raw, err := s.readSmall(grantFile(g.ID))
	if err != nil {
		t.Fatal(err)
	}
	other := bytes.Replace(raw, []byte(`"calls"`), []byte(`"appels"`), 1)
	if err := s.write(grantFile(g.ID), other); err != nil {
		t.Fatal(err)
	}
	if _, err := s.load(g.ID); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("a field it does not know read: %v", err)
	}
}
