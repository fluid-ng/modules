// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	netmail "net/mail"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// EventView is an event placed in a view. Minute and Duration locate its box within the day:
// the browser positions it, the CSP forbidding writing it in the template.
type EventView struct {
	mail.Event
	Minute, Duration, Col, Cols int
	Hour                        string
	Continued                   bool // started on a previous day
	Editable                    bool
	Query                       string // identifies the occurrence in the addresses
	Shared                      bool   // its calendar is a share mounted here: its owner's replies, not the account's
}

// DayView is a day of a view.
type DayView struct {
	Date                           time.Time
	Key                            string
	Link                           string
	Today, OutsideMonth, Selection bool
	Busy                           bool // the small calendar of Courrier: one of the displayed calendars has an event that day
	AllDay, Timed, All             []EventView
	Rest                           int    // month: what does not fit in the cell
	Work                           string // grid: the working hours, « start-end » in minutes, « 0-0 » for a day off
}

// Week is the ISO 8601 number of the week a row starts with this day, as Classic counts in French
// (I18nMsg.useISO8601WeekNo): its fourth day decides, whatever the first day of the week.
func (j DayView) Week() int {
	_, n := j.Date.AddDate(0, 0, 3).ISOWeek()
	return n
}

// CalendarNavView is a line of the calendars column.
type CalendarNavView struct {
	mail.Folder
	AActions bool
}

// CalendarView is the Calendar module.
type CalendarView struct {
	View
	Calendars, Trashed               []CalendarNavView
	Mode, Title                      string
	Date                             time.Time
	Days                             []DayView
	Weeks                            [][]DayView
	List                             []DayView
	Mini                             [][]DayView
	MiniTitle, MiniBefore, MiniAfter string
	Previous, Next, Now              string
	Hours                            []string
	Base                             string   // address of the view, to switch it
	WeekHeads, MiniHeads             []string // the days' names, from the first day of the week
	WorkStart                        int      // grid: where the working hours start, in minutes, to scroll there
	Done                             string   // what an import did (agenda_ics.go)
	WeekNumbers                      bool     // the small calendar and the month show them
}

// SomeUnticked says whether a calendar of the column is hidden: « Tout cocher » shows them all, as
// Classic's CHECK_ALL. Otherwise they are all shown, and « Tout décocher » hides them all.
func (v CalendarView) SomeUnticked() bool {
	return slices.ContainsFunc(v.Calendars, func(c CalendarNavView) bool { return !c.Ticked })
}

// InGrid says whether the view shows an hour grid.
func (v CalendarView) InGrid() bool {
	return v.Mode == mail.ViewDay || v.Mode == mail.ViewWeek || v.Mode == mail.ViewWorkWeek
}

// ModeChoice is a view offered in the bar. Short, when there is one, replaces the name where the
// bar is short of room: the title keeps its place.
type ModeChoice struct{ ID, Name, Short string }

// Modes lists the offered views.
func (v CalendarView) Modes() []ModeChoice {
	var out []ModeChoice
	for _, m := range mail.CalendarViews {
		c := ModeChoice{ID: m[0], Name: m[1]}
		if c.ID == mail.ViewWorkWeek {
			c.Short = i18n.Mark("Work|view short")
		}
		out = append(out, c)
	}
	return out
}

func dateLongue(l *i18n.Lang, t time.Time) string {
	return l.Tf("%s %d %s %d", dayName(l, t.Weekday()), t.Day(), monthName(l, t.Month()), t.Year())
}

func midnight(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// marker gives a view's bounds, what is shown in it and its neighbors. The work week has the
// whole week's bounds, and the title of its worked days: the view picks them.
func marker(l *i18n.Lang, mode string, d time.Time, p mail.CalendarPrefs) (start, end, before, after time.Time, title string) {
	switch mode {
	case mail.ViewDay:
		start, end = midnight(d), midnight(d).AddDate(0, 0, 1)
		return start, end, start.AddDate(0, 0, -1), end, dateLongue(l, d)
	case mail.ViewMonth:
		first := time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, d.Location())
		start, end = p.WeekStart(first), p.WeekStart(first.AddDate(0, 1, 6))
		return start, end, first.AddDate(0, -1, 0), first.AddDate(0, 1, 0), titleMonth(l, d)
	case mail.ViewList:
		start, end = midnight(d), midnight(d).AddDate(0, 0, 30)
		return start, end, start.AddDate(0, 0, -30), end, l.Tf("From %s %s %d", numberDay(l, d), monthName(l, d.Month()), d.Year())
	}
	start, end = p.WeekStart(d), p.WeekStart(d).AddDate(0, 0, 7)
	first, last := start, end.AddDate(0, 0, -1)
	if mode == mail.ViewWorkWeek {
		for !p.Worked(first.Weekday()) {
			first = first.AddDate(0, 0, 1)
		}
		for !p.Worked(last.Weekday()) {
			last = last.AddDate(0, 0, -1)
		}
	}
	return start, end, start.AddDate(0, 0, -7), end, titleSpan(l, first, last)
}

// titleSpan writes the days from first to last: « 2 – 6 novembre 2026 ».
func titleSpan(l *i18n.Lang, first, last time.Time) string {
	switch {
	case first.Equal(last):
		return dateLongue(l, first)
	case first.Month() != last.Month():
		return l.Tf("%s %s – %s %s %d", numberDay(l, first), monthName(l, first.Month()), numberDay(l, last), monthName(l, last.Month()), last.Year())
	}
	return l.Tf("%s – %s %s %d", numberDay(l, first), numberDay(l, last), monthName(l, last.Month()), last.Year())
}

func titleMonth(l *i18n.Lang, d time.Time) string {
	r := []rune(monthName(l, d.Month()))
	return strings.ToUpper(string(r[:1])) + string(r[1:]) + " " + strconv.Itoa(d.Year())
}

// columns places overlapping events side by side.
func columns(l []EventView) {
	slices.SortStableFunc(l, func(a, b EventView) int {
		return cmp.Or(cmp.Compare(a.Minute, b.Minute), cmp.Compare(b.Duration, a.Duration))
	})
	for i := 0; i < len(l); {
		end, j := l[i].Minute+l[i].Duration, i+1
		for j < len(l) && l[j].Minute < end {
			end = max(end, l[j].Minute+l[j].Duration)
			j++
		}
		var cols []int
		for k := i; k < j; k++ {
			place := slices.IndexFunc(cols, func(f int) bool { return f <= l[k].Minute })
			if place < 0 {
				place = len(cols)
				cols = append(cols, 0)
			}
			l[k].Col, cols[place] = place, l[k].Minute+l[k].Duration
		}
		for k := i; k < j; k++ {
			l[k].Cols = len(cols)
		}
		i = j
	}
}

// distribute files the occurrences into their days. A multi-day event appears
// in each.
func distribute(evs []mail.Event, days []*DayView, calendars map[string]mail.Folder, loc *time.Location) {
	for _, e := range evs {
		d0, d1 := e.Start.In(loc), e.End.In(loc)
		for _, j := range days {
			startJ, endJ := j.Date, j.Date.AddDate(0, 0, 1)
			if !d1.After(startJ) || !d0.Before(endJ) {
				continue
			}
			f, known := calendars[e.CalendarID]
			v := EventView{Event: e, Hour: d0.Format("15:04"), Continued: d0.Before(startJ), Editable: known && f.Writable() && (e.Organizer || e.OrganizerEmail == ""),
				Shared: known && (f.Share || f.Link)}
			q := url.Values{"a": {e.CalendarID}, "s": {strconv.FormatInt(e.Start.UnixMilli(), 10)}, "f": {strconv.FormatInt(e.End.UnixMilli(), 10)}}
			if e.Response != "" {
				q.Set("p", e.Response) // an invitation's record does not give the account's reply
			}
			if e.Occurrence != "" {
				q.Set("o", e.Occurrence)
			}
			v.Query = q.Encode()
			if e.WholeDay || d1.Sub(d0) >= 24*time.Hour {
				j.AllDay = append(j.AllDay, v)
			} else {
				start, end := d0, d1
				if start.Before(startJ) {
					start = startJ
				}
				if end.After(endJ) {
					end = endJ
				}
				v.Minute, v.Duration = start.Hour()*60+start.Minute(), max(int(end.Sub(start).Minutes()), 20)
				j.Timed = append(j.Timed, v)
			}
		}
	}
	for _, j := range days {
		columns(j.Timed)
		// A multi-day event keeps its place from one day to the next.
		slices.SortStableFunc(j.AllDay, func(a, b EventView) int {
			return cmp.Or(a.Start.Compare(b.Start), cmp.Compare(a.Title, b.Title))
		})
		j.All = append(slices.Clone(j.AllDay), j.Timed...)
	}
}

func (s *Server) linkCalendar(mode string, d time.Time) string {
	return s.prefix + "/agenda?vue=" + mode + "&d=" + d.Format("2006-01-02")
}

// calendar displays a view.
func (s *Server) calendar(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	loc := s.store.Timezone(ctx)
	now := s.now().In(loc)
	prefs, err := s.store.CalendarPrefs(ctx)
	if err != nil {
		s.log.Warn("calendar preferences", "err", err)
		prefs = mail.DefaultCalendarPrefs()
	}
	// Without a view in the address, the one Classic opens on.
	mode := r.URL.Query().Get("vue")
	if !slices.ContainsFunc(mail.CalendarViews, func(m [2]string) bool { return m[0] == mode }) {
		mode = prefs.InitialView
	}
	d := now
	if t, err := time.ParseInLocation("2006-01-02", r.URL.Query().Get("d"), loc); err == nil {
		d = t
	}
	v := &CalendarView{View: s.view(w, r), Mode: mode, Date: d, WeekNumbers: prefs.WeekNumbers}
	v.Module, v.Folder = "agenda", mail.Folder{ID: "agenda", Name: lang(r).T("Calendar")}
	if n := r.URL.Query().Get("importes"); n != "" {
		q := r.URL.Query()
		v.Done = importDone(lang(r), mail.CalendarImport{Taken: wholeOf(n), Total: wholeOf(q.Get("sur")), Existing: wholeOf(q.Get("existants")), Refused: wholeOf(q.Get("refuses"))})
	} else {
		v.Done = lang(r).T(messagesCalendar[r.URL.Query().Get("ok")])
	}
	calendars, err := s.store.Calendars(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	folders := map[string]mail.Folder{}
	var visibles []mail.Folder
	for _, a := range calendars {
		if a.Trash {
			v.Trashed = append(v.Trashed, CalendarNavView{Folder: a, AActions: true})
			continue
		}
		folders[a.ID] = a
		v.Calendars = append(v.Calendars, CalendarNavView{Folder: a, AActions: len(actionsFolder(a)) > 0})
		if a.Ticked {
			visibles = append(visibles, a)
		}
	}
	start, end, before, after, title := marker(lang(r), mode, d, prefs)
	v.Title, v.Previous, v.Next, v.Now = title, s.linkCalendar(mode, before), s.linkCalendar(mode, after), s.linkCalendar(mode, now)
	v.Folder.Name = title
	v.Base = s.prefix + "/agenda?d=" + d.Format("2006-01-02") + "&vue="
	evs, err := s.store.Events(ctx, visibles, start, end)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if !prefs.ShowDeclined {
		evs = slices.DeleteFunc(evs, func(e mail.Event) bool { return e.Response == mail.ResponseRefused })
	}
	var days []DayView
	v.WorkStart = 24 * 60
	for j := start; j.Before(end); j = j.AddDate(0, 0, 1) {
		if mode == mail.ViewWorkWeek && !prefs.Worked(j.Weekday()) {
			continue
		}
		w, work := prefs.Work[j.Weekday()], "0-0"
		if w.On {
			work, v.WorkStart = fmt.Sprintf("%d-%d", w.Start, w.End), min(v.WorkStart, w.Start)
		}
		days = append(days, DayView{Date: j, Key: j.Format("2006-01-02"), Link: s.linkCalendar("jour", j), Today: midnight(j).Equal(midnight(now)),
			OutsideMonth: j.Month() != d.Month(), Work: work})
	}
	if v.WorkStart == 24*60 {
		v.WorkStart = 8 * 60 // no worked day shown: the morning, as always
	}
	for _, wd := range prefs.WeekDays() {
		v.WeekHeads, v.MiniHeads = append(v.WeekHeads, dayAbbr(lang(r), wd)), append(v.MiniHeads, dayInitial(lang(r), wd))
	}
	refs := make([]*DayView, len(days))
	for i := range days {
		refs[i] = &days[i]
	}
	distribute(evs, refs, folders, loc)
	switch mode {
	case mail.ViewMonth:
		for i := 0; i < len(days); i += 7 {
			week := days[i:min(i+7, len(days))]
			for k := range week {
				if n := len(week[k].All); n > 3 {
					week[k].Rest, week[k].All = n-3, week[k].All[:3]
				}
			}
			v.Weeks = append(v.Weeks, week)
		}
	case mail.ViewList:
		for _, j := range days {
			if len(j.All) > 0 {
				v.List = append(v.List, j)
			}
		}
	default:
		v.Days = days
		for h := 0; h < 24; h++ {
			v.Hours = append(v.Hours, fmt.Sprintf("%02d:00", h))
		}
	}
	// Small calendar of the column.
	p := time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, loc)
	v.MiniTitle, v.MiniBefore, v.MiniAfter = titleMonth(lang(r), d), s.linkCalendar(mode, p.AddDate(0, -1, 0)), s.linkCalendar(mode, p.AddDate(0, 1, 0))
	for j, n := prefs.WeekStart(p), 0; n < 42; j, n = j.AddDate(0, 0, 1), n+1 {
		if n%7 == 0 {
			if j.After(p.AddDate(0, 1, -1)) {
				break
			}
			v.Mini = append(v.Mini, nil)
		}
		v.Mini[len(v.Mini)-1] = append(v.Mini[len(v.Mini)-1], DayView{Date: j, Link: s.linkCalendar(mode, j), Today: midnight(j).Equal(midnight(now)), OutsideMonth: j.Month() != d.Month(), Selection: midnight(j).Equal(midnight(d))})
	}
	s.render(w, r, "agenda", v)
}

// numberDay writes the day of the month: « 1er », then digits.
func numberDay(l *i18n.Lang, d time.Time) string {
	if d.Day() == 1 {
		return l.T("1st|first day")
	}
	return strconv.Itoa(d.Day())
}

// backFull is the original page with its query: the view and the date are part of it.
func (s *Server) backFull(r *http.Request) string {
	if u, err := url.Parse(r.Referer()); err == nil && strings.HasPrefix(u.Path, s.prefix+"/agenda") {
		return u.RequestURI()
	}
	return s.prefix + "/agenda"
}

// CardView is an event's record.
type CardView struct {
	Ev         mail.Event
	Calendar   mail.Folder
	When       string
	Query      string
	Editable   bool
	CanRespond bool
	// Remove: a cancelled meeting of someone else's, which the person takes out of the calendar (the answers are no longer offered).
	Remove     bool
	Taggable   bool // labels are set by whoever writes in the calendar, organizer or not, or may write their own values there (mail.TagRight)
	Occurrence string
	// The composer opened about it: to the organizer, to all (rdv_ecrire.go); empty when no one.
	WriteOrganizer, WriteAll string
	Forward                  bool   // the invitation can be forwarded (rdv_transfert.go)
	Propose                  bool   // another time can be proposed to the organizer (proposition.go)
	Resend                   bool   // the organizer can send the invitation again to all
	ResendReach              bool   // the source sends it only to those it can reach, and a series whole (the core): the button says so
	Original                 bool   // its invitation can be shown raw (original_agenda.go)
	PrintAddress             string // its print page, the date and calendar it was opened with
}

func whenEvent(l *i18n.Lang, e mail.Event, loc *time.Location) string {
	d, f := e.Start.In(loc), e.End.In(loc)
	if e.WholeDay {
		last := f.AddDate(0, 0, -1)
		if midnight(d).Equal(midnight(last)) {
			return l.Tf("%s, all day", dateLongue(l, d))
		}
		return l.Tf("From %s to %s", lowerFirst(l, dateLongue(l, d)), lowerFirst(l, dateLongue(l, last)))
	}
	if midnight(d).Equal(midnight(f)) {
		return l.Tf("%s, from %s to %s", dateLongue(l, d), d.Format("15:04"), f.Format("15:04"))
	}
	return l.Tf("From %s at %s to %s at %s", lowerFirst(l, dateLongue(l, d)), d.Format("15:04"), lowerFirst(l, dateLongue(l, f)), f.Format("15:04"))
}

func wholeQ(r *http.Request, n string) int64 {
	v, _ := strconv.ParseInt(r.URL.Query().Get(n), 10, 64)
	return v
}

// occurrenceRequested puts a record back at the date of the chosen occurrence: a record read alone
// carries the date of the first.
func occurrenceRequested(e *mail.Event, r *http.Request) {
	if d, f := wholeQ(r, "s"), wholeQ(r, "f"); d != 0 && f > d {
		e.Start, e.End = time.UnixMilli(d), time.UnixMilli(f)
	}
	e.Occurrence = r.URL.Query().Get("o")
}

func (s *Server) calendarOf(r *http.Request, id string) (mail.Folder, bool) {
	l, err := s.store.Calendars(r.Context())
	if err != nil {
		return mail.Folder{}, false
	}
	for _, a := range l {
		if a.ID == id {
			return a, true
		}
	}
	return mail.Folder{}, false
}

// accountResponse reconciles what the record says about the account: Zimbra gives its reply only in
// the
// list of guests, and that list may predate the reply read in the calendar.
func accountResponse(e *mail.Event, me string) {
	e.Participants = slices.Clone(e.Participants)
	for i, p := range e.Participants {
		if !strings.EqualFold(p.Email, me) {
			continue
		}
		if e.Response == "" {
			e.Response = p.Response
		}
		e.Participants[i].Response = e.Response
	}
}

// cardEvent displays an event.
func (s *Server) cardEvent(w http.ResponseWriter, r *http.Request) {
	e, err := s.store.Event(r.Context(), r.PathValue("id"), r.URL.Query().Get("o"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	// Via a direct link, the record alone would be a fragment without a stylesheet: we go to its
	// week.
	if r.Header.Get("HX-Request") != "true" {
		http.Redirect(w, r, s.linkCalendar("semaine", e.Start.In(s.store.Timezone(r.Context()))), http.StatusSeeOther)
		return
	}
	s.render(w, r, "fiche-evenement", s.viewCard(r, e))
}

// viewCard prepares an event's record, as its address asks for it: the date (o), the calendar it
// was opened in (a), the account's reply (p).
func (s *Server) viewCard(r *http.Request, e *mail.Event) CardView {
	occurrenceRequested(e, r)
	if p := r.URL.Query().Get("p"); p != "" {
		e.Response = p
	}
	accountResponse(e, s.account(r))
	// Judged on the folder its record says, before it becomes the calendar the address names.
	shown := s.eventShown(r, e)
	id := r.URL.Query().Get("a")
	if id == "" {
		id = e.CalendarID
	}
	f, known := s.calendarOf(r, id)
	e.CalendarID = id
	v := CardView{Ev: *e, Calendar: f, When: whenEvent(lang(r), *e, s.store.Timezone(r.Context())), Query: r.URL.RawQuery,
		Editable: known && f.Writable() && (e.Organizer || e.OrganizerEmail == ""), CanRespond: e.Invite() && known && !f.Share && !e.Cancelled, Occurrence: e.Occurrence,
		Taggable: known && (f.Writable() || strings.Contains(f.Rights, mail.TagRight))}
	v.Remove = e.Cancelled && !v.Editable && known && f.Writable() && !f.Share
	v.WriteOrganizer, v.WriteAll = s.writeLinks(*e, s.account(r))
	v.Forward = shown && s.forwardOffered(r.Context(), f, known, *e)
	v.Propose = proposable(f, known, *e)
	v.Resend = resendable(f, known, *e) && s.resendOffered(r.Context())
	_, v.ResendReach = s.noAway.(mail.ResendOffering)
	v.Original = shown
	v.PrintAddress = s.prefix + "/agenda/e/" + url.PathEscape(e.ID) + "/imprimer?" + r.URL.RawQuery
	return v
}

// EventFormView is an event's form.
type EventFormView struct {
	Action, Title, Location, Description, Participants string
	Optional                                           string // optional participants (role OPT), one a line
	Calendar                                           string
	Calendars                                          []mail.Folder
	DateStart, HourStart, DateEnd, HourEnd             string
	WholeDay, Private, New                             bool
	Frequence, Availability, Occurrence                string
	EndType, EndDate, CalendarOrigin                   string
	EventID                                            string // the event changed, which the planner leaves out
	Interval, Count                                    int
	Days                                               []string
	ModifiedSeries                                     bool
	DaysWeek                                           []struct{ Code, Name string }
	Reminder                                           int
	Error                                              string
	InSeries                                           bool
	Files                                              []FormFile // ticked: kept, carried or uploaded (agenda_pj.go)
	// Made from a mail, where events invite: its sender and recipients, offered rather than added,
	// since saving would invite them. OfferedNames says who, OfferedLines is what joins the field.
	OfferedNames, OfferedLines string
	// The rooms and equipment chosen (ressources.go), what the class of service offers, and, when
	// some are not free, at which dates; ConfirmConflicts offers to keep them all the same, and
	// ConfirmUnchecked to save when that could not be checked.
	Rooms, Equipment                   []ResourceChip
	Resources                          mail.ResourceSettings
	Conflicts                          []string
	ConfirmConflicts, ConfirmUnchecked bool
	// Accepting a proposal received: the mail that carries it, which goes to the trash once the
	// event is saved, as Classic, and who proposed.
	Proposal, ProposedBy string
}

func (s *Server) calendarsWritten(r *http.Request) ([]mail.Folder, error) {
	l, err := s.store.Calendars(r.Context())
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(l, func(a mail.Folder) bool { return !a.Writable() || a.Trash }), nil
}

// newEvent displays the form, at the time of the chosen slot.
func (s *Server) newEvent(w http.ResponseWriter, r *http.Request) {
	loc := s.store.Timezone(r.Context())
	calendars, err := s.calendarsWritten(r)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	// What the account set for new events (Préférences › Agenda), the front's otherwise.
	prefs, err := s.store.CalendarPrefs(r.Context())
	if err != nil {
		s.log.Warn("calendar preferences", "err", err)
		prefs = mail.DefaultCalendarPrefs()
	}
	calendar := mail.PrimaryCalendar
	if slices.ContainsFunc(calendars, func(c mail.Folder) bool { return c.ID == prefs.DefaultCalendar }) {
		calendar = prefs.DefaultCalendar
	}
	start := s.now().In(loc).Truncate(time.Hour).Add(time.Hour)
	if t, err := time.ParseInLocation("2006-01-02T15:04", r.URL.Query().Get("debut"), loc); err == nil {
		start = t
	} else if t, err := time.ParseInLocation("2006-01-02", r.URL.Query().Get("d"), loc); err == nil {
		start = t.Add(9 * time.Hour)
	}
	end := start.Add(cmp.Or(prefs.Duration, time.Hour))
	if t, err := time.ParseInLocation("2006-01-02T15:04", r.URL.Query().Get("fin"), loc); err == nil && t.After(start) {
		end = t
	} else if t, err := time.ParseInLocation("2006-01-02", r.URL.Query().Get("f"), loc); err == nil && t.After(start) {
		end = t.Add(10 * time.Hour) // last day of a dragged range
	}
	f := EventFormView{Action: s.prefix + "/agenda/evenements", New: true, Calendars: calendars, Calendar: calendar, Interval: 1, DaysWeek: mail.NamesDays, Availability: "B", Reminder: prefs.Reminder,
		DateStart: start.Format("2006-01-02"), HourStart: start.Format("15:04"), DateEnd: end.Format("2006-01-02"), HourEnd: end.Format("15:04"), WholeDay: r.URL.Query().Get("jour") == "1"}
	if conv := r.URL.Query().Get("conv"); conv != "" {
		if err := s.fillEventFromMail(r, &f, r.URL.Query().Get("fil"), conv); err != nil {
			s.failure(w, r, err)
			return
		}
	}
	f.Resources = s.resourceSettings(r.Context())
	s.render(w, r, "form-evenement", f)
}

// eventFromMailLink opens the agenda on the form of a new event filled from a conversation,
// Classic's « Créer un rendez-vous ». The agenda page loads the form (agenda.js).
func (s *Server) eventFromMailLink(folder, conv string) string {
	return s.prefix + "/agenda?fil=" + url.QueryEscape(folder) + "&conv=" + url.QueryEscape(conv)
}

// fillEventFromMail fills a new event from the message a task would come from, as Classic does
// (ZmAppt.setFromMailMessage): its subject, its text. Where events invite, the sender, then those
// in copy and those it was sent to, without the account, are offered: Classic asks before adding
// them. Nothing is written until the form is sent.
func (s *Server) fillEventFromMail(r *http.Request, f *EventFormView, folder, conv string) error {
	m, err := s.mailInFolder(r.Context(), folder, conv)
	if err != nil {
		return err
	}
	f.Title, f.Description, f.Files = bareSubject(m.Subject), mailNotes(lang(r), m), filesOfMail(m)
	if info, err := s.store.Info(r.Context()); err != nil || !info.GroupCalendar {
		return nil
	}
	me, already := s.account(r), map[string]bool{"": true}
	var names, lines []string
	for _, a := range withoutMe(slices.Concat([]mail.Address{{Name: m.From, Email: m.Email}}, m.ListCc, m.ListTo), me, already) {
		names, lines = append(names, a.Label()), append(lines, mail.WriteAddress(a.Name, a.Email))
	}
	f.OfferedNames, f.OfferedLines = strings.Join(names, ", "), strings.Join(lines, "\n")
	return nil
}

// editEvent displays an event's form. portee=occurrence targets a single date.
func (s *Server) editEvent(w http.ResponseWriter, r *http.Request) {
	loc := s.store.Timezone(r.Context())
	inSeries, occurrence := r.URL.Query().Get("portee") == "occurrence", ""
	if inSeries {
		occurrence = r.URL.Query().Get("o")
	}
	e, err := s.store.Event(r.Context(), r.PathValue("id"), occurrence)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	calendars, err := s.calendarsWritten(r)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if inSeries {
		occurrenceRequested(e, r)
	}
	if a := r.URL.Query().Get("a"); a != "" {
		e.CalendarID = a
	}
	form := s.eventForm(r, e, calendars, inSeries, loc)
	form.EventID = e.ID
	s.render(w, r, "form-evenement", form)
}

// eventForm fills the form with an event as it is.
func (s *Server) eventForm(r *http.Request, e *mail.Event, calendars []mail.Folder, inSeries bool, loc *time.Location) EventFormView {
	d, f := e.Start.In(loc), e.End.In(loc)
	if e.WholeDay {
		f = f.AddDate(0, 0, -1)
	}
	var addresses, optional []string
	for _, p := range e.People() {
		if p.Optional {
			optional = append(optional, mail.WriteAddress(p.Name, p.Email))
		} else {
			addresses = append(addresses, mail.WriteAddress(p.Name, p.Email))
		}
	}
	action := s.prefix + "/agenda/e/" + url.PathEscape(e.ID)
	form := EventFormView{Action: action, CalendarOrigin: e.CalendarID, Title: e.Title, Location: e.Location, Description: e.Description, Participants: strings.Join(addresses, "\n"),
		Optional: strings.Join(optional, "\n"), Calendar: e.CalendarID, Calendars: calendars,
		DateStart: d.Format("2006-01-02"), HourStart: d.Format("15:04"), DateEnd: f.Format("2006-01-02"), HourEnd: f.Format("15:04"), WholeDay: e.WholeDay, Private: e.Private,
		Frequence: choiceRepeat(*e), Availability: cmp.Or(e.Availability, "B"), Reminder: e.Reminder, InSeries: inSeries,
		Interval: max(1, e.Interval), Days: e.Days, Count: e.Repeats, ModifiedSeries: e.Recurring && !inSeries, DaysWeek: mail.NamesDays}
	form.Files = filesOfRecord(e.Attachments)
	form.Rooms, form.Equipment = chipsOf(e.Rooms()), chipsOf(e.Equipment())
	switch {
	case !e.EndSeries.IsZero():
		form.EndType, form.EndDate = "date", e.EndSeries.In(loc).Format("2006-01-02")
	case e.Repeats > 0:
		form.EndType = "nombre"
	}
	if inSeries {
		form.Occurrence = e.Occurrence
	}
	form.Resources = s.resourceSettings(r.Context())
	return form
}

// duplicateEvent offers a new event made from this one, as Classic's « Dupliquer »
// (ZmCalViewController.duplicateAppt): the same title, place, time, repetition, people, rooms and
// files, in a form that writes a new event. Where the account was invited, the organizer takes its
// place among the participants, and the account organizes the copy. Nothing is written before the
// form is sent.
func (s *Server) duplicateEvent(w http.ResponseWriter, r *http.Request) {
	loc := s.store.Timezone(r.Context())
	e, err := s.store.Event(r.Context(), r.PathValue("id"), "")
	if err != nil {
		s.failure(w, r, err)
		return
	}
	calendars, err := s.calendarsWritten(r)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	// A calendar that cannot be written to (a share read only) gives way to the first one that can.
	if !slices.ContainsFunc(calendars, func(c mail.Folder) bool { return c.ID == e.CalendarID }) && len(calendars) > 0 {
		e.CalendarID = calendars[0].ID
	}
	if !e.Organizer && e.OrganizerEmail != "" {
		me := s.account(r)
		e.Participants = slices.DeleteFunc(slices.Clone(e.Participants), func(p mail.Participant) bool { return strings.EqualFold(p.Email, me) })
		if !slices.ContainsFunc(e.Participants, func(p mail.Participant) bool { return strings.EqualFold(p.Email, e.OrganizerEmail) }) {
			e.Participants = append([]mail.Participant{{Name: e.OrganizerName, Email: e.OrganizerEmail}}, e.Participants...)
		}
	}
	form := s.eventForm(r, e, calendars, false, loc)
	form.Action, form.New, form.CalendarOrigin, form.ModifiedSeries = s.prefix+"/agenda/evenements", true, "", false
	// Its files go along as Classic sends them: the parts of its invitation (mid = the invitation).
	form.Files = nil
	for _, a := range e.Attachments {
		form.Files = append(form.Files, FormFile{"pj-mail", e.ID + "|" + a.Part + "|" + a.Name, a.Name, a.Size})
	}
	s.render(w, r, "form-evenement", form)
}

// onFirstDay puts a series on the first day it covers: started on another day, its
// start date would not belong to the series, and the event would seem to disappear.
func onFirstDay(e *mail.Event, loc *time.Location) {
	if e.Frequence != "WEE" || len(e.Days) == 0 {
		return
	}
	start, end := e.Start.In(loc), e.End.In(loc)
	for n := range 7 {
		code := [...]string{"SU", "MO", "TU", "WE", "TH", "FR", "SA"}[start.AddDate(0, 0, n).Weekday()]
		if slices.Contains(e.Days, code) {
			e.Start, e.End = start.AddDate(0, 0, n), end.AddDate(0, 0, n)
			return
		}
	}
}

// choiceRepeat says which line of the list represents a rule.
func choiceRepeat(e mail.Event) string {
	switch {
	case e.Frequence != "WEE" || len(e.Days) == 0:
		return e.Frequence
	case mail.SameDays(e.Days, mail.DaysWorking):
		return "OUV"
	}
	return "JOU"
}

// recurrenceOfForm reads the repetition. A date of a series has none.
func recurrenceOfForm(l *i18n.Lang, e *mail.Event, f *EventFormView, loc *time.Location) string {
	if f.Frequence == "" {
		return ""
	}
	if f.Interval < 1 || f.Interval > 99 {
		return l.T("The interval goes from 1 to 99.")
	}
	e.Interval = f.Interval
	if f.Frequence == "JOU" && len(f.Days) == 0 {
		return l.T("Tick at least one day.")
	}
	if f.Frequence == "WEE" || f.Frequence == "JOU" {
		for _, j := range f.Days {
			if !slices.ContainsFunc(mail.NamesDays, func(n struct{ Code, Name string }) bool { return n.Code == j }) {
				return l.T("This choice is not recognised.")
			}
		}
		e.Frequence, e.Days = "WEE", f.Days
	}
	if f.Frequence == "OUV" {
		e.Frequence, e.Days = "WEE", slices.Clone(mail.DaysWorking)
	}
	switch f.EndType {
	case "":
	case "date":
		d, err := time.ParseInLocation("2006-01-02", f.EndDate, loc)
		if err != nil {
			return l.T("Give the end date of the repetition.")
		}
		e.EndSeries = d
	case "nombre":
		if f.Count < 1 || f.Count > 999 {
			return l.T("Give a number of times between 1 and 999.")
		}
		e.Repeats = f.Count
	default:
		return l.T("This choice is not recognised.")
	}
	return ""
}

// eventOfForm reads an event and says what is wrong.
// maxParticipants bounds the participants of an event, required and optional together: beyond, a
// mailing list says it better, and the planner shows a row for each.
const maxParticipants = 500

func (s *Server) eventOfForm(r *http.Request) (mail.Event, EventFormView, string, error) {
	l := lang(r)
	// Zimbra first: a session it refuses stops here, before the form is read through.
	loc, err := s.zone(r.Context())
	if err != nil {
		return mail.Event{}, EventFormView{}, "", err
	}
	field := func(n string) string { return strings.TrimSpace(r.PostFormValue(n)) }
	f := EventFormView{Title: field("titre"), Location: field("lieu"), Description: strings.TrimRight(strings.ReplaceAll(r.PostFormValue("description"), "\r\n", "\n"), " \n"), Participants: r.PostFormValue("participants"), Optional: r.PostFormValue("facultatifs"), Calendar: r.PostFormValue("agenda"),
		DateStart: field("datedebut"), HourStart: field("heuredebut"), DateEnd: field("datefin"), HourEnd: field("heurefin"), WholeDay: r.PostFormValue("jourentier") != "", Private: r.PostFormValue("prive") != "",
		EventID:   field("evenement"),
		Frequence: r.PostFormValue("frequence"), Availability: r.PostFormValue("dispo"), Occurrence: r.PostFormValue("occurrence")}
	f.Reminder, _ = strconv.Atoi(r.PostFormValue("rappel"))
	f.Interval = 1
	if v := field("intervalle"); v != "" {
		f.Interval, _ = strconv.Atoi(v)
	}
	f.Count, _ = strconv.Atoi(r.PostFormValue("nombre"))
	f.EndType, f.EndDate, f.Days, f.DaysWeek = r.PostFormValue("fintype"), field("findate"), r.PostForm["jours"], mail.NamesDays
	e := mail.Event{Title: f.Title, Location: f.Location, Description: f.Description, CalendarID: f.Calendar, WholeDay: f.WholeDay, Private: f.Private, Frequence: f.Frequence, Availability: f.Availability, Reminder: f.Reminder, Occurrence: f.Occurrence}
	resources, resourceProblem := resourcesOfForm(lang(r), r.PostForm)
	chosen := mail.Event{Participants: resources}
	f.Rooms, f.Equipment = chipsOf(chosen.Rooms()), chipsOf(chosen.Equipment())
	e.Files, e.Reuse, e.ReuseSet, f.Files = filesOfForm(r)
	if !s.reusesShown(r, reusedIDs(e.Reuse)) {
		return e, f, lang(r).T(reusePrivate), nil
	}
	if f.Title == "" {
		return e, f, l.T("Give the event a title."), nil
	}
	if pattern := recurrenceOfForm(lang(r), &e, &f, loc); pattern != "" {
		return e, f, pattern, nil
	}
	if !slices.Contains([]string{"", "DAI", "OUV", "WEE", "JOU", "MON", "YEA"}, f.Frequence) || !slices.Contains([]string{"F", "B", "T", "O"}, f.Availability) {
		return e, f, l.T("This choice is not recognised."), nil
	}
	var err1, err2 error
	if f.WholeDay {
		e.Start, err1 = time.ParseInLocation("2006-01-02", f.DateStart, loc)
		e.End, err2 = time.ParseInLocation("2006-01-02", f.DateEnd, loc)
		e.End = e.End.AddDate(0, 0, 1)
	} else {
		e.Start, err1 = time.ParseInLocation("2006-01-02 15:04", f.DateStart+" "+f.HourStart, loc)
		e.End, err2 = time.ParseInLocation("2006-01-02 15:04", f.DateEnd+" "+f.HourEnd, loc)
	}
	if err1 != nil || err2 != nil {
		return e, f, l.T("These dates are not valid."), nil
	}
	if !e.End.After(e.Start) {
		return e, f, l.T("The end must come after the start."), nil
	}
	onFirstDay(&e, loc)
	if !e.EndSeries.IsZero() && e.EndSeries.Before(midnight(e.Start.In(loc))) {
		return e, f, l.T("The repetition must end after the start."), nil
	}
	// Required first: an address in both lists stays required, as Classic keeps one attendee. The
	// addresses are counted before anything is done with them, and each is looked up once.
	required, optional := mail.AddressesParticipants(f.Participants), mail.AddressesParticipants(f.Optional)
	if len(required)+len(optional) > maxParticipants {
		return e, f, "", requestError(l.Tf("An event holds at most %d participants: share a mailing list instead.", maxParticipants))
	}
	seen := make(map[string]bool, len(required)+len(optional))
	for _, list := range []struct {
		addresses []string
		optional  bool
	}{{required, false}, {optional, true}} {
		for _, a := range list.addresses {
			if a = strings.TrimSpace(a); a == "" {
				continue
			}
			p, err := netmail.ParseAddress(a)
			if err != nil {
				return e, f, l.Tf("This address is not valid: %s", a), nil
			}
			if key := strings.ToLower(p.Address); !seen[key] {
				seen[key] = true
				e.Participants = append(e.Participants, mail.Participant{Name: p.Name, Email: p.Address, Optional: list.optional})
			}
		}
	}
	if resourceProblem != "" {
		return e, f, resourceProblem, nil
	}
	e.Participants = append(e.Participants, resources...)
	// The organizer is the account as the server knows it, never the cookie, which is the
	// browser's: without the server's answer, nothing is written.
	id, err := s.store.Identity(r.Context())
	if errors.Is(err, mail.ErrSession) {
		return e, f, "", err
	}
	if err != nil || id.Account == "" {
		s.log.Warn("organizer unknown to the server", "err", err)
		return e, f, l.T("The server did not confirm your account. Try again in a moment."), nil
	}
	me := id.Account
	e.OrganizerEmail, e.OrganizerName = me, id.Name
	// In someone else's calendar, they remain the organizer: we write on their behalf.
	if a, ok := s.calendarOf(r, f.Calendar); ok && a.Share && a.Owner != "" {
		e.OrganizerEmail, e.OrganizerName, e.OrganizerBy = a.Owner, "", me
	}
	return e, f, "", nil
}

// saveEvent creates or modifies an event. A refusal comes back in the form.
func (s *Server) saveEvent(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	e, form, pattern, err := s.eventOfForm(r)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	form.Proposal, form.ProposedBy = r.PostFormValue("proposition"), r.PostFormValue("propositionde")
	id := r.PathValue("id")
	e.ID = id
	form.CalendarOrigin = r.PostFormValue("agendaorigine")
	e.SameCalendar = id != "" && form.CalendarOrigin == e.CalendarID
	form.New = id == ""
	form.InSeries = form.Occurrence != ""
	form.ModifiedSeries = id != "" && form.Frequence != "" && !form.InSeries
	form.Action = s.prefix + "/agenda/evenements"
	if id != "" {
		form.Action = s.prefix + "/agenda/e/" + url.PathEscape(id)
	}
	if pattern == "" {
		pattern = s.checkResources(r, &e, &form)
	}
	if pattern != "" {
		form.Error = pattern
		var err error
		if form.Calendars, err = s.calendarsWritten(r); err != nil {
			s.failure(w, r, err)
			return
		}
		form.Resources = s.resourceSettings(r.Context())
		s.render(w, r, "form-evenement", form)
		return
	}
	switch {
	case id == "":
		err = s.store.CreateEvent(r.Context(), e)
	case e.Occurrence != "":
		err = s.store.EditOccurrence(r.Context(), e)
	default:
		err = s.store.EditEvent(r.Context(), e)
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if id != "" && form.Proposal != "" {
		s.trashProposal(r.Context(), form.Proposal)
	}
	s.goTo(w, r, s.backFull(r))
}

// moveEvent changes the time of an event dragged in the grid. For a series, only
// the occurrence moves.
func (s *Server) moveEvent(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	start, err1 := strconv.ParseInt(r.PostFormValue("debut"), 10, 64)
	end, err2 := strconv.ParseInt(r.PostFormValue("fin"), 10, 64)
	if err1 != nil || err2 != nil || end <= start {
		s.refuse(w, r, lang(r).T("This slot is not valid."))
		return
	}
	o := r.PostFormValue("o")
	e, err := s.store.Event(r.Context(), r.PathValue("id"), o)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	e.Start, e.End = time.UnixMilli(start), time.UnixMilli(end)
	e.SameCalendar = true
	if o != "" {
		e.Occurrence = o
		err = s.store.EditOccurrence(r.Context(), *e)
	} else {
		err = s.store.EditEvent(r.Context(), *e)
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.goTo(w, r, s.backFull(r))
}

// deleteEvent cancels an event, or an occurrence.
func (s *Server) tagEvent(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	op, target := r.PostFormValue("op"), r.PostFormValue("cible")
	switch {
	case op != "tag" && op != "!tag":
		http.Error(w, lang(r).T("Unknown action."), http.StatusBadRequest)
		return
	case target == "":
		http.Error(w, lang(r).T("target missing"), http.StatusBadRequest)
		return
	}
	// What the record offers, the handler accepts: the server still has the last word.
	e, err := s.store.Event(r.Context(), r.PathValue("id"), r.URL.Query().Get("o"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if !s.viewCard(r, e).Taggable {
		s.refuse(w, r, lang(r).T("You cannot label this appointment."))
		return
	}
	if op == "tag" {
		var ok bool
		if target, ok = s.tagTyped(w, r, target); !ok {
			return
		}
	}
	if err := s.store.TagEvent(r.Context(), r.PathValue("id"), target, op == "tag"); err != nil {
		s.failure(w, r, err)
		return
	}
	// The record comes back as it was opened: its address carries its date and its calendar.
	s.cardEvent(w, r)
}

func (s *Server) deleteEvent(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	if err := s.store.DeleteEvent(r.Context(), r.PathValue("id"), r.PostFormValue("o")); err != nil {
		s.failure(w, r, err)
		return
	}
	s.goTo(w, r, s.backFull(r))
}

var codesResponse = map[string]string{"ACCEPT": mail.ResponseAccepted, "TENTATIVE": mail.ResponseProvisional, "DECLINE": mail.ResponseRefused}

// replyOfForm reads how the answer goes: a note to the organizer, or not telling them.
func replyOfForm(r *http.Request) mail.InviteReply {
	note := strings.TrimSpace(strings.ReplaceAll(r.PostFormValue("mot"), "\r\n", "\n"))
	if utf8.RuneCountInString(note) > maxReplyNote {
		note = string([]rune(note)[:maxReplyNote])
	}
	return mail.InviteReply{Silent: r.PostFormValue("silence") == "1", Note: note}
}

// maxReplyNote bounds the note of a reply: a few lines, not a mail.
const maxReplyNote = 2000

// respondEvent replies to an invitation, from the calendar or from the message.
func (s *Server) respondEvent(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	verb := r.PostFormValue("verbe")
	if !mail.VerbValid(verb) {
		http.Error(w, lang(r).T("unknown reply"), http.StatusBadRequest)
		return
	}
	id, occurrence := r.PathValue("id"), ""
	if r.PostFormValue("portee") == "date" {
		occurrence = r.PostFormValue("o")
	}
	if err := s.store.RespondInvitation(r.Context(), id, occurrence, verb, replyOfForm(r)); err != nil {
		s.failure(w, r, err)
		return
	}
	s.goTo(w, r, s.backFull(r))
}

// respondFromMessage replies to an invitation from its mail. Zimbra then moves that mail to the
// trash (zimbraPrefDeleteInviteOnReply, enabled by default): the conversation leaves the list
// and the next one opens, as after archiving. If it stays, only the card changes.
func (s *Server) respondFromMessage(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	verb := r.PostFormValue("verbe")
	if !mail.VerbValid(verb) {
		http.Error(w, lang(r).T("unknown reply"), http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	id, folderID, msg := r.PathValue("id"), r.PathValue("dossier"), r.PathValue("msg")
	v := View{Folder: mail.Folder{ID: folderID}, Selection: id, CSRF: tokenCSRF(w, r)}
	// The next one is chosen before replying: afterwards, the conversation is no longer in the
	// list.
	if err := s.loadList(ctx, &v); err != nil {
		s.failure(w, r, err)
		return
	}
	after := next(v.List, id)
	// A source whose messages are not events says the event the invitation is, and its date when the file is one date of a series: the same
	// answer the card was drawn from, asked again at the click.
	target, occurrence := msg, ""
	if s.invitedBy != nil {
		var err error
		if target, occurrence, err = s.invitedBy.InvitationEvent(ctx, msg); err != nil {
			s.failure(w, r, err)
			return
		}
	}
	if err := s.store.RespondInvitation(ctx, target, occurrence, verb, replyOfForm(r)); err != nil {
		s.failure(w, r, err)
		return
	}
	if err := s.loadList(ctx, &v); err != nil {
		s.failure(w, r, err)
		return
	}
	announce(w, lang(r).T(announcementResponse[verb]))
	if slices.ContainsFunc(v.List, func(c mail.Conversation) bool { return c.ID == id }) {
		e, err := s.store.Event(ctx, target, occurrence)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		e.Response = codesResponse[verb]
		in(s.store.Timezone(ctx), &e.Start, &e.End)
		card := s.cardInvitation(lang(r), e, s.prefix+"/d/"+url.PathEscape(folderID)+"/m/"+url.PathEscape(id)+"/msg/"+url.PathEscape(msg))
		s.render(w, r, "invitation", card)
		return
	}
	s.afterDeparture(w, r, &v, folderID, after)
}

// afterDeparture opens the next one when a gesture in a mail made its conversation leave the
// list, and updates the list and the column.
func (s *Server) afterDeparture(w http.ResponseWriter, r *http.Request, v *View, folderID, after string) {
	s.showInReading(w, r, v, folderID, after, true)
}

// showInReading puts a conversation in the reading pane, with the list and the column; mark says
// whether opening it marks it as read.
func (s *Server) showInReading(w http.ResponseWriter, r *http.Request, v *View, folderID, after string, mark bool) {
	ctx := r.Context()
	v.Selection = after
	address := s.prefix + "/d/" + url.PathEscape(folderID)
	if after != "" {
		if _, err := s.open(ctx, v, mark); err != nil {
			s.failure(w, r, err)
			return
		}
		address += "/m/" + url.PathEscape(after)
	}
	if err := s.autocomplete(ctx, v); err != nil {
		s.failure(w, r, err)
		return
	}
	h := w.Header()
	h.Set("HX-Retarget", "#lecture")
	h.Set("HX-Reswap", "innerHTML")
	h.Set("HX-Push-Url", address)
	s.render(w, r, "apres-action", *v)
}

// InvitationView is an invitation's card in a message.
type InvitationView struct {
	Ev       mail.Event
	When     string
	Link     string
	Action   string // where to reply
	Propose  bool   // another time can be proposed to the organizer (proposition.go)
	Proposed string // the time just proposed
	// A proposal received (COUNTER): who proposes, where accepting it opens the event's form with
	// the time proposed, and the reply that declines it.
	Counter                   bool
	Proposer, Accept, Decline string
	// The mail's sender, when the card is read with it, and whether the file names another organizer: a card drawn from a file says whose word it is.
	Sender, SenderEmail string
	SenderDiffers       bool
}

// ButtonResponse is a choice offered to a guest. Once replied, only changing one's mind is
// offered: an « Accepter » button left prominent says one has not yet accepted.
type ButtonResponse struct {
	Verb, Label string
	Primary     bool
}

var announcementResponse = map[string]string{"ACCEPT": i18n.Mark("Invitation accepted."), "TENTATIVE": i18n.Mark("Provisional reply sent."), "DECLINE": i18n.Mark("Invitation declined.")}

func buttonsResponse(response string) []ButtonResponse {
	var out []ButtonResponse
	for _, b := range []ButtonResponse{
		{Verb: "DECLINE", Label: i18n.Mark("Decline")},
		{Verb: "TENTATIVE", Label: i18n.Mark("Tentative")},
		{Verb: "ACCEPT", Label: i18n.Mark("Accept")},
	} {
		if codesResponse[b.Verb] != response {
			b.Primary = b.Verb == "ACCEPT" && !repliedTo(response)
			out = append(out, b)
		}
	}
	return out
}

// repliedTo says whether the account has already given a reply.
func repliedTo(r string) bool {
	return r == mail.ResponseAccepted || r == mail.ResponseProvisional || r == mail.ResponseRefused
}

// cardInvitation prepares an invitation's card; lien is the address of the message that carries it.
// A template calls it, without the request: its date is written where the event's is, which the
// store gives in the account's time zone (zonedStore), as the agenda's.
// cardInvitation prepares a mail's invitation card; from is the mail's sender, its name then its
// address, who proposes when the invitation is a proposal received.
func (s *Server) cardInvitation(l *i18n.Lang, e *mail.Event, link string, from ...string) InvitationView {
	loc := e.Start.Location()
	v := InvitationView{Ev: *e, When: whenEvent(l, *e, loc), Link: s.linkCalendar("semaine", e.Start), Action: link + "/invitation",
		Propose: e.Invite() && e.Requested() && !e.Cancelled && !s.noProposal() && !e.FromFile && !e.NoAnswer}
	if len(from) >= 2 {
		v.Sender, v.SenderEmail = from[0], from[1]
		v.SenderDiffers = e.OrganizerEmail != "" && !strings.EqualFold(e.OrganizerEmail, from[1])
	}
	if e.Method == "COUNTER" && !e.Cancelled && !e.FromFile {
		v.Counter, v.Proposer = true, cmp.Or(append(from, l.T("A participant"))...)
		v.Accept = s.prefix + "/agenda?vue=jour&d=" + e.Start.In(loc).Format("2006-01-02") + "&proposition=" + url.QueryEscape(e.ID)
		v.Decline = s.prefix + "/nouveau?m=" + url.QueryEscape(e.ID) + "&type=refus"
	}
	return v
}

// tickCalendar shows or hides a calendar.
func (s *Server) tickCalendar(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	if err := s.store.TickCalendar(r.Context(), r.PathValue("id"), r.PostFormValue("coche") != ""); err != nil {
		s.failure(w, r, err)
		return
	}
	s.goTo(w, r, s.backFull(r))
}

// tickAll shows every calendar of the column, own and shared, or hides them all, as Classic's
// « Cocher tout » and « Décocher tout »: only those that change, the trash's never.
func (s *Server) tickAll(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ticked := r.PostFormValue("coche") != ""
	calendars, err := s.store.Calendars(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	for _, a := range calendars {
		if a.Trash || a.Ticked == ticked {
			continue
		}
		if err := s.store.TickCalendar(r.Context(), a.ID, ticked); err != nil {
			s.failure(w, r, err)
			return
		}
	}
	s.goTo(w, r, s.backFull(r))
}

// newCalendar creates a calendar.
func (s *Server) newCalendar(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	name, pattern := nameFolder(lang(r), r.PostFormValue("nom"))
	if pattern != "" {
		s.refuse(w, r, pattern)
		return
	}
	calendars, err := s.store.Calendars(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if nameDisplayedTaken(calendars, name, "") {
		s.refuse(w, r, lang(r).T(alreadyTaken))
		return
	}
	if err := s.store.CreateCalendar(r.Context(), name, colorFree(calendars)); err != nil {
		s.errorName(w, r, err, lang(r).T(alreadyTaken))
		return
	}
	s.goTo(w, r, s.backFull(r))
}

// nameDisplayedTaken says whether another calendar or address book is already displayed under this
// name. The server does not
// always see it: the main calendar is called Calendar on its side, and Calendar on screen.
func nameDisplayedTaken(l []mail.Folder, name, except string) bool {
	return slices.ContainsFunc(l, func(f mail.Folder) bool {
		return f.ID != except && !f.Trash && strings.EqualFold(f.Name, name)
	})
}

// colorFree chooses the color of a new calendar: the first that no other carries.
func colorFree(calendars []mail.Folder) string {
	for _, c := range mail.ColorsCalendar {
		if !slices.ContainsFunc(calendars, func(f mail.Folder) bool { return f.Color == c }) {
			return c
		}
	}
	return mail.ColorsCalendar[len(calendars)%len(mail.ColorsCalendar)]
}

// eventOfFormWithoutTitle reads the slot: one can check before having filled everything in.
func (s *Server) eventOfFormWithoutTitle(r *http.Request) (mail.Event, EventFormView, string, error) {
	if strings.TrimSpace(r.PostFormValue("titre")) == "" {
		r.PostForm.Set("titre", "-")
	}
	return s.eventOfForm(r)
}

// GuestsInvited says that an event with guests is an invitation the account received: it does not
// organize it, a reply of its own is asked, in a calendar of its own. In a share only looked at,
// the reply is the owner's.
func (v EventView) GuestsInvited() bool {
	return v.Guests && !v.Organizer && !v.Shared && v.Response != ""
}

// GuestsLabel says that an event has guests, on hover and to a screen reader: an invitation the
// account received, or else simply that there are. The server's list says whether there are, not
// how many (otherAtt). "" without guests. It is a key: the template translates it.
func (v EventView) GuestsLabel() string {
	switch {
	case !v.Guests:
		return ""
	case v.GuestsInvited():
		return i18n.Mark("Invitation received")
	}
	return i18n.Mark("With guests")
}

// ClassResponse gives an event's style according to what the account replied.
func (v EventView) ClassResponse() string {
	// A cancelled meeting is seen as such, whatever the answer was: it is read from the state, not guessed from the title.
	if v.Cancelled {
		return " ev-annule"
	}
	return map[string]string{mail.ResponseWaiting: " ev-attente", mail.ResponseProvisional: " ev-provisoire", mail.ResponseRefused: " ev-refuse"}[v.Response]
}

// noProposal says that the source cannot propose another time (mail.NoProposal): no card offers it.
func (s *Server) noProposal() bool {
	u, ok := s.noAway.(mail.NoProposal)
	return ok && u.NoProposal()
}
