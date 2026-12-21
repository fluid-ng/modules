// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func newCalendar(id, name string, def bool, extra map[string]any) map[string]any {
	c := map[string]any{"id": id, "name": name, "color": "#3366cc", "isVisible": true, "isSubscribed": true, "isDefault": def,
		"includeInAvailability": "all", "timeZone": nil, "myRights": map[string]any{"mayReadItems": true, "mayWriteAll": true, "mayShare": true}}
	for k, v := range extra {
		c[k] = v
	}
	return c
}

// newEvent is an event of the core: a LocalDateTime start in a zone, a duration; extra is added to it.
func newEvent(id, title, start, tz, duration string, calendars []string, extra map[string]any) map[string]any {
	ids := map[string]any{}
	for _, c := range calendars {
		ids[c] = true
	}
	e := map[string]any{"@type": "Event", "id": id, "uid": "uid-" + id, "title": title, "start": start, "duration": duration, "calendarIds": ids,
		"isOrigin": true, "freeBusyStatus": "busy", "privacy": "public", "status": "confirmed"}
	if tz != "" {
		e["timeZone"] = tz
	}
	for k, v := range extra {
		e[k] = v
	}
	return e
}

func withCalendars(f *fakeCore) {
	f.Calendars = []map[string]any{newCalendar("cal-b", "Équipe", false, map[string]any{"color": "#cc3333"}), newCalendar("cal-a", "Agenda", true, nil)}
	f.CalEvents = []map[string]any{
		newEvent("e1", "Réunion", "2026-12-18T10:00:00", "Europe/Paris", "PT1H", []string{"cal-a"}, map[string]any{
			"locations": map[string]any{"l1": map[string]any{"name": "Salle 3"}}, "description": "Ordre du jour"}),
		newEvent("e2", "Congé", "2026-12-19T00:00:00", "", "P2D", []string{"cal-a"}, map[string]any{"showWithoutTime": true}),
		newEvent("e3", "Point d'équipe", "2026-12-18T14:00:00", "Europe/Paris", "PT30M", []string{"cal-b"}, nil),
	}
}

func atTime(y int, m time.Month, d, h, min int, z *time.Location) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, z)
}

func TestCalendarsAreListedLikeClassic(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withCalendars(f)
	f.Calendars[0]["includeInAvailability"] = "none"
	f.Shared = map[string]*fakeShare{"S1": {Name: "bob@example.org", Calendars: []map[string]any{
		newCalendar("bc1", "Bob", true, map[string]any{"isSubscribed": true, "myRights": map[string]any{"mayReadItems": true, "mayWriteAll": true}}),
		newCalendar("bc2", "Projets", false, map[string]any{"isSubscribed": false, "isVisible": false, "myRights": map[string]any{"mayReadItems": true}}),
	}}}
	got, err := s.Calendars(ctx)
	if err != nil || len(got) != 4 {
		t.Fatalf("%+v %v", got, err)
	}
	own, team, bob, projects := got[0], got[1], got[2], got[3]
	if own.ID != mail.PrimaryCalendar || own.Name != "Agenda" || own.View != "appointment" || !own.Ticked || own.RGB != "#3366cc" || own.Share || !own.CanShare {
		t.Errorf("the account's default calendar is « 10 »: %+v", own)
	}
	if team.ID != "cal-b" || !team.NoFreeBusy || team.RGB != "#cc3333" {
		t.Errorf("another calendar of the account: %+v", team)
	}
	if bob.ID != "S1:bc1" || !bob.Share || !bob.Link || bob.Owner != "bob@example.org" || bob.Rights != "rwid" || !bob.Writable() || bob.Remote != "bc1" {
		t.Errorf("a calendar shared with the account: %+v", bob)
	}
	if projects.ID != "S1:bc2" || projects.Link || projects.Ticked || projects.Rights != "r" || projects.Writable() {
		t.Errorf("a shared calendar not subscribed to is listed, not displayed: %+v", projects)
	}
	f.Calendars = nil
	forgetSession(s, ctx)
	if _, err := s.Calendars(ctx); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("a core without calendars: %v", err)
	}
}

func TestTickingAndFreeBusy(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withCalendars(f)
	// The session lists an account that shares calendars when one of them is subscribed to.
	f.Shared = map[string]*fakeShare{"S1": {Name: "bob@example.org", Calendars: []map[string]any{
		newCalendar("bc1", "Bob", true, nil),
		newCalendar("bc2", "Projets", false, map[string]any{"isSubscribed": false, "isVisible": false, "myRights": map[string]any{"mayReadItems": true}})}}}
	if err := s.TickCalendar(ctx, mail.PrimaryCalendar, false); err != nil || f.Calendars[1]["isVisible"] != false {
		t.Errorf("hide: %v %+v", err, f.Calendars[1])
	}
	if err := s.TickCalendar(ctx, "cal-b", true); err != nil || f.Calendars[0]["isVisible"] != true {
		t.Errorf("show: %v", err)
	}
	// The values of a shared calendar are the account's own once it is subscribed to: ticking it does that first.
	if err := s.TickCalendar(ctx, "S1:bc2", true); err != nil {
		t.Fatal(err)
	}
	if sh := f.Shared["S1"].Calendars[1]; sh["isSubscribed"] != true || sh["isVisible"] != true {
		t.Errorf("a shared calendar ticked is subscribed to: %+v", sh)
	}
	if err := s.TickCalendar(ctx, "nope", true); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a calendar that is not there: %v", err)
	}
	if err := s.ExcludeFreeBusy(ctx, "cal-b", true); err != nil || f.Calendars[0]["includeInAvailability"] != "none" {
		t.Errorf("excluded: %v %+v", err, f.Calendars[0])
	}
	if err := s.ExcludeFreeBusy(ctx, "cal-b", false); err != nil || f.Calendars[0]["includeInAvailability"] != "all" {
		t.Errorf("counted again: %v", err)
	}
	if err := s.ExcludeFreeBusy(ctx, "S1:bc2", true); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("a shared calendar is not the account's to leave out: %v", err)
	}
}

func TestTimezoneOfTheAccount(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withCalendars(f)
	// No preference, no zone of the default calendar: the front's server's, by its name (TZ), else UTC; never time.Local.
	t.Setenv("TZ", "")
	if z := s.Timezone(ctx); z != time.UTC {
		t.Errorf("no zone: %v", z)
	}
	forgetSession(s, ctx)
	t.Setenv("TZ", "Europe/Paris")
	if z := s.Timezone(ctx); z.String() != "Europe/Paris" {
		t.Errorf("the server's zone, by its name: %v", z)
	}
	forgetSession(s, ctx)
	t.Setenv("TZ", "Local")
	if z := s.Timezone(ctx); z != time.UTC {
		t.Errorf("a zone with no name of the database: %v", z)
	}
	forgetSession(s, ctx)
	forgetSession(s, ctx)
	f.Calendars[1]["timeZone"] = "Europe/Paris"
	if z := s.Timezone(ctx); z.String() != "Europe/Paris" {
		t.Errorf("the default calendar's: %v", z)
	}
	forgetSession(s, ctx)
	f.Prefs = map[string]any{"id": "singleton", "timeZone": "America/New_York"}
	if z := s.Timezone(ctx); z.String() != "America/New_York" {
		t.Errorf("the preference wins: %v", z)
	}
	n := f.Called["Preferences/get"]
	s.Timezone(ctx)
	if f.Called["Preferences/get"] != n {
		t.Error("the zone is read once for the session")
	}
}

func TestEventsOfAWindow(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withCalendars(f)
	f.Prefs = map[string]any{"id": "singleton", "timeZone": "Europe/Paris"}
	cals, _ := s.Calendars(ctx)
	z, _ := time.LoadLocation("Europe/Paris")
	got, err := s.Events(ctx, cals, atTime(2026, 12, 18, 0, 0, z), atTime(2026, 12, 21, 0, 0, z))
	if err != nil || len(got) != 3 {
		t.Fatalf("%+v %v", got, err)
	}
	// By start: the meeting at 10:00, the team's at 14:00, the leave of two days from the 19th.
	m, p, c := got[0], got[1], got[2]
	if m.Title != "Réunion" || !m.Start.Equal(atTime(2026, 12, 18, 10, 0, z)) || !m.End.Equal(atTime(2026, 12, 18, 11, 0, z)) || m.Location != "Salle 3" ||
		m.Description != "Ordre du jour" || m.CalendarID != mail.PrimaryCalendar || m.ID != "e1" || m.UID != "uid-e1" || m.Recurring || !m.Organizer || m.Availability != "B" {
		t.Errorf("a meeting: %+v", m)
	}
	if p.Title != "Point d'équipe" || p.CalendarID != "cal-b" || p.RGB != "#cc3333" {
		t.Errorf("another calendar's: %+v", p)
	}
	if !c.WholeDay || !c.Start.Equal(atTime(2026, 12, 19, 0, 0, z)) || !c.End.Equal(atTime(2026, 12, 21, 0, 0, z)) {
		t.Errorf("a leave of two days: %+v %v", c, c.End)
	}
	// An event that ends when the window starts is not in it; one that starts when it ends neither.
	got, _ = s.Events(ctx, cals, atTime(2026, 12, 18, 11, 0, z), atTime(2026, 12, 18, 14, 0, z))
	if len(got) != 0 {
		t.Errorf("the edges of a window: %+v", got)
	}
	// Only the calendars asked for.
	got, _ = s.Events(ctx, cals[:1], atTime(2026, 12, 18, 0, 0, z), atTime(2026, 12, 21, 0, 0, z))
	if len(got) != 2 {
		t.Errorf("one calendar: %d", len(got))
	}
	// What was asked of the core: one calendar a query, the zone of the account, the occurrences expanded.
	q := f.Queries[0]
	if q["expandRecurrences"] != true || q["timeZone"] != "Europe/Paris" || jobj(q["filter"])["inCalendar"] == nil || jobj(q["filter"])["after"] != "2026-12-18T00:00:00" {
		t.Errorf("the query: %+v", q)
	}
}

func TestEventsAcrossAChangeOfTime(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withCalendars(f)
	f.Prefs = map[string]any{"id": "singleton", "timeZone": "Europe/Paris"}
	f.CalEvents = []map[string]any{newEvent("w", "Hebdo", "2026-03-19T10:00:00", "Europe/Paris", "PT1H", []string{"cal-a"},
		map[string]any{"recurrenceRule": map[string]any{"frequency": "weekly", "count": float64(4)}})}
	cals, _ := s.Calendars(ctx)
	z, _ := time.LoadLocation("Europe/Paris")
	got, err := s.Events(ctx, cals[:1], atTime(2026, 3, 1, 0, 0, z), atTime(2026, 5, 1, 0, 0, z))
	if err != nil || len(got) != 4 {
		t.Fatalf("%+v %v", got, err)
	}
	// The clock stays at 10:00 in Paris when summer time starts, the 29th of March: the instant moves.
	for i, e := range got {
		if e.Start.Hour() != 10 || e.Start.Minute() != 0 || !e.Recurring || e.ID != "w" || e.Occurrence == "" {
			t.Errorf("%d: %+v", i, e)
		}
	}
	if got[0].Occurrence != "20260319T100000" || got[2].Occurrence != "20260402T100000" {
		t.Errorf("the key of a date: %q %q", got[0].Occurrence, got[2].Occurrence)
	}
	if got[1].Start.UTC().Hour() != 9 || got[2].Start.UTC().Hour() != 8 {
		t.Errorf("the instant: %v %v", got[1].Start.UTC(), got[2].Start.UTC())
	}
	// A window across the change: the 29th at 00:30 (in winter time) to 03:30, read in the zone of the account.
	got, _ = s.Events(ctx, cals[:1], atTime(2026, 3, 26, 9, 59, z), atTime(2026, 3, 26, 10, 1, z))
	if len(got) != 1 {
		t.Errorf("the edge of a window: %+v", got)
	}
}

func TestMoreOccurrencesThanTheCoreGivesAtOnce(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withCalendars(f)
	f.Prefs = map[string]any{"id": "singleton", "timeZone": "Europe/Paris"}
	f.CalEvents = []map[string]any{
		newEvent("d", "Chaque jour", "2026-01-01T09:00:00", "Europe/Paris", "PT15M", []string{"cal-a"}, map[string]any{"recurrenceRule": map[string]any{"frequency": "daily"}}),
		newEvent("d2", "Le soir", "2026-01-01T18:00:00", "Europe/Paris", "PT15M", []string{"cal-a"}, map[string]any{"recurrenceRule": map[string]any{"frequency": "daily"}})}
	cals, _ := s.Calendars(ctx)
	z, _ := time.LoadLocation("Europe/Paris")
	// 700 days: two windows (the core expands 400 days at most), and more than 500 occurrences in each: pages of the most the core gives in
	// a get (500, the session's).
	f.Queries = nil
	got, err := s.Events(ctx, cals[:1], atTime(2026, 1, 1, 0, 0, z), atTime(2027, 12, 2, 0, 0, z))
	if err != nil || len(got) != 1400 {
		t.Fatalf("%d %v", len(got), err)
	}
	for i := 1; i < len(got); i++ {
		if got[i].Start.Before(got[i-1].Start) || (got[i].ID == got[i-1].ID && got[i].Occurrence == got[i-1].Occurrence) {
			t.Fatalf("not in order or doubled at %d", i)
		}
	}
	for _, q := range f.Queries {
		if l, _ := q["limit"].(float64); l < 1 || int(l) > f.maxGet() {
			t.Errorf("a query without a limit the get can take: %+v", q)
		}
	}
	if len(f.Queries) != 4 {
		t.Errorf("windows and pages: %d queries", len(f.Queries))
	}
}

func TestBusyDaysOfAMonth(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withCalendars(f)
	f.Prefs = map[string]any{"id": "singleton", "timeZone": "Europe/Paris"}
	cals, _ := s.Calendars(ctx)
	z, _ := time.LoadLocation("Europe/Paris")
	got, err := s.BusyDays(ctx, cals, atTime(2026, 12, 1, 0, 0, z), atTime(2027, 1, 1, 0, 0, z))
	if err != nil || len(got) != 3 || !got["2026-12-18"] || !got["2026-12-19"] || !got["2026-12-20"] || got["2026-12-21"] {
		t.Errorf("%v %v", got, err)
	}
}

func TestOneEventAndOneDate(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withCalendars(f)
	f.Prefs = map[string]any{"id": "singleton", "timeZone": "Europe/Paris"}
	f.CalEvents = append(f.CalEvents, newEvent("r", "Cours", "2026-12-16T18:00:00", "Europe/Paris", "PT2H", []string{"cal-a"}, map[string]any{
		"organizerCalendarAddress": "mailto:prof@example.org", "isOrigin": false,
		"recurrenceRule": map[string]any{"frequency": "weekly", "interval": float64(2), "byDay": []any{map[string]any{"day": "mo"}, map[string]any{"day": "we"}}, "until": "2027-02-01T00:00:00"},
		"participants": map[string]any{
			"p1": map[string]any{"name": "Pat Prof", "email": "prof@example.org", "calendarAddress": "mailto:prof@example.org", "isOwner": true, "role": "chair", "participationStatus": "accepted"},
			"p2": map[string]any{"name": "Moi", "email": "A@example.org", "role": "required", "participationStatus": "tentative"},
			"p3": map[string]any{"name": "Salle", "email": "salle@example.org", "kind": "location", "role": "required", "participationStatus": "accepted"},
			"p4": map[string]any{"name": "Zoé", "email": "zoe@example.org", "role": "optional", "participationStatus": "needs-action"},
		},
		"freeBusyStatus": "free", "privacy": "private",
		"alerts": map[string]any{"a1": map[string]any{"trigger": map[string]any{"@type": "OffsetTrigger", "offset": "-PT15M", "relativeTo": "start"}}}}))
	z, _ := time.LoadLocation("Europe/Paris")
	e, err := s.Event(ctx, "r", "")
	if err != nil {
		t.Fatal(err)
	}
	if !e.Recurring || e.Frequence != "WEE" || e.Interval != 2 || !slices.Equal(e.Days, []string{"MO", "WE"}) || !e.EndSeries.Equal(atTime(2027, 2, 1, 0, 0, z)) || e.Occurrence != "" {
		t.Errorf("the series: %+v", e)
	}
	if e.Organizer || e.OrganizerEmail != "prof@example.org" || e.OrganizerName != "Pat Prof" || e.Response != mail.ResponseProvisional || !e.Invite() {
		t.Errorf("an invitation: %+v", e)
	}
	if len(e.Participants) != 3 || e.Participants[2].Email != "zoe@example.org" || !e.Participants[2].Optional || e.Participants[0].Resource != "" || e.Participants[1].Resource != "Location" {
		t.Errorf("the others: %+v", e.Participants)
	}
	if e.Availability != "F" || !e.Private || e.Reminder != 15 || e.CalendarID != mail.PrimaryCalendar || !e.Guests {
		t.Errorf("the rest: %+v", e)
	}
	// One date of the series: its own fields, and the series' rule.
	d, err := s.Event(ctx, "r", "20261230T180000")
	if err != nil || d.Occurrence != "20261230T180000" || d.ID != "r" || !d.Start.Equal(atTime(2026, 12, 30, 18, 0, z)) || d.Frequence != "WEE" || !d.Recurring {
		t.Errorf("a date: %+v %v", d, err)
	}
	for _, bad := range []string{"2026-12-30T18:00:00", "x", "20261231T180000"} {
		if _, err := s.Event(ctx, "r", bad); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if _, err := s.Event(ctx, "nope", ""); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("an event that is not there: %v", err)
	}
}

func TestEventOfASharedCalendar(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withCalendars(f)
	f.Prefs = map[string]any{"id": "singleton", "timeZone": "Europe/Paris"}
	f.Shared = map[string]*fakeShare{"S1": {Name: "bob@example.org",
		Calendars: []map[string]any{newCalendar("bc1", "Bob", true, map[string]any{"myRights": map[string]any{"mayReadItems": true}})},
		CalEvents: []map[string]any{newEvent("be", "Chez Bob", "2026-12-18T20:00:00", "Europe/Paris", "PT2H", []string{"bc1"}, map[string]any{"isOrigin": true})}}}
	cals, _ := s.Calendars(ctx)
	z, _ := time.LoadLocation("Europe/Paris")
	got, err := s.Events(ctx, cals, atTime(2026, 12, 18, 0, 0, z), atTime(2026, 12, 19, 0, 0, z))
	if err != nil || len(got) != 3 {
		t.Fatalf("%+v %v", got, err)
	}
	var shared mail.Event
	for _, e := range got {
		if e.Title == "Chez Bob" {
			shared = e
		}
	}
	if shared.ID != "S1:be" || shared.CalendarID != "S1:bc1" {
		t.Errorf("an event of a share goes by its account: %+v", shared)
	}
	e, err := s.Event(ctx, "S1:be", "")
	if err != nil || e.Title != "Chez Bob" || e.CalendarID != "S1:bc1" || e.ID != "S1:be" {
		t.Errorf("%+v %v", e, err)
	}
	if _, err := s.Event(ctx, "S9:be", ""); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("an account that does not share: %v", err)
	}
}

func TestDurationsAndDescriptions(t *testing.T) {
	base := time.Date(2026, 3, 28, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		d    string
		want time.Time
	}{{"PT1H30M", base.Add(90 * time.Minute)}, {"P1D", base.AddDate(0, 0, 1)}, {"P1W", base.AddDate(0, 0, 7)}, {"P1DT2H", base.AddDate(0, 0, 1).Add(2 * time.Hour)},
		{"-PT15M", base.Add(-15 * time.Minute)}, {"PT0S", base}} {
		if got, ok := addDuration(base, c.d); !ok || !got.Equal(c.want) {
			t.Errorf("%s: %v %v", c.d, got, ok)
		}
	}
	for _, bad := range []string{"", "P", "1H", "PT", "PTH", "P1H"} {
		if _, ok := addDuration(base, bad); ok {
			t.Errorf("%q is no duration", bad)
		}
	}
	if got := textOfHTML("<p>Bonjour<br>&amp; bienvenue</p><p>Fin</p>"); got != "Bonjour\n& bienvenue\nFin" {
		t.Errorf("%q", got)
	}
	// A description in HTML is read as text.
	e := coreEvent{ID: "x", Title: "t", Start: "2026-01-01T10:00:00", Duration: "PT1H", Description: "<b>Gras</b>", DescriptionType: "text/html"}
	if ev, ok := e.frontEvent(time.UTC, true, "10", nil); !ok || ev.Description != "Gras" || fmt.Sprint(ev.End.Sub(ev.Start)) != "1h0m0s" {
		t.Errorf("%+v", ev)
	}
	if strings.Contains(zoneName(time.Local), "Local") || zoneName(nil) != "UTC" {
		t.Error("a zone the core does not know is UTC")
	}
}

func TestCalendarPrefsFollowTheLanguage(t *testing.T) {
	s, f, ctx := loggedIn(t)
	if _, err := s.CalendarPrefs(ctx); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("a core without calendars: %v", err)
	}
	withCalendars(f)
	forgetSession(s, ctx)
	for _, c := range []struct {
		lang string
		want time.Weekday
	}{{"fr", time.Monday}, {"en", time.Sunday}} {
		l, _ := i18n.Lookup(c.lang)
		p, err := s.CalendarPrefs(i18n.With(ctx, l))
		if err != nil || p.FirstDay != c.want || p.InitialView != mail.ViewWeek || p.DefaultCalendar != mail.PrimaryCalendar {
			t.Errorf("%s: %+v %v", c.lang, p, err)
		}
	}
}

// An account with no time zone (as every account made at the core) is read in the front's server's zone, named to the core: the window of
// a week, and a time with no zone, are in that zone together. A front in Europe/Paris, an event of Paris on Monday from 00:00 to 00:45 and a
// floating one at 09:00: the week of that Monday shows them at 00:00 and 09:00, and the day is busy.
func TestAccountWithoutAZoneIsReadInTheFrontsZone(t *testing.T) {
	paris, _ := time.LoadLocation("Europe/Paris")
	t.Setenv("TZ", "Europe/Paris") // the front's server is in Paris: time.Local is not touched, the zone of the server is named by TZ
	s, f, ctx := loggedIn(t)
	withCalendars(f)
	f.Prefs = map[string]any{"id": "singleton", "timeZone": nil}
	f.CalEvents = []map[string]any{
		newEvent("night", "Nuit", "2026-12-21T00:00:00", "Europe/Paris", "PT45M", []string{"cal-a"}, nil),
		newEvent("float", "Flottant", "2026-12-21T09:00:00", "", "PT1H", []string{"cal-a"}, nil),
	}
	cals, _ := s.Calendars(ctx)
	got, err := s.Events(ctx, cals[:1], atTime(2026, 12, 21, 0, 0, paris), atTime(2026, 12, 28, 0, 0, paris))
	if err != nil || len(got) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	if !got[0].Start.Equal(atTime(2026, 12, 21, 0, 0, paris)) || !got[1].Start.Equal(atTime(2026, 12, 21, 9, 0, paris)) || got[1].Start.Hour() != 9 {
		t.Errorf("the times: %v %v", got[0].Start, got[1].Start)
	}
	if d, _ := s.BusyDays(ctx, cals[:1], atTime(2026, 12, 21, 0, 0, paris), atTime(2026, 12, 22, 0, 0, paris)); !d["2026-12-21"] {
		t.Errorf("the day is busy: %v", d)
	}
	if z := f.Queries[0]["timeZone"]; z != "Europe/Paris" {
		t.Errorf("the zone told to the core: %v", z)
	}
}

// A zone that comes of an error is not kept: the next call asks the core again.
func TestAZoneOfAnErrorIsNotKept(t *testing.T) {
	t.Setenv("TZ", "")
	s, f, ctx := loggedIn(t)
	withCalendars(f)
	f.Prefs = map[string]any{"id": "singleton", "timeZone": "Europe/Paris"}
	f.PrefsFail = true
	if z := s.Timezone(ctx); z != time.UTC {
		t.Errorf("the core cannot say: %v", z)
	}
	f.PrefsFail = false
	if z := s.Timezone(ctx); z.String() != "Europe/Paris" {
		t.Errorf("asked again: %v", z)
	}
}

func TestTimezoneIsKeptAtTheCore(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withCalendars(f)
	f.Prefs = map[string]any{"id": "singleton", "timeZone": nil}
	if id, err := s.TimezoneID(ctx); err != nil || id != "" {
		t.Errorf("none: %q %v", id, err)
	}
	if err := s.WriteTimezone(ctx, "Europe/Paris"); err != nil || f.Prefs["timeZone"] != "Europe/Paris" {
		t.Fatalf("%v %+v", err, f.Prefs)
	}
	if z := s.Timezone(ctx); z.String() != "Europe/Paris" {
		t.Errorf("read again after a write: %v", z)
	}
	if id, _ := s.TimezoneID(ctx); id != "Europe/Paris" {
		t.Errorf("%q", id)
	}
	for _, bad := range []string{"", "Local", "Mars/Olympus"} {
		if err := s.WriteTimezone(ctx, bad); !errors.Is(err, mail.ErrRefused) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	f.Prefs = nil
	forgetSession(s, ctx)
	if _, err := s.TimezoneID(ctx); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("a core without preferences: %v", err)
	}
}

// An occurrence at the joint of two windows is given once; and a core that gives fewer ids than were asked (it says its limit) is read
// in pages of that size.
func TestJointOfWindowsAndAClampedLimit(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withCalendars(f)
	f.Prefs = map[string]any{"id": "singleton", "timeZone": "Europe/Paris"}
	paris, _ := time.LoadLocation("Europe/Paris")
	f.CalEvents = []map[string]any{
		newEvent("joint", "Passage", "2026-12-26T23:30:00", "Europe/Paris", "PT1H", []string{"cal-a"}, nil),
		newEvent("d", "Chaque jour", "2026-01-01T09:00:00", "Europe/Paris", "PT15M", []string{"cal-a"}, map[string]any{"recurrenceRule": map[string]any{"frequency": "daily", "count": float64(250)}}),
	}
	cals, _ := s.Calendars(ctx)
	got, err := s.Events(ctx, cals[:1], atTime(2026, 1, 1, 0, 0, paris), atTime(2027, 2, 5, 0, 0, paris))
	if err != nil || len(got) != 251 {
		t.Fatalf("%d %v", len(got), err)
	}
	f.QueryClamp = 100
	f.Queries = nil
	got, err = s.Events(ctx, cals[:1], atTime(2026, 1, 1, 0, 0, paris), atTime(2026, 12, 1, 0, 0, paris))
	if err != nil || len(got) != 250 || len(f.Queries) != 3 {
		t.Errorf("%d %v, %d queries", len(got), err, len(f.Queries))
	}
}

// The days of an event are told by dates, from noon: in Santiago summer time starts at midnight, the 6th of September, where there is no
// midnight; an event of that morning marks that day and no other.
func TestBusyDaysWhereMidnightDoesNotExist(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withCalendars(f)
	f.Prefs = map[string]any{"id": "singleton", "timeZone": "America/Santiago"}
	f.CalEvents = []map[string]any{newEvent("m", "Matin", "2026-09-06T10:00:00", "America/Santiago", "PT1H", []string{"cal-a"}, nil)}
	z, _ := time.LoadLocation("America/Santiago")
	cals, _ := s.Calendars(ctx)
	got, err := s.BusyDays(ctx, cals[:1], atTime(2026, 9, 5, 12, 0, z), atTime(2026, 9, 7, 12, 0, z))
	if err != nil || len(got) != 1 || !got["2026-09-06"] {
		t.Errorf("%v %v", got, err)
	}
}
