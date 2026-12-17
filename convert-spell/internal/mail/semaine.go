// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// Classic's calendar preferences that the front follows (Préférences › Agenda): the view the
// calendar opens on, the first day of the week, the working hours. They are the account's: both
// clients read and write the same ones.

// The calendar's views, as the front's addresses name them.
const (
	ViewDay      = "jour"
	ViewWorkWeek = "travail"
	ViewWeek     = "semaine"
	ViewMonth    = "mois"
	ViewList     = "liste"
)

// CalendarViews are the views offered, in the order of Classic's toolbar, with their names.
var CalendarViews = [][2]string{{ViewDay, i18n.Mark("Day|view")}, {ViewWorkWeek, i18n.Mark("Work week")}, {ViewWeek, i18n.Mark("Week|view")},
	{ViewMonth, i18n.Mark("Month|view")}, {ViewList, i18n.Mark("List|view")}}

// viewPrefs are zimbraPrefCalendarInitialView's values (ZmSetting.CAL_DAY…), for the front's views.
var viewPrefs = map[string]string{ViewDay: "day", ViewWorkWeek: "workWeek", ViewWeek: "week", ViewMonth: "month", ViewList: "list"}

// ViewOfPref reads zimbraPrefCalendarInitialView; what it does not know is the week.
func ViewOfPref(v string) string {
	for view, pref := range viewPrefs {
		if pref == v {
			return view
		}
	}
	return ViewWeek
}

// PrefOfView is what Classic reads for a view; "" for one it does not have.
func PrefOfView(view string) string { return viewPrefs[view] }

// WorkDay is a day's working hours, in minutes after midnight.
type WorkDay struct {
	On         bool
	Start, End int
}

// CalendarPrefs are those preferences. Work is indexed by time.Weekday.
type CalendarPrefs struct {
	InitialView string
	FirstDay    time.Weekday
	Work        [7]WorkDay
	// What a new event starts with (zimbraPrefCalendarApptReminderWarningTime, in minutes, see
	// Event.Reminder; zimbraPrefCalendarDefaultApptDuration; zimbraPrefDefaultCalendarId).
	Reminder        int
	Duration        time.Duration
	DefaultCalendar string
	// ShowDeclined keeps the events the account declined in the views
	// (zimbraPrefCalendarShowDeclinedMeetings); WeekNumbers shows the weeks' numbers, ISO 8601, in
	// the small calendar and the month (zimbraPrefShowCalendarWeek).
	ShowDeclined, WeekNumbers bool
}

// DefaultWorkingHours are Classic's (ZmCalendarApp.DEFAULT_WORKING_HOURS): Monday to Friday, from
// 8:00 to 17:00.
const DefaultWorkingHours = "1:N:0800:1700,2:Y:0800:1700,3:Y:0800:1700,4:Y:0800:1700,5:Y:0800:1700,6:Y:0800:1700,7:N:0800:1700"

// DefaultCalendarPrefs are the front's when the account's cannot be read, and the demo's: the week
// from Monday, as the front always showed it, and Classic's working hours.
func DefaultCalendarPrefs() CalendarPrefs {
	return CalendarPrefs{InitialView: ViewWeek, FirstDay: time.Monday, Work: ReadWorkingHours(DefaultWorkingHours),
		Reminder: 15, Duration: time.Hour, DefaultCalendar: PrimaryCalendar, ShowDeclined: true}
}

// ReminderAtStart is the reminder at the time the event starts, as the server's preference has it
// (zimbraPrefCalendarApptReminderWarningTime: -1, and 0 for none). Classic's JavaScript swaps the
// two (ZmCalendarApp.postLoadSetDefaultReminderValue); the front keeps the server's.
const ReminderAtStart = -1

// RemindersOffered are Classic's (ZmCalendarApp.reminderTimeWarningValues), in minutes before.
var RemindersOffered = []int{ReminderAtStart, 0, 1, 5, 10, 15, 30, 45, 60, 120, 180, 240, 300, 1080, 1440, 2880, 4320, 5760, 10080, 20160}

// ReminderLabel says a reminder in words: « Aucun », « Au moment de l’événement » (Classic's
// apptRemindAtEventTime), « 15 min avant »,
// « 2 h avant », « 1 jour avant », « 2 semaines avant ».
func ReminderLabel(l *i18n.Lang, minutes int) string {
	switch {
	case minutes == ReminderAtStart:
		return l.T("At the time of the event")
	case minutes <= 0:
		return l.T("None|reminder")
	case minutes%10080 == 0:
		return l.Nf(minutes/10080, "%d week before", "%d weeks before")
	case minutes%1440 == 0:
		return l.Nf(minutes/1440, "%d day before", "%d days before")
	case minutes%60 == 0:
		return l.Tf("%d h before", minutes/60)
	}
	return l.Tf("%d min before", minutes)
}

// DurationsOffered are Classic's default durations (CAL_DEFAULT_APPT_DURATION).
var DurationsOffered = []time.Duration{30 * time.Minute, time.Hour, 90 * time.Minute, 2 * time.Hour}

// DurationLabel says one: « 30 min », « 1 h », « 1 h 30 ».
func DurationLabel(d time.Duration) string {
	h, m := int(d.Hours()), int(d.Minutes())%60
	switch {
	case h == 0:
		return strconv.Itoa(m) + " min"
	case m == 0:
		return strconv.Itoa(h) + " h"
	}
	return fmt.Sprintf("%d h %02d", h, m)
}

// ReadDuration reads an LDAP duration, as Classic does (ZmSetting D_LDAP_TIME): a number of
// seconds, or of days, hours or minutes followed by d, h or m. False when it is none.
func ReadDuration(v string) (time.Duration, bool) {
	v = strings.ToLower(strings.TrimSpace(v))
	unit := time.Second
	switch {
	case strings.HasSuffix(v, "d"):
		unit, v = 24*time.Hour, strings.TrimSuffix(v, "d")
	case strings.HasSuffix(v, "h"):
		unit, v = time.Hour, strings.TrimSuffix(v, "h")
	case strings.HasSuffix(v, "m"):
		unit, v = time.Minute, strings.TrimSuffix(v, "m")
	case strings.HasSuffix(v, "s"):
		v = strings.TrimSuffix(v, "s")
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0, false
	}
	return time.Duration(n) * unit, true
}

// ReadWorkingHours reads zimbraPrefCalendarWorkingHours: for each day, 1 for Sunday to 7 for
// Saturday, Y or N, then the start and the end as HHMM. A day missing or unreadable keeps
// Classic's default.
func ReadWorkingHours(v string) [7]WorkDay {
	var w [7]WorkDay
	if v != DefaultWorkingHours {
		w = ReadWorkingHours(DefaultWorkingHours)
	}
	for _, entry := range strings.Split(v, ",") {
		f := strings.Split(strings.TrimSpace(entry), ":")
		if len(f) != 4 {
			continue
		}
		day, err := strconv.Atoi(f[0])
		start, okStart := ReadClock(f[2])
		end, okEnd := ReadClock(f[3])
		if err != nil || day < 1 || day > 7 || (f[1] != "Y" && f[1] != "N") || !okStart || !okEnd || start >= end {
			continue
		}
		w[day-1] = WorkDay{On: f[1] == "Y", Start: start, End: end}
	}
	return w
}

// ReadClock reads a time of day, HHMM or HH:MM, in minutes; 24:00 is the end of the day.
func ReadClock(v string) (int, bool) {
	v = strings.Replace(v, ":", "", 1)
	if len(v) != 4 {
		return 0, false
	}
	h, errH := strconv.Atoi(v[:2])
	m, errM := strconv.Atoi(v[2:])
	if errH != nil || errM != nil || h < 0 || m < 0 || m > 59 || h*60+m > 24*60 {
		return 0, false
	}
	return h*60 + m, true
}

// Clock writes minutes after midnight as HH:MM.
func Clock(minutes int) string { return fmt.Sprintf("%02d:%02d", minutes/60, minutes%60) }

// WorkingHoursValue writes them as Classic does: the seven days, Sunday first.
func WorkingHoursValue(w [7]WorkDay) string {
	parts := make([]string, 7)
	for i, d := range w {
		on := "N"
		if d.On {
			on = "Y"
		}
		parts[i] = fmt.Sprintf("%d:%s:%02d%02d:%02d%02d", i+1, on, d.Start/60, d.Start%60, d.End/60, d.End%60)
	}
	return strings.Join(parts, ",")
}

// WeekStart is the first day of t's week, at midnight.
func (p CalendarPrefs) WeekStart(t time.Time) time.Time {
	m := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
	return m.AddDate(0, 0, -((int(t.Weekday()) - int(p.FirstDay) + 7) % 7))
}

// WeekDays are the days of the week in order, from the first.
func (p CalendarPrefs) WeekDays() []time.Weekday {
	out := make([]time.Weekday, 7)
	for i := range out {
		out[i] = (p.FirstDay + time.Weekday(i)) % 7
	}
	return out
}

// Worked says whether the work week shows that day. A week without any worked day shows them all,
// as Classic does (it warns, ZmMsg.emptyWorkingHoursWarning).
func (p CalendarPrefs) Worked(d time.Weekday) bool {
	for _, w := range p.Work {
		if w.On {
			return p.Work[d].On
		}
	}
	return true
}
