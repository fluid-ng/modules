// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"context"
	"net/http"
	"slices"
)

// BusyCalendarView is an own calendar, and whether it counts in the free and busy times: Classic's
// « Exclure du libre/occupé », a box per calendar here, beside who may see them.
type BusyCalendarView struct {
	ID, Name string
	Counts   bool
}

// busyCalendars lists the account's own calendars; unreadable, the card is not offered.
func (s *Server) busyCalendars(ctx context.Context) []BusyCalendarView {
	l, err := s.store.Calendars(ctx)
	if err != nil {
		s.log.Warn("free/busy calendars", "err", err)
		return nil
	}
	var out []BusyCalendarView
	for _, f := range l {
		if calendarOwn(f) {
			out = append(out, BusyCalendarView{ID: f.ID, Name: cmp.Or(f.Short, f.Name), Counts: !f.NoFreeBusy})
		}
	}
	return out
}

// writeBusyCalendars writes what changed: the calendars ticked count, the others are left out.
// Only the account's own calendars are read from the form.
func (s *Server) writeBusyCalendars(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	l, err := s.store.Calendars(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	counted := r.PostForm["compte"]
	for _, f := range l {
		if !calendarOwn(f) {
			continue
		}
		if counts := slices.Contains(counted, f.ID); counts == f.NoFreeBusy {
			if err := s.store.ExcludeFreeBusy(ctx, f.ID, !counts); err != nil {
				s.failure(w, r, err)
				return
			}
		}
	}
	http.Redirect(w, r, s.prefix+"/reglages/agenda?ok=libre-occupe#libre-occupe", http.StatusSeeOther)
}
