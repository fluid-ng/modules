// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Printing the agenda, as Classic's print dialog (ZmCalPrintDialog) and its /h/printcalendar page
// do it, in one page: the dialog's options on top, hidden on paper, then the period. The dialog
// offers the day, the week (the work week being the week with « Jours travaillés seulement »),
// the month and the list; a period, which the month widens to whole months and the week to whole
// weeks; the hours of the grid, the working hours of the day by default; a week or a day per page;
// the small calendar; the calendars, the displayed ones by default.

// Print views: Classic's dialog's.
const (
	printDay   = mail.ViewDay
	printWeek  = mail.ViewWeek
	printMonth = mail.ViewMonth
	printList  = mail.ViewList
)

// maxPrintDays bounds the period: a year, beyond which a printout is no longer one.
const maxPrintDays = 366

// PrintEvent is an event as the paper writes it.
type PrintEvent struct {
	When, Title, Place, Calendar string
	Cancelled                    bool
}

// PrintRow is an hour of a grid: what starts in it, day by day.
type PrintRow struct {
	Hour  string
	Cells [][]PrintEvent
}

// PrintDay is a day of the paper.
type PrintDay struct {
	Date                time.Time
	Label, Short        string
	OutsideMonth, Today bool
	Events              []PrintEvent // all of them, the whole day's first
}

// PrintPage is what one sheet holds, at least: a grid, a month or a list.
type PrintPage struct {
	Title     string
	Days      []PrintDay     // grid columns, or the list's days
	AllDay    [][]PrintEvent // grid: the whole day's events, day by day
	Rows      []PrintRow
	Weeks     [][]PrintDay // month
	Heads     []string     // month: the days' names
	Break     bool         // a new sheet before it
	MiniTitle string
	Mini      [][]PrintDay
	MiniHeads []string
}

// PrintCalendarChoice is a calendar offered to the printout.
type PrintCalendarChoice struct {
	ID, Name string
	Chosen   bool
}

// PrintCalendarView is the print page.
type PrintCalendarView struct {
	Account, Title              string
	Mode                        string
	From, To, HourFrom, HourTo  string
	WorkDays, WeekPage, DayPage bool
	Mini                        bool
	Calendars                   []PrintCalendarChoice
	Pages                       []PrintPage
	Note                        string // what the page changed in the asked period
	Views                       [][2]string
	ManyCalendars, Empty        bool
}

// hourOf reads « HH:MM » in minutes of the day.
func hourOf(v string) (int, bool) {
	t, err := time.Parse("15:04", v)
	if err != nil {
		return 0, false
	}
	return t.Hour()*60 + t.Minute(), true
}

func hourText(m int) string { return fmt.Sprintf("%02d:%02d", m/60, m%60) }

// printEvent writes an event for one day: its hours within that day, 24:00 when it goes on.
func printEvent(l *i18n.Lang, v EventView, day time.Time, loc *time.Location, calendars map[string]mail.Folder) PrintEvent {
	p := PrintEvent{Title: v.Title, Place: v.Location, Cancelled: v.Cancelled, Calendar: calendars[v.CalendarID].Name}
	if p.Title == "" {
		p.Title = l.T("(untitled)")
	}
	if v.WholeDay || v.End.Sub(v.Start) >= 24*time.Hour {
		return p
	}
	start, end := v.Start.In(loc), v.End.In(loc)
	if start.Before(day) {
		start = day
	}
	if next := day.AddDate(0, 0, 1); end.After(next) {
		end = next
	}
	p.When = start.Format("15:04") + "–" + end.Format("15:04")
	if end.Equal(day.AddDate(0, 0, 1)) {
		p.When = start.Format("15:04") + "–24:00"
	}
	return p
}

// printCalendar is the print page of the agenda.
func (s *Server) printCalendar(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	loc := s.store.Timezone(ctx)
	now := s.now().In(loc)
	prefs, err := s.store.CalendarPrefs(ctx)
	if err != nil {
		s.log.Warn("calendar preferences", "err", err)
		prefs = mail.DefaultCalendarPrefs()
	}
	q := r.URL.Query()
	v := PrintCalendarView{Account: s.account(r), Views: [][2]string{{printDay, i18n.Mark("Day|view")}, {printWeek, i18n.Mark("Week|view")}, {printMonth, i18n.Mark("Month|view")}, {printList, i18n.Mark("List|view")}}}
	// The view: the screen's, the work week being the week of worked days, as the dialog takes it.
	mode := q.Get("vue")
	v.WorkDays = q.Get("travail") != ""
	if mode == mail.ViewWorkWeek {
		mode, v.WorkDays = printWeek, true
	}
	if !slices.ContainsFunc(v.Views, func(m [2]string) bool { return m[0] == mode }) {
		mode = printWeek
	}
	v.Mode = mode
	v.WeekPage, v.DayPage, v.Mini = q.Get("parsemaine") != "", q.Get("parjour") != "", q.Get("mini") != ""
	d := now
	if t, err := time.ParseInLocation("2006-01-02", q.Get("d"), loc); err == nil {
		d = t
	}
	// The period: the view's around d, or the one asked, widened as the dialog widens it.
	start, end, _, _, _ := marker(lang(r), mode, d, prefs)
	from, to := start, end.AddDate(0, 0, -1)
	if mode == printMonth { // the month, not the weeks that frame it on screen
		from = time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, loc)
		to = from.AddDate(0, 1, -1)
	}
	if t, err := time.ParseInLocation("2006-01-02", q.Get("du"), loc); err == nil {
		from = t
	}
	if t, err := time.ParseInLocation("2006-01-02", q.Get("au"), loc); err == nil {
		to = t
	}
	if to.Before(from) {
		from, to = to, from
	}
	switch mode {
	case printMonth:
		from = time.Date(from.Year(), from.Month(), 1, 0, 0, 0, 0, loc)
		to = time.Date(to.Year(), to.Month()+1, 0, 0, 0, 0, 0, loc)
	case printWeek:
		from, to = prefs.WeekStart(from), prefs.WeekStart(to).AddDate(0, 0, 6)
	}
	if to.Sub(from) > maxPrintDays*24*time.Hour {
		to = from.AddDate(0, 0, maxPrintDays)
		v.Note = lang(r).Tf("The period is brought down to one year, until %s.", dayText(lang(r), to))
	}
	v.From, v.To = from.Format("2006-01-02"), to.Format("2006-01-02")
	// The title: the months, or the days printed, from the first to the last worked one if asked.
	first, last := from, to
	for v.WorkDays && first.Before(last) && !prefs.Worked(first.Weekday()) {
		first = first.AddDate(0, 0, 1)
	}
	for v.WorkDays && last.After(first) && !prefs.Worked(last.Weekday()) {
		last = last.AddDate(0, 0, -1)
	}
	v.Title = titleSpan(lang(r), first, last)
	if mode == printMonth {
		v.Title = titleMonth(lang(r), from)
		if from.Month() != to.Month() || from.Year() != to.Year() {
			v.Title += " – " + titleMonth(lang(r), to)
		}
	}
	// The grid's hours: the working hours of the day, as the dialog proposes them.
	hourFrom, hourTo := 8*60, 18*60
	if wd := prefs.Work[d.Weekday()]; wd.On && wd.End > wd.Start {
		hourFrom, hourTo = wd.Start, wd.End
	}
	if m, ok := hourOf(q.Get("de")); ok {
		hourFrom = m
	}
	if m, ok := hourOf(q.Get("a")); ok {
		hourTo = m
	}
	if hourTo <= hourFrom {
		hourFrom, hourTo = hourTo, hourFrom
	}
	if hourTo == hourFrom {
		hourTo = min(hourFrom+60, 24*60)
	}
	v.HourFrom, v.HourTo = hourText(hourFrom), hourText(hourTo)
	// The calendars: the displayed ones, or those ticked in the form.
	calendars, err := s.store.Calendars(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	asked := q["agenda"]
	folders := map[string]mail.Folder{}
	var chosen []mail.Folder
	for _, c := range calendars {
		if c.Trash {
			continue
		}
		folders[c.ID] = c
		pick := c.Ticked
		if q.Get("choix") != "" {
			pick = slices.Contains(asked, c.ID)
		}
		v.Calendars = append(v.Calendars, PrintCalendarChoice{ID: c.ID, Name: c.Name, Chosen: pick})
		if pick {
			chosen = append(chosen, c)
		}
	}
	v.ManyCalendars = len(chosen) > 1
	named := map[string]mail.Folder{} // an event says its calendar when several are printed
	if v.ManyCalendars {
		named = folders
	}
	evs, err := s.store.Events(ctx, chosen, from, to.AddDate(0, 0, 1))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if !prefs.ShowDeclined {
		evs = slices.DeleteFunc(evs, func(e mail.Event) bool { return e.Response == mail.ResponseRefused })
	}
	v.Empty = len(evs) == 0
	var days []DayView
	for j := from; !j.After(to); j = j.AddDate(0, 0, 1) {
		days = append(days, DayView{Date: j})
	}
	refs := make([]*DayView, len(days))
	for i := range days {
		refs[i] = &days[i]
	}
	distribute(evs, refs, folders, loc)
	paper := func(dv DayView) PrintDay {
		p := PrintDay{Date: dv.Date, Label: dateLongue(lang(r), dv.Date), Short: dayAbbr(lang(r), dv.Date.Weekday()) + " " + strconv.Itoa(dv.Date.Day()),
			Today: midnight(dv.Date).Equal(midnight(now))}
		for _, e := range dv.All {
			p.Events = append(p.Events, printEvent(lang(r), e, dv.Date, loc, named))
		}
		return p
	}
	kept := func(dv DayView) bool { return !v.WorkDays || prefs.Worked(dv.Date.Weekday()) }
	var heads []string
	for _, wd := range prefs.WeekDays() {
		if !v.WorkDays || prefs.Worked(wd) {
			heads = append(heads, dayName(lang(r), wd))
		}
	}
	mini := func(p *PrintPage, of time.Time) {
		if !v.Mini {
			return
		}
		first := time.Date(of.Year(), of.Month(), 1, 0, 0, 0, 0, loc)
		p.MiniTitle = titleMonth(lang(r), first)
		for _, wd := range prefs.WeekDays() {
			p.MiniHeads = append(p.MiniHeads, dayInitial(lang(r), wd))
		}
		for j := prefs.WeekStart(first); !j.After(first.AddDate(0, 1, -1)); j = j.AddDate(0, 0, 7) {
			var week []PrintDay
			for k := range 7 {
				x := j.AddDate(0, 0, k)
				week = append(week, PrintDay{Date: x, OutsideMonth: x.Month() != first.Month(), Today: midnight(x).Equal(midnight(now))})
			}
			p.Mini = append(p.Mini, week)
		}
	}
	grid := func(title string, group []DayView) PrintPage {
		p := PrintPage{Title: title}
		for _, dv := range group {
			p.Days = append(p.Days, paper(dv))
		}
		whole := false
		p.AllDay = make([][]PrintEvent, len(group))
		for i, dv := range group {
			for _, e := range dv.AllDay {
				p.AllDay[i], whole = append(p.AllDay[i], printEvent(lang(r), e, dv.Date, loc, named)), true
			}
		}
		if !whole {
			p.AllDay = nil
		}
		for h := hourFrom / 60 * 60; h < hourTo; h += 60 {
			row := PrintRow{Hour: hourText(h), Cells: make([][]PrintEvent, len(group))}
			for i, dv := range group {
				for _, e := range dv.Timed {
					// An event before the first hour goes in the first row, one after the last in the last.
					m := e.Minute
					if (m >= h || h == hourFrom/60*60) && (m < h+60 || h+60 >= hourTo) {
						row.Cells[i] = append(row.Cells[i], printEvent(lang(r), e, dv.Date, loc, named))
					}
				}
			}
			p.Rows = append(p.Rows, row)
		}
		return p
	}
	switch mode {
	case printDay:
		for _, dv := range days {
			if kept(dv) {
				p := grid(dateLongue(lang(r), dv.Date), []DayView{dv})
				p.Break = v.DayPage
				mini(&p, dv.Date)
				v.Pages = append(v.Pages, p)
			}
		}
	case printWeek:
		for i := 0; i < len(days); i += 7 {
			var group []DayView
			for _, dv := range days[i:min(i+7, len(days))] {
				if kept(dv) {
					group = append(group, dv)
				}
			}
			if len(group) == 0 {
				continue
			}
			if v.DayPage {
				for _, dv := range group {
					p := grid(dateLongue(lang(r), dv.Date), []DayView{dv})
					p.Break = true
					mini(&p, dv.Date)
					v.Pages = append(v.Pages, p)
				}
				continue
			}
			p := grid(titleSpan(lang(r), group[0].Date, group[len(group)-1].Date), group)
			p.Break = v.WeekPage
			mini(&p, group[0].Date)
			v.Pages = append(v.Pages, p)
		}
	case printMonth:
		for m := from; !m.After(to); m = m.AddDate(0, 1, 0) {
			p := PrintPage{Title: titleMonth(lang(r), m), Heads: heads, Break: true}
			last := m.AddDate(0, 1, -1)
			for j := prefs.WeekStart(m); !j.After(last); j = j.AddDate(0, 0, 7) {
				var week []PrintDay
				for k := range 7 {
					x := j.AddDate(0, 0, k)
					if v.WorkDays && !prefs.Worked(x.Weekday()) {
						continue
					}
					pd := PrintDay{Date: x, OutsideMonth: x.Month() != m.Month()}
					if i := int(x.Sub(from).Hours()/24 + 0.5); !pd.OutsideMonth && i >= 0 && i < len(days) {
						pd = paper(days[i])
					}
					pd.OutsideMonth = x.Month() != m.Month()
					week = append(week, pd)
				}
				p.Weeks = append(p.Weeks, week)
			}
			mini(&p, m)
			v.Pages = append(v.Pages, p)
		}
	default:
		p := PrintPage{Title: v.Title}
		for _, dv := range days {
			if kept(dv) && len(dv.All) > 0 {
				p.Days = append(p.Days, paper(dv))
			}
		}
		mini(&p, from)
		v.Pages = append(v.Pages, p)
	}
	if len(v.Pages) > 0 {
		v.Pages[0].Break = false
	}
	if len(v.Pages) == 1 && v.Pages[0].Title == v.Title {
		v.Pages[0].Title = "" // the page's title already says it
	}
	s.render(w, r, "impression-agenda", v)
}
