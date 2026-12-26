// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func vacationWorld(zone string) func(*fakeCore) {
	return func(f *fakeCore) {
		gestesWorld(f)
		f.Vacation = map[string]any{}
		if zone != "" { // the fake serves the preferences along with the calendars
			withCalendars(f)
			f.Prefs = map[string]any{"id": "singleton", "timeZone": zone}
		}
	}
}

// vacationStore is a logged in store whose core has the response, in the zone: the world is set before the login, which reads the session.
func vacationStore(t *testing.T, zone string) (*Store, *fakeCore, context.Context) {
	t.Helper()
	s, f := newStore(t)
	vacationWorld(zone)(f)
	ctx := ctxFrom("192.0.2.7")
	tok, err := s.Login(ctx, "a@example.org", "right", mail.Device{})
	if err != nil {
		t.Fatal(err)
	}
	return s, f, mail.WithToken(ctx, tok)
}

func inZone(t *testing.T, zone string) *time.Location {
	t.Helper()
	l, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestAbsenceNotOfferedWithoutTheCapability(t *testing.T) {
	s, f, ctx := loggedIn(t)
	gestesWorld(f)
	if _, err := s.Absence(ctx); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("Absence = %v", err)
	}
	if err := s.WriteAbsence(ctx, mail.Absence{Active: true, Message: "x"}); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("WriteAbsence = %v", err)
	}
	if err := s.StopAbsence(ctx); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("StopAbsence = %v", err)
	}
	if !s.PlainAbsence() || !mail.IsIdentityBased(s) {
		t.Error("the core's reply is a message and its dates")
	}
}

func TestAbsenceReadsWholeDaysAndTheLastDayOfAnExclusiveEnd(t *testing.T) {
	s, f, ctx := vacationStore(t, "Europe/Paris")
	f.Vacation["isEnabled"], f.Vacation["textBody"] = true, "En congé"
	f.Vacation["fromDate"], f.Vacation["toDate"] = "2026-12-23T23:00:00Z", "2026-12-31T23:00:00Z" // Paris: 24-12 00:00 to 01-01 00:00
	a, err := s.Absence(ctx)
	if err != nil {
		t.Fatal(err)
	}
	paris := inZone(t, "Europe/Paris")
	if !a.Active || a.Hours || a.Message != "En congé" || !a.Offered || !a.Remind {
		t.Errorf("absence = %+v", a)
	}
	if y, m, d := a.From.In(paris).Date(); y != 2026 || m != 12 || d != 24 {
		t.Errorf("first day = %v", a.From.In(paris))
	}
	if y, m, d := a.To.In(paris).Date(); y != 2026 || m != 12 || d != 31 {
		t.Errorf("last day = %v: the end is exclusive, so it is the day before", a.To.In(paris))
	}
}

func TestAbsenceReadsHoursWhenADateIsNotADayStart(t *testing.T) {
	s, f, ctx := vacationStore(t, "Europe/Paris")
	f.Vacation["fromDate"], f.Vacation["toDate"] = "2026-12-24T16:00:00Z", "2026-12-26T07:30:00Z"
	a, _ := s.Absence(ctx)
	if !a.Hours || !a.From.Equal(time.Date(2026, 12, 24, 16, 0, 0, 0, time.UTC)) || !a.To.Equal(time.Date(2026, 12, 26, 7, 30, 0, 0, time.UTC)) {
		t.Errorf("hours = %+v", a)
	}
	// One date alone.
	delete(f.Vacation, "toDate")
	a, _ = s.Absence(ctx)
	if !a.Hours || !a.To.IsZero() {
		t.Errorf("a start alone at 17:00 is hours: %+v", a)
	}
}

// A zone whose change of hour skips midnight: time.Date puts the day's 00:00 on the day before, the first instant of the day is 01:00.
func TestAbsenceInASkippedMidnightAndAShortDay(t *testing.T) {
	cases := []struct {
		zone             string
		first, last      [3]int
		fromDate, toDate string
	}{
		{"America/Santiago", [3]int{2027, 9, 5}, [3]int{2027, 9, 4}, "2027-09-05T04:00:00Z", "2027-09-05T04:00:00Z"},
		{"Pacific/Auckland", [3]int{2027, 9, 20}, [3]int{2027, 9, 26}, "2027-09-19T12:00:00Z", "2027-09-26T11:00:00Z"},
	}
	for _, c := range cases {
		s, f, ctx := vacationStore(t, c.zone)
		loc := inZone(t, c.zone)
		day := func(d [3]int) time.Time { return mail.DayStart(d[0], time.Month(d[1]), d[2], loc) }
		first, last := day(c.first), day(c.last)
		if err := s.WriteAbsence(ctx, mail.Absence{Active: true, Message: "Absent", From: first, To: last}); err != nil {
			t.Fatalf("%s: %v", c.zone, err)
		}
		if f.Vacation["fromDate"] != c.fromDate || f.Vacation["toDate"] != c.toDate {
			t.Errorf("%s: written %v → %v, want %s → %s", c.zone, f.Vacation["fromDate"], f.Vacation["toDate"], c.fromDate, c.toDate)
		}
		a, err := s.Absence(ctx)
		if err != nil || a.Hours {
			t.Fatalf("%s: read %+v, %v", c.zone, a, err)
		}
		if y, m, d := a.From.In(loc).Date(); [3]int{y, int(m), d} != c.first {
			t.Errorf("%s: first day read %v", c.zone, a.From.In(loc))
		}
		if y, m, d := a.To.In(loc).Date(); [3]int{y, int(m), d} != c.last {
			t.Errorf("%s: last day read %v", c.zone, a.To.In(loc))
		}
	}
}

func TestDayStartIsTheFirstInstantOfTheDay(t *testing.T) {
	loc := inZone(t, "America/Santiago")
	d := mail.DayStart(2027, 9, 5, loc)
	if !d.Equal(time.Date(2027, 9, 5, 4, 0, 0, 0, time.UTC)) || d.In(loc).Hour() != 1 {
		t.Errorf("DayStart = %v", d)
	}
	if mail.IsDayStart(time.Date(2027, 9, 5, 3, 0, 0, 0, time.UTC), loc) {
		t.Error("03:00Z is 23:00 of the day before")
	}
	if got := mail.NextDayStart(time.Date(2027, 9, 4, 12, 0, 0, 0, time.UTC), loc); !got.Equal(d) {
		t.Errorf("NextDayStart = %v", got)
	}
	paris := inZone(t, "Europe/Paris")
	if !mail.IsDayStart(time.Date(2026, 12, 23, 23, 0, 0, 0, time.UTC), paris) || mail.IsDayStart(time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC), paris) {
		t.Error("Paris midnight is 23:00Z in winter")
	}
}

func TestAbsenceWritesOnlyWhatChangedAndTheTextAlone(t *testing.T) {
	s, f, ctx := vacationStore(t, "Europe/Paris")
	f.Vacation["htmlBody"], f.Vacation["subject"] = "<p><b>En congé</b></p>", "Absent"
	paris := inZone(t, "Europe/Paris")
	a := mail.Absence{Active: true, Message: "Ligne 1\r\nLigne 2", From: mail.DayStart(2026, 12, 24, paris), To: mail.DayStart(2026, 12, 31, paris)}
	if err := s.WriteAbsence(ctx, a); err != nil {
		t.Fatal(err)
	}
	u := f.VacationSets[0]["update"].(map[string]any)["singleton"].(map[string]any)
	if u["isEnabled"] != true || u["textBody"] != "Ligne 1\nLigne 2" || u["fromDate"] != "2026-12-23T23:00:00Z" || u["toDate"] != "2026-12-31T23:00:00Z" {
		t.Errorf("update = %v", u)
	}
	if v, has := u["htmlBody"]; !has || v != nil {
		t.Errorf("the formatted body of another client is taken off: %v", u)
	}
	if _, has := u["subject"]; has || f.Vacation["subject"] != "Absent" {
		t.Errorf("the subject is never written: %v", u)
	}
	// The same again, with the line ends the core keeps: nothing to write.
	f.Vacation["textBody"] = "Ligne 1\r\nLigne 2"
	n := len(f.VacationSets)
	if err := s.WriteAbsence(ctx, a); err != nil || len(f.VacationSets) != n {
		t.Errorf("nothing changed: %v, %d calls", err, len(f.VacationSets)-n)
	}
	// One more day on the end: only toDate.
	a.To = mail.DayStart(2027, 1, 2, paris)
	if err := s.WriteAbsence(ctx, a); err != nil {
		t.Fatal(err)
	}
	u = f.VacationSets[len(f.VacationSets)-1]["update"].(map[string]any)["singleton"].(map[string]any)
	if len(u) != 1 || u["toDate"] != "2027-01-02T23:00:00Z" {
		t.Errorf("update = %v", u)
	}
	// Hours are the instants, as given.
	a.Hours = true
	a.From, a.To = time.Date(2026, 12, 24, 17, 0, 0, 0, paris), time.Date(2026, 12, 26, 8, 30, 0, 0, paris)
	if err := s.WriteAbsence(ctx, a); err != nil || f.Vacation["fromDate"] != "2026-12-24T16:00:00Z" || f.Vacation["toDate"] != "2026-12-26T07:30:00Z" {
		t.Errorf("hours: %v %v %v", err, f.Vacation["fromDate"], f.Vacation["toDate"])
	}
	// A round trip gives the same days back.
	a.Hours, a.From, a.To = false, mail.DayStart(2026, 12, 24, paris), mail.DayStart(2026, 12, 31, paris)
	_ = s.WriteAbsence(ctx, a)
	b, _ := s.Absence(ctx)
	if b.Hours || !b.From.Equal(a.From) || !b.To.Equal(a.To) || lines(b.Message) != "Ligne 1\nLigne 2" {
		t.Errorf("read back %+v", b)
	}
}

func TestAbsenceTextBoundIsSaidInOctetsBeforeTheCall(t *testing.T) {
	s, f, ctx := vacationStore(t, "")
	if err := s.WriteAbsence(ctx, mail.Absence{Active: true, Message: strings.Repeat("é", 33000)}); !errors.Is(err, errAbsenceTooLong) || len(f.VacationSets) != 0 {
		t.Errorf("66 000 octets: %v, %d calls", err, len(f.VacationSets))
	}
	if err := s.WriteAbsence(ctx, mail.Absence{Active: true, Message: strings.Repeat("é", 30000)}); err != nil {
		t.Errorf("60 000 octets: %v", err)
	}
	// What the core refuses all the same (a NUL) is said in the front's words.
	if err := s.WriteAbsence(ctx, mail.Absence{Active: true, Message: "a\x00b"}); !errors.Is(err, errAbsenceText) {
		t.Errorf("NUL: %v", err)
	}
}

func TestStopAbsenceOnlyTurnsItOff(t *testing.T) {
	s, f, ctx := vacationStore(t, "")
	f.Vacation["isEnabled"], f.Vacation["textBody"], f.Vacation["fromDate"] = true, "x", "2026-12-24T00:00:00Z"
	if err := s.StopAbsence(ctx); err != nil {
		t.Fatal(err)
	}
	u := f.VacationSets[0]["update"].(map[string]any)["singleton"].(map[string]any)
	if len(u) != 1 || u["isEnabled"] != false || f.Vacation["textBody"] != "x" || f.Vacation["fromDate"] != "2026-12-24T00:00:00Z" {
		t.Errorf("update = %v, state = %v", u, f.Vacation)
	}
	if err := s.StopAbsence(ctx); err != nil || len(f.VacationSets) != 1 {
		t.Errorf("already off: %v", err)
	}
	if err := s.WriteAbsenceReminder(ctx, false); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("the core keeps no choice of reminder: %v", err)
	}
}

func TestInfoReadsTheReplyForTheReminderInOneRequest(t *testing.T) {
	s, f, ctx := vacationStore(t, "")
	f.Vacation["isEnabled"], f.Vacation["fromDate"], f.Vacation["toDate"] = true, "2026-12-01T00:00:00Z", "2026-12-31T00:00:00Z"
	before := len(f.Seen)
	info, err := s.Info(ctx)
	if err != nil || !info.AbsenceOn || !info.AbsenceRemind || !info.AbsenceOffered || info.AbsenceUntil.Format(time.RFC3339) != "2026-12-31T00:00:00Z" {
		t.Fatalf("Info = %+v, %v", info, err)
	}
	api := 0
	for _, x := range f.Seen[before:] {
		if _, ok := x.Body["methodCalls"]; ok {
			api++
		}
	}
	if api != 1 {
		t.Errorf("%d requests: the quota and the reply go together", api)
	}
	if !info.AbsenceReminderDue(time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)) || info.AbsenceReminderDue(time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)) {
		t.Error("the reminder follows the period, its end exclusive")
	}
}

func TestInfoWithoutTheCapabilityOrWithAFailingMethodStillSucceeds(t *testing.T) {
	s, f, ctx := loggedIn(t)
	gestesWorld(f)
	f.Quota = []map[string]any{{"resourceType": "octets", "used": 1234, "hardLimit": 5678}}
	info, err := s.Info(ctx)
	if err != nil || info.AbsenceOn || info.Used != 1234 || info.Quota != 5678 {
		t.Errorf("without the capability: %+v, %v (an unknown capability must not fail the quota)", info, err)
	}
	if n := f.Called["VacationResponse/get"]; n != 0 {
		t.Errorf("a capability the account does not offer is not asked: %d calls", n)
	}
	s2, f2, ctx2 := vacationStore(t, "")
	f2.Quota = []map[string]any{{"resourceType": "octets", "used": 1234, "hardLimit": 5678}}
	f2.Vacation["isEnabled"] = true
	f2.VacationErr = "serverFail"
	info, err = s2.Info(ctx2)
	if err != nil || info.AbsenceOn || info.AbsenceOffered || info.Used != 1234 || info.Quota != 5678 {
		t.Errorf("a method that fails: %+v, %v (the login must not fail for it, nor lose the quota)", info, err)
	}
}

// The reminder follows the core's period, each bound alone (from inclusive, to exclusive): Info's rule is Classic's, both bounds or none,
// so the bound that is lacking is put as far as it goes.
func TestReminderDueWithOneDate(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	day := func(d int) *time.Time { t := time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC); return &t }
	for name, c := range map[string]struct {
		from, to *time.Time
		on       bool
		due      bool
	}{
		"no bounds":     {nil, nil, true, true},
		"start passed":  {day(1), nil, true, true},
		"start to come": {day(20), nil, true, false},
		"end to come":   {nil, day(20), true, true},
		"end passed":    {nil, day(10), true, false},
		"both, within":  {day(1), day(20), true, true},
		"both, before":  {day(16), day(20), true, false},
		"both, after":   {day(1), day(10), true, false},
		"off, within":   {day(1), day(20), false, false},
	} {
		var info mail.Info
		absenceInfo(&info, vacationRow{IsEnabled: c.on, FromDate: c.from, ToDate: c.to})
		if got := info.AbsenceReminderDue(now); got != c.due {
			t.Errorf("%s: %v", name, got)
		}
	}
}
