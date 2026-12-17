// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Read receipts: nothing leaves the demo. A receipt « sent » is noted, and the message marked, as
// Zimbra marks it \Notified.

func (s *Store) ReceiptPolicy(context.Context) (mail.ReceiptPolicy, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.receipts, nil
}

func (s *Store) WriteReceiptPolicy(_ context.Context, p mail.ReceiptPolicy) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.receipts.Send, s.receipts.Request = p.Send, p.Request
	return nil
}

// ReceiptsSent lists the messages whose receipt went, for the tests.
func (s *Store) ReceiptsSent() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.receiptsSent...)
}

func (s *Store) SendReceipt(_ context.Context, msg string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.markReceipt(msg); err != nil {
		return err
	}
	s.receiptsSent = append(s.receiptsSent, msg)
	return nil
}

func (s *Store) DeclineReceipt(_ context.Context, msg string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.markReceipt(msg)
}

func (s *Store) markReceipt(msg string) error {
	for i := range s.convs {
		for j := range s.convs[i].Messages {
			if m := &s.convs[i].Messages[j]; m.ID == msg {
				m.ReceiptDone = true
				return nil
			}
		}
	}
	return mail.ErrNotFound
}
