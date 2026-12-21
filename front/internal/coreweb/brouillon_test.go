// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// addrs reads a list of addresses the fake kept as the JSON it was given; strList, a list of identifiers.
func addrs(v any) []map[string]any {
	var out []map[string]any
	for _, a := range v.([]any) {
		out = append(out, a.(map[string]any))
	}
	return out
}

func strList(v any) []string {
	var out []string
	if l, ok := v.([]any); ok {
		for _, x := range l {
			out = append(out, x.(string))
		}
	}
	return out
}

func draftWorld(f *fakeCore) {
	gestesWorld(f)
	f.Identities = []map[string]any{{"id": "i1", "name": "Alice A", "email": "a@example.org", "htmlSignature": ""}}
}

func (f *fakeCore) draftsIn() []map[string]any {
	var out []map[string]any
	for _, e := range f.Emails {
		if e["mailboxIds"].(map[string]bool)["u-drafts"] && e["keywords"].(map[string]bool)["$draft"] {
			out = append(out, e)
		}
	}
	return out
}

func (f *fakeCore) emailCalls() (n int) {
	for _, s := range f.Seen {
		if calls, ok := s.Body["methodCalls"].([]any); ok {
			for _, c := range calls {
				if c.([]any)[0] == "Email/set" {
					n++
				}
			}
		}
	}
	return n
}

func TestSaveWritesTheDraftInDraftsUnderTheIdentity(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	before := len(f.Emails)
	id, err := s.Save(ctx, &mail.Compose{To: []mail.Address{{Name: "Bob B", Email: "bob@example.org"}}, Cc: []mail.Address{{Email: "carol@example.org"}},
		Bcc: []mail.Address{{Email: "dan@example.org"}}, Subject: "Plans", HTML: "<p>Hello <b>Bob</b></p>", Text: "Hello Bob"})
	if err != nil || id == "" {
		t.Fatalf("Save = %q, %v", id, err)
	}
	if len(f.Emails) != before+1 {
		t.Fatalf("emails: %d, want %d", len(f.Emails), before+1)
	}
	e := f.email(id)
	same(t, "the draft", f.where(id), map[string]string{id: "u-drafts $draft,$mdnsent,$seen"})
	from := addrs(e["from"])
	if len(from) != 1 || from[0]["email"] != "a@example.org" || from[0]["name"] != "Alice A" {
		t.Errorf("from = %v", e["from"])
	}
	if e["subject"] != "Plans" || len(addrs(e["to"])) != 1 || len(addrs(e["cc"])) != 1 || len(addrs(e["bcc"])) != 1 {
		t.Errorf("the draft = %v", e)
	}
	bs := e["bodyStructure"].(map[string]any)
	if bs["type"] != "multipart/alternative" || len(bs["subParts"].([]any)) != 2 {
		t.Errorf("bodyStructure = %v", bs)
	}
	v := e["bodyValues"].(map[string]any)
	if v["1"].(map[string]any)["value"] != "Hello Bob" || v["2"].(map[string]any)["value"] != "<p>Hello <b>Bob</b></p>" {
		t.Errorf("bodyValues = %v", v)
	}
	// Plain text goes without an HTML part.
	id2, err := s.Save(ctx, &mail.Compose{To: []mail.Address{{Email: "bob@example.org"}}, Subject: "Plain", Text: "Just text", Plain: true})
	if err != nil {
		t.Fatal(err)
	}
	if bs := f.email(id2)["bodyStructure"].(map[string]any); bs["type"] != "text/plain" || bs["partId"] != "1" {
		t.Errorf("plain bodyStructure = %v", bs)
	}
}

func TestSaveSaysWhoWritesOnBehalfWhatIsAskedAndTheImportance(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	id, err := s.Save(ctx, &mail.Compose{To: []mail.Address{{Email: "bob@example.org"}}, Subject: "S", Text: "T", Plain: true, Receipt: true,
		Importance: mail.ImportanceHigh, Me: "a@example.org",
		From: &mail.Sender{Name: "Team", Email: "team@example.org", Delegate: true, Persona: &mail.Persona{ReplyToName: "Help", ReplyToAddress: "help@example.org"}}})
	if err != nil {
		t.Fatal(err)
	}
	e := f.email(id)
	if from := addrs(e["from"]); from[0]["email"] != "team@example.org" {
		t.Errorf("from = %v", from)
	}
	if sd := addrs(e["sender"]); sd[0]["email"] != "a@example.org" {
		t.Errorf("sender = %v", sd)
	}
	if rt := addrs(e["replyTo"]); rt[0]["email"] != "help@example.org" || rt[0]["name"] != "Help" {
		t.Errorf("replyTo = %v", rt)
	}
	if e["header:Disposition-Notification-To"] != " <a@example.org>" { // on behalf: the account's own address
		t.Errorf("receipt = %v", e["header:Disposition-Notification-To"])
	}
	if e["header:X-Priority"] != " 1" || e["header:Importance"] != " high" {
		t.Errorf("importance = %v %v", e["header:X-Priority"], e["header:Importance"])
	}
}

// A reply carries In-Reply-To and the References of the message answered, then its own identifier (RFC 5322, 3.6.4). The
// identifiers are the core's: without the angle brackets (RFC 8621, 4.1.2.5), which the real core refuses in a creation.
func TestAReplyKeepsItsThreadInTheHeaders(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	f.email("m1")["messageId"] = []string{"root@example.org"}
	f.email("m2")["messageId"] = []string{"second@example.org"}
	f.email("m2")["references"] = []string{"root@example.org"}
	save := func(origin, irt string) map[string]any {
		t.Helper()
		id, err := s.Save(ctx, &mail.Compose{To: []mail.Address{{Email: "bob@example.org"}}, Subject: "Re", Text: "ok", Plain: true,
			Origin: origin, ReplyType: "r", InReplyTo: irt})
		if err != nil {
			t.Fatalf("Save: %v", err)
		}
		return f.email(id)
	}
	e := save("m2", "second@example.org")
	if irt := strList(e["inReplyTo"]); !slices.Equal(irt, []string{"second@example.org"}) {
		t.Errorf("inReplyTo = %v", irt)
	}
	if refs := strList(e["references"]); !slices.Equal(refs, []string{"root@example.org", "second@example.org"}) {
		t.Errorf("references = %v", refs)
	}
	// What the form says with the brackets (Zimbra's way) is the same identifier.
	if refs := strList(save("m2", "<second@example.org>")["references"]); !slices.Equal(refs, []string{"root@example.org", "second@example.org"}) {
		t.Errorf("references, brackets in the form = %v", refs)
	}
	// The message answered gone: the one identifier the form carries.
	if refs := strList(save("gone", "lost@example.org")["references"]); !slices.Equal(refs, []string{"lost@example.org"}) {
		t.Errorf("references of a reply to a message that is gone = %v", refs)
	}
	// A forward is not a reply: no In-Reply-To.
	id, err := s.Save(ctx, &mail.Compose{To: []mail.Address{{Email: "bob@example.org"}}, Subject: "Fwd: x", Text: "ok", Plain: true,
		Origin: "m2", ReplyType: "w", InReplyTo: "second@example.org"})
	if err != nil || f.email(id)["inReplyTo"] != nil {
		t.Errorf("a forward: %v %v", err, f.email(id)["inReplyTo"])
	}
}

// RFC 5322, 3.6.4: a parent without References but with an In-Reply-To of one identifier gives it first; with several, none.
func TestTheReferencesOfAParentWithoutReferencesComeFromItsInReplyTo(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	f.email("m1")["messageId"] = []string{"grand@example.org"}
	f.email("m2")["messageId"] = []string{"parent@example.org"}
	f.email("m2")["inReplyTo"] = []string{"grand@example.org"}
	f.email("m3")["messageId"] = []string{"multi@example.org"}
	f.email("m3")["inReplyTo"] = []string{"a@example.org", "b@example.org"}
	refs := func(origin, irt string) []string {
		t.Helper()
		id, err := s.Save(ctx, &mail.Compose{To: []mail.Address{{Email: "bob@example.org"}}, Subject: "Re", Text: "ok", Plain: true,
			Origin: origin, ReplyType: "r", InReplyTo: irt})
		if err != nil {
			t.Fatalf("Save: %v", err)
		}
		return strList(f.email(id)["references"])
	}
	if got := refs("m2", "parent@example.org"); !slices.Equal(got, []string{"grand@example.org", "parent@example.org"}) {
		t.Errorf("a parent with one In-Reply-To: %v", got)
	}
	if got := refs("m3", "multi@example.org"); !slices.Equal(got, []string{"multi@example.org"}) {
		t.Errorf("a parent with two In-Reply-To: %v", got)
	}
}

// An identifier the core refuses (no « @ », a space) is left out of the References: it would refuse the whole draft.
func TestAnIdentifierTheCoreRefusesIsLeftOutOfTheReferences(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	f.email("m2")["messageId"] = []string{"parent@example.org"}
	f.email("m2")["references"] = []string{"no-at-sign", "has space@example.org", "good@example.org"}
	id, err := s.Save(ctx, &mail.Compose{To: []mail.Address{{Email: "bob@example.org"}}, Subject: "Re", Text: "ok", Plain: true,
		Origin: "m2", ReplyType: "r", InReplyTo: "parent@example.org"})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if refs := strList(f.email(id)["references"]); !slices.Equal(refs, []string{"good@example.org", "parent@example.org"}) {
		t.Errorf("references = %v", refs)
	}
	// A form that carries a bad identifier: none, and the draft is saved.
	id, err = s.Save(ctx, &mail.Compose{To: []mail.Address{{Email: "bob@example.org"}}, Subject: "Re", Text: "ok", Plain: true,
		Origin: "m2", ReplyType: "r", InReplyTo: "no at sign"})
	if err != nil || f.email(id)["inReplyTo"] != nil {
		t.Errorf("a bad In-Reply-To: %v %v", err, f.email(id)["inReplyTo"])
	}
}

// The fake refuses what the core's CheckID refuses, so that no test passes on a form the core would not take.
func TestTheFakeRefusesTheIdentifiersTheCoreRefuses(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	for _, bad := range []string{"<a@example.org>", "a b@example.org", "noat", ""} {
		_, rs, err := s.api(ctx, []string{capCore, capMail}, call("Email/set", map[string]any{"accountId": "A1", "create": map[string]any{"d": draftEmail(
			&mail.Compose{Subject: "x", Text: "x", Plain: true}, "u-drafts", mail.Address{Email: "a@example.org"}, nil, []string{bad}, nil)}}, "c"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := createdID(rs[0]); err == nil {
			t.Errorf("%q was taken as an identifier", bad)
		}
	}
}

// Only a draft is destroyed after the new one: the form names the old by an identifier that any link can set.
func TestSavingNeverDestroysAMessageThatIsNotADraft(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	for _, id := range []string{"m6", "m3", "m5"} { // inbox, sent, trash
		kept := f.email(id)
		saved, err := s.Save(ctx, &mail.Compose{ID: id, To: []mail.Address{{Email: "bob@example.org"}}, Subject: "typed over it", Text: "x", Plain: true})
		if err != nil || saved == "" || saved == id {
			t.Fatalf("Save over %s = %q, %v", id, saved, err)
		}
		if f.email(id) == nil || f.email(id)["subject"] != kept["subject"] {
			t.Errorf("%s, which is not a draft, was destroyed by a save", id)
		}
	}
	// A draft still goes, and an unknown identifier destroys nothing.
	d, _ := s.Save(ctx, &mail.Compose{To: []mail.Address{{Email: "bob@example.org"}}, Subject: "d", Text: "x", Plain: true})
	if _, err := s.Save(ctx, &mail.Compose{ID: d, To: []mail.Address{{Email: "bob@example.org"}}, Subject: "d2", Text: "x", Plain: true}); err != nil || f.email(d) != nil {
		t.Errorf("a draft replaced: %v, old still there %v", err, f.email(d) != nil)
	}
	// A draft of a shared account stays where it is: the new one is made in the account's own.
	sh := share(f)
	sh.Emails[0]["keywords"] = map[string]bool{"$draft": true}
	if _, err := s.Save(ctx, &mail.Compose{ID: "S1:sm1", To: []mail.Address{{Email: "bob@example.org"}}, Subject: "x", Text: "x", Plain: true}); err != nil || len(sh.Emails) != 1 {
		t.Errorf("a shared draft: %v (%d left)", err, len(sh.Emails))
	}
}

// Saved again, a draft is made anew and the old one goes after it, in a request of its own.
func TestSavingAgainMakesTheNewDraftThenDestroysTheOld(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	first, err := s.Save(ctx, &mail.Compose{To: []mail.Address{{Email: "bob@example.org"}}, Subject: "v1", Text: "one", Plain: true})
	if err != nil {
		t.Fatal(err)
	}
	nSeen := len(f.Seen)
	second, err := s.Save(ctx, &mail.Compose{ID: first, To: []mail.Address{{Email: "bob@example.org"}}, Subject: "v2", Text: "two", Plain: true})
	if err != nil || second == first || second == "" {
		t.Fatalf("Save again = %q, %v", second, err)
	}
	if f.email(first) != nil || f.email(second) == nil || f.email(second)["subject"] != "v2" {
		t.Errorf("drafts: old %v, new %v", f.email(first) != nil, f.email(second))
	}
	// Two requests, the creation first: never both in one Email/set.
	var sets []map[string]any
	for _, sn := range f.Seen[nSeen:] {
		if calls, ok := sn.Body["methodCalls"].([]any); ok {
			for _, c := range calls {
				if c.([]any)[0] == "Email/set" {
					sets = append(sets, c.([]any)[1].(map[string]any))
				}
			}
		}
	}
	if len(sets) != 2 || sets[0]["create"] == nil || sets[0]["destroy"] != nil || sets[1]["destroy"] == nil || sets[1]["create"] != nil {
		t.Errorf("the Email/set calls = %v", sets)
	}
	// An old draft already gone: the new one is kept and given.
	third, err := s.Save(ctx, &mail.Compose{ID: "not-there", To: []mail.Address{{Email: "bob@example.org"}}, Subject: "v3", Text: "x", Plain: true})
	if err != nil || f.email(third) == nil {
		t.Errorf("an old draft that is gone: %q %v", third, err)
	}
}

// What the core refuses keeps the old draft whole: nothing is destroyed on a refused creation.
func TestARefusedCreationKeepsTheOldDraft(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	first, err := s.Save(ctx, &mail.Compose{To: []mail.Address{{Email: "bob@example.org"}}, Subject: "v1", Text: "one", Plain: true})
	if err != nil {
		t.Fatal(err)
	}
	n := len(f.Emails)
	_, err = s.Save(ctx, &mail.Compose{ID: first, To: []mail.Address{{Email: "nobody"}}, Subject: "v2", Text: "two", Plain: true})
	var me *MethodError
	if !errors.As(err, &me) || me.Type != "invalidProperties" {
		t.Fatalf("a bad address: %v", err)
	}
	if f.email(first) == nil || f.email(first)["subject"] != "v1" || len(f.Emails) != n {
		t.Error("the old draft did not survive a refused creation")
	}
}

func TestSaveNeedsADraftsFolderAndSaysWhatIsNotOffered(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	for _, c := range []*mail.Compose{
		{Subject: "later", Text: "x", Plain: true, Send: time.Now().Add(time.Hour)},
		{Subject: "doc", Text: "x", Plain: true, Documents: []string{"d1"}},
		{Subject: "card", Text: "x", Plain: true, Contacts: []string{"c1"}},
	} {
		if _, err := s.Save(ctx, c); !errors.Is(err, mail.ErrNotOffered) {
			t.Errorf("%s: %v", c.Subject, err)
		}
	}
	if f.emailCalls() != 0 {
		t.Error("a call was made for what is not offered")
	}
	f.Mailboxes = slices.DeleteFunc(f.Mailboxes, func(b map[string]any) bool { return b["role"] == "drafts" })
	stale(t, s, ctx)
	if _, err := s.Save(ctx, &mail.Compose{Subject: "x", Text: "x", Plain: true}); !errors.Is(err, errNoDrafts) {
		t.Errorf("no drafts folder: %v", err)
	}
	if f.emailCalls() != 0 {
		t.Error("a call was made without a drafts folder")
	}
}
