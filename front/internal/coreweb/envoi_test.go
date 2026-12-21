// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func bob(n ...string) []mail.Address {
	out := []mail.Address{{Email: "bob@example.org"}}
	for _, a := range n {
		out = append(out, mail.Address{Email: a})
	}
	return out
}

// A message is written, submitted under the account's identity, and the core's own update moves it to the sent folder
// without $draft: one request, the Email being the submission's by its creation identifier.
func TestSendSubmitsTheMessageAndItEndsInSent(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	before := len(f.Seen)
	if err := s.Send(ctx, &mail.Compose{To: bob(), Subject: "Plans", Text: "Hi", Plain: true}); err != nil {
		t.Fatal(err)
	}
	if len(f.Submissions) != 1 || f.Submissions[0]["identityId"] != "i1" {
		t.Fatalf("submissions = %v", f.Submissions)
	}
	id := f.Submissions[0]["emailId"].(string)
	same(t, "the message", f.where(id), map[string]string{id: "u-sent $mdnsent,$seen"})
	if len(f.draftsIn()) != 1 || f.draftsIn()[0]["id"] != "m4" {
		t.Errorf("drafts = %v: only the old one of the world is left", f.draftsIn())
	}
	n := 0
	for _, r := range f.Seen[before:] {
		if calls, ok := r.Body["methodCalls"].([]any); ok && len(calls) == 2 && calls[1].([]any)[0] == "EmailSubmission/set" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("the creation and the submission are one request, seen %d", n)
	}
}

// The core did not make the update after the submission: the front does it, the message having left.
func TestSendMovesTheMessageItselfWhenTheCoreDidNot(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	f.SkipThen = true
	if err := s.Send(ctx, &mail.Compose{To: bob(), Subject: "x", Text: "y", Plain: true}); err != nil {
		t.Fatal(err)
	}
	id := f.Submissions[0]["emailId"].(string)
	same(t, "the message", f.where(id), map[string]string{id: "u-sent $mdnsent,$seen"})
}

// The draft the form was opened from goes, but only a draft of the account's own.
func TestSendDropsTheDraftItCameFromAndOnlyADraft(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	if err := s.Send(ctx, &mail.Compose{ID: "m4", To: bob(), Subject: "x", Text: "y", Plain: true}); err != nil {
		t.Fatal(err)
	}
	if f.email("m4") != nil {
		t.Error("the draft the message was written from is still there")
	}
	if err := s.Send(ctx, &mail.Compose{ID: "m1", To: bob(), Subject: "x", Text: "y", Plain: true}); err != nil {
		t.Fatal(err)
	}
	if f.email("m1") == nil {
		t.Error("a message that is not a draft was destroyed")
	}
}

// What the core refuses, the front says in a sentence and keeps the text: the draft written for the submission stays, with
// what was sent, and the refusal names it. A form that had a draft sees the old one replaced by it (not both); one that had
// none (the form without script, the quick reply) finds its text in the drafts.
func TestARefusedSubmissionSaysWhyAndKeepsTheText(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(f *fakeCore)
		to    []mail.Address
		want  error
	}{
		{"no recipient", func(*fakeCore) {}, nil, errNoRecipient},
		{"too many recipients", func(f *fakeCore) { f.MaxRcpt = 2 }, bob("c@example.org", "d@example.org"), errTooManyRecipients},
		{"the limit of the day", func(f *fakeCore) { f.MaxDay = 1 }, bob("c@example.org"), errDayLimit},
	} {
		for _, old := range []string{"", "m4"} {
			t.Run(c.name+" old="+old, func(t *testing.T) {
				s, f, ctx := loggedIn(t)
				draftWorld(f)
				c.setup(f)
				n := len(f.Emails)
				err := s.Send(ctx, &mail.Compose{ID: old, To: c.to, Subject: "Plans", Text: "the text sent", Plain: true})
				var kept *mail.SendRefused
				if !errors.Is(err, c.want) || !errors.As(err, &kept) || !kept.Said || kept.Draft == "" {
					t.Fatalf("Send = %v, want %v with a draft", err, c.want)
				}
				if len(f.Submissions) != 0 {
					t.Errorf("submissions = %v", f.Submissions)
				}
				e := f.email(kept.Draft)
				if e == nil || !e["keywords"].(map[string]bool)["$draft"] || !e["mailboxIds"].(map[string]bool)["u-drafts"] ||
					e["bodyValues"].(map[string]any)["1"].(map[string]any)["value"] != "the text sent" {
					t.Fatalf("the draft that keeps the text = %v", e)
				}
				// One draft in place of the old one, or one more when there was none.
				want := n + 1
				if old != "" {
					want = n
					if f.email(old) != nil {
						t.Error("the old draft is still there beside the new one")
					}
				}
				if len(f.Emails) != want {
					t.Errorf("emails: %d, want %d", len(f.Emails), want)
				}
			})
		}
	}
}

// A submission that the core answers neither created nor refused may have left: nothing is destroyed for it, and the
// draft written stays.
func TestAnAnswerThatSaysNothingDestroysNothing(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	f.NoSubmission = true
	n := len(f.Emails)
	err := s.Send(ctx, &mail.Compose{To: bob(), Subject: "x", Text: "kept", Plain: true})
	var kept *mail.SendRefused
	if !errors.Is(err, mail.ErrNotOffered) || !errors.As(err, &kept) || kept.Draft == "" || len(f.Emails) != n+1 {
		t.Errorf("Send = %v, %d emails (was %d)", err, len(f.Emails), n)
	}
}

// Each type the core gives for a submission, in the front's words.
func TestTheRefusalsOfASubmissionInWords(t *testing.T) {
	for typ, want := range map[string]error{
		"forbiddenFrom": errForbiddenFrom, "forbiddenMailFrom": errForbiddenFrom, "noRecipients": errNoRecipient,
		"invalidRecipients": errBadRecipients, "tooManyRecipients": errTooManyRecipients, "forbiddenToSend": errDayLimit,
	} {
		if got, said := submissionRefusal(setRefusal{Type: typ}); !errors.Is(got, want) || !said {
			t.Errorf("%s: %v", typ, got)
		}
	}
	if got, _ := submissionRefusal(setRefusal{Type: "invalidProperties", Properties: []string{"identityId"}}); !errors.Is(got, errNoIdentity) {
		t.Errorf("a gone identity: %v", got)
	}
	var me *MethodError
	if got, said := submissionRefusal(setRefusal{Type: "invalidProperties", Properties: []string{"emailId"}}); !errors.As(got, &me) || said {
		t.Errorf("a gone message stays the core's: %v", got)
	}
}

// The core refuses a message whose From is not the identity's: the fake is as strict, so that the front is held to it.
func TestTheFakeCoreRefusesAFromThatIsNotTheIdentitys(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	f.Identities = append(f.Identities, map[string]any{"id": "i2", "name": "Team", "email": "team@example.org"})
	if err := s.Send(ctx, &mail.Compose{To: bob(), Subject: "x", Text: "y", Plain: true, From: &mail.Sender{Name: "Team", Email: "team@example.org"}}); err != nil {
		t.Fatal(err)
	}
	if f.Submissions[0]["identityId"] != "i2" {
		t.Errorf("identity = %v: the sender chosen is the identity's address", f.Submissions[0]["identityId"])
	}
	n := len(f.Submissions)
	err := s.Send(ctx, &mail.Compose{To: bob(), Subject: "x", Text: "y", Plain: true, From: &mail.Sender{Email: "other@example.org"}})
	if !errors.Is(err, errNoIdentity) || len(f.Submissions) != n {
		t.Errorf("an address that is not an identity: %v", err)
	}
}

func TestSendSaysWhatIsNotOfferedBeforeAnyCall(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	for _, c := range []*mail.Compose{
		{Subject: "later", Send: time.Now().Add(time.Hour)},
		{Subject: "card", Contacts: []string{"c1"}},
		{Subject: "doc", Documents: []string{"d1"}},
		{Subject: "delegate", Me: "a@example.org", From: &mail.Sender{Email: "team@example.org", Delegate: true}},
	} {
		c.To, c.Text, c.Plain = bob(), "x", true
		if err := s.Send(ctx, c); !errors.Is(err, mail.ErrNotOffered) {
			t.Errorf("%s: %v", c.Subject, err)
		}
	}
	if f.emailCalls() != 0 || len(f.Submissions) != 0 {
		t.Error("a call was made for what is not offered")
	}
}

func TestSendNeedsTheFoldersAndAnIdentity(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(f *fakeCore)
		want  error
	}{
		{"no sent folder", func(f *fakeCore) {
			f.Mailboxes = slices.DeleteFunc(f.Mailboxes, func(b map[string]any) bool { return b["role"] == "sent" })
		}, errNoSent},
		{"no drafts folder", func(f *fakeCore) {
			f.Mailboxes = slices.DeleteFunc(f.Mailboxes, func(b map[string]any) bool { return b["role"] == "drafts" })
		}, errNoDrafts},
		{"no identity", func(f *fakeCore) { f.Identities = nil }, errNoIdentity},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, f, ctx := loggedIn(t)
			draftWorld(f)
			c.setup(f)
			stale(t, s, ctx)
			if err := s.Send(ctx, &mail.Compose{To: bob(), Subject: "x", Text: "y", Plain: true}); !errors.Is(err, c.want) {
				t.Errorf("Send = %v, want %v", err, c.want)
			}
			if f.emailCalls() != 0 || len(f.Submissions) != 0 {
				t.Error("something was made")
			}
		})
	}
}

// The draft of one composition, and the message sent from it, carry one Message-ID: a digest of the composer's token at the
// domain of the sender. The token itself goes nowhere.
func TestACompositionHasOneMessageIDAndTheTokenStaysHome(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	token := "tok-secret-0123456789"
	id, err := s.Save(ctx, &mail.Compose{Token: token, To: bob(), Subject: "x", Text: "y", Plain: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(ctx, &mail.Compose{Token: token, ID: id, To: bob(), Subject: "x", Text: "y", Plain: true}); err != nil {
		t.Fatal(err)
	}
	sentID := f.Submissions[0]["emailId"].(string)
	a, b := f.email(id), f.email(sentID)
	if a != nil {
		t.Error("the draft saved before is still there")
	}
	mid := composeMessageID(token, "a@example.org")
	if got := strList(b["messageId"]); len(got) != 1 || got[0] != mid || !strings.HasSuffix(mid, "@example.org") || strings.Contains(mid, token) {
		t.Errorf("messageId = %v, want %q", b["messageId"], mid)
	}
	if strings.Contains(fmt.Sprint(f.Seen), token) {
		t.Error("the token was sent to the core")
	}
	if composeMessageID("", "a@example.org") != "" || composeMessageID(token, "nobody") != "" {
		t.Error("an identifier without a token or without a domain")
	}
}

// The first answer is lost after the core has the sending: sent again, the composition is not sent twice, and the draft the
// form came from goes as after a sending.
func TestAResentCompositionIsNotSentTwice(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	c := func() *mail.Compose {
		return &mail.Compose{Token: "tok-1", ID: "m4", To: bob(), Subject: "x", Text: "y", Plain: true}
	}
	f.LoseAnswer = true
	if err := s.Send(ctx, c()); err == nil {
		t.Fatal("the answer was lost: an error is expected")
	}
	if len(f.Submissions) != 1 || f.email("m4") == nil {
		t.Fatalf("after the lost answer: %d submissions, old draft there: %v", len(f.Submissions), f.email("m4") != nil)
	}
	n := len(f.Emails)
	if err := s.Send(ctx, c()); err != nil {
		t.Fatal(err)
	}
	if len(f.Submissions) != 1 || len(f.Emails) != n-1 || f.email("m4") != nil {
		t.Errorf("sent again: %d submissions, %d emails (was %d), old draft there: %v", len(f.Submissions), len(f.Emails), n, f.email("m4") != nil)
	}
	// Another composition is another sending.
	if err := s.Send(ctx, &mail.Compose{Token: "tok-2", To: bob(), Subject: "z", Text: "w", Plain: true}); err != nil || len(f.Submissions) != 2 {
		t.Errorf("another composition: %v, %d submissions", err, len(f.Submissions))
	}
}

// Two clicks at once: one sending.
func TestTwoSendsAtOnceMakeOne(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.Send(ctx, &mail.Compose{Token: "tok-click", To: bob(), Subject: "x", Text: "y", Plain: true}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if len(f.Submissions) != 1 {
		t.Errorf("%d submissions", len(f.Submissions))
	}
}

// A submission that was canceled is not a sending, and an identifier that only contains the one searched (the core searches as
// a LIKE) is not the composition's.
func TestOnlyAnExactMessageIDWithASubmissionNotCanceledCounts(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	c := func() *mail.Compose {
		return &mail.Compose{Token: "tok-c", To: bob(), Subject: "x", Text: "y", Plain: true}
	}
	if err := s.Send(ctx, c()); err != nil {
		t.Fatal(err)
	}
	f.Submissions[0]["undoStatus"] = "canceled"
	if err := s.Send(ctx, c()); err != nil || len(f.Submissions) != 2 {
		t.Fatalf("after a cancel: %v, %d submissions", err, len(f.Submissions))
	}
	mid := composeMessageID("tok-d", "a@example.org")
	other := email("m9", "t9", "u-sent", "2026-12-07T10:00:00Z", "$seen")
	other["messageId"] = []string{"x" + mid}
	f.Emails = append(f.Emails, other)
	f.Submissions = append(f.Submissions, map[string]any{"id": "subX", "emailId": "m9", "rcpt": 1, "undoStatus": "pending"})
	if err := s.Send(ctx, &mail.Compose{Token: "tok-d", To: bob(), Subject: "x", Text: "y", Plain: true}); err != nil || len(f.Submissions) != 4 {
		t.Errorf("a longer identifier: %v, %d submissions", err, len(f.Submissions))
	}
}

// An automatic save writes a draft of the composition after the sending whose answer was lost, and the form names it: it is the
// draft that goes, not the message that was sent; and what was changed is read again (the folders' counts).
func TestTheDraftSavedAfterTheLostAnswerGoes(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	c := func(id string) *mail.Compose {
		return &mail.Compose{Token: "tok-l", ID: id, To: bob(), Subject: "x", Text: "y", Plain: true}
	}
	f.LoseAnswer = true
	if err := s.Send(ctx, c("")); err == nil {
		t.Fatal("an error is expected")
	}
	sentID := f.Submissions[0]["emailId"].(string)
	d2, err := s.Save(ctx, &mail.Compose{Token: "tok-l", To: bob(), Subject: "x", Text: "y2", Plain: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.mailboxes(ctx); err != nil { // the folders are read, then the sending is asked again
		t.Fatal(err)
	}
	if err := s.Send(ctx, c(d2)); err != nil {
		t.Fatal(err)
	}
	if f.email(d2) != nil || f.email(sentID) == nil || len(f.Submissions) != 1 {
		t.Errorf("the saved draft is there: %v; the message sent is there: %v; %d submissions", f.email(d2) != nil, f.email(sentID) != nil, len(f.Submissions))
	}
	j, _, _ := s.jmapSession(ctx)
	j.mu.Lock()
	stale := j.folders == nil
	j.mu.Unlock()
	if !stale {
		t.Error("the folders were not marked to be read again")
	}
}

// A core that has no submission for the account is not offered it, when the question comes before the sending as after.
func TestNoSubmissionToAskAboutIsNotOffered(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	mid := composeMessageID("tok-n", "a@example.org")
	e := email("m9", "t9", "u-sent", "2026-12-07T10:00:00Z", "$seen")
	e["messageId"] = []string{mid}
	f.Emails = append(f.Emails, e)
	f.NoSubmission = true
	if err := s.Send(ctx, &mail.Compose{Token: "tok-n", To: bob(), Subject: "x", Text: "y", Plain: true}); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("Send = %v", err)
	}
}

func kw(f *fakeCore, id string) map[string]bool { return f.email(id)["keywords"].(map[string]bool) }

// What was answered carries $answered, what was forwarded $forwarded, once the message has left, whatever else it carries.
func TestTheMessageAnsweredOrForwardedIsMarkedOnceSent(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	if err := s.Send(ctx, &mail.Compose{To: bob(), Subject: "Re: x", Text: "y", Plain: true, Origin: "m1", ReplyType: "r"}); err != nil {
		t.Fatal(err)
	}
	same(t, "after the reply", f.where("m1", "m2"), map[string]string{"m1": "u-inbox $answered,$seen", "m2": "u-inbox "})
	if err := s.Send(ctx, &mail.Compose{To: bob(), Subject: "Fwd: x", Text: "y", Plain: true, Origin: "m2", ReplyType: "w"}); err != nil {
		t.Fatal(err)
	}
	same(t, "after the forward", f.where("m1", "m2"), map[string]string{"m1": "u-inbox $answered,$seen", "m2": "u-inbox $forwarded"})
	// A message that answers nothing marks nothing, and a type that is not a reply or a forward either.
	if err := s.Send(ctx, &mail.Compose{To: bob(), Subject: "x", Text: "y", Plain: true, Origin: "m6", ReplyType: "x"}); err != nil {
		t.Fatal(err)
	}
	same(t, "other", f.where("m6"), map[string]string{"m6": "u-inbox "})
}

// A message the core refuses leaves the original as it was; one whose original is gone, or may not be marked, has left all the same.
func TestTheOriginIsNotMarkedOnARefusalAndAFailureToMarkIsNotAFailureToSend(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	if err := s.Send(ctx, &mail.Compose{To: nil, Subject: "Re: x", Text: "y", Plain: true, Origin: "m1", ReplyType: "r"}); !errors.Is(err, errNoRecipient) {
		t.Fatalf("Send = %v", err)
	}
	same(t, "refused", f.where("m1"), map[string]string{"m1": "u-inbox $seen"})
	if err := s.Send(ctx, &mail.Compose{To: bob(), Subject: "Re: x", Text: "y", Plain: true, Origin: "m404", ReplyType: "r"}); err != nil {
		t.Errorf("the original is gone: %v", err)
	}
	if len(f.Submissions) != 1 {
		t.Errorf("%d submissions", len(f.Submissions))
	}
}

// The original of a shared mailbox is marked in its account; and a sending asked again after a lost answer marks it too.
func TestTheOriginOfASharedMailboxAndOfAResentMessageIsMarked(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	shared := email("x1", "tx", "sb", "2026-12-08T10:00:00Z")
	f.Shared = map[string]*fakeShare{"S1": {Name: "team@example.org", Mailboxes: []map[string]any{{"id": "sb", "isSubscribed": true}}, Emails: []map[string]any{shared}}}
	if err := s.Send(ctx, &mail.Compose{To: bob(), Subject: "Re: x", Text: "y", Plain: true, Origin: "S1:x1", ReplyType: "r"}); err != nil {
		t.Fatal(err)
	}
	if !shared["keywords"].(map[string]bool)["$answered"] {
		t.Error("the message of the shared mailbox is not marked")
	}
	f.LoseAnswer = true
	c := func() *mail.Compose {
		return &mail.Compose{Token: "tok-m", To: bob(), Subject: "Re: y", Text: "y", Plain: true, Origin: "m2", ReplyType: "r"}
	}
	if err := s.Send(ctx, c()); err == nil {
		t.Fatal("an error is expected")
	}
	if kw(f, "m2")["$answered"] {
		t.Fatal("marked before the sending is known")
	}
	if err := s.Send(ctx, c()); err != nil || !kw(f, "m2")["$answered"] || len(f.Submissions) != 2 {
		t.Errorf("resent: %v, marked %v, %d submissions", err, kw(f, "m2")["$answered"], len(f.Submissions))
	}
}

// A browser closed after the sending cancels the request, not the mark: the message that left is marked all the same.
func TestTheMarkSurvivesAClosedBrowser(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	s.markOrigin(gone, j, &mail.Compose{Origin: "m2", ReplyType: "r"})
	if !kw(f, "m2")["$answered"] {
		t.Error("the mark was cancelled with the request")
	}
}

// The fake's EmailSubmission/query reads the operators as RFC 8620 (5.5) does: AND, all of its conditions; OR, at least one; NOT, none
// of them. The front asks for AND and NOT; an OR that reads nothing would pass for the real one.
func TestTheFakeSubmissionQueryReadsTheOperators(t *testing.T) {
	f := &fakeCore{Submissions: []map[string]any{
		{"id": "a", "emailId": "e1", "undoStatus": "pending"},
		{"id": "b", "emailId": "e2", "undoStatus": "canceled"},
	}}
	canceled := map[string]any{"undoStatus": "canceled"}
	e1 := map[string]any{"emailIds": []any{"e1"}}
	for name, c := range map[string]struct {
		filter map[string]any
		want   []string
	}{
		"OR, either":      {map[string]any{"operator": "OR", "conditions": []any{e1, canceled}}, []string{"a", "b"}},
		"OR, none":        {map[string]any{"operator": "OR", "conditions": []any{}}, []string{}},
		"AND, both":       {map[string]any{"operator": "AND", "conditions": []any{e1, canceled}}, []string{}},
		"AND, one":        {map[string]any{"operator": "AND", "conditions": []any{e1}}, []string{"a"}},
		"NOT, none match": {map[string]any{"operator": "NOT", "conditions": []any{canceled}}, []string{"a"}},
		"NOT, any match":  {map[string]any{"operator": "NOT", "conditions": []any{canceled, e1}}, []string{}},
	} {
		got := f.submissionQuery(map[string]any{"filter": c.filter}).(map[string]any)["ids"].([]string)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
