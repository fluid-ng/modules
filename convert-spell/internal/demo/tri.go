// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// FolderOrder gives the order kept for a folder; the usual one when none is.
func (s *Store) FolderOrder(_ context.Context, folderID string) (mail.Order, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if o, ok := s.orders[folderID]; ok {
		return o, nil
	}
	return mail.OrderUsual, nil
}

// WriteFolderOrder keeps a folder's order, for the account's folders only, as Zimbra's store.
func (s *Store) WriteFolderOrder(_ context.Context, folderID string, o mail.Order) error {
	if !mail.KeepsOrder(folderID) {
		return mail.ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.orders == nil {
		s.orders = map[string]mail.Order{}
	}
	s.orders[folderID] = o
	return nil
}

// sortRows puts a list in an order as Zimbra's server does: ties by date, in the same direction;
// the unread first, whichever the direction of read. What the demo does not know of a row
// (recipient, size, priority) leaves it by date.
func sortRows(rows []mail.Conversation, o mail.Order) {
	if o.Usual() {
		return
	}
	field, asc := strings.CutSuffix(string(o), "Asc")
	if !asc {
		field = strings.TrimSuffix(field, "Desc")
	}
	on := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	if field == "read" {
		asc = false
	}
	slices.SortStableFunc(rows, func(a, b mail.Conversation) int {
		c := 0
		switch field {
		case "subj":
			c = strings.Compare(mail.Fold(a.Subject), mail.Fold(b.Subject))
		case "name":
			c = strings.Compare(mail.Fold(a.From), mail.Fold(b.From))
		case "attach":
			c = on(a.HasAtt) - on(b.HasAtt)
		case "flag":
			c = on(a.Flagged) - on(b.Flagged)
		case "read":
			c = on(a.Unread) - on(b.Unread)
		}
		if c == 0 {
			c = a.Date.Compare(b.Date)
		}
		if !asc {
			c = -c
		}
		return c
	})
}
