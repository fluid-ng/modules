// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// A file's labels come from tn, in the search and in GetItem; ItemAction sets them on the document.
func TestFileTags(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetTag": fixed(tags),
		"Search": fixed(map[string]any{"doc": []any{
			map[string]any{"id": "500", "l": "16", "name": "Budget.xlsx", "tn": "Finance"},
			map[string]any{"id": "501", "l": "16", "name": "Note.txt"},
			map[string]any{"id": "502", "l": "16", "name": "Plan.png", "tn": "Planning"},
		}}),
		"GetItem":    fixed(map[string]any{"doc": []any{map[string]any{"id": "500", "l": "16", "name": "Budget.xlsx", "tn": "Finance,Planning"}}}),
		"ItemAction": fixed(map[string]any{})})
	l, _, err := s.ListFiles(ctxSession, "16", mail.SortName, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 3 || !slices.Equal(l[0].Tags, []mail.Tag{{Name: "Finance", Color: "orange"}}) || l[1].Tags != nil || l[2].Tags[0].Name != "Planning" {
		t.Errorf("liste : %+v", l)
	}
	if n := len(slices.DeleteFunc(f.names(), func(n string) bool { return n != "GetTag" })); n != 1 {
		t.Errorf("GetTag : %d", n)
	}
	x, err := s.File(ctxSession, "500")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(x.Tags, []mail.Tag{{Name: "Finance", Color: "orange"}, {Name: "Planning", Color: "bleu", RGB: "#3366ff"}}) {
		t.Errorf("fiche : %+v", x.Tags)
	}
	if err := s.TagFile(ctxSession, "500", "Finance", true); err != nil {
		t.Fatal(err)
	}
	if a := f.last("ItemAction").Body["action"].(map[string]any); a["id"] != "500" || a["op"] != "tag" || a["tn"] != "Finance" {
		t.Errorf("poser : %v", a)
	}
	if err := s.TagFile(ctxSession, "500", "Finance", false); err != nil {
		t.Fatal(err)
	}
	if a := f.last("ItemAction").Body["action"].(map[string]any); a["op"] != "!tag" {
		t.Errorf("retirer : %v", a)
	}
}
