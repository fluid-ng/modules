// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"errors"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// A search of the whole account leaves the junk and the trash out, until the account asks for them (searchJunk, searchTrash): the setting
// changes what a search finds, and not only what the core keeps.
func TestTheAccountsChoiceChangesWhatASearchFinds(t *testing.T) {
	s, f, ctx := prefsWorld(t)
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 1, 0), box("u-trash", "Trash", nil, "trash", 2, 1, 0),
		box("u-junk", "Junk", nil, "junk", 3, 1, 0)}
	a := email("m1", "t1", "u-inbox", "2026-12-01T10:00:00Z")
	a["subject"] = "Invoice"
	b := email("m2", "t2", "u-trash", "2026-12-02T10:00:00Z")
	b["subject"] = "Invoice in the trash"
	c := email("m3", "t3", "u-junk", "2026-12-03T10:00:00Z")
	c["subject"] = "Invoice in the junk"
	f.Emails = []map[string]any{a, b, c}
	found := func() string {
		cs, err := s.Search(ctx, "invoice", 25)
		if err != nil {
			t.Fatal(err)
		}
		var out string
		for _, x := range cs {
			out += x.ID + " "
		}
		return out
	}
	if got := found(); got != "t1 " {
		t.Errorf("by default: %q", got)
	}
	if err := s.WriteSearchPrefs(ctx, mail.SearchPrefs{Trash: true}); err != nil {
		t.Fatal(err)
	}
	if got := found(); got != "t2 t1 " {
		t.Errorf("with the trash: %q", got)
	}
	if err := s.WriteSearchPrefs(ctx, mail.SearchPrefs{Junk: true}); err != nil {
		t.Fatal(err)
	}
	if got := found(); got != "t3 t1 " {
		t.Errorf("with the junk: %q", got)
	}
	if err := s.WriteSearchPrefs(ctx, mail.SearchPrefs{Junk: true, Trash: true}); err != nil {
		t.Fatal(err)
	}
	if got := found(); got != "t3 t2 t1 " {
		t.Errorf("with both: %q", got)
	}
	// Read back: the shared folders are not offered (the search reads the account's own mail), the others are, as set.
	p, err := s.SearchPrefs(ctx)
	if err != nil || !p.Junk || !p.Trash || !p.JunkOffered || p.SharedOffered {
		t.Errorf("SearchPrefs = %+v, %v", p, err)
	}
}

// A core without the settings does not offer the card, and a search keeps leaving the junk and the trash out.
func TestACoreWithoutTheSearchSettingsDoesNotOfferThem(t *testing.T) {
	s, _, ctx := loggedIn(t)
	if _, err := s.SearchPrefs(ctx); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("SearchPrefs = %v", err)
	}
	if err := s.WriteSearchPrefs(ctx, mail.SearchPrefs{Trash: true}); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("WriteSearchPrefs = %v", err)
	}
}
