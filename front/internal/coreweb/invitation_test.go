// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"errors"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// icsOf writes a calendar file as a mail carries it (iMIP, RFC 6047): the METHOD, one event, and the lines of the test.
func icsOf(method string, lines ...string) string {
	return strings.Join(append(append([]string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//test//EN", "METHOD:" + method, "BEGIN:VEVENT"}, lines...),
		"END:VEVENT", "END:VCALENDAR", ""), "\r\n")
}

// request is the file of an invitation of prof@example.org to the account, for the UID inv-1, at a SEQUENCE.
func request(method, sequence string, more ...string) string {
	return icsOf(method, append([]string{"UID:inv-1", "SEQUENCE:" + sequence, "DTSTAMP:20261201T100000Z", "DTSTART:20261221T170000Z", "SUMMARY:Cours",
		"ORGANIZER;CN=Prof:mailto:prof@example.org", "ATTENDEE;CN=Moi;PARTSTAT=NEEDS-ACTION:mailto:a@example.org"}, more...)...)
}

// heldEvent is the event the core applied at the delivery: the same UID and organizer, the account a participant who has not answered.
func heldEvent(extra map[string]any) map[string]any {
	e := map[string]any{"uid": "inv-1", "sequence": float64(1), "organizerCalendarAddress": "mailto:prof@example.org", "isOrigin": false,
		"participants": map[string]any{
			"k1": map[string]any{"calendarAddress": "mailto:prof@example.org", "isOwner": true, "role": "chair", "participationStatus": "accepted"},
			"k2": map[string]any{"name": "Moi", "calendarAddress": "mailto:a@example.org", "role": "required", "participationStatus": "needs-action", "expectReply": true}}}
	for k, v := range extra {
		e[k] = v
	}
	return newEvent("iv", "Cours", "2026-12-21T18:00:00", "Europe/Paris", "PT1H", []string{"cal-a"}, e)
}

// withMessage puts a message "mi" in the inbox that carries the calendar file (one part, an attachment), and what the calendar holds of it.
func withMessage(t *testing.T, ics string, held map[string]any) (*Store, *fakeCore) {
	t.Helper()
	s, f, _ := withWrites(t)
	f.ICal = true
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 5, 2)}
	e := email("mi", "ti", "u-inbox", "2026-12-20T10:00:00Z")
	e["from"] = person("Prof", "prof@example.org")
	e["hasAttachment"] = true
	e["attachments"] = []any{map[string]any{"partId": "2", "blobId": "blob-ics", "type": "text/calendar", "name": "invitation.ics", "disposition": "attachment"}}
	f.Emails = append(f.Emails, e)
	f.Blobs = map[string]string{"blob-ics": ics}
	if held != nil {
		f.CalEvents = append(f.CalEvents, held)
	}
	return s, f
}

func readMessage(t *testing.T, s *Store, f *fakeCore) *mail.Message {
	t.Helper()
	ctx := ctxFrom("192.0.2.7")
	tok, err := s.Login(ctx, "a@example.org", "right", mail.Device{})
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.Message(mail.WithToken(ctx, tok), "mi")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// The calendar's event is the invitation: the card is its own, with the account's answer, and the click answers the same event.
func TestAnInvitationTheCalendarHoldsIsTheCalendarsEvent(t *testing.T) {
	s, f := withMessage(t, request("REQUEST", "1"), heldEvent(nil))
	m := readMessage(t, s, f)
	ev := m.Invitation
	if ev == nil || ev.FromFile || ev.ID != "iv" || ev.Title != "Cours" || ev.Method != "REQUEST" || ev.Response != mail.ResponseWaiting || ev.OrganizerEmail != "prof@example.org" {
		t.Fatalf("Invitation = %+v", ev)
	}
	if ev.FileCancels || ev.FileNewer || len(ev.FileReplies) > 0 || m.CalendarFile {
		t.Errorf("the file says nothing the calendar does not: %+v, line %v", ev, m.CalendarFile)
	}
	if f.Called["CalendarEvent/parse"] != 1 {
		t.Errorf("one parse for the message: %d", f.Called["CalendarEvent/parse"])
	}
	ctx := mail.WithToken(ctxFrom("192.0.2.7"), mustToken(t, s))
	id, occurrence, err := s.InvitationEvent(ctx, "mi")
	if err != nil || id != "iv" || occurrence != "" {
		t.Errorf("InvitationEvent = %q, %q, %v", id, occurrence, err)
	}
	if err := s.RespondInvitation(ctx, id, occurrence, "ACCEPT", mail.InviteReply{}); err != nil || !sends(t, f) {
		t.Errorf("the answer: %v, sends %v", err, sends(t, f))
	}
	if _, ok := jobj(jobj(f.Sets[len(f.Sets)-1])["update"])["iv"]; !ok {
		t.Errorf("the answer is of the calendar's event: %+v", f.Sets[len(f.Sets)-1])
	}
}

func mustToken(t *testing.T, s *Store) string {
	t.Helper()
	tok, err := s.Login(ctxFrom("192.0.2.7"), "a@example.org", "right", mail.Device{})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// A message with no calendar file costs the core nothing more: no parse, no search.
func TestAMessageWithoutCalendarFileAsksNothing(t *testing.T) {
	s, f := withMessage(t, "", nil)
	f.Emails[len(f.Emails)-1]["attachments"] = []any{map[string]any{"partId": "2", "blobId": "blob-pdf", "type": "application/pdf", "name": "devis.pdf", "disposition": "attachment"}}
	m := readMessage(t, s, f)
	if m.Invitation != nil || m.CalendarFile || f.Called["CalendarEvent/parse"] != 0 || f.Called["CalendarEvent/query"] != 0 || f.Called["CalendarEvent/get"] != 0 {
		t.Errorf("Invitation %+v, line %v, calls %v", m.Invitation, m.CalendarFile, f.Called)
	}
}

// The card affirms what the calendar holds. A cancellation the calendar does not carry, a higher SEQUENCE, a reply it does not hold are the
// sender's word, said with it: a made-up CANCEL does not make a meeting cancelled.
func TestTheFileIsTheSendersWordWhereItDiffersFromTheCalendar(t *testing.T) {
	// A CANCEL the event does not carry.
	s, f := withMessage(t, request("CANCEL", "2"), heldEvent(nil))
	if ev := readMessage(t, s, f).Invitation; ev == nil || ev.Cancelled || !ev.FileCancels || ev.FromFile || ev.ID != "iv" {
		t.Errorf("a cancellation the event does not carry: %+v", ev)
	}
	// The same cancellation, the event cancelled: the card says it is, as the calendar does, and claims nothing.
	s, f = withMessage(t, request("CANCEL", "2"), heldEvent(map[string]any{"status": "cancelled"}))
	if ev := readMessage(t, s, f).Invitation; ev == nil || !ev.Cancelled || ev.FileCancels {
		t.Errorf("a cancellation the event carries: %+v", ev)
	}
	// A cancellation of an event the calendar does not hold: the file alone, which says so.
	s, f = withMessage(t, request("CANCEL", "2"), nil)
	if ev := readMessage(t, s, f).Invitation; ev == nil || !ev.FromFile || ev.Cancelled || !ev.FileCancels {
		t.Errorf("a cancellation with no event: %+v", ev)
	}
	// A higher SEQUENCE than the event's.
	s, f = withMessage(t, request("REQUEST", "3"), heldEvent(nil))
	if ev := readMessage(t, s, f).Invitation; ev == nil || !ev.FileNewer || ev.FromFile {
		t.Errorf("a newer file: %+v", ev)
	}
	s, f = withMessage(t, request("REQUEST", "1"), heldEvent(nil))
	if ev := readMessage(t, s, f).Invitation; ev == nil || ev.FileNewer {
		t.Errorf("the same SEQUENCE: %+v", ev)
	}
	// A reply: the participant who answered, held by the event or not.
	reply := icsOf("REPLY", "UID:inv-1", "SEQUENCE:1", "DTSTAMP:20261201T100000Z", "DTSTART:20261221T170000Z", "SUMMARY:Cours",
		"ORGANIZER:mailto:prof@example.org", "ATTENDEE;CN=Zoe;PARTSTAT=ACCEPTED:mailto:zoe@example.org")
	s, f = withMessage(t, reply, heldEvent(nil))
	if ev := readMessage(t, s, f).Invitation; ev == nil || len(ev.FileReplies) != 1 || ev.FileReplies[0].Email != "zoe@example.org" || len(ev.Replied) != 0 {
		t.Errorf("a reply the event does not hold: %+v", ev)
	}
	held := heldEvent(nil)
	jobj(held["participants"])["k3"] = map[string]any{"name": "Zoe", "calendarAddress": "mailto:zoe@example.org", "role": "required", "participationStatus": "accepted"}
	s, f = withMessage(t, reply, held)
	if ev := readMessage(t, s, f).Invitation; ev == nil || len(ev.Replied) != 1 || len(ev.FileReplies) != 0 {
		t.Errorf("a reply the event holds: %+v", ev)
	}
}

// The file names a meeting by its UID and its organizer, as the core applies it: the UID of an event of another organizer is not this meeting,
// and nothing is offered to answer it.
func TestTheUIDOfAnotherOrganizersEventIsNotThisMeeting(t *testing.T) {
	s, f := withMessage(t, request("REQUEST", "1"), heldEvent(map[string]any{"organizerCalendarAddress": "mailto:other@example.org"}))
	m := readMessage(t, s, f)
	if ev := m.Invitation; ev == nil || !ev.FromFile || ev.ID != "" {
		t.Errorf("the card is the file's alone: %+v", ev)
	}
	ctx := mail.WithToken(ctxFrom("192.0.2.7"), mustToken(t, s))
	if _, _, err := s.InvitationEvent(ctx, "mi"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("InvitationEvent = %v: nothing to answer", err)
	}
}

// A file that is one date of a series answers that date, not the series: the card and the click ask the same event, with its date.
func TestAFileOfOneDateAnswersThatDate(t *testing.T) {
	held := newEvent("iv", "Cours", "2026-12-14T18:00:00", "Europe/Paris", "PT1H", []string{"cal-a"}, map[string]any{
		"uid": "inv-1", "organizerCalendarAddress": "mailto:prof@example.org", "isOrigin": false, "sequence": float64(1),
		"recurrenceRule": map[string]any{"frequency": "weekly", "count": float64(4)},
		"participants": map[string]any{
			"k1": map[string]any{"calendarAddress": "mailto:prof@example.org", "isOwner": true, "role": "chair", "participationStatus": "accepted"},
			"k2": map[string]any{"name": "Moi", "calendarAddress": "mailto:a@example.org", "role": "required", "participationStatus": "needs-action"}}})
	ics := request("REQUEST", "1", "RECURRENCE-ID:20261221T180000")
	s, f := withMessage(t, ics, held)
	m := readMessage(t, s, f)
	if ev := m.Invitation; ev == nil || ev.FromFile || ev.ID != "iv" || ev.Occurrence != "20261221T180000" {
		t.Fatalf("the card is of the date: %+v", ev)
	}
	ctx := mail.WithToken(ctxFrom("192.0.2.7"), mustToken(t, s))
	id, occurrence, err := s.InvitationEvent(ctx, "mi")
	if err != nil || id != "iv" || occurrence != "20261221T180000" {
		t.Fatalf("InvitationEvent = %q, %q, %v", id, occurrence, err)
	}
	if err := s.RespondInvitation(ctx, id, occurrence, "ACCEPT", mail.InviteReply{}); err != nil {
		t.Fatal(err)
	}
	if _, ok := jobj(jobj(f.Sets[len(f.Sets)-1])["update"])["iv_20261221T180000"]; !ok {
		t.Errorf("the answer is of the date: %+v", f.Sets[len(f.Sets)-1])
	}
}

// What the calendar does not hold is shown from the file alone, read-only, whatever the method; one that cannot be read, or that the core
// does not read, leaves the line and the file.
func TestAFileTheCalendarDoesNotHoldIsShownAlone(t *testing.T) {
	for _, method := range []string{"REQUEST", "PUBLISH", "COUNTER", "REPLY"} {
		s, f := withMessage(t, request(method, "1"), nil)
		ev := readMessage(t, s, f).Invitation
		if ev == nil || !ev.FromFile || ev.ID != "" || ev.Method != method || ev.Title != "Cours" || ev.OrganizerEmail != "prof@example.org" {
			t.Errorf("%s: %+v", method, ev)
		}
	}
	// A counter-proposal is held by nothing, even by the event of the same UID and organizer.
	s, f := withMessage(t, request("COUNTER", "1"), heldEvent(nil))
	if ev := readMessage(t, s, f).Invitation; ev == nil || !ev.FromFile {
		t.Errorf("a counter-proposal: %+v", ev)
	}
	// A file that does not read: the line.
	s, f = withMessage(t, "not a calendar", nil)
	if m := readMessage(t, s, f); m.Invitation != nil || !m.CalendarFile {
		t.Errorf("an unreadable file: %+v, line %v", m.Invitation, m.CalendarFile)
	}
	// A core that does not read files (no capability): the line, and no call.
	s, f = withMessage(t, request("REQUEST", "1"), heldEvent(nil))
	f.ICal = false
	if m := readMessage(t, s, f); m.Invitation != nil || !m.CalendarFile || f.Called["CalendarEvent/parse"] != 0 {
		t.Errorf("no capability: %+v, line %v, parses %d", m.Invitation, m.CalendarFile, f.Called["CalendarEvent/parse"])
	}
}

// A message of a shared mailbox is read alone: the person's own calendar is not the mailbox's, and nothing answers for them from there.
func TestAMessageOfASharedMailboxNeverAnswersForThePerson(t *testing.T) {
	s, f := withMessage(t, request("REQUEST", "1"), heldEvent(nil))
	shared := email("ms", "ts", "sb", "2026-12-20T10:00:00Z")
	shared["hasAttachment"] = true
	shared["attachments"] = []any{map[string]any{"partId": "2", "blobId": "blob-ics", "type": "text/calendar", "name": "invitation.ics", "disposition": "attachment"}}
	f.Shared = map[string]*fakeShare{"S1": {Name: "team@example.org", Mailboxes: []map[string]any{{"id": "sb", "isSubscribed": true}}, Emails: []map[string]any{shared}, Calendars: []map[string]any{},
		Blobs: map[string]string{"blob-ics": request("REQUEST", "1")}}}
	ctx := mail.WithToken(ctxFrom("192.0.2.7"), mustToken(t, s))
	m, err := s.Message(ctx, "S1:ms")
	if err != nil {
		t.Fatal(err)
	}
	if m.Invitation != nil && (!m.Invitation.FromFile || m.Invitation.ID != "") {
		t.Errorf("the person's event is the card of a message of the mailbox: %+v", m.Invitation)
	}
	if f.Called["CalendarEvent/query"] != 0 {
		t.Errorf("the person's calendar was searched for a message of the mailbox: %d", f.Called["CalendarEvent/query"])
	}
	if _, _, err := s.InvitationEvent(ctx, "S1:ms"); err == nil {
		t.Errorf("a message of the mailbox is answered for the person")
	}
}

// A file writes the date of a series in its own zone (UTC, with a Z): the core names the date by the series' local time, so the date is put in
// the series' zone before it is looked for, or an hour off it names another date, or none.
func TestTheDateOfAFileIsPutInTheSeriesZone(t *testing.T) {
	held := newEvent("iv", "Cours", "2026-12-14T18:00:00", "Europe/Paris", "PT1H", []string{"cal-a"}, map[string]any{
		"uid": "inv-1", "organizerCalendarAddress": "mailto:prof@example.org", "isOrigin": false, "sequence": float64(1),
		"recurrenceRule": map[string]any{"frequency": "weekly", "count": float64(4)},
		"participants": map[string]any{
			"k1": map[string]any{"calendarAddress": "mailto:prof@example.org", "isOwner": true, "role": "chair", "participationStatus": "accepted"},
			"k2": map[string]any{"name": "Moi", "calendarAddress": "mailto:a@example.org", "role": "required", "participationStatus": "needs-action"}}})
	// 17:00 UTC is 18:00 in Paris in December.
	s, f := withMessage(t, request("REQUEST", "1", "RECURRENCE-ID:20261221T170000Z"), held)
	m := readMessage(t, s, f)
	if ev := m.Invitation; ev == nil || ev.FromFile || ev.ID != "iv" || ev.Occurrence != "20261221T180000" {
		t.Fatalf("the card is of the date, in the series' zone: %+v", m.Invitation)
	}
	ctx := mail.WithToken(ctxFrom("192.0.2.7"), mustToken(t, s))
	if id, occurrence, err := s.InvitationEvent(ctx, "mi"); err != nil || id != "iv" || occurrence != "20261221T180000" {
		t.Errorf("InvitationEvent = %q, %q, %v", id, occurrence, err)
	}
}

// The account's own meeting is not answered by its owner, even when a message (a delegate's copy, a list that holds the organizer, a made-up
// request) names it: the card offers no answer, and nothing is asked of the core to answer it.
func TestTheAccountsOwnMeetingIsNotAnswered(t *testing.T) {
	held := heldEvent(map[string]any{"organizerCalendarAddress": "mailto:a@example.org", "isOrigin": true})
	jobj(held["participants"])["k1"] = map[string]any{"calendarAddress": "mailto:a@example.org", "isOwner": true, "role": "chair", "participationStatus": "accepted"}
	ics := strings.ReplaceAll(request("REQUEST", "1"), "ORGANIZER;CN=Prof:mailto:prof@example.org", "ORGANIZER:mailto:a@example.org")
	s, f := withMessage(t, ics, held)
	if ev := readMessage(t, s, f).Invitation; ev == nil || ev.FromFile || !ev.NoAnswer || !ev.Organizer {
		t.Errorf("the card of the account's own meeting: %+v", ev)
	}
	ctx := mail.WithToken(ctxFrom("192.0.2.7"), mustToken(t, s))
	if _, _, err := s.InvitationEvent(ctx, "mi"); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("InvitationEvent = %v: the owner does not answer its own meeting", err)
	}
}
