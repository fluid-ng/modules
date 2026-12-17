// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// listDemo is a distribution list of the demo's server, with its members.
type listDemo struct {
	mail.DistributionList
	members []string
	owner   bool // the account owns it
}

// listsDistributionDemo are three lists: one the account runs, one it belongs to and may leave,
// one closed to changes, whose members only its owners see.
func listsDistributionDemo() []listDemo {
	return []listDemo{
		{DistributionList: mail.DistributionList{Address: "remplacements@exemple.fr", Name: "Remplacements", Description: "Les remplaçants du service.",
			Subscribe: mail.PolicyApproval, Unsubscribe: mail.PolicyAccept}, owner: true,
			members: []string{meDemo.Email, "claire.martin@exemple.fr", "julien.roux@exemple.fr", "nadia.ferreira@exemple.fr"}},
		{DistributionList: mail.DistributionList{Address: "afterwork@exemple.fr", Name: "Afterwork", Description: "Pour les sorties du jeudi.",
			Subscribe: mail.PolicyAccept, Unsubscribe: mail.PolicyAccept},
			members: []string{meDemo.Email, "julien.roux@exemple.fr", "sarah.benali@exemple.fr"}},
		{DistributionList: mail.DistributionList{Address: "direction@exemple.fr", Name: "Direction", Subscribe: mail.PolicyReject, Unsubscribe: mail.PolicyReject, HiddenInGal: true},
			members: []string{meDemo.Email, "marc.lefevre@exemple.fr"}},
	}
}

func (l listDemo) seen() mail.DistributionList {
	d := l.DistributionList
	d.Owner = l.owner
	d.Member = slices.ContainsFunc(l.members, func(m string) bool { return strings.EqualFold(m, meDemo.Email) })
	return d
}

func (s *Store) listIndex(address string) int {
	return slices.IndexFunc(s.lists, func(l listDemo) bool { return strings.EqualFold(l.Address, address) })
}

// DistributionLists are those the account owns or belongs to.
func (s *Store) DistributionLists(context.Context) ([]mail.DistributionList, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []mail.DistributionList
	for _, l := range s.lists {
		if d := l.seen(); d.Owner || d.Member {
			out = append(out, d)
		}
	}
	return out, nil
}

// DistributionList reads one.
func (s *Store) DistributionList(_ context.Context, address string) (*mail.DistributionList, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.listIndex(address)
	if i < 0 {
		return nil, mail.ErrNotFound
	}
	d := s.lists[i].seen()
	return &d, nil
}

// ListMembers gives a page; a list hidden from the directory shows them to its owners only.
func (s *Store) ListMembers(_ context.Context, address string, offset, limit int) ([]string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.listIndex(address)
	if i < 0 {
		return nil, false, mail.ErrNotFound
	}
	l := s.lists[i]
	if l.HiddenInGal && !l.owner {
		return nil, false, mail.ErrRefused
	}
	m := l.members[min(offset, len(l.members)):min(offset+limit, len(l.members))]
	return slices.Clone(m), offset+limit < len(l.members), nil
}

// Subscribe applies the list's policy, as the server does.
func (s *Store) Subscribe(_ context.Context, address string, join bool) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.listIndex(address)
	if i < 0 {
		return "", mail.ErrNotFound
	}
	l := &s.lists[i]
	policy := l.Unsubscribe
	if join {
		policy = l.Subscribe
	}
	switch policy {
	case mail.PolicyReject:
		return "", mail.ErrRefused
	case mail.PolicyApproval:
		return mail.AwaitingApproval, nil
	}
	l.members = slices.DeleteFunc(l.members, func(m string) bool { return strings.EqualFold(m, meDemo.Email) })
	if join {
		l.members = append(l.members, meDemo.Email)
		return mail.Subscribed, nil
	}
	return mail.Unsubscribed, nil
}

// ChangeMembers is for the owners.
func (s *Store) ChangeMembers(_ context.Context, address string, add, remove []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.listIndex(address)
	if i < 0 {
		return mail.ErrNotFound
	}
	l := &s.lists[i]
	if !l.owner {
		return mail.ErrRefused
	}
	for _, a := range add {
		if !slices.ContainsFunc(l.members, func(m string) bool { return strings.EqualFold(m, a) }) {
			l.members = append(l.members, a)
		}
	}
	l.members = slices.DeleteFunc(l.members, func(m string) bool {
		return slices.ContainsFunc(remove, func(r string) bool { return strings.EqualFold(m, r) })
	})
	return nil
}
