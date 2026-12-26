// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func calendarsDemo() []mail.Folder {
	return []mail.Folder{
		{ID: mail.PrimaryCalendar, Name: "Agenda", Icon: "cal", View: "appointment", Color: "bleu", Ticked: true},
		{ID: "258", Name: "Équipe", Short: "Équipe", Icon: "folder", View: "appointment", Color: "cyan", Ticked: true},
	}
}

// eventsDemo sets a few events around today's date, enough to fill every view: overlaps,
// recurrences, all-day, multi-day, unanswered invitation.
func eventsDemo(now time.Time, me mail.Address) []mail.Event {
	monday := now.AddDate(0, 0, -((int(now.Weekday()) + 6) % 7))
	a := func(j, h, m int) time.Time {
		return time.Date(monday.Year(), monday.Month(), monday.Day()+j, h, m, 0, 0, now.Location())
	}
	meOrganizer := func(e mail.Event) mail.Event {
		e.Organizer, e.OrganizerEmail, e.OrganizerName = true, me.Email, me.Name
		return e
	}
	return []mail.Event{
		meOrganizer(mail.Event{ID: "ev1", CalendarID: "10", Title: "Point d’équipe", Location: "Salle Monet", Start: a(0, 9, 0), End: a(0, 10, 0), Recurring: true, Frequence: "WEE", Reminder: 15,
			Participants: []mail.Participant{{Name: "Claire Martin", Email: "claire.martin@exemple.fr", Response: mail.ResponseAccepted}, {Name: "Julien Roux", Email: "julien.roux@exemple.fr", Response: mail.ResponseWaiting}},
			Description:  "Tour de table, puis planning de la semaine."}),
		// Its reminder is due as the demo starts: the reminders show on screen right away.
		meOrganizer(mail.Event{ID: "ev-rappel", CalendarID: "10", Title: "Appel avec le fournisseur", Location: "Téléphone",
			Start: now.Truncate(5 * time.Minute).Add(15 * time.Minute), End: now.Truncate(5 * time.Minute).Add(45 * time.Minute), Reminder: 15}),
		meOrganizer(mail.Event{ID: "ev2", CalendarID: "10", Title: "Revue du contrat", Location: "Visio", Start: a(1, 14, 0), End: a(1, 15, 30),
			Tags: []mail.Tag{{Name: "Planning", Color: "bleu"}}}),
		meOrganizer(mail.Event{ID: "ev3", CalendarID: "258", Title: "Formation sécurité", Location: "Salle du premier", Start: a(1, 14, 30), End: a(1, 16, 0)}),
		meOrganizer(mail.Event{ID: "ev4", CalendarID: "10", Title: "Jour férié", Start: a(3, 0, 0), End: a(4, 0, 0), WholeDay: true, Availability: "F"}),
		meOrganizer(mail.Event{ID: "ev5", CalendarID: "258", Title: "Déplacement à Lyon", Start: a(2, 0, 0), End: a(4, 0, 0), WholeDay: true, Availability: "O"}),
		meOrganizer(mail.Event{ID: "ev6", CalendarID: "10", Title: "Dentiste", Start: a(4, 11, 0), End: a(4, 11, 45), Private: true}),
		{ID: "11", CalendarID: "10", Title: "Point de l’équipe", Start: a(1, 14, 0), End: a(1, 14, 30), OrganizerEmail: "claire.martin@exemple.fr", OrganizerName: "Claire Martin", Frequence: "WEE", Interval: 1, Response: mail.ResponseWaiting,
			Participants: []mail.Participant{{Name: me.Name, Email: me.Email, Response: mail.ResponseWaiting}}},
		{ID: "8", CalendarID: "10", Title: "Réunion de rentrée", Location: "Grande salle", Start: a(2, 10, 0), End: a(2, 11, 30), OrganizerEmail: "claire.martin@exemple.fr", OrganizerName: "Claire Martin", Response: mail.ResponseWaiting,
			Participants: []mail.Participant{{Name: me.Name, Email: me.Email, Response: mail.ResponseWaiting}}, Description: "Présentation du planning de l’année."},
	}
}

// invitationDemo is the message that carries the unanswered invitation.
func invitationDemo(l []mail.Event) mail.Thread {
	e := l[slices.IndexFunc(l, func(e mail.Event) bool { return e.ID == "8" })]
	inv := e
	when := e.Start.AddDate(0, 0, -5)
	m := mail.Message{ID: "8", FolderID: "2", Subject: e.Title, From: e.OrganizerName, Email: e.OrganizerEmail, Initials: "CM", Snippet: "Invitation : " + e.Title, Date: when, To: "moi",
		Paragraphs: []string{e.Description}, ReplyTo: mail.Address{Name: e.OrganizerName, Email: e.OrganizerEmail}, Invitation: &inv}
	return mail.Thread{Conversation: mail.Conversation{ID: "8", FolderID: "2", From: e.OrganizerName, Email: e.OrganizerEmail, Initials: "CM", Subject: e.Title, Snippet: m.Snippet, Date: when, Count: 1},
		Messages: []mail.Message{m}}
}

// Calendars lists the account's calendars, then those shared with it.
func (s *Store) Calendars(context.Context) ([]mail.Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []mail.Folder
	for _, d := range s.folders {
		if d.View == "appointment" {
			out = append(out, d)
		}
	}
	return out, nil
}

// datesSeries expands an event up to fin, as the server would.
func datesSeries(b mail.Event, end time.Time) []time.Time {
	if b.Frequence == "" {
		return []time.Time{b.Start}
	}
	step := max(1, b.Interval)
	var out []time.Time
	keep := func(d time.Time) bool {
		last := !b.EndSeries.IsZero() && d.After(b.EndSeries.AddDate(0, 0, 1))
		if last || !d.Before(end) || len(out) >= 2000 || (b.Repeats > 0 && len(out) >= b.Repeats) {
			return false
		}
		out = append(out, d)
		return true
	}
	if b.Frequence == "WEE" && len(b.Days) > 0 {
		monday := b.Start.AddDate(0, 0, -(int(b.Start.Weekday())+6)%7)
		for j := 0; j < 20000; j++ {
			d := b.Start.AddDate(0, 0, j)
			week := int(d.Sub(monday).Hours()+12) / (24 * 7)
			code := mail.NamesDays[(int(d.Weekday())+6)%7].Code
			if week%step == 0 && slices.Contains(b.Days, code) && !keep(d) {
				break
			}
		}
		return out
	}
	for n := 0; ; n++ {
		d := b.Start
		switch b.Frequence {
		case "DAI":
			d = d.AddDate(0, 0, n*step)
		case "WEE":
			d = d.AddDate(0, 0, 7*n*step)
		case "MON":
			d = d.AddDate(0, n*step, 0)
		default:
			d = d.AddDate(n*step, 0, 0)
		}
		if !keep(d) {
			return out
		}
	}
}

func keyOccurrence(id, occurrence string) string { return id + "|" + occurrence }

// BusyDays gives the days of the occurrences, as GetMiniCal would, in the demo's time zone.
func (s *Store) BusyDays(ctx context.Context, calendars []mail.Folder, start, end time.Time) (map[string]bool, error) {
	evs, err := s.Events(ctx, calendars, start, end)
	if err != nil {
		return nil, err
	}
	loc := s.Timezone(ctx)
	out := map[string]bool{}
	for _, e := range evs {
		last := e.End.In(loc)
		if e.End.After(e.Start) {
			last = e.End.Add(-time.Nanosecond).In(loc)
		}
		first := e.Start.In(loc)
		from := time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, loc)
		for d := from; !d.After(last); d = d.AddDate(0, 0, 1) {
			if d.AddDate(0, 0, 1).After(start) && d.Before(end) {
				out[d.Format("2006-01-02")] = true
			}
		}
	}
	return out, nil
}

// Events expands the occurrences, as the server would.
func (s *Store) Events(_ context.Context, calendars []mail.Folder, start, end time.Time) ([]mail.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	color := map[string]mail.Folder{}
	for _, a := range calendars {
		color[a.ID] = a
	}
	var out []mail.Event
	for _, b := range s.events {
		c, ok := color[b.CalendarID]
		if !ok {
			continue
		}
		duration := b.End.Sub(b.Start)
		for _, d := range datesSeries(b, end) {
			e := b
			e.Start, e.End, e.Color, e.RGB = d, d.Add(duration), c.Color, c.RGB
			if b.Frequence != "" {
				e.Occurrence = d.UTC().Format("20060102T150405Z")
				e.Recurring = true
				lookupKey := keyOccurrence(b.ID, e.Occurrence)
				if s.cancelled[lookupKey] {
					continue
				}
				if x, ok := s.exceptions[lookupKey]; ok {
					occ := e.Occurrence
					e = x
					e.Occurrence, e.Recurring, e.Color, e.RGB, e.Tags = occ, true, c.Color, c.RGB, b.Tags
				}
			}
			if e.End.After(start) && e.Start.Before(end) {
				// As the server's list gives it: the location with the rooms, by their names, and
				// whether it has attendees (otherAtt), resources included.
				e.Location = mail.PlaceLabel(mail.PlaceOf(e.Rooms(), e.Location))
				e.Guests = len(e.Participants) > 0
				out = append(out, e)
			}
		}
	}
	return out, nil
}

func (s *Store) indexEv(id string) int {
	return slices.IndexFunc(s.events, func(e mail.Event) bool { return e.ID == id })
}

// CreateCalendar adds a displayed calendar, of this color.
func (s *Store) CreateCalendar(_ context.Context, name, color string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nameTaken(name, "", "") {
		return mail.ErrExistsAlready
	}
	f := mail.Folder{ID: s.newID(), Name: name, Short: name, Icon: "folder", View: "appointment", Color: color, Ticked: true}
	s.parents[f.ID] = ""
	s.folders = append(s.folders, f)
	return nil
}

// SubscribeCalendar adds a calendar with its address; the demo reads nothing from it.
func (s *Store) SubscribeCalendar(_ context.Context, name, color, address string, _ bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nameTaken(name, "", "") {
		return mail.ErrExistsAlready
	}
	f := mail.Folder{ID: s.newID(), Name: name, Short: name, Icon: "folder", View: "appointment", Color: color, Ticked: true, Feed: address}
	s.parents[f.ID] = ""
	s.folders = append(s.folders, f)
	return nil
}

// SyncCalendar has nothing to read again.
func (s *Store) SyncCalendar(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.ContainsFunc(s.folders, func(f mail.Folder) bool { return f.ID == id && f.Feed != "" }) {
		return mail.ErrNotFound
	}
	return nil
}

// Event reads a record.
func (s *Store) Event(_ context.Context, id, occurrence string) (*mail.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexEv(id)
	if i < 0 {
		return nil, mail.ErrNotFound
	}
	if x, ok := s.exceptions[keyOccurrence(id, occurrence)]; ok && occurrence != "" {
		x.Tags = s.events[i].Tags // the series' labels: a date does not carry its own
		return &x, nil
	}
	e := s.events[i]
	return &e, nil
}

// CreateEvent adds an event.
func (s *Store) CreateEvent(ctx context.Context, e mail.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rightRefused(e.CalendarID) {
		return mail.ErrRefused
	}
	e.ID, e.Organizer = "ev"+s.newID(), true
	e.Recurring = e.Frequence != ""
	if err := s.attachEvent(ctx, &e, nil); err != nil {
		return err
	}
	s.answerResources(&e)
	s.events = append(s.events, e)
	return nil
}

// EditEvent replaces an event, or its whole series.
func (s *Store) EditEvent(ctx context.Context, e mail.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexEv(e.ID)
	if i < 0 {
		return mail.ErrNotFound
	}
	if s.rightRefused(s.events[i].CalendarID) {
		return mail.ErrRefused
	}
	// Like the server: changing the time or the recurrence of a series erases its individual dates.
	a := s.events[i]
	if !a.Start.Equal(e.Start) || !a.End.Equal(e.End) || !a.SameRecurrence(e) {
		prefix := keyOccurrence(e.ID, "")
		maps.DeleteFunc(s.exceptions, func(k string, _ mail.Event) bool { return strings.HasPrefix(k, prefix) })
		maps.DeleteFunc(s.cancelled, func(k string, _ bool) bool { return strings.HasPrefix(k, prefix) })
	}
	e.Organizer, e.Tags = a.Organizer, a.Tags
	e.Recurring = e.Frequence != ""
	if err := s.attachEvent(ctx, &e, a.Attachments); err != nil {
		return err
	}
	s.answerResources(&e)
	s.events[i] = e
	return nil
}

// EditOccurrence makes an occurrence an exception to its series.
func (s *Store) EditOccurrence(ctx context.Context, e mail.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexEv(e.ID)
	if i < 0 || e.Occurrence == "" {
		return mail.ErrNotFound
	}
	if s.rightRefused(s.events[i].CalendarID) {
		return mail.ErrRefused
	}
	if s.exceptions == nil {
		s.exceptions = map[string]mail.Event{}
	}
	e.Organizer = s.events[i].Organizer
	old := s.events[i].Attachments
	if x, ok := s.exceptions[keyOccurrence(e.ID, e.Occurrence)]; ok {
		old = x.Attachments
	}
	if err := s.attachEvent(ctx, &e, old); err != nil {
		return err
	}
	s.exceptions[keyOccurrence(e.ID, e.Occurrence)] = e
	return nil
}

// TagEvent sets or removes a label on an event's series.
func (s *Store) TagEvent(_ context.Context, id, tag string, set bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexEv(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	if s.rightRefused(s.events[i].CalendarID) && !s.mayLabel(s.events[i].CalendarID) {
		return mail.ErrRefused
	}
	tags := slices.DeleteFunc(slices.Clone(s.events[i].Tags), func(t mail.Tag) bool { return strings.EqualFold(t.Name, tag) })
	if set {
		tags = append(tags, s.tagOf(tag))
	}
	s.events[i].Tags = tags
	return nil
}

// DeleteEvent cancels an event, or a single occurrence.
func (s *Store) DeleteEvent(_ context.Context, id, occurrence string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexEv(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	if s.rightRefused(s.events[i].CalendarID) {
		return mail.ErrRefused
	}
	if occurrence != "" {
		if s.cancelled == nil {
			s.cancelled = map[string]bool{}
		}
		s.cancelled[keyOccurrence(id, occurrence)] = true
		return nil
	}
	s.events = slices.Delete(s.events, i, i+1)
	return nil
}

// RespondInvitation replies to an invitation.
func (s *Store) RespondInvitation(_ context.Context, id, occurrence, verb string, _ mail.InviteReply) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	code := map[string]string{"ACCEPT": mail.ResponseAccepted, "TENTATIVE": mail.ResponseProvisional, "DECLINE": mail.ResponseRefused}[verb]
	i := s.indexEv(id)
	if i < 0 || code == "" {
		return mail.ErrNotFound
	}
	if occurrence != "" {
		if s.exceptions == nil {
			s.exceptions = map[string]mail.Event{}
		}
		lookupKey := keyOccurrence(id, occurrence)
		x, known := s.exceptions[lookupKey]
		if !known {
			x = s.events[i]
			start, err := time.Parse("20060102T150405Z", occurrence)
			if err != nil {
				return mail.ErrNotFound
			}
			duration := x.End.Sub(x.Start)
			x.Start, x.End, x.Occurrence = start.In(x.Start.Location()), start.In(x.Start.Location()).Add(duration), occurrence
		}
		x.Response = code
		s.exceptions[lookupKey] = x
	} else {
		s.events[i].Response = code
	}
	// Like the server: replying moves the invitation to the trash (zimbraPrefDeleteInviteOnReply).
	for c := range s.convs {
		for m := range s.convs[c].Messages {
			if inv := s.convs[c].Messages[m].Invitation; inv != nil && inv.ID == id {
				duplicate := *inv
				duplicate.Response = code
				s.convs[c].Messages[m].Invitation = &duplicate
				s.convs[c].Messages[m].FolderID = "3"
				s.convs[c].FolderID = "3"
			}
		}
	}
	return nil
}

// TickCalendar says whether a calendar is displayed.
func (s *Store) TickCalendar(_ context.Context, id string, ticked bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.position(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	s.folders[i].Ticked = ticked
	return nil
}

// ExcludeFreeBusy keeps the choice on the calendar.
func (s *Store) ExcludeFreeBusy(_ context.Context, id string, excluded bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.position(id)
	if i < 0 || s.folders[i].View != "appointment" {
		return mail.ErrNotFound
	}
	s.folders[i].NoFreeBusy = excluded
	return nil
}

// Availabilities: Claire is always busy from 10 to 11 a.m.
func (s *Store) Availabilities(ctx context.Context, addresses []string, start, end time.Time, excludeUID string) (map[string][]mail.Slot, error) {
	out := map[string][]mail.Slot{}
	s.resourceAvailabilities(out, addresses, start, end)
	for _, a := range addresses {
		switch {
		case strings.EqualFold(a, "claire.martin@exemple.fr"):
			// Busy from 10:00 to 11:00 on working days.
			for d := midnightIn(start, s.zone()); d.Before(end); d = d.AddDate(0, 0, 1) {
				if w := d.Weekday(); w == time.Saturday || w == time.Sunday {
					continue
				}
				if b, e := d.Add(10*time.Hour), d.Add(11*time.Hour); b.Before(end) && e.After(start) {
					out[a] = append(out[a], mail.Slot{Start: b, End: e, State: "b"})
				}
			}
		case strings.EqualFold(a, meDemo.Email):
			l, err := s.ownSlots(ctx, start, end, excludeUID)
			if err != nil {
				return nil, err
			}
			out[a] = l
		}
	}
	return out, nil
}

// ownSlots is the fictitious account's free/busy: its events, as they show it (busy, tentative,
// away), but those it declined and the one excluded.
func (s *Store) ownSlots(ctx context.Context, start, end time.Time, excludeUID string) ([]mail.Slot, error) {
	calendars, err := s.Calendars(ctx)
	if err != nil {
		return nil, err
	}
	events, err := s.Events(ctx, calendars, start, end)
	if err != nil {
		return nil, err
	}
	var out []mail.Slot
	for _, e := range events {
		state := map[string]string{"B": "b", "T": "t", "O": "u"}[cmp.Or(e.Availability, "B")]
		if state == "" || e.Cancelled || e.Response == mail.ResponseRefused || excludeUID != "" && e.UID == excludeUID || e.WholeDay && e.Availability == "" {
			continue
		}
		out = append(out, mail.Slot{Start: e.Start, End: e.End, State: state})
	}
	return out, nil
}

// Timezone is the account's: the machine's at first.
func (s *Store) Timezone(context.Context) *time.Location { return s.zone() }

// zone reads it apart from the store's lock: Timezone is called from anywhere.
func (s *Store) zone() *time.Location {
	s.tzMu.RLock()
	defer s.tzMu.RUnlock()
	return s.loc
}

// TimezoneID gives the account's time zone as the server keeps it.
func (s *Store) TimezoneID(context.Context) (string, error) { return s.zone().String(), nil }

// WriteTimezone changes it; an unknown one is refused, as the front never offers it.
func (s *Store) WriteTimezone(_ context.Context, id string) error {
	loc, err := time.LoadLocation(id)
	if err != nil || id == "" || id == "Local" {
		return fmt.Errorf("%w: time zone %q", mail.ErrRefused, id)
	}
	s.tzMu.Lock()
	defer s.tzMu.Unlock()
	s.loc = loc
	return nil
}

// Locale is the account's language, as it was set; "" when none was.
func (s *Store) Locale(context.Context) (string, error) {
	s.tzMu.RLock()
	defer s.tzMu.RUnlock()
	return s.locale, nil
}

// WriteLocale sets it, whatever the value: the page offers only what it chooses to.
func (s *Store) WriteLocale(_ context.Context, code string) error {
	s.tzMu.Lock()
	defer s.tzMu.Unlock()
	s.locale = code
	return nil
}

// Forwarded is an invitation the demo was asked to forward.
type Forwarded struct {
	ID, Occurrence string
	To             []mail.Address
	Note           string
}

// ForwardEvent keeps what it was asked: the demo sends nothing.
func (s *Store) ForwardEvent(_ context.Context, id, occurrence string, to []mail.Address, note string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexEv(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	if s.rightRefused(s.events[i].CalendarID) {
		return mail.ErrRefused
	}
	s.forwarded = append(s.forwarded, Forwarded{ID: id, Occurrence: occurrence, To: to, Note: note})
	return nil
}

// Proposed is a time proposed to an organizer, as the demo keeps it.
type Proposed struct {
	ID, Occurrence string
	mail.Proposal
}

// ProposeTime keeps what it was asked: the demo sends nothing, and the event does not change.
func (s *Store) ProposeTime(_ context.Context, id, occurrence string, p mail.Proposal) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexEv(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	if !s.events[i].Invite() {
		return mail.ErrRefused
	}
	s.proposals = append(s.proposals, Proposed{ID: id, Occurrence: occurrence, Proposal: p})
	return nil
}

// ResendInvitation keeps what was sent again: the demo sends nothing.
func (s *Store) ResendInvitation(_ context.Context, id, occurrence string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexEv(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	if !s.events[i].Organizer || len(s.events[i].Participants) == 0 {
		return mail.ErrRefused
	}
	s.resent = append(s.resent, Forwarded{ID: id, Occurrence: occurrence})
	return nil
}

// Resent says what was sent again, for the tests.
func (s *Store) Resent() []Forwarded {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.resent)
}

// ProposalEvent: the demo receives no proposal.
func (s *Store) ProposalEvent(context.Context, string) (string, string, error) {
	return "", "", mail.ErrNotFound
}

// Proposals says what was proposed, for the tests.
func (s *Store) Proposals() []Proposed {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.proposals)
}

// ForwardedEvents says what was forwarded, for the tests.
func (s *Store) ForwardedEvents() []Forwarded {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.forwarded)
}
