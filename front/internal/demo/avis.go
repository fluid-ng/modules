// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The demo's mail comes from nowhere but itself: a message the account sends to its own address
// arrives in its inbox, unread, and the change stream says so, as Zimbra's notifications would.

func (s *Store) NoticePrefs(context.Context) (mail.NoticePrefs, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.notices, nil
}

func (s *Store) WriteNoticePrefs(_ context.Context, p mail.NoticePrefs) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.notices = p
	return nil
}

func (s *Store) InboxUnread(context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inboxUnread(), nil
}

func (s *Store) inboxUnread() int {
	n := 0
	for _, c := range s.convs {
		if c.Unread && c.FolderID == mail.FolderInbox {
			n++
		}
	}
	return n
}

// deliverToSelf puts in the inbox a copy of a message sent to the account's own address. Called
// with the lock held.
func (s *Store) deliverToSelf(r *mail.Compose, sent mail.Message) {
	mine := false
	for _, list := range [][]mail.Address{r.To, r.Cc, r.Bcc} {
		for _, a := range list {
			mine = mine || strings.EqualFold(a.Email, meDemo.Email)
		}
	}
	if !mine {
		return
	}
	m := sent
	m.ID, m.FolderID, m.Unread, m.FromMe = s.newID(), mail.FolderInbox, true, false
	s.convs = append([]mail.Thread{{Conversation: mail.Conversation{ID: s.newID(), FolderID: mail.FolderInbox, From: m.From, Email: m.Email,
		Initials: m.Initials, Subject: m.Subject, Snippet: m.Snippet, Date: m.Date, Count: 1, Unread: true, Importance: m.Importance}, Messages: []mail.Message{m}}}, s.convs...)
	s.arrivals = append(s.arrivals, mail.Arrival{ID: m.ID, Folder: mail.FolderInbox, From: m.From, Subject: m.Subject})
	if s.arrived != nil {
		close(s.arrived)
		s.arrived = nil
	}
}

// waitForArrival answers when mail comes in, or after 30 s. A stream starts from now: its first
// wait sets its place (Sequence is the number of arrivals seen, plus one).
func (s *Store) waitForArrival(ctx context.Context, state *mail.WaitState) (bool, error) {
	state.Arrived, state.InboxKnown = nil, false
	for {
		s.mu.Lock()
		if state.Sequence == 0 {
			state.Sequence = len(s.arrivals) + 1
		}
		if seen := state.Sequence - 1; seen < len(s.arrivals) {
			state.Arrived = append([]mail.Arrival(nil), s.arrivals[seen:]...)
			state.Sequence = len(s.arrivals) + 1
			state.InboxUnread, state.InboxKnown = s.inboxUnread(), true
			s.mu.Unlock()
			return true, nil
		}
		if s.arrived == nil {
			s.arrived = make(chan struct{})
		}
		wake := s.arrived
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(30 * time.Second):
			return false, nil
		case <-wake:
		}
	}
}

// MailNotice is offered on the demo's server; the account's own address is the demo's.
func (s *Store) MailNotice(context.Context) (mail.MailNotice, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return mail.MailNotice{Offered: !s.mailNoticeOff, Enabled: s.mailNotice.Enabled, Address: s.mailNotice.Address, Own: []string{meDemo.Email}}, nil
}

func (s *Store) WriteMailNotice(_ context.Context, enabled bool, address string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mailNotice.Enabled, s.mailNotice.Address = enabled, address
	return nil
}

// OfferMailNotice says whether the class of service offers the notice by message.
func (s *Store) OfferMailNotice(offered bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mailNoticeOff = !offered
}
