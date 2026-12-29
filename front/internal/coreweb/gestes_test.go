// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// A mailbox with the usual folders and a conversation t1 of four messages: one in the inbox (read), one new in the inbox,
// a copy in sent mail and a draft; plus one in the trash.
func gestesWorld(f *fakeCore) {
	f.Mailboxes = []map[string]any{
		box("u-inbox", "Inbox", nil, "inbox", 1, 2, 1), box("u-sent", "Sent", nil, "sent", 2, 1, 0),
		box("u-drafts", "Drafts", nil, "drafts", 3, 1, 0), box("u-trash", "Trash", nil, "trash", 4, 1, 0),
		box("u-junk", "Junk", nil, "junk", 5, 0, 0), box("u-arch", "Archive", nil, "archive", 6, 0, 0),
		box("u-work", "Work", nil, "", 7, 0, 0),
	}
	f.Emails = []map[string]any{
		email("m1", "t1", "u-inbox", "2026-12-01T10:00:00Z", "$seen"),
		email("m2", "t1", "u-inbox", "2026-12-02T10:00:00Z"),
		email("m3", "t1", "u-sent", "2026-12-03T10:00:00Z", "$seen"),
		email("m4", "t1", "u-drafts", "2026-12-04T10:00:00Z", "$draft", "$seen"),
		email("m5", "t1", "u-trash", "2026-12-05T10:00:00Z", "$seen"),
		email("m6", "t2", "u-inbox", "2026-12-06T10:00:00Z"),
	}
}

// stale makes the front read the folders again, after a test changed them behind its back.
func stale(t *testing.T, s *Store, ctx context.Context) {
	t.Helper()
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	j.staleFolders()
}

func (f *fakeCore) email(id string) map[string]any {
	for _, e := range f.Emails {
		if e["id"] == id {
			return e
		}
	}
	return nil
}

// where lists the folders and the keywords of the messages, to compare with what a gesture should leave.
func (f *fakeCore) where(ids ...string) map[string]string {
	out := map[string]string{}
	for _, id := range ids {
		e := f.email(id)
		if e == nil {
			out[id] = "gone"
			continue
		}
		var s []string
		for b := range e["mailboxIds"].(map[string]bool) {
			s = append(s, b)
		}
		slices.Sort(s)
		var k []string
		for w := range e["keywords"].(map[string]bool) {
			k = append(k, w)
		}
		slices.Sort(k)
		out[id] = join(s) + " " + join(k)
	}
	return out
}

func join(s []string) string {
	r := ""
	for i, x := range s {
		if i > 0 {
			r += ","
		}
		r += x
	}
	return r
}

func same(t *testing.T, what string, got, want map[string]string) {
	t.Helper()
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s: %s is %q, want %q", what, id, got[id], w)
		}
	}
}

func TestReadAndFlagTouchEveryMessageOfTheConversation(t *testing.T) {
	s, f, ctx := loggedIn(t)
	gestesWorld(f)
	if err := s.Act(ctx, "t1", mail.Read, ""); err != nil {
		t.Fatal(err)
	}
	same(t, "read", f.where("m1", "m2", "m3", "m4", "m5", "m6"), map[string]string{
		"m1": "u-inbox $seen", "m2": "u-inbox $seen", "m3": "u-sent $seen", "m4": "u-drafts $draft,$seen", "m5": "u-trash $seen", "m6": "u-inbox "})
	if err := s.Act(ctx, "t1", mail.Unread, ""); err != nil {
		t.Fatal(err)
	}
	same(t, "unread", f.where("m1", "m2", "m4"), map[string]string{"m1": "u-inbox ", "m2": "u-inbox ", "m4": "u-drafts $draft"})
	if err := s.Act(ctx, "t1,t2", mail.Flag, ""); err != nil {
		t.Fatal(err)
	}
	same(t, "flag", f.where("m1", "m6"), map[string]string{"m1": "u-inbox $flagged", "m6": "u-inbox $flagged"})
	if err := s.Act(ctx, "t2", mail.Unflag, ""); err != nil {
		t.Fatal(err)
	}
	same(t, "unflag", f.where("m1", "m6"), map[string]string{"m1": "u-inbox $flagged", "m6": "u-inbox "})
}

// ConvAction leaves a conversation's own sent copy and its drafts where they are (tcon « -ds »).
func TestTrashLeavesTheSentCopyAndTheDraftsOfTheConversation(t *testing.T) {
	s, f, ctx := loggedIn(t)
	gestesWorld(f)
	if err := s.Act(ctx, "t1", mail.Trash, ""); err != nil {
		t.Fatal(err)
	}
	same(t, "trash", f.where("m1", "m2", "m3", "m4", "m5", "m6"), map[string]string{
		"m1": "u-trash $seen", "m2": "u-trash ", "m3": "u-sent $seen", "m4": "u-drafts $draft,$seen", "m5": "u-trash $seen", "m6": "u-inbox "})
	// One request to read the conversation, one to change it: the message already in the trash is not sent again.
	if n := f.Called["Email/set"]; n != 1 {
		t.Errorf("Email/set called %d times", n)
	}
	last := f.Seen[len(f.Seen)-1].Body["methodCalls"].([]any)[0].([]any)
	up := last[1].(map[string]any)["update"].(map[string]any)
	if len(up) != 2 || up["m1"] == nil || up["m2"] == nil {
		t.Errorf("the patches = %v", up)
	}
}

func TestTheMessageNamedGoesWhereverItIsInTheListByMessage(t *testing.T) {
	s, f, ctx := loggedIn(t)
	gestesWorld(f)
	byMessage := mail.WithMessages(ctx, true)
	if err := s.Act(byMessage, "m3", mail.Trash, ""); err != nil {
		t.Fatal(err)
	}
	same(t, "sent message", f.where("m3", "m1"), map[string]string{"m3": "u-trash $seen", "m1": "u-inbox $seen"})
	if err := s.TrashMessage(ctx, "m4"); err != nil {
		t.Fatal(err)
	}
	if err := s.Abandon(ctx, "m6"); err != nil {
		t.Fatal(err)
	}
	same(t, "draft", f.where("m4", "m2", "m6"), map[string]string{"m4": "u-trash $draft,$seen", "m2": "u-inbox ", "m6": "u-trash "})
}

func TestMoveAndArchiveAreWhatTheConversationHasLive(t *testing.T) {
	s, f, ctx := loggedIn(t)
	gestesWorld(f)
	if err := s.Act(ctx, "t1", mail.Move, "u-work"); err != nil {
		t.Fatal(err)
	}
	same(t, "move", f.where("m1", "m2", "m3", "m4", "m5"), map[string]string{
		"m1": "u-work $seen", "m2": "u-work ", "m3": "u-sent $seen", "m4": "u-drafts $draft,$seen", "m5": "u-trash $seen"})
	if err := s.Act(ctx, "t2", mail.Archive, ""); err != nil {
		t.Fatal(err)
	}
	same(t, "archive", f.where("m6"), map[string]string{"m6": "u-arch "})
	// A folder that is not the account's own, or not there, is not found; no archive folder says so.
	if err := s.Act(ctx, "t2", mail.Move, "nowhere"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("move to nowhere: %v", err)
	}
	f.Mailboxes = slices.DeleteFunc(f.Mailboxes, func(b map[string]any) bool { return b["role"] == "archive" })
	stale(t, s, ctx)
	// The account has no archive folder: the first archiving makes it (and only once), with the role.
	if err := s.Act(ctx, "t2", mail.Archive, ""); err != nil {
		t.Fatalf("archive without a folder: %v", err)
	}
	made := slices.IndexFunc(f.Mailboxes, func(b map[string]any) bool { return b["role"] == "archive" })
	if made < 0 || f.Mailboxes[made]["name"] != "Archive" {
		t.Fatalf("no folder with the archive role was made: %v", f.Mailboxes)
	}
	if err := s.Act(ctx, "t1", mail.Archive, ""); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, b := range f.Mailboxes {
		if b["role"] == "archive" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d folders with the archive role after two archivings", n)
	}
}

func TestTheArchiveFolderTakesAnotherNameWhenOneHasItAlready(t *testing.T) {
	s, f, ctx := loggedIn(t)
	gestesWorld(f)
	f.Mailboxes = slices.DeleteFunc(f.Mailboxes, func(b map[string]any) bool { return b["role"] == "archive" })
	f.Mailboxes = append(f.Mailboxes, box("u-mine", "Archive", nil, "", 20, 0, 0))
	stale(t, s, ctx)
	if err := s.Act(ctx, "t2", mail.Archive, ""); err != nil {
		t.Fatal(err)
	}
	for _, b := range f.Mailboxes {
		if b["role"] == "archive" && b["name"] == "Archives" {
			return
		}
	}
	t.Errorf("no « Archives » folder with the role: %v", f.Mailboxes)
}

func TestSpamTeachesTheFilterAndNotSpamPutsBackInTheInbox(t *testing.T) {
	s, f, ctx := loggedIn(t)
	gestesWorld(f)
	if err := s.Act(ctx, "t2", mail.Spam, ""); err != nil {
		t.Fatal(err)
	}
	same(t, "spam", f.where("m6"), map[string]string{"m6": "u-junk $junk"})
	if err := s.Act(ctx, "t2", mail.NotSpam, ""); err != nil {
		t.Fatal(err)
	}
	same(t, "not spam", f.where("m6"), map[string]string{"m6": "u-inbox $notjunk"})
}

// Put back is Zimbra's: the conversation but its drafts and its sent mail goes to the folder, from the trash, from where it was archived
// or moved. (It once moved only what was in the trash or in junk, and the undo of an archiving said nothing and did nothing.)
func TestRestoreBringsBackTheConversationButItsDraftsAndSentMail(t *testing.T) {
	s, f, ctx := loggedIn(t)
	gestesWorld(f)
	if err := s.Act(ctx, "t1", mail.Restore, "u-work"); err != nil {
		t.Fatal(err)
	}
	same(t, "restore", f.where("m1", "m2", "m3", "m4", "m5"), map[string]string{"m1": "u-work $seen", "m2": "u-work ", "m3": "u-sent $seen",
		"m4": "u-drafts $draft,$seen", "m5": "u-work $seen"})
}

// The undo of each gesture puts the conversation back in the folder it came from, from the inbox and from a folder that has the core's UUID, and
// from a search, one folder after the other.
func TestTheUndoPutsBackWhatTheGestureMoved(t *testing.T) {
	const uuid = "82294651-7bb1-4501-831e-c0dfa80760ef"
	s, f, ctx := loggedIn(t)
	gestesWorld(f)
	f.Mailboxes = append(f.Mailboxes, box(uuid, "Perso", nil, "", 8, 1, 0))
	f.Emails = append(f.Emails, email("m7", "t3", uuid, "2026-12-07T10:00:00Z", "$seen"))
	stale(t, s, ctx)
	for _, c := range []struct {
		do   mail.Action
		from string // the folder the gesture started from, by the front's identifier
		conv string
		msg  string
		want string
	}{
		{mail.Archive, "2", "t2", "m6", "u-inbox "}, {mail.Move, "2", "t2", "m6", "u-inbox "}, {mail.Trash, "2", "t2", "m6", "u-inbox "},
		{mail.Archive, uuid, "t3", "m7", uuid + " $seen"}, {mail.Move, uuid, "t3", "m7", uuid + " $seen"}, {mail.Trash, uuid, "t3", "m7", uuid + " $seen"},
	} {
		target := ""
		if c.do == mail.Move {
			target = "u-work"
		}
		if err := s.Act(ctx, c.conv, c.do, target); err != nil {
			t.Fatalf("%s: %v", c.do, err)
		}
		if got := f.where(c.msg)[c.msg]; got == c.want {
			t.Fatalf("%s did not move %s: %q", c.do, c.msg, got)
		}
		if err := s.Act(ctx, c.conv, mail.Restore, c.from); err != nil {
			t.Fatalf("undo %s: %v", c.do, err)
		}
		same(t, "undo of "+string(c.do)+" from "+c.from, f.where(c.msg), map[string]string{c.msg: c.want})
	}
	// From a search of two folders: each conversation goes back to the folder its row gave.
	for _, conv := range []string{"t2", "t3"} {
		if err := s.Act(ctx, conv, mail.Archive, ""); err != nil {
			t.Fatal(err)
		}
	}
	for conv, from := range map[string]string{"t2": "2", "t3": uuid} {
		if err := s.Act(ctx, conv, mail.Restore, from); err != nil {
			t.Fatal(err)
		}
	}
	same(t, "search", f.where("m6", "m7"), map[string]string{"m6": "u-inbox ", "m7": uuid + " $seen"})
}

// What the undo takes out of junk is no longer marked as junk, as it was before it was put there.
func TestTheUndoOfJunkTakesTheMarkAway(t *testing.T) {
	s, f, ctx := loggedIn(t)
	gestesWorld(f)
	if err := s.Act(ctx, "t2", mail.Spam, ""); err != nil {
		t.Fatal(err)
	}
	same(t, "spam", f.where("m6"), map[string]string{"m6": "u-junk $junk"})
	if err := s.Act(ctx, "t2", mail.Restore, "2"); err != nil {
		t.Fatal(err)
	}
	same(t, "undo", f.where("m6"), map[string]string{"m6": "u-inbox "})
}

// A destruction reaches only the trash, whatever the conversation or the browser says.
func TestDestroyOnlyReachesWhatIsInTheTrash(t *testing.T) {
	s, f, ctx := loggedIn(t)
	gestesWorld(f)
	if err := s.Act(ctx, "t1", mail.Destroy, ""); err != nil {
		t.Fatal(err)
	}
	same(t, "destroy", f.where("m1", "m3", "m4", "m5"), map[string]string{"m1": "u-inbox $seen", "m3": "u-sent $seen", "m4": "u-drafts $draft,$seen", "m5": "gone"})
	before := f.Called["Email/set"]
	// Nothing in the trash: nothing is destroyed, and the front says it offers nothing there.
	if err := s.Act(ctx, "t2", mail.Destroy, ""); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("a destruction with nothing in the trash: %v", err)
	}
	if f.Called["Email/set"] != before || f.email("m6") == nil {
		t.Error("what is not in the trash was destroyed, or asked")
	}
	if err := s.Act(mail.WithMessages(ctx, true), "m1", mail.Destroy, ""); !errors.Is(err, mail.ErrNotOffered) || f.email("m1") == nil {
		t.Errorf("a message of the inbox destroyed by message: %v", err)
	}
	// Several conversations, one with nothing in the trash: the others are destroyed, no error.
	f.email("m6")["mailboxIds"] = map[string]bool{"u-trash": true}
	if err := s.Act(ctx, "t1,t2", mail.Destroy, ""); err != nil || f.email("m6") != nil {
		t.Errorf("t1 had nothing, t2 had: %v", err)
	}
}

func TestLabelsAndUnknownActionsAreNotOffered(t *testing.T) {
	s, f, ctx := loggedIn(t)
	gestesWorld(f)
	for _, a := range []mail.Action{mail.ApplyTag, mail.RemoveTag, mail.Action("explode")} {
		if err := s.Act(ctx, "t1", a, "x"); !errors.Is(err, mail.ErrNotOffered) {
			t.Errorf("%s: %v", a, err)
		}
	}
	if f.Called["Email/set"] != 0 {
		t.Error("a call was made for an action not offered")
	}
}

// What the core refuses is what the front says: a message that is not there, a folder the account may not take mail
// out of (a shared one, read only), a conversation that is not there.
func TestWhatTheCoreRefusesIsSaid(t *testing.T) {
	s, f, ctx := loggedIn(t)
	gestesWorld(f)
	if err := s.Act(ctx, "t9", mail.Read, ""); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a conversation that is not there: %v", err)
	}
	f.Mailboxes[0]["myRights"] = map[string]bool{"mayReadItems": true, "mayRemoveItems": false}
	stale(t, s, ctx)
	if err := s.Act(ctx, "t2", mail.Trash, ""); !errors.Is(err, mail.ErrRefused) {
		t.Errorf("a folder it may not take mail out of: %v", err)
	}
	if f.where("m6")["m6"] != "u-inbox " {
		t.Error("a refused message moved")
	}
}

// The core's own refusals, as the fake plays them: they come out as the core's method error, with its type.
func TestTheCoreRefusalsOfASetKeepTheirType(t *testing.T) {
	s, f, ctx := loggedIn(t)
	gestesWorld(f)
	j, _, err := s.mailboxes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	bad := func(patch map[string]any) error {
		return s.setEmails(ctx, j, "", map[string]map[string]any{"m6": patch}, nil)
	}
	var me *MethodError
	for name, patch := range map[string]map[string]any{
		"invalidProperties": {"keywords/has space": true},
		"unknownProperty":   {"subject": "x"},
		"lastFolder":        {"mailboxIds": map[string]bool{}},
		"unknownFolder":     {"mailboxIds": map[string]bool{"nowhere": true}},
	} {
		if err := bad(patch); !errors.As(err, &me) || me.Type != "invalidProperties" {
			t.Errorf("%s: %v", name, err)
		}
	}
	many := map[string]bool{}
	for i := range 129 {
		many["k"+strconv.Itoa(i)] = true
	}
	if err := bad(map[string]any{"keywords": many}); !errors.As(err, &me) || me.Type != "tooManyKeywords" {
		t.Errorf("129 keywords: %v", err)
	}
	// ifInState that is not the account's: the whole call fails.
	_, rs, err := s.api(ctx, []string{capCore, capMail}, call("Email/set", map[string]any{"accountId": "A1", "ifInState": "old",
		"update": map[string]any{"m6": map[string]any{"keywords/$seen": true}}}, "u"))
	if err != nil {
		t.Fatal(err)
	}
	if err := decode(rs[0], "Email/set", &struct{}{}); !errors.As(err, &me) || me.Type != "stateMismatch" {
		t.Errorf("stateMismatch: %v", err)
	}
	if f.where("m6")["m6"] != "u-inbox " {
		t.Error("a refused patch changed the message")
	}
}

// More Emails than the core takes in one set go in several calls.
func TestTheSetGoesInPiecesOfWhatTheCoreTakes(t *testing.T) {
	s, f, ctx := loggedIn(t)
	gestesWorld(f)
	f.MaxSet = 2
	if err := s.Act(ctx, "t1", mail.Read, ""); err != nil {
		t.Fatal(err)
	}
	if n := f.Called["Email/set"]; n != 3 { // five messages: 2 + 2 + 1
		t.Errorf("Email/set called %d times for 5 messages at 2 a time", n)
	}
	same(t, "read", f.where("m2", "m5"), map[string]string{"m2": "u-inbox $seen", "m5": "u-trash $seen"})
}

// Another call made the folder between the front reading the folders and the archiving: the core refuses the role, and the mail goes
// to the folder that is there, which is not made twice.
func TestTheArchiveFolderMadeInTheMeantimeIsTheOneUsed(t *testing.T) {
	s, f, ctx := loggedIn(t)
	gestesWorld(f)
	f.Mailboxes = slices.DeleteFunc(f.Mailboxes, func(b map[string]any) bool { return b["role"] == "archive" })
	stale(t, s, ctx)
	if _, _, err := s.mailboxes(ctx); err != nil { // the front has read the folders: none has the role
		t.Fatal(err)
	}
	f.Mailboxes = append(f.Mailboxes, box("u-late", "Archive", nil, "archive", 20, 0, 0))
	if err := s.Act(ctx, "t2", mail.Archive, ""); err != nil {
		t.Fatal(err)
	}
	same(t, "archive", f.where("m6"), map[string]string{"m6": "u-late "})
	if slices.ContainsFunc(f.Mailboxes, func(b map[string]any) bool { return b["name"] == "Archives" }) {
		t.Errorf("a second folder was made: %v", f.Mailboxes)
	}
}

// The mail of a shared account is archived in its owner's archive folder or not at all: no folder is made in it.
func TestNoArchiveFolderIsMadeInASharedAccount(t *testing.T) {
	s, f, ctx := loggedIn(t)
	gestesWorld(f)
	shared := email("x1", "tx", "sb", "2026-12-08T10:00:00Z")
	sharedBoxes := []map[string]any{box("sb", "Inbox", nil, "inbox", 1, 1, 0)}
	f.Shared = map[string]*fakeShare{"S1": {Name: "team@example.org", Mailboxes: sharedBoxes, Emails: []map[string]any{shared}}}
	stale(t, s, ctx)
	own := len(f.Mailboxes)
	if err := s.Act(ctx, "S1:tx", mail.Archive, ""); !errors.Is(err, errNoArchive) {
		t.Errorf("archive in a shared account without the folder: %v", err)
	}
	if len(f.Shared["S1"].Mailboxes) != 1 || len(f.Mailboxes) != own {
		t.Errorf("a folder was made: shared %d, own %d (was %d)", len(f.Shared["S1"].Mailboxes), len(f.Mailboxes), own)
	}
}

// And the undo of « not junk » puts it back in junk, marked as junk and no longer as not junk.
func TestTheUndoOfNotJunkMarksItAsJunkAgain(t *testing.T) {
	s, f, ctx := loggedIn(t)
	gestesWorld(f)
	if err := s.Act(ctx, "t2", mail.Spam, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Act(ctx, "t2", mail.NotSpam, ""); err != nil {
		t.Fatal(err)
	}
	same(t, "not junk", f.where("m6"), map[string]string{"m6": "u-inbox $notjunk"})
	if err := s.Act(ctx, "t2", mail.Restore, "4"); err != nil {
		t.Fatal(err)
	}
	same(t, "undo", f.where("m6"), map[string]string{"m6": "u-junk $junk"})
}

// What the filter put in junk without the mark, thrown away from there and put back, is not marked as junk by the undo.
func TestTheUndoOfAThrowFromJunkAddsNoMark(t *testing.T) {
	s, f, ctx := loggedIn(t)
	gestesWorld(f)
	f.Emails = append(f.Emails, email("m8", "t8", "u-junk", "2026-12-08T10:00:00Z"))
	if err := s.Act(ctx, "t8", mail.Trash, ""); err != nil {
		t.Fatal(err)
	}
	same(t, "thrown", f.where("m8"), map[string]string{"m8": "u-trash "})
	if err := s.Act(ctx, "t8", mail.Restore, "4"); err != nil {
		t.Fatal(err)
	}
	same(t, "undo", f.where("m8"), map[string]string{"m8": "u-junk "})
}
