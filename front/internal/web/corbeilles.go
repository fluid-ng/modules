// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Zimbra has one Trash per account: emptying it from a module would take the mail and the other
// modules with it. Each button deletes what belongs to its module, and the rest stays.

const (
	trashBatch  = 200
	trashRounds = 1000 // a bound on the loops, should a server keep answering with the same items
)

// emptyTrash answers a module's button: its items first, then the folders it has in the Trash.
func (s *Server) emptyTrash(items func(context.Context) error, folders func(context.Context) ([]mail.Folder, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !verifyCSRF(r) {
			http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
			return
		}
		ctx := r.Context()
		if items != nil {
			if err := items(ctx); err != nil {
				s.failure(w, r, err)
				return
			}
		}
		list, err := folders(ctx)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		for _, f := range list {
			if !allowed(f, mail.FolderDestroy) {
				continue
			}
			if err := s.store.ActFolder(ctx, f.ID, mail.FolderDestroy); err != nil {
				s.failure(w, r, err)
				return
			}
		}
		s.goTo(w, r, s.back(r))
	}
}

func (s *Server) trashedContacts(ctx context.Context) error {
	for range trashRounds {
		contacts, err := s.store.ListContacts(ctx, mail.AddressBookTrash, "", 0, trashBatch)
		if err != nil || len(contacts) == 0 {
			return err
		}
		ids := make([]string, len(contacts))
		for i, c := range contacts {
			ids[i] = c.ID
		}
		if err := s.store.ActContact(ctx, strings.Join(ids, ","), mail.ContactDestroy, ""); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) trashedTasks(ctx context.Context) error {
	tasks, err := s.store.ListTasks(ctx, mail.ListTrashTasks, mail.TasksAll)
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if err := s.store.DestroyTask(ctx, t.ID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) trashedFiles(ctx context.Context) error {
	for range trashRounds {
		files, _, err := s.store.ListFiles(ctx, mail.FolderTrashFiles, mail.SortName, 0, trashBatch)
		if err != nil || len(files) == 0 {
			return err
		}
		for _, f := range files {
			if err := s.store.DestroyFile(ctx, f.ID); err != nil {
				return err
			}
		}
	}
	return nil
}
