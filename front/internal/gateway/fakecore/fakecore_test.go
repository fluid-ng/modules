// SPDX-License-Identifier: AGPL-3.0-or-later

package fakecore

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
)

var now = time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)

func seeded(t *testing.T) (*Core, core.Mailbox, Seeded) {
	t.Helper()
	c := New()
	c.AddAccount("acct-a", "a@example.test")
	s := Seed(c, "acct-a", "a@example.test", now)
	mb, err := c.Open(context.Background(), "acct-a")
	if err != nil {
		t.Fatal(err)
	}
	return c, mb, s
}

// all is the default perimeter: every top-level mail folder, without Junk, Trash or a mounted share.
// A share is never named in a query: the seed's lies at the top, outside every folder of In.
func all(t *testing.T, mb core.Mailbox) core.Query {
	t.Helper()
	folders, err := mb.Folders(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	q := core.Query{Limit: 50, Exclude: []string{JunkID, TrashID}}
	for _, f := range folders {
		if f.Parent == "" && f.Mail && !f.Mounted {
			q.In = append(q.In, f.ID)
		}
	}
	return q
}

func ids(p core.Page) []string {
	var out []string
	for _, h := range p.Items {
		out = append(out, h.ID)
	}
	return out
}

func search(t *testing.T, mb core.Mailbox, q core.Query) []string {
	t.Helper()
	p, err := mb.Search(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	return ids(p)
}

func TestPerimeterKeepsOutJunkTrashAndShares(t *testing.T) {
	_, mb, s := seeded(t)
	got := search(t, mb, all(t, mb))
	for _, in := range append([]string{s.Ordinary, s.External, s.Tagged, s.SameName, s.Old, s.InAcme, s.InPrivate, s.Sent},
		s.Hidden...) {
		if !slices.Contains(got, in) {
			t.Errorf("%s missing from the default perimeter", in)
		}
	}
	for _, out := range []string{s.Junk, s.Trash, s.InShared, s.InSharedSub} {
		if slices.Contains(got, out) {
			t.Errorf("%s found outside the perimeter", out)
		}
	}
}

// The contract on shares: a query that names a mounted share, or takes in a folder one lies under,
// is refused. Alone searches a folder without its subfolders.
func TestQueriesNeverReachAShare(t *testing.T) {
	c, mb, s := seeded(t)
	inside := c.AddFolder("acct-a", s.Clients, "Projet de Paul", Mounted)
	for name, q := range map[string]core.Query{
		"share in In":            {In: []string{s.Shared}},
		"share in Alone":         {In: []string{InboxID}, Alone: []string{inside}},
		"share in Exclude":       {In: []string{InboxID}, Exclude: []string{s.Shared}},
		"share's sub in Exclude": {In: []string{InboxID}, Exclude: []string{s.SharedSub}},
		"share under In":         {In: []string{s.Clients}},
		"share under In, cut":    {In: []string{s.Clients}, Exclude: []string{inside}},
		"nowhere":                {},
	} {
		q.Limit = 50
		if p, err := mb.Search(context.Background(), q); err == nil {
			t.Errorf("%s: searched, %v", name, ids(p))
		}
	}
	// Clients alone, Acme with what lies under it: the share inside Clients stays out.
	q := core.Query{Limit: 50, Alone: []string{s.Clients}, In: []string{s.Acme}}
	if got := search(t, mb, q); !slices.Equal(got, []string{s.InAcme}) {
		t.Errorf("Clients alone, Acme under: %v", got)
	}
	inClients := c.AddMessage("acct-a", core.Message{Header: core.Header{Folder: s.Clients, Subject: "dans Clients"}})
	if got := search(t, mb, core.Query{Limit: 50, Alone: []string{s.Clients}}); !slices.Equal(got, []string{inClients}) {
		t.Errorf("Clients alone: %v, want %s only", got, inClients)
	}
}

func TestSubfoldersAndExclusions(t *testing.T) {
	_, mb, s := seeded(t)
	q := core.Query{Limit: 50, In: []string{s.Clients}}
	if got := search(t, mb, q); !slices.Equal(got, []string{s.InAcme}) {
		t.Errorf("under Clients: %v", got)
	}
	q.Exclude = []string{s.Acme}
	if got := search(t, mb, q); len(got) != 0 {
		t.Errorf("Exclude must win over In: %v", got)
	}
	// A folder moved into the trash leaves the perimeter with what it holds.
	c, mb, s := seeded(t)
	c.MoveFolder("acct-a", s.Acme, TrashID)
	if got := search(t, mb, all(t, mb)); slices.Contains(got, s.InAcme) {
		t.Error("a folder moved into the trash is still searched")
	}
}

func TestTag(t *testing.T) {
	_, mb, s := seeded(t)
	q := all(t, mb)
	q.TagID = s.TagID
	if got := search(t, mb, q); !slices.Equal(got, []string{s.Tagged}) {
		t.Errorf("tag: %v", got)
	}
}

func TestFields(t *testing.T) {
	_, mb, s := seeded(t)
	yes := true
	for name, tc := range map[string]struct {
		edit func(*core.Query)
		want []string
	}{
		"text in body":     {func(q *core.Query) { q.Text = "commande 42" }, []string{s.InAcme}},
		"from address":     {func(q *core.Query) { q.From = "devis@fibre" }, nil},
		"to or cc":         {func(q *core.Query) { q.To = "copie@fibre.example" }, []string{s.External}},
		"subject":          {func(q *core.Query) { q.Subject = "compte rendu" }, []string{s.Tagged}},
		"attachment":       {func(q *core.Query) { q.HasAttachment = &yes }, []string{s.External}},
		"flagged":          {func(q *core.Query) { q.Flagged = &yes }, []string{s.External}},
		"after and before": {func(q *core.Query) { q.After, q.Before = now.Add(-48*time.Hour), now.Add(-12*time.Hour) }, []string{s.InAcme}},
	} {
		q := all(t, mb)
		tc.edit(&q)
		if name == "after and before" {
			q.Text = "commande"
		}
		got := search(t, mb, q)
		if tc.want == nil {
			if len(got) == 0 {
				t.Errorf("%s: nothing found", name)
			}
			continue
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

func TestPagination(t *testing.T) {
	_, mb, _ := seeded(t)
	q := all(t, mb)
	every := search(t, mb, q)
	var paged []string
	q.Limit = 3
	for range 100 {
		p, err := mb.Search(context.Background(), q)
		if err != nil {
			t.Fatal(err)
		}
		paged = append(paged, ids(p)...)
		if p.Next == "" {
			break
		}
		q.Cursor = p.Next
	}
	if !slices.Equal(paged, every) {
		t.Errorf("pages %v, whole %v", paged, every)
	}
}

func TestNewestFirst(t *testing.T) {
	_, mb, _ := seeded(t)
	p, err := mb.Search(context.Background(), all(t, mb))
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < len(p.Items); i++ {
		if p.Items[i].Date.After(p.Items[i-1].Date) {
			t.Fatalf("not newest first at %d", i)
		}
	}
}

// The contract: a search always says where. A core that searched everything by default would make
// a forgotten perimeter silent.
func TestSearchWithoutInIsRefused(t *testing.T) {
	_, mb, _ := seeded(t)
	if _, err := mb.Search(context.Background(), core.Query{Limit: 10}); err == nil {
		t.Fatal("a search without In was served")
	}
}

func TestTrapIgnoresThePerimeter(t *testing.T) {
	c, mb, s := seeded(t)
	c.SetTrap(true)
	got := search(t, mb, all(t, mb))
	if !slices.Contains(got, s.Junk) || !slices.Contains(got, s.InShared) {
		t.Fatalf("trap: %v", got)
	}
}

func TestMessage(t *testing.T) {
	c, mb, s := seeded(t)
	m, err := mb.Message(context.Background(), s.Hidden[0])
	if err != nil || m.HTML == "" || m.Folder != InboxID {
		t.Fatalf("%+v, %v", m, err)
	}
	if _, err := mb.Message(context.Background(), "999999"); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("unknown message: %v", err)
	}
	c.AddAccount("acct-b", "b@example.test")
	other, _ := c.Open(context.Background(), "acct-b")
	if _, err := other.Message(context.Background(), s.Ordinary); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("another account's message: %v", err)
	}
	if _, err := c.Open(context.Background(), "nobody"); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("unknown account: %v", err)
	}
}

// What the caller gets is a copy: changing it changes nothing in the mailbox.
func TestCopies(t *testing.T) {
	_, mb, s := seeded(t)
	m, _ := mb.Message(context.Background(), s.External)
	m.Cc[0].Address = "changed"
	again, _ := mb.Message(context.Background(), s.External)
	if again.Cc[0].Address == "changed" {
		t.Fatal("the mailbox shares its slices")
	}
}

func TestFoldersAndCalls(t *testing.T) {
	c, mb, s := seeded(t)
	folders, _ := mb.Folders(context.Background())
	byID := map[string]core.Folder{}
	for _, f := range folders {
		byID[f.ID] = f
	}
	if f := byID[s.Acme]; f.Path != "Clients/Acme" || f.Count != 1 || f.Mounted {
		t.Errorf("Acme: %+v", f)
	}
	if f := byID[s.SharedSub]; !f.Mounted {
		t.Errorf("a subfolder of a share is not mounted: %+v", f)
	}
	if byID[ContactsID].Mail {
		t.Error("Contacts holds mail")
	}
	_, _ = mb.Message(context.Background(), s.Ordinary)
	if got := c.Calls(); got.Folders != 1 || got.Reads != 1 || got.Searches != 0 {
		t.Errorf("calls: %+v", got)
	}
}

func TestCanceledContext(t *testing.T) {
	_, mb, _ := seeded(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := mb.Folders(ctx); err == nil {
		t.Fatal("a canceled call was served")
	}
}
