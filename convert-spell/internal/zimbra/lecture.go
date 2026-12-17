// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// prefMarkRead is Classic's « Marquer les messages comme lus »: 0 at once, n seconds, -1 never
// (ZmSetting.MARK_READ_NOW, MARK_READ_TIME, MARK_READ_NONE).
const prefMarkRead = "zimbraPrefMarkMsgRead"

// MarkReadDelay reads it alone (GetPrefs): it is asked for each unread conversation opened. A
// value the front does not understand is the server's default, at once.
func (s *Store) MarkReadDelay(ctx context.Context) (int, error) {
	p, err := s.readingPrefs(ctx)
	return p.markRead, err
}

func markReadOf(v string) int {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	switch {
	case err != nil:
		return 0
	case n < 0:
		return mail.MarkReadNever
	}
	return min(n, mail.MarkReadMax)
}

// WriteMarkReadDelay writes it, for Classic too.
func (s *Store) WriteMarkReadDelay(ctx context.Context, seconds int) error {
	defer s.reading.forget(mail.Token(ctx))
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": map[string]string{
		prefMarkRead: strconv.Itoa(seconds)}}, nil)
}
