package demo

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func calendarsDemo() []mail.Folder {
	return []mail.Folder{
		{ID: mail.PrimaryCalendar, Name: "Agenda", Icon: "cal", View: "appointment", Color: "bleu", Ticked: true},
		{ID: "258", Name: "Équipe", Short: "Équipe", Icon: "folder", View: "appointment", Color: "sarcelle", Ticked: true},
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
		meOrganizer(mail.Event{ID: "ev2", CalendarID: "10", Title: "Revue du contrat", Location: "Visio", Start: a(1, 14, 0), End: a(1, 15, 30)}),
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

// Events expands the occurrences, as the server would.
func (s *Store) Events(_ context.Context, calendars []mail.Folder, start, end time.Time) ([]mail.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	color := map[string]string{}
	for _, a := range calendars {
		color[a.ID] = a.Color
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
			e.Start, e.End, e.Color = d, d.Add(duration), c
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
					e.Occurrence, e.Recurring, e.Color = occ, true, c
				}
			}
			if e.End.After(start) && e.Start.Before(end) {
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

// Event reads a record.
func (s *Store) Event(_ context.Context, id, occurrence string) (*mail.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexEv(id)
	if i < 0 {
		return nil, mail.ErrNotFound
	}
	if x, ok := s.exceptions[keyOccurrence(id, occurrence)]; ok && occurrence != "" {
		return &x, nil
	}
	e := s.events[i]
	return &e, nil
}

// CreateEvent adds an event.
func (s *Store) CreateEvent(_ context.Context, e mail.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rightRefused(e.CalendarID) {
		return mail.ErrRefused
	}
	e.ID, e.Organizer = "ev"+s.newID(), true
	e.Recurring = e.Frequence != ""
	s.events = append(s.events, e)
	return nil
}

// EditEvent replaces an event, or its whole series.
func (s *Store) EditEvent(_ context.Context, e mail.Event) error {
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
	e.Organizer = a.Organizer
	e.Recurring = e.Frequence != ""
	s.events[i] = e
	return nil
}

// EditOccurrence makes an occurrence an exception to its series.
func (s *Store) EditOccurrence(_ context.Context, e mail.Event) error {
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
	s.exceptions[keyOccurrence(e.ID, e.Occurrence)] = e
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
func (s *Store) RespondInvitation(_ context.Context, id, occurrence, verb string) error {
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

// Availabilities: Claire is always busy from 10 to 11 a.m.
func (s *Store) Availabilities(_ context.Context, addresses []string, start, _ time.Time) (map[string][]mail.Slot, error) {
	out := map[string][]mail.Slot{}
	for _, a := range addresses {
		if strings.EqualFold(a, "claire.martin@exemple.fr") {
			j := start.In(s.loc)
			d := time.Date(j.Year(), j.Month(), j.Day(), 10, 0, 0, 0, s.loc)
			out[a] = []mail.Slot{{Start: d, End: d.Add(time.Hour), State: "b"}}
		}
	}
	return out, nil
}

// Timezone is the machine's one.
func (s *Store) Timezone(context.Context) *time.Location { return s.loc }
