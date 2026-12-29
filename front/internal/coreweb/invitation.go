// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The invitation a message carries (iMIP, RFC 6047): the core applies it to the account's calendar at delivery, when it vouches for it, so
// that the event of the calendar is the invitation and the file of the message is only what the sender wrote. The card therefore says
// what the calendar holds, and gives the file as the sender's word where it differs: a cancellation, a higher SEQUENCE or a reply that the
// calendar's event does not carry. A file whose event the calendar does not hold is shown alone, read-only, with no answer.

// errNotRead says that a message's calendar file could not be read as an invitation here.
var errNotRead = errors.New("the calendar file is not read")

// invitationRead is a message's calendar file, and the event of the calendar it names.
type invitationRead struct {
	file    coreEvent   // the first event of the file
	method  string      // its iTIP method, in capitals ("" when the file has none)
	key     string      // the date of a file that is one date of a series
	held    *mail.Event // the calendar's event the file names: the same UID, the same organizer; nil when the calendar holds none
	heldSeq int
	uidHeld bool // the calendar holds an event under the file's UID, of whoever organizes it or whatever date: an answer would reach that one
}

// calendarPart is the first part of a message that is a calendar file: its type, or its name.
func calendarPart(parts []corePart) (corePart, bool) {
	for _, p := range parts {
		if p.BlobID != "" && (strings.HasPrefix(strings.ToLower(p.Type), "text/calendar") || p.Name != nil && strings.HasSuffix(strings.ToLower(*p.Name), ".ics")) {
			return p, true
		}
	}
	return corePart{}, false
}

// organizerOf is the organizer's address of an event, in lower case without its scheme; "" when it has none.
func (e coreEvent) organizerOf() string {
	if e.Organizer != nil && *e.Organizer != "" {
		return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(*e.Organizer), "mailto:"))
	}
	for _, p := range e.Participants {
		if p.IsOwner {
			return p.address()
		}
	}
	return ""
}

// dateKey writes a LocalDateTime of JSCalendar as the key of a date of a series (2026-12-18T10:00:00 → 20261218T100000).
func dateKey(local string) string {
	return strings.NewReplacer("-", "", ":", "").Replace(local)
}

// readInvitation reads the calendar file of a message and finds the event of the account's calendar it names. nil, nil: the message
// carries no calendar file (nothing is asked of the core then). A shared mailbox's message is read alone: the calendar of the person who
// reads is not the one of the mailbox, and no answer goes from there.
func (s *Store) readInvitation(ctx context.Context, e coreMessage) (*invitationRead, error) {
	part, ok := calendarPart(slices.Concat(e.Parts, e.TextBody, e.HTMLBody))
	if !ok {
		return nil, nil
	}
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return nil, err
	}
	account := j.coreAccount(e.acct)
	if e.acct == "" {
		if !j.parsing() {
			return nil, errNotRead
		}
	} else {
		caps := j.Accounts[account].Capabilities
		_, calendars := caps[capCalendars]
		_, parse := caps[capParse]
		if !calendars || !parse {
			return nil, errNotRead
		}
	}
	_, rs, err := s.api(ctx, []string{capCore, capCalendars, capParse},
		call("CalendarEvent/parse", map[string]any{"accountId": account, "blobIds": []string{part.BlobID}}, "p"))
	if err != nil {
		return nil, err
	}
	var got struct {
		Parsed      map[string][]coreEvent `json:"parsed"`
		NotParsable []string               `json:"notParsable"`
		NotFound    []string               `json:"notFound"`
	}
	if err := decode(rs[0], "CalendarEvent/parse", &got); err != nil {
		return nil, err
	}
	events := got.Parsed[part.BlobID]
	if len(events) == 0 || len(got.NotParsable) > 0 || len(got.NotFound) > 0 {
		return nil, errNotRead
	}
	r := &invitationRead{file: events[0], method: strings.ToUpper(events[0].Method)}
	if r.file.RecurrenceID != nil && *r.file.RecurrenceID != "" {
		r.key = dateKey(*r.file.RecurrenceID) // as written: put in the series' zone once the series is found (holdInvitation)
		if !occurrenceKey.MatchString(r.key) {
			return nil, errNotRead
		}
	}
	if e.acct == "" {
		if err := s.holdInvitation(ctx, j, r); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// heldCandidates is how many events of one UID are looked at to find the one a file names: a series is one event, but every date the core keeps as an
// event of its own is one more, so that a meeting a person is invited to a date at a time may hold many. More than this is not read, and the dates
// beyond it are said absent: a bound that is written, wide enough for a year of a weekly meeting, and no wider than what one reading of the core takes.
const heldCandidates = 100

// invitationProperties are what the held event is read with: the event's, and the SEQUENCE the file is compared to.
var invitationProperties = append(slices.Clone(eventProperties), "sequence", "recurrenceIdTimeZone")

// holdInvitation finds the account's event the file names: by UID, and by the same organizer, as the core applies a file (a UID that is
// another organizer's is not this meeting). A series' date that the series does not give is held by nothing.
func (s *Store) holdInvitation(ctx context.Context, j *jmapSession, r *invitationRead) error {
	organizer := r.file.organizerOf()
	if r.file.UID == "" || organizer == "" || r.method == "COUNTER" {
		return nil // the core applies no counter-proposal, and a file without organizer is no meeting
	}
	account := j.calendarsAccount()
	_, rs, err := s.api(ctx, []string{capCore, capCalendars},
		call("CalendarEvent/query", map[string]any{"accountId": account, "filter": map[string]any{"uid": r.file.UID}, "limit": heldCandidates}, "q"))
	if err != nil {
		return err
	}
	var found struct {
		IDs []string `json:"ids"`
	}
	if err := decode(rs[0], "CalendarEvent/query", &found); err != nil {
		return err
	}
	r.uidHeld = len(found.IDs) > 0
	if len(found.IDs) == 0 {
		return nil
	}
	if limit := min(heldCandidates, j.maxGet()); len(found.IDs) > limit {
		found.IDs = found.IDs[:limit]
	}
	_, rs, err = s.api(ctx, []string{capCore, capCalendars},
		call("CalendarEvent/get", map[string]any{"accountId": account, "ids": found.IDs, "properties": invitationProperties, "timeZone": zoneName(s.Timezone(ctx))}, "g"))
	if err != nil {
		return err
	}
	var list struct {
		List []coreEvent `json:"list"`
	}
	if err := decode(rs[0], "CalendarEvent/get", &list); err != nil {
		return err
	}
	for _, c := range list.List {
		if c.UID != r.file.UID || c.BaseEventID != nil && *c.BaseEventID != "" || c.organizerOf() != organizer {
			continue
		}
		if r.file.RecurrenceID != nil && *r.file.RecurrenceID != "" {
			if c.Rule == nil && c.RecurrenceID != nil && *c.RecurrenceID != "" {
				// An event with no series that the core keeps as one date (it makes one of a date it is answered for, when the calendar had no series)
				// has the date it is of: the file's date, with the zone each writes it in. Its start may be another (a date moved), and an UID may hold
				// several such events, one for each date: the next is looked at when the date is another.
				if !sameSeriesDate(r.file.RecurrenceID, r.file.RecurrenceIDZone, c.RecurrenceID, c.RecurrenceIDZone) {
					continue
				}
				r.key = ""
			} else {
				key, ok := r.file.dateKeyIn(c.TimeZone)
				if !ok {
					return nil
				}
				r.key = key
				// An event that is no series, of the same UID and organizer, that starts on that date, is the meeting the file is the one date of
				// (for an event that does not say the date it is of). It is the event, with no date of a series.
				if c.Rule == nil && dateKey(c.Start) == key {
					r.key = ""
				}
			}
		}
		ev, err := s.Event(ctx, c.ID, r.key)
		if errors.Is(err, mail.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		r.held, r.heldSeq = ev, c.Sequence
		return nil
	}
	return nil
}

// card is the event the message's card shows, with what the file says that the calendar does not: Message.Invitation.
func (s *Store) card(ctx context.Context, r *invitationRead) (*mail.Event, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return nil, err
	}
	var ev mail.Event
	if r.held != nil {
		ev = *r.held
		ev.NoAnswer = r.held.Organizer // the account's own meeting: nothing to answer, as the event's page offers none
	} else {
		self, err := s.identities(ctx, j)
		if err != nil {
			return nil, err
		}
		file, ok := r.file.frontEvent(s.Timezone(ctx), true, "", self)
		if !ok {
			return nil, errNotRead
		}
		ev = file
		ev.FromFile, ev.Cancelled, ev.Organizer, ev.ID, ev.CalendarID = true, false, false, "", ""
	}
	ev.Method = r.method
	switch r.method {
	case "CANCEL":
		ev.FileCancels = !ev.Cancelled
	case "REPLY":
		held := map[string]string{}
		for _, p := range ev.Participants {
			held[strings.ToLower(p.Email)] = p.Response
		}
		for _, p := range r.file.frontParticipants() {
			if p.Response == mail.ResponseWaiting {
				continue
			}
			if r.held != nil && held[strings.ToLower(p.Email)] == p.Response {
				ev.Replied = append(ev.Replied, p)
			} else {
				ev.FileReplies = append(ev.FileReplies, p)
			}
		}
	default:
		ev.FileNewer = r.held != nil && r.file.Sequence > r.heldSeq
	}
	return &ev, nil
}

// frontParticipants are the guests of an event as the card names them: those that are not its owner.
func (e coreEvent) frontParticipants() []mail.Participant {
	keys := make([]string, 0, len(e.Participants))
	for k := range e.Participants {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var out []mail.Participant
	for _, k := range keys {
		p := e.Participants[k]
		if p.IsOwner || p.address() == "" {
			continue
		}
		out = append(out, mail.Participant{Name: p.Name, Email: p.address(), Response: responseOf(p.Status)})
	}
	return out
}

// fillInvitation gives a message its invitation: the card, or the line that says the calendar file is not read here.
func (s *Store) fillInvitation(ctx context.Context, out *mail.Message, e coreMessage) {
	r, err := s.readInvitation(ctx, e)
	if r == nil && err == nil {
		return
	}
	if err == nil {
		var ev *mail.Event
		if ev, err = s.card(ctx, r); err == nil {
			if r.held == nil {
				ev.NotApplied, ev.Answerable = s.unapplied(ctx, e, r)
			}
			out.Invitation = ev
			return
		}
	}
	out.CalendarFile = true
}

// InvitationEvent says the event of the account's calendar that the invitation of a message is, and the date of a series it is for. The
// card is drawn from the same reading, so that a click answers what was shown; a message that is not held by the calendar, or of a shared
// mailbox, has none.
func (s *Store) InvitationEvent(ctx context.Context, msg string) (string, string, error) {
	acct, raw, err := s.accountOf(ctx, msg)
	if err != nil {
		return "", "", err
	}
	if acct != "" {
		return "", "", mail.ErrNotOffered
	}
	es, _, err := s.emails(ctx, acct, []string{raw}, []string{"attachments", "textBody", "htmlBody"})
	if err != nil {
		return "", "", err
	}
	if len(es) == 0 {
		return "", "", mail.ErrNotFound
	}
	r, err := s.readInvitation(ctx, es[0])
	if err != nil && !errors.Is(err, errNotRead) {
		return "", "", err
	}
	if r == nil || r.held == nil {
		return "", "", mail.ErrNotFound
	}
	if r.held.Organizer {
		return "", "", mail.ErrNotOffered // the account's own meeting is not answered by its owner
	}
	return r.held.ID, r.held.Occurrence, nil
}

// dateKeyIn is the key of the date a file names, in the zone of the series that holds it: the core names a date of a series by the local
// time of the series' own zone (the occurrence's identifier), whatever zone the file wrote the RECURRENCE-ID in (a UTC one for a series in
// Paris is an hour off its key). A file that gives no zone writes a floating time, the series' own. false: a zone nobody knows.
func (e coreEvent) dateKeyIn(series *string) (string, bool) {
	if e.RecurrenceID == nil {
		return "", false
	}
	zone := func(name *string, other *time.Location) (*time.Location, bool) {
		if name == nil || *name == "" {
			return other, true
		}
		z, err := time.LoadLocation(*name)
		return z, err == nil
	}
	to, ok := zone(series, time.UTC)
	if !ok {
		return "", false
	}
	from, ok := zone(e.RecurrenceIDZone, to)
	if !ok {
		return "", false
	}
	t, err := time.ParseInLocation(localLayout, *e.RecurrenceID, from)
	if err != nil {
		return "", false
	}
	key := t.In(to).Format("20060102T150405")
	return key, occurrenceKey.MatchString(key)
}

// sameSeriesDate says whether two dates of a series are the same instant: each a local time with the zone it is written in (none: a floating time, read
// in UTC, as the core reads it), a zone nobody knows being no date at all.
func sameSeriesDate(a, az, b, bz *string) bool {
	at, ok := dateAt(a, az)
	bt, okb := dateAt(b, bz)
	return ok && okb && at.Equal(bt)
}

func dateAt(local, zone *string) (time.Time, bool) {
	if local == nil {
		return time.Time{}, false
	}
	z := time.UTC
	if zone != nil && *zone != "" {
		l, err := time.LoadLocation(*zone)
		if err != nil {
			return time.Time{}, false
		}
		z = l
	}
	t, err := time.ParseInLocation(localLayout, *local, z)
	return t, err == nil
}
