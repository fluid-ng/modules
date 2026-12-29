// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"errors"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// sends says whether the last CalendarEvent/set the front made asked the core to send the scheduling messages (5.9.2).
func sends(t *testing.T, f *fakeCore) bool {
	t.Helper()
	if len(f.Sets) == 0 {
		t.Fatal("no CalendarEvent/set")
	}
	v, ok := jobj(f.Sets[len(f.Sets)-1])["sendSchedulingMessages"].(bool)
	if !ok {
		t.Fatalf("sendSchedulingMessages is not said: %+v", f.Sets[len(f.Sets)-1])
	}
	return v
}

// The pages say what is sent, and the core does it: the answer of a participant, the invitation of an event with participants, its changes and
// its cancellation ask for it (the core judges what goes: a REQUEST, a CANCEL, a REPLY), and what must not send says false.
func TestWhatEachGestureAsksTheCoreToSend(t *testing.T) {
	s, f, ctx := withWrites(t)
	z := paris(t)
	// The pages no longer say that the attendees are not told.
	if s.InvitationsUnsent() {
		t.Errorf("the core tells the attendees now")
	}
	// Creating an event with participants: a REQUEST to each of them.
	e := mail.Event{Title: "Réunion", Start: atTime(2027, 1, 8, 10, 0, z), End: atTime(2027, 1, 8, 11, 0, z), CalendarID: mail.PrimaryCalendar,
		OrganizerEmail: "a@example.org", Participants: []mail.Participant{{Email: "zoe@example.org"}}}
	if err := s.CreateEvent(ctx, e); err != nil || !sends(t, f) {
		t.Errorf("creation: %v, sends %v", err, sends(t, f))
	}
	// Changing it: a REQUEST again.
	id := f.CalEvents[len(f.CalEvents)-1]["id"].(string)
	cur, err := s.Event(ctx, id, "")
	if err != nil {
		t.Fatal(err)
	}
	cur.Title = "Réunion de crise"
	if err := s.EditEvent(ctx, *cur); err != nil || !sends(t, f) {
		t.Errorf("change: %v, sends %v", err, sends(t, f))
	}
	// A change of the calendar alone sends nothing, and the front does not ask.
	cur, _ = s.Event(ctx, id, "")
	cur.CalendarID = "cal-b"
	if err := s.EditEvent(ctx, *cur); err != nil || sends(t, f) {
		t.Errorf("a move to another calendar of the account: %v, sends %v", err, sends(t, f))
	}
	// Deleting it: a CANCEL to all, or, for a participant who had answered, a message to the organizer.
	if err := s.DeleteEvent(ctx, id, ""); err != nil || !sends(t, f) {
		t.Errorf("deletion: %v, sends %v", err, sends(t, f))
	}
}

// The core refuses a sending when someone invited has no calendar address (noSupportedScheduleMethods): the page says so, in words of its own,
// and nothing is written again without sending.
func TestAnEventWhoseGuestsCannotBeReachedIsSaidAndNotRewrittenInSilence(t *testing.T) {
	// The core has two reasons to refuse (noSupportedScheduleMethods), and the page tells them apart: a guest it cannot send to, and a server that
	// sends nothing (a core from before it sent). Each by its own words; neither is written again without sending.
	for _, c := range []struct {
		name     string
		set      func(*fakeCore)
		contains string
	}{
		{"a guest without an address", func(f *fakeCore) { f.Unreachable = true }, "adresse d’agenda"},
		{"a server that sends nothing", func(f *fakeCore) { f.NoSchedule = true }, "n’envoie pas encore"},
	} {
		s, f, ctx := withWrites(t)
		z := paris(t)
		c.set(f)
		e := mail.Event{Title: "Réunion", Start: atTime(2027, 1, 8, 10, 0, z), End: atTime(2027, 1, 8, 11, 0, z), CalendarID: mail.PrimaryCalendar,
			OrganizerEmail: "a@example.org", Participants: []mail.Participant{{Email: "zoe@example.org"}}}
		n, events := len(f.Sets), len(f.CalEvents)
		err := s.CreateEvent(ctx, e)
		var said *mail.Said
		if !errors.As(err, &said) || errors.Is(err, mail.ErrRefused) {
			t.Fatalf("%s: the refusal is said in words of the front: %v", c.name, err)
		}
		french, _ := i18n.Lookup("fr")
		if got := i18n.In(french, said.Err); !strings.Contains(got, c.contains) {
			t.Errorf("%s: said %q, want it to hold %q", c.name, got, c.contains)
		}
		if len(f.Sets) != n+1 || len(f.CalEvents) != events {
			t.Errorf("%s: one call, nothing written, and no second call without sending: %d calls, %d events", c.name, len(f.Sets)-n, len(f.CalEvents)-events)
		}
		// A deletion too sends, and says the same.
		f.CalEvents = append(f.CalEvents, newEvent("ev", "X", "2027-01-08T10:00:00", "Europe/Paris", "PT1H", []string{"cal-a"}, nil))
		if err := s.DeleteEvent(ctx, "ev", ""); !errors.As(err, &said) {
			t.Errorf("%s: a deletion: %v", c.name, err)
		}
	}
}

// An answer that must not be told goes without sending; one with a word is refused, not dropped: the core's REPLY has no place for it.
func TestAnAnswerWithAWordIsNotOffered(t *testing.T) {
	s, f, ctx := withWrites(t)
	f.CalEvents = append(f.CalEvents, newEvent("iv", "Cours", "2026-12-21T18:00:00", "Europe/Paris", "PT1H", []string{"cal-a"}, map[string]any{
		"organizerCalendarAddress": "mailto:prof@example.org", "isOrigin": false,
		"participants": map[string]any{
			"k1": map[string]any{"calendarAddress": "mailto:prof@example.org", "isOwner": true, "role": "chair", "participationStatus": "accepted"},
			"k2": map[string]any{"name": "Moi", "calendarAddress": "mailto:a@example.org", "role": "required", "participationStatus": "needs-action", "expectReply": true}}}))
	n := len(f.Sets)
	if err := s.RespondInvitation(ctx, "iv", "", "ACCEPT", mail.InviteReply{Note: "avec plaisir"}); !errors.Is(err, mail.ErrNotOffered) || len(f.Sets) != n {
		t.Errorf("a word with the answer: %v, %d calls", err, len(f.Sets)-n)
	}
	if !s.NoAnswerNote() {
		t.Errorf("the form must not offer a word")
	}
	if err := s.RespondInvitation(ctx, "iv", "", "ACCEPT", mail.InviteReply{}); err != nil || !sends(t, f) {
		t.Errorf("the answer: %v, sends %v", err, sends(t, f))
	}
}

// A label on an event: never sent (the copy to another account and the import are in TestMoveToAnotherCalendar and the import's tests).
func TestWhatNeverSends(t *testing.T) {
	s, f, ctx := withEventTags(t)
	if err := s.TagEvent(ctx, "e1", "planning", true); err != nil || sends(t, f) {
		t.Errorf("a label: %v, sends %v", err, sends(t, f))
	}
}

// A meeting the organizer cancelled takes no time. Taking it out of the calendar says nothing when the account is a guest (the cancellation came in,
// and removing it does not answer it); for the organizer it keeps its sending: nothing proves that the cancellation went out, another client may have
// written the status without sending.
func TestRemovingACancelledMeetingSendsNothingForAGuestOnly(t *testing.T) {
	// The organizer.
	s, f, ctx := withWrites(t)
	z := paris(t)
	e := mail.Event{Title: "Réunion", Start: atTime(2027, 1, 8, 10, 0, z), End: atTime(2027, 1, 8, 11, 0, z), CalendarID: mail.PrimaryCalendar,
		OrganizerEmail: "a@example.org", Participants: []mail.Participant{{Email: "zoe@example.org"}}}
	if err := s.CreateEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	last := f.CalEvents[len(f.CalEvents)-1]
	id := last["id"].(string)
	cur, err := s.Event(ctx, id, "")
	if err != nil || cur.Cancelled || cur.Availability != "B" || !cur.Organizer {
		t.Fatalf("a meeting that holds: %+v, %v", cur, err)
	}
	last["status"] = "cancelled"
	cur, err = s.Event(ctx, id, "")
	if err != nil || !cur.Cancelled || cur.Availability != "F" || !cur.Organizer {
		t.Errorf("a cancelled meeting is read as such and free: cancelled %v, availability %q, %v", cur.Cancelled, cur.Availability, err)
	}
	if err := s.DeleteEvent(ctx, id, ""); err != nil || !sends(t, f) {
		t.Errorf("the organizer removes a cancelled meeting: %v, sends %v (it keeps its sending)", err, sends(t, f))
	}
	// A guest: the same meeting, someone else's.
	s, f, ctx = withWrites(t)
	f.CalEvents = append(f.CalEvents, newEvent("g1", "Cours", "2027-01-08T10:00:00", "Europe/Paris", "PT1H", []string{"cal-a"}, map[string]any{
		"uid": "uid-g1", "organizerCalendarAddress": "mailto:prof@example.org", "isOrigin": false, "status": "cancelled",
		"participants": map[string]any{
			"k1": map[string]any{"calendarAddress": "mailto:prof@example.org", "isOwner": true, "role": "chair", "participationStatus": "accepted"},
			"k2": map[string]any{"name": "Moi", "calendarAddress": "mailto:a@example.org", "role": "required", "participationStatus": "needs-action"}}}))
	cur, err = s.Event(ctx, "g1", "")
	if err != nil || !cur.Cancelled || cur.Organizer {
		t.Fatalf("a cancelled meeting of someone else's: %+v, %v", cur, err)
	}
	if err := s.DeleteEvent(ctx, "g1", ""); err != nil || sends(t, f) {
		t.Errorf("a guest removes a cancelled meeting: %v, sends %v", err, sends(t, f))
	}
}

// The two readings of a cancelled meeting agree: free. The letter of the screen, written back by the organizer's change, is not « busy » for it.
func TestACancelledMeetingIsFreeInBothReadings(t *testing.T) {
	if got := (coreEvent{Status: "cancelled", FreeBusyStatus: "busy"}).letter(); got != "F" {
		t.Errorf("letter of a cancelled meeting: %q, want F", got)
	}
	if got := (coreEvent{Status: "confirmed", FreeBusyStatus: "busy"}).letter(); got != "B" {
		t.Errorf("letter of a meeting that holds: %q, want B", got)
	}
}

// A date the organizer cancelled alone leaves the series standing: the card of that date says the date is cancelled, and the series is not.
func TestADateCancelledAloneLeavesTheSeriesStanding(t *testing.T) {
	s, f, ctx := withWrites(t)
	series := func(status string, overrides map[string]any) map[string]any {
		return newEvent("srv", "Cours", "2027-01-08T10:00:00", "Europe/Paris", "PT1H", []string{"cal-a"}, map[string]any{
			"uid": "uid-srv", "organizerCalendarAddress": "mailto:prof@example.org", "isOrigin": false, "status": status,
			"recurrenceRule": map[string]any{"frequency": "weekly", "count": float64(4)}, "recurrenceOverrides": overrides,
			"participants": map[string]any{
				"k1": map[string]any{"calendarAddress": "mailto:prof@example.org", "isOwner": true, "role": "chair", "participationStatus": "accepted"},
				"k2": map[string]any{"name": "Moi", "calendarAddress": "mailto:a@example.org", "role": "required", "participationStatus": "accepted"}}})
	}
	f.CalEvents = append(f.CalEvents, series("confirmed", map[string]any{"2027-01-15T10:00:00": map[string]any{"status": "cancelled"}}))
	for date, want := range map[string][2]bool{"20270115T100000": {true, false}, "20270108T100000": {false, false}, "": {false, false}} {
		ev, err := s.Event(ctx, "srv", date)
		if err != nil || ev.Cancelled != want[0] || ev.SeriesCancelled != want[1] {
			t.Errorf("date %q of a series that stands: cancelled %v, series cancelled %v, want %v (%v)", date, ev != nil && ev.Cancelled, ev != nil && ev.SeriesCancelled, want, err)
		}
	}
	// The series cancelled: every date is, and the series with them.
	f.CalEvents[len(f.CalEvents)-1] = series("cancelled", nil)
	for _, date := range []string{"20270108T100000", ""} {
		ev, err := s.Event(ctx, "srv", date)
		if err != nil || !ev.Cancelled || !ev.SeriesCancelled {
			t.Errorf("date %q of a cancelled series: %+v, %v", date, ev, err)
		}
	}
}
