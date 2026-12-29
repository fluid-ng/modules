// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// An account that has set nothing has the contract's defaults: the week, the language's first day, Monday to Friday from 08:00 to 17:00, an
// hour, the declined events shown, no numbers of weeks. The reminder and the calendar of a new event are the front's own.
func TestTheCalendarSettingsAreReadWithTheirDefaults(t *testing.T) {
	s, _, ctx := prefsWorld(t)
	p, err := s.CalendarPrefs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := mail.DefaultCalendarPrefs()
	want.FirstDay = mail.FirstDayOf(i18n.From(ctx).Code())
	if p != want {
		t.Errorf("CalendarPrefs = %+v, want %+v", p, want)
	}
	if !s.SettingOffered(ctx, mail.CardCalendar) {
		t.Error("the calendar card is not offered by a core that gives its settings")
	}
}

// What the account set is what the views use.
func TestTheCalendarSettingsTheAccountSetAreRead(t *testing.T) {
	s, f, ctx := prefsWorld(t)
	week := prefsWeek()
	week["su"] = map[string]any{"working": true, "start": "10:15", "end": "12:45"}
	week["mo"] = map[string]any{"working": false, "start": "08:00", "end": "17:00"}
	f.Prefs["calendarInitialView"], f.Prefs["calendarFirstDayOfWeek"], f.Prefs["calendarWorkingHours"] = "month", "su", week
	f.Prefs["calendarDefaultDurationMinutes"], f.Prefs["calendarShowDeclined"], f.Prefs["calendarWeekNumbers"] = float64(90), false, true
	p, err := s.CalendarPrefs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if p.InitialView != mail.ViewMonth || p.FirstDay != time.Sunday || p.Duration != 90*time.Minute || p.ShowDeclined || !p.WeekNumbers {
		t.Errorf("CalendarPrefs = %+v", p)
	}
	if p.Work[time.Sunday] != (mail.WorkDay{On: true, Start: 10*60 + 15, End: 12*60 + 45}) || p.Work[time.Monday].On || !p.Work[time.Tuesday].On {
		t.Errorf("the working hours = %+v", p.Work)
	}
	if p.Reminder != 15 || p.DefaultCalendar != mail.PrimaryCalendar {
		t.Errorf("the reminder and the calendar of a new event are the front's own: %+v", p)
	}
}

// A core that does not give the settings leaves the front's defaults to the views, and offers no card; nothing is written.
func TestACoreWithoutTheCalendarSettingsKeepsTheDefaults(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withCalendars(f)
	f.Prefs = map[string]any{"id": "singleton"} // no contract
	p, err := s.CalendarPrefs(ctx)
	want := mail.DefaultCalendarPrefs()
	want.FirstDay = mail.FirstDayOf(i18n.From(ctx).Code())
	if err != nil || p != want {
		t.Errorf("CalendarPrefs = %+v, %v", p, err)
	}
	if s.SettingOffered(ctx, mail.CardCalendar) {
		t.Error("the calendar card is offered by a core that does not give its settings")
	}
	if err := s.WriteCalendarPrefs(ctx, want); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("WriteCalendarPrefs = %v, want not offered", err)
	}
}

// The settings are written whole, in the contract's words, and read back.
func TestTheCalendarSettingsAreWritten(t *testing.T) {
	s, f, ctx := prefsWorld(t)
	p := mail.DefaultCalendarPrefs()
	p.InitialView, p.FirstDay, p.Duration, p.ShowDeclined, p.WeekNumbers = mail.ViewWorkWeek, time.Saturday, 45*time.Minute, false, true
	p.Work[time.Wednesday] = mail.WorkDay{On: false, Start: 9 * 60, End: 13*60 + 30}
	if err := s.WriteCalendarPrefs(ctx, p); err != nil {
		t.Fatal(err)
	}
	patch := f.PrefsSets[len(f.PrefsSets)-1]
	hours, _ := patch["calendarWorkingHours"].(map[string]any)
	if patch["calendarInitialView"] != "workWeek" || patch["calendarFirstDayOfWeek"] != "sa" || patch["calendarDefaultDurationMinutes"] != float64(45) ||
		patch["calendarShowDeclined"] != false || patch["calendarWeekNumbers"] != true || len(hours) != 7 {
		t.Errorf("patch = %+v", patch)
	}
	if hours["we"].(map[string]any)["working"] != false || hours["we"].(map[string]any)["start"] != "09:00" || hours["we"].(map[string]any)["end"] != "13:30" ||
		hours["mo"].(map[string]any)["working"] != true || hours["mo"].(map[string]any)["end"] != "17:00" {
		t.Errorf("working hours = %+v", hours)
	}
	if slices.ContainsFunc(f.PrefsSets, func(m map[string]any) bool { _, ok := m["calendarReminder"]; return ok }) {
		t.Error("the reminder is not a property of the core")
	}
	got, err := s.CalendarPrefs(ctx)
	if err != nil || got.InitialView != p.InitialView || got.FirstDay != time.Saturday || got.Duration != p.Duration || got.Work[time.Wednesday] != p.Work[time.Wednesday] {
		t.Errorf("read back = %+v, %v", got, err)
	}
}

// The first day is the account's only when it is not the language's: the language's is written as null, so that it follows the language.
func TestTheLanguagesFirstDayIsWrittenAsNull(t *testing.T) {
	s, f, ctx := prefsWorld(t)
	f.Prefs["calendarFirstDayOfWeek"] = "sa"
	p := mail.DefaultCalendarPrefs()
	p.FirstDay = mail.FirstDayOf(i18n.From(ctx).Code())
	if err := s.WriteCalendarPrefs(ctx, p); err != nil {
		t.Fatal(err)
	}
	if v, there := f.PrefsSets[len(f.PrefsSets)-1]["calendarFirstDayOfWeek"]; !there || v != nil {
		t.Errorf("calendarFirstDayOfWeek = %v, there: %v; null wanted", v, there)
	}
	if _, kept := f.Prefs["calendarFirstDayOfWeek"]; kept {
		t.Error("null did not put the language's day back")
	}
}

// What the core would refuse is refused before it: a time that is not a quarter of an hour, an end that is not after the start, a length out
// of 15 to 1440 by quarters, a view that is none. Nothing is sent.
func TestTheCalendarSettingsTheCoreWouldRefuseAreRefusedFirst(t *testing.T) {
	for name, change := range map[string]func(*mail.CalendarPrefs){
		"minute":    func(p *mail.CalendarPrefs) { p.Work[time.Monday].Start = 8*60 + 10 },
		"end":       func(p *mail.CalendarPrefs) { p.Work[time.Friday] = mail.WorkDay{On: true, Start: 17 * 60, End: 9 * 60} },
		"midnight":  func(p *mail.CalendarPrefs) { p.Work[time.Friday].End = 24 * 60 },
		"short":     func(p *mail.CalendarPrefs) { p.Duration = 10 * time.Minute },
		"long":      func(p *mail.CalendarPrefs) { p.Duration = 25 * time.Hour },
		"oddlength": func(p *mail.CalendarPrefs) { p.Duration = 50 * time.Minute },
		"view":      func(p *mail.CalendarPrefs) { p.InitialView = "year" },
	} {
		s, f, ctx := prefsWorld(t)
		p := mail.DefaultCalendarPrefs()
		change(&p)
		before := len(f.PrefsSets)
		if err := s.WriteCalendarPrefs(ctx, p); !errors.Is(err, mail.ErrRefused) {
			t.Errorf("%s: WriteCalendarPrefs = %v, want refused", name, err)
		}
		if len(f.PrefsSets) != before {
			t.Errorf("%s: the core was asked", name)
		}
	}
}
