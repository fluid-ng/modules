// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// SavedSearches lists the searches kept under a name, by name.
func (s *Store) SavedSearches(context.Context) ([]mail.SavedSearch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return mail.TreeSearches(slices.Clone(s.searches)), nil
}

// ModifySearch gives a saved search a new query.
func (s *Store) ModifySearch(_ context.Context, x mail.SavedSearch, query string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.searches, func(r mail.SavedSearch) bool { return r.ID == x.ID })
	if i < 0 {
		return mail.ErrNotFound
	}
	s.searches[i].Query = query
	return nil
}

// moveSearch files a saved search under another, or at the top, as FolderAction does: never under
// itself or what it holds, nor next to a search of its name. It says whether id named one.
func (s *Store) moveSearch(id, parent string) (bool, error) {
	i := slices.IndexFunc(s.searches, func(r mail.SavedSearch) bool { return r.ID == id })
	if i < 0 {
		return false, nil
	}
	if parent != "" && !slices.ContainsFunc(s.searches, func(r mail.SavedSearch) bool { return r.ID == parent }) {
		return true, mail.ErrNotFound
	}
	if s.searches[i].Within(s.searches, parent) && parent != "" {
		return true, mail.ErrRefused
	}
	if slices.ContainsFunc(s.searches, func(r mail.SavedSearch) bool {
		return r.ID != id && r.Parent == parent && strings.EqualFold(r.Name, s.searches[i].Name)
	}) {
		return true, mail.ErrExistsAlready
	}
	s.searches[i].Parent = parent
	return true, nil
}

// SaveSearch keeps a search under a name. As in Zimbra, the name is that of an item at the root:
// a folder or a search that bears it already refuses it.
func (s *Store) SaveSearch(_ context.Context, name, query string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.searchNamed(name, "") || s.nameTaken(name, "", "") {
		return "", mail.ErrExistsAlready
	}
	id := s.newID()
	s.searches = append(s.searches, mail.SavedSearch{ID: id, Name: name, Query: query})
	return id, nil
}

func (s *Store) searchNamed(name, except string) bool {
	return slices.ContainsFunc(s.searches, func(r mail.SavedSearch) bool { return r.ID != except && strings.EqualFold(r.Name, name) })
}

// actSearch renames or removes a saved search, as FolderAction does. It says whether id named one.
func (s *Store) actSearch(id, name string, op mail.OpFolder) (bool, error) {
	i := slices.IndexFunc(s.searches, func(r mail.SavedSearch) bool { return r.ID == id })
	if i < 0 {
		return false, nil
	}
	switch {
	case name != "":
		if s.searchNamed(name, id) || s.nameTaken(name, "", "") {
			return true, mail.ErrExistsAlready
		}
		s.searches[i].Name = name
	case op == mail.FolderTrash || op == mail.FolderDestroy:
		s.searches = slices.Delete(s.searches, i, i+1)
	default:
		return true, mail.ErrNotFound
	}
	return true, nil
}
