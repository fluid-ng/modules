// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"slices"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// RemoveAttachments takes the parts out of the message; the demo keeps its identifiers.
func (s *Store) RemoveAttachments(_ context.Context, msgID string, parts []string) (string, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.convs {
		c := &s.convs[i]
		j := slices.IndexFunc(c.Messages, func(m mail.Message) bool { return m.ID == msgID })
		if j < 0 {
			continue
		}
		m := &c.Messages[j]
		m.Attachments = slices.DeleteFunc(slices.Clone(m.Attachments), func(a mail.Attachment) bool { return slices.Contains(parts, a.Part) })
		c.HasAtt = slices.ContainsFunc(c.Messages, func(m mail.Message) bool { return len(m.Attachments) > 0 })
		return m.ID, c.ID, nil
	}
	return "", "", mail.ErrNotFound
}
