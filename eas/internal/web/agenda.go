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

	"github.com/fluid-ng/modules/front/internal/mail"
)

var (
	namesMonth = []string{"janvier", "février", "mars", "avril", "mai", "juin", "juillet", "août", "septembre", "octobre", "novembre", "décembre"}
	namesDays  = []string{"Dimanche", "Lundi", "Mardi", "Mercredi", "Jeudi", "Vendredi", "Samedi"}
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
}

// DayView is a day of a view.
type DayView struct {
	Date                           time.Time
	Key                            string
	Link                           string
	Today, OutsideMonth, Selection bool
	AllDay, Timed, All             []EventView
	Rest                           int // month: what does not fit in the cell
}

// Label writes the day in full words.
func (j DayView) Label() string { return dateLongue(j.Date) }

// Short writes the day for a column head.
func (j DayView) Short() string { return namesDays[j.Date.Weekday()][:3] + "." }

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
	Base                             string // address of the view, to switch it
}

// InGrid says whether the view shows an hour grid.
func (v CalendarView) InGrid() bool { return v.Mode == "jour" || v.Mode == "semaine" }

// Modes lists the offered views.
func (v CalendarView) Modes() [][2]string {
	return [][2]string{{"jour", "Jour"}, {"semaine", "Semaine"}, {"mois", "Mois"}, {"liste", "Liste"}}
}

func dateLongue(t time.Time) string {
	return fmt.Sprintf("%s %d %s %d", namesDays[t.Weekday()], t.Day(), namesMonth[t.Month()-1], t.Year())
}

func midnight(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

func mondayOf(t time.Time) time.Time { return midnight(t).AddDate(0, 0, -((int(t.Weekday()) + 6) % 7)) }

// marker gives a view's bounds, what is shown in it and its neighbors.
func marker(mode string, d time.Time) (start, end, before, after time.Time, title string) {
	switch mode {
	case "jour":
		start, end = midnight(d), midnight(d).AddDate(0, 0, 1)
		return start, end, start.AddDate(0, 0, -1), end, dateLongue(d)
	case "mois":
		p := time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, d.Location())
		start, end = mondayOf(p), mondayOf(p.AddDate(0, 1, 6))
		return start, end, p.AddDate(0, -1, 0), p.AddDate(0, 1, 0), titleMonth(d)
	case "liste":
		start, end = midnight(d), midnight(d).AddDate(0, 0, 30)
		return start, end, start.AddDate(0, 0, -30), end, "Dès le " + numberDay(d) + " " + namesMonth[d.Month()-1] + " " + strconv.Itoa(d.Year())
	}
	start, end = mondayOf(d), mondayOf(d).AddDate(0, 0, 7)
	last := end.AddDate(0, 0, -1)
	title = fmt.Sprintf("%d – %d %s %d", start.Day(), last.Day(), namesMonth[last.Month()-1], last.Year())
	if start.Month() != last.Month() {
		title = fmt.Sprintf("%d %s – %d %s %d", start.Day(), namesMonth[start.Month()-1], last.Day(), namesMonth[last.Month()-1], last.Year())
	}
	return start, end, start.AddDate(0, 0, -7), end, title
}

func titleMonth(d time.Time) string {
	r := []rune(namesMonth[d.Month()-1])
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
			v := EventView{Event: e, Hour: d0.Format("15:04"), Continued: d0.Before(startJ), Editable: known && f.Writable() && (e.Organizer || e.OrganizerEmail == "")}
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
	mode := r.URL.Query().Get("vue")
	if !slices.Contains([]string{"jour", "semaine", "mois", "liste"}, mode) {
		mode = "semaine"
	}
	d := now
	if t, err := time.ParseInLocation("2006-01-02", r.URL.Query().Get("d"), loc); err == nil {
		d = t
	}
	v := &CalendarView{View: s.view(w, r), Mode: mode, Date: d}
	v.Module, v.Folder = "agenda", mail.Folder{ID: "agenda", Name: "Agenda"}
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
	start, end, before, after, title := marker(mode, d)
	v.Title, v.Previous, v.Next, v.Now = title, s.linkCalendar(mode, before), s.linkCalendar(mode, after), s.linkCalendar(mode, now)
	v.Folder.Name = title
	v.Base = s.prefix + "/agenda?d=" + d.Format("2006-01-02") + "&vue="
	evs, err := s.store.Events(ctx, visibles, start, end)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	var days []DayView
	for j := start; j.Before(end); j = j.AddDate(0, 0, 1) {
		days = append(days, DayView{Date: j, Key: j.Format("2006-01-02"), Link: s.linkCalendar("jour", j), Today: midnight(j).Equal(midnight(now)), OutsideMonth: j.Month() != d.Month()})
	}
	refs := make([]*DayView, len(days))
	for i := range days {
		refs[i] = &days[i]
	}
	distribute(evs, refs, folders, loc)
	switch mode {
	case "mois":
		for i := 0; i < len(days); i += 7 {
			week := days[i:min(i+7, len(days))]
			for k := range week {
				if n := len(week[k].All); n > 3 {
					week[k].Rest, week[k].All = n-3, week[k].All[:3]
				}
			}
			v.Weeks = append(v.Weeks, week)
		}
	case "liste":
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
	v.MiniTitle, v.MiniBefore, v.MiniAfter = titleMonth(d), s.linkCalendar(mode, p.AddDate(0, -1, 0)), s.linkCalendar(mode, p.AddDate(0, 1, 0))
	for j, n := mondayOf(p), 0; n < 42; j, n = j.AddDate(0, 0, 1), n+1 {
		if n%7 == 0 {
			if j.After(p.AddDate(0, 1, -1)) {
				break
			}
			v.Mini = append(v.Mini, nil)
		}
		v.Mini[len(v.Mini)-1] = append(v.Mini[len(v.Mini)-1], DayView{Date: j, Link: s.linkCalendar(mode, j), Today: midnight(j).Equal(midnight(now)), OutsideMonth: j.Month() != d.Month(), Selection: midnight(j).Equal(midnight(d))})
	}
	s.render(w, "agenda", v)
}

// numberDay writes the day of the month: « 1er », then digits.
func numberDay(d time.Time) string {
	if d.Day() == 1 {
		return "1er"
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
	Occurrence string
}

func whenEvent(e mail.Event, loc *time.Location) string {
	d, f := e.Start.In(loc), e.End.In(loc)
	if e.WholeDay {
		last := f.AddDate(0, 0, -1)
		if midnight(d).Equal(midnight(last)) {
			return dateLongue(d) + ", toute la journée"
		}
		return "Du " + strings.ToLower(dateLongue(d)) + " au " + strings.ToLower(dateLongue(last))
	}
	if midnight(d).Equal(midnight(f)) {
		return dateLongue(d) + ", de " + d.Format("15:04") + " à " + f.Format("15:04")
	}
	return "Du " + strings.ToLower(dateLongue(d)) + " à " + d.Format("15:04") + " au " + strings.ToLower(dateLongue(f)) + " à " + f.Format("15:04")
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
	occurrenceRequested(e, r)
	if p := r.URL.Query().Get("p"); p != "" {
		e.Response = p
	}
	accountResponse(e, s.account(r))
	id := r.URL.Query().Get("a")
	if id == "" {
		id = e.CalendarID
	}
	f, known := s.calendarOf(r, id)
	e.CalendarID = id
	s.render(w, "fiche-evenement", CardView{Ev: *e, Calendar: f, When: whenEvent(*e, s.store.Timezone(r.Context())), Query: r.URL.RawQuery,
		Editable: known && f.Writable() && (e.Organizer || e.OrganizerEmail == ""), CanRespond: e.Invite() && known && !f.Share, Occurrence: e.Occurrence})
}

// EventFormView is an event's form.
type EventFormView struct {
	Action, Title, Location, Description, Participants string
	Calendar                                           string
	Calendars                                          []mail.Folder
	DateStart, HourStart, DateEnd, HourEnd             string
	WholeDay, Private, New                             bool
	Frequence, Availability, Occurrence                string
	EndType, EndDate, CalendarOrigin                   string
	Interval, Count                                    int
	Days                                               []string
	ModifiedSeries                                     bool
	DaysWeek                                           []struct{ Code, Name string }
	Reminder                                           int
	Error                                              string
	InSeries                                           bool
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
	start := s.now().In(loc).Truncate(time.Hour).Add(time.Hour)
	if t, err := time.ParseInLocation("2006-01-02T15:04", r.URL.Query().Get("debut"), loc); err == nil {
		start = t
	} else if t, err := time.ParseInLocation("2006-01-02", r.URL.Query().Get("d"), loc); err == nil {
		start = t.Add(9 * time.Hour)
	}
	end := start.Add(time.Hour)
	if t, err := time.ParseInLocation("2006-01-02T15:04", r.URL.Query().Get("fin"), loc); err == nil && t.After(start) {
		end = t
	} else if t, err := time.ParseInLocation("2006-01-02", r.URL.Query().Get("f"), loc); err == nil && t.After(start) {
		end = t.Add(10 * time.Hour) // last day of a dragged range
	}
	f := EventFormView{Action: s.prefix + "/agenda/evenements", New: true, Calendars: calendars, Calendar: mail.PrimaryCalendar, Interval: 1, DaysWeek: mail.NamesDays, Availability: "B", Reminder: 15,
		DateStart: start.Format("2006-01-02"), HourStart: start.Format("15:04"), DateEnd: end.Format("2006-01-02"), HourEnd: end.Format("15:04"), WholeDay: r.URL.Query().Get("jour") == "1"}
	s.render(w, "form-evenement", f)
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
	d, f := e.Start.In(loc), e.End.In(loc)
	if e.WholeDay {
		f = f.AddDate(0, 0, -1)
	}
	var addresses []string
	for _, p := range e.Participants {
		addresses = append(addresses, mail.WriteAddress(p.Name, p.Email))
	}
	action := s.prefix + "/agenda/e/" + url.PathEscape(e.ID)
	form := EventFormView{Action: action, CalendarOrigin: e.CalendarID, Title: e.Title, Location: e.Location, Description: e.Description, Participants: strings.Join(addresses, "\n"), Calendar: e.CalendarID, Calendars: calendars,
		DateStart: d.Format("2006-01-02"), HourStart: d.Format("15:04"), DateEnd: f.Format("2006-01-02"), HourEnd: f.Format("15:04"), WholeDay: e.WholeDay, Private: e.Private,
		Frequence: choiceRepeat(*e), Availability: cmp.Or(e.Availability, "B"), Reminder: e.Reminder, InSeries: inSeries,
		Interval: max(1, e.Interval), Days: e.Days, Count: e.Repeats, ModifiedSeries: e.Recurring && !inSeries, DaysWeek: mail.NamesDays}
	switch {
	case !e.EndSeries.IsZero():
		form.EndType, form.EndDate = "date", e.EndSeries.In(loc).Format("2006-01-02")
	case e.Repeats > 0:
		form.EndType = "nombre"
	}
	if inSeries {
		form.Occurrence = e.Occurrence
	}
	s.render(w, "form-evenement", form)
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
func recurrenceOfForm(e *mail.Event, f *EventFormView, loc *time.Location) string {
	if f.Frequence == "" {
		return ""
	}
	if f.Interval < 1 || f.Interval > 99 {
		return "L’intervalle va de 1 à 99."
	}
	e.Interval = f.Interval
	if f.Frequence == "JOU" && len(f.Days) == 0 {
		return "Cochez au moins un jour."
	}
	if f.Frequence == "WEE" || f.Frequence == "JOU" {
		for _, j := range f.Days {
			if !slices.ContainsFunc(mail.NamesDays, func(n struct{ Code, Name string }) bool { return n.Code == j }) {
				return "Ce choix n’est pas reconnu."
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
			return "Indiquez la date de fin de la répétition."
		}
		e.EndSeries = d
	case "nombre":
		if f.Count < 1 || f.Count > 999 {
			return "Indiquez un nombre de fois entre 1 et 999."
		}
		e.Repeats = f.Count
	default:
		return "Ce choix n’est pas reconnu."
	}
	return ""
}

// eventOfForm reads an event and says what is wrong.
func (s *Server) eventOfForm(r *http.Request) (mail.Event, EventFormView, string) {
	loc := s.store.Timezone(r.Context())
	field := func(n string) string { return strings.TrimSpace(r.PostFormValue(n)) }
	f := EventFormView{Title: field("titre"), Location: field("lieu"), Description: strings.TrimRight(strings.ReplaceAll(r.PostFormValue("description"), "\r\n", "\n"), " \n"), Participants: r.PostFormValue("participants"), Calendar: r.PostFormValue("agenda"),
		DateStart: field("datedebut"), HourStart: field("heuredebut"), DateEnd: field("datefin"), HourEnd: field("heurefin"), WholeDay: r.PostFormValue("jourentier") != "", Private: r.PostFormValue("prive") != "",
		Frequence: r.PostFormValue("frequence"), Availability: r.PostFormValue("dispo"), Occurrence: r.PostFormValue("occurrence")}
	f.Reminder, _ = strconv.Atoi(r.PostFormValue("rappel"))
	f.Interval = 1
	if v := field("intervalle"); v != "" {
		f.Interval, _ = strconv.Atoi(v)
	}
	f.Count, _ = strconv.Atoi(r.PostFormValue("nombre"))
	f.EndType, f.EndDate, f.Days, f.DaysWeek = r.PostFormValue("fintype"), field("findate"), r.PostForm["jours"], mail.NamesDays
	e := mail.Event{Title: f.Title, Location: f.Location, Description: f.Description, CalendarID: f.Calendar, WholeDay: f.WholeDay, Private: f.Private, Frequence: f.Frequence, Availability: f.Availability, Reminder: f.Reminder, Occurrence: f.Occurrence}
	if f.Title == "" {
		return e, f, "Donnez un titre à l’événement."
	}
	if pattern := recurrenceOfForm(&e, &f, loc); pattern != "" {
		return e, f, pattern
	}
	if !slices.Contains([]string{"", "DAI", "OUV", "WEE", "JOU", "MON", "YEA"}, f.Frequence) || !slices.Contains([]string{"F", "B", "T", "O"}, f.Availability) {
		return e, f, "Ce choix n’est pas reconnu."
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
		return e, f, "Ces dates ne sont pas valides."
	}
	if !e.End.After(e.Start) {
		return e, f, "La fin doit venir après le début."
	}
	onFirstDay(&e, loc)
	if !e.EndSeries.IsZero() && e.EndSeries.Before(midnight(e.Start.In(loc))) {
		return e, f, "La répétition doit finir après le début."
	}
	for _, a := range mail.AddressesParticipants(f.Participants) {
		if a = strings.TrimSpace(a); a == "" {
			continue
		}
		p, err := netmail.ParseAddress(a)
		if err != nil {
			return e, f, "Cette adresse n’est pas valide : " + a
		}
		e.Participants = append(e.Participants, mail.Participant{Name: p.Name, Email: p.Address})
	}
	me := s.account(r)
	if id, err := s.store.Identity(r.Context()); err == nil {
		me, e.OrganizerName = cmp.Or(id.Account, me), id.Name
	}
	e.OrganizerEmail = me
	// In someone else's calendar, they remain the organizer: we write on their behalf.
	if a, ok := s.calendarOf(r, f.Calendar); ok && a.Share && a.Owner != "" {
		e.OrganizerEmail, e.OrganizerName, e.OrganizerBy = a.Owner, "", me
	}
	return e, f, ""
}

// saveEvent creates or modifies an event. A refusal comes back in the form.
func (s *Server) saveEvent(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	e, form, pattern := s.eventOfForm(r)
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
	if pattern != "" {
		form.Error = pattern
		var err error
		if form.Calendars, err = s.calendarsWritten(r); err != nil {
			s.failure(w, r, err)
			return
		}
		s.render(w, "form-evenement", form)
		return
	}
	var err error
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
	s.goTo(w, r, s.backFull(r))
}

// moveEvent changes the time of an event dragged in the grid. For a series, only
// the occurrence moves.
func (s *Server) moveEvent(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	start, err1 := strconv.ParseInt(r.PostFormValue("debut"), 10, 64)
	end, err2 := strconv.ParseInt(r.PostFormValue("fin"), 10, 64)
	if err1 != nil || err2 != nil || end <= start {
		s.refuse(w, r, "Ce créneau n’est pas valide.")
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
func (s *Server) deleteEvent(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	if err := s.store.DeleteEvent(r.Context(), r.PathValue("id"), r.PostFormValue("o")); err != nil {
		s.failure(w, r, err)
		return
	}
	s.goTo(w, r, s.backFull(r))
}

var codesResponse = map[string]string{"ACCEPT": mail.ResponseAccepted, "TENTATIVE": mail.ResponseProvisional, "DECLINE": mail.ResponseRefused}

// respondEvent replies to an invitation, from the calendar or from the message.
func (s *Server) respondEvent(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	verb := r.PostFormValue("verbe")
	if !mail.VerbValid(verb) {
		http.Error(w, "réponse inconnue", http.StatusBadRequest)
		return
	}
	id, occurrence := r.PathValue("id"), ""
	if r.PostFormValue("portee") == "date" {
		occurrence = r.PostFormValue("o")
	}
	if err := s.store.RespondInvitation(r.Context(), id, occurrence, verb); err != nil {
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
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	verb := r.PostFormValue("verbe")
	if !mail.VerbValid(verb) {
		http.Error(w, "réponse inconnue", http.StatusBadRequest)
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
	if err := s.store.RespondInvitation(ctx, msg, "", verb); err != nil {
		s.failure(w, r, err)
		return
	}
	if err := s.loadList(ctx, &v); err != nil {
		s.failure(w, r, err)
		return
	}
	announce(w, announcementResponse[verb])
	if slices.ContainsFunc(v.List, func(c mail.Conversation) bool { return c.ID == id }) {
		e, err := s.store.Event(ctx, msg, "")
		if err != nil {
			s.failure(w, r, err)
			return
		}
		e.Response = codesResponse[verb]
		card := s.cardInvitation(e, s.prefix+"/d/"+url.PathEscape(folderID)+"/m/"+url.PathEscape(id)+"/msg/"+url.PathEscape(msg))
		s.render(w, "invitation", card)
		return
	}
	s.afterDeparture(w, r, &v, folderID, after)
}

// afterDeparture opens the next one when a gesture in a mail made its conversation leave the
// list, and updates the list and the column.
func (s *Server) afterDeparture(w http.ResponseWriter, r *http.Request, v *View, folderID, after string) {
	ctx := r.Context()
	v.Selection = after
	address := s.prefix + "/d/" + url.PathEscape(folderID)
	if after != "" {
		if _, err := s.open(ctx, v); err != nil {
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
	s.render(w, "apres-action", *v)
}

// InvitationView is an invitation's card in a message.
type InvitationView struct {
	Ev     mail.Event
	When   string
	Link   string
	Action string // where to reply
}

// ButtonResponse is a choice offered to a guest. Once replied, only changing one's mind is
// offered: an « Accepter » button left prominent says one has not yet accepted.
type ButtonResponse struct {
	Verb, Label string
	Primary     bool
}

var announcementResponse = map[string]string{"ACCEPT": "Invitation acceptée.", "TENTATIVE": "Réponse provisoire envoyée.", "DECLINE": "Invitation refusée."}

func buttonsResponse(response string) []ButtonResponse {
	var out []ButtonResponse
	for _, b := range []ButtonResponse{
		{Verb: "DECLINE", Label: "Refuser"},
		{Verb: "TENTATIVE", Label: "Provisoire"},
		{Verb: "ACCEPT", Label: "Accepter"},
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
func (s *Server) cardInvitation(e *mail.Event, link string) InvitationView {
	return InvitationView{Ev: *e, When: whenEvent(*e, s.now().Location()), Link: s.linkCalendar("semaine", e.Start), Action: link + "/invitation"}
}

// tickCalendar shows or hides a calendar.
func (s *Server) tickCalendar(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	if err := s.store.TickCalendar(r.Context(), r.PathValue("id"), r.PostFormValue("coche") != ""); err != nil {
		s.failure(w, r, err)
		return
	}
	s.goTo(w, r, s.backFull(r))
}

// newCalendar creates a calendar.
func (s *Server) newCalendar(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	name, pattern := nameFolder(r.PostFormValue("nom"))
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
		s.refuse(w, r, alreadyTaken)
		return
	}
	if err := s.store.CreateCalendar(r.Context(), name, colorFree(calendars)); err != nil {
		s.errorName(w, r, err, alreadyTaken)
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

// AvailabilitiesView says who is busy during a slot.
type AvailabilitiesView struct {
	Rows  []AvailabilityView
	Error string
}

// AvailabilityView is a person's availability.
type AvailabilityView struct {
	Address string
	Busy    bool
	Detail  string
}

// availabilities checks the participants over the form's slot.
func (s *Server) availabilities(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	e, _, pattern := s.eventOfFormWithoutTitle(r)
	if pattern != "" {
		s.render(w, "dispos", AvailabilitiesView{Error: pattern})
		return
	}
	var addresses []string
	for _, p := range e.Participants {
		addresses = append(addresses, p.Email)
	}
	if len(addresses) == 0 {
		s.render(w, "dispos", AvailabilitiesView{Error: "Ajoutez d’abord des participants."})
		return
	}
	busy, err := s.store.Availabilities(r.Context(), addresses, e.Start, e.End)
	if err != nil {
		if errors.Is(err, mail.ErrSession) {
			s.failure(w, r, err)
			return
		}
		s.render(w, "dispos", AvailabilitiesView{Error: "Les disponibilités ne sont pas lisibles pour l’instant."})
		return
	}
	loc := s.store.Timezone(r.Context())
	v := AvailabilitiesView{}
	for _, a := range addresses {
		d := AvailabilityView{Address: a, Detail: "Disponible"}
		for _, c := range busy[a] {
			if c.Start.Before(e.End) && c.End.After(e.Start) {
				d.Busy, d.Detail = true, map[string]string{"b": "Occupé", "t": "Peut-être occupé", "u": "Absent"}[c.State]+" de "+c.Start.In(loc).Format("15:04")+" à "+c.End.In(loc).Format("15:04")
				break
			}
		}
		v.Rows = append(v.Rows, d)
	}
	s.render(w, "dispos", v)
}

// eventOfFormWithoutTitle reads the slot: one can check before having filled everything in.
func (s *Server) eventOfFormWithoutTitle(r *http.Request) (mail.Event, EventFormView, string) {
	if strings.TrimSpace(r.PostFormValue("titre")) == "" {
		r.PostForm.Set("titre", "-")
	}
	return s.eventOfForm(r)
}

// ClassResponse gives an event's style according to what the account replied.
func (v EventView) ClassResponse() string {
	return map[string]string{mail.ResponseWaiting: " ev-attente", mail.ResponseProvisional: " ev-provisoire", mail.ResponseRefused: " ev-refuse"}[v.Response]
}
