// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// ExternalAccess gives the demo's: POP offered unless OfferPop said no, IMAP's preference there.
func (s *Store) ExternalAccess(context.Context) (mail.ExternalAccess, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.otherClients
	a.PopOffered, a.ImapOffered, a.PopDelete = !s.popOff, true, mail.ReadPopDelete(a.PopDelete)
	return a, nil
}

// WriteExternalAccess keeps what is offered, as the server would be sent it.
func (s *Store) WriteExternalAccess(_ context.Context, a mail.ExternalAccess) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.PopOffered && !s.popOff {
		s.otherClients.Pop, s.otherClients.PopSince, s.otherClients.PopDelete, s.otherClients.PopSpam = a.Pop, a.PopSince, mail.ReadPopDelete(a.PopDelete), a.PopSpam
	}
	if a.ImapOffered {
		s.otherClients.Imap = a.Imap
	}
	return nil
}

// OfferPop says whether the class of service offers POP.
func (s *Store) OfferPop(offered bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.popOff = !offered
}
