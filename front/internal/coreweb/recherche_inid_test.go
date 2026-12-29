// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"slices"
	"testing"
)

// The webmail writes the folder a search is narrowed to as inid:<identifier> (its filter menu, its palette): the identifier is the front's,
// a number for the five folders of the system and the core's own for the others.
func TestASearchNarrowedByTheIdentifierOfAFolder(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 1, 0), box("u-trash", "Trash", nil, "trash", 2, 1, 0),
		box("u-proj", "Projets", nil, "", 3, 0, 0), box("u-p26", "2026", ptr("u-proj"), "", 1, 0, 0),
		box("u-arch", "Archives", nil, "", 4, 0, 0), box("u-a26", "2026", ptr("u-arch"), "", 1, 0, 0)}
	inbox := email("m0", "t0", "u-inbox", "2026-12-03T10:00:00Z")
	inbox["subject"] = "Facture"
	bin := email("m4", "t4", "u-trash", "2026-12-06T10:00:00Z")
	bin["subject"] = "Facture jetée"
	in26 := email("m1", "t1", "u-p26", "2026-12-01T10:00:00Z")
	in26["subject"] = "Facture projet"
	other := email("m2", "t2", "u-a26", "2026-12-02T10:00:00Z")
	other["subject"] = "Facture archive"
	f.Emails = []map[string]any{inbox, bin, in26, other}
	found := func(q string) string {
		cs, err := s.Search(ctx, q, 25)
		if err != nil {
			t.Fatalf("%q : %v", q, err)
		}
		var out string
		for _, c := range cs {
			out += c.ID + " "
		}
		return out
	}
	if got := found("inid:2 facture"); got != "t0 " {
		t.Errorf("the inbox: %q", got)
	}
	if got := found("inid:3"); got != "t4 " { // the trash, named by its number: it is not left out
		t.Errorf("the trash: %q", got)
	}
	folders, err := s.Folders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range folders {
		if d.Short == "2026" {
			got = append(got, found("inid:"+d.ID+" facture"))
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"t1 ", "t2 "}) {
		t.Errorf("the two folders named 2026, by identifier: %q", got)
	}
}
