// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"errors"
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// GetFolder by view leaves search folders out: they are read with GetSearchFolder, outside the
// trash, as a tree: a search under another follows it; one under a mail folder sits at the top.
func TestSavedSearches(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetSearchFolder": fixed(map[string]any{"search": []any{
		map[string]any{"id": "520", "name": "Factures", "query": "from:compta", "l": "1", "types": "conversation", "sortBy": "dateDesc"},
		map[string]any{"id": "521", "name": "ancienne", "query": "is:unread", "l": "3"},
		map[string]any{"id": "522", "name": "avec pièces", "query": "has:attachment", "l": "257"},
		map[string]any{"id": "523", "name": "Payées", "query": "from:compta tag:payee", "l": "520", "types": "message"},
	}})})
	got, err := s.SavedSearches(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	want := []mail.SavedSearch{{ID: "522", Name: "avec pièces", Query: "has:attachment", Parent: "257"},
		{ID: "520", Name: "Factures", Query: "from:compta", Types: "conversation", Sort: "dateDesc"},
		{ID: "523", Name: "Payées", Query: "from:compta tag:payee", Parent: "520", Depth: 1, Types: "message"}}
	if !slices.Equal(got, want) {
		t.Errorf("recherches : %+v", got)
	}
	if f.last("GetSearchFolder").Body["_jsns"] != "urn:zimbraMail" {
		t.Error("espace de GetSearchFolder")
	}
}

// A search is kept in Zimbra's syntax, for Classic to read it, at the root, with the types of the
// list; a name already taken is told apart.
func TestSaveSearch(t *testing.T) {
	taken := false
	s, f := mount(t, map[string]func(map[string]any) any{"CreateSearchFolder": func(map[string]any) any {
		if taken {
			return namedFault{"mail.ALREADY_EXISTS", "existe"}
		}
		return map[string]any{"search": []any{map[string]any{"id": "530", "name": "Compta"}}}
	}})
	id, err := s.SaveSearch(ctxSession, "Compta", "de:compta a:pj")
	if err != nil || id != "530" {
		t.Fatalf("%q %v", id, err)
	}
	sent := f.last("CreateSearchFolder").Body["search"].(map[string]any)
	if sent["name"] != "Compta" || sent["query"] != "from:compta has:attachment" || sent["types"] != "conversation" || sent["l"] != "1" || sent["sortBy"] != "dateDesc" {
		t.Errorf("CreateSearchFolderRequest : %v", sent)
	}
	if _, err := s.SaveSearch(mail.WithMessages(ctxSession, true), "Compta 2", "is:unread"); err != nil ||
		f.last("CreateSearchFolder").Body["search"].(map[string]any)["types"] != "message" {
		t.Errorf("par message : %v %v", err, f.last("CreateSearchFolder").Body)
	}
	taken = true
	if _, err := s.SaveSearch(ctxSession, "Compta", "is:unread"); !errors.Is(err, mail.ErrExistsAlready) {
		t.Errorf("nom pris : %v", err)
	}
}

// A new query keeps the search's types and order, which the server would otherwise forget, in
// Zimbra's syntax; none known, none sent.
func TestModifySearch(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"ModifySearchFolder": fixed(map[string]any{})})
	if err := s.ModifySearch(ctxSession, mail.SavedSearch{ID: "520", Types: "conversation", Sort: "dateDesc"}, "de:compta est:nonlu"); err != nil {
		t.Fatal(err)
	}
	sent := f.last("ModifySearchFolder").Body["search"].(map[string]any)
	if sent["id"] != "520" || sent["query"] != "from:compta is:unread" || sent["types"] != "conversation" || sent["sortBy"] != "dateDesc" {
		t.Errorf("ModifySearchFolderRequest : %v", sent)
	}
	if err := s.ModifySearch(ctxSession, mail.SavedSearch{ID: "521"}, "is:flagged"); err != nil {
		t.Fatal(err)
	}
	if sent := f.last("ModifySearchFolder").Body["search"].(map[string]any); len(sent) != 2 || sent["query"] != "is:flagged" {
		t.Errorf("sans types : %v", sent)
	}
}
