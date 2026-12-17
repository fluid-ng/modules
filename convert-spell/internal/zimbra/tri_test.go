// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

const classicSortOrder = "BDLV:,CAL:,CLV:,CLV-main:dateDesc,2:subjAsc,abcd-ef01:465:sizeDesc,5:nameDesc,6,TV-main:dateDesc"

// The order of a folder is its pair in zimbraPrefSortOrder, read as Classic reads it; a view's
// key, or a shared folder's (which Classic cannot read back), is not a folder's.
func TestFolderOrderRead(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetPrefs": fixed(map[string]any{"_attrs": map[string]any{prefSortOrder: classicSortOrder}}),
	})
	for id, want := range map[string]mail.Order{"2": "subjAsc", "5": "nameDesc", "6": mail.OrderUsual, "465": mail.OrderUsual} {
		if o, err := s.FolderOrder(ctxSession, id); err != nil || o != want {
			t.Errorf("%s : %s %v", id, o, err)
		}
	}
	asked := f.last("GetPrefs").Body["pref"].([]any)
	if len(asked) != 1 || asked[0].(map[string]any)["name"] != prefSortOrder {
		t.Errorf("préférences demandées : %v", asked)
	}
	// Neither a label nor the followed reach the server.
	before := len(f.names())
	for _, id := range []string{"flag", "t-3", "abcd-ef01:465"} {
		if o, err := s.FolderOrder(ctxSession, id); err != nil || o != mail.OrderUsual {
			t.Errorf("%s : %s %v", id, o, err)
		}
	}
	if len(f.names()) != before {
		t.Error("une liste sans ordre gardé interroge le serveur")
	}
}

// A task list's order is read as Classic keeps it (ZmTaskListView._sortColumn).
func TestTaskListOrderRead(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{
		"GetPrefs": fixed(map[string]any{"_attrs": map[string]any{prefSortOrder: "15:taskPercCompletedDesc,259:priorityAsc,TKL-main:subjAsc"}}),
	})
	for id, want := range map[string]mail.Order{"15": "taskPercCompletedDesc", "259": "priorityAsc", "260": mail.OrderUsual} {
		if o, err := s.FolderOrder(ctxSession, id); err != nil || o != want {
			t.Errorf("%s : %s %v", id, o, err)
		}
	}
}

// Writing replaces the folder's pair, or adds it; the other pairs stay as they were, keys sorted
// as Classic writes them.
func TestFolderOrderWrite(t *testing.T) {
	for _, c := range []struct{ before, folder, want string }{
		{classicSortOrder, "2", "2:dateAsc,5:nameDesc,6,BDLV:,CAL:,CLV:,CLV-main:dateDesc,TV-main:dateDesc,abcd-ef01:465:sizeDesc"},
		{classicSortOrder, "257", "2:subjAsc,257:dateAsc,5:nameDesc,6,BDLV:,CAL:,CLV:,CLV-main:dateDesc,TV-main:dateDesc,abcd-ef01:465:sizeDesc"},
		{"", "2", "2:dateAsc"},
	} {
		s, f := mount(t, map[string]func(map[string]any) any{
			"GetPrefs":    fixed(map[string]any{"_attrs": map[string]any{prefSortOrder: c.before}}),
			"ModifyPrefs": fixed(map[string]any{}),
		})
		if err := s.WriteFolderOrder(ctxSession, c.folder, "dateAsc"); err != nil {
			t.Fatal(err)
		}
		if got := f.last("ModifyPrefs").Body["_attrs"].(map[string]any)[prefSortOrder]; got != c.want {
			t.Errorf("%s :\n%v\n%s", c.folder, got, c.want)
		}
	}
	s, f := mount(t, map[string]func(map[string]any) any{})
	if err := s.WriteFolderOrder(ctxSession, "flag", "dateAsc"); err == nil || len(f.names()) != 0 {
		t.Errorf("ordre écrit pour les suivis : %v", err)
	}
}

// The search sorts in the order of the context; one the server refuses gives the usual order,
// rather than no list.
func TestListSorted(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetTag": fixed(tags), "Search": fixed(results), "GetFolder": fixed(root)})
	if _, err := s.List(mail.WithOrder(ctxSession, "subjAsc"), "2", mail.WithoutFilter, 0, 50); err != nil {
		t.Fatal(err)
	}
	if got := f.last("Search").Body["sortBy"]; got != "subjAsc" {
		t.Errorf("sortBy : %v", got)
	}
	if _, err := s.List(ctxSession, "2", mail.WithoutFilter, 0, 50); err != nil || f.last("Search").Body["sortBy"] != "dateDesc" {
		t.Errorf("sans ordre : %v %v", f.last("Search").Body["sortBy"], err)
	}

	var sorts []any
	s, _ = mount(t, map[string]func(map[string]any) any{"GetTag": fixed(tags), "GetFolder": fixed(root),
		"Search": func(body map[string]any) any {
			sorts = append(sorts, body["sortBy"])
			if body["sortBy"] != "dateDesc" {
				return newFault("service.INVALID_REQUEST")
			}
			return results
		}})
	l, err := s.List(mail.WithOrder(ctxSession, "nameAsc"), "2", mail.WithoutFilter, 0, 50)
	if err != nil || len(l) == 0 || !slices.Equal(sorts, []any{"nameAsc", "dateDesc"}) {
		t.Errorf("repli : %v %d %v", err, len(l), sorts)
	}
}
