// SPDX-License-Identifier: AGPL-3.0-or-later

package grant

import (
	"encoding/binary"
	"testing"
	"time"
)

// slimZone builds, in memory, a time zone as a « slim » database writes it: one transition at the epoch
// and, after it, the rule of the footer (here Europe/Paris's). It does not depend on the machine's zone
// database, which is what the end of a day read in such a zone is tested against.
func slimZone(t *testing.T) *time.Location {
	t.Helper()
	be := binary.BigEndian
	header := func(timecnt, typecnt, charcnt uint32) []byte {
		h := make([]byte, 44)
		copy(h, "TZif2")
		be.PutUint32(h[20:], 0) // isutcnt
		be.PutUint32(h[24:], 0) // isstdcnt
		be.PutUint32(h[28:], 0) // leapcnt
		be.PutUint32(h[32:], timecnt)
		be.PutUint32(h[36:], typecnt)
		be.PutUint32(h[40:], charcnt)
		return h
	}
	var b []byte
	b = append(b, header(0, 1, 1)...) // the first block, which readers of version 2 skip
	b = append(b, make([]byte, 6)...) // one type: offset, dst, abbreviation index
	b = append(b, 0)                  // its abbreviations: one empty
	b = append(b, header(1, 1, 4)...)
	b = binary.BigEndian.AppendUint64(b, 0) // the transition, at the epoch
	b = append(b, 0)                        // to type 0
	ty := make([]byte, 6)
	be.PutUint32(ty, 3600) // CET
	b = append(b, ty...)
	b = append(b, "CET\x00"...)
	b = append(b, "\nCET-1CEST,M3.5.0,M10.5.0/3\n"...)
	z, err := time.LoadLocationFromTZData("Test/Slim", b)
	if err != nil {
		t.Fatal(err)
	}
	return z
}

// A zone read from its rule, after its last transition, can give a ZoneBounds end that is not after the
// instant asked (the end of a year): the end of a day there is found all the same, and does not loop
// for ever. The last day of a leap year and of a year just after, the day before a change of offset.
func TestDayEndInASlimZone(t *testing.T) {
	zone := slimZone(t)
	for _, c := range []struct {
		day  string
		want time.Time
	}{
		{"2012-12-31", time.Date(2012, 12, 31, 23, 0, 0, 0, time.UTC)}, // winter: midnight is 23:00 UTC
		{"2011-12-31", time.Date(2011, 12, 31, 23, 0, 0, 0, time.UTC)},
		{"2012-06-15", time.Date(2012, 6, 15, 22, 0, 0, 0, time.UTC)}, // summer: 22:00 UTC
		{"2012-03-24", time.Date(2012, 3, 24, 23, 0, 0, 0, time.UTC)}, // the day before the change of March
		{"2012-03-25", time.Date(2012, 3, 25, 22, 0, 0, 0, time.UTC)}, // the day of the change
	} {
		day, err := time.Parse(time.DateOnly, c.day)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan time.Time, 1)
		go func() { done <- dayEnd(day, zone) }()
		select {
		case got := <-done:
			if !got.Equal(c.want) {
				t.Errorf("%s: end of the day %v, %v wanted", c.day, got, c.want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: the end of the day is not found (a loop without progress)", c.day)
		}
	}
}
