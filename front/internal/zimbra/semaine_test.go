// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func calendarServer(t *testing.T, prefs map[string]any) (*Store, *falseZimbra) {
	t.Helper()
	return mount(t, map[string]func(map[string]any) any{
		"GetPrefs":    fixed(map[string]any{"_attrs": prefs}),
		"ModifyPrefs": fixed(map[string]any{}),
		"GetInfo":     fixed(map[string]any{}),
	})
}

func TestCalendarPrefsRead(t *testing.T) {
	s, _ := calendarServer(t, map[string]any{"zimbraPrefCalendarInitialView": "workWeek", "zimbraPrefCalendarFirstDayOfWeek": "1",
		"zimbraPrefCalendarWorkingHours": "1:N:0800:1700,2:Y:0900:1800,3:Y:0900:1800,4:Y:0900:1800,5:Y:0900:1800,6:Y:0900:1200,7:N:0800:1700"})
	p, err := s.CalendarPrefs(ctxSession)
	if err != nil || p.InitialView != mail.ViewWorkWeek || p.FirstDay != time.Monday || p.Work[time.Friday] != (mail.WorkDay{On: true, Start: 540, End: 720}) {
		t.Errorf("%+v %v", p, err)
	}
	// What the front does not understand: the server's defaults, Sunday and Classic's hours.
	s, _ = calendarServer(t, map[string]any{"zimbraPrefCalendarFirstDayOfWeek": "7", "zimbraPrefCalendarInitialView": "schedule"})
	if p, err := s.CalendarPrefs(ctxSession); err != nil || p.FirstDay != time.Sunday || p.InitialView != mail.ViewWeek || p.Work != mail.ReadWorkingHours("") {
		t.Errorf("par défaut : %+v %v", p, err)
	}
}

func TestCalendarPrefsWrite(t *testing.T) {
	s, f := calendarServer(t, nil)
	p := mail.DefaultCalendarPrefs()
	p.InitialView, p.FirstDay = mail.ViewMonth, time.Saturday
	p.Work[time.Saturday] = mail.WorkDay{On: true, Start: 600, End: 750}
	if err := s.WriteCalendarPrefs(ctxSession, p); err != nil {
		t.Fatal(err)
	}
	attrs := f.last("ModifyPrefs").Body["_attrs"].(map[string]any)
	for k, want := range map[string]string{"zimbraPrefCalendarInitialView": "month", "zimbraPrefCalendarFirstDayOfWeek": "6",
		"zimbraPrefCalendarWorkingHours": "1:N:0800:1700,2:Y:0800:1700,3:Y:0800:1700,4:Y:0800:1700,5:Y:0800:1700,6:Y:0800:1700,7:Y:1000:1230"} {
		if attrs[k] != want {
			t.Errorf("%s : %v, attendu %s", k, attrs[k], want)
		}
	}
}

// What new events start with, and what the views show: read as the server keeps them, written as
// Classic reads them.
func TestCalendarPrefsNewEvents(t *testing.T) {
	s, f := calendarServer(t, map[string]any{"zimbraPrefCalendarApptReminderWarningTime": "-1", "zimbraPrefCalendarDefaultApptDuration": "5400",
		"zimbraPrefDefaultCalendarId": "258", "zimbraPrefCalendarShowDeclinedMeetings": "FALSE", "zimbraPrefShowCalendarWeek": "TRUE"})
	p, err := s.CalendarPrefs(ctxSession)
	if err != nil || p.Reminder != mail.ReminderAtStart || p.Duration != 90*time.Minute || p.DefaultCalendar != "258" || p.ShowDeclined || !p.WeekNumbers {
		t.Errorf("%+v %v", p, err)
	}
	asked := mustJSON(t, f.last("GetPrefs").Body["pref"])
	for _, n := range []string{"zimbraPrefCalendarApptReminderWarningTime", "zimbraPrefCalendarDefaultApptDuration", "zimbraPrefDefaultCalendarId",
		"zimbraPrefCalendarShowDeclinedMeetings", "zimbraPrefShowCalendarWeek"} {
		if !strings.Contains(asked, n) {
			t.Errorf("%s non demandé", n)
		}
	}
	// Absent or unreadable: the server's defaults.
	s, f = calendarServer(t, map[string]any{"zimbraPrefCalendarApptReminderWarningTime": "-7", "zimbraPrefCalendarDefaultApptDuration": "bientôt"})
	if p, _ = s.CalendarPrefs(ctxSession); p.Reminder != 5 || p.Duration != time.Hour || p.DefaultCalendar != mail.PrimaryCalendar || !p.ShowDeclined || p.WeekNumbers {
		t.Errorf("par défaut : %+v", p)
	}
	p = mail.DefaultCalendarPrefs()
	p.Reminder, p.Duration, p.DefaultCalendar, p.ShowDeclined, p.WeekNumbers = 0, 30*time.Minute, "258", false, true
	if err := s.WriteCalendarPrefs(ctxSession, p); err != nil {
		t.Fatal(err)
	}
	attrs := f.last("ModifyPrefs").Body["_attrs"].(map[string]any)
	for k, want := range map[string]string{"zimbraPrefCalendarApptReminderWarningTime": "0", "zimbraPrefCalendarDefaultApptDuration": "30m",
		"zimbraPrefDefaultCalendarId": "258", "zimbraPrefCalendarShowDeclinedMeetings": "FALSE", "zimbraPrefShowCalendarWeek": "TRUE"} {
		if attrs[k] != want {
			t.Errorf("%s : %v, attendu %s", k, attrs[k], want)
		}
	}
}

// A reminder at the time it starts: 0 minutes before, as Classic writes it; read back as such,
// not as none.
func TestEventReminderAtStart(t *testing.T) {
	comp := seriesClassic()
	comp["alarm"] = []any{map[string]any{"action": "DISPLAY", "trigger": []any{map[string]any{"rel": []any{map[string]any{"m": 0, "neg": 1, "related": "START"}}}}}}
	s, _ := mountCalendar(t, map[string]map[string]any{"500-499": comp})
	if e, err := s.Event(ctxSession, "500-499", ""); err != nil || e.Reminder != mail.ReminderAtStart {
		t.Errorf("lecture : %+v %v", e, err)
	}
	for reminder, want := range map[int]string{mail.ReminderAtStart: `{"action":"DISPLAY","trigger":{"rel":{"m":0,"neg":1,"related":"START"}}}`,
		15: `{"action":"DISPLAY","trigger":{"rel":{"m":15,"neg":1,"related":"START"}}}`, 0: ""} {
		c := component(&mail.Event{Title: "x", Reminder: reminder}, time.UTC)
		got, sent := c["alarm"]
		if sent != (want != "") || sent && mustJSON(t, got) != want {
			t.Errorf("%d : %v", reminder, got)
		}
	}
}
