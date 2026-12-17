// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"slices"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Redirection is a message sent again as it is.
type Redirection struct {
	Msg string
	To  []mail.Address
}

// findMessage looks a message up; the lock is held.
func (s *Store) findMessage(id string) (mail.Message, bool) {
	for i := range s.convs {
		if j := slices.IndexFunc(s.convs[i].Messages, func(m mail.Message) bool { return m.ID == id }); j >= 0 {
			return s.convs[i].Messages[j], true
		}
	}
	return mail.Message{}, false
}

// Redirect notes the message sent again; nothing leaves the demo.
func (s *Store) Redirect(_ context.Context, msgID string, to []mail.Address) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.findMessage(msgID); !ok {
		return mail.ErrNotFound
	}
	s.redirected = append(s.redirected, Redirection{msgID, slices.Clone(to)})
	return nil
}

// Redirected gives the messages sent again.
func (s *Store) Redirected() []Redirection {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.redirected)
}
