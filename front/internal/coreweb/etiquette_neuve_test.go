// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// A label or a folder another client has just made is not in the folders this connection kept for folderTTL. A call that names it reads the
// core once more before it refuses; a call that finds what it asks reads nothing more.

// A rule that wears a label made elsewhere a moment ago is saved, and read back with the label's name.
func TestARuleWithALabelMadeElsewhereJustNowIsSaved(t *testing.T) {
	s, f, ctx := rulesStore(t)
	if _, err := s.Rules(ctx, mail.Incoming); err != nil { // the connection has read the folders and labels
		t.Fatal(err)
	}
	f.Tags = append(f.Tags, aTag("projet35", "Projet 35", "", true)) // made by another client, after
	r := aRule("Projet", "")
	r.Tag = "Projet 35"
	if err := s.SaveRule(ctx, mail.Incoming, "", r); err != nil {
		t.Fatalf("SaveRule = %v: the label exists at the core", err)
	}
	if got, err := s.Rules(ctx, mail.Incoming); err != nil || len(got) != 1 || got[0].Tag != "Projet 35" {
		t.Errorf("Rules = %+v, %v", got, err)
	}
	// A label that is not anywhere is still refused.
	r.Name, r.Tag = "Autre", "Absente"
	if err := s.SaveRule(ctx, mail.Incoming, "", r); err == nil || !strings.Contains(err.Error(), "label no longer exists") {
		t.Errorf("a label that is not: %v", err)
	}
}

// A rule written elsewhere with a label made elsewhere is shown with the label's name, not its keyword.
func TestARuleListedWithALabelMadeElsewhereJustNowShowsItsName(t *testing.T) {
	s, f, ctx := rulesStore(t)
	r := aRule("Planifie", "")
	r.Tag = "Planning"
	if err := s.SaveRule(ctx, mail.Incoming, "", r); err != nil {
		t.Fatal(err)
	}
	f.Tags = append(f.Tags, aTag("projet35", "Projet 35", "", true))
	for _, sc := range f.Sieve {
		f.Blobs[sc.Blob] = strings.ReplaceAll(f.Blobs[sc.Blob], `"planning"`, `"projet35"`)
	}
	got, err := s.Rules(ctx, mail.Incoming)
	if err != nil || len(got) != 1 || got[0].Tag != "Projet 35" {
		t.Errorf("Rules = %+v, %v", got, err)
	}
}

// A label put on a conversation, and a conversation moved to a folder made elsewhere a moment ago.
func TestALabelAndAFolderMadeElsewhereJustNowAreFound(t *testing.T) {
	s, f, ctx := loggedIn(t)
	tagsWorld(f)
	if _, _, err := s.mailboxes(ctx); err != nil { // the kept map
		t.Fatal(err)
	}
	f.Tags = append(f.Tags, aTag("projet35", "Projet 35", "", true))
	if err := s.Act(ctx, "t1", mail.ApplyTag, "Projet 35"); err != nil {
		t.Errorf("ApplyTag = %v: the label exists at the core", err)
	}
	// Every action empties the kept folders (a gesture changes their counts): read them again, then let another client make a folder.
	if _, _, err := s.mailboxes(ctx); err != nil {
		t.Fatal(err)
	}
	f.Mailboxes = append(f.Mailboxes, box("u-new", "Nouveau", nil, "", 8, 0, 0))
	if err := s.Act(ctx, "t1", mail.Move, "u-new"); err != nil {
		t.Errorf("Move = %v: the folder exists at the core", err)
	}
	if err := s.Act(ctx, "t1", mail.ApplyTag, "Encore absente"); err == nil {
		t.Error("a label that is nowhere is taken")
	}
}

// The list of folders of a call that asks for a fresh read has the folder another client has just made; the other calls keep their twenty
// seconds, and the fresh read is for the first listing only.
func TestTheFoldersOfAFreshReadHoldAFolderMadeElsewhereJustNow(t *testing.T) {
	s, f, ctx := loggedIn(t)
	tagsWorld(f)
	names := func(c context.Context) []string {
		l, err := s.Folders(c)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, d := range l {
			out = append(out, d.Name)
		}
		return out
	}
	names(ctx) // the kept map
	f.Mailboxes = append(f.Mailboxes, box("u-new", "Nouveau", nil, "", 8, 0, 0))
	if slices.Contains(names(ctx), "Nouveau") {
		t.Fatal("the list shows a folder made after the read it kept: the cache is gone")
	}
	fresh := mail.WithFreshFolders(ctx)
	if !slices.Contains(names(fresh), "Nouveau") {
		t.Error("a fresh read does not show the folder made elsewhere")
	}
	reads := f.Called["Mailbox/get"]
	names(fresh) // the second listing of the same request takes what the first read
	if f.Called["Mailbox/get"] != reads {
		t.Error("the same request reads the folders twice")
	}
}

// A folder made elsewhere a moment ago is renamed: its name is not in the folders the connection kept, and the core knows it.
func TestAFolderMadeElsewhereJustNowIsRenamed(t *testing.T) {
	s, f, ctx := loggedIn(t)
	tagsWorld(f)
	if _, _, err := s.mailboxes(ctx); err != nil {
		t.Fatal(err)
	}
	f.Mailboxes = append(f.Mailboxes, box("u-new", "Nouveau", nil, "", 8, 0, 0))
	if err := s.RenameFolder(ctx, "u-new", "Renommé"); err != nil {
		t.Fatalf("RenameFolder = %v: the folder exists at the core", err)
	}
	if err := s.RenameFolder(ctx, "u-nowhere", "X"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a folder that is nowhere: %v", err)
	}
}
