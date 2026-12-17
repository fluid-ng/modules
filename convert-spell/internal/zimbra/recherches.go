// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"errors"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Saved searches are Zimbra's search folders. GetFolder by view leaves them out (they have no view
// of their own): GetSearchFolder lists them all, flat, with their parent.

type searchZ struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Query string `json:"query"`
	L     string `json:"l"`
	Types string `json:"types"`
	Sort  string `json:"sortBy"`
}

// SavedSearches lists the searches kept under a name, outside the trash, as a tree: each after the
// search that holds it, by name at each level.
func (s *Store) SavedSearches(ctx context.Context) ([]mail.SavedSearch, error) {
	var rep struct {
		Search []searchZ `json:"search"`
	}
	if err := s.call(ctx, "GetSearchFolder", map[string]any{"_jsns": nsMail}, &rep); err != nil {
		return nil, err
	}
	var out []mail.SavedSearch
	for _, z := range rep.Search {
		if parent := folderLocal(z.L); parent != idTrash {
			if parent == idRoot {
				parent = ""
			}
			out = append(out, mail.SavedSearch{ID: z.ID, Name: z.Name, Query: z.Query, Parent: parent, Types: z.Types, Sort: z.Sort})
		}
	}
	return mail.TreeSearches(out), nil
}

// ModifySearch gives a saved search a new query, in Zimbra's syntax for Classic to read it too. The
// server writes the types and the order given, and forgets them when they are missing: they go
// back as they were.
func (s *Store) ModifySearch(ctx context.Context, x mail.SavedSearch, query string) error {
	search := map[string]any{"id": x.ID, "query": translate(query)}
	if x.Types != "" {
		search["types"] = x.Types
	}
	if x.Sort != "" {
		search["sortBy"] = x.Sort
	}
	return errorFolder(s.call(ctx, "ModifySearchFolder", map[string]any{"_jsns": nsMail, "search": search}, nil))
}

// SaveSearch keeps a search under a name, at the root, as Classic does. The query is kept in
// Zimbra's syntax, for Classic to read it too; the types follow how the list groups mail.
func (s *Store) SaveSearch(ctx context.Context, name, query string) (string, error) {
	types := "conversation"
	if mail.ByMessage(ctx) {
		types = "message"
	}
	var rep struct {
		Search []searchZ `json:"search"`
	}
	err := s.call(ctx, "CreateSearchFolder", map[string]any{"_jsns": nsMail, "search": map[string]any{
		"name": name, "query": translate(query), "types": types, "sortBy": "dateDesc", "l": idRoot}}, &rep)
	if err != nil {
		return "", errorFolder(err)
	}
	if len(rep.Search) == 0 {
		return "", errors.New("zimbra: CreateSearchFolderResponse without a search")
	}
	return rep.Search[0].ID, nil
}
