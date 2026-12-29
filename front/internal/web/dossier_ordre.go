// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"errors"
	"net/http"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// reorderFolder moves a personal folder one place up or down among the folders of its parent, in a source that keeps an order of its
// own (mail.FolderReorderer). The answer says the place it is at now, for the page to announce.
func (s *Server) reorderFolder(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	if s.reorder == nil {
		s.failure(w, r, mail.ErrNotOffered)
		return
	}
	var delta int
	switch r.PostFormValue("sens") {
	case "haut":
		delta = -1
	case "bas":
		delta = 1
	default:
		http.Error(w, lang(r).T("Unknown direction."), http.StatusBadRequest)
		return
	}
	f, ok := s.folderRequest(w, r)
	if !ok {
		return
	}
	if !movable(f) {
		s.refuse(w, r, lang(r).T("This folder cannot be moved."))
		return
	}
	p, err := s.reorder.ReorderFolder(r.Context(), f.ID, delta)
	switch {
	case err == nil:
	case errors.Is(err, mail.ErrRefused):
		s.refuse(w, r, lang(r).T("This folder cannot go that way."))
		return
	default:
		s.failure(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(lang(r).Tf("“%s” is now number %d of %d.", p.Name, p.Position, p.Total)))
}
