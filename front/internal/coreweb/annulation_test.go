// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func TestTheCoreHoldsAMessageForTheDelayTheFrontGives(t *testing.T) {
	s, f, ctx := loggedIn(t)
	if got := s.UndoWindow(ctx); got != 10*time.Second {
		t.Errorf("window = %v", got)
	}
	f.MaxDelayed = 5
	s.forget("tok-a")
	if got := s.UndoWindow(ctx); got != 5*time.Second {
		t.Errorf("a core that holds 5 s: %v", got)
	}
	f.MaxDelayed = -1
	s.forget("tok-a")
	if got := s.UndoWindow(ctx); got != 0 {
		t.Errorf("a core that holds none: %v", got)
	}
	// HOLDFOR is the extension FUTURERELEASE (RFC 4865): a core that does not list it takes no hold, whatever maxDelayedSend says.
	f.MaxDelayed, f.NoFutureRelease = 0, true
	s.forget("tok-a")
	if got := s.UndoWindow(ctx); got != 0 {
		t.Errorf("a core without FUTURERELEASE: %v", got)
	}
}

// The recipients of the envelope are those of the message, To, Cc and Bcc, each once: a Bcc left out is a mail that is lost, since the
// front writes the envelope. The domain is read without its case, the local part with it (RFC 5321, 2.4).
func TestTheEnvelopeHasEveryRecipientOnce(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	_, err := s.SendHeld(ctx, &mail.Compose{Subject: "x", Text: "y", Plain: true,
		To:  []mail.Address{{Email: "a@ex.org"}, {Email: "Bob@Ex.org"}},
		Cc:  []mail.Address{{Email: "a@EX.ORG"}, {Email: "carol@ex.org"}},
		Bcc: []mail.Address{{Email: "dan@ex.org"}, {Email: "carol@ex.org"}, {Email: "bob@ex.org"}}}, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	got := append([]string{}, f.Submissions[0]["to"].([]string)...)
	slices.Sort(got)
	want := []string{"Bob@Ex.org", "a@ex.org", "bob@ex.org", "carol@ex.org", "dan@ex.org"}
	if !slices.Equal(got, want) {
		t.Errorf("rcptTo = %v, want %v", got, want)
	}
	// "Bob" and "bob" are two recipients, as the local part may tell capitals apart.
	if sameRecipient("Bob@Ex.org") == sameRecipient("bob@ex.org") || sameRecipient("bob@Ex.ORG") != sameRecipient("bob@ex.org") {
		t.Error("the local part is read with its case, the domain without")
	}
}

// A message held is created and submitted at once (in the sent mail from the start, as the norm has it), with the envelope that
// holds it, and can be taken back until it is released: it returns to the drafts, and what its sending marked is unmarked.
func TestAMessageHeldIsTakenBackToTheDrafts(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	token, err := s.SendHeld(ctx, &mail.Compose{Token: "tok-u", ID: "m4", To: bob("carol@example.org"), Cc: bob(), Subject: "Re: x", Text: "y", Plain: true, Origin: "m2", ReplyType: "r"}, time.Hour)
	if err != nil || token == "" {
		t.Fatalf("SendHeld = %q, %v", token, err)
	}
	sub := f.Submissions[0]
	if sub["hold"] != 10*time.Second || sub["undoStatus"] != "pending" || len(sub["to"].([]string)) != 2 {
		t.Fatalf("submission = %v (held for an hour: the front holds for its delay, 10 seconds, within the core's bound)", sub)
	}
	id := sub["emailId"].(string)
	same(t, "held", f.where(id), map[string]string{id: "u-sent $mdnsent,$seen"})
	if !kw(f, "m2")[kwAnswered] || f.email("m4") != nil {
		t.Fatalf("answered %v, old draft there %v", kw(f, "m2")[kwAnswered], f.email("m4") != nil)
	}
	draft, err := s.CancelSend(ctx, token)
	if err != nil || draft != id {
		t.Fatalf("CancelSend = %q, %v", draft, err)
	}
	same(t, "taken back", f.where(id), map[string]string{id: "u-drafts $draft,$mdnsent,$seen"})
	if sub["undoStatus"] != "canceled" || kw(f, "m2")[kwAnswered] {
		t.Errorf("status %v, answered %v", sub["undoStatus"], kw(f, "m2")[kwAnswered])
	}
	// Taken back, it was not sent: the same composition is sent again, not found sent already.
	if _, err := s.SendHeld(ctx, &mail.Compose{Token: "tok-u", ID: draft, To: bob(), Subject: "Re: x", Text: "y", Plain: true}, 10*time.Second); err != nil || len(f.Submissions) != 2 {
		t.Errorf("sent again: %v, %d submissions", err, len(f.Submissions))
	}
}

// Once the core has given the message to the MTA, it cannot be taken back, and is said; and a flag the message answered had before is
// not taken off.
func TestAMessageReleasedCannotBeTakenBack(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	f.email("m1")["keywords"].(map[string]bool)[kwAnswered] = true
	token, err := s.SendHeld(ctx, &mail.Compose{To: bob(), Subject: "Re: x", Text: "y", Plain: true, Origin: "m1", ReplyType: "r"}, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, flag, _ := readUndoToken(token); flag != "" {
		t.Errorf("the flag was there before: it is not to be taken off, token %q", token)
	}
	f.release()
	id := f.Submissions[0]["emailId"].(string)
	if _, err := s.CancelSend(ctx, token); !errors.Is(err, errTooLate) {
		t.Errorf("CancelSend = %v", err)
	}
	same(t, "released", f.where(id), map[string]string{id: "u-sent $mdnsent,$seen"})
	if !kw(f, "m1")[kwAnswered] {
		t.Error("the flag was taken off")
	}
}

func TestAnUndoTokenThatIsNotOneIsNotFound(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	for _, tok := range []string{"", "a b", "sub1~zz~$answered", "sub1~6d32~$seen", "sub1~6d32", "../x", "sub1~~"} {
		if _, err := s.CancelSend(ctx, tok); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("CancelSend(%q) = %v", tok, err)
		}
	}
	if len(f.Seen) > 3 && f.Called["EmailSubmission/set"] != 0 {
		t.Error("a call was made for a token that is none")
	}
	// A message not held has nothing to take back: no token, no hold.
	if err := s.Send(ctx, &mail.Compose{To: bob(), Subject: "x", Text: "y", Plain: true}); err != nil || f.Submissions[0]["hold"] != time.Duration(0) {
		t.Errorf("Send = %v, submission %v", err, f.Submissions[0])
	}
}
