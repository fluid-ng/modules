// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func (s *Store) SearchPrefs(context.Context) (mail.SearchPrefs, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.searchPrefs
	p.JunkOffered, p.SharedOffered = !s.spamWithheld, !s.sharingWithheld
	return p, nil
}

// WriteSearchPrefs keeps a preference that is not offered, as the server does when it is not sent.
func (s *Store) WriteSearchPrefs(_ context.Context, p mail.SearchPrefs) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.searchPrefs.Trash = p.Trash
	if p.JunkOffered {
		s.searchPrefs.Junk = p.Junk
	}
	if p.SharedOffered {
		s.searchPrefs.Shared = p.Shared
	}
	return nil
}

// OfferAntispam says whether the demo's class of service has the antispam.
func (s *Store) OfferAntispam(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.spamWithheld = !on
}

// searched tells whether a search of the account looks into a folder, as the server does with the
// account's preferences: the trash and Indésirables when asked for, whatever the class of service;
// a share's folders when asked for and sharing is allowed (the front's hint); the rest always. The
// lock is held.
func (s *Store) searched(folder string) bool {
	switch folder {
	case "3":
		return s.searchPrefs.Trash
	case "4":
		return s.searchPrefs.Junk
	}
	for _, f := range s.folders {
		if f.ID == folder {
			return !f.Share || s.searchPrefs.Shared && !s.sharingWithheld
		}
	}
	return true
}
