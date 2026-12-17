// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// CalendarPrefs gives the calendar's preferences: the front's defaults until they are set.
func (s *Store) CalendarPrefs(context.Context) (mail.CalendarPrefs, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.calendarPrefs == nil {
		return mail.DefaultCalendarPrefs(), nil
	}
	return *s.calendarPrefs, nil
}

// WriteCalendarPrefs keeps them.
func (s *Store) WriteCalendarPrefs(_ context.Context, p mail.CalendarPrefs) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calendarPrefs = &p
	return nil
}
