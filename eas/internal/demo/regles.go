package demo

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func rulesDemo() []mail.Rule {
	return []mail.Rule{
		{Name: "Factures", Active: true, Conditions: []mail.Condition{{Field: mail.FieldFrom, Comparison: mail.CompContains, Value: "compta@exemple.fr"}},
			Folder: "/Projets", Tag: "Finance"},
		{Name: "Lettres d’information", Active: false, All: true, Conditions: []mail.Condition{
			{Field: mail.FieldHeader, Header: "List-Id", Comparison: mail.CompContains, Value: "exemple.fr"},
			{Field: mail.FieldSubject, Comparison: mail.CompContains, Except: true, Value: "urgent"}}, Read: true},
		{Name: "Tri d’été (avancée)", Active: true, Advanced: true},
	}
}

func (s *Store) rules(set mail.FilterSet) *[]mail.Rule {
	if set == mail.Outgoing {
		return &s.outgoingRules
	}
	return &s.Rules_
}

func rankRule(l []mail.Rule, name string) int {
	return slices.IndexFunc(l, func(r mail.Rule) bool { return r.Name == name })
}

// CreateRule keeps the rule in memory.
func (s *Store) CreateRule(_ context.Context, name, sender, tag string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Rules_ = append(s.Rules_, mail.Rule{Name: name, Active: true, Tag: tag,
		Conditions: []mail.Condition{{Field: mail.FieldFrom, Comparison: mail.CompContains, Value: sender}}})
	return nil
}

// Rules lists the rules.
func (s *Store) Rules(_ context.Context, set mail.FilterSet) ([]mail.Rule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(*s.rules(set)), nil
}

// SaveRule creates a rule or replaces the one that was called old.
func (s *Store) SaveRule(_ context.Context, set mail.FilterSet, old string, r mail.Rule) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.rules(set)
	for _, e := range *l {
		if strings.EqualFold(e.Name, r.Name) && e.Name != old {
			return mail.ErrExistsAlready
		}
	}
	if i := rankRule(*l, old); old != "" && i >= 0 {
		(*l)[i] = r
		return nil
	}
	if old != "" {
		return mail.ErrNotFound
	}
	*l = append(*l, r)
	return nil
}

// ActivateRule turns a rule on or off.
func (s *Store) ActivateRule(_ context.Context, set mail.FilterSet, name string, active bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := *s.rules(set)
	i := rankRule(l, name)
	if i < 0 {
		return mail.ErrNotFound
	}
	l[i].Active = active
	return nil
}

// MoveRule changes its rank.
func (s *Store) MoveRule(_ context.Context, set mail.FilterSet, name string, direction int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := *s.rules(set)
	i := rankRule(l, name)
	if i < 0 {
		return mail.ErrNotFound
	}
	if j := i + direction; j >= 0 && j < len(l) {
		l[i], l[j] = l[j], l[i]
	}
	return nil
}

// DeleteRule removes a rule.
func (s *Store) DeleteRule(_ context.Context, set mail.FilterSet, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.rules(set)
	*l = slices.DeleteFunc(*l, func(r mail.Rule) bool { return r.Name == name })
	return nil
}

// ApplyRule does nothing on the demo account: it only says how many messages it would have seen.
func (s *Store) ApplyRule(context.Context, mail.FilterSet, string, string) (int, error) {
	return 3, nil
}

// TrustedSenders reads the trusted list.
func (s *Store) TrustedSenders(context.Context) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.trustedSenders), nil
}

// AddTrustedSender adds an address.
func (s *Store) AddTrustedSender(_ context.Context, address string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.ContainsFunc(s.trustedSenders, func(e string) bool { return strings.EqualFold(e, address) }) {
		s.trustedSenders = append(s.trustedSenders, address)
	}
	return nil
}

// RemoveTrustedSender removes one.
func (s *Store) RemoveTrustedSender(_ context.Context, address string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.trustedSenders = slices.DeleteFunc(s.trustedSenders, func(e string) bool { return strings.EqualFold(e, address) })
	return nil
}

// AddMessageHTML puts an HTML message with a remote image in the inbox. It is
// used for tests: returns the conversation, the message and the sender.
func (s *Store) AddMessageHTML(html string) (string, string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, email := s.newID(), "lettre@exemple.fr"
	m := mail.Message{ID: id, FolderID: "2", Subject: "Lettre", From: "Lettre", Email: email, Initials: "L", Date: time.Now(), HTML: html, Charge: true}
	s.convs = append(s.convs, mail.Thread{Conversation: mail.Conversation{ID: id, FolderID: "2", From: m.From, Email: email, Initials: "L", Subject: m.Subject, Date: m.Date, Count: 1}, Messages: []mail.Message{m}})
	return id, id, email
}
