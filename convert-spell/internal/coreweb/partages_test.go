// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// share sets a shared account up in the fake core: Bob's, with his inbox read-only, a subfolder, and a message.
func share(f *fakeCore) *fakeShare {
	ro := func(b map[string]any) map[string]any {
		b["myRights"] = map[string]bool{"mayReadItems": true}
		return b
	}
	e := email("sm1", "st1", "s-inbox", "2026-12-02T10:00:00Z")
	e["blobId"] = "raw-sm1"
	e["bodyStructure"] = map[string]any{"partId": "", "blobId": "raw-sm1", "type": "multipart/mixed", "subParts": []map[string]any{
		{"partId": "1", "blobId": "sb-text", "type": "text/plain"},
		{"partId": "2", "blobId": "sb-pdf", "type": "application/pdf", "name": "plan.pdf"}}}
	sh := &fakeShare{Name: "bob@example.org",
		Mailboxes: []map[string]any{ro(box("s-inbox", "Inbox", nil, "inbox", 1, 2, 1)), ro(box("s-sub", "Plans", ptr("s-inbox"), "", 1, 0, 0))},
		Emails:    []map[string]any{e},
		Blobs:     map[string]string{"sb-pdf": "%PDF shared", "raw-sm1": "Subject: Subject sm1\r\n\r\nbody"}}
	f.Shared = map[string]*fakeShare{"S1": sh}
	return sh
}

func TestSharedFoldersComeAfterThePersonalOnesWithTheirOwnerAndRights(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 5, 2), box("u-work", "Work", nil, "", 100, 5, 2)}
	share(f)
	folders, err := s.Folders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, fo := range folders {
		ids = append(ids, fo.ID)
	}
	if got, want := strings.Join(ids, " "), "2 flag 6 5 archive 4 3 u-work S1:s-inbox S1:s-sub"; got != want {
		t.Fatalf("folders = %q, want %q", got, want)
	}
	root, sub := folders[len(folders)-2], folders[len(folders)-1]
	if !root.Share || !root.Link || root.Owner != "bob@example.org" || root.Rights != "r" || root.Depth != 0 || root.Unread != 1 || root.Name != "Inbox" {
		t.Errorf("root of the share = %+v", root)
	}
	if !sub.Share || sub.Link || sub.Owner != "bob@example.org" || sub.Depth != 1 || sub.Writable() {
		t.Errorf("subfolder of the share = %+v", sub)
	}
	// The inbox of the account is still its own, whatever role the shared one has.
	if folders[0].ID != "2" || folders[0].Share {
		t.Errorf("own inbox = %+v", folders[0])
	}
	// A share that the owner took back between the session and the folders is left out, not a failure.
	f.Called = nil
	f.Shared = nil
	if _, err := s.Folders(ctx); err != nil {
		t.Errorf("folders after the share went: %v", err)
	}
}

func TestAFolderOfASharedAccountIsReadInThatAccount(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 5, 2)}
	f.Emails = []map[string]any{email("m1", "t1", "u-inbox", "2026-12-01T10:00:00Z")}
	share(f)
	cs, err := s.List(ctx, "S1:s-inbox", mail.Filter(""), 0, 25)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 || cs[0].ID != "S1:st1" || cs[0].FolderID != "S1:s-inbox" || cs[0].Subject != "Subject sm1" || cs[0].Count != 1 {
		t.Fatalf("list of the shared inbox = %+v", cs)
	}
	var queried []string
	for _, sn := range f.Seen {
		calls, _ := sn.Body["methodCalls"].([]any)
		for _, c := range calls {
			if name, args := c.([]any)[0].(string), c.([]any)[1].(map[string]any); name == "Email/query" {
				queried = append(queried, args["accountId"].(string))
			}
		}
	}
	if len(queried) != 1 || queried[0] != "S1" {
		t.Errorf("Email/query was asked in %v, want the shared account only", queried)
	}
	// The personal inbox is unchanged by the share.
	own, err := s.List(ctx, "2", mail.Filter(""), 0, 25)
	if err != nil || len(own) != 1 || own[0].ID != "t1" {
		t.Errorf("own inbox = %+v, %v", own, err)
	}
	// A folder of an account the session does not list is not a folder.
	none, err := s.List(ctx, "ZZ:s-inbox", mail.Filter(""), 0, 25)
	if err != nil || len(none) != 0 {
		t.Errorf("a stranger's folder = %+v, %v", none, err)
	}
}

func TestAMessageOfASharedAccountIsOpenedAndDownloadedThere(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 5, 2)}
	share(f)
	m, err := s.Message(ctx, "S1:sm1")
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "S1:sm1" || m.ConvID != "S1:st1" || m.FolderID != "S1:s-inbox" {
		t.Errorf("message = %q %q %q", m.ID, m.ConvID, m.FolderID)
	}
	th, err := s.Thread(ctx, "S1:st1", "S1:s-inbox")
	if err != nil || th.ID != "S1:st1" || len(th.Messages) != 1 || th.Messages[0].ID != "S1:sm1" {
		t.Fatalf("thread = %+v, %v", th, err)
	}
	b, err := s.AttachmentBlob(ctx, "S1:sm1", "2")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(b.Body)
	b.Body.Close()
	if string(body) != "%PDF shared" || !strings.HasPrefix(f.Downloads[len(f.Downloads)-1], "/jmap/download/S1/sb-pdf/plan.pdf") {
		t.Errorf("attachment = %q from %v", body, f.Downloads)
	}
	o, err := s.Original(ctx, "S1:sm1")
	if err != nil {
		t.Fatal(err)
	}
	o.Body.Close()
	// What the session does not list is not found, and an identifier that is not one is not found either.
	for _, id := range []string{"ZZ:sm1", "S1:nothing", ":sm1", "S1:"} {
		if _, err := s.Message(ctx, id); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("Message(%q) = %v", id, err)
		}
	}
	// A stranger's account is never named in a call: the front answers before the core.
	for _, sn := range f.Seen {
		if strings.Contains(string(sn.Path), "ZZ") {
			t.Errorf("the core was asked %s", sn.Path)
		}
		calls, _ := sn.Body["methodCalls"].([]any)
		for _, c := range calls {
			if c.([]any)[1].(map[string]any)["accountId"] == "ZZ" {
				t.Errorf("a call named the account ZZ")
			}
		}
	}
	if _, err := s.Original(ctx, "ZZ:sm1"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("Original of a stranger's = %v", err)
	}
}

// unsubscribed adds Carol's account: it shares two folders with the token, which is subscribed to neither, and one
// folder it cannot read.
func unsubscribed(f *fakeCore) {
	open := func(b map[string]any) map[string]any {
		b["isSubscribed"] = false
		b["myRights"] = map[string]bool{"mayReadItems": true, "mayAddItems": true}
		return b
	}
	hidden := box("c-secret", "Secret", nil, "", 3, 0, 0)
	hidden["isSubscribed"] = false
	hidden["myRights"] = map[string]bool{}
	f.Shared["S2"] = &fakeShare{Name: "carol@example.org", Mailboxes: []map[string]any{
		open(box("c-pro", "Pro", nil, "", 1, 4, 1)), open(box("c-pro-a", "2026", ptr("c-pro"), "", 1, 1, 0)), hidden}}
}

func TestSharesNotYetSubscribedAreListedAndSubscribed(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 5, 2)}
	bob := share(f)
	bob.Mailboxes = append(bob.Mailboxes, func() map[string]any {
		b := box("s-extra", "Extra", nil, "", 2, 0, 0)
		b["isSubscribed"] = false
		return b
	}())
	unsubscribed(f)

	// The folders show what is subscribed to, nothing of Carol's, and not Bob's Extra.
	names := func() string {
		fs, err := s.Folders(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, fo := range fs {
			if fo.Share {
				out = append(out, fo.ID)
			}
		}
		return strings.Join(out, " ")
	}
	if got, want := names(), "S1:s-inbox S1:s-sub"; got != want {
		t.Errorf("shared folders = %q, want %q", got, want)
	}
	all, err := s.SharesReceived(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range all {
		got = append(got, p.IDOwner+"/"+p.IDFolder+" "+p.Path+" "+p.Rights+" "+p.Owner+" mounted="+map[bool]string{true: "y", false: "n"}[p.Mounted])
	}
	want := []string{
		"S1/s-inbox /Inbox r bob@example.org mounted=y", "S1/s-sub /Inbox/Plans r bob@example.org mounted=y", "S1/s-extra /Extra rwidx bob@example.org mounted=n",
		"S2/c-pro /Pro ri carol@example.org mounted=n", "S2/c-pro-a /Pro/2026 ri carol@example.org mounted=n",
	}
	slices.Sort(got)
	slices.Sort(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") { // the folder Carol hides has no read right: it is not a share to show
		t.Errorf("shares received:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	only, err := s.SharesOf(ctx, "S2")
	if err != nil || len(only) != 2 || only[0].IDOwner != "S2" {
		t.Errorf("shares of S2 = %+v, %v", only, err)
	}
	if _, err := s.SharesOf(ctx, ""); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("shares of nobody = %v", err)
	}

	// Subscribing brings the folder with the others, and the session lists the account from then on.
	var p mail.ShareReceived
	for _, x := range only {
		if x.IDFolder == "c-pro" {
			p = x
		}
	}
	if err := s.Mount(ctx, p); err != nil {
		t.Fatal(err)
	}
	if got, want := names(), "S1:s-inbox S1:s-sub S2:c-pro"; got != want {
		t.Errorf("after the subscription = %q, want %q", got, want)
	}
	if err := s.Mount(ctx, mail.ShareReceived{IDOwner: "S1", IDFolder: "s-inbox", Mounted: true}); !errors.Is(err, mail.ErrExistsAlready) {
		t.Errorf("subscribing again = %v", err)
	}
	if err := s.Mount(ctx, mail.ShareReceived{IDOwner: "ZZ", IDFolder: "x"}); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a stranger's folder = %v", err)
	}
	if err := s.Mount(ctx, mail.ShareReceived{IDOwner: "S2", IDFolder: "nothing"}); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a folder that is not there = %v", err)
	}
	if err := s.Mount(ctx, mail.ShareReceived{IDOwner: "A1", IDFolder: "u-inbox"}); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("one's own folder = %v", err)
	}
}

// The core takes at most maxCallsInRequest calls in a request (64 by default): more accounts that share than that are read
// in several requests, none of them refused.
func TestManySharedAccountsAreReadInSeveralRequests(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 5, 2)}
	f.Shared = map[string]*fakeShare{}
	for i := 0; i < 70; i++ {
		id := fmt.Sprintf("S%03d", i)
		f.Shared[id] = &fakeShare{Name: fmt.Sprintf("owner%03d@example.org", i), Mailboxes: []map[string]any{box("in-"+id, "Inbox", nil, "inbox", 1, 1, 0)}}
	}
	folders, err := s.Folders(ctx)
	if err != nil {
		t.Fatalf("Folders with 70 shared accounts: %v", err)
	}
	n := 0
	for _, fo := range folders {
		if fo.Share {
			n++
		}
	}
	if n != 70 {
		t.Errorf("shared folders = %d, want 70", n)
	}
	// The same bound, lower: the session says it, and the front keeps to it.
	f.MaxCalls = 10
	s.forget("tok-a")
	s.sess.m = nil
	if _, err := s.Folders(ctx); err != nil {
		t.Errorf("Folders with a bound of 10 calls: %v", err)
	}
	all, err := s.SharesReceived(ctx)
	if err != nil || len(all) != 70 {
		t.Errorf("shares received with 70 accounts = %d, %v", len(all), err)
	}
}

// A directory longer than the core gives at once cannot be read for the shares received, and says so; one account's
// shares are read without it, so subscribing still works.
func TestALongDirectoryDoesNotStandInTheWayOfOneAccount(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 5, 2)}
	share(f)
	unsubscribed(f)
	f.MaxGet = 2 // the directory has the account, Bob and Carol: three
	if _, err := s.SharesReceived(ctx); !errors.Is(err, ErrTooManyPrincipals) {
		t.Errorf("shares received with a long directory = %v", err)
	}
	only, err := s.SharesOf(ctx, "S2")
	if err != nil || len(only) != 2 {
		t.Fatalf("shares of S2 = %+v, %v", only, err)
	}
	if err := s.Mount(ctx, only[0]); err != nil {
		t.Errorf("subscribing = %v", err)
	}
	// An account that shares nothing with this one is not found.
	if _, err := s.SharesOf(ctx, "S9"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("shares of a stranger = %v", err)
	}
}

// A call the core refuses in a shared account leaves the fake core's own account as it was (a defect of the fake that
// would have shown the shared account's mail to the calls that follow).
func TestARefusedCallInASharedAccountLeavesTheOwnAccountAlone(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 5, 2)}
	f.Emails = []map[string]any{email("m1", "t1", "u-inbox", "2026-12-01T10:00:00Z")}
	share(f)
	_, rs, err := s.api(ctx, []string{capCore, capMail}, call("Email/get", map[string]any{"accountId": "S1", "ids": []string{"sm1"}, "properties": []string{"nonsense"}}, "e"))
	if err != nil || decode(rs[0], "Email/get", &struct{}{}) == nil {
		t.Fatalf("the fake core did not refuse an unknown property: %v", err)
	}
	cs, err := s.List(ctx, "2", mail.Filter(""), 0, 25)
	if err != nil || len(cs) != 1 || cs[0].ID != "t1" {
		t.Errorf("own inbox after a refused call in a shared account = %+v, %v", cs, err)
	}
}
