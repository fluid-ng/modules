// SPDX-License-Identifier: AGPL-3.0-or-later

package perimeter

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/fakecore"
)

var now = time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)

func box(t *testing.T) (*fakecore.Core, core.Mailbox, fakecore.Seeded) {
	t.Helper()
	c := fakecore.New()
	c.AddAccount("acct-a", "a@example.test")
	s := fakecore.Seed(c, "acct-a", "a@example.test", now)
	mb, err := c.Open(context.Background(), "acct-a")
	if err != nil {
		t.Fatal(err)
	}
	return c, mb, s
}

func resolve(t *testing.T, mb core.Mailbox, p Perimeter) Resolved {
	t.Helper()
	tree, err := mb.Folders(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return p.Resolve(tree, now)
}

// search runs the perimeter's query on the core, then the re-check, as the tools do.
func search(t *testing.T, mb core.Mailbox, r Resolved) []string {
	t.Helper()
	if r.Empty() {
		return nil
	}
	p, err := mb.Search(context.Background(), r.Query(core.Query{Limit: 50}, nil))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, h := range p.Items {
		if !r.Admits(h) {
			t.Errorf("the core returned %s outside the perimeter", h.ID)
			continue
		}
		out = append(out, h.ID)
	}
	return out
}

func TestDefault(t *testing.T) {
	_, mb, s := box(t)
	r := resolve(t, mb, Perimeter{})
	got := search(t, mb, r)
	for _, in := range append([]string{s.Ordinary, s.External, s.Tagged, s.Old, s.InAcme, s.InPrivate, s.Sent}, s.Hidden...) {
		if !slices.Contains(got, in) {
			t.Errorf("%s missing", in)
		}
	}
	for _, out := range []string{s.Junk, s.Trash, s.InShared, s.InSharedSub} {
		if slices.Contains(got, out) {
			t.Errorf("%s found", out)
		}
	}
	for _, f := range []string{fakecore.JunkID, fakecore.TrashID, s.Shared, s.SharedSub, fakecore.ContactsID} {
		if r.Folder(f) {
			t.Errorf("folder %s inside", f)
		}
	}
	if slices.Contains(r.In, fakecore.ContactsID) || slices.Contains(r.In, fakecore.JunkID) {
		t.Errorf("In: %v", r.In)
	}
}

// The default can only be narrowed: naming Junk, Trash or a mounted share in Folders opens nothing.
func TestCannotWiden(t *testing.T) {
	_, mb, s := box(t)
	r := resolve(t, mb, Perimeter{Folders: []string{fakecore.JunkID, fakecore.TrashID, s.Shared}})
	if !r.Empty() || len(search(t, mb, r)) != 0 {
		t.Fatalf("widened: In %v", r.In)
	}
}

func TestNarrowAndExclude(t *testing.T) {
	_, mb, s := box(t)
	r := resolve(t, mb, Perimeter{Folders: []string{s.Clients, fakecore.InboxID}, Exclude: []string{s.Acme}})
	got := search(t, mb, r)
	if slices.Contains(got, s.InAcme) || slices.Contains(got, s.InPrivate) || slices.Contains(got, s.Sent) {
		t.Errorf("outside the narrowed perimeter: %v", got)
	}
	if !slices.Contains(got, s.Ordinary) {
		t.Errorf("Inbox missing: %v", got)
	}
	if !slices.Equal(r.Exclude, []string{s.Acme}) {
		t.Errorf("Exclude: %v", r.Exclude)
	}
}

// A subfolder created after the consent is in when its parent is; a folder moved into the trash
// leaves, with what it holds.
func TestTreeChanges(t *testing.T) {
	c, mb, s := box(t)
	p := Perimeter{Folders: []string{s.Clients}}
	newer := c.AddFolder("acct-a", s.Clients, "Nouveau client")
	msg := c.AddMessage("acct-a", core.Message{Header: core.Header{Folder: newer, Subject: "x", Date: now}})
	if got := search(t, mb, resolve(t, mb, p)); !slices.Contains(got, msg) {
		t.Errorf("a new subfolder is out: %v", got)
	}
	c.MoveFolder("acct-a", s.Clients, fakecore.TrashID)
	r := resolve(t, mb, p)
	if !r.Empty() || r.Folder(s.Acme) {
		t.Errorf("a folder in the trash is in: %v", r.In)
	}
}

func TestDates(t *testing.T) {
	_, mb, s := box(t)
	r := resolve(t, mb, Perimeter{Window: 365 * 24 * time.Hour})
	if got := search(t, mb, r); slices.Contains(got, s.Old) || !slices.Contains(got, s.Ordinary) {
		t.Errorf("window: %v", got)
	}
	since := now.Add(-48 * time.Hour)
	r = resolve(t, mb, Perimeter{Since: since, Window: 365 * 24 * time.Hour})
	if !r.After.Equal(since) {
		t.Errorf("the later bound must win: %v", r.After)
	}
	// A client's own bound never loosens the perimeter's.
	q := r.Query(core.Query{After: now.Add(-1000 * time.Hour)}, nil)
	if !q.After.Equal(since) {
		t.Errorf("client bound won: %v", q.After)
	}
	q = r.Query(core.Query{After: now.Add(-time.Hour)}, nil)
	if !q.After.Equal(now.Add(-time.Hour)) {
		t.Errorf("a narrower client bound is lost: %v", q.After)
	}
}

func TestTag(t *testing.T) {
	_, mb, s := box(t)
	r := resolve(t, mb, Perimeter{TagID: s.TagID})
	if got := search(t, mb, r); !slices.Equal(got, []string{s.Tagged}) {
		t.Errorf("tag: %v", got)
	}
	h := core.Header{Folder: fakecore.InboxID, Date: now}
	if r.Admits(h) {
		t.Error("a message without the label is admitted")
	}
	h.TagIDs = []string{s.TagID}
	if !r.Admits(h) {
		t.Error("a message with the label is left out")
	}
	// The name never admits: a label renamed, or the core that names a label it does not identify.
	h.TagIDs, h.Tags = nil, []string{s.TagName}
	if r.Admits(h) {
		t.Error("a message is admitted by the label's name")
	}
	h.TagIDs, h.Tags = []string{"other"}, []string{s.TagName}
	if r.Admits(h) {
		t.Error("a label made under the same name is admitted")
	}
}

// A message in several folders: one outside, excluded or not chosen, keeps it out whatever the
// others; all inside, it is in. The query names every folder inside, whatever the search narrows to.
func TestSeveralFolders(t *testing.T) {
	_, mb, s := box(t)
	r := resolve(t, mb, Perimeter{Exclude: []string{s.Acme}})
	for _, c := range []struct {
		folders []string
		in      bool
	}{
		{[]string{fakecore.InboxID, s.Clients}, true},
		{[]string{fakecore.InboxID, fakecore.TrashID}, false},
		{[]string{fakecore.InboxID, s.Acme}, false},
		{[]string{fakecore.InboxID, s.Shared}, false},
		{[]string{fakecore.InboxID, "999999"}, false},
	} {
		h := core.Header{Folder: fakecore.InboxID, Folders: c.folders, Date: now}
		if r.Admits(h) != c.in {
			t.Errorf("%v: admitted %v", c.folders, !c.in)
		}
	}
	q := r.Query(core.Query{Limit: 50}, []string{fakecore.InboxID})
	if !slices.Equal(q.In, []string{fakecore.InboxID}) || !slices.Equal(q.Inside, r.order) ||
		!slices.Contains(q.Inside, s.Clients) || slices.Contains(q.Inside, s.Acme) || slices.Contains(q.Inside, fakecore.TrashID) {
		t.Errorf("query: in %v, inside %v", q.In, q.Inside)
	}
}

func TestWithin(t *testing.T) {
	_, mb, s := box(t)
	r := resolve(t, mb, Perimeter{})
	if in, ok := r.Within([]string{s.Clients, s.Clients}); !ok || !slices.Equal(in, []string{s.Clients}) {
		t.Errorf("Within: %v %v", in, ok)
	}
	for _, f := range []string{fakecore.JunkID, s.Shared, "999999", ""} {
		if _, ok := r.Within([]string{s.Clients, f}); ok {
			t.Errorf("Within accepted %q", f)
		}
	}
}

// Trial 14j: a share mounted inside an allowed folder. Zimbra's underid: on that folder would go into
// the share, and a cut on the share would not take its messages out: the folder is searched alone,
// its allowed subfolders each on their own, and no term names the share. A folder left out is cut
// only below a folder searched with its subfolders.
func TestShareMountedInside(t *testing.T) {
	tree := []core.Folder{
		{ID: "2", Name: "Inbox", Role: core.RoleInbox, Mail: true},
		{ID: "10", Name: "A", Mail: true},
		{ID: "11", Parent: "10", Name: "monté", Mail: true, Mounted: true},
		{ID: "12", Parent: "10", Name: "C", Mail: true},
		{ID: "13", Parent: "12", Name: "D", Mail: true},
		{ID: "14", Parent: "10", Name: "X", Mail: true},
		{ID: "20", Name: "B", Mail: true},
		{ID: "21", Parent: "20", Name: "Y", Mail: true},
		{ID: "22", Parent: "20", Name: "Z", Mail: true},
		{ID: "23", Parent: "22", Name: "W", Mail: true},
	}
	r := Perimeter{Exclude: []string{"14", "21", "23"}}.Resolve(tree, now)
	q := r.Query(core.Query{Limit: 50}, nil)
	if !slices.Equal(q.In, []string{"2", "12", "20"}) || !slices.Equal(q.Alone, []string{"10"}) || !slices.Equal(q.Exclude, []string{"21", "23"}) {
		t.Errorf("In %v, Alone %v, Exclude %v", q.In, q.Alone, q.Exclude)
	}
	// A folder the client names: the same rule, under it only.
	q = r.Query(core.Query{Limit: 50}, []string{"10"})
	if !slices.Equal(q.In, []string{"12"}) || !slices.Equal(q.Alone, []string{"10"}) || len(q.Exclude) != 0 {
		t.Errorf("in A: In %v, Alone %v, Exclude %v", q.In, q.Alone, q.Exclude)
	}
	// Folders named twice, or one inside another: each placed once, each cut once.
	q = r.Query(core.Query{Limit: 50}, []string{"10", "12", "10", "20", "22"})
	if !slices.Equal(q.In, []string{"12", "20", "22"}) || !slices.Equal(q.Alone, []string{"10"}) || !slices.Equal(q.Exclude, []string{"21", "23"}) {
		t.Errorf("named twice: In %v, Alone %v, Exclude %v", q.In, q.Alone, q.Exclude)
	}
	// A share mounted two levels down: every folder above it is searched alone.
	deep := Perimeter{}.Resolve([]core.Folder{
		{ID: "2", Name: "Inbox", Role: core.RoleInbox, Mail: true},
		{ID: "40", Name: "P", Mail: true},
		{ID: "41", Parent: "40", Name: "Q", Mail: true},
		{ID: "42", Parent: "41", Name: "partage", Mail: true, Mounted: true},
		{ID: "43", Parent: "41", Name: "R", Mail: true},
	}, now)
	if q := deep.Query(core.Query{Limit: 50}, nil); !slices.Equal(q.In, []string{"2", "43"}) || !slices.Equal(q.Alone, []string{"40", "41"}) {
		t.Errorf("two levels down: In %v, Alone %v", q.In, q.Alone)
	}
	// A share mounted in a cycle of a tree not to be trusted: Resolve ends.
	done := make(chan Resolved, 1)
	go func() {
		done <- Perimeter{}.Resolve(append(slices.Clone(tree), core.Folder{ID: "30", Parent: "31", Mail: true, Mounted: true},
			core.Folder{ID: "31", Parent: "30", Mail: true}), now)
	}()
	select {
	case cyc := <-done:
		if q := cyc.Query(core.Query{Limit: 50}, nil); !slices.Equal(q.Alone, []string{"10"}) {
			t.Errorf("with a cycle: In %v, Alone %v", q.In, q.Alone)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Resolve does not end on a share mounted in a cycle")
	}
	// On the core: A's own message and D's, never the share's.
	c := fakecore.New()
	c.AddAccount("acct-a", "a@example.test")
	a := c.AddFolder("acct-a", "", "A")
	mount := c.AddFolder("acct-a", a, "monté", fakecore.Mounted)
	sub := c.AddFolder("acct-a", a, "C")
	inA := c.AddMessage("acct-a", core.Message{Header: core.Header{Folder: a, Subject: "dans A", Date: now}})
	inSub := c.AddMessage("acct-a", core.Message{Header: core.Header{Folder: sub, Subject: "dans C", Date: now}})
	c.AddMessage("acct-a", core.Message{Header: core.Header{Folder: mount, Subject: "dans le partage", Date: now}})
	mb, err := c.Open(context.Background(), "acct-a")
	if err != nil {
		t.Fatal(err)
	}
	got := search(t, mb, resolve(t, mb, Perimeter{}))
	if slices.Sort(got); !slices.Equal(got, []string{inA, inSub}) {
		t.Errorf("found %v, want %s and %s", got, inA, inSub)
	}
}

// Trial A30: a core that ignores the perimeter is caught by the re-check, message by message.
func TestTrappedCoreIsCaught(t *testing.T) {
	c, mb, s := box(t)
	c.SetTrap(true)
	r := resolve(t, mb, Perimeter{})
	p, err := mb.Search(context.Background(), r.Query(core.Query{Limit: 50}, nil))
	if err != nil {
		t.Fatal(err)
	}
	caught := map[string]bool{}
	for _, h := range p.Items {
		if !r.Admits(h) {
			caught[h.ID] = true
		}
	}
	for _, out := range []string{s.Junk, s.Trash, s.InShared, s.InSharedSub} {
		if !caught[out] {
			t.Errorf("%s not caught", out)
		}
	}
}

// A tree that does not hold together is refused, not guessed.
func TestBrokenTree(t *testing.T) {
	tree := []core.Folder{
		{ID: "2", Name: "Inbox", Role: core.RoleInbox, Mail: true},
		{ID: "300", Parent: "299", Name: "Orphan", Mail: true},
		{ID: "301", Parent: "302", Name: "Loop A", Mail: true},
		{ID: "302", Parent: "301", Name: "Loop B", Mail: true},
		{ID: "", Name: "No identifier", Mail: true},
	}
	r := Perimeter{}.Resolve(tree, now)
	if !slices.Equal(r.In, []string{"2"}) || r.Folder("300") || r.Folder("301") || r.Folder("") {
		t.Errorf("In %v", r.In)
	}
	if _, ok := r.Get(""); ok || len(r.Folders()) != 1 {
		t.Errorf("folders %v", r.Folders())
	}
}

// The In and Exclude roots describe the allowed set exactly, whatever the tree and the perimeter.
func FuzzRootsMatchAllowed(f *testing.F) {
	f.Add(uint64(1), uint8(3), uint8(1))
	f.Fuzz(func(t *testing.T, seed uint64, nfold, nex uint8) {
		tree := randomTree(seed, 30)
		var p Perimeter
		for i := range int(nfold % 4) {
			p.Folders = append(p.Folders, tree[int(seed>>(i*5))%len(tree)].ID)
		}
		for i := range int(nex % 4) {
			p.Exclude = append(p.Exclude, tree[int(seed>>(20+i*5))%len(tree)].ID)
		}
		r := p.Resolve(tree, now)
		parent := map[string]string{}
		for _, f := range tree {
			parent[f.ID] = f.Parent
		}
		under := func(id string, roots []string) bool {
			for cur, n := id, 0; cur != "" && n <= len(tree); cur, n = parent[cur], n+1 {
				if slices.Contains(roots, cur) {
					return true
				}
			}
			return false
		}
		for _, f := range tree {
			byRoots := under(f.ID, r.In) && !under(f.ID, r.Exclude)
			if byRoots != r.Folder(f.ID) {
				t.Fatalf("folder %s: allowed %v, roots say %v (In %v, Exclude %v)", f.ID, r.Folder(f.ID), byRoots, r.In, r.Exclude)
			}
		}
	})
}

// The query describes the allowed set exactly, whatever the tree, the perimeter and the folders a
// client names; and no term reaches a mounted share: none names one, none takes in a folder one
// lies under, allowed or not.
func FuzzQueryMatchesAllowed(f *testing.F) {
	f.Add(uint64(1), uint8(3), uint8(1), uint8(0))
	f.Add(uint64(7), uint8(0), uint8(2), uint8(3))
	f.Fuzz(func(t *testing.T, seed uint64, nfold, nex, nin uint8) {
		tree := randomTree(seed, 30)
		var p Perimeter
		for i := range int(nfold % 4) {
			p.Folders = append(p.Folders, tree[int(seed>>(i*5))%len(tree)].ID)
		}
		for i := range int(nex % 4) {
			p.Exclude = append(p.Exclude, tree[int(seed>>(20+i*5))%len(tree)].ID)
		}
		r := p.Resolve(tree, now)
		var in []string
		for i := range int(nin % 4) {
			if id := tree[int(seed>>(40+i*5))%len(tree)].ID; r.Folder(id) {
				in = append(in, id)
			}
		}
		if len(in) == 0 {
			in = nil
		}
		if r.Empty() {
			return
		}
		q := r.Query(core.Query{Limit: 50}, in)
		parent := map[string]string{}
		for _, f := range tree {
			parent[f.ID] = f.Parent
		}
		under := func(id string, roots []string) bool {
			for cur, n := id, 0; cur != "" && n <= len(tree); cur, n = parent[cur], n+1 {
				if slices.Contains(roots, cur) {
					return true
				}
			}
			return false
		}
		asked := in
		if asked == nil {
			asked = r.In
		}
		for _, f := range tree {
			designated := (under(f.ID, q.In) || slices.Contains(q.Alone, f.ID)) && !under(f.ID, q.Exclude)
			if want := r.Folder(f.ID) && under(f.ID, asked); designated != want {
				t.Fatalf("folder %s: wanted %v, the query says %v (In %v, Alone %v, Exclude %v)", f.ID, want, designated, q.In, q.Alone, q.Exclude)
			}
			if !f.Mounted {
				continue
			}
			for _, ids := range [][]string{q.In, q.Alone, q.Exclude} {
				if slices.Contains(ids, f.ID) {
					t.Fatalf("the share %s is named in the query", f.ID)
				}
			}
			if under(f.ID, q.In) {
				t.Fatalf("the share %s lies under a folder of In %v", f.ID, q.In)
			}
		}
	})
}

func randomTree(seed uint64, n int) []core.Folder {
	next := func() uint64 { seed = seed*6364136223846793005 + 1442695040888963407; return seed >> 33 }
	tree := []core.Folder{
		{ID: "2", Name: "Inbox", Role: core.RoleInbox, Mail: true},
		{ID: "3", Name: "Trash", Role: core.RoleTrash, Mail: true},
		{ID: "4", Name: "Junk", Role: core.RoleJunk, Mail: true},
	}
	for i := range n {
		f := core.Folder{ID: string(rune('a'+i%26)) + string(rune('A'+i/26)), Mail: next()%5 != 0, Mounted: next()%7 == 0}
		if k := next() % uint64(len(tree)+1); k < uint64(len(tree)) {
			f.Parent = tree[k].ID
		}
		tree = append(tree, f)
	}
	return tree
}
