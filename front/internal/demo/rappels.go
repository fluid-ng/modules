// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"slices"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Reminders, as Zimbra keeps them: one alarm per event, for its next occurrence not yet dismissed.
// The alarms of the half-hour before the demo started count as not dismissed, so that one shows.

func (s *Store) Reminders(ctx context.Context, calendars []mail.Folder, from, to time.Time) ([]mail.Reminder, error) {
	evs, err := s.Events(ctx, calendars, from, to.Add(14*24*time.Hour)) // an occurrence may remind days ahead
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := map[string]mail.Reminder{}
	for _, e := range evs {
		if e.Reminder == 0 || e.Cancelled || e.Response == mail.ResponseRefused {
			continue
		}
		alarm := e.Start.Add(-time.Duration(max(e.Reminder, 0)) * time.Minute) // ReminderAtStart: at the start
		done := s.alarmsFrom
		if d, ok := s.dismissed[e.ID]; ok {
			done = d
		}
		if !alarm.After(done) || alarm.After(to) {
			continue
		}
		if r, ok := next[e.ID]; ok && !alarm.Before(r.Alarm) {
			continue
		}
		next[e.ID] = mail.Reminder{ID: e.ID, Title: e.Title, Location: e.Location, Start: e.Start, WholeDay: e.WholeDay, Alarm: alarm}
	}
	out := make([]mail.Reminder, 0, len(next))
	for id, r := range next {
		if until, ok := s.snoozed[id]; ok {
			r.Alarm = until
		}
		out = append(out, r)
	}
	return out, nil
}

// TaskReminders: a task reminds once, at its time, unless dismissed since. Completed, it has none.
func (s *Store) TaskReminders(_ context.Context, lists []mail.Folder) ([]mail.Reminder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []mail.Reminder
	for _, t := range s.tasks {
		if !slices.ContainsFunc(lists, func(l mail.Folder) bool { return l.ID == t.ListID }) {
			continue
		}
		done := s.alarmsFrom
		if d, ok := s.dismissed[t.ID]; ok {
			done = d
		}
		if !t.Reminder.After(done) {
			continue
		}
		r := mail.Reminder{ID: t.ID, Title: t.Title, Location: t.Location, WholeDay: true, Alarm: t.Reminder, Task: true, TaskID: t.ID, List: t.ListID, Deadline: t.Deadline}
		if until, ok := s.snoozed[t.ID]; ok {
			r.Alarm = until
		}
		out = append(out, r)
	}
	return out, nil
}

func (s *Store) SnoozeReminder(_ context.Context, r mail.Reminder, until time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snoozed[r.ID] = until
	return nil
}

func (s *Store) DismissReminder(_ context.Context, r mail.Reminder, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.snoozed, r.ID)
	s.dismissed[r.ID] = at
	return nil
}
