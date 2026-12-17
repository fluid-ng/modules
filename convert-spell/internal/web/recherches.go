// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Saved searches: a search kept under a name, in the column, as Classic's search folders. The page
// of results saves it, and, when it is one, renames it, changes its query, files it under another
// search or removes it.

var nameSearchTaken = i18n.Mark("A search or a folder already has this name.")

func nameSearch(l *i18n.Lang, rawSource string) (name, pattern string) {
	name = strings.TrimSpace(rawSource)
	return name, nameInvalid(l, name, l.T("Give the search a name."), "/:\"", l.T("A search name cannot contain slashes, colons or quotation marks."))
}

// goToPage sends to a page: htmx follows HX-Redirect, a form without script a 303.
func (s *Server) goToPage(w http.ResponseWriter, r *http.Request, target string) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", target)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (s *Server) searchPage(q, id string) string {
	return s.prefix + "/recherche?q=" + url.QueryEscape(q) + "&s=" + url.QueryEscape(id)
}

// saveSearch keeps the search shown under a name, then shows it as kept.
func (s *Server) saveSearch(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	q := strings.TrimSpace(r.PostFormValue("q"))
	if s.queryTooLong(w, r, q) {
		return
	}
	name, pattern := nameSearch(lang(r), r.PostFormValue("nom"))
	if q == "" {
		s.refuse(w, r, lang(r).T("Nothing to save: the search is empty."))
		return
	}
	if pattern != "" {
		s.refuse(w, r, pattern)
		return
	}
	id, err := s.store.SaveSearch(r.Context(), name, q)
	if errors.Is(err, mail.ErrExistsAlready) || errors.Is(err, mail.ErrNameRefused) {
		s.refuse(w, r, lang(r).T(nameSearchTaken))
		return
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.goToPage(w, r, s.searchPage(q, id))
}

// renameSearch gives a saved search another name.
func (s *Server) renameSearch(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	id := r.PathValue("id")
	if s.queryTooLong(w, r, r.PostFormValue("q")) {
		return
	}
	name, pattern := nameSearch(lang(r), r.PostFormValue("nom"))
	if pattern != "" {
		s.refuse(w, r, pattern)
		return
	}
	if !s.isSavedSearch(w, r, id) {
		return
	}
	err := s.store.RenameFolder(r.Context(), id, name)
	if errors.Is(err, mail.ErrExistsAlready) || errors.Is(err, mail.ErrNameRefused) {
		s.refuse(w, r, lang(r).T(nameSearchTaken))
		return
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.goToPage(w, r, s.searchPage(r.PostFormValue("q"), id))
}

// deleteSearch removes a saved search: it goes to the trash, as Classic does, and the messages it
// found stay where they are.
func (s *Server) deleteSearch(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	id := r.PathValue("id")
	if !s.isSavedSearch(w, r, id) {
		return
	}
	if err := s.store.ActFolder(r.Context(), id, mail.FolderTrash); err != nil {
		s.failure(w, r, err)
		return
	}
	s.goToPage(w, r, s.prefix+"/")
}

// savedSearch gives the saved search id, as the account keeps it, with the others; ok false, the
// answer is written.
func (s *Server) savedSearch(w http.ResponseWriter, r *http.Request, id string) (mail.SavedSearch, []mail.SavedSearch, bool) {
	searches, err := s.store.SavedSearches(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return mail.SavedSearch{}, nil, false
	}
	i := slices.IndexFunc(searches, func(x mail.SavedSearch) bool { return x.ID == id })
	if i < 0 {
		s.failure(w, r, mail.ErrNotFound)
		return mail.SavedSearch{}, nil, false
	}
	return searches[i], searches, true
}

// modifySearch gives a saved search another query, as the « Requête » of Classic's properties of a
// search: its name, its place, its types and its order stay.
func (s *Server) modifySearch(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	q := strings.TrimSpace(r.PostFormValue("requete"))
	if s.queryTooLong(w, r, q) {
		return
	}
	if q == "" {
		s.refuse(w, r, lang(r).T("Give the search a query."))
		return
	}
	saved, _, ok := s.savedSearch(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if err := s.store.ModifySearch(r.Context(), saved, q); err != nil {
		s.failure(w, r, err)
		return
	}
	s.goToPage(w, r, s.searchPage(q, saved.ID))
}

// targetTop is the « vers » of a search moved to the top of the searches.
const targetTop = "racine"

// MoveTargets are where the open saved search can go, as Classic's move of a search offers the tree
// of searches: the top, or another search, never itself, what it holds, nor where it is already.
func (v View) MoveTargets() []mail.SavedSearch {
	if v.Saved == nil {
		return nil
	}
	var out []mail.SavedSearch
	for _, x := range v.Searches {
		if !v.Saved.Within(v.Searches, x.ID) && x.ID != v.Saved.Parent {
			out = append(out, x)
		}
	}
	return out
}

// moveSearch files a saved search under another, or at the top of the searches.
func (s *Server) moveSearch(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	saved, searches, ok := s.savedSearch(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	parent := r.PostFormValue("vers")
	if parent == targetTop {
		parent = ""
	}
	// What the form offers, the handler accepts: the server still has the last word.
	if parent == saved.Parent || (parent != "" && (!slices.ContainsFunc(searches, func(x mail.SavedSearch) bool { return x.ID == parent }) || saved.Within(searches, parent))) {
		s.refuse(w, r, lang(r).T("This search cannot go there."))
		return
	}
	err := s.store.MoveFolder(r.Context(), saved.ID, parent)
	if errors.Is(err, mail.ErrExistsAlready) {
		s.refuse(w, r, lang(r).T("A search of this name is already there."))
		return
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.goToPage(w, r, s.searchPage(saved.Query, saved.ID))
}

// isSavedSearch: these routes act on a search, never on a folder whose identifier would be given.
func (s *Server) isSavedSearch(w http.ResponseWriter, r *http.Request, id string) bool {
	searches, err := s.store.SavedSearches(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return false
	}
	if !slices.ContainsFunc(searches, func(x mail.SavedSearch) bool { return x.ID == id }) {
		s.failure(w, r, mail.ErrNotFound)
		return false
	}
	return true
}

// loadSearches gives the column its saved searches. Without them the page still opens.
func (s *Server) loadSearches(ctx context.Context, v *View) {
	searches, err := s.store.SavedSearches(ctx)
	if err != nil {
		s.log.Warn("saved searches", "err", err)
		return
	}
	v.Searches = searches
}
