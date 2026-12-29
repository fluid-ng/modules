// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func paris(t *testing.T) *time.Location {
	t.Helper()
	z, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	return z
}

// lastUpdate is the patch the front sent last to CalendarEvent/set for an id.
func lastUpdate(f *fakeCore, id string) map[string]any {
	for i := len(f.Sets) - 1; i >= 0; i-- {
		if u := jobj(jobj(f.Sets[i])["update"]); u != nil {
			if p, ok := u[id].(map[string]any); ok {
				return p
			}
		}
	}
	return nil
}

func withWrites(t *testing.T) (*Store, *fakeCore, context.Context) {
	t.Helper()
	s, f, ctx := loggedIn(t)
	withCalendars(f)
	f.Prefs = map[string]any{"id": "singleton", "timeZone": "Europe/Paris"}
	return s, f, ctx
}

func TestCreateAnEvent(t *testing.T) {
	s, f, ctx := withWrites(t)
	z := paris(t)
	e := mail.Event{Title: "Dîner", Location: "Chez Zoé", Description: "Apporter du vin", Start: atTime(2027, 1, 8, 20, 0, z), End: atTime(2027, 1, 8, 22, 30, z),
		Availability: "B", Reminder: 30, Private: true, CalendarID: mail.PrimaryCalendar, OrganizerEmail: "a@example.org", OrganizerName: "A",
		Participants: []mail.Participant{{Name: "Zoé", Email: "zoe@example.org"}, {Email: "bob@example.org", Optional: true}, {Name: "Salle 2", Email: "salle2@example.org", Resource: "Location"}}}
	if err := s.CreateEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	set := f.Sets[len(f.Sets)-1]
	if set["sendSchedulingMessages"] != true || set["accountId"] != "A1" {
		t.Errorf("asks the core to send the invitations: %+v", set)
	}
	c := jobj(jobj(set["create"])["c"])
	if c["title"] != "Dîner" || c["start"] != "2027-01-08T20:00:00" || c["timeZone"] != "Europe/Paris" || c["duration"] != "PT2H30M" || c["privacy"] != "private" ||
		c["freeBusyStatus"] != "busy" || jobj(c["calendarIds"])["cal-a"] != true || jobj(jobj(c["locations"])["l1"])["name"] != "Chez Zoé" {
		t.Errorf("the event: %+v", c)
	}
	if a := jobj(jobj(c["alerts"])["a1"]); jobj(a["trigger"])["offset"] != "-PT30M" {
		t.Errorf("the reminder: %+v", c["alerts"])
	}
	parts := jobj(c["participants"])
	owner, bob, room := jobj(parts[participantKey("a@example.org")]), jobj(parts[participantKey("bob@example.org")]), jobj(parts[participantKey("salle2@example.org")])
	if len(parts) != 4 || owner["isOwner"] != true || owner["calendarAddress"] != "mailto:a@example.org" || bob["role"] != "optional" || bob["calendarAddress"] != "mailto:bob@example.org" ||
		jobj(parts[participantKey("zoe@example.org")])["role"] != "required" || room["kind"] != "location" || room["expectReply"] != false || hasKey(bob, "roles") {
		t.Errorf("the participants: %+v", parts)
	}
	// What was made reads back as it was written.
	got, err := s.Event(ctx, "n4", "")
	if err != nil || got.Title != "Dîner" || !got.Start.Equal(e.Start) || !got.End.Equal(e.End) || got.Reminder != 30 || !got.Private || got.Location != "Chez Zoé" ||
		len(got.Participants) != 3 || !got.Organizer || got.CalendarID != mail.PrimaryCalendar {
		t.Errorf("%+v %v", got, err)
	}
}

func TestCreateADayAndASeries(t *testing.T) {
	s, f, ctx := withWrites(t)
	z := paris(t)
	if err := s.CreateEvent(ctx, mail.Event{Title: "Férié", WholeDay: true, Start: atTime(2027, 5, 1, 0, 0, z), End: atTime(2027, 5, 2, 0, 0, z), Availability: "F", CalendarID: "cal-b"}); err != nil {
		t.Fatal(err)
	}
	c := jobj(jobj(f.Sets[len(f.Sets)-1]["create"])["c"])
	if c["showWithoutTime"] != true || c["start"] != "2027-05-01T00:00:00" || c["duration"] != "P1D" || c["timeZone"] != nil || c["freeBusyStatus"] != "free" || jobj(c["calendarIds"])["cal-b"] != true {
		t.Errorf("a day: %+v", c)
	}
	if err := s.CreateEvent(ctx, mail.Event{Title: "Hebdo", Start: atTime(2027, 1, 4, 9, 0, z), End: atTime(2027, 1, 4, 9, 30, z), Frequence: "WEE", Interval: 2,
		Days: []string{"MO", "WE"}, EndSeries: atTime(2027, 6, 30, 0, 0, z), Availability: "T"}); err != nil {
		t.Fatal(err)
	}
	c = jobj(jobj(f.Sets[len(f.Sets)-1]["create"])["c"])
	r := jobj(c["recurrenceRule"])
	if r["frequency"] != "weekly" || r["interval"] != float64(2) || r["until"] != "2027-06-30T23:59:59" || len(r["byDay"].([]any)) != 2 || c["status"] != "tentative" || jobj(c["calendarIds"])["cal-a"] != true {
		t.Errorf("a series, in the default calendar: %+v", c)
	}
	if err := s.CreateEvent(ctx, mail.Event{Title: "Trois fois", Start: atTime(2027, 1, 4, 9, 0, z), End: atTime(2027, 1, 4, 10, 0, z), Frequence: "DAI", Repeats: 3, Availability: "B"}); err != nil {
		t.Fatal(err)
	}
	r = jobj(jobj(jobj(f.Sets[len(f.Sets)-1]["create"])["c"])["recurrenceRule"])
	if r["count"] != float64(3) || r["until"] != nil {
		t.Errorf("a count: %+v", r)
	}
}

func TestWhatTheCoreRefusesOfAWrite(t *testing.T) {
	s, f, ctx := withWrites(t)
	z := paris(t)
	base := mail.Event{Title: "X", Start: atTime(2027, 1, 4, 9, 0, z), End: atTime(2027, 1, 4, 10, 0, z), Availability: "B"}
	away := base
	away.Availability = "O"
	if err := s.CreateEvent(ctx, away); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("away has no word in JSCalendar: %v", err)
	}
	files := base
	files.Files = []string{"up1"}
	if err := s.CreateEvent(ctx, files); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("files: %v", err)
	}
	n := len(f.Sets)
	nowhere := base
	nowhere.CalendarID = "nope"
	if err := s.CreateEvent(ctx, nowhere); !errors.Is(err, mail.ErrNotFound) || len(f.Sets) != n {
		t.Errorf("a calendar that is not there: %v", err)
	}
	if err := s.EditEvent(ctx, mail.Event{ID: "nope", Title: "X"}); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("an event that is not there: %v", err)
	}
	if err := s.DeleteEvent(ctx, "nope", ""); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("delete: %v", err)
	}
	if err := s.DeleteEvent(ctx, "e1", "x"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a date that is not one: %v", err)
	}
}

// Only what the person changed is sent: a title, and nothing of the time, the place, the guests or the series.
func TestEditSendsOnlyTheDifference(t *testing.T) {
	s, f, ctx := withWrites(t)
	f.CalEvents = append(f.CalEvents, newEvent("r", "Cours", "2026-12-16T18:00:00", "Europe/Paris", "PT2H", []string{"cal-a"}, map[string]any{
		"description": "<p>Chapitre 3</p>", "descriptionContentType": "text/html", "privacy": "secret",
		"recurrenceRule": map[string]any{"frequency": "monthly", "byDay": []any{map[string]any{"day": "we", "nthOfPeriod": float64(2)}}},
		"participants": map[string]any{"p1": map[string]any{"email": "prof@example.org", "calendarAddress": "mailto:prof@example.org", "isOwner": true, "role": "chair", "participationStatus": "accepted"},
			"p2": map[string]any{"email": "zoe@example.org", "role": "required", "participationStatus": "declined"}},
		"organizerCalendarAddress": "mailto:prof@example.org",
		"locations":                map[string]any{"a": map[string]any{"name": "Salle 1"}, "b": map[string]any{"name": "Salle 2"}}, "mainLocationId": "a"}))
	e, err := s.Event(ctx, "r", "")
	if err != nil {
		t.Fatal(err)
	}
	e.Title = "Cours de physique"
	if err := s.EditEvent(ctx, *e); err != nil {
		t.Fatal(err)
	}
	if p := lastUpdate(f, "r"); len(p) != 1 || p["title"] != "Cours de physique" {
		t.Errorf("the patch of a title: %+v", p)
	}
	// Nothing changed: nothing is sent.
	n := len(f.Sets)
	e, _ = s.Event(ctx, "r", "")
	if err := s.EditEvent(ctx, *e); err != nil || len(f.Sets) != n {
		t.Errorf("nothing changed: %v, %d calls", err, len(f.Sets)-n)
	}
	// The place and the hours, as a drag moves them: the guests, the rule and the privacy stay.
	z := paris(t)
	e.Start, e.End = e.Start.Add(time.Hour), e.End.Add(2*time.Hour)
	e.Location = "Salle 9"
	if err := s.EditEvent(ctx, *e); err != nil {
		t.Fatal(err)
	}
	p := lastUpdate(f, "r")
	if p["start"] != "2026-12-16T19:00:00" || p["duration"] != "PT3H" || jobj(jobj(p["locations"])["l1"])["name"] != "Salle 9" || len(p) != 4 {
		t.Errorf("the patch of a move: %+v", p)
	}
	_ = z
	// A series the screen cannot say is read, and not rewritten; one it says is.
	e, _ = s.Event(ctx, "r", "")
	if !e.Recurring || e.Frequence != "MON" {
		t.Fatalf("%+v", e)
	}
	e.Frequence, e.Interval = "WEE", 2
	e.Days = []string{"WE"}
	if err := s.EditEvent(ctx, *e); err != nil {
		t.Fatal(err)
	}
	if r := jobj(lastUpdate(f, "r")["recurrenceRule"]); r["frequency"] != "weekly" || r["interval"] != float64(2) {
		t.Errorf("the rule: %+v", lastUpdate(f, "r"))
	}
	e.Frequence = ""
	if err := s.EditEvent(ctx, *e); err != nil {
		t.Fatal(err)
	}
	if p := lastUpdate(f, "r"); p["recurrenceRule"] != nil || !hasKey(p, "recurrenceRule") {
		t.Errorf("the end of the series: %+v", p)
	}
}

func hasKey(m map[string]any, k string) bool { _, ok := m[k]; return ok }

// The description in HTML is written back only when the text changes; the guests are patched one by one, and the owner and the answers stay.
func TestEditTheGuestsAndTheText(t *testing.T) {
	s, f, ctx := withWrites(t)
	f.CalEvents = append(f.CalEvents, newEvent("g", "Repas", "2026-12-20T12:00:00", "Europe/Paris", "PT1H", []string{"cal-a"}, map[string]any{
		"description": "<b>Menu</b>", "descriptionContentType": "text/html",
		"participants": map[string]any{"o": map[string]any{"email": "a@example.org", "calendarAddress": "mailto:a@example.org", "isOwner": true, "role": "chair", "participationStatus": "accepted"},
			"z": map[string]any{"email": "zoe@example.org", "role": "required", "participationStatus": "accepted"},
			"b": map[string]any{"email": "bob@example.org", "role": "required", "participationStatus": "declined"}},
		"organizerCalendarAddress": "mailto:a@example.org"}))
	e, _ := s.Event(ctx, "g", "")
	if len(e.Participants) != 2 || !e.Organizer {
		t.Fatalf("%+v", e)
	}
	// Bob goes, Zoé becomes optional, Cléo comes.
	e.Participants = []mail.Participant{{Email: "zoe@example.org", Optional: true}, {Name: "Cléo", Email: "cleo@example.org"}}
	if err := s.EditEvent(ctx, *e); err != nil {
		t.Fatal(err)
	}
	p := lastUpdate(f, "g")
	if len(p) != 3 || p["participants/b"] != nil || !hasKey(p, "participants/b") || p["participants/z/role"] != "optional" ||
		jobj(p["participants/"+participantKey("cleo@example.org")])["name"] != "Cléo" {
		t.Errorf("the guests: %+v", p)
	}
	for _, e := range f.CalEvents {
		if e["id"] == "g" {
			ps := jobj(e["participants"])
			if len(ps) != 3 || ps["z"] == nil || jobj(ps["o"])["participationStatus"] != "accepted" || jobj(ps["z"])["participationStatus"] != "accepted" {
				t.Errorf("what the core keeps: %+v", ps)
			}
			if e["description"] != "<b>Menu</b>" || e["descriptionContentType"] != "text/html" {
				t.Errorf("the HTML text is left as it was: %+v", e["description"])
			}
		}
	}
	e, _ = s.Event(ctx, "g", "")
	e.Description = "Un autre menu"
	if err := s.EditEvent(ctx, *e); err != nil {
		t.Fatal(err)
	}
	if p := lastUpdate(f, "g"); p["description"] != "Un autre menu" || p["descriptionContentType"] != "text/plain" {
		t.Errorf("a new text: %+v", p)
	}
	// An event with no guest gets the map whole: the core refuses a patch into a map that is not there.
	e, _ = s.Event(ctx, "e1", "")
	e.OrganizerEmail, e.OrganizerName = "a@example.org", "A"
	e.Participants = []mail.Participant{{Email: "zoe@example.org"}}
	if err := s.EditEvent(ctx, *e); err != nil {
		t.Fatal(err)
	}
	if p := lastUpdate(f, "e1"); len(jobj(p["participants"])) != 2 || len(p) != 1 {
		t.Errorf("the first guest: %+v", p)
	}
}

func TestEditAndDeleteOneDate(t *testing.T) {
	s, f, ctx := withWrites(t)
	z := paris(t)
	f.CalEvents = []map[string]any{newEvent("w", "Hebdo", "2026-12-14T10:00:00", "Europe/Paris", "PT1H", []string{"cal-a"}, map[string]any{
		"privacy": "public", "recurrenceRule": map[string]any{"frequency": "weekly", "count": float64(4)}})}
	d, err := s.Event(ctx, "w", "20261221T100000")
	if err != nil {
		t.Fatal(err)
	}
	d.Title, d.Private = "Hebdo, exceptionnel", true // a date keeps the privacy of its series: it is not sent
	d.Start, d.End = d.Start.Add(2*time.Hour), d.End.Add(2*time.Hour)
	if err := s.EditOccurrence(ctx, *d); err != nil {
		t.Fatal(err)
	}
	p := lastUpdate(f, "w_20261221T100000")
	if p["title"] != "Hebdo, exceptionnel" || p["start"] != "2026-12-21T12:00:00" || hasKey(p, "privacy") || hasKey(p, "recurrenceRule") || len(p) != 2 {
		t.Errorf("the patch of a date: %+v", p)
	}
	cals, _ := s.Calendars(ctx)
	got, _ := s.Events(ctx, cals[:1], atTime(2026, 12, 14, 0, 0, z), atTime(2027, 1, 12, 0, 0, z))
	if len(got) != 4 || got[1].Title != "Hebdo, exceptionnel" || got[1].Start.Hour() != 12 || got[0].Title != "Hebdo" || got[2].Title != "Hebdo" {
		t.Errorf("only that date changed: %+v", got)
	}
	// A date is taken out by its synthetic id, and the series stays.
	if err := s.DeleteEvent(ctx, "w", "20261228T100000"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Events(ctx, cals[:1], atTime(2026, 12, 14, 0, 0, z), atTime(2027, 1, 12, 0, 0, z))
	if len(got) != 3 {
		t.Errorf("a date less: %d", len(got))
	}
	if d := strs(jobj(f.Sets[len(f.Sets)-1])["destroy"]); len(d) != 1 || d[0] != "w_20261228T100000" {
		t.Errorf("destroyed by the synthetic id: %v", d)
	}
	if err := s.DeleteEvent(ctx, "w", "20261228T100000"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a date already taken out: %v", err)
	}
	if err := s.EditOccurrence(ctx, mail.Event{ID: "w", Occurrence: "no"}); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a date that is not one: %v", err)
	}
	if err := s.DeleteEvent(ctx, "w", ""); err != nil || len(f.CalEvents) != 0 {
		t.Errorf("the series: %v %d", err, len(f.CalEvents))
	}
}

func TestMoveToAnotherCalendar(t *testing.T) {
	s, f, ctx := withWrites(t)
	f.Shared = map[string]*fakeShare{"S1": {Name: "bob@example.org", Calendars: []map[string]any{
		newCalendar("bc1", "Bob", true, map[string]any{"myRights": map[string]any{"mayReadItems": true, "mayWriteAll": true}})}}}
	e, _ := s.Event(ctx, "e3", "")
	if e.CalendarID != "cal-b" {
		t.Fatalf("%+v", e)
	}
	e.CalendarID = mail.PrimaryCalendar
	if err := s.EditEvent(ctx, *e); err != nil {
		t.Fatal(err)
	}
	if p := lastUpdate(f, "e3"); len(p) != 1 || jobj(p["calendarIds"])["cal-a"] != true || len(jobj(p["calendarIds"])) != 1 {
		t.Errorf("another calendar of the account: %+v", p)
	}
	// Dragged in the grid: the calendar says it is the same, nothing moves.
	n := len(f.Sets)
	e, _ = s.Event(ctx, "e3", "")
	e.SameCalendar = true
	e.CalendarID = "cal-b"
	if err := s.EditEvent(ctx, *e); err != nil || len(f.Sets) != n {
		t.Errorf("%v", err)
	}
	// A calendar of another account: copied there, the original destroyed with it.
	e, _ = s.Event(ctx, "e1", "")
	e.CalendarID = "S1:bc1"
	if err := s.EditEvent(ctx, *e); err != nil {
		t.Fatal(err)
	}
	if len(f.Copies) != 1 || f.Copies[0]["fromAccountId"] != "A1" || f.Copies[0]["accountId"] != "S1" || f.Copies[0]["onSuccessDestroyOriginal"] != true ||
		jobj(jobj(f.Copies[0]["create"])["c"])["id"] != "e1" || f.Copies[0]["sendSchedulingMessages"] != false {
		t.Errorf("the copy: %+v", f.Copies)
	}
}

func TestWriteInASharedCalendarAndCreateACalendar(t *testing.T) {
	s, f, ctx := withWrites(t)
	z := paris(t)
	f.Shared = map[string]*fakeShare{"S1": {Name: "bob@example.org", Calendars: []map[string]any{
		newCalendar("bc1", "Bob", true, map[string]any{"myRights": map[string]any{"mayReadItems": true, "mayWriteAll": true}})}}}
	if err := s.CreateEvent(ctx, mail.Event{Title: "Chez Bob", CalendarID: "S1:bc1", Start: atTime(2027, 2, 1, 10, 0, z), End: atTime(2027, 2, 1, 11, 0, z), Availability: "B"}); err != nil {
		t.Fatal(err)
	}
	if got := f.Shared["S1"].CalEvents; len(got) != 1 || got[0]["title"] != "Chez Bob" || jobj(got[0]["calendarIds"])["bc1"] != true {
		t.Errorf("written in the share: %+v", got)
	}
	if err := s.CreateCalendar(ctx, "Sport", "vert"); err != nil {
		t.Fatal(err)
	}
	last := f.Calendars[len(f.Calendars)-1]
	if last["name"] != "Sport" || last["color"] != "#22a559" || last["isVisible"] != true {
		t.Errorf("%+v", last)
	}
	if err := s.CreateCalendar(ctx, "", "vert"); err == nil {
		t.Error("a calendar with no name")
	}
	if s.InvitationsUnsent() {
		t.Error("the core sends the invitations: the pages do not say that the attendees are not told")
	}
	_ = slices.Contains[[]string]
	_ = strings.Contains
}

// A series that ends on a day is not rewritten when only its title changes, whatever the hour of its until: the screen shows the day, and
// reads it back at midnight (recurrenceOfForm); the rule the screen cannot say (the second Wednesday) stays as it is.
func TestASeriesWithAnEndIsNotRewrittenForATitle(t *testing.T) {
	s, f, ctx := withWrites(t)
	z := paris(t)
	rule := func(until string) map[string]any {
		return map[string]any{"frequency": "monthly", "byDay": []any{map[string]any{"day": "we", "nthOfPeriod": float64(2)}}, "until": until}
	}
	f.CalEvents = append(f.CalEvents,
		newEvent("s1", "Conseil", "2026-12-09T18:00:00", "Europe/Paris", "PT2H", []string{"cal-a"}, map[string]any{"recurrenceRule": rule("2027-06-30T23:59:59")}),
		newEvent("s2", "Comité", "2026-12-09T18:00:00", "Europe/Paris", "PT2H", []string{"cal-a"}, map[string]any{"recurrenceRule": rule("2027-06-30T10:15:00")}))
	for _, id := range []string{"s1", "s2"} {
		e, err := s.Event(ctx, id, "")
		if err != nil || e.Frequence != "MON" || !e.EndSeries.Equal(atTime(2027, 6, 30, 0, 0, z)) {
			t.Fatalf("%s: %+v %v", id, e, err)
		}
		// What the form does with the end: it shows the day, and reads it at midnight in the account's zone.
		d, _ := time.ParseInLocation("2006-01-02", e.EndSeries.Format("2006-01-02"), z)
		e.EndSeries = d
		e.Title += " 2"
		if err := s.EditEvent(ctx, *e); err != nil {
			t.Fatal(err)
		}
		if p := lastUpdate(f, id); len(p) != 1 || !hasKey(p, "title") {
			t.Errorf("%s: only the title: %+v", id, p)
		}
	}
	for _, e := range f.CalEvents {
		if e["id"] == "s1" && jobj(jobj(e["recurrenceRule"])["byDay"].([]any)[0])["nthOfPeriod"] != float64(2) {
			t.Error("the rule the screen cannot say was rewritten")
		}
	}
}

// An imported meeting is read in the core's model: the organizer (isOwner) is not a guest, and a participant whose role is optional is optional.
func TestAnImportedMeetingIsRead(t *testing.T) {
	s, f, ctx := withWrites(t)
	f.CalEvents = append(f.CalEvents, newEvent("im", "Réunion", "2026-12-22T09:00:00", "Europe/Paris", "PT1H", []string{"cal-a"}, map[string]any{
		"organizerCalendarAddress": "mailto:chef@example.org", "isOrigin": false,
		"participants": map[string]any{
			"k1": map[string]any{"name": "Chef", "calendarAddress": "mailto:chef@example.org", "isOwner": true, "role": "chair", "participationStatus": "accepted"},
			"k2": map[string]any{"name": "Ana", "calendarAddress": "mailto:ana@example.org", "role": "optional", "participationStatus": "needs-action"},
			"k3": map[string]any{"name": "Moi", "calendarAddress": "mailto:a@example.org", "role": "required", "participationStatus": "accepted"}}}))
	e, err := s.Event(ctx, "im", "")
	if err != nil || e.OrganizerEmail != "chef@example.org" || e.OrganizerName != "Chef" || e.Organizer || len(e.Participants) != 2 {
		t.Fatalf("%+v %v", e, err)
	}
	if !e.Participants[0].Optional || e.Participants[0].Email != "ana@example.org" || e.Participants[1].Optional || e.Response != mail.ResponseAccepted {
		t.Errorf("%+v", e.Participants)
	}
}

// Written for the participant of a calendar of another: the organizer is the owner, and the account is who sent it.
func TestTheOwnerSaysWhoSentIt(t *testing.T) {
	o := ownerOf(mail.Event{OrganizerEmail: "bob@example.org", OrganizerName: "Bob", OrganizerBy: "a@example.org"})
	if o["isOwner"] != true || o["sentBy"] != "a@example.org" || o["calendarAddress"] != "mailto:bob@example.org" {
		t.Errorf("%+v", o)
	}
	if o := ownerOf(mail.Event{OrganizerEmail: "a@example.org"}); hasKey(o, "sentBy") {
		t.Errorf("no sentBy for one's own: %+v", o)
	}
}
