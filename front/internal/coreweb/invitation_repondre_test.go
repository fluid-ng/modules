// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

var allFlags = map[string]bool{"forceSend": true, "counter": false, "answerOffered": true}

// notAppliedWorld is a message with an invitation that the calendar does not hold, and the reason the core gave for it (nil: none).
func notAppliedWorld(t *testing.T, ics string, held map[string]any, reason any) (*Store, *fakeCore) {
	t.Helper()
	s, f := withMessage(t, ics, held)
	f.Sched = allFlags
	if reason != nil {
		f.Emails[len(f.Emails)-1]["invitationNotApplied"] = map[string]any{"method": "REQUEST", "reason": reason}
	}
	return s, f
}

// The card says why the core did not put the invitation in the calendar, and offers the answer where the core takes it: for a sender not
// vouched for, not the organizer, work cut short, and no reason (a message put back in the inbox from junk); not for what the core would refuse again.
func TestTheCardSaysWhyTheInvitationIsNotInTheCalendar(t *testing.T) {
	for _, c := range []struct {
		reason any
		want   string
		answer bool
	}{
		{"dmarc", "dmarc", true}, {"wrongSender", "wrongSender", true}, {"bounds", "bounds", true}, {nil, "", true},
		{"notVouched", "notVouched", false}, {"unsupported", "unsupported", false}, {"unreadable", "unreadable", false}, {"refused", "refused", false},
		{"notInvited", "notInvited", false}, {"organizes", "organizes", false}, {"noObject", "noObject", false}, {"outdated", "outdated", false},
		{"a-code-from-later", "a-code-from-later", false},
	} {
		s, f := notAppliedWorld(t, request("REQUEST", "1"), nil, c.reason)
		ev := readMessage(t, s, f).Invitation
		if ev == nil || !ev.FromFile || ev.NotApplied != c.want || ev.Answerable != c.answer {
			t.Errorf("reason %v: card %+v, want %q and answer %v", c.reason, ev, c.want, c.answer)
		}
	}
}

// Without the capability, or with the flag off, the card is what it was: nothing asked of the core, nothing offered.
func TestWithoutTheSchedulingCapabilityTheCardIsAsItWas(t *testing.T) {
	for name, sched := range map[string]map[string]bool{"no capability": nil, "answerOffered off": {"forceSend": true, "answerOffered": false}} {
		s, f := notAppliedWorld(t, request("REQUEST", "1"), nil, nil)
		f.Sched = sched
		ev := readMessage(t, s, f).Invitation
		if ev == nil || !ev.FromFile || ev.Answerable {
			t.Errorf("%s: %+v", name, ev)
		}
		if name == "no capability" && ev.NotApplied != "" {
			t.Errorf("%s: a reason from nowhere: %q", name, ev.NotApplied)
		}
	}
}

// Nothing is offered for what the core would answer for another meeting, or what is not for the account to answer: the calendar holds the same UID
// of another organizer, the file is cancelled, is not a REQUEST, the account organizes it or is not invited, or the message is in the junk folder.
func TestTheAnswerIsOfferedOnlyWhereTheCoreTakesIt(t *testing.T) {
	cases := map[string]func() (*Store, *fakeCore){
		"the same UID of another organizer": func() (*Store, *fakeCore) {
			return notAppliedWorld(t, request("REQUEST", "1"), heldEvent(map[string]any{"organizerCalendarAddress": "mailto:other@example.org"}), "dmarc")
		},
		"a cancelled file": func() (*Store, *fakeCore) {
			return notAppliedWorld(t, request("REQUEST", "1", "STATUS:CANCELLED"), nil, "dmarc")
		},
		"a cancellation": func() (*Store, *fakeCore) { return notAppliedWorld(t, request("CANCEL", "1"), nil, "dmarc") },
		"a reply":        func() (*Store, *fakeCore) { return notAppliedWorld(t, request("REPLY", "1"), nil, nil) },
		"the account organizes": func() (*Store, *fakeCore) {
			ics := icsOf("REQUEST", "UID:inv-1", "SEQUENCE:1", "DTSTART:20261221T170000Z", "SUMMARY:Cours", "ORGANIZER:mailto:a@example.org",
				"ATTENDEE;PARTSTAT=NEEDS-ACTION:mailto:prof@example.org")
			return notAppliedWorld(t, ics, nil, "dmarc")
		},
		"not invited": func() (*Store, *fakeCore) {
			ics := icsOf("REQUEST", "UID:inv-1", "SEQUENCE:1", "DTSTART:20261221T170000Z", "SUMMARY:Cours", "ORGANIZER:mailto:prof@example.org",
				"ATTENDEE;PARTSTAT=NEEDS-ACTION:mailto:someone@example.org")
			return notAppliedWorld(t, ics, nil, "dmarc")
		},
		"in the junk folder": func() (*Store, *fakeCore) {
			s, f := notAppliedWorld(t, request("REQUEST", "1"), nil, nil)
			f.Mailboxes = append(f.Mailboxes, box("u-junk", "Junk", nil, "junk", 4, 1, 0))
			f.Emails[len(f.Emails)-1]["mailboxIds"] = map[string]bool{"u-junk": true}
			return s, f
		},
	}
	for name, world := range cases {
		s, f := world()
		if ev := readMessage(t, s, f).Invitation; ev == nil || ev.Answerable {
			t.Errorf("%s: offered: %+v", name, ev)
		}
		ctx := mail.WithToken(ctxFrom("192.0.2.7"), mustToken(t, s))
		if _, _, err := s.AnswerInvitation(ctx, "mi", "ACCEPT", true); !errors.Is(err, mail.ErrNotOffered) || len(f.Answered) != 0 {
			t.Errorf("%s: the click is checked again: %v, %d call(s)", name, err, len(f.Answered))
		}
	}
}

// The answer is one call, the same event the card was drawn from: the answer, whether to send it, the date of a series as the file wrote it,
// in its zone; and what the core makes of it is said.
func TestAnsweringAnInvitationTheCalendarDoesNotHold(t *testing.T) {
	// The id the core gives is not all the page needs: the event is read where the calendar shows it, with the date it is of.
	for verb, status := range map[string]string{"ACCEPT": "accepted", "TENTATIVE": "tentative", "DECLINE": "declined"} {
		s, f := notAppliedWorld(t, request("REQUEST", "1"), nil, "dmarc")
		f.AnswerEventID, f.AnswerMakes = "core-own-id", heldEvent(nil)
		ctx := mail.WithToken(ctxFrom("192.0.2.7"), mustToken(t, s))
		id, _, err := s.AnswerInvitation(ctx, "mi", verb, verb != "TENTATIVE")
		if err != nil || id != "iv" || len(f.Answered) != 1 {
			t.Fatalf("%s: %q, %v, %d call(s)", verb, id, err, len(f.Answered))
		}
		a := f.Answered[0]
		if a["emailId"] != "mi" || a["participationStatus"] != status || a["sendSchedulingMessages"] != (verb != "TENTATIVE") || a["accountId"] != "A1" ||
			hasKey(a, "recurrenceId") {
			t.Errorf("%s: %+v", verb, a)
		}
	}
	s, f := notAppliedWorld(t, request("REQUEST", "1"), nil, "dmarc")
	ctx := mail.WithToken(ctxFrom("192.0.2.7"), mustToken(t, s))
	// The core says it made an event and the calendar does not show it: the answer is taken, the page says to open the message again.
	f.AnswerEventID = "core-own-id"
	if _, _, err := s.AnswerInvitation(ctx, "mi", "ACCEPT", true); !errors.Is(err, errAnswerNotSeen) {
		t.Errorf("an event the calendar does not show: %v", err)
	}
	// A refusal that leaves nothing in the calendar: no event.
	f.AnswerEventID = ""
	if id, _, err := s.AnswerInvitation(ctx, "mi", "DECLINE", false); err != nil || id != "" {
		t.Errorf("a refusal that leaves nothing: %q, %v", id, err)
	}
	// A verb that is none.
	if _, _, err := s.AnswerInvitation(ctx, "mi", "MAYBE", true); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("a verb that is none: %v", err)
	}
}

// The date of a series is sent as the file wrote it (a local time and its zone), not as the calendar's series would key it.
func TestTheDateOfASeriesIsAnsweredAsTheFileWroteIt(t *testing.T) {
	s, f := notAppliedWorld(t, request("REQUEST", "1", "RECURRENCE-ID;TZID=America/New_York:20261221T120000"), nil, "dmarc")
	ctx := mail.WithToken(ctxFrom("192.0.2.7"), mustToken(t, s))
	if _, _, err := s.AnswerInvitation(ctx, "mi", "ACCEPT", true); err != nil {
		t.Fatal(err)
	}
	a := f.Answered[0]
	if a["recurrenceId"] != "2026-12-21T12:00:00" || a["recurrenceIdTimeZone"] != "America/New_York" {
		t.Errorf("the date: %+v", a)
	}
	// Without a zone, none is sent (a floating time).
	s, f = notAppliedWorld(t, request("REQUEST", "1", "RECURRENCE-ID:20261221T120000"), nil, "dmarc")
	ctx = mail.WithToken(ctxFrom("192.0.2.7"), mustToken(t, s))
	if _, _, err := s.AnswerInvitation(ctx, "mi", "ACCEPT", true); err != nil {
		t.Fatal(err)
	}
	if a := f.Answered[0]; a["recurrenceId"] != "2026-12-21T12:00:00" || hasKey(a, "recurrenceIdTimeZone") {
		t.Errorf("a floating date: %+v", a)
	}
}

// Each refusal of the core is said in words of its own, and none is taken for a failure of the server.
func TestEachRefusalOfTheAnswerIsSaid(t *testing.T) {
	for typ, want := range map[string]error{"notFound": mail.ErrNotFound, "notAnInvitation": errAnswerNotInvitation, "notInvited": errAnswerNotInvited,
		"organizes": errAnswerOrganizes, "cancelled": errAnswerCancelled, "outdated": errAnswerOutdated, "notVouched": errAnswerNotVouched,
		"noSuchOccurrence": errAnswerNoDate, "overQuota": errAnswerOverQuota, "forbidden": mail.ErrNotOffered, "accountNotSupportedByMethod": mail.ErrNotOffered} {
		s, f := notAppliedWorld(t, request("REQUEST", "1"), nil, "dmarc")
		f.AnswerRefusal = typ
		ctx := mail.WithToken(ctxFrom("192.0.2.7"), mustToken(t, s))
		if _, _, err := s.AnswerInvitation(ctx, "mi", "ACCEPT", true); !errors.Is(err, want) {
			t.Errorf("%s: %v", typ, err)
		}
	}
}

// The answer to one date of a series says that date: the page reads the event with it, and not the series' first date.
func TestTheAnswerToOneDateSaysWhichDate(t *testing.T) {
	s, f := notAppliedWorld(t, request("REQUEST", "1", "RECURRENCE-ID:20261221T180000"), nil, "dmarc")
	f.AnswerEventID = "iv"
	f.AnswerMakes = newEvent("iv", "Cours", "2026-12-14T18:00:00", "Europe/Paris", "PT1H", []string{"cal-a"}, map[string]any{
		"uid": "inv-1", "organizerCalendarAddress": "mailto:prof@example.org", "isOrigin": false, "sequence": float64(1),
		"recurrenceRule": map[string]any{"frequency": "weekly", "count": float64(4)},
		"participants": map[string]any{
			"k1": map[string]any{"calendarAddress": "mailto:prof@example.org", "isOwner": true, "role": "chair", "participationStatus": "accepted"},
			"k2": map[string]any{"name": "Moi", "calendarAddress": "mailto:a@example.org", "role": "required", "participationStatus": "accepted"}}})
	ctx := mail.WithToken(ctxFrom("192.0.2.7"), mustToken(t, s))
	id, occurrence, err := s.AnswerInvitation(ctx, "mi", "ACCEPT", true)
	if err != nil || id != "iv" || occurrence != "20261221T180000" {
		t.Errorf("the date answered: %q, %q, %v", id, occurrence, err)
	}
}

// An invitation that is one date of a series the calendar does not hold: the core makes one event of it, no series. The calendar then holds the meeting,
// and the card, reopened, is its own (it said that the calendar held nothing, because the date was looked for in a series).
func TestADateTheCalendarHoldsAsAnEventOfItsOwnIsHeld(t *testing.T) {
	s, f := notAppliedWorld(t, request("REQUEST", "1", "RECURRENCE-ID:20261221T180000"), nil, "dmarc")
	f.AnswerEventID = "core-own-id"
	f.AnswerMakes = newEvent("iv", "Cours", "2026-12-21T18:00:00", "Europe/Paris", "PT1H", []string{"cal-a"}, map[string]any{
		"uid": "inv-1", "organizerCalendarAddress": "mailto:prof@example.org", "isOrigin": false, "sequence": float64(1),
		"participants": map[string]any{
			"k1": map[string]any{"calendarAddress": "mailto:prof@example.org", "isOwner": true, "role": "chair", "participationStatus": "accepted"},
			"k2": map[string]any{"name": "Moi", "calendarAddress": "mailto:a@example.org", "role": "required", "participationStatus": "accepted"}}})
	ctx := mail.WithToken(ctxFrom("192.0.2.7"), mustToken(t, s))
	id, occurrence, err := s.AnswerInvitation(ctx, "mi", "ACCEPT", false)
	if err != nil || id != "iv" || occurrence != "" {
		t.Fatalf("the event of the date: %q, %q, %v", id, occurrence, err)
	}
	if ev := readMessage(t, s, f).Invitation; ev == nil || ev.FromFile || ev.ID != "iv" || ev.Answerable {
		t.Errorf("the card reopened is the calendar's: %+v", ev)
	}
}

// lone is one date the core keeps as an event of its own (no series): the date it is of, in its zone, and its start, which may be another.
func lone(id, date, zone, start string) map[string]any {
	e := newEvent(id, "Cours", start, "Europe/Paris", "PT1H", []string{"cal-a"}, map[string]any{
		"uid": "inv-1", "organizerCalendarAddress": "mailto:prof@example.org", "isOrigin": false, "sequence": float64(1), "recurrenceId": date,
		"participants": map[string]any{
			"k1": map[string]any{"calendarAddress": "mailto:prof@example.org", "isOwner": true, "role": "chair", "participationStatus": "accepted"},
			"k2": map[string]any{"name": "Moi", "calendarAddress": "mailto:a@example.org", "role": "required", "participationStatus": "accepted"}}})
	if zone != "" {
		e["recurrenceIdTimeZone"] = zone
	}
	return e
}

// A date moved (its start is not the date it is of) is held by its date; a UID with several dates of its own is held date by date, each by its own,
// and a date in another zone is another date.
func TestADateOfItsOwnIsHeldByTheDateItIsOf(t *testing.T) {
	// Moved: the file's date is 18:00, the event starts at 19:00.
	s, f := notAppliedWorld(t, request("REQUEST", "1", "RECURRENCE-ID:20261221T180000"), lone("moved", "2026-12-21T18:00:00", "", "2026-12-21T19:00:00"), "dmarc")
	if ev := readMessage(t, s, f).Invitation; ev == nil || ev.FromFile || ev.ID != "moved" {
		t.Errorf("a date moved: %+v", ev)
	}
	// Two dates of the same UID, each an event: the second is not said absent for the first.
	for date, want := range map[string]string{"20261221T180000": "d1", "20261228T180000": "d2"} {
		s, f = notAppliedWorld(t, request("REQUEST", "1", "RECURRENCE-ID:"+date), lone("d1", "2026-12-21T18:00:00", "", "2026-12-21T18:00:00"), "dmarc")
		f.CalEvents = append(f.CalEvents, lone("d2", "2026-12-28T18:00:00", "", "2026-12-28T18:00:00"))
		if ev := readMessage(t, s, f).Invitation; ev == nil || ev.FromFile || ev.ID != want {
			t.Errorf("two dates, %s: %+v, want %s", date, ev, want)
		}
	}
	// The same local time in two zones is two dates: a file in New York is not the event of 12:00 in UTC, and is the one of 12:00 in New York.
	s, f = notAppliedWorld(t, request("REQUEST", "1", "RECURRENCE-ID;TZID=America/New_York:20261221T120000"), lone("utc", "2026-12-21T12:00:00", "", "2026-12-21T12:00:00"), "dmarc")
	if ev := readMessage(t, s, f).Invitation; ev == nil || !ev.FromFile {
		t.Errorf("another zone is another date: %+v", ev)
	}
	s, f = notAppliedWorld(t, request("REQUEST", "1", "RECURRENCE-ID;TZID=America/New_York:20261221T120000"), lone("ny", "2026-12-21T12:00:00", "America/New_York", "2026-12-21T18:00:00"), "dmarc")
	if ev := readMessage(t, s, f).Invitation; ev == nil || ev.FromFile || ev.ID != "ny" {
		t.Errorf("the same zone: %+v", ev)
	}
}

// A UID with many dates of its own is read whole, up to the written bound: the seventh date is held, not said absent.
func TestADateBeyondTheFirstFewIsStillHeld(t *testing.T) {
	s, f := notAppliedWorld(t, request("REQUEST", "1", "RECURRENCE-ID:20270201T180000"), lone("date0", "2026-12-21T18:00:00", "", "2026-12-21T18:00:00"), "dmarc")
	for i := 1; i < 7; i++ {
		day := time.Date(2026, 12, 21, 18, 0, 0, 0, time.UTC).AddDate(0, 0, 7*i)
		f.CalEvents = append(f.CalEvents, lone(fmt.Sprintf("date%d", i), day.Format("2006-01-02T15:04:05"), "", day.Format("2006-01-02T15:04:05")))
	}
	if ev := readMessage(t, s, f).Invitation; ev == nil || ev.FromFile || ev.ID != "date6" {
		t.Errorf("the seventh date: %+v", ev)
	}
}
