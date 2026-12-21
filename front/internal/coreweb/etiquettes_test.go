// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"encoding/base64"
	"errors"
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// aTag is a Tag of the core: its identifier is its keyword in base64url.
func aTag(keyword, name, color string, listed bool) map[string]any {
	t := map[string]any{"id": base64.RawURLEncoding.EncodeToString([]byte(keyword)), "keyword": keyword, "name": name, "isListed": listed}
	if color != "" {
		t["color"] = color
	}
	return t
}

func tagsWorld(f *fakeCore) {
	gestesWorld(f)
	f.Tags = []map[string]any{
		aTag("planning", "Planning", "#2060ff", true),
		aTag("finance", "finance", "", true),
		aTag("imap-flag", "imap-flag", "", false), // named by an IMAP client: not listed
		aTag(kwOriginPrefix+"6d32", kwOriginPrefix+"6d32", "", true),
	}
	f.email("m1")["keywords"].(map[string]bool)["planning"] = true
	f.email("m3")["keywords"].(map[string]bool)["planning"] = true // the same conversation, a copy in the sent mail
	f.email("m6")["keywords"].(map[string]bool)["finance"] = true
	f.email("m6")["keywords"].(map[string]bool)["imap-flag"] = true
	f.email("m5")["keywords"].(map[string]bool)["planning"] = true // in the trash
}

// The labels the core lists are in the sidebar after the folders, by name; the ones it does not list, and the origin of a forward
// (which an IMAP client sees as a keyword), are not.
func TestTheLabelsAreInTheSidebar(t *testing.T) {
	s, f, ctx := loggedIn(t)
	tagsWorld(f)
	folders, err := s.Folders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var tags []mail.Folder
	for _, d := range folders {
		if d.IsTag {
			tags = append(tags, d)
		}
	}
	if len(tags) != 2 || tags[0].Name != "finance" || tags[1].Name != "Planning" {
		t.Fatalf("labels = %+v", tags)
	}
	if tags[1].ID != "t-"+base64.RawURLEncoding.EncodeToString([]byte("planning")) || tags[1].Icon != "tag" || tags[1].RGB != "#2060ff" || tags[1].Color != "bleu" {
		t.Errorf("Planning = %+v", tags[1])
	}
	if tags[0].RGB != "" || tags[0].Color == "" {
		t.Errorf("a label without a color has the front's own, no free color: %+v", tags[0])
	}
	if last := folders[len(folders)-1]; !last.IsTag {
		t.Errorf("the labels come after the folders: last is %+v", last)
	}
}

// A core without labels gives no label, and is not asked for any.
func TestACoreWithoutLabelsHasNone(t *testing.T) {
	s, f, ctx := loggedIn(t)
	gestesWorld(f)
	folders, err := s.Folders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range folders {
		if d.IsTag {
			t.Errorf("a label: %+v", d)
		}
	}
	if f.Called["Tag/get"] != 0 {
		t.Error("the core was asked for labels it does not have")
	}
}

// A label opens as the flagged mail does: every message that wears it, whatever its folder, as conversations; messages by themselves
// when the account lists so.
func TestALabelListsWhatWearsIt(t *testing.T) {
	s, f, ctx := loggedIn(t)
	tagsWorld(f)
	id := "t-" + base64.RawURLEncoding.EncodeToString([]byte("planning"))
	l, err := s.List(ctx, id, mail.Filter(""), 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 1 || l[0].ID != "t1" || len(l[0].Tags) != 1 || l[0].Tags[0].Name != "Planning" {
		t.Fatalf("list = %+v: the one conversation that wears it, with its label", l)
	}
	// The messages by themselves: each wears its own.
	if byMsg, err := s.List(mail.WithMessages(ctx, true), id, mail.Filter(""), 0, 50); err != nil || len(byMsg) != 3 {
		t.Errorf("by message: %d, %v", len(byMsg), err)
	}
	if l2, err := s.List(ctx, "t-"+base64.RawURLEncoding.EncodeToString([]byte("imap-flag")), mail.Filter(""), 0, 50); err != nil || len(l2) != 0 {
		t.Errorf("a label that is not listed opens nothing: %v, %v", l2, err)
	}
	if l3, err := s.List(ctx, "t-nothing", mail.Filter(""), 0, 50); err != nil || len(l3) != 0 {
		t.Errorf("a label that is not there: %v, %v", l3, err)
	}
}

// The conversation and each message carry their labels, by name; the keyword that is not a shown label is left out.
func TestConversationsAndMessagesWearTheirLabels(t *testing.T) {
	s, f, ctx := loggedIn(t)
	tagsWorld(f)
	th, err := s.Thread(ctx, "t1", "2")
	if err != nil {
		t.Fatal(err)
	}
	names := func(l []mail.Tag) []string {
		var out []string
		for _, g := range l {
			out = append(out, g.Name)
		}
		return out
	}
	if !slices.Equal(names(th.Tags), []string{"Planning"}) {
		t.Errorf("conversation labels = %v", names(th.Tags))
	}
	for _, m := range th.Messages {
		want := m.ID == "m1" || m.ID == "m3"
		if has := slices.Equal(names(m.Tags), []string{"Planning"}); has != want || !want && len(m.Tags) != 0 {
			t.Errorf("%s: labels %v", m.ID, names(m.Tags))
		}
	}
	m6, err := s.Message(ctx, "m6")
	if err != nil || !slices.Equal(names(m6.Tags), []string{"finance"}) {
		t.Errorf("m6 = %v, %v", names(m6.Tags), err)
	}
}

func folderTag(t *testing.T, s *Store, ctx context.Context, name string) mail.Folder {
	t.Helper()
	l, err := s.Folders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range l {
		if d.IsTag && d.Name == name {
			return d
		}
	}
	t.Fatalf("no label %q", name)
	return mail.Folder{}
}

// A label is put on a conversation, and taken off, by its name and its keyword: each message of the conversation wears it.
func TestALabelIsPutAndTakenOff(t *testing.T) {
	s, f, ctx := loggedIn(t)
	tagsWorld(f)
	if err := s.Act(ctx, "t2", mail.ApplyTag, "Finance"); err != nil { // the name, without the case
		t.Fatal(err)
	}
	if !kw(f, "m6")["finance"] {
		t.Error("m6 does not wear the label")
	}
	if err := s.Act(ctx, "t1", mail.ApplyTag, "finance"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"m1", "m2", "m3", "m4", "m5"} {
		if !kw(f, id)["finance"] {
			t.Errorf("%s does not wear the label", id)
		}
	}
	if err := s.Act(ctx, "t1", mail.RemoveTag, "finance"); err != nil {
		t.Fatal(err)
	}
	if kw(f, "m1")["finance"] || !kw(f, "m1")["planning"] {
		t.Errorf("m1 keywords = %v", kw(f, "m1"))
	}
	// A label that is not there is not found, and nothing is put.
	if err := s.Act(ctx, "t1", mail.ApplyTag, "nothing"); !errors.Is(err, mail.ErrNotFound) || kw(f, "m1")["nothing"] {
		t.Errorf("Act = %v", err)
	}
}

// The labels are the token's own: a conversation of a shared mailbox is not labelled with them.
func TestALabelIsNotPutOnASharedMailbox(t *testing.T) {
	s, f, ctx := loggedIn(t)
	tagsWorld(f)
	shared := email("x1", "tx", "sb", "2026-12-08T10:00:00Z")
	shared["keywords"].(map[string]bool)["planning"] = true
	f.Shared = map[string]*fakeShare{"S1": {Name: "team@example.org", Mailboxes: []map[string]any{{"id": "sb", "isSubscribed": true}}, Emails: []map[string]any{shared}}}
	if err := s.Act(ctx, "S1:tx", mail.ApplyTag, "finance"); !errors.Is(err, mail.ErrNotOffered) || shared["keywords"].(map[string]bool)["finance"] {
		t.Errorf("Act = %v", err)
	}
	// Nor does it wear them: the keyword is its owner's.
	m, err := s.Message(ctx, "S1:x1")
	if err != nil || len(m.Tags) != 0 {
		t.Errorf("message = %+v, %v", m, err)
	}
}

// A label is made, renamed, colored and removed; the folders are read again after each, so that the next gesture sees it.
func TestALabelIsMadeRenamedColoredAndRemoved(t *testing.T) {
	s, f, ctx := loggedIn(t)
	tagsWorld(f)
	if err := s.CreateTag(ctx, "Urgent"); err != nil {
		t.Fatal(err)
	}
	if err := s.Act(ctx, "t2", mail.ApplyTag, "Urgent"); err != nil { // the label just made is known at once
		t.Fatal(err)
	}
	urgent := folderTag(t, s, ctx, "Urgent")
	if err := s.CreateTag(ctx, "URGENT"); !errors.Is(err, mail.ErrExistsAlready) {
		t.Errorf("a name taken, without the case: %v", err)
	}
	if err := s.RenameTag(ctx, urgent.ID, "À faire"); err != nil {
		t.Fatal(err)
	}
	if err := s.RenameTag(ctx, urgent.ID, "finance"); !errors.Is(err, mail.ErrExistsAlready) {
		t.Errorf("a rename to a name taken: %v", err)
	}
	if err := s.ColorFolder(ctx, urgent.ID, "rouge"); err != nil {
		t.Fatal(err)
	}
	d := folderTag(t, s, ctx, "À faire")
	if d.RGB != "#dc2626" || d.Color != "rouge" {
		t.Errorf("color = %+v", d)
	}
	for name, rgb := range paletteRGB {
		if mail.NearestColor(rgb) != name {
			t.Errorf("%s is written %s, which reads back as %s", name, rgb, mail.NearestColor(rgb))
		}
	}
	if err := s.ColorFolder(ctx, urgent.ID, ""); err != nil || folderTag(t, s, ctx, "À faire").RGB != "" {
		t.Errorf("no color: %v", err)
	}
	if err := s.ColorFolder(ctx, urgent.ID, "chartreuse"); !errors.Is(err, mail.ErrNameRefused) {
		t.Errorf("a color that is not the palette's: %v", err)
	}
	if err := s.ColorFolder(ctx, "2", "rouge"); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("a folder has no color here: %v", err)
	}
	// Removed, the label goes with its keyword on the messages, which remain.
	if err := s.DeleteTag(ctx, urgent.ID); err != nil {
		t.Fatal(err)
	}
	if kw(f, "m6")["urgent"] || f.email("m6") == nil {
		t.Errorf("m6 = %v", kw(f, "m6"))
	}
	if err := s.DeleteTag(ctx, urgent.ID); !errors.Is(err, errNoSuchTag) {
		t.Errorf("a label already gone: %v", err)
	}
	if err := s.RenameTag(ctx, "2", "x"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a folder is no label: %v", err)
	}
}

// The core gives the labels when the session has them and the account is offered them (RFC 8620, 2): the account's own capability
// is asked too.
func TestTheLabelsAreOfferedToTheAccountToo(t *testing.T) {
	s, f, ctx := loggedIn(t)
	tagsWorld(f)
	if l, err := s.Folders(ctx); err != nil || len(l) == 0 || !l[len(l)-1].IsTag {
		t.Errorf("folders = %v, %v", l, err)
	}
	f.NoAccountTags = true
	s.forget("tok-a")
	l, err := s.Folders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range l {
		if d.IsTag {
			t.Errorf("a label although the account is not offered them: %+v", d)
		}
	}
	if err := s.CreateTag(ctx, "x"); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("CreateTag = %v", err)
	}
}

// « Ete » is not « Été »: the core compares the names by the case only, and has both labels; putting one puts its own keyword, and the
// name taken is told by the same comparison.
func TestTwoLabelsOfNamesThatOnlyAccentsTellApart(t *testing.T) {
	s, f, ctx := loggedIn(t)
	tagsWorld(f)
	f.Tags = append([]map[string]any{aTag("t:tag1", "Été", "", true)}, append(f.Tags, aTag("ete", "Ete", "", true))...)
	if err := s.Act(ctx, "t2", mail.ApplyTag, "Ete"); err != nil {
		t.Fatal(err)
	}
	if !kw(f, "m6")["ete"] || kw(f, "m6")["t:tag1"] {
		t.Errorf("m6 keywords = %v", kw(f, "m6"))
	}
	if err := s.Act(ctx, "t2", mail.ApplyTag, "été"); err != nil || !kw(f, "m6")["t:tag1"] {
		t.Errorf("« été » is « Été » without the case: %v, %v", err, kw(f, "m6"))
	}
	if err := s.Act(ctx, "t2", mail.RemoveTag, "Ete"); err != nil || kw(f, "m6")["ete"] || !kw(f, "m6")["t:tag1"] {
		t.Errorf("taking « Ete » off took the other: %v, %v", err, kw(f, "m6"))
	}
	if err := s.CreateTag(ctx, "ETE"); !errors.Is(err, mail.ErrExistsAlready) {
		t.Errorf("a name taken without the case: %v", err)
	}
	if err := s.CreateTag(ctx, "Eté"); err != nil {
		t.Errorf("a name the accents tell apart is another: %v", err)
	}
}

// The labels the account has at most: said in a sentence.
func TestTooManyLabelsIsSaid(t *testing.T) {
	s, f, ctx := loggedIn(t)
	tagsWorld(f)
	f.MaxTags = len(f.Tags)
	if err := s.CreateTag(ctx, "one more"); !errors.Is(err, errTooManyTags) {
		t.Errorf("CreateTag = %v", err)
	}
}

// The name taken is read from the labels as the core has them now, not from the map kept: a label made by another session since the
// folders were read still makes the name taken.
func TestANameTakenSinceTheFoldersWereReadIsTaken(t *testing.T) {
	s, f, ctx := loggedIn(t)
	tagsWorld(f)
	if _, err := s.Folders(ctx); err != nil { // the map is kept
		t.Fatal(err)
	}
	f.Tags = append(f.Tags, aTag("urgent", "Urgent", "", true)) // made elsewhere since
	if err := s.CreateTag(ctx, "urgent"); !errors.Is(err, mail.ErrExistsAlready) {
		t.Errorf("CreateTag = %v", err)
	}
}
