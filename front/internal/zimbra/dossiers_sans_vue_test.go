// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// getFolders gives the GetFolder requests sent, in order.
func getFolders(f *falseZimbra) []query {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []query
	for _, q := range f.queries {
		if q.Name == "GetFolder" {
			out = append(out, q)
		}
	}
	return out
}

// A mail folder without a view (zmmailbox cf without -V) is mail, as in Classic; calendars, an
// address book and a calendar named Archives are not. Without a mounted mail share, one GetFolder,
// of every view, following nothing.
func TestFoldersWithoutView(t *testing.T) {
	tree := map[string]any{"folder": []any{map[string]any{"id": "1", "name": "USER_ROOT", "folder": []any{
		map[string]any{"id": "2", "name": "Inbox", "view": "message", "folder": []any{map[string]any{"id": "261", "name": "Sans vue"}}},
		map[string]any{"id": "7", "name": "Contacts", "view": "contact"},
		map[string]any{"id": "10", "name": "Calendar", "view": "appointment"},
		map[string]any{"id": "257", "name": "Projets", "folder": []any{map[string]any{"id": "258", "name": "2026", "view": "message"}}},
		map[string]any{"id": "270", "name": "Archives", "view": "appointment"},
		map[string]any{"id": "271", "name": "Équipe", "view": "appointment", "folder": []any{map[string]any{"id": "272", "name": "Sous-agenda", "view": "appointment"}}},
	}, "link": []any{map[string]any{"id": "280", "name": "Agenda de B", "owner": "b@exemple.test", "view": "appointment"}}}}}
	s, f := mount(t, map[string]func(map[string]any) any{"GetFolder": fixed(tree), "GetTag": fixed(map[string]any{})})
	l, err := s.Folders(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range l {
		got = append(got, d.ID+":"+d.Name+":"+d.Path)
	}
	for _, want := range []string{"261:Boîte de réception / Sans vue:/Inbox/Sans vue", "257:Projets:/Projets", "258:2026:/Projets/2026", "archive:Archives:"} {
		if !slices.Contains(got, want) {
			t.Errorf("manque %s dans %v", want, got)
		}
	}
	for _, d := range l {
		if slices.Contains([]string{"7", "10", "270", "271", "272", "280"}, d.ID) {
			t.Errorf("hors du courrier : %+v", d)
		}
	}
	if q := getFolders(f); len(q) != 1 || q[0].Body["view"] != nil || q[0].Body["tr"] != nil {
		t.Errorf("requêtes : %+v", q)
	}
}

// With a mounted mail share, at the root or filed lower, a second GetFolder follows the shares of the
// mail, as before.
func TestFoldersMailShareFollowed(t *testing.T) {
	link := map[string]any{"id": "300", "name": "Boîte d'Anne", "owner": "anne@exemple.test", "view": "message"}
	for _, local := range []map[string]any{
		{"folder": []any{map[string]any{"id": "1", "name": "USER_ROOT", "folder": []any{map[string]any{"id": "2", "name": "Inbox", "view": "message"}},
			"link": []any{link}}}},
		{"folder": []any{map[string]any{"id": "1", "name": "USER_ROOT", "folder": []any{map[string]any{"id": "2", "name": "Inbox", "view": "message",
			"folder": []any{map[string]any{"id": "261", "name": "Partagés", "view": "message", "link": []any{link}}}}}}}},
	} {
		followShare(t, local)
	}
}

func followShare(t *testing.T, local map[string]any) {
	t.Helper()
	followed := map[string]any{"folder": []any{map[string]any{"id": "1", "name": "USER_ROOT",
		"folder": []any{map[string]any{"id": "2", "name": "Inbox", "view": "message"}},
		"link": []any{map[string]any{"id": "300", "name": "Boîte d'Anne", "owner": "anne@exemple.test", "view": "message", "u": 4,
			"folder": []any{map[string]any{"id": "z1:258", "name": "Projets"}}}}}}}
	s, f := mount(t, map[string]func(map[string]any) any{"GetFolder": func(q map[string]any) any {
		if q["tr"] != nil {
			return followed
		}
		return local
	}, "GetTag": fixed(map[string]any{})})
	l, err := s.Folders(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(l, func(d mail.Folder) bool { return d.ID == "z1:258" })
	j := slices.IndexFunc(l, func(d mail.Folder) bool { return d.ID == "300" })
	if i < 0 || j < 0 || l[j].Unread != 4 {
		t.Errorf("partage suivi : %+v", l)
	}
	if q := getFolders(f); len(q) != 2 || q[0].Body["tr"] != nil || q[1].Body["view"] != "message" || q[1].Body["tr"] != float64(1) {
		t.Errorf("requêtes : %+v", q)
	}
}
