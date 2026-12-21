// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// withShares sets the core as one that shares: contacts, JMAP sharing, a folder of the account, two principals, a book.
func withShares(t *testing.T) (*Store, *fakeCore, context.Context, string) {
	t.Helper()
	s, f, ctx := loggedIn(t)
	withContacts(f)
	f.Sharing = true
	f.Mailboxes = []map[string]any{box("u-work", "Work", nil, "", 100, 5, 2)}
	f.Principals = []map[string]any{
		{"id": "P-bob", "name": "Bob", "email": "bob@example.org", "type": "individual"},
		{"id": "P-team", "name": "Team", "email": "team@example.org", "type": "group"},
	}
	forgetSession(s, ctx)
	return s, f, ctx, workID(t, s, ctx)
}

func workID(t *testing.T, s *Store, ctx context.Context) string {
	t.Helper()
	folders, err := s.Folders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, fo := range folders {
		if fo.Name == "Work" {
			return fo.ID
		}
	}
	t.Fatal("no folder Work")
	return ""
}

func rowOf(t *testing.T, o map[string]any, id string) map[string]any {
	t.Helper()
	row := jobj(jobj(o["shareWith"])[id])
	if row == nil {
		t.Fatalf("no row for %s in %v", id, o["shareWith"])
	}
	return row
}

func holds(row map[string]any) []string {
	var out []string
	for _, k := range mapKeys(row) {
		if row[k] == true {
			out = append(out, k)
		}
	}
	return out
}

// The first share of a container is the whole shareWith: the core refuses a path into a null one. The next, the entry; a share on a
// row that is there, the rights alone. And again the whole after the last row is taken back. A book and a folder go the same way.
func TestSharePatchesAsTheCoreTakesThem(t *testing.T) {
	s, f, ctx, work := withShares(t)
	for _, c := range []struct {
		name, id string
		obj      func() map[string]any
		read     []string // what r gives
		write    []string // and rwidx
	}{
		{"book", mail.AddressBookContacts, func() map[string]any { return f.Books[0] }, []string{"mayRead"}, []string{"mayRead", "mayWrite"}},
		{"folder", work, func() map[string]any { return f.Mailboxes[0] }, []string{"mayReadItems"},
			[]string{"mayAddItems", "mayCreateChild", "mayDelete", "mayReadItems", "mayRemoveItems", "mayRename", "maySetKeywords", "maySetSeen"}},
	} {
		if err := s.Share(ctx, c.id, "bob@example.org", "r"); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := patchKeys(f); !slices.Equal(got, []string{"shareWith"}) {
			t.Errorf("%s, the first: %q", c.name, got)
		}
		if got := holds(rowOf(t, c.obj(), "P-bob")); !slices.Equal(got, c.read) {
			t.Errorf("%s, r: %q", c.name, got)
		}
		if err := s.Share(ctx, c.id, "team@example.org", "rwidx"); err != nil {
			t.Fatal(err)
		}
		if got := patchKeys(f); !slices.Equal(got, []string{"shareWith/P-team"}) {
			t.Errorf("%s, the second: %q", c.name, got)
		}
		if got := holds(rowOf(t, c.obj(), "P-team")); !slices.Equal(got, c.write) {
			t.Errorf("%s, rwidx: %q", c.name, got)
		}
		// A row that is there: the rights alone, as many as the front decides.
		if err := s.ChangeRights(ctx, c.id, mail.Access{ID: "P-bob"}, "rwidx"); err != nil {
			t.Fatal(err)
		}
		if got := patchKeys(f); len(got) == 0 || !strings.HasPrefix(got[0], "shareWith/P-bob/") {
			t.Errorf("%s, a change: %q", c.name, got)
		}
		if got := holds(rowOf(t, c.obj(), "P-bob")); !slices.Equal(got, c.write) {
			t.Errorf("%s, changed to rwidx: %q", c.name, got)
		}
		// Both taken back: shareWith is null again, and the next share is whole.
		for _, id := range []string{"P-bob", "P-team"} {
			if err := s.RemoveAccess(ctx, c.id, id); err != nil {
				t.Fatal(err)
			}
		}
		if c.obj()["shareWith"] != nil {
			t.Errorf("%s: still shared: %v", c.name, c.obj()["shareWith"])
		}
		if err := s.Share(ctx, c.id, "bob@example.org", "r"); err != nil {
			t.Fatalf("%s, after the last was taken back: %v", c.name, err)
		}
		if got := patchKeys(f); !slices.Equal(got, []string{"shareWith"}) {
			t.Errorf("%s, after the last: %q", c.name, got)
		}
		if err := s.RemoveAccess(ctx, c.id, "P-bob"); err != nil {
			t.Fatal(err)
		}
	}
}

// Two shares of an empty container at once: the second is refused for its state, reads again, and both rows are there.
func TestShareOfAnEmptyContainerTwice(t *testing.T) {
	s, f, ctx, work := withShares(t)
	for _, id := range []string{mail.AddressBookContacts, work} {
		f.StaleShares = 1 // another client shares just before: « team »
		if err := s.Share(ctx, id, "bob@example.org", "r"); err != nil {
			t.Fatal(err)
		}
		obj := f.Books[0]
		if id == work {
			obj = f.Mailboxes[0]
		}
		if len(jobj(obj["shareWith"])) != 2 || rowOf(t, obj, "P-bob") == nil || rowOf(t, obj, "P-team") == nil {
			t.Errorf("%s: %v", id, obj["shareWith"])
		}
	}
	// Twice stale is refused as the core says it.
	f.StaleShares = 5
	err := s.Share(ctx, mail.AddressBookContacts, "bob@example.org", "rwidx")
	if !errors.Is(err, errShareMoved) {
		t.Errorf("stale twice: %v", err)
	}
}

// The manage right is the right to share further: the core gives it to no one, and the front says so in its words, and writes nothing.
func TestShareManageRefused(t *testing.T) {
	s, f, ctx, work := withShares(t)
	for _, id := range []string{mail.AddressBookContacts, work} {
		if err := s.Share(ctx, id, "bob@example.org", mail.ManageRight); !errors.Is(err, errNoManage) {
			t.Errorf("%s, share: %v", id, err)
		}
		if err := s.ChangeRights(ctx, id, mail.Access{ID: "P-bob"}, mail.ManageRight); !errors.Is(err, errNoManage) {
			t.Errorf("%s, change: %v", id, err)
		}
	}
	if f.Called["AddressBook/set"]+f.Called["Mailbox/set"] != 0 {
		t.Error("the core was asked to write")
	}
}

// The address is a principal the account sees, exactly: a longer address that contains it is not it, and after the hundredth near
// answer it is still found. What is unknown writes nothing.
func TestShareFindsTheExactAddress(t *testing.T) {
	s, f, ctx, _ := withShares(t)
	if err := s.Share(ctx, mail.AddressBookContacts, "ob@example.org", "r"); !errors.Is(err, mail.ErrUnknown) {
		t.Errorf("a part of an address: %v", err)
	}
	if err := s.Share(ctx, mail.AddressBookContacts, "carl@example.org", "r"); !errors.Is(err, mail.ErrUnknown) {
		t.Errorf("an unknown address: %v", err)
	}
	if f.Called["AddressBook/set"] != 0 {
		t.Error("something was written")
	}
	for i := range 120 {
		f.Principals = append(f.Principals, map[string]any{"id": fmt.Sprintf("P-n%03d", i), "name": fmt.Sprintf("A%03d", i), "email": fmt.Sprintf("n%03da1@pad.example.org", i), "type": "individual"})
	}
	f.Principals = append(f.Principals, map[string]any{"id": "P-last", "name": "Zed", "email": "a1@pad.example.org", "type": "individual"})
	before := f.Called["Principal/query"]
	if err := s.Share(ctx, mail.AddressBookContacts, "A1@pad.example.org", "r"); err != nil {
		t.Fatal(err)
	}
	if rowOf(t, f.Books[0], "P-last") == nil || f.Called["Principal/query"]-before != 2 {
		t.Errorf("found in %d calls: %v", f.Called["Principal/query"]-before, f.Books[0]["shareWith"])
	}
}

// The rows read back in the letters of Zimbra, a folder's p (maySubmit) saying nothing; one the directory does not give is Gone; the
// domain's row has its own identifier and the name of the domain.
func TestAccessReadsTheRows(t *testing.T) {
	s, f, ctx, work := withShares(t)
	f.Books[0]["shareWith"] = map[string]any{
		"P-bob":  fullRow(bookRightNames, map[string]bool{"mayRead": true}),
		"P-team": fullRow(bookRightNames, map[string]bool{"mayRead": true, "mayWrite": true}),
		"P-gone": fullRow(bookRightNames, map[string]bool{"mayRead": true, "mayDelete": true}),
	}
	f.Books[0]["shareWithDomain"] = fullRow(bookRightNames, map[string]bool{"mayRead": true})
	got, err := s.Access(ctx, mail.AddressBookContacts)
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	for _, a := range got {
		seen = append(seen, fmt.Sprintf("%s|%s|%s|%s|%v", a.ID, a.Name, a.Type, a.Rights, a.Gone))
	}
	want := []string{"P-bob|bob@example.org|usr|r|false", "P-team|team@example.org|grp|rwid|false", "domain:|example.org|dom|r|false", "P-gone|||rd|true"}
	if len(seen) != len(want) {
		t.Fatalf("access: %q", seen)
	}
	for _, w := range want {
		if !slices.Contains(seen, w) {
			t.Errorf("access: %q, want %s", seen, w)
		}
	}
	for _, a := range got {
		if a.ID == "P-gone" && !a.Gone {
			t.Errorf("gone: %+v", a)
		}
	}
	f.Mailboxes[0]["shareWith"] = map[string]any{
		"P-bob":  fullRow(folderRightNames, map[string]bool{"mayReadItems": true, "maySubmit": true}),
		"P-team": fullRow(folderRightNames, map[string]bool{"mayReadItems": true, "maySetSeen": true, "mayAddItems": true, "mayRemoveItems": true}),
	}
	got, err = s.Access(ctx, work)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Rights != "r" || got[1].Rights != "rwid" {
		t.Errorf("folder: %+v", got)
	}
}

// What the table of the core's import says: a folder's r is mayReadItems and nothing else is left on, maySubmit is never touched; a book's r
// takes mayWrite and mayDelete away, and rwidx does not touch mayDelete.
func TestShareRightsTable(t *testing.T) {
	s, f, ctx, work := withShares(t)
	f.Mailboxes[0]["shareWith"] = map[string]any{"P-bob": fullRow(folderRightNames, map[string]bool{"mayReadItems": true, "maySetSeen": true, "mayAddItems": true,
		"mayRemoveItems": true, "mayRename": true, "mayDelete": true, "maySubmit": true})}
	if err := s.ChangeRights(ctx, work, mail.Access{ID: "P-bob"}, "r"); err != nil {
		t.Fatal(err)
	}
	if got := holds(rowOf(t, f.Mailboxes[0], "P-bob")); !slices.Equal(got, []string{"mayReadItems", "maySubmit"}) {
		t.Errorf("a folder, r: %q", got)
	}
	f.Books[0]["shareWith"] = map[string]any{"P-bob": fullRow(bookRightNames, map[string]bool{"mayRead": true, "mayWrite": true, "mayDelete": true})}
	if err := s.ChangeRights(ctx, mail.AddressBookContacts, mail.Access{ID: "P-bob"}, "r"); err != nil {
		t.Fatal(err)
	}
	if got := holds(rowOf(t, f.Books[0], "P-bob")); !slices.Equal(got, []string{"mayRead"}) {
		t.Errorf("a book, r: %q", got)
	}
	f.Books[0]["shareWith"] = map[string]any{"P-bob": fullRow(bookRightNames, map[string]bool{"mayRead": true, "mayDelete": true})}
	if err := s.ChangeRights(ctx, mail.AddressBookContacts, mail.Access{ID: "P-bob"}, "rwidx"); err != nil {
		t.Fatal(err)
	}
	if got := holds(rowOf(t, f.Books[0], "P-bob")); !slices.Equal(got, []string{"mayDelete", "mayRead", "mayWrite"}) {
		t.Errorf("a book, rwidx: %q", got)
	}
}

// The domain's row is by its own path: taken back by null, changed by right when it is there.
func TestShareTheDomain(t *testing.T) {
	s, f, ctx, work := withShares(t)
	f.Mailboxes[0]["shareWithDomain"] = fullRow(folderRightNames, map[string]bool{"mayReadItems": true})
	if err := s.ChangeRights(ctx, work, mail.Access{ID: domainRow}, "rwidx"); err != nil {
		t.Fatal(err)
	}
	if got := patchKeys(f); len(got) == 0 || !strings.HasPrefix(got[0], "shareWithDomain/") {
		t.Errorf("a change: %q", got)
	}
	if err := s.RemoveAccess(ctx, work, domainRow); err != nil {
		t.Fatal(err)
	}
	if f.Mailboxes[0]["shareWithDomain"] != nil {
		t.Errorf("the domain's row stays: %v", f.Mailboxes[0]["shareWithDomain"])
	}
	if got := patchKeys(f); !slices.Equal(got, []string{"shareWithDomain"}) {
		t.Errorf("the removal: %q", got)
	}
}

// A hundred rows at most; the core's words are the front's: never the core's English.
func TestShareRefusalsAreSentences(t *testing.T) {
	s, f, ctx, _ := withShares(t)
	rows := map[string]any{}
	for i := range 100 {
		id := fmt.Sprintf("P-m%03d", i)
		f.Principals = append(f.Principals, map[string]any{"id": id, "name": id, "email": id + "@example.org", "type": "individual"})
		rows[id] = fullRow(bookRightNames, map[string]bool{"mayRead": true})
	}
	f.Books[0]["shareWith"] = rows
	if err := s.Share(ctx, mail.AddressBookContacts, "bob@example.org", "r"); !errors.Is(err, errShareTooMany) {
		t.Errorf("the 101st: %v", err)
	}
}

// Only the account's own containers are shared: not a book of a share, the directory, a view such as the flagged mail; a folder of the
// core needs the core's sharing, and the books do not.
func TestShareOnlyOwnContainers(t *testing.T) {
	s, f, ctx, work := withShares(t)
	f.Shared = map[string]*fakeShare{"S1": {Name: "claire@example.org", Books: []map[string]any{{"id": "sb", "name": "Clients", "isDefault": true,
		"myRights": map[string]any{"mayRead": true, "mayWrite": true}}}}}
	forgetSession(s, ctx)
	for _, id := range []string{"S1:sb", mail.AddressBookDirectory, "flag", "nope"} {
		if err := s.Share(ctx, id, "bob@example.org", "r"); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("%s: %v", id, err)
		}
		if _, err := s.Access(ctx, id); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("access of %s: %v", id, err)
		}
	}
	f.Sharing = false
	forgetSession(s, ctx)
	if err := s.Share(ctx, work, "bob@example.org", "r"); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("a folder without the core's sharing: %v", err)
	}
	if err := s.Share(ctx, mail.AddressBookContacts, "bob@example.org", "r"); err != nil {
		t.Errorf("a book without it: %v", err)
	}
}

// Who sees what, container by container; the core sends the notice itself, and says so.
func TestSharesGivenAndTerms(t *testing.T) {
	s, f, ctx, work := withShares(t)
	f.Books[0]["shareWith"] = map[string]any{"P-bob": fullRow(bookRightNames, map[string]bool{"mayRead": true})}
	f.Mailboxes[0]["shareWith"] = map[string]any{"P-team": fullRow(folderRightNames, map[string]bool{"mayReadItems": true, "maySetSeen": true})}
	given, err := s.SharesGiven(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(given) != 2 || len(given[mail.AddressBookContacts]) != 1 || given[mail.AddressBookContacts][0].Name != "bob@example.org" ||
		len(given[work]) != 1 || given[work][0].Rights != "rw" {
		t.Errorf("given: %+v", given)
	}
	if err := s.NotifyShare(ctx, work, "bob@example.org", mail.ShareNew, "x"); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("notify: %v", err)
	}
	var terms mail.ShareTerms = s
	if !terms.ShareNotifies() || !slices.Equal(terms.ShareRights(ctx), []string{"r", "rwidx"}) {
		t.Errorf("terms: %v", terms.ShareRights(ctx))
	}
}

// What the core refuses of a row, the fake refuses: a name that is no right of the kind (in an entry, or in the whole shareWith), and the
// hundredth row counted with the domain's.
func TestTheFakeRefusesRowsAsTheCoreDoes(t *testing.T) {
	_, f, _, _ := withShares(t)
	for name, patch := range map[string]map[string]any{
		"unknown right, whole":       {"shareWith": map[string]any{"P-bob": map[string]any{"mayFoo": true}}},
		"manage":                     {"shareWith": map[string]any{"P-bob": map[string]any{"mayShare": true}}},
		"a key that is no principal": {"shareWith": map[string]any{"P-nobody": map[string]any{"mayRead": true}}},
	} {
		ans := f.shareSet("AddressBook", f.Books, map[string]any{"update": map[string]any{"bk-main": patch}})
		if len(jobj(ans["notUpdated"])) != 1 {
			t.Errorf("%s: %v", name, ans)
		}
	}
	rows := map[string]any{}
	for i := range 100 {
		id := fmt.Sprintf("P-m%03d", i)
		f.Principals = append(f.Principals, map[string]any{"id": id, "name": id, "email": id + "@example.org", "type": "individual"})
		rows[id] = map[string]any{"mayRead": true}
	}
	ans := f.shareSet("AddressBook", f.Books, map[string]any{"update": map[string]any{"bk-main": map[string]any{"shareWith": rows, "shareWithDomain": map[string]any{"mayRead": true}}}})
	if len(jobj(ans["notUpdated"])) != 1 {
		t.Errorf("a hundred rows and the domain's: %v", ans)
	}
}

// The folders and the address books of the account's own say they can be shared (their identifiers are not numbers); a share's do not, nor
// a folder when the core has no sharing of folders.
func TestFoldersSayTheyCanBeShared(t *testing.T) {
	s, f, ctx, _ := withShares(t)
	f.Shared = map[string]*fakeShare{"S1": {Name: "claire@example.org", Books: []map[string]any{{"id": "sb", "name": "Clients", "isDefault": true,
		"myRights": map[string]any{"mayRead": true}}}}}
	forgetSession(s, ctx)
	folders, _ := s.Folders(ctx)
	books, _ := s.AddressBooks(ctx)
	can := map[string]bool{}
	for _, fo := range append(folders, books...) {
		can[fo.Name] = fo.CanShare
	}
	if !can["Work"] || !can["Contacts"] || can["Clients"] || can["Directory"] {
		t.Errorf("CanShare: %v", can)
	}
	f.Sharing = false
	forgetSession(s, ctx)
	if folders, _ = s.Folders(ctx); slices.ContainsFunc(folders, func(fo mail.Folder) bool { return fo.CanShare }) {
		t.Error("a folder is shareable without the core's sharing")
	}
}
