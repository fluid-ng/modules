// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"slices"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Forwarding gives the demo's: offered unless OfferForwarding said no, with the server's default
// bounds.
func (s *Store) Forwarding(context.Context) (mail.Forwarding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return mail.Forwarding{Enabled: !s.forwardingOff, Addresses: slices.Clone(s.forwarding), NoLocalCopy: s.noLocalCopy,
		MaxAddrs: mail.ForwardingMaxAddrs, MaxLength: mail.ForwardingMaxLength, Own: []string{meDemo.Email}}, nil
}

// OfferForwarding says whether the class of service offers forwarding.
func (s *Store) OfferForwarding(offered bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forwardingOff = !offered
}

// WriteForwarding keeps it.
// KeepLocalCopy keeps the messages here again.
func (s *Store) KeepLocalCopy(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noLocalCopy = false
	return nil
}

func (s *Store) WriteForwarding(_ context.Context, addresses []string, noLocalCopy bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forwarding, s.noLocalCopy = slices.Clone(addresses), noLocalCopy
	return nil
}
