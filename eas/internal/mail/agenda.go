package mail

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Agendas particuliers.
const PrimaryCalendar = "10"

// Replies to an invitation, in Zimbra's vocabulary.
const (
	ResponseWaiting     = "NE"
	ResponseAccepted    = "AC"
	ResponseProvisional = "TE"
	ResponseRefused     = "DE"
)

// Participant is a person invited to an event.
type Participant struct {
	Name     string
	Email    string
	Response string
}

// Label is what is displayed for a participant.
func (p Participant) Label() string {
	if p.Name != "" {
		return p.Name
	}
	return p.Email
}

// LabelResponse states a reply in French.
func LabelResponse(r string) string {
	switch r {
	case ResponseAccepted:
		return "Accepté"
	case ResponseProvisional:
		return "Provisoire"
	case ResponseRefused:
		return "Refusé"
	}
	return "Sans réponse"
}

// Event is an occurrence of an event, or, read alone, its record. ID designates its invitation
// (the item that is modified); Occurrence distinguishes a date within a series.
type Event struct {
	ID         string
	Occurrence string // date of the occurrence (ridZ), to act on it alone
	CalendarID string

	Title, Location, Description string
	Start, End                   time.Time // End exclusive: an all-day event ends at midnight
	WholeDay                     bool

	Organizer      bool // the account organizes it
	OrganizerName  string
	OrganizerEmail string
	OrganizerBy    string // written on behalf of another, in a shared calendar
	SameCalendar   bool   // the modification does not change its calendar
	Participants   []Participant
	Response       string // the account's, if it is invited

	Recurring    bool
	Frequence    string    // « », DAI, WEE, MON or YEA
	Interval     int       // every N days, weeks... 0 or 1: each
	Days         []string  // days of a weekly repetition: MO, TU...
	EndSeries    time.Time // last day of the series, inclusive
	Repeats      int       // number of occurrences, if the series stops that way
	Availability string    // F free, B busy, T tentative, O away
	Private      bool
	Reminder     int // minutes before the start, 0 for none
	Color        string
	Cancelled    bool

	UID    string // iCalendar UID, shared by every copy of the event
	Method string // what a message carrying the event is: REQUEST, REPLY, CANCEL…
	RSVP   bool   // the organiser expects an answer
}

// NamesDays gives, in week order, the days of a repetition.
var NamesDays = []struct{ Code, Name string }{{"MO", "lundi"}, {"TU", "mardi"}, {"WE", "mercredi"}, {"TH", "jeudi"}, {"FR", "vendredi"}, {"SA", "samedi"}, {"SU", "dimanche"}}

// separatorInvitation closes the summary that Zimbra writes at the top of an invitation (subject,
// organizer, time, guests). The organizer's text comes after.
const separatorInvitation = "*~*~*~*~*~*~*~*~*~*"

// Notes is what the organizer wrote, without the server's summary, which restates the record.
func (e Event) Notes() string {
	if _, after, ok := strings.Cut(e.Description, separatorInvitation); ok {
		return strings.TrimSpace(after)
	}
	return e.Description
}

// DaysWorking is the working week.
var DaysWorking = []string{"MO", "TU", "WE", "TH", "FR"}

// SameDays compares two lists of days, whatever their order.
func SameDays(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// SameRecurrence says whether two events repeat the same way. Used so as not to rewrite a series
// that was not touched: it may carry rules that the screen does not represent.
func (e Event) SameRecurrence(o Event) bool {
	// Days are entered only for a weekly repetition. Elsewhere (the 2nd Tuesday of the
	// month), they stay in the original rule, which the screen does not rewrite.
	return e.Frequence == o.Frequence && max(1, e.Interval) == max(1, o.Interval) &&
		(e.Frequence != "WEE" || SameDays(e.Days, o.Days)) &&
		e.Repeats == o.Repeats && e.EndSeries.Equal(o.EndSeries)
}

// Recurrence describes a repetition in full words.
func (e Event) Recurrence() string {
	n := max(1, e.Interval)
	var t string
	switch e.Frequence {
	case "DAI":
		t = "Chaque jour"
		if n > 1 {
			t = fmt.Sprintf("Tous les %d jours", n)
		}
	case "WEE":
		t = "Chaque semaine"
		if n > 1 {
			t = fmt.Sprintf("Toutes les %d semaines", n)
		}
	case "MON":
		t = "Chaque mois"
		if n > 1 {
			t = fmt.Sprintf("Tous les %d mois", n)
		}
	case "YEA":
		t = "Chaque année"
		if n > 1 {
			t = fmt.Sprintf("Tous les %d ans", n)
		}
	default:
		return "Répété"
	}
	if e.Frequence == "WEE" && SameDays(e.Days, DaysWorking) {
		if n == 1 {
			t = "Du lundi au vendredi"
		} else {
			t += ", du lundi au vendredi"
		}
	} else if e.Frequence == "WEE" && len(e.Days) > 0 {
		var names []string
		for _, j := range NamesDays {
			if slices.Contains(e.Days, j.Code) {
				names = append(names, j.Name)
			}
		}
		t += " : " + strings.Join(names, ", ")
	}
	if !e.EndSeries.IsZero() {
		t += ", jusqu’au " + e.EndSeries.Format("02/01/2006")
	}
	if e.Repeats > 0 {
		t += fmt.Sprintf(", %d fois", e.Repeats)
	}
	return t
}

// Invite says whether the account is invited to this event, without organizing it.
func (e Event) Invite() bool { return !e.Organizer && e.OrganizerEmail != "" }

// ColorsCalendar are the colors offered to new calendars.
var ColorsCalendar = []string{"bleu", "sarcelle", "orange", "violet", "rose"}

// Slot is a time slot.
type Slot struct {
	Start, End time.Time
	State      string // b busy, t tentative, u away
}

// Calendar is what, in a Store, manages the calendar. Recurrences, exceptions and time zones remain
// the server's business: the front displays the occurrences it returns.
type Calendar interface {
	// Calendars lists the account's calendars, then those shared with it.
	Calendars(ctx context.Context) ([]Folder, error)
	// CreateCalendar adds a displayed calendar, of a color from the palette.
	CreateCalendar(ctx context.Context, name, color string) error
	// Events lists the occurrences of these calendars between two dates.
	Events(ctx context.Context, calendars []Folder, start, end time.Time) ([]Event, error)
	// Event reads a full record.
	// Event reads a record. occurrence, if given, designates a date of a series: a
	// date already modified has its own record.
	Event(ctx context.Context, id, occurrence string) (*Event, error)
	// CreateEvent adds an event, and invites its participants.
	CreateEvent(ctx context.Context, e Event) error
	// EditEvent replaces an event, or its whole series.
	EditEvent(ctx context.Context, e Event) error
	// EditOccurrence makes an occurrence an exception to its series.
	EditOccurrence(ctx context.Context, e Event) error
	// DeleteEvent cancels an event, or a single occurrence if occurrence is given.
	DeleteEvent(ctx context.Context, id, occurrence string) error
	// RespondInvitation replies to an invitation (ACCEPT, TENTATIVE or DECLINE). With an
	// occurrence, the reply applies only to that date; otherwise, to the whole series.
	RespondInvitation(ctx context.Context, id, occurrence, verb string) error
	// TickCalendar says whether a calendar is displayed. The choice is kept by the server.
	TickCalendar(ctx context.Context, id string, ticked bool) error
	// Availabilities says when these addresses are busy.
	Availabilities(ctx context.Context, addresses []string, start, end time.Time) (map[string][]Slot, error)
	// Timezone is the account's time zone.
	Timezone(ctx context.Context) *time.Location
}

// VerbValid says whether a reply to an invitation is recognized.
func VerbValid(v string) bool { return v == "ACCEPT" || v == "TENTATIVE" || v == "DECLINE" }

// AddressesParticipants splits an input: line breaks, commas or semicolons, except
// between quotes, where a comma is part of the name.
func AddressesParticipants(s string) []string {
	var out []string
	var b strings.Builder
	inside := false
	for _, r := range s {
		switch {
		case r == '"':
			inside = !inside
		case !inside && (r == ',' || r == ';' || r == '\n'):
			if t := strings.TrimSpace(b.String()); t != "" {
				out = append(out, t)
			}
			b.Reset()
			continue
		}
		b.WriteRune(r)
	}
	if t := strings.TrimSpace(b.String()); t != "" {
		out = append(out, t)
	}
	return out
}
