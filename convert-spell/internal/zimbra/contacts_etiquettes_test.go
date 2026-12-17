// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// A record's labels come from tn, with the account's colors. GetTag is asked only when a record
// carries one.
func TestContactTags(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetTag": fixed(tags),
		"GetContacts": fixed(map[string]any{"cn": []any{map[string]any{"id": "512", "l": "7", "tn": `Finance,Avec\, virgule`,
			"_attrs": map[string]any{"firstName": "Lou"}}}}),
		"Search": func(c map[string]any) any {
			if c["query"] == "inid:8" {
				return map[string]any{"cn": []any{map[string]any{"id": "600", "l": "8", "_attrs": map[string]any{"firstName": "Zoé"}}}}
			}
			return map[string]any{"cn": []any{
				map[string]any{"id": "512", "l": "7", "tn": "Planning", "_attrs": map[string]any{"firstName": "Lou"}},
				map[string]any{"id": "513", "l": "7", "_attrs": map[string]any{"firstName": "Max"}},
				map[string]any{"id": "514", "l": "7", "tn": "Finance", "_attrs": map[string]any{"firstName": "Noé"}},
			}}
		},
		"ContactAction": fixed(map[string]any{}),
	})
	c, err := s.Contact(ctxSession, "7", "512")
	if err != nil {
		t.Fatal(err)
	}
	if want := []mail.Tag{{Name: "Finance", Color: "orange"}, {Name: "Avec, virgule", Color: "orange"}}; !slices.Equal(c.Tags, want) {
		t.Errorf("fiche : %+v, attendu %+v", c.Tags, want)
	}
	l, err := s.ListContacts(ctxSession, "7", "", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 3 || !slices.Equal(l[0].Tags, []mail.Tag{{Name: "Planning", Color: "bleu", RGB: "#3366ff"}}) || l[1].Tags != nil || l[2].Tags[0].Name != "Finance" {
		t.Errorf("liste : %+v", l)
	}
	// One GetTag for the record, one for the whole list.
	if n := len(slices.DeleteFunc(f.names(), func(n string) bool { return n != "GetTag" })); n != 2 {
		t.Errorf("GetTag : %d demandes, attendu 2", n)
	}
	before := len(f.names())
	if _, err := s.ListContacts(ctxSession, "8", "", 0, 10); err != nil {
		t.Fatal(err)
	}
	if got := f.names()[before:]; !slices.Equal(got, []string{"Search"}) {
		t.Errorf("sans étiquette, rien de plus que la recherche : %v", got)
	}
	if err := s.ActContact(ctxSession, "512", mail.ContactTag, "Finance"); err != nil {
		t.Fatal(err)
	}
	if a := f.last("ContactAction").Body["action"].(map[string]any); a["op"] != "tag" || a["tn"] != "Finance" || a["id"] != "512" || a["l"] != nil {
		t.Errorf("%v", a)
	}
	if err := s.ActContact(ctxSession, "512", mail.ContactUntag, "Finance"); err != nil {
		t.Fatal(err)
	}
	if a := f.last("ContactAction").Body["action"].(map[string]any); a["op"] != "!tag" || a["tn"] != "Finance" {
		t.Errorf("%v", a)
	}
	if err := s.ActContact(ctxSession, "512", mail.ContactMove, "8"); err != nil {
		t.Fatal(err)
	}
	if a := f.last("ContactAction").Body["action"].(map[string]any); a["tn"] != nil || a["l"] != "8" {
		t.Errorf("déplacer : %v", a)
	}
}
