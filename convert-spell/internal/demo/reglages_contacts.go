// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func (s *Store) ContactPrefs(context.Context) (mail.ContactPrefs, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.contactPrefs
	p.GalOffered, p.SharedOffered = !s.galWithheld, !s.sharingWithheld
	return p, nil
}

// WriteContactPrefs keeps a completion preference that is not offered, as the server does when it
// is not sent.
func (s *Store) WriteContactPrefs(_ context.Context, p mail.ContactPrefs) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.contactPrefs.AutoAdd = p.AutoAdd
	if p.GalOffered {
		s.contactPrefs.Gal = p.Gal
	}
	if p.SharedOffered {
		s.contactPrefs.Shared = p.Shared
	}
	return nil
}

// OfferCompletion says what the demo's class of service gives: the directory's completion,
// sharing.
func (s *Store) OfferCompletion(gal, sharing bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.galWithheld, s.sharingWithheld = !gal, !sharing
}
