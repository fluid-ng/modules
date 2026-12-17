// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Calendar and task reminders on screen. Every page asks which are due (GET /rappels), and asks
// again when the next one falls due, or at the latest after reminderRecheck: one search of the
// calendars and one of the task lists each time, as Classic does every hour and on each change. The
// alarms are the server's: putting one off or closing it goes through it (SnoozeCalendarItemAlarm,
// DismissCalendarItemAlarm), and Classic, a phone or another tab see the same.

const (
	// The occurrences searched: a week back, as Classic, for what was left on screen; an hour
	// ahead, to know when the next one falls due.
	reminderLookBack  = 7 * 24 * time.Hour
	reminderLookAhead = time.Hour
	reminderRecheck   = 15 * time.Minute
)

// snoozeChoices are the delays offered, in minutes.
var snoozeChoices = []int{5, 10, 15, 30, 60}

// ReminderView is one reminder due.
type ReminderView struct {
	ID, Title, Location, When, Link, Icon string
}

// RemindersView is the block of the page; Refresh says in how many seconds to ask again.
type RemindersView struct {
	Due     []ReminderView
	Refresh int
	Snooze  []int
}

// ownCalendars are those the reminders come from: the account's own, as Classic does by default.
// A shared calendar reminds its owner.
func (s *Server) ownCalendars(ctx context.Context) ([]mail.Folder, error) {
	all, err := s.store.Calendars(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(f mail.Folder) bool { return f.Remote != "" || f.Trash }), nil
}

// ownTaskLists, likewise: a shared list reminds its owner.
func (s *Server) ownTaskLists(ctx context.Context) ([]mail.Folder, error) {
	all, err := s.store.ListsTasks(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(f mail.Folder) bool { return f.Remote != "" || f.Trash || f.ID == mail.ListTrashTasks }), nil
}

// taskReminders reads the tasks' alarms. A failure there costs only them: the calendar's still show.
func (s *Server) taskReminders(ctx context.Context) ([]mail.Reminder, error) {
	lists, err := s.ownTaskLists(ctx)
	if err == nil {
		var l []mail.Reminder
		if l, err = s.store.TaskReminders(ctx, lists); err == nil {
			return l, nil
		}
	}
	if errors.Is(err, mail.ErrSession) {
		return nil, err
	}
	s.log.Warn("task reminders", "err", err)
	return nil, nil
}

// dueReminders reads the alarms, keeps those whose time has come, and says when to look again.
func (s *Server) dueReminders(ctx context.Context) (RemindersView, []mail.Reminder, error) {
	l := i18n.From(ctx)
	now := s.now()
	v := RemindersView{Snooze: snoozeChoices}
	calendars, err := s.ownCalendars(ctx)
	if err != nil {
		return v, nil, err
	}
	all, err := s.store.Reminders(ctx, calendars, now.Add(-reminderLookBack), now.Add(reminderLookAhead))
	if err != nil {
		return v, nil, err
	}
	tasks, err := s.taskReminders(ctx)
	if err != nil {
		return v, nil, err
	}
	all = append(all, tasks...)
	slices.SortFunc(all, func(a, b mail.Reminder) int { return a.Alarm.Compare(b.Alarm) })
	next := now.Add(reminderRecheck)
	var due []mail.Reminder
	loc := s.store.Timezone(ctx)
	for _, r := range all {
		if r.Alarm.After(now) {
			if r.Alarm.Before(next) {
				next = r.Alarm
			}
			continue
		}
		due = append(due, r)
		if r.Task {
			v.Due = append(v.Due, ReminderView{ID: r.ID, Title: cmpTitle(l, r.Title), Location: r.Location, When: taskReminderWhen(l, r.Deadline, now.In(loc), loc),
				Link: s.prefix + "/taches/l/" + url.PathEscape(r.List) + "/t/" + url.PathEscape(r.TaskID), Icon: "tache"})
			continue
		}
		v.Due = append(v.Due, ReminderView{ID: r.ID, Title: cmpTitle(l, r.Title), Location: r.Location, When: reminderWhen(l, r, now.In(loc), loc),
			Link: s.prefix + "/agenda?d=" + r.Start.In(loc).Format("2006-01-02"), Icon: "cal"})
	}
	v.Refresh = max(int(math.Ceil(next.Sub(now).Seconds())), 5)
	return v, due, nil
}

func cmpTitle(l *i18n.Lang, t string) string {
	if strings.TrimSpace(t) == "" {
		return l.T("(untitled)")
	}
	return t
}

// reminderWhen says when the occurrence is, from now: « 10:00, dans 12 min », « a commencé à
// 09:00 », « Demain, 10:00 », « toute la journée ».
func reminderWhen(l *i18n.Lang, r mail.Reminder, now time.Time, loc *time.Location) string {
	if r.Start.IsZero() {
		return ""
	}
	start := r.Start.In(loc)
	if r.WholeDay {
		// An all-day occurrence is a date: read in UTC, it would slip by a day in the west.
		start = time.Date(r.Start.Year(), r.Start.Month(), r.Start.Day(), 0, 0, 0, 0, loc)
	}
	day := func(t time.Time) string { return dayFrom(l, t, now, loc) }
	if r.WholeDay {
		return l.Tf("%s, all day", day(start))
	}
	hour := start.Format("15:04")
	until := start.Sub(now)
	sameDay := start.Format("2006-01-02") == now.In(loc).Format("2006-01-02")
	switch {
	case until > 0 && until <= time.Hour:
		return l.Tf("%s, in %d min", hour, int(math.Ceil(until.Minutes())))
	case until > 0 && sameDay:
		return l.Tf("Today, %s", hour)
	case until > 0:
		return l.Tf("%s, %s", day(start), hour)
	case sameDay:
		return l.Tf("Started at %s", hour)
	}
	return l.Tf("%s, %s", day(start), hour)
}

// dayFrom names a day from now: « Aujourd’hui », « Demain », « Hier », or « Lundi 9 novembre ».
func dayFrom(l *i18n.Lang, t, now time.Time, loc *time.Location) string {
	ny, nm, nd := now.Date()
	days := int(math.Round(time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc).Sub(time.Date(ny, nm, nd, 0, 0, 0, 0, loc)).Hours() / 24))
	switch days {
	case 0:
		return l.T("Today")
	case 1:
		return l.T("Tomorrow")
	case -1:
		return l.T("Yesterday")
	}
	return dayName(l, t.Weekday()) + " " + t.Format("2") + " " + monthName(l, t.Month())
}

// taskReminderWhen says what a task reminds of: its due date, or that it has passed, as Classic's
// « La tâche est arrivée à échéance ».
func taskReminderWhen(l *i18n.Lang, deadline, now time.Time, loc *time.Location) string {
	if deadline.IsZero() {
		return l.T("Task")
	}
	d := deadline.In(loc)
	when := lowerFirst(l, dayFrom(l, d, now, loc))
	if midnight(d).Before(midnight(now)) {
		return l.Tf("Task past due %s", when)
	}
	return l.Tf("Task, due %s", when)
}

func (s *Server) reminders(w http.ResponseWriter, r *http.Request) {
	v, _, err := s.dueReminders(r.Context())
	if err != nil {
		s.remindersFailed(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, "rappels", v)
}

// remindersFailed keeps the page as it is: a reminder that cannot be read must not cost the mail.
// The block asks again a little later.
func (s *Server) remindersFailed(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, mail.ErrSession) {
		s.failure(w, r, err)
		return
	}
	s.log.Warn("reminders", "err", err)
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, "rappels", RemindersView{Refresh: int(reminderRecheck.Seconds())})
}

// reminderAction puts off or closes reminders due: one (path), or all those of the form. Only
// those still due are touched, read again from the server: the page may be older.
func (s *Server) reminderAction(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	act := r.PathValue("geste")
	var until time.Time
	switch act {
	case "ignorer":
	case "plus-tard":
		minutes, err := strconv.Atoi(r.PostFormValue("minutes"))
		if err != nil || !slices.Contains(snoozeChoices, minutes) {
			http.Error(w, lang(r).T("unknown delay"), http.StatusBadRequest)
			return
		}
		until = s.now().Add(time.Duration(minutes) * time.Minute)
	default:
		http.NotFound(w, r)
		return
	}
	wanted := r.PostForm["id"]
	if id := r.PathValue("id"); id != "" {
		wanted = []string{id}
	}
	_, due, err := s.dueReminders(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	for _, rem := range due {
		if !slices.Contains(wanted, rem.ID) {
			continue
		}
		if act == "ignorer" {
			err = s.store.DismissReminder(ctx, rem, s.now())
		} else {
			err = s.store.SnoozeReminder(ctx, rem, until)
		}
		if err != nil {
			s.failure(w, r, fmt.Errorf("reminder %s: %w", rem.ID, err))
			return
		}
	}
	s.reminders(w, r)
}
