// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/lecture"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// SettingsSection is an entry of the left column of the preferences.
type SettingsSection struct {
	ID, Title, Icon string
	Key             string // what mail.Unoffering says for a section a source may not hold yet; empty: always listed
	Active          bool
}

var settingsSections = []SettingsSection{
	{ID: "general", Title: i18n.Mark("General"), Icon: "gear"},
	{ID: "personas", Title: i18n.Mark("Personas"), Icon: "user"},
	{ID: "comptes", Key: mail.UnofferedAccounts, Title: i18n.Mark("External accounts"), Icon: "inbox"},
	{ID: "signatures", Title: i18n.Mark("Signatures"), Icon: "pen"},
	{ID: "filtres", Title: i18n.Mark("Filters"), Icon: "tagicon"},
	{ID: "absence", Title: i18n.Mark("Automatic reply"), Icon: "reply"},
	{ID: "transfert", Key: mail.UnofferedForwarding, Title: i18n.Mark("Forwarding"), Icon: "forward"},
	{ID: "delegues", Title: i18n.Mark("Delegates"), Icon: "user"},
	{ID: "contacts", Title: i18n.Mark("Contacts"), Icon: "user"},
	{ID: "agenda", Title: i18n.Mark("Calendar"), Icon: "cal"},
	{ID: "partages", Title: i18n.Mark("Sharing"), Icon: "fichiers"},
	{ID: "confiance", Title: i18n.Mark("Trusted senders"), Icon: "valide"},
	{ID: "bloques", Key: mail.UnofferedBlocked, Title: i18n.Mark("Blocked and allowed"), Icon: "junk"},
	{ID: "archive", Key: mail.UnofferedArchive, Title: i18n.Mark("Import/Export"), Icon: "archive"},
	{ID: "securite", Title: i18n.Mark("Security"), Icon: "bouclier"},
	{ID: "aide", Title: i18n.Mark("Help"), Icon: "search"},
}

// Colors are the accent colors offered, in the card « Couleur ».
func (SettingsView) Colors() []mail.ColorChoice { return mail.Colors }

// MiniCalendarSetting is the card of the small calendar in Courrier.
type MiniCalendarSetting struct{ On bool }

// SettingsHeader is what every preferences page shows around its articles.
type SettingsHeader struct {
	CSRF, Done, Error string
	Section           string
	Sections          []SettingsSection
	Theme             string // chosenTheme
	Color             string // the account's accent color (mail.FrontPrefs.Color); empty, blue
	TabAccount        string // the account of the session, carried by the page (data-compte)
	// Identities: the personas are the identities of the account (mail.IdentityBased): one address, one name, one signature each.
	Identities bool
	// PlainAbsence: the automatic reply of this source is a message and its dates (mail.PlainAbsence): nothing for the outside, the calendar or the reminder.
	PlainAbsence bool
	// SieveRules: the sorting rules are a Sieve script (mail.SieveRules): the screen offers what the script can say.
	SieveRules bool
}

func (s *Server) settingsHeader(w http.ResponseWriter, r *http.Request, section string) SettingsHeader {
	e := SettingsHeader{CSRF: tokenCSRF(w, r), Section: section, Sections: slices.DeleteFunc(slices.Clone(settingsSections), func(e SettingsSection) bool { return e.Key != "" && !s.offers(e.Key) }), Theme: chosenTheme(r), Color: frontOf(r.Context()).Color, TabAccount: s.tabAccount(r), Identities: s.identityBased(), PlainAbsence: s.plainAbsence(), SieveRules: s.sieveRules()}
	for i := range e.Sections {
		e.Sections[i].Title = lang(r).T(e.Sections[i].Title)
		e.Sections[i].Active = e.Sections[i].ID == section
	}
	return e
}

// QuotingView is the « Citation » card: how a reply and a forward include the message answered,
// and the prefix of a quoted row in plain text (mail.Info).
type QuotingView struct {
	Reply, Forward mail.Quoting
	Prefix         string
}

// SettingsView is what the settings page receives.
type SettingsView struct {
	SettingsHeader
	ComposeText    bool // new messages in plain text (zimbraPrefComposeFormat)
	Quoting        *QuotingView
	Reminder       bool             // the reminder of a forgotten attachment (mail.Info.AttachmentReminder)
	MarkRead       int              // seconds before an opened conversation is read; 0 at once, -1 never
	ByMessage      bool             // the list shows messages one by one (zimbraPrefGroupMailBy)
	AfterDelete    string           // what opens after a deletion (mail.SelectNext…); empty when unreadable
	SaveToSent     bool             // a copy of what is sent goes to Envoyés
	Dedupe         string           // the copies sent to oneself (mail.DedupeNone…); empty when unreadable
	Order          string           // a conversation's order, « recent » first or « ancien »; empty when unreadable
	Front          *mail.FrontPrefs // the front's own settings of the account; nil when unreadable
	ArchiveTargets []mail.Folder    // the folders one may archive into: the account's own mail folders
	ArchiveMissing bool             // the folder chosen is no longer one: Archives serves
	DelegatedSave  string           // where the copy goes of what is sent for another (mail.DelegatedSave…); empty when unreadable
	SignaturePlace string           // in a reply, the signature « dessus » or « dessous » the text answered; empty when unreadable
	Images         string           // remote images shown « toujours » or for the « confiance » only; empty when unreadable
	ImageProxy     bool             // they then go through the front's image proxy
	Receipts       mail.ReceiptPolicy
	ReceiptsFixed  bool                 // the source sends none by itself and the choice is not kept: the page says that the question is always asked
	Notices        *mail.NoticePrefs    // nil when unreadable: the card is not offered
	Contacts       *mail.ContactPrefs   // the address book's preferences, read from the server
	Search         *mail.SearchPrefs    // the folders a search looks into; nil when unreadable: no card
	MailNotice     *mail.MailNotice     // nil when unreadable, or neither offered nor on: no card
	Access         *mail.ExternalAccess // POP and IMAP; nil when unreadable
	PopSinceShown  string               // Access.PopSince in the account's zone, as a quote shows a date
	Timezones      []TimezoneChoice     // nil when unreadable, likewise
	TimezoneNow    string               // the time it is in the account's zone
	Languages      []LanguageChoice     // nil when the source does not write it, or unreadable: no card
	LanguageKept   string               // the account's language that the catalogue lacks, "" otherwise
	HelpPalette    []HelpRow
	HelpOperators  []HelpOperator
	HelpGroups     []HelpGroup
	Personas       []PersonaRow
	Signatures     []SignatureRow
	Absence        mail.Absence
	From, To       string
	FromTime       string // the absence's hours (mail.Absence.Hours), in the account's zone
	ToTime         string
	Direction      string // "envoi" for rules on sent mail
	Rules          []RuleView
	RuleError      string // the last error the delivery met running the script of the rules, when the source says it
	TrustedSenders []TrustedView
	Off            map[string]bool // the cards of the settings the source does not keep (mail.SettingsOffered)
	Received       []ReceivedView
	Given          []GivenView // the shares the account gives (partages_donnes.go)
	Security       SecurityView
	Calendar       *CalendarSettingsView // nil when unreadable: the card is not offered
	CalendarOff    bool                  // the source does not keep the calendar's settings: no card, and no word about them
	MiniCalendar   *MiniCalendarSetting  // the small calendar in Courrier (mail.FrontPrefs); nil when unreadable
	Rights         *RightsView           // who may see the free/busy times, invite (autorisations.go); nil when unreadable
	Invitations    *InvitationsView      // added by themselves, refused, copied (invitations.go); nil when unreadable
	BusyCalendars  []BusyCalendarView    // the own calendars, counted or not in the free/busy times (libre_occupe.go)
	SenderCards    []SenderCardView      // the lists the server offers
	SendersRead    bool                  // the lists could be read
	Forwarding     *ForwardingView       // nil when unreadable
	Delegates      *DelegatesView        // nil when unreadable (delegues.go)
	Archive        *ArchiveView          // nil when unreadable (tgz.go)
	External       *ExternalView         // nil when unreadable (comptes_externes.go)
}

// ForwardingView is the Transfert section. Before a new address, or before the local copy is
// dropped, the save waits for a confirmation: the mail would go elsewhere.
type ForwardingView struct {
	mail.Forwarding
	Typed      string   // the addresses as the field shows them
	Confirm    bool     // the confirmation is asked
	Pending    []string // the addresses to confirm
	AskNoLocal bool     // and the local copy dropped
}

func forwardingView(f mail.Forwarding) *ForwardingView {
	return &ForwardingView{Forwarding: f, Typed: strings.Join(f.Addresses, ", ")}
}

// SenderCardView is a list of senders blocked or allowed.
type SenderCardView struct {
	ID, Title, Help string
	Entries         []string
	Max             int
	Input           string // what was typed, kept after a refusal
}

// The two lists, as Classic names them.
const (
	listBlocked = "bloques"
	listAllowed = "autorises"
)

// refuseCSRF answers a form whose token is missing or wrong.
func refuseCSRF(w http.ResponseWriter, r *http.Request) {
	http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
}

func senderCards(l mail.SenderLists) []SenderCardView {
	var out []SenderCardView
	if l.MaxBlocked > 0 {
		out = append(out, SenderCardView{ID: listBlocked, Title: i18n.Mark("Block mail from"), Entries: l.Blocked, Max: l.MaxBlocked,
			Help: i18n.Mark("The server filter treats their mail as junk.")})
	}
	if l.MaxAllowed > 0 {
		out = append(out, SenderCardView{ID: listAllowed, Title: i18n.Mark("Allow mail from"), Entries: l.Allowed, Max: l.MaxAllowed,
			Help: i18n.Mark("The server filter never treats their mail as junk.")})
	}
	return out
}

// changeSenderLists applies the form to the lists: an entry removed, or entries added. It says
// what is wrong with them.
func changeSenderLists(r *http.Request, l *mail.SenderLists) (string, bool) {
	lg := lang(r)
	target, other, max, otherName := &l.Blocked, l.Allowed, l.MaxBlocked, "allowed"
	switch r.PostFormValue("liste") {
	case listBlocked:
	case listAllowed:
		target, other, max, otherName = &l.Allowed, l.Blocked, l.MaxAllowed, "blocked"
	default:
		return "", false
	}
	switch r.PostFormValue("op") {
	case "retirer":
		*target = slices.DeleteFunc(*target, func(x string) bool { return strings.EqualFold(x, r.PostFormValue("adresse")) })
		return "", true
	case "ajouter":
	default:
		return "", false
	}
	entries, invalid := mail.ReadSenderEntries(r.PostFormValue("adresses"))
	switch {
	case max == 0:
		return lg.T("The server does not offer this list for this account."), true
	case len(invalid) > 0:
		return lg.Tf("Neither an address nor a domain: %s. A domain is written @example.com, or @.example.com with its subdomains.", strings.Join(invalid, ", ")), true
	case len(entries) == 0:
		return lg.T("Write an address or a domain."), true
	}
	for _, e := range entries {
		if mail.HasSenderEntry(other, e) {
			if otherName == "allowed" {
				return lg.Tf("%s is already among the allowed senders: remove it from that list first.", e), true
			}
			return lg.Tf("%s is already among the blocked senders: remove it from that list first.", e), true
		}
		if !mail.HasSenderEntry(*target, e) {
			*target = append(*target, e)
		}
	}
	if len(*target) > max {
		return lg.Tf("The server limits this list to %d entries.", max), true
	}
	return "", true
}

// CalendarSettingsView is the Agenda section: Classic's calendar preferences.
type CalendarSettingsView struct {
	InitialView               string
	Views                     [][2]string
	Weekdays                  []WeekdayChoice // the seven, Sunday first, as Classic lists them
	Days                      []WorkDayRow    // from the first day of the week
	Reminders, Durations      []Choice        // for a new event
	Calendars                 []Choice        // those it may go in
	ShowDeclined, WeekNumbers bool
	NoReminder                bool // the source keeps neither the reminder nor the calendar of a new event: the card does not ask them
}

// Choice is an option of a list. Value is what the form sends.
type Choice struct {
	Value, Label string
	Selected     bool
}

// reminderChoices are Classic's reminders, the current one added when it is another, as set
// elsewhere: saving untouched keeps it.
func reminderChoices(l *i18n.Lang, current int) []Choice {
	offered := mail.RemindersOffered
	if !slices.Contains(offered, current) {
		offered = append(slices.Clone(offered), current)
		slices.Sort(offered)
	}
	out := make([]Choice, len(offered))
	for i, m := range offered {
		out[i] = Choice{Value: strconv.Itoa(m), Label: mail.ReminderLabel(l, m), Selected: m == current}
	}
	return out
}

// durationChoices, likewise, in minutes.
func durationChoices(current time.Duration) []Choice {
	l := mail.DurationsOffered
	if !slices.Contains(l, current) {
		l = append(slices.Clone(l), current)
		slices.Sort(l)
	}
	out := make([]Choice, len(l))
	for i, d := range l {
		out[i] = Choice{Value: strconv.Itoa(int(d.Minutes())), Label: mail.DurationLabel(d), Selected: d == current}
	}
	return out
}

// WeekdayChoice is a day offered as the first of the week.
type WeekdayChoice struct {
	Value    int
	Name     string
	Selected bool
}

// WorkDayRow is a day's working hours.
type WorkDayRow struct {
	Value      int
	Name       string
	On         bool
	Start, End string
}

// calendarSettings shows the preferences; calendars are those a new event may go in.
func calendarSettings(l *i18n.Lang, p mail.CalendarPrefs, calendars []mail.Folder, extras bool) *CalendarSettingsView {
	v := &CalendarSettingsView{InitialView: p.InitialView, Views: mail.CalendarViews, Reminders: reminderChoices(l, p.Reminder),
		Durations: durationChoices(p.Duration), ShowDeclined: p.ShowDeclined, WeekNumbers: p.WeekNumbers, NoReminder: !extras}
	for _, c := range calendars {
		v.Calendars = append(v.Calendars, Choice{Value: c.ID, Label: c.Name, Selected: c.ID == p.DefaultCalendar})
	}
	for d := range 7 {
		v.Weekdays = append(v.Weekdays, WeekdayChoice{Value: d, Name: dayName(l, time.Weekday(d)), Selected: time.Weekday(d) == p.FirstDay})
	}
	for _, d := range p.WeekDays() {
		w := p.Work[d]
		v.Days = append(v.Days, WorkDayRow{Value: int(d), Name: dayName(l, d), On: w.On, Start: mail.Clock(w.Start), End: mail.Clock(w.End)})
	}
	return v
}

// calendarOfForm reads the Agenda card, and says what is wrong with it. A day off keeps its hours
// when they read, Classic's otherwise: Classic writes some for every day.
func calendarOfForm(r *http.Request, extras bool) (mail.CalendarPrefs, string) {
	lg := lang(r)
	p := mail.CalendarPrefs{InitialView: r.PostFormValue("vue")}
	first, err := strconv.Atoi(r.PostFormValue("premier"))
	if mail.PrefOfView(p.InitialView) == "" || err != nil || first < 0 || first > 6 {
		return mail.DefaultCalendarPrefs(), lg.T("Choose the opening view and the first day of the week.")
	}
	p.FirstDay = time.Weekday(first)
	if problem := newEventsOfForm(r, &p, extras); problem != "" {
		return p, problem
	}
	defaults := mail.ReadWorkingHours(mail.DefaultWorkingHours)
	problem := ""
	for d := range 7 {
		n := strconv.Itoa(d)
		start, okStart := mail.ReadClock(r.PostFormValue("debut-" + n))
		end, okEnd := mail.ReadClock(r.PostFormValue("fin-" + n))
		p.Work[d] = mail.WorkDay{On: r.PostFormValue("travail-"+n) != "", Start: start, End: end}
		switch {
		case okStart && okEnd && start < end:
		case !p.Work[d].On:
			p.Work[d].Start, p.Work[d].End = defaults[d].Start, defaults[d].End
		case problem == "" && (!okStart || !okEnd):
			problem = lg.Tf("Give the working hours of %s.", lowerFirst(lg, dayName(lg, time.Weekday(d))))
		case problem == "":
			problem = lg.Tf("On %s, the working day must end after it starts.", lowerFirst(lg, dayName(lg, time.Weekday(d))))
		}
	}
	return p, problem
}

// newEventsOfForm reads what new events start with, and what the views show. A form without
// them (one opened before they came, an older test) says nothing of them: see keepNewEvents.
func newEventsOfForm(r *http.Request, p *mail.CalendarPrefs, extras bool) string {
	lg := lang(r)
	if r.PostFormValue("nouveaux") == "" {
		return ""
	}
	p.ShowDeclined, p.WeekNumbers = r.PostFormValue("refuses") != "", r.PostFormValue("semaines") != ""
	if !extras {
		// The source keeps the length alone: the reminder and the calendar are the account's own, see keepNewEvents.
		minutes, err := strconv.Atoi(r.PostFormValue("duree"))
		if err != nil {
			p.Duration = mail.DefaultCalendarPrefs().Duration
			return lg.T("Choose the duration of new events.")
		}
		p.Duration = time.Duration(minutes) * time.Minute
		return ""
	}
	p.DefaultCalendar = r.PostFormValue("defaut")
	reminder, errReminder := strconv.Atoi(r.PostFormValue("rappel"))
	minutes, errDuration := strconv.Atoi(r.PostFormValue("duree"))
	if errReminder != nil || errDuration != nil || p.DefaultCalendar == "" {
		d := mail.DefaultCalendarPrefs()
		p.Reminder, p.Duration = d.Reminder, d.Duration
		return lg.T("Choose the reminder, the duration and the calendar of new events.")
	}
	p.Reminder, p.Duration = reminder, time.Duration(minutes)*time.Minute
	return ""
}

// keepNewEvents gives a form without them the account's own.
func keepNewEvents(r *http.Request, p *mail.CalendarPrefs, current mail.CalendarPrefs, extras bool) {
	if !extras {
		p.Reminder, p.DefaultCalendar = current.Reminder, current.DefaultCalendar
	}
	if r.PostFormValue("nouveaux") == "" {
		p.Reminder, p.Duration, p.DefaultCalendar = current.Reminder, current.Duration, current.DefaultCalendar
		p.ShowDeclined, p.WeekNumbers = current.ShowDeclined, current.WeekNumbers
	}
}

var (
	markupTags = regexp.MustCompile(`<[^>]+>`)
	jumpsHTML  = regexp.MustCompile(`(?i)<br\s*/?>|</p>\s*<p[^>]*>`)
)

func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	section := cmp.Or(r.PathValue("section"), settingsSections[0].ID)
	if !slices.ContainsFunc(settingsSections, func(e SettingsSection) bool { return e.ID == section }) {
		http.NotFound(w, r)
		return
	}
	if v, ok := s.viewSettings(w, r, section); ok {
		s.render(w, r, "reglages", v)
	}
}

// refuseSetting redisplays the page with the reason for the refusal. keep puts the input back in
// it: nobody is made to retype a text because a date was wrong.
func (s *Server) refuseSetting(w http.ResponseWriter, r *http.Request, section, pattern string, keep func(*SettingsView)) {
	v, ok := s.viewSettings(w, r, section)
	if !ok {
		return
	}
	v.Done, v.Error = "", lang(r).Say(pattern)
	keep(&v)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusUnprocessableEntity)
	s.render(w, r, "reglages", v)
}

var messagesSettings = map[string]string{"confirme": i18n.Mark("Confirmed. Do the gesture again."), "double-auth-desactivee": i18n.Mark("Two-factor authentication turned off."),
	"mot-de-passe":         i18n.Mark("Password changed. The other browsers open on this account will have to sign in again."),
	"application-revoquee": i18n.Mark("Application password revoked."), "appareil-revoque": i18n.Mark("Trust removed."), "signature": i18n.Mark("Signature saved."), "signature-supprimee": i18n.Mark("Signature deleted."),
	"persona": i18n.Mark("Persona saved."), "compte-externe": i18n.Mark("External account saved."), "compte-externe-supprime": i18n.Mark("External account deleted: its folder and its messages stay."),
	"compte-externe-supprime-corbeille":     i18n.Mark("External account deleted, and its folder moved to the trash."),
	"compte-externe-supprime-dossier-reste": i18n.Mark("External account deleted, but its folder could not go to the trash."),
	"releve":                                i18n.Mark("Collection started: the messages arrive in the account's folder."), "persona-supprime": i18n.Mark("Persona deleted."), "absence": i18n.Mark("Automatic reply saved."), "regle": i18n.Mark("Rule saved."), "regle-supprimee": i18n.Mark("Rule deleted."), "confiance": i18n.Mark("Address removed."), "monter": i18n.Mark("Share added to your list."), "redaction": i18n.Mark("Composing saved."), "liste": i18n.Mark("Grouping of the list saved."), "rapide": i18n.Mark("Quick reply saved."), "archivage": i18n.Mark("Archiving saved."), "accuses": i18n.Mark("Read receipts saved."), "avis": i18n.Mark("New mail notices saved."), "contacts": i18n.Mark("Contacts saved."), "recherche": i18n.Mark("Folders to search saved."), "avis-courriel": i18n.Mark("Notice by message saved."), "apres": i18n.Mark("Choice after a deletion saved."), "envoi": i18n.Mark("Sending saved."), "ordre": i18n.Mark("Order of the conversations saved."), "copie-delegue": i18n.Mark("Copy of the sendings for another saved."), "place-signature": i18n.Mark("Place of the signature saved."), "images": i18n.Mark("Remote images saved."), "citation": i18n.Mark("Quotation saved."), "acces": i18n.Mark("Access of the other clients saved."), "lecture": i18n.Mark("Reading saved."), "agenda": i18n.Mark("Calendar saved."), "mini-calendrier": i18n.Mark("Mini-calendar saved."), "touches": i18n.Mark("Shortcuts saved."), "couleur": i18n.Mark("Colour saved."), "autorisations": i18n.Mark("Permissions saved."), "invitations": i18n.Mark("Invitations saved."), "libre-occupe": i18n.Mark("Busy hours saved."), "fuseau": i18n.Mark("Time zone saved."), "langue": i18n.Mark("Language saved."), "bloques": i18n.Mark("List saved."), "transfert": i18n.Mark("Forwarding saved."), "transfert-admin": i18n.Mark("Forwarding was turned off by the administrator. The address still saved will be removed by them. Your messages are kept here again."),
	"delegue": i18n.Mark("Delegation saved. A message tells the person."), "delegue-retire": i18n.Mark("Right removed. A message tells the person."),
	"delegue-sans-avis":        i18n.Mark("Delegation saved, but the message that was to tell the person could not be sent."),
	"delegue-retire-sans-avis": i18n.Mark("Right removed, but the message that was to tell the person could not be sent."),
	"partage-retire":           i18n.Mark("Access removed."), "partage-retire-prevenu": i18n.Mark("Access removed. A message tells the person."),
	"partage-retire-sans-avis": i18n.Mark("Access removed, but the message that was to tell the person could not be sent."),
	"partage-renvoye":          i18n.Mark("Notification sent."), "partage-modifie": i18n.Mark("Rights changed."),
	"partage-modifie-prevenu":   i18n.Mark("Rights changed. A message tells the person."),
	"partage-modifie-sans-avis": i18n.Mark("Rights changed, but the message that was to tell the person could not be sent."),
	"application-retiree":       i18n.Mark("Access removed: the application no longer reads your mailbox."),
	"application-retiree-reste": i18n.Mark("Access removed: the application no longer reads your mailbox. Its application password, now unusable, could not be removed from the account; it will be on a later visit to this page."),
	"application-deja-retiree":  i18n.Mark("This access had already been removed."),
	"mcp-active":                i18n.Mark("MCP access turned on: you can connect an application."),
	"mcp-desactive":             i18n.Mark("MCP access turned off: no connected application reads your mailbox any more."),
	"mcp-desactive-reste":       i18n.Mark("MCP access turned off: no connected application reads your mailbox any more. An application password, now unusable, could not be removed from the account; it will be on a later visit to this page."),
	"application-renouvelee":    i18n.Mark("Access renewed: its new end date is in the list of connected applications.")}

func settingsMessage(l *i18n.Lang, ok string) string {
	if m, found := messagesSettings[ok]; found {
		return l.T(m)
	}
	return ""
}

// viewSettings reads what one section shows, and nothing else: a section that cannot be read must
// not keep the others from opening.
func (s *Server) viewSettings(w http.ResponseWriter, r *http.Request, section string) (SettingsView, bool) {
	ctx := r.Context()
	v := SettingsView{SettingsHeader: s.settingsHeader(w, r, section)}
	v.Done = settingsMessage(lang(r), r.URL.Query().Get("ok"))
	var err error
	switch section {
	case "securite":
		v.Security, err = s.securityView(r, v.CSRF)
	case "personas":
		v.Personas, err = s.personaRows(r)
	case "signatures":
		v.Signatures, err = s.signatureRows(r)
		if info, e := s.store.Info(ctx); e == nil {
			v.SignaturePlace = map[bool]string{true: "dessous", false: "dessus"}[info.SignatureBelow]
		} else {
			s.log.Warn("signatures: place", "err", e)
		}
	case "absence":
		if v.Absence, err = s.store.Absence(ctx); err == nil {
			// A message written elsewhere with formatting only: its text, cleaned, is what the page shows (and saving keeps).
			if v.Absence.Message == "" && v.Absence.HTML != "" {
				v.Absence.Message = strings.TrimSpace(inText(`<div>` + sanitize(lecture.PolicySignature, v.Absence.HTML) + `</div>`))
			}
			// The account's days, as they were typed (absenceOfForm).
			loc := s.store.Timezone(ctx)
			if !v.Absence.From.IsZero() {
				v.From = v.Absence.From.In(loc).Format("2006-01-02")
			}
			if !v.Absence.To.IsZero() {
				v.To = v.Absence.To.In(loc).Format("2006-01-02")
			}
			if v.Absence.Hours {
				v.FromTime, v.ToTime = v.Absence.From.In(loc).Format("15:04"), v.Absence.To.In(loc).Format("15:04")
			}
		}
	case "filtres":
		var rules []mail.Rule
		var set mail.FilterSet
		set, v.Direction = filterSetOf(r)
		if rules, err = s.store.Rules(ctx, set); err == nil {
			names := s.namesFolders(ctx)
			for _, e := range rules {
				rv := RuleView{Rule: e, If: ifRule(lang(r), e), Then: thenRule(lang(r), e, names)}
				// A script names its folder: one the account no longer has (or has put in the trash) is made again by the rule, under this name.
				rv.Absent = s.sieveRules() && e.Folder != "" && names[e.Folder] == ""
				v.Rules = append(v.Rules, rv)
			}
			if s.sieveRules() {
				if st, e := s.sieve.RuleStatus(ctx); e == nil {
					v.RuleError = st.Error
				}
			}
		}
	case "partages":
		var received []mail.ShareReceived
		if received, err = s.store.SharesReceived(ctx); err == nil {
			for _, p := range received {
				v.Received = append(v.Received, ReceivedView{p, lang(r)})
			}
			v.Given, err = s.sharesGiven(ctx)
		}
	case "confiance":
		var l []string
		if l, err = s.store.TrustedSenders(ctx); err == nil {
			for _, e := range l {
				v.TrustedSenders = append(v.TrustedSenders, TrustedView{Value: e, Shown: mail.TrustedShown(e)})
			}
		}
	case "contacts":
		var p mail.ContactPrefs
		if p, err = s.store.ContactPrefs(ctx); err == nil {
			v.Contacts = &p
		}
	case "agenda":
		var p mail.CalendarPrefs
		var calendars []mail.Folder
		// A source that keeps no calendar setting does not show the card: it would refuse every change.
		extras := s.offers(mail.UnofferedCalendarNewEvent)
		switch {
		case !s.offers(mail.UnofferedCalendarCard):
		case !s.cardOffered(ctx, mail.CardCalendar):
			v.CalendarOff = true
		default:
			if p, err = s.store.CalendarPrefs(ctx); err == nil {
				if extras {
					calendars, err = s.calendarsWritten(r)
				}
				if err == nil {
					v.Calendar = calendarSettings(lang(r), p, calendars, extras)
				}
			}
		}
		if f, e := s.store.FrontPrefs(ctx); e == nil {
			if !f.NoMiniCalendar {
				v.MiniCalendar = &MiniCalendarSetting{On: f.MiniCalendar}
			}
		} else {
			s.log.Warn("front settings: mini calendar", "err", e)
		}
		v.Rights = s.calendarRights(ctx)
		v.Invitations = s.invitations(ctx)
		v.BusyCalendars = s.busyCalendars(ctx)
	case "bloques":
		var l mail.SenderLists
		if l, err = s.store.SenderLists(ctx); err == nil {
			v.SenderCards, v.SendersRead = senderCards(l), true
		}
	case "transfert":
		var f mail.Forwarding
		if f, err = s.store.Forwarding(ctx); err == nil {
			v.Forwarding = forwardingView(f)
		}
	case "delegues":
		var l []mail.Delegate
		if l, err = s.store.Delegates(ctx); err == nil {
			v.Delegates = &DelegatesView{List: l}
		}
		// Unreadable, the card is not offered: the delegates open.
		if info, e := s.store.Info(ctx); e == nil {
			v.DelegatedSave = mail.ReadDelegatedSave(info.DelegatedSave)
		} else {
			s.log.Warn("delegates: copy of sent mail for another", "err", e)
		}
	case "general":
		v.Off = map[string]bool{}
		for _, c := range mail.Cards {
			v.Off[c] = !s.cardOffered(ctx, c)
		}
		if p, e := s.store.FrontPrefs(ctx); e == nil {
			v.Front = &p
			if l, e := s.store.Folders(mail.WithArchiveFolder(ctx, p.ArchiveFolder)); e == nil {
				v.ArchiveTargets = archiveTargets(l)
				v.ArchiveMissing = p.ArchiveFolder != "" && !slices.ContainsFunc(v.ArchiveTargets, func(f mail.Folder) bool { return f.ID == p.ArchiveFolder })
			} else {
				s.log.Warn("front settings: folders", "err", e)
			}
		} else {
			s.log.Warn("front settings", "err", e)
		}
		var info mail.Info
		if info, err = s.store.Info(ctx); err == nil {
			v.ComposeText, v.ByMessage, v.Reminder = info.ComposeText, info.ByMessage, info.AttachmentReminder
			if !v.Off[mail.CardQuoting] {
				v.Quoting = &QuotingView{Reply: info.ReplyQuoting, Forward: info.ForwardQuoting, Prefix: info.QuotePrefix}
			}
			if !v.Off[mail.CardAfterDel] {
				v.AfterDelete = mail.ReadAfterDelete(info.AfterDelete)
			}
			if !v.Off[mail.CardSending] {
				v.SaveToSent, v.Dedupe = info.SaveToSent, mail.ReadDedupe(info.DedupeSentToSelf)
			}
			if !v.Off[mail.CardOrder] {
				v.Order = map[bool]string{true: "recent", false: "ancien"}[info.NewestFirst]
			}
		}
		if !v.Off[mail.CardReading] {
			if n, e := s.store.MarkReadDelay(ctx); e == nil {
				v.MarkRead = n
			} else {
				s.log.Warn("reading: delay before read", "err", e)
			}
		}
		// Unreadable, the card is not offered: the rest of the section opens.
		if p, e := s.store.ReceiptPolicy(ctx); e == nil {
			v.Receipts = p
			v.ReceiptsFixed = v.Off[mail.CardReceipts] && p.Enabled
			v.Receipts.Enabled = p.Enabled && !v.ReceiptsFixed
		} else {
			s.log.Warn("read receipt preferences", "err", e)
		}
		if !v.Off[mail.CardImages] {
			if p, e := s.store.ImagePolicy(ctx); e == nil {
				v.Images, v.ImageProxy = map[bool]string{true: "toujours", false: "confiance"}[p.Always], s.images != nil
			} else {
				s.log.Warn("remote images", "err", e)
			}
		}
		if p, e := s.store.NoticePrefs(ctx); e == nil {
			v.Notices = &p
		} else {
			s.log.Warn("new mail notice preferences", "err", e)
		}
		if p, e := s.store.SearchPrefs(ctx); e == nil {
			v.Search = &p
		} else {
			s.log.Warn("folders to explore", "err", e)
		}
		if a, e := s.store.ExternalAccess(ctx); e == nil {
			v.Access = &a
			if !a.PopSince.IsZero() {
				v.PopSinceShown = dateAbsolute(i18n.From(ctx), a.PopSince.In(s.store.Timezone(ctx)))
			}
		} else {
			s.log.Warn("POP and IMAP access", "err", e)
		}
		if n, e := s.store.MailNotice(ctx); e != nil {
			s.log.Warn("notice per message", "err", e)
		} else if n.Offered || n.Enabled { // on, but no longer offered: the card stops it, nothing else
			v.MailNotice = &n
		}
		if id, e := s.zoneInUse(ctx); e == nil {
			v.Timezones = timezoneChoices(lang(r), id, s.now())
			v.TimezoneNow = s.now().In(s.store.Timezone(ctx)).Format("15:04")
		} else {
			s.log.Warn("account time zone", "err", e)
		}
		if z, ok := s.store.(zonedStore); ok && z.CanWriteLocale() {
			if pref, e := z.Locale(ctx); e == nil {
				v.Languages = languageChoices(lang(r), pref)
				if _, known := i18n.Lookup(pref); pref != "" && !known {
					v.LanguageKept = pref
				}
			}
		}
	case "archive":
		v.Archive, _, err = s.archiveView(ctx)
	case "comptes":
		v.External, err = s.externalView(ctx)
	case "aide":
		v.HelpPalette, v.HelpOperators, v.HelpGroups = s.helpOf(lang(r))
	}
	if err != nil && !s.readSettingFailed(w, r, err) {
		return v, false
	}
	return v, true
}

// readSettingFailed: an unreadable section does not prevent opening the others, except lost
// session.
func (s *Server) readSettingFailed(w http.ResponseWriter, r *http.Request, err error) bool {
	if errors.Is(err, mail.ErrSession) {
		s.failure(w, r, err)
		return false
	}
	s.log.Warn("settings", "err", err)
	return true
}

func (s *Server) writeSettings(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		refuseCSRF(w, r)
		return
	}
	ctx := r.Context()
	section := r.PathValue("section")
	if slices.Contains(mail.Cards, section) && !s.cardOffered(ctx, section) {
		http.Error(w, lang(r).T("this setting is not offered to this account"), http.StatusForbidden)
		return
	}
	var err error
	switch section {
	case "autorisations":
		s.writeRights(w, r)
		return
	case "invitations":
		s.writeInvitations(w, r)
		return
	case "libre-occupe":
		s.writeBusyCalendars(w, r)
		return
	case "absence":
		// Read at each saving: not offered, or unreadable, nothing is written, but the stop of a
		// reply still set (Absence.Set).
		var current mail.Absence
		if current, err = s.store.Absence(ctx); err != nil {
			break
		}
		if !current.Offered {
			if r.PostFormValue("arreter") != "1" {
				http.Error(w, lang(r).T("automatic reply is not offered to this account"), http.StatusForbidden)
				return
			}
			err = s.store.StopAbsence(ctx)
			break
		}
		a, pattern := s.absenceOfForm(r)
		a.Offered = true // the form shown again is the one offered
		if pattern != "" {
			s.refuseSetting(w, r, "absence", pattern, func(v *SettingsView) {
				v.Absence, v.From, v.To = a, r.PostFormValue("du"), r.PostFormValue("au")
				v.FromTime, v.ToTime = r.PostFormValue("du-heure"), r.PostFormValue("au-heure")
			})
			return
		}
		if err = s.store.WriteAbsence(ctx, a); err == nil && r.PostFormValue("rappel-offert") == "1" {
			err = s.store.WriteAbsenceReminder(ctx, a.Remind)
		}
	case "lecture":
		delay, ok := markReadOfForm(r)
		if !ok {
			s.refuseSetting(w, r, "general", lang(r).T("Give a delay from 1 to 3600 seconds."), func(v *SettingsView) { v.MarkRead = 1 })
			return
		}
		err = s.store.WriteMarkReadDelay(ctx, delay)
	case "agenda":
		// Only what the form offers: Classic's choices, the account's own, a calendar it may write.
		extras := s.offers(mail.UnofferedCalendarNewEvent)
		current, e := s.store.CalendarPrefs(ctx)
		var calendars []mail.Folder
		var e2 error
		if extras {
			calendars, e2 = s.calendarsWritten(r)
		}
		if err = cmp.Or(e, e2); err != nil {
			break
		}
		p, problem := calendarOfForm(r, extras)
		keepNewEvents(r, &p, current, extras)
		switch {
		case problem != "":
		case extras && !slices.Contains(mail.RemindersOffered, p.Reminder) && p.Reminder != current.Reminder,
			!slices.Contains(mail.DurationsOffered, p.Duration) && p.Duration != current.Duration,
			extras && !slices.ContainsFunc(calendars, func(c mail.Folder) bool { return c.ID == p.DefaultCalendar }) && p.DefaultCalendar != current.DefaultCalendar:
			problem = lang(r).T("This choice is not offered.")
		}
		if problem != "" {
			s.refuseSetting(w, r, "agenda", problem, func(v *SettingsView) { v.Calendar = calendarSettings(lang(r), p, calendars, extras) })
			return
		}
		err = s.store.WriteCalendarPrefs(ctx, p)
	case "bloques":
		var l mail.SenderLists
		if l, err = s.store.SenderLists(ctx); err != nil {
			break
		}
		problem, known := changeSenderLists(r, &l)
		if !known {
			http.Error(w, lang(r).T("unknown setting"), http.StatusBadRequest)
			return
		}
		if problem != "" {
			list, typed := r.PostFormValue("liste"), r.PostFormValue("adresses")
			s.refuseSetting(w, r, "bloques", problem, func(v *SettingsView) {
				for i := range v.SenderCards {
					if v.SenderCards[i].ID == list {
						v.SenderCards[i].Input = typed
					}
				}
			})
			return
		}
		err = s.store.WriteSenderLists(ctx, l.Blocked, l.Allowed)
	case "transfert":
		var f mail.Forwarding
		if f, err = s.store.Forwarding(ctx); err != nil {
			break
		}
		if !f.Enabled {
			// Not offered: only the stop of a forwarding still set, the copy kept here again.
			if r.PostFormValue("arreter") != "1" {
				http.Error(w, lang(r).T("automatic forwarding is not offered to this account"), http.StatusForbidden)
				return
			}
			err = s.store.WriteForwarding(ctx, nil, false)
			if errors.Is(err, mail.ErrRefused) {
				// The server keeps the address while forwarding is off for the account: the
				// messages are kept here again, and the address is the administrator's to take back.
				if err = s.store.KeepLocalCopy(ctx); err != nil {
					if errors.Is(err, mail.ErrRefused) {
						s.refuseSetting(w, r, "transfert", lang(r).T("The server refuses to stop this forwarding: ask the administrator."), func(*SettingsView) {})
						return
					}
					break
				}
				http.Redirect(w, r, s.prefix+"/reglages/transfert?ok=transfert-admin", http.StatusSeeOther)
				return
			}
			break
		}
		typed, asked := r.PostFormValue("adresses"), r.PostFormValue("sans-copie") == "1"
		addresses, noLocalCopy, problem := f.ReadForwarding(lang(r), typed, asked)
		if problem != "" {
			s.refuseSetting(w, r, "transfert", problem, func(v *SettingsView) {
				if v.Forwarding != nil {
					v.Forwarding.Typed, v.Forwarding.NoLocalCopy = typed, asked
				}
			})
			return
		}
		if f.NeedsConfirming(addresses, noLocalCopy) && r.PostFormValue("confirme") != "1" {
			v, ok := s.viewSettings(w, r, "transfert")
			if !ok {
				return
			}
			v.Done = ""
			v.Forwarding.Confirm, v.Forwarding.Pending, v.Forwarding.AskNoLocal = true, addresses, noLocalCopy
			v.Forwarding.Typed = strings.Join(addresses, ", ")
			s.render(w, r, "reglages", v)
			return
		}
		err = s.store.WriteForwarding(ctx, addresses, noLocalCopy)
	case "delegues":
		s.saveDelegates(w, r)
		return
	case "partages":
		s.writeGiven(w, r)
		return
	case "redaction":
		if err = s.store.WriteComposeFormat(ctx, r.PostFormValue("format") == formatText); err == nil && s.cardOffered(ctx, mail.CardReminder) {
			err = s.store.WriteAttachmentReminder(ctx, r.PostFormValue("rappel") == "1")
		}
	case "liste":
		byMessage := r.PostFormValue("par") == "message"
		if err = s.store.WriteByMessage(ctx, byMessage); err == nil {
			s.keepView(w, r, byMessage)
			// From the palette: identifiers change meaning, the folder opens again without one.
			if r.Header.Get("HX-Request") == "true" {
				w.Header().Set("HX-Redirect", s.prefix+"/d/"+url.PathEscape(cmp.Or(r.PostFormValue("dossier"), "2")))
				return
			}
		}
	case "acces":
		// Read at each saving: a part not offered is neither written nor accepted in the form.
		var current mail.ExternalAccess
		if current, err = s.store.ExternalAccess(ctx); err != nil {
			break
		}
		posted := func(names ...string) bool {
			return slices.ContainsFunc(names, func(n string) bool { return r.PostForm.Has(n) })
		}
		if !current.PopOffered && posted("pop", "depuis", "suppression", "indesirables") || !current.ImapOffered && posted("imap") ||
			!current.PopOffered && !current.ImapOffered {
			http.Error(w, lang(r).T("this access is not offered to this account"), http.StatusForbidden)
			return
		}
		next := current
		if current.PopOffered {
			next.Pop, next.PopSpam = r.PostFormValue("pop") == "1", r.PostFormValue("indesirables") == "1"
			switch r.PostFormValue("depuis") {
			case "tout":
				next.PopSince = time.Time{}
			case "maintenant":
				next.PopSince = s.now().UTC().Truncate(time.Second)
			case "garder":
				if current.PopSince.IsZero() {
					http.Error(w, lang(r).T("unknown setting"), http.StatusBadRequest)
					return
				}
			default:
				http.Error(w, lang(r).T("unknown setting"), http.StatusBadRequest)
				return
			}
			next.PopDelete = r.PostFormValue("suppression")
			if mail.ReadPopDelete(next.PopDelete) != next.PopDelete {
				http.Error(w, lang(r).T("unknown setting"), http.StatusBadRequest)
				return
			}
		}
		if current.ImapOffered {
			next.Imap = r.PostFormValue("imap") == "1"
		}
		err = s.store.WriteExternalAccess(ctx, next)
	case "citation":
		// Only Classic's choices: a reply includes nothing, the text, the last message, or the
		// message attached; a forward, the text or the message attached.
		reply, okReply := map[string]string{"rien": mail.QuoteNone, "texte": mail.QuoteBody, "dernier": mail.QuoteSmart, "piece": mail.QuoteAttach}[r.PostFormValue("reponse")]
		forward, okForward := map[string]string{"texte": mail.QuoteBody, "piece": mail.QuoteAttach}[r.PostFormValue("transfert")]
		prefix := r.PostFormValue("prefixe")
		if !okReply || !okForward || prefix != ">" && prefix != "|" {
			http.Error(w, lang(r).T("unknown setting"), http.StatusBadRequest)
			return
		}
		err = s.store.WriteQuoting(ctx,
			mail.Quoting{What: reply, Prefix: r.PostFormValue("reponse-prefixe") == "1", Headers: r.PostFormValue("reponse-entetes") == "1"},
			mail.Quoting{What: forward, Prefix: r.PostFormValue("transfert-prefixe") == "1", Headers: r.PostFormValue("transfert-entetes") == "1"}, prefix)
	case "images":
		choice := r.PostFormValue("images")
		if choice != "toujours" && choice != "confiance" {
			http.Error(w, lang(r).T("unknown setting"), http.StatusBadRequest)
			return
		}
		err = s.store.WriteDisplayImages(ctx, choice == "toujours")
	case "place-signature":
		place := r.PostFormValue("place")
		if place != "dessus" && place != "dessous" {
			http.Error(w, lang(r).T("unknown setting"), http.StatusBadRequest)
			return
		}
		err = s.store.WriteSignatureBelow(ctx, place == "dessous")
	case "archivage":
		// The folder, among the account's own (archiveTargets), and the main button; kept by the
		// account, the folder where Classic's archive zimlet keeps it. The session's copy goes.
		folder, button := r.PostFormValue("dossier"), r.PostFormValue("bouton")
		if button != "envoyer" && button != "archiver" {
			http.Error(w, lang(r).T("unknown setting"), http.StatusBadRequest)
			return
		}
		if folder != "" {
			var l []mail.Folder
			if l, err = s.store.Folders(ctx); err != nil {
				break
			}
			if !slices.ContainsFunc(archiveTargets(l), func(f mail.Folder) bool { return f.ID == folder }) {
				http.Error(w, lang(r).T("archive folder refused"), http.StatusBadRequest)
				return
			}
		}
		if err = s.store.WriteArchiving(ctx, folder, button == "archiver"); err == nil {
			s.dropFront(w, r)
		}
	case "couleur":
		// The front's own, kept by the account; the session's copy goes, the next page reads it.
		color := r.PostFormValue("couleur")
		if !mail.ColorKnown(color) {
			http.Error(w, lang(r).T("Unknown colour."), http.StatusBadRequest)
			return
		}
		if err = s.store.WriteColor(ctx, color); err == nil {
			s.dropFront(w, r)
		}
	case "touches":
		// The front's own, kept by the account; the session's copy goes, the next page reads it.
		keys := r.PostFormValue("touches")
		if keys != "on" && keys != "off" {
			http.Error(w, lang(r).T("unknown setting"), http.StatusBadRequest)
			return
		}
		if err = s.store.WriteKeys(ctx, keys == "off"); err == nil {
			s.dropFront(w, r)
			s.tellKeys(w, r, keys == "off") // at once: the page the browser goes back to is a settings page, which reads nothing of the account
		}
	case "mini-calendrier":
		// The front's own, kept by the account; the session's copy goes, the next page reads it.
		if err = s.store.WriteMiniCalendar(ctx, r.PostFormValue("mini") == "1"); err == nil {
			s.dropFront(w, r)
		}
	case "rapide":
		// The front's own, kept by the account (every device of it); the session's copy goes.
		on, place := r.PostFormValue("rapide"), r.PostFormValue("place")
		if (on != "oui" && on != "non") || !mail.QuickPlaceKnown(place) {
			http.Error(w, lang(r).T("unknown setting"), http.StatusBadRequest)
			return
		}
		if err = s.store.WriteQuickReply(ctx, on == "non", place); err == nil {
			s.dropFront(w, r)
		}
	case "ordre":
		order := r.PostFormValue("ordre")
		if order != "recent" && order != "ancien" {
			http.Error(w, lang(r).T("unknown setting"), http.StatusBadRequest)
			return
		}
		if err = s.store.WriteNewestFirst(ctx, order == "recent"); err == nil {
			s.keepOrder(w, r, order == "recent")
		}
	case "envoi":
		dedupe := r.PostFormValue("doublons")
		if u, ok := s.noAway.(mail.NoDedupe); ok && u.NoDedupe() {
			dedupe = mail.DedupeNone // the delivery decides: nothing to choose
		}
		if mail.ReadDedupe(dedupe) != dedupe {
			http.Error(w, lang(r).T("unknown setting"), http.StatusBadRequest)
			return
		}
		err = s.store.WriteSending(ctx, r.PostFormValue("envoyes") == "1", dedupe)
	case "apres":
		rule := r.PostFormValue("apres")
		if mail.ReadAfterDelete(rule) != rule {
			http.Error(w, lang(r).T("unknown setting"), http.StatusBadRequest)
			return
		}
		if err = s.store.WriteAfterDelete(ctx, rule); err == nil {
			s.keepAfter(w, r, rule)
		}
	case "accuses":
		p := mail.ReceiptPolicy{Send: r.PostFormValue("envoi"), Request: r.PostFormValue("demander") == "1"}
		if p.Send != mail.ReceiptsNever && p.Send != mail.ReceiptsAsk && p.Send != mail.ReceiptsAlways {
			http.Error(w, lang(r).T("unknown setting"), http.StatusBadRequest)
			return
		}
		err = s.store.WriteReceiptPolicy(ctx, p)
	case "recherche":
		// The store writes a preference only where the class of service offers it, read now;
		// unreadable, nothing is written.
		var p mail.SearchPrefs
		if p, err = s.store.SearchPrefs(ctx); err != nil {
			break
		}
		p.Junk, p.Trash, p.Shared = r.PostFormValue("dans-indesirables") == "1", r.PostFormValue("dans-corbeille") == "1", r.PostFormValue("dans-partages") == "1"
		err = s.store.WriteSearchPrefs(ctx, p)
	case "contacts":
		// The store writes a completion choice only where the class of service offers it, read
		// now; unreadable, nothing is written.
		var p mail.ContactPrefs
		if p, err = s.store.ContactPrefs(ctx); err != nil {
			break
		}
		p.AutoAdd, p.Gal, p.Shared = r.PostFormValue("ajout") == "1", r.PostFormValue("annuaire") == "1", r.PostFormValue("partages") == "1"
		err = s.store.WriteContactPrefs(ctx, p)
	case "avis":
		err = s.store.WriteNoticePrefs(ctx, mail.NoticePrefs{Desktop: r.PostFormValue("bureau") == "1", Title: r.PostFormValue("titre") == "1",
			Sound: r.PostFormValue("son") == "1", AllFolders: r.PostFormValue("dossiers") == "tous"})
	case "avis-courriel":
		// Something of each mail leaves the server: only when the class of service offers it, read
		// now; unreadable, nothing is written.
		var n mail.MailNotice
		if n, err = s.store.MailNotice(ctx); err != nil {
			break
		}
		on, typed := r.PostFormValue("actif") == "1", r.PostFormValue("adresse")
		if !n.Offered {
			// No longer offered, it can still be stopped: what makes data leave is refused, not
			// what stops it. The address stays as it is.
			if on || !n.Enabled {
				http.Error(w, lang(r).T("notice by message is not offered to this account"), http.StatusForbidden)
				return
			}
			err = s.store.WriteMailNotice(ctx, false, n.Address)
			break
		}
		address, problem := n.Read(lang(r), on, typed)
		if problem != "" {
			s.refuseSetting(w, r, "general", problem, func(v *SettingsView) {
				if v.MailNotice != nil {
					v.MailNotice.Enabled, v.MailNotice.Address = on, typed
				}
			})
			return
		}
		err = s.store.WriteMailNotice(ctx, on, address)
	case "fuseau":
		// Only what the list offers: the zone the account has, or one the server knows.
		id := r.PostFormValue("fuseau")
		current, e := s.zoneInUse(ctx)
		if e != nil {
			err = e
			break
		}
		if id != current && !timezoneOffered(id) {
			s.refuseSetting(w, r, "general", lang(r).T("This time zone is not offered."), func(*SettingsView) {})
			return
		}
		err = s.store.WriteTimezone(ctx, id)
	case "langue":
		z, ok := s.store.(zonedStore)
		if !ok || !z.CanWriteLocale() {
			http.NotFound(w, r)
			return
		}
		// Only what the catalogue has, or the value the account already has, and never nothing.
		code := r.PostFormValue("langue")
		pref, e := z.Locale(ctx)
		if e != nil {
			err = e
			break
		}
		if code == "" || (!slices.Contains(languageCodes(), code) && code != pref) {
			s.refuseSetting(w, r, "general", lang(r).T("This language is not offered."), func(*SettingsView) {})
			return
		}
		if !sameLanguage(pref, code) {
			err = z.WriteLocale(ctx, code)
		}
	case "confiance":
		err = s.store.RemoveTrustedSender(ctx, r.PostFormValue("adresse"))
	case "monter":
		if err = s.addShare(ctx, r); errors.Is(err, mail.ErrExistsAlready) {
			s.refuseSetting(w, r, "partages", lang(r).T("This share is already in your list, or a folder has its name."), func(*SettingsView) {})
			return
		}
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	page := map[string]string{"monter": "partages", "redaction": "general", "liste": "general", "accuses": "general", "avis": "general", "avis-courriel": "general",
		"lecture": "general", "apres": "general", "envoi": "general", "ordre": "general", "rapide": "general", "couleur": "general", "touches": "general", "archivage": "general", "images": "general", "citation": "general", "acces": "general", "place-signature": "signatures", "fuseau": "general", "langue": "general", "recherche": "general", "mini-calendrier": "agenda"}[section]
	http.Redirect(w, r, s.prefix+"/reglages/"+cmp.Or(page, section)+"?ok="+url.QueryEscape(section), http.StatusSeeOther)
}

// markReadOfForm reads the Lecture card: at once, never, or a delay of 1 to MarkReadMax seconds.
func markReadOfForm(r *http.Request) (int, bool) {
	switch r.PostFormValue("lu") {
	case "0":
		return 0, true
	case "-1":
		return mail.MarkReadNever, true
	case "delai":
		n, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("secondes")))
		return n, err == nil && n >= 1 && n <= mail.MarkReadMax
	}
	return 0, false
}

// absenceOfForm reads the automatic reply, and says what is wrong with the input.
func (s *Server) absenceOfForm(r *http.Request) (mail.Absence, string) {
	lg := lang(r)
	a := mail.Absence{Active: r.PostFormValue("active") != "", Message: r.PostFormValue("message"), Remind: r.PostFormValue("rappel") == "1",
		Outside: r.PostFormValue("exterieur"), OutsideMessage: r.PostFormValue("message-exterieur"),
		Calendar: r.PostFormValue("agenda") != "", Busy: r.PostFormValue("statut") == "occupe"}
	plain := s.plainAbsence()
	if plain { // a message and its dates: nothing for the outside, the calendar or the reminder
		a.Outside, a.OutsideMessage, a.Calendar, a.Busy, a.Remind = mail.OutsideSame, "", false, false, true
		if len(strings.ReplaceAll(a.Message, "\r\n", "\n")) > 64<<10 {
			return a, lg.T("The message is too long: 64 KiB at most.")
		}
	}
	read := func(field string) (time.Time, error) {
		v := r.PostFormValue(field)
		if v == "" {
			return time.Time{}, nil
		}
		// The account's days, as in Classic: the first instant of the day (where a change of hour skips midnight, time.Date would give the day before).
		t, err := time.Parse("2006-01-02", v)
		if err != nil {
			return time.Time{}, err
		}
		y, m, d := t.Date()
		return mail.DayStart(y, m, d, s.store.Timezone(r.Context())), nil
	}
	var errOf, errTo error
	a.From, errOf = read("du")
	a.To, errTo = read("au")
	if errOf != nil || errTo != nil {
		return a, lg.T("These dates are not valid.")
	}
	// Classic's « Toute la journée », checked unless the form says otherwise: a form without the
	// field (heures-offertes) keeps whole days.
	a.Hours = r.PostFormValue("heures-offertes") == "1" && r.PostFormValue("journee") != "1"
	if a.Hours {
		at := func(day time.Time, field string) (time.Time, bool) {
			h, err := time.Parse("15:04", r.PostFormValue(field))
			if err != nil || day.IsZero() {
				return day, false
			}
			return time.Date(day.Year(), day.Month(), day.Day(), h.Hour(), h.Minute(), 0, 0, day.Location()), true
		}
		var okOf, okTo bool
		a.From, okOf = at(a.From, "du-heure")
		a.To, okTo = at(a.To, "au-heure")
		if !okOf || !okTo {
			return a, lg.T("Give both dates and both times, or tick \"All day\".")
		}
		if !a.To.After(a.From) {
			return a, lg.T("The end must come after the start.")
		}
	}
	switch {
	case !a.From.IsZero() && !a.To.IsZero() && a.To.Before(a.From):
		return a, lg.T("The end date comes before the start date.")
	case a.Active && strings.TrimSpace(a.Message) == "":
		return a, lg.T("Write the message to send, or untick the automatic reply.")
	case a.Outside != mail.OutsideSame && a.Outside != mail.OutsideAll && a.Outside != mail.OutsideUnknown && a.Outside != mail.OutsideNone:
		return a, lg.T("Choose what outside senders receive.")
	case a.Active && (a.Outside == mail.OutsideAll || a.Outside == mail.OutsideUnknown) && strings.TrimSpace(a.OutsideMessage) == "":
		return a, lg.T("Write the message for the outside, or choose to send them the same one.")
	case a.Active && a.Calendar && (a.From.IsZero() || a.To.IsZero()):
		return a, lg.T("To block the calendar, give both dates of the absence.")
	}
	return a, ""
}

// nameInvalid says why a name is not suitable. Zimbra also refuses these characters: saying so here
// avoids a more obscure error.
func nameInvalid(l *i18n.Lang, name, empty, forbidden, explanation string) string {
	switch {
	case name == "":
		return empty
	case utf8.RuneCountInString(name) > 128:
		return l.T("This name is too long: 128 characters at most.")
	case name == "." || name == ".." || strings.ContainsAny(name, forbidden) || strings.IndexFunc(name, unicode.IsControl) >= 0:
		return explanation
	}
	return ""
}

func nameFolder(l *i18n.Lang, rawSource string) (name, pattern string) {
	name = strings.TrimSpace(rawSource)
	return name, nameInvalid(l, name, l.T("Give the folder a name."), "/:\"", l.T("A folder name cannot contain slashes, colons or quotation marks."))
}

// nameTag: the comma separates labels in Zimbra's responses.
func nameTag(l *i18n.Lang, rawSource string) (name, pattern string) {
	name = strings.TrimSpace(rawSource)
	return name, nameInvalid(l, name, l.T("Give the label a name."), "/:\",", l.T("A label name cannot contain slashes, colons, commas or quotation marks."))
}

// errorName explains refusals due to the chosen name; the rest is an ordinary failure.
func (s *Server) errorName(w http.ResponseWriter, r *http.Request, err error, alreadyTaken string) {
	switch {
	case errors.Is(err, mail.ErrExistsAlready):
		s.refuse(w, r, alreadyTaken)
	case errors.Is(err, mail.ErrNameRefused):
		s.refuse(w, r, lang(r).T("The server does not take this name."))
	default:
		s.failure(w, r, err)
	}
}

// back is the page the request comes from.
func (s *Server) back(r *http.Request) string {
	if u, err := url.Parse(r.Referer()); err == nil && strings.HasPrefix(u.Path, s.prefix+"/") {
		// The calendar view and date are in the request.
		if strings.HasPrefix(u.Path, s.prefix+"/agenda") {
			return u.RequestURI()
		}
		return u.Path
	}
	return s.prefix + "/"
}

// trust adds a sender to the trust list, from a message's banner.
func (s *Server) trust(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		refuseCSRF(w, r)
		return
	}
	address := strings.TrimSpace(r.PostFormValue("adresse"))
	if address == "" || strings.Count(address, "@") > 1 || strings.ContainsAny(address, " \t\r\n") {
		s.refuse(w, r, lang(r).T("This address is not valid."))
		return
	}
	if err := s.store.AddTrustedSender(r.Context(), address); err != nil {
		s.failure(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// newFolder creates a folder, at the root or under parent.
func (s *Server) newFolder(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		refuseCSRF(w, r)
		return
	}
	name, pattern := nameFolder(lang(r), r.PostFormValue("nom"))
	if pattern != "" {
		s.refuse(w, r, pattern)
		return
	}
	if err := s.store.CreateFolder(r.Context(), name, r.PostFormValue("parent"), ""); err != nil {
		s.errorName(w, r, err, lang(r).T("A folder already has this name at this place."))
		return
	}
	s.goTo(w, r, s.back(r))
}

// folderRequest finds the request's folder, whatever its module.
func (s *Server) folderRequest(w http.ResponseWriter, r *http.Request) (mail.Folder, bool) {
	f, err := s.findFolder(r.Context(), r.PathValue("id"))
	if err != nil {
		s.failure(w, r, err)
		return mail.Folder{}, false
	}
	return f, true
}

// findFolder looks for a folder in the mail, then in the other modules: for Zimbra, they are all
// folders, and they are managed the same way.
func (s *Server) findFolder(ctx context.Context, id string) (mail.Folder, error) {
	for _, read := range []func(context.Context) ([]mail.Folder, error){s.store.Folders, s.store.AddressBooks, s.store.ListsTasks, s.store.FoldersFiles, s.store.Calendars} {
		folders, err := read(ctx)
		if errors.Is(err, mail.ErrNotOffered) {
			continue // a source the account does not have (the core has no tasks nor files yet): the others are still looked into
		}
		if err != nil {
			return mail.Folder{}, err
		}
		for _, f := range folders {
			// A folder of the account has no Remote: an empty identifier finds nothing.
			if f.ID == id || (f.Remote != "" && f.Remote == id) {
				return f, nil
			}
		}
	}
	return mail.Folder{}, mail.ErrNotFound
}

// renameFolder changes the name of a personal folder.
func (s *Server) renameFolder(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		refuseCSRF(w, r)
		return
	}
	f, ok := s.folderRequest(w, r)
	if !ok {
		return
	}
	if f.Icon != "folder" || f.Share {
		s.refuse(w, r, lang(r).T("This folder cannot be renamed."))
		return
	}
	name, pattern := nameFolder(lang(r), r.PostFormValue("nom"))
	if pattern != "" {
		s.refuse(w, r, pattern)
		return
	}
	if read := map[string]func(context.Context) ([]mail.Folder, error){"appointment": s.store.Calendars, "contact": s.store.AddressBooks}[f.View]; read != nil {
		l, err := read(r.Context())
		if err != nil {
			s.failure(w, r, err)
			return
		}
		if nameDisplayedTaken(l, name, f.ID) {
			s.refuse(w, r, lang(r).T(alreadyTaken))
			return
		}
	}
	if err := s.store.RenameFolder(r.Context(), f.ID, name); err != nil {
		s.errorName(w, r, err, lang(r).T("A folder already has this name at this place."))
		return
	}
	s.goTo(w, r, s.back(r))
}

// allowed tells whether an action applies to this folder. The browser offers only those; the server
// checks it, because some are final.
func allowed(f mail.Folder, op mail.OpFolder) bool {
	switch op {
	case mail.FolderEmpty:
		return f.Icon == "trash" || f.Icon == "junk" || emptiable(f)
	case mail.FolderRemove:
		return f.Link
	case mail.FolderTrash:
		return f.Icon == "folder" && !f.Trash && !f.Share
	case mail.FolderRestore, mail.FolderDestroy:
		return f.Icon == "folder" && f.Trash && !f.Share
	}
	return false
}

// actFolder applies an action to the whole folder. The displayed page may disappear with it.
func (s *Server) actFolder(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		refuseCSRF(w, r)
		return
	}
	f, ok := s.folderRequest(w, r)
	if !ok {
		return
	}
	op := mail.OpFolder(r.PostFormValue("op"))
	if !allowed(f, op) {
		s.refuse(w, r, lang(r).T("This action is not possible on this folder."))
		return
	}
	if op == mail.FolderRestore && f.View == "document" {
		op = mail.RestoreToFiles // the root would put it beside Files, not inside
	}
	if err := s.store.ActFolder(r.Context(), f.ID, op); err != nil {
		s.errorName(w, r, err, lang(r).T("A folder already has this name at this place."))
		return
	}
	if op == mail.FolderEmpty {
		s.goTo(w, r, s.back(r))
		return
	}
	s.goTo(w, r, s.withoutThisPage(r, f.ID))
}

// newTag creates a label, from the sidebar.
func (s *Server) newTag(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		refuseCSRF(w, r)
		return
	}
	name, pattern := nameTag(lang(r), r.PostFormValue("nom"))
	if pattern != "" {
		s.refuse(w, r, pattern)
		return
	}
	if err := s.store.CreateTag(r.Context(), name); err != nil {
		s.errorName(w, r, err, lang(r).T("A label already has this name."))
		return
	}
	s.goTo(w, r, s.back(r))
}

// tagRequested finds the request's label.
func (s *Server) tagRequested(w http.ResponseWriter, r *http.Request) (mail.Folder, bool) {
	f, ok := s.folderRequest(w, r)
	if ok && !f.IsTag {
		s.refuse(w, r, lang(r).T("This is not a label."))
		return f, false
	}
	return f, ok
}

// withoutThisPage redirects to the home page if the originating page shows what has just
// disappeared.
func (s *Server) withoutThisPage(r *http.Request, id string) string {
	target := s.back(r)
	for _, m := range []struct{ page, fold string }{{"/d/", "/"}, {"/contacts/c/", "/contacts"}, {"/taches/l/", "/taches"}, {"/fichiers/d/", "/fichiers"}, {"/agenda/a/", "/agenda"}} {
		page := s.prefix + m.page + id
		if target == page || strings.HasPrefix(target, page+"/") {
			return s.prefix + m.fold
		}
	}
	return target
}

// renameTag changes the name of a label.
func (s *Server) renameTag(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		refuseCSRF(w, r)
		return
	}
	f, ok := s.tagRequested(w, r)
	if !ok {
		return
	}
	name, pattern := nameTag(lang(r), r.PostFormValue("nom"))
	if pattern != "" {
		s.refuse(w, r, pattern)
		return
	}
	if err := s.store.RenameTag(r.Context(), f.ID, name); err != nil {
		s.errorName(w, r, err, lang(r).T("A label already has this name."))
		return
	}
	// The demo's identifier follows the name: we do not stay on a page that no longer exists.
	s.goTo(w, r, s.withoutThisPage(r, f.ID))
}

// deleteTag removes a label from the account. Its messages remain.
func (s *Server) deleteTag(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		refuseCSRF(w, r)
		return
	}
	f, ok := s.tagRequested(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteTag(r.Context(), f.ID); err != nil {
		s.failure(w, r, err)
		return
	}
	s.goTo(w, r, s.withoutThisPage(r, f.ID))
}

// allRead marks a folder as read.
func (s *Server) allRead(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		refuseCSRF(w, r)
		return
	}
	// A share is marked on its owner's side: the local link has no unread count of its own.
	target := r.PathValue("dossier")
	if f, err := s.findFolder(r.Context(), target); err == nil && f.Remote != "" {
		target = f.Remote
	}
	if err := s.store.MarkRead(r.Context(), target); err != nil {
		s.failure(w, r, err)
		return
	}
	v := View{Folder: mail.Folder{ID: r.PathValue("dossier")}, Selection: r.URL.Query().Get("sel")}
	if err := s.autocomplete(r.Context(), &v); err != nil {
		s.failure(w, r, err)
		return
	}
	s.render(w, r, "liste-a-jour", v)
}

// original shows the message as it was received, in plain text: never interpreted by the browser,
// since it comes from outside and is displayed on the interface's origin.
func (s *Server) original(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.Original(r.Context(), r.PathValue("msg"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.serveOriginal(w, p)
}

// TrustedView is an entry of the trusted list: the value the source keeps, and what the page shows of it.
type TrustedView struct{ Value, Shown string }

// cardOffered says whether a card of the settings is kept by the source: all of them are, unless it says otherwise.
func (s *Server) cardOffered(ctx context.Context, card string) bool {
	return s.cards == nil || s.cards.SettingOffered(ctx, card)
}
