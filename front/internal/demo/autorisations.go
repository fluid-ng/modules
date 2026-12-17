// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// CalendarRights gives the ACEs kept: none at first, the server's default (everyone).
func (s *Store) CalendarRights(context.Context) ([]mail.ACE, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.rights), nil
}

// SetRights replaces the ACEs, as an administrator may: for the tests.
func (s *Store) SetRights(l []mail.ACE) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rights = slices.Clone(l)
}

// WriteRights grants, then revokes, as the server does: one ACE per right and grantee, a new one
// replacing the old. A grantee named outside the demo's domain is no account of the server; a list
// is one as a list (grp) only.
func (s *Store) WriteRights(_ context.Context, grant, revoke []mail.ACE) error {
	for _, a := range slices.Concat(grant, revoke) {
		if !slices.Contains(mail.RightsCalendar, a.Right) {
			return fmt.Errorf("right %q outside the calendar", a.Right)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	grant = slices.Clone(grant)
	for i, a := range grant {
		if a.Type != mail.GranteeUser && a.Type != mail.GranteeGroup {
			continue
		}
		if !strings.HasSuffix(strings.ToLower(a.Grantee), "@exemple.fr") {
			return mail.ErrNoSuchAccount
		}
		if s.listIndex(a.Grantee) >= 0 {
			grant[i].Type = mail.GranteeGroup // as the server does, an account that is not one stays a list
		}
	}
	same := func(a, b mail.ACE) bool {
		return a.Right == b.Right && a.Type == b.Type && strings.EqualFold(a.Grantee, b.Grantee)
	}
	for _, a := range grant {
		s.rights = slices.DeleteFunc(s.rights, func(x mail.ACE) bool { return same(x, a) })
		s.rights = append(s.rights, a)
	}
	for _, a := range revoke {
		s.rights = slices.DeleteFunc(s.rights, func(x mail.ACE) bool { return same(x, a) })
	}
	return nil
}
