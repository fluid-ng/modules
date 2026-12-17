// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"cmp"
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Classic's calendar preferences (ZmCalendarApp: CALENDAR_INITIAL_VIEW, CAL_FIRST_DAY_OF_WEEK,
// CAL_WORKING_HOURS, CAL_REMINDER_WARNING_TIME, CAL_DEFAULT_APPT_DURATION, CAL_DEFAULT_ID,
// CAL_SHOW_DECLINED_MEETINGS, CAL_SHOW_CALENDAR_WEEK).
const (
	prefCalendarView     = "zimbraPrefCalendarInitialView"
	prefCalendarFirstDay = "zimbraPrefCalendarFirstDayOfWeek"
	prefCalendarWork     = "zimbraPrefCalendarWorkingHours"
	prefCalendarReminder = "zimbraPrefCalendarApptReminderWarningTime"
	prefCalendarDuration = "zimbraPrefCalendarDefaultApptDuration"
	prefCalendarDefault  = "zimbraPrefDefaultCalendarId"
	prefCalendarDeclined = "zimbraPrefCalendarShowDeclinedMeetings"
	prefCalendarWeek     = "zimbraPrefShowCalendarWeek"
)

// CalendarPrefs reads them (GetPrefs). What the front does not understand is the server's default
// (zimbra-attrs.xml): Sunday first, Classic's working hours, a reminder 5 minutes before, an hour,
// the calendar 10, declined events shown, no week numbers.
func (s *Store) CalendarPrefs(ctx context.Context) (mail.CalendarPrefs, error) {
	var rep struct {
		Attrs map[string]any `json:"_attrs"`
	}
	var names []any
	for _, n := range []string{prefCalendarView, prefCalendarFirstDay, prefCalendarWork, prefCalendarReminder, prefCalendarDuration, prefCalendarDefault, prefCalendarDeclined, prefCalendarWeek} {
		names = append(names, map[string]any{"name": n})
	}
	if err := s.call(ctx, "GetPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "pref": names}, &rep); err != nil {
		return mail.CalendarPrefs{}, err
	}
	get := func(n string) string { v, _ := rep.Attrs[n].(string); return strings.TrimSpace(v) }
	p := mail.CalendarPrefs{InitialView: mail.ViewOfPref(get(prefCalendarView)), Work: mail.ReadWorkingHours(get(prefCalendarWork)),
		Reminder: 5, Duration: time.Hour, DefaultCalendar: cmp.Or(get(prefCalendarDefault), mail.PrimaryCalendar),
		ShowDeclined: !strings.EqualFold(get(prefCalendarDeclined), "FALSE"), WeekNumbers: strings.EqualFold(get(prefCalendarWeek), "TRUE")}
	if n, err := strconv.Atoi(get(prefCalendarFirstDay)); err == nil && n >= 0 && n <= 6 {
		p.FirstDay = time.Weekday(n)
	}
	if n, err := strconv.Atoi(get(prefCalendarReminder)); err == nil && n >= mail.ReminderAtStart {
		p.Reminder = n
	}
	if d, ok := mail.ReadDuration(get(prefCalendarDuration)); ok {
		p.Duration = d
	}
	return p, nil
}

// WriteCalendarPrefs writes them as Classic does, for it too. The duration goes in minutes, as the
// server's default (60m); Classic reads any unit.
func (s *Store) WriteCalendarPrefs(ctx context.Context, p mail.CalendarPrefs) error {
	flag := map[bool]string{true: "TRUE", false: "FALSE"}
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": map[string]string{
		prefCalendarView:     mail.PrefOfView(p.InitialView),
		prefCalendarFirstDay: strconv.Itoa(int(p.FirstDay)),
		prefCalendarWork:     mail.WorkingHoursValue(p.Work),
		prefCalendarReminder: strconv.Itoa(p.Reminder),
		prefCalendarDuration: strconv.Itoa(int(p.Duration.Minutes())) + "m",
		prefCalendarDefault:  p.DefaultCalendar,
		prefCalendarDeclined: flag[p.ShowDeclined],
		prefCalendarWeek:     flag[p.WeekNumbers]}}, nil)
}
