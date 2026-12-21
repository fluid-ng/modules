// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// FrontPrefs gives the demo's: the default at first.
func (s *Store) FrontPrefs(context.Context) (mail.FrontPrefs, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.front
	p.Folded = slices.Clone(p.Folded)
	return p, nil
}

// WriteQuickReply keeps the quick reply's choice, the rest as it was.
func (s *Store) WriteQuickReply(_ context.Context, off bool, place string) error {
	if !mail.QuickPlaceKnown(place) {
		return fmt.Errorf("unknown place of the quick reply: %q", place)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.front.QuickOff, s.front.QuickPlace = off, place
	return nil
}

// WriteArchiving keeps the archive folder and the main button, the rest as it was.
func (s *Store) WriteArchiving(_ context.Context, folder string, sendArchive bool) error {
	if _, err := strconv.Atoi(folder); folder != "" && err != nil {
		return fmt.Errorf("unknown archive folder: %q", folder)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.front.ArchiveFolder, s.front.SendArchive = folder, sendArchive
	return nil
}

// WriteMiniCalendar keeps whether the small calendar shows in Courrier, the rest as it was.
func (s *Store) WriteMiniCalendar(_ context.Context, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.front.MiniCalendar = on
	return nil
}

// WriteKeys keeps whether the shortcuts of a single key are off, the rest as it was.
func (s *Store) WriteKeys(_ context.Context, off bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.front.NoKeys = off
	return nil
}

// WriteColor keeps the accent color, the rest as it was.
func (s *Store) WriteColor(_ context.Context, color string) error {
	if !mail.ColorKnown(color) {
		return fmt.Errorf("unknown colour: %q", color)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.front.Color = color
	return nil
}

// archiveTarget is where « Archiver » files: the folder the account chose, while it is a personal
// mail folder outside the trash, else Archives. The lock is held.
func (s *Store) archiveTarget(ctx context.Context) string {
	id := mail.ArchiveFolderChosen(ctx)
	for _, d := range s.folders {
		if _, err := strconv.Atoi(id); err == nil && d.ID == id && d.View == "" && !d.Share && !d.Trash && !d.IsTag {
			return id
		}
	}
	return "archive"
}

// WriteFolded keeps the folders folded, the rest as it was.
func (s *Store) WriteFolded(_ context.Context, ids []string) error {
	for _, id := range ids {
		if !mail.FolderIDKnown(id) {
			return fmt.Errorf("unknown folder: %q", id)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.front.Folded = slices.Clone(ids)
	return nil
}
