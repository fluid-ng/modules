// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func box(id, name string, parent *string, role string, order, total, unread int) map[string]any {
	m := map[string]any{"id": id, "name": name, "parentId": nil, "role": nil, "sortOrder": order, "totalEmails": total,
		"unreadEmails": unread, "isSubscribed": true,
		"myRights": map[string]bool{"mayReadItems": true, "maySetSeen": true, "mayAddItems": true, "mayRemoveItems": true, "mayCreateChild": true}}
	if parent != nil {
		m["parentId"] = *parent
	}
	if role != "" {
		m["role"] = role
	}
	return m
}

func ptr(s string) *string { return &s }

func TestFoldersAreTheFrontsWithTheirSystemIdentifiers(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Mailboxes = []map[string]any{
		box("u-trash", "Trash", nil, "trash", 60, 4, 0),
		box("u-inbox", "Inbox", nil, "inbox", 10, 12, 3),
		box("u-sent", "Sent", nil, "sent", 30, 7, 0),
		box("u-work", "Work", nil, "", 100, 5, 2),
		box("u-work-a", "Alpha", ptr("u-work"), "", 1, 1, 0),
		box("u-sub", "Under the inbox", ptr("u-inbox"), "", 5, 2, 1),
		box("u-arch", "Archive", nil, "archive", 40, 9, 0),
	}
	folders, err := s.Folders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, fo := range folders {
		ids = append(ids, fo.ID)
	}
	want := []string{"2", "flag", "6", "5", "u-arch", "4", "3", "u-sub", "u-work", "u-work-a"}
	if len(ids) != len(want) {
		t.Fatalf("folders = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("folders = %v, want %v", ids, want)
		}
	}
	inbox := folders[0]
	if inbox.Icon != "inbox" || inbox.Unread != 3 || inbox.Count != 12 || inbox.Path != "/Inbox" || inbox.Rights == "" {
		t.Errorf("inbox = %+v", inbox)
	}
	// Junk has no folder at the core here: the front still names it, with no count.
	if junk := folders[5]; junk.ID != "4" || junk.Icon != "junk" || junk.Count != 0 {
		t.Errorf("junk = %+v", junk)
	}
	work, alpha := folders[8], folders[9]
	if work.Depth != 0 || alpha.Depth != 1 || alpha.Path != "/Work/Alpha" || alpha.Short != "Alpha" {
		t.Errorf("tree = %+v, %+v", work, alpha)
	}
	if sub := folders[7]; sub.Depth != 0 || sub.Path != "/Under the inbox" {
		t.Errorf("a subfolder of a system folder = %+v", sub)
	}
}

func TestTheFolderMapIsKeptForThePage(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 1, 0)}
	for range 3 {
		if _, err := s.Folders(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if f.Called["Mailbox/get"] != 1 {
		t.Errorf("Mailbox/get called %d times for three pages", f.Called["Mailbox/get"])
	}
	if got := countOf(f, "/jmap/session"); got != 1 {
		t.Errorf("the session was read %d times", got)
	}
}

func countOf(f *fakeCore, path string) int {
	n := 0
	for _, s := range f.Seen {
		if s.Path == path {
			n++
		}
	}
	return n
}

func TestTheSessionOfAnEndedTokenIsASessionEnded(t *testing.T) {
	s, _, ctx := loggedIn(t)
	other := mail.WithToken(ctx, wrap("tok-dead", time.Now().Add(time.Hour)))
	if _, err := s.Folders(other); !errors.Is(err, mail.ErrSession) {
		t.Fatalf("Folders with a token the core refuses = %v", err)
	}
	if _, err := s.Folders(mail.WithToken(context.Background(), "")); !errors.Is(err, mail.ErrSession) {
		t.Fatalf("Folders without a token = %v", err)
	}
}

func TestInfoAndIdentity(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Quota = []map[string]any{{"id": "mail", "resourceType": "octets", "used": 1500, "hardLimit": 10000}}
	f.Identities = []map[string]any{
		{"id": "x", "name": "Other", "email": "other@example.org", "htmlSignature": "<p>no</p>"},
		{"id": "i", "name": "Alice A", "email": "a@example.org", "htmlSignature": "<p>Alice</p>"},
	}
	info, err := s.Info(ctx)
	if err != nil || info.Used != 1500 || info.Quota != 10000 {
		t.Fatalf("Info = %+v, %v", info, err)
	}
	id, err := s.Identity(ctx)
	if err != nil || id.Account != "a@example.org" || id.Email != "a@example.org" || id.Name != "Alice A" || id.Signature != "<p>Alice</p>" {
		t.Fatalf("Identity = %+v, %v", id, err)
	}
	f.Quota = nil
	if info, _ = s.Info(ctx); info.Quota != 0 {
		t.Errorf("an account without a quota has a limit: %+v", info)
	}
}
