// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"errors"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Whose an address is: a record that carries it, neither a group nor in the trash, before the
// directory; the address quoted in the search.
func TestContactByAddress(t *testing.T) {
	contacts := map[string]any{"cn": []any{
		map[string]any{"id": "301", "l": "7", "_attrs": map[string]any{"type": "group", "nickname": "Équipe", "email": "anne@exemple.test"}},
		map[string]any{"id": "302", "l": "3", "_attrs": map[string]any{"firstName": "Anne", "lastName": "Jetée", "email": "anne@exemple.test"}},
		map[string]any{"id": "303", "l": "7", "_attrs": map[string]any{"firstName": "Anne", "lastName": "Proche", "email": "anne.proche@exemple.test"}},
		map[string]any{"id": "304", "l": "7", "_attrs": map[string]any{"firstName": "Anne", "lastName": "Martin", "email": "autre@exemple.test", "email2": "Anne@exemple.test"}},
	}}
	gal := map[string]any{"cn": []any{
		map[string]any{"id": "g1", "_attrs": map[string]any{"fullName": "Bruno Proche", "email": "bruno.proche@exemple.test"}},
		map[string]any{"id": "g2", "_attrs": map[string]any{"fullName": "Bruno", "email": "bruno@exemple.test", "workPhone": "01 02"}},
	}}
	s, f := mount(t, map[string]func(map[string]any) any{"Search": fixed(contacts), "SearchGal": fixed(gal)})
	c, err := s.ContactByAddress(ctxSession, "anne@exemple.test")
	if err != nil || c.ID != "304" || c.AddressBookID != "7" {
		t.Fatalf("%v %+v", err, c)
	}
	if q := f.last("Search").Body; q["query"] != `contact:"anne@exemple.test"` || q["types"] != "contact" {
		t.Errorf("%v", q)
	}
	s, f = mount(t, map[string]func(map[string]any) any{"Search": fixed(map[string]any{}), "SearchGal": fixed(gal)})
	if c, err = s.ContactByAddress(ctxSession, "bruno@exemple.test"); err != nil || c.ID != "bruno@exemple.test" || c.AddressBookID != mail.AddressBookDirectory {
		t.Fatalf("annuaire : %v %+v", err, c)
	}
	if q := f.last("SearchGal").Body; q["name"] != "bruno@exemple.test" {
		t.Errorf("%v", q)
	}
	if _, err = s.ContactByAddress(ctxSession, "inconnu@exemple.test"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("inconnue : %v", err)
	}
	if _, err = s.ContactByAddress(ctxSession, `x"OR in:inbox"@exemple.test`); !errors.Is(err, mail.ErrNotFound) {
		t.Fatal(err)
	}
	if q := f.last("Search").Body["query"]; q != `contact:"x\"OR in:inbox\"@exemple.test"` {
		t.Errorf("guillemets : %v", q)
	}
}
