// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"errors"
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func (f *fakeCore) folder(id string) map[string]any {
	for _, b := range f.Mailboxes {
		if b["id"] == id {
			return b
		}
	}
	return nil
}

func foldersWorld(f *fakeCore) {
	f.Mailboxes = []map[string]any{
		box("u-inbox", "Inbox", nil, "inbox", 1, 2, 1), box("u-trash", "Trash", nil, "trash", 4, 1, 0),
		box("u-work", "Work", nil, "", 7, 3, 1), box("u-work-a", "Alpha", ptr("u-work"), "", 1, 1, 0),
		box("u-other", "Other", nil, "", 8, 0, 0),
	}
	f.Emails = []map[string]any{
		email("w1", "t1", "u-work", "2026-12-01T10:00:00Z", "$seen"),
		email("w2", "t2", "u-work", "2026-12-02T10:00:00Z"),
		email("w3", "t3", "u-work", "2026-12-03T10:00:00Z"),
		email("a1", "t4", "u-work-a", "2026-12-04T10:00:00Z"),
		email("i1", "t5", "u-inbox", "2026-12-05T10:00:00Z"),
		email("x1", "t6", "u-trash", "2026-12-06T10:00:00Z"),
	}
	f.email("w3")["mailboxIds"] = map[string]bool{"u-work": true, "u-other": true} // in two folders
}

func TestRenameCreateAndMoveAFolder(t *testing.T) {
	s, f, ctx := loggedIn(t)
	foldersWorld(f)
	if err := s.RenameFolder(ctx, "u-work", "  Jobs "); err != nil || f.folder("u-work")["name"] != "Jobs" {
		t.Fatalf("rename: %v %v", err, f.folder("u-work")["name"])
	}
	if err := s.RenameFolder(ctx, "u-work", "a/b"); !errors.Is(err, mail.ErrNameRefused) {
		t.Errorf("a name that is not one: %v", err)
	}
	if err := s.RenameFolder(ctx, "u-work", "Other"); !errors.Is(err, mail.ErrExistsAlready) {
		t.Errorf("a name taken: %v", err)
	}
	if err := s.RenameFolder(ctx, "2", "Mail"); !errors.Is(err, mail.ErrRefused) {
		t.Errorf("a folder with a role: %v", err)
	}
	if err := s.RenameFolder(ctx, "u-nowhere", "X"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a folder that is not there: %v", err)
	}

	if err := s.CreateFolder(ctx, "Plans", "u-work", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateFolder(ctx, "Top", "", "message"); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateFolder(ctx, "Top", "", ""); !errors.Is(err, mail.ErrExistsAlready) {
		t.Errorf("a folder made twice: %v", err)
	}
	if err := s.CreateFolder(ctx, "X", "u-nowhere", ""); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("under a folder that is not there: %v", err)
	}
	if err := s.CreateFolder(ctx, " ", "", ""); !errors.Is(err, mail.ErrNameRefused) {
		t.Errorf("without a name: %v", err)
	}

	if err := s.MoveFolder(ctx, "u-other", "u-work-a"); err != nil || f.folder("u-other")["parentId"] != "u-work-a" {
		t.Fatalf("move: %v %v", err, f.folder("u-other")["parentId"])
	}
	if err := s.MoveFolder(ctx, "u-work", "u-other"); !errors.Is(err, mail.ErrRefused) {
		t.Errorf("a folder under itself: %v", err)
	}
	if err := s.MoveFolder(ctx, "u-other", ""); err != nil || f.folder("u-other")["parentId"] != nil {
		t.Errorf("to the top: %v %v", err, f.folder("u-other")["parentId"])
	}
}

// A name a neighbour has is said from the folders the front has read, without asking the core.
func TestANameTakenIsSaidBeforeTheCoreIsAsked(t *testing.T) {
	s, f, ctx := loggedIn(t)
	foldersWorld(f)
	if _, err := s.Folders(ctx); err != nil {
		t.Fatal(err)
	}
	before := f.Called["Mailbox/set"]
	if err := s.RenameFolder(ctx, "u-work", "Other"); !errors.Is(err, mail.ErrExistsAlready) {
		t.Errorf("rename: %v", err)
	}
	if err := s.CreateFolder(ctx, "Work", "", ""); !errors.Is(err, mail.ErrExistsAlready) {
		t.Errorf("create: %v", err)
	}
	// The inbox at the top is the one name without case; the core's other names are as written.
	if err := s.CreateFolder(ctx, "inbox", "", ""); !errors.Is(err, mail.ErrExistsAlready) {
		t.Errorf("inbox at the top: %v", err)
	}
	f.folder("u-work-a")["name"] = "Work" // moved to the top, where Work is
	stale(t, s, ctx)
	if err := s.MoveFolder(ctx, "u-work-a", ""); !errors.Is(err, mail.ErrExistsAlready) {
		t.Errorf("move: %v", err)
	}
	if f.Called["Mailbox/set"] != before {
		t.Errorf("the core was asked %d times", f.Called["Mailbox/set"]-before)
	}
	// « work » beside « Work » is a name of its own, for the core and for IMAP: it is made, and « inbox » under a folder too.
	if err := s.CreateFolder(ctx, "work", "", ""); err != nil || len(f.Mailboxes) != 6 {
		t.Errorf("work beside Work: %v (%d folders)", err, len(f.Mailboxes))
	}
	if err := s.CreateFolder(ctx, "inbox", "u-other", ""); err != nil {
		t.Errorf("inbox under a folder: %v", err)
	}
	// A folder made since the folders were read: the core's own refusal says it.
	if _, err := s.Folders(ctx); err != nil {
		t.Fatal(err)
	}
	f.Mailboxes = append(f.Mailboxes, box("u-late", "Late", nil, "", 9, 0, 0))
	if err := s.CreateFolder(ctx, "Late", "", ""); !errors.Is(err, mail.ErrExistsAlready) {
		t.Errorf("a name taken in the meantime: %v", err)
	}
}

// A folder removed with the folders under it goes in pieces of what the core takes, the deepest first.
func TestFoldersRemovedWithTheirSubfoldersGoInPieces(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 0, 0), box("c0", "C0", nil, "", 2, 0, 0)}
	parent := "c0"
	for _, id := range []string{"c1", "c2", "c3", "c4"} {
		f.Mailboxes = append(f.Mailboxes, box(id, id, ptr(parent), "", 1, 0, 0))
		parent = id
	}
	f.MaxSet = 2
	if err := s.ActFolder(ctx, "c0", mail.FolderDestroy); err != nil {
		t.Fatal(err)
	}
	if len(f.Mailboxes) != 1 || f.Called["Mailbox/set"] != 3 { // five folders: 2 + 2 + 1
		t.Errorf("folders = %v, Mailbox/set called %d times", f.Mailboxes, f.Called["Mailbox/set"])
	}
}

func TestTrashRestoreAndDestroyAFolder(t *testing.T) {
	s, f, ctx := loggedIn(t)
	foldersWorld(f)
	if err := s.ActFolder(ctx, "u-work", mail.FolderTrash); err != nil || f.folder("u-work")["parentId"] != "u-trash" {
		t.Fatalf("trash: %v %v", err, f.folder("u-work")["parentId"])
	}
	if err := s.ActFolder(ctx, "u-work", mail.FolderRestore); err != nil || f.folder("u-work")["parentId"] != nil {
		t.Fatalf("restore: %v %v", err, f.folder("u-work")["parentId"])
	}
	for _, op := range []mail.OpFolder{mail.FolderTrash, mail.FolderRestore, mail.FolderDestroy, mail.FolderRemove} {
		if err := s.ActFolder(ctx, "2", op); !errors.Is(err, mail.ErrRefused) {
			t.Errorf("%s on the inbox: %v", op, err)
		}
	}
	if err := s.ActFolder(ctx, "u-work", mail.RestoreToFiles); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("to the files: %v", err)
	}
	if err := s.ActFolder(ctx, "u-work", mail.FolderRemove); !errors.Is(err, mail.ErrRefused) {
		t.Errorf("a folder of one's own taken off the list: %v", err)
	}
	// For good: the folder, the folders under it, and the messages only they hold; w3 is in another folder too.
	if err := s.ActFolder(ctx, "u-work", mail.FolderDestroy); err != nil {
		t.Fatal(err)
	}
	if f.folder("u-work") != nil || f.folder("u-work-a") != nil || f.folder("u-other") == nil {
		t.Errorf("folders left: %v", f.Mailboxes)
	}
	same(t, "destroy", f.where("w1", "w2", "w3", "a1", "i1"), map[string]string{"w1": "gone", "w2": "gone", "a1": "gone", "w3": "u-other ", "i1": "u-inbox "})
}

func TestEmptyAFolderKeepsItsSubfoldersButTheTrashLosesItsFolders(t *testing.T) {
	s, f, ctx := loggedIn(t)
	foldersWorld(f)
	f.MaxSet, f.MaxGet = 2, 2 // pages of two
	if err := s.ActFolder(ctx, "u-work", mail.FolderEmpty); err != nil {
		t.Fatal(err)
	}
	same(t, "empty", f.where("w1", "w2", "w3", "a1"), map[string]string{"w1": "gone", "w2": "gone", "w3": "u-other ", "a1": "u-work-a "})
	if f.folder("u-work-a") == nil {
		t.Error("a subfolder went with the content")
	}
	// The trash: its messages and the folders filed in it.
	if err := s.ActFolder(ctx, "u-work-a", mail.FolderTrash); err != nil {
		t.Fatal(err)
	}
	if err := s.ActFolder(ctx, "3", mail.FolderEmpty); err != nil {
		t.Fatal(err)
	}
	if f.folder("u-work-a") != nil || f.email("a1") != nil || f.email("x1") != nil || f.folder("u-trash") == nil {
		t.Errorf("trash not emptied: %v", f.Mailboxes)
	}
	if f.email("i1") == nil {
		t.Error("the inbox was emptied with the trash")
	}
}

func TestMarkAFolderRead(t *testing.T) {
	s, f, ctx := loggedIn(t)
	foldersWorld(f)
	f.MaxSet, f.MaxGet = 1, 1
	if err := s.MarkRead(ctx, "u-work"); err != nil {
		t.Fatal(err)
	}
	same(t, "read", f.where("w1", "w2", "w3", "a1", "i1"), map[string]string{
		"w1": "u-work $seen", "w2": "u-work $seen", "w3": "u-other,u-work $seen", "a1": "u-work-a ", "i1": "u-inbox "})
	// A core that says it set the keyword and does not: the same first message again ends it.
	f.email("w1")["keywords"] = map[string]bool{}
	f.Methods = map[string]func(map[string]any) any{"Email/set": func(a map[string]any) any {
		return map[string]any{"accountId": a["accountId"], "oldState": "s", "newState": "s", "updated": map[string]any{}, "notUpdated": map[string]any{}}
	}}
	f.MaxSet, f.MaxGet = 500, 500
	if err := s.MarkRead(ctx, "u-work"); !errors.Is(err, mail.ErrRefused) {
		t.Errorf("a mark that does not take: %v", err)
	}
	if err := s.MarkRead(ctx, "flag"); err == nil {
		t.Error("a folder that is not one was marked read")
	}
}

// A share leaves the list of the folders without being touched at its owner.
func TestAShareTakenOffTheListIsUnsubscribed(t *testing.T) {
	s, f, ctx := loggedIn(t)
	foldersWorld(f)
	sh := share(f)
	if err := s.ActFolder(ctx, "S1:s-sub", mail.FolderRemove); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(sh.Mailboxes, func(b map[string]any) bool { return b["id"] == "s-sub" })
	if i < 0 || sh.Mailboxes[i]["isSubscribed"] != false {
		t.Errorf("the share = %v", sh.Mailboxes)
	}
	if len(sh.Emails) != 1 {
		t.Error("the owner's messages were touched")
	}
}
