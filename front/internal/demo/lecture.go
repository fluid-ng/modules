// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import "context"

// MarkReadDelay gives when an opened conversation becomes read: at once by default.
func (s *Store) MarkReadDelay(context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.markRead, nil
}

// WriteMarkReadDelay keeps it.
func (s *Store) WriteMarkReadDelay(_ context.Context, seconds int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.markRead = seconds
	return nil
}
