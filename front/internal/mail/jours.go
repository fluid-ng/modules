// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import "time"

// DayStart is the first instant of a calendar day in a zone. It is not time.Date(y, m, d, 0, 0, 0, 0, loc): where a zone's change
// of hour skips midnight (America/Santiago on 2027-09-05, where the clocks go from 23:59 to 01:00), time.Date gives an instant of the
// day before. The first instant is searched, to the second, among those whose date in the zone is the day's.
func DayStart(y int, m time.Month, d int, loc *time.Location) time.Time {
	want := dayNumber(y, m, d)
	hi := time.Date(y, m, d, 12, 0, 0, 0, loc)
	if dayNumber(hi.In(loc).Date()) != want { // a zone that has no noon that day: take the next instant that is of it
		hi = hi.Add(24 * time.Hour)
	}
	lo := hi.Add(-48 * time.Hour) // before the day began, whatever the change of hour
	for hi.Sub(lo) > time.Second {
		mid := lo.Add(hi.Sub(lo) / 2).Truncate(time.Second)
		if mid.Equal(lo) || mid.Equal(hi) {
			break
		}
		if dayNumber(mid.In(loc).Date()) >= want {
			hi = mid
		} else {
			lo = mid
		}
	}
	return hi.In(loc)
}

func dayNumber(y int, m time.Month, d int) int { return y*10000 + int(m)*100 + d }

// IsDayStart says whether an instant is the first of a calendar day in the zone.
func IsDayStart(t time.Time, loc *time.Location) bool {
	y, m, d := t.In(loc).Date()
	return t.Equal(DayStart(y, m, d, loc))
}

// NextDayStart is the first instant of the day after the one the instant is in, in the zone, on the calendar: not 24 hours later.
func NextDayStart(t time.Time, loc *time.Location) time.Time {
	y, m, d := t.In(loc).Date()
	n := time.Date(y, m, d+1, 12, 0, 0, 0, loc)
	y, m, d = n.Date()
	return DayStart(y, m, d, loc)
}
