// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"slices"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Invitations gives the demo's: added by themselves, as the server's default, the refusal only
// inside unless SetDeniedTargets says otherwise.
func (s *Store) Invitations(ctx context.Context) (mail.Invitations, error) {
	f, _ := s.Forwarding(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	targets := s.deniedTargets
	if targets == "" {
		targets = mail.DeniedInternal
	}
	return mail.Invitations{AutoAdd: !s.noAutoAdd, DeniedReply: s.deniedReply, DeniedTargets: targets,
		ForwardTo: slices.Clone(s.forwardInvites), Forwarding: f}, nil
}

// SetDeniedTargets says whom the refusal may go to, as the administrator would: for the tests.
func (s *Store) SetDeniedTargets(t string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deniedTargets = t
}

// SetForwardInvites sets the copies, as Classic or an administrator would: for the tests.
func (s *Store) SetForwardInvites(l []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forwardInvites = slices.Clone(l)
}

// WriteInvitations keeps them.
func (s *Store) WriteInvitations(_ context.Context, i mail.Invitations) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noAutoAdd, s.deniedReply, s.forwardInvites = !i.AutoAdd, i.DeniedReply, slices.Clone(i.ForwardTo)
	return nil
}
