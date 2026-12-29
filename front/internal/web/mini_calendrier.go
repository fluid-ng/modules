// SPDX-License-Identifier: AGPL-3.0-or-later
package web

import (
	"net/http"
	"net/url"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The small calendar of Courrier, at the bottom of the folders, as Classic shows it in every
// application (ZmCalViewController, the mini calendar): the month, the days of the displayed
// calendars that have an event in bold (GetMiniCal), today marked. A day opens the agenda there. A
// mail dropped on a day opens the form of a new event at that date, filled from the mail as
// « Créer un rendez-vous » fills it (fillEventFromMail); with Shift, a task due that day: Classic's
// _miniCalDropTargetListener, one mail at a time. Nothing is written until the form is sent.
//
// A choice of the account, off by default (mail.FrontPrefs.MiniCalendar). The page of the mail
// carries only its place; the calendar comes by itself (/mini), so that the mail's page waits for
// none of its calls.

// MiniView is the small calendar of a month.
type MiniView struct {
	Title         string // the month
	Before, After string // the small calendar of the months around
	Heads         []string
	Weeks         [][]DayView
	WeekNumbers   bool
	Task          string // where a mail dropped with Shift opens the new task
}

// miniCalendar serves the small calendar of a month (mois, « 2006-01 »), this month by default.
func (s *Server) miniCalendar(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	loc := s.store.Timezone(ctx)
	now := s.now().In(loc)
	prefs, err := s.store.CalendarPrefs(ctx)
	if err != nil {
		s.log.Warn("mini calendar: calendar preferences", "err", err)
		prefs = mail.DefaultCalendarPrefs()
	}
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
	if t, err := time.ParseInLocation("2006-01", r.URL.Query().Get("mois"), loc); err == nil && t.Year() > 1900 && t.Year() < 3000 {
		month = t
	}
	link := func(m time.Time) string { return s.prefix + "/mini?mois=" + m.Format("2006-01") }
	v := MiniView{Title: titleMonth(lang(r), month), Before: link(month.AddDate(0, -1, 0)), After: link(month.AddDate(0, 1, 0)), WeekNumbers: prefs.WeekNumbers}
	if s.offers(mail.UnofferedTasks) {
		v.Task = s.prefix + "/taches/l/" + url.PathEscape(mail.TaskList) + "/nouvelle"
	}
	for _, wd := range prefs.WeekDays() {
		v.Heads = append(v.Heads, dayInitial(lang(r), wd))
	}
	first := prefs.WeekStart(month)
	last := month.AddDate(0, 1, -1)
	var days []*DayView
	for j, n := first, 0; n < 42; j, n = j.AddDate(0, 0, 1), n+1 {
		if n%7 == 0 {
			if j.After(last) {
				break
			}
			v.Weeks = append(v.Weeks, nil)
		}
		k := len(v.Weeks) - 1
		v.Weeks[k] = append(v.Weeks[k], DayView{Date: j, Key: j.Format("2006-01-02"), Link: s.prefix + "/agenda?d=" + j.Format("2006-01-02"),
			Today: midnight(j).Equal(midnight(now)), OutsideMonth: j.Month() != month.Month()})
	}
	for k := range v.Weeks {
		for i := range v.Weeks[k] {
			days = append(days, &v.Weeks[k][i])
		}
	}
	// The days in bold: those of the calendars the agenda shows, as Classic's checked ones.
	if calendars, err := s.store.Calendars(ctx); err == nil {
		var shown []mail.Folder
		for _, c := range calendars {
			if c.Ticked && !c.Trash {
				shown = append(shown, c)
			}
		}
		end := days[len(days)-1].Date.AddDate(0, 0, 1)
		if busy, err := s.store.BusyDays(ctx, shown, first, end); err == nil {
			for _, d := range days {
				d.Busy = busy[d.Key]
			}
		} else {
			s.log.Warn("mini calendar: busy days", "err", err)
		}
	} else {
		s.log.Warn("mini calendar: calendars", "err", err)
	}
	w.Header().Set("Cache-Control", "private, no-store")
	s.render(w, r, "mini-courrier", v)
}
