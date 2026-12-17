// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"fmt"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// ClientChoice gives the demo's: none at first.
func (s *Store) ClientChoice(context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.client, nil
}

// WriteClientChoice keeps it.
func (s *Store) WriteClientChoice(_ context.Context, choice string) error {
	if mail.ClientOf(choice) == "" {
		return fmt.Errorf("unknown webmail choice: %q", choice)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.client = choice
	return nil
}
