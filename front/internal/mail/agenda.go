// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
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

// InviteReply is how an answer goes, as Classic's menus offer it: the server's message, a note of
// one's own (« Modifier la réponse »), or nothing at all to the organizer (« Ne pas notifier
// l'organisateur »).
type InviteReply struct {
	Silent bool   // the organizer is not told; the answer is only written
	Note   string // the reply's text, instead of the server's; ignored when Silent
}

// Proposal is another time an invited account proposes to the organizer, as Classic's « Proposer
// un nouvel horaire ».
type Proposal struct {
	Start, End time.Time // End exclusive, as an event's
	WholeDay   bool
	Text       string // the message to the organizer: what is proposed, then a note (ProposalText)
}

// ProposalText is the message of a proposal, as Classic writes it (ZmCalItem._getDefaultBlurb): the
// time proposed, then, after the separator that ends a summary, the note.
func ProposalText(l *i18n.Lang, title, when, note string) string {
	return l.Tf("New time proposed\n\nSubject: %s\nTime: %s", title, when) + "\n\n" + separatorInvitation + "\n\n" + note
}

// Requested says whether a mail's invitation asks for an answer (REQUEST, or PUBLISH, which
// Classic answers the same way); a record read from the calendar has no method.
func (e Event) Requested() bool {
	return e.Method == "" || e.Method == "REQUEST" || e.Method == "PUBLISH"
}

// Participant is a person invited to an event.
type Participant struct {
	Name     string
	Email    string
	Response string
	Optional bool   // role OPT: a mail to all puts it in copy, as Classic does
	Resource string // ResourceRoom or ResourceEquipment for one of the server's resources
}

// Label is what is displayed for a participant.
func (p Participant) Label() string {
	if p.Name != "" {
		return p.Name
	}
	return p.Email
}

// LabelResponse states a reply.
func LabelResponse(l *i18n.Lang, r string) string {
	switch r {
	case ResponseAccepted:
		return l.T("Accepted")
	case ResponseProvisional:
		return l.T("Provisional")
	case ResponseRefused:
		return l.T("Declined")
	}
	return l.T("No answer")
}

// Event is an occurrence of an event, or, read alone, its record. ID designates its invitation
// (the item that is modified); Occurrence distinguishes a date within a series.
type Event struct {
	ID         string
	UID        string // the iCalendar identifier, the same at every guest's
	Occurrence string // date of the occurrence (ridZ), to act on it alone
	CalendarID string
	// Read is the invitation a record was read from, the date's own when it has one: the item whose
	// folder CalendarID is, in the mailbox its identifier names. Empty, it is ID.
	Read string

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
	// Guests: it has attendees besides its organizer, a room or equipment included, as the
	// server's summary says (otherAtt): known from a list, without reading each event.
	Guests bool

	Recurring    bool
	Frequence    string    // « », DAI, WEE, MON or YEA
	Interval     int       // every N days, weeks... 0 or 1: each
	Days         []string  // days of a weekly repetition: MO, TU...
	EndSeries    time.Time // last day of the series, inclusive
	Repeats      int       // number of occurrences, if the series stops that way
	Availability string    // F free, B busy, T tentative, O away
	Private      bool
	Reminder     int    // minutes before the start, 0 for none, ReminderAtStart at the time it starts
	Color        string // its calendar's
	RGB          string // its calendar's free color, if it has one
	Cancelled    bool
	// SeriesCancelled: the series itself is cancelled. A date cancelled alone (Cancelled with an Occurrence) leaves the series standing; a source that
	// cannot tell says false, and the page offers the date only.
	SeriesCancelled bool
	Method          string // read from a mail, its iCalendar method: REQUEST, REPLY, COUNTER, CANCEL…

	// What the file of a message says, when the source does not take the file for the event (the core: only the calendar's object is the
	// event, the file is the sender's word). FromFile: the calendar holds no such event, the card is drawn from the file alone, and no
	// answer is offered. FileCancels: the message announces a cancellation that the calendar's event does not carry. FileNewer: the file has a
	// higher SEQUENCE than the calendar's event. FileReplies: replies of the file that the calendar's event does not hold. Replied: the
	// replies the calendar's event does hold (a REPLY card says who answered).
	FromFile, FileCancels, FileNewer bool
	// NotApplied: why the source did not put the invitation of the message in the calendar, when it says (the core's code of the reason, a word the
	// page says in its own words; a code it does not know is still a reason). Answerable: the account may answer from the message all the same
	// (the source makes the event from it): the card then offers the answers. A card with neither says only that the calendar holds no such event.
	NotApplied string
	Answerable bool
	// NoAnswer: the card offers no answer: the event is the account's own meeting.
	NoAnswer             bool
	FileReplies, Replied []Participant
	Tags                 []Tag // the account's labels, on the whole series

	// Attachments are the record's files, as read. A write adds Files (upload ids) and carries
	// Reuse: parts of a mail, or, with no Msg, of the record itself. ReuseSet says the form chose
	// them; without it an edit keeps the record's own, as a drag in the grid must.
	Attachments []Attachment
	Files       []string
	Reuse       []Reuse
	ReuseSet    bool
}

// NamesDays gives, in week order, the days of a repetition; the names are keys.
var NamesDays = []struct{ Code, Name string }{{"MO", i18n.Mark("Monday|repeat day")}, {"TU", i18n.Mark("Tuesday|repeat day")}, {"WE", i18n.Mark("Wednesday|repeat day")}, {"TH", i18n.Mark("Thursday|repeat day")}, {"FR", i18n.Mark("Friday|repeat day")}, {"SA", i18n.Mark("Saturday|repeat day")}, {"SU", i18n.Mark("Sunday|repeat day")}}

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
func (e Event) Recurrence(l *i18n.Lang) string {
	n := max(1, e.Interval)
	var t string
	switch e.Frequence {
	case "DAI":
		t = l.T("Every day")
		if n > 1 {
			t = l.Tf("Every %d days", n)
		}
	case "WEE":
		t = l.T("Every week")
		if n > 1 {
			t = l.Tf("Every %d weeks", n)
		}
	case "MON":
		t = l.T("Every month")
		if n > 1 {
			t = l.Tf("Every %d months", n)
		}
	case "YEA":
		t = l.T("Every year")
		if n > 1 {
			t = l.Tf("Every %d years", n)
		}
	default:
		return l.T("Repeated")
	}
	if e.Frequence == "WEE" && SameDays(e.Days, DaysWorking) {
		if n == 1 {
			t = l.T("Monday to Friday")
		} else {
			t = l.Tf("%s, Monday to Friday", t)
		}
	} else if e.Frequence == "WEE" && len(e.Days) > 0 {
		var names []string
		for _, j := range NamesDays {
			if slices.Contains(e.Days, j.Code) {
				names = append(names, l.T(j.Name))
			}
		}
		t = l.Tf("%s: %s", t, strings.Join(names, ", "))
	}
	if !e.EndSeries.IsZero() {
		t = l.Tf("%s, until %s", t, e.EndSeries.Format(l.T("2006-01-02|date layout")))
	}
	if e.Repeats > 0 {
		t = l.Tf("%s, %d times", t, e.Repeats)
	}
	return t
}

// Invite says whether the account is invited to this event, without organizing it.
func (e Event) Invite() bool { return !e.Organizer && e.OrganizerEmail != "" }

// ColorsClassic are Classic's nine colors, in the order of its menu (ZmOrganizer.C_BLUE to
// C_ORANGE). They are the front's palette names: a CSS class each, a tint readable in light and dark.
var ColorsClassic = []string{"bleu", "cyan", "vert", "violet", "rouge", "jaune", "rose", "gris", "orange"}

// ColorsCalendar are the colors a new calendar takes, the first one no other has.
var ColorsCalendar = ColorsClassic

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
	// SubscribeCalendar adds a displayed calendar fed by an iCalendar address, which the server
	// reads at once and again later; excludeBusy keeps its events out of the account's free/busy.
	// ErrUnreadable: the server could not read the address.
	SubscribeCalendar(ctx context.Context, name, color, address string, excludeBusy bool) error
	// SyncCalendar has the server read a subscribed calendar's address again. ErrUnreadable as above.
	SyncCalendar(ctx context.Context, id string) error
	// Events lists the occurrences of these calendars between two dates.
	Events(ctx context.Context, calendars []Folder, start, end time.Time) ([]Event, error)
	// BusyDays gives the days on which these calendars have an occurrence between two dates, in the
	// account's time zone, as « 2006-01-02 »: the small calendar's days in bold (GetMiniCal).
	BusyDays(ctx context.Context, calendars []Folder, start, end time.Time) (map[string]bool, error)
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
	// TagEvent sets the label named tag on an event, its whole series, or removes it.
	TagEvent(ctx context.Context, id, tag string, set bool) error
	// RespondInvitation replies to an invitation (ACCEPT, TENTATIVE or DECLINE). With an
	// occurrence, the reply applies only to that date; otherwise, to the whole series.
	RespondInvitation(ctx context.Context, id, occurrence, verb string, reply InviteReply) error
	// ProposeTime proposes another time to the organizer of an invitation: the date given by
	// occurrence, or the whole series. The event does not change; the organizer accepts or not.
	ProposeTime(ctx context.Context, id, occurrence string, p Proposal) error
	// ResendInvitation sends an invitation the account organizes to all its participants again,
	// unchanged: the series, or, for a date already modified, that date alone.
	ResendInvitation(ctx context.Context, id, occurrence string) error
	// ProposalEvent finds the account's event a proposal received is about (a mail whose
	// invitation is a COUNTER): its identifier and, for a date of a series, that date.
	ProposalEvent(ctx context.Context, msg string) (id, occurrence string, err error)
	// TickCalendar says whether a calendar is displayed. The choice is kept by the server.
	TickCalendar(ctx context.Context, id string, ticked bool) error
	// ExcludeFreeBusy leaves an own calendar out of the free and busy times, or counts it again.
	ExcludeFreeBusy(ctx context.Context, id string, excluded bool) error
	// Availabilities says when these addresses are busy. excludeUID, when not empty, leaves out
	// the event of that iCalendar identifier: the one being changed does not hold its own place.
	Availabilities(ctx context.Context, addresses []string, start, end time.Time, excludeUID string) (map[string][]Slot, error)
	// Timezone is the account's time zone.
	Timezone(ctx context.Context) *time.Location
	// TimezoneID is that time zone as the server keeps it (zimbraPrefTimeZoneId), empty when it
	// has none; WriteTimezone changes it, for Classic too.
	TimezoneID(ctx context.Context) (string, error)
	WriteTimezone(ctx context.Context, id string) error
	// ForwardEvent sends the invitation to others, with a note, as Classic's « Transférer »
	// (ForwardAppointment): the whole series, or the date occurrence names. The server tells the
	// organizer, when the organizer has an account on it.
	ForwardEvent(ctx context.Context, id, occurrence string, to []Address, note string) error
	// EventAttachment returns one of an event's files, the series' or the date's own.
	EventAttachment(ctx context.Context, id, occurrence, part string) (*AttachmentBlob, error)
	// EventOriginal returns the invitation as the server keeps it, raw: the series' or the date's
	// own, as Classic's « Afficher l'original ».
	EventOriginal(ctx context.Context, id, occurrence string) (*AttachmentBlob, error)
	// ExportCalendar returns a calendar in iCalendar format, as Classic exports it.
	ExportCalendar(ctx context.Context, id string) (*AttachmentBlob, error)
	// ImportCalendar adds the events of an iCalendar file to a calendar, inviting no one. It says
	// how many the file holds, how many the server took, how many it already had (by UID: the
	// core leaves them as they are) and how many it refused or left aside.
	ImportCalendar(ctx context.Context, id string, ics []byte) (CalendarImport, error)
}

// CalendarImport says what became of the events of a file. Existing and Refused are part of Total
// without being Taken; a source that has no count of events it already had leaves Existing at zero.
type CalendarImport struct{ Total, Taken, Existing, Refused int }

// InvitationsUnsent is implemented by a source that does not send the invitations of the events it writes: the pages say, before the
// gesture, that the attendees are not told. (Neither source says so now: the core sends them; Zimbra always has.)
type InvitationsUnsent interface{ InvitationsUnsent() bool }

// NoAway is implemented by a source that has no word for « away » among the ways an event shows the account (the core: JSCalendar has free and
// busy, and tentative): the form does not offer it.
type NoAway interface{ NoAway() bool }

// NoAnswerNote is implemented by a source whose answer to an invitation cannot carry a word of one's own (the core: its REPLY has none): the
// form does not offer one, and a word asked all the same is refused.
type NoAnswerNote interface{ NoAnswerNote() bool }

// InvitationEvent is implemented by a source whose messages are not events (the core): it says the event of the calendar that the invitation
// of a message is, and its date when the file is one date of a series. The reading and the answer both ask it, so that a click answers what
// the card showed. ErrNotFound: the calendar holds no such event; ErrNotOffered: this message's invitation is not answered from here.
type InvitationEvent interface {
	InvitationEvent(ctx context.Context, msg string) (id, occurrence string, err error)
}

// NoProposal is implemented by a source that cannot propose another time to an organizer (the core: its iTIP has no COUNTER): the event
// page does not offer it.
type NoProposal interface{ NoProposal() bool }

// ResendOffering is implemented by a source that sends an invitation again only when the account can have it sent (the core: the server says
// so, account by account): the event page offers « send the invitation again » when it answers true, and the page and the request say the same.
// A source that does not implement it sends again for every account.
type ResendOffering interface {
	ResendOffered(ctx context.Context) bool
}

// ResendCounter is implemented by a source that knows whom an invitation sent again reaches: the number told, and an error when nobody is told
// or when someone invited cannot be reached. A source that does not implement it only says that the invitation went out (ResendInvitation).
type ResendCounter interface {
	ResendInvitationCounted(ctx context.Context, id, occurrence string) (told int, err error)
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

// NoDedupe is implemented by a source whose delivery decides what becomes of the copy that comes back when one writes to oneself (the core): the
// page of the sending offers no choice for it.
type NoDedupe interface{ NoDedupe() bool }

// NoReceiptAlways is implemented by a source that does not send a read receipt by itself (the core, until it gives the sender of the envelope,
// RFC 8098, 2.1): the page offers « ask » and « never », not « always ».
type NoReceiptAlways interface{ NoReceiptAlways() bool }

// NoClassic is implemented by a source whose settings are not those of the classic version (the core): the pages say that they apply to the
// account, on all its devices, not that they apply to the classic version too.
type NoClassic interface{ NoClassic() bool }

// What a source may not hold yet, for Unoffering: the modules and the sections of the settings the menus, the palette, the help and the
// shortcuts leave out.
const (
	UnofferedFiles      = "files"
	UnofferedTasks      = "tasks"
	UnofferedAccounts   = "accounts"
	UnofferedForwarding = "forwarding"
	UnofferedBlocked    = "blocked"
	UnofferedArchive    = "archive"
	// UnofferedCalendarCard: the card of the calendar settings (the view on opening, the working week, the reminder…).
	// UnofferedCalendarNewEvent: in that card, the reminder and the calendar a new event goes in: the core keeps neither.
	UnofferedCalendarCard     = "calendar-card"
	UnofferedCalendarNewEvent = "calendar-new-event"
	// UnofferedCalendarRights and UnofferedInvitations: the cards of the calendar's permissions and of the invitations' settings.
	UnofferedCalendarRights = "calendar-rights"
	UnofferedInvitations    = "invitation-settings"
	// UnofferedSharedSearch: a search that reaches the mail of the accounts shared with this one, so that a folder of a share narrows it. The core's reads the account alone.
	UnofferedSharedSearch = "shared-search"
)

// UnofferedKeys are all the keys: a key that is not one is a mistake, and the pages refuse it.
var UnofferedKeys = []string{UnofferedFiles, UnofferedTasks, UnofferedAccounts, UnofferedForwarding, UnofferedBlocked, UnofferedArchive, UnofferedCalendarCard, UnofferedCalendarNewEvent, UnofferedCalendarRights, UnofferedInvitations, UnofferedSharedSearch}

// Unoffering is implemented by a source that does not offer some modules or settings sections yet (the core): the menus do not list them. The
// keys are the Unoffered… constants.
type Unoffering interface{ Unoffered(key string) bool }

// InvitationReplier is implemented by a source that answers the invitation of a message its calendar does not hold (the core: it makes the
// meeting in the calendar from the message, with the answer: CalendarEvent/answerOffered). send says whether the answer goes to the organizer.
// eventID is the event it made (occurrence: the date of a series that was answered), "" when a refusal leaves nothing in the calendar. The card offers the answers when the event says so
// (Event.Answerable), and the request asks the source again: the source judges what it is asked, as it did for the card.
type InvitationReplier interface {
	AnswerInvitation(ctx context.Context, msg, verb string, send bool) (eventID, occurrence string, err error)
}
