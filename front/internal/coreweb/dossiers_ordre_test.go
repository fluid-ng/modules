// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// orderWorld has the folders of the system (1 and 6), three folders of the root with the core's default number (10), and two subfolders of
// the first with numbers of their own.
func orderWorld(f *fakeCore) {
	f.Mailboxes = []map[string]any{
		box("u-inbox", "Inbox", nil, "inbox", 1, 0, 0), box("u-trash", "Trash", nil, "trash", 6, 0, 0),
		box("u-a", "Alpha", nil, "", 10, 0, 0), box("u-b", "Beta", nil, "", 10, 0, 0), box("u-c", "Gamma", nil, "", 10, 0, 0),
		box("u-a1", "One", ptr("u-a"), "", 3, 0, 0), box("u-a2", "Two", ptr("u-a"), "", 5, 0, 0),
	}
}

// shown gives the personal folders as the front shows them, with whether each can go up and down.
func shown(t *testing.T, s *Store, ctx context.Context) (names []string, up, down map[string]bool) {
	t.Helper()
	all, err := s.Folders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	up, down = map[string]bool{}, map[string]bool{}
	for _, f := range all {
		if f.Icon == "folder" {
			names = append(names, f.Short)
			up[f.Short], down[f.Short] = f.CanMoveUp, f.CanMoveDown
		}
	}
	return names, up, down
}

func TestAFolderMovesAmongItsNeighboursEvenWhenTheyHaveTheSameNumber(t *testing.T) {
	s, f, ctx := loggedIn(t)
	orderWorld(f)
	names, up, down := shown(t, s, ctx)
	if want := []string{"Alpha", "One", "Two", "Beta", "Gamma"}; !slices.Equal(names, want) {
		t.Fatalf("order at the start: %v, want %v", names, want)
	}
	for _, c := range []struct {
		name     string
		up, down bool
	}{{"Alpha", false, true}, {"Beta", true, true}, {"Gamma", true, false}, {"One", false, true}, {"Two", true, false}} {
		if up[c.name] != c.up || down[c.name] != c.down {
			t.Errorf("%s: can go up %v, down %v; want %v, %v", c.name, up[c.name], down[c.name], c.up, c.down)
		}
	}

	// Gamma up: a swap of equal numbers would move nothing; the three are numbered again.
	p, err := s.ReorderFolder(ctx, "u-c", -1)
	if err != nil || p != (mail.Placement{Name: "Gamma", Position: 2, Total: 3}) {
		t.Fatalf("Gamma up: %v, %v", p, err)
	}
	if names, _, _ := shown(t, s, ctx); !slices.Equal(names, []string{"Alpha", "One", "Two", "Gamma", "Beta"}) {
		t.Errorf("after Gamma up: %v", names)
	}
	for id, want := range map[string]int{"u-a": 10, "u-c": 11, "u-b": 12, "u-a1": 3, "u-a2": 5} {
		if got := f.folder(id)["sortOrder"]; fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: sortOrder %v, want %d (the subfolders keep theirs)", id, got, want)
		}
	}
	// Then down again, and the first and the last have no place beyond.
	if p, err := s.ReorderFolder(ctx, "u-c", 1); err != nil || p.Position != 3 {
		t.Errorf("Gamma down: %v, %v", p, err)
	}
	if _, err := s.ReorderFolder(ctx, "u-a", -1); !errors.Is(err, mail.ErrRefused) {
		t.Errorf("the first folder up: %v", err)
	}
	if _, err := s.ReorderFolder(ctx, "u-c", 1); !errors.Is(err, mail.ErrRefused) {
		t.Errorf("the last folder down: %v", err)
	}
	// A subfolder moves among its own.
	if p, err := s.ReorderFolder(ctx, "u-a2", -1); err != nil || p != (mail.Placement{Name: "Two", Position: 1, Total: 2}) {
		t.Fatalf("Two up: %v, %v", p, err)
	}
	if names, _, _ := shown(t, s, ctx); !slices.Equal(names, []string{"Alpha", "Two", "One", "Beta", "Gamma"}) {
		t.Errorf("after Two up: %v", names)
	}
	if got := f.folder("u-a")["sortOrder"]; fmt.Sprint(got) != "10" {
		t.Errorf("a subfolder moved, and the root folder changed: %v", got)
	}
}

func TestOnlyAPersonalFolderOfTheAccountIsOrdered(t *testing.T) {
	s, f, ctx := loggedIn(t)
	orderWorld(f)
	for _, c := range []struct {
		id    string
		delta int
		want  error
	}{
		{"2", -1, mail.ErrRefused},          // the inbox has a role
		{"3", 1, mail.ErrRefused},           // so has the trash
		{"u-nowhere", -1, mail.ErrNotFound}, // not a folder
		{"u-b", 0, mail.ErrRefused},         // no place named
		{"u-b", 2, mail.ErrRefused},
	} {
		if _, err := s.ReorderFolder(ctx, c.id, c.delta); !errors.Is(err, c.want) {
			t.Errorf("%s by %d: %v, want %v", c.id, c.delta, err, c.want)
		}
	}
	if got := f.folder("u-b")["sortOrder"]; fmt.Sprint(got) != "10" {
		t.Errorf("a refused move wrote: %v", got)
	}
}

// The folders can change between their reading and the write: the core then refuses it (ifInState), they are read again once, and the
// move is made on what they are now. A second change in the meantime is not hidden: the move says it failed.
func TestAFolderMoveHoldsOnlyIfTheFoldersHaveNotChanged(t *testing.T) {
	s, f, ctx := loggedIn(t)
	orderWorld(f)
	f.StaleShares = 1
	if p, err := s.ReorderFolder(ctx, "u-c", -1); err != nil || p.Position != 2 {
		t.Fatalf("one change in the meantime: %v, %v", p, err)
	}
	if names, _, _ := shown(t, s, ctx); !slices.Equal(names[len(names)-2:], []string{"Gamma", "Beta"}) {
		t.Errorf("after the second try: %v", names)
	}
	f.StaleShares = 2
	before, _, _ := shown(t, s, ctx)
	if _, err := s.ReorderFolder(ctx, "u-c", 1); err == nil {
		t.Error("two changes in the meantime: no error")
	}
	if after, _, _ := shown(t, s, ctx); !slices.Equal(before, after) {
		t.Errorf("a move that failed changed the order: %v then %v", before, after)
	}
}

// No number written puts a personal folder before the inbox, nor before any folder of the system, whatever number that has: the order of
// Mailbox/query, of the other clients, is by number.
func TestNoPersonalFolderComesBeforeTheFoldersOfTheSystem(t *testing.T) {
	for _, systemLast := range []int{6, 20} {
		s, f, ctx := loggedIn(t)
		orderWorld(f)
		f.Mailboxes = append(f.Mailboxes, box("u-notes", "Notes", nil, "notes", systemLast, 0, 0))
		if _, err := s.ReorderFolder(ctx, "u-c", -1); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ReorderFolder(ctx, "u-a2", -1); err != nil {
			t.Fatal(err)
		}
		highest := 0
		for _, b := range f.Mailboxes {
			if b["role"] != nil {
				highest = max(highest, b["sortOrder"].(int))
			}
		}
		for _, id := range []string{"u-a", "u-b", "u-c", "u-a1", "u-a2"} {
			n := f.folder(id)["sortOrder"]
			var got int
			switch v := n.(type) {
			case int:
				got = v
			case float64:
				got = int(v)
			}
			if got <= highest {
				t.Errorf("system up to %d: %s has %v, not above the folders of the system", systemLast, id, n)
			}
		}
	}
}

// A folder made once its neighbours are in an order of their own goes last, not to the default they have gone beyond; made before, it
// has the core's default, and nothing is written for it.
func TestAFolderMadeAfterAnOrderComesLast(t *testing.T) {
	s, f, ctx := loggedIn(t)
	orderWorld(f)
	if err := s.CreateFolder(ctx, "Delta", "", ""); err != nil {
		t.Fatal(err)
	}
	if got := f.folder("u-new7")["sortOrder"]; fmt.Sprint(got) != "10" {
		t.Errorf("before any order: %v, want the default", got)
	}
	if _, err := s.ReorderFolder(ctx, "u-c", -1); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateFolder(ctx, "Omega", "", ""); err != nil {
		t.Fatal(err)
	}
	names, _, _ := shown(t, s, ctx)
	if i := slices.Index(names, "Omega"); i != len(names)-1 {
		t.Errorf("a folder made after an order: %v", names)
	}
	// Under a folder whose children are in the default: still the default.
	if err := s.CreateFolder(ctx, "Sub", "u-b", ""); err != nil {
		t.Fatal(err)
	}
	if got := f.folder("u-new9")["sortOrder"]; fmt.Sprint(got) != "10" {
		t.Errorf("under a folder of the default: %v", got)
	}
}
