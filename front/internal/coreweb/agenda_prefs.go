// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The calendar settings the core keeps in its Preferences (the contract: calendarInitialView, calendarFirstDayOfWeek,
// calendarWorkingHours, calendarDefaultDurationMinutes, calendarShowDeclined, calendarWeekNumbers). The core keeps them and applies none:
// the views do. It keeps neither the reminder nor the calendar of a new event: the page does not offer them (UnofferedCalendarNewEvent).

// weekdayCodes are the names of the days in RFC 8984 (4.3.3.1), by time.Weekday.
var weekdayCodes = [7]string{"su", "mo", "tu", "we", "th", "fr", "sa"}

// workingDayRow is a day of calendarWorkingHours.
type workingDayRow struct {
	Working bool   `json:"working"`
	Start   string `json:"start"`
	End     string `json:"end"`
}

// calendarSettingNames are those the core must give for the calendar's card: the first day is null while it is the language's, so it is
// not asked.
var calendarSettingNames = []string{"calendarInitialView", "calendarWorkingHours", "calendarDefaultDurationMinutes", "calendarShowDeclined", "calendarWeekNumbers"}

// calendar is the calendar's settings as the account keeps them, and whether the core gave them. What it does not keep, or does not
// give, is the front's default.
func (p prefsRow) calendar(code string) (mail.CalendarPrefs, bool) {
	out := mail.DefaultCalendarPrefs()
	out.FirstDay = mail.FirstDayOf(code)
	if !p.has(calendarSettingNames...) {
		return out, false
	}
	out.InitialView = mail.ViewOfPref(*p.CalendarInitialView)
	if p.CalendarFirstDayOfWeek != nil {
		for d, c := range weekdayCodes {
			if c == *p.CalendarFirstDayOfWeek {
				out.FirstDay = time.Weekday(d)
			}
		}
	}
	for d, c := range weekdayCodes {
		row, ok := p.CalendarWorkingHours[c]
		start, okStart := mail.ReadClock(row.Start)
		end, okEnd := mail.ReadClock(row.End)
		if ok && okStart && okEnd {
			out.Work[d] = mail.WorkDay{On: row.Working, Start: start, End: end}
		}
	}
	out.Duration = time.Duration(*p.CalendarDefaultDurationMinutes) * time.Minute
	out.ShowDeclined, out.WeekNumbers = *p.CalendarShowDeclined, *p.CalendarWeekNumbers
	return out, true
}

// calendarPrefs reads them. A core that does not give them, or does not answer, leaves the front's default: the views stay as they were.
func (s *Store) calendarPrefs(ctx context.Context) mail.CalendarPrefs {
	code := i18n.From(ctx).Code()
	p, offered, err := s.prefsFor(ctx)
	if err != nil || !offered {
		out := mail.DefaultCalendarPrefs()
		out.FirstDay = mail.FirstDayOf(code)
		return out
	}
	out, _ := p.calendar(code)
	return out
}

// quarter says whether a time of the day is one the core takes: a quarter of an hour, up to 23:45.
func quarter(minutes int) bool { return minutes >= 0 && minutes <= 23*60+45 && minutes%15 == 0 }

// WriteCalendarPrefs sets them. The first day is written as null while it is the language's, so that it follows the language. The core
// takes a quarter of an hour, a start before its end, a length of 15 to 1440 minutes by quarters: the front refuses what it would refuse.
func (s *Store) WriteCalendarPrefs(ctx context.Context, p mail.CalendarPrefs) error {
	minutes := int(p.Duration / time.Minute)
	if mail.PrefOfView(p.InitialView) == "" || p.FirstDay < time.Sunday || p.FirstDay > time.Saturday ||
		p.Duration%time.Minute != 0 || minutes < 15 || minutes > 1440 || minutes%15 != 0 {
		return mail.ErrRefused
	}
	hours := map[string]any{}
	for d, c := range weekdayCodes {
		w := p.Work[d]
		if !quarter(w.Start) || !quarter(w.End) || w.Start >= w.End {
			return mail.ErrRefused
		}
		hours[c] = map[string]any{"working": w.On, "start": mail.Clock(w.Start), "end": mail.Clock(w.End)}
	}
	var first any
	if p.FirstDay != mail.FirstDayOf(i18n.From(ctx).Code()) {
		first = weekdayCodes[p.FirstDay]
	}
	return s.writePref(ctx, map[string]any{"calendarInitialView": mail.PrefOfView(p.InitialView), "calendarFirstDayOfWeek": first,
		"calendarWorkingHours": hours, "calendarDefaultDurationMinutes": minutes, "calendarShowDeclined": p.ShowDeclined,
		"calendarWeekNumbers": p.WeekNumbers}, calendarSettingNames...)
}
