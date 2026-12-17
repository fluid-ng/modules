// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"slices"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// SenderLists gives the lists, with the server's default limits.
func (s *Store) SenderLists(context.Context) (mail.SenderLists, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return mail.SenderLists{Blocked: slices.Clone(s.blocked), Allowed: slices.Clone(s.allowed),
		MaxBlocked: mail.SenderListMax, MaxAllowed: mail.SenderListMax}, nil
}

// WriteSenderLists keeps them.
func (s *Store) WriteSenderLists(_ context.Context, blocked, allowed []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blocked, s.allowed = slices.Clone(blocked), slices.Clone(allowed)
	return nil
}
