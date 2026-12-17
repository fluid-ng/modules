// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Delegates gives those the demo let send for it.
func (s *Store) Delegates(context.Context) ([]mail.Delegate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.delegates), nil
}

// GrantSend adds the rights. As a server, the demo knows only its own domain's addresses.
func (s *Store) GrantSend(_ context.Context, d mail.Delegate) error {
	if !strings.HasSuffix(strings.ToLower(d.Address), "@exemple.fr") {
		return mail.ErrNoSuchAccount
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.delegates, func(x mail.Delegate) bool { return strings.EqualFold(x.Address, d.Address) })
	if i < 0 {
		s.delegates = append(s.delegates, mail.Delegate{Address: strings.ToLower(d.Address)})
		i = len(s.delegates) - 1
	}
	s.delegates[i].As = s.delegates[i].As || d.As
	s.delegates[i].OnBehalf = s.delegates[i].OnBehalf || d.OnBehalf
	return nil
}

// RevokeSend takes them back; one left without any leaves the list.
func (s *Store) RevokeSend(_ context.Context, d mail.Delegate) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.delegates {
		if strings.EqualFold(s.delegates[i].Address, d.Address) {
			s.delegates[i].As = s.delegates[i].As && !d.As
			s.delegates[i].OnBehalf = s.delegates[i].OnBehalf && !d.OnBehalf
		}
	}
	s.delegates = slices.DeleteFunc(s.delegates, func(x mail.Delegate) bool { return !x.As && !x.OnBehalf })
	return nil
}
