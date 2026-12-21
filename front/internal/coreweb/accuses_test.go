// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"errors"
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// receiptWorld has a message that asks for a read receipt, and one that does not.
func receiptWorld(f *fakeCore) {
	draftWorld(f)
	asks := email("m7", "t7", "u-inbox", "2026-12-07T10:00:00Z")
	asks["headers"] = []map[string]any{{"name": "Disposition-Notification-To", "value": " <bob@example.org>"}}
	f.Emails = append(f.Emails, asks)
}

func TestTheFrontAlwaysAsksBeforeAReceiptAndOnlyWhereTheCoreOffersIt(t *testing.T) {
	s, f, ctx := loggedIn(t)
	p, err := s.ReceiptPolicy(ctx)
	if err != nil || !p.Enabled || p.Send != mail.ReceiptsAsk || p.Request {
		t.Errorf("policy = %+v, %v", p, err)
	}
	if err := s.WriteReceiptPolicy(ctx, p); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("the core keeps no preference about receipts: %v", err)
	}
	f.NoMDN = true
	s.forget("tok-a") // the session is read again
	if p, err := s.ReceiptPolicy(ctx); err != nil || p.Enabled {
		t.Errorf("without MDN: %+v, %v", p, err)
	}
}

// MDN/send is given the account's own identity, the disposition of a receipt a person sent by hand (RFC 9007, 2.1; RFC 8098), and the
// patch that marks the message: $mdnsent. It uses the mail capability too, which the core requires for the Email/set that follows.
func TestAReceiptIsSentAndTheMessageMarked(t *testing.T) {
	s, f, ctx := loggedIn(t)
	receiptWorld(f)
	if err := s.SendReceipt(ctx, "m7"); err != nil {
		t.Fatal(err)
	}
	if len(f.Receipts) != 1 || f.Receipts[0]["identityId"] != "i1" || f.Receipts[0]["forEmailId"] != "m7" {
		t.Fatalf("receipts = %v", f.Receipts)
	}
	if d := f.Receipts[0]["disposition"].(map[string]any); d["actionMode"] != "manual-action" || d["sendingMode"] != "mdn-sent-manually" || d["type"] != "displayed" {
		t.Errorf("disposition = %v", d)
	}
	if !kw(f, "m7")[kwMDNSent] {
		t.Error("the message is not marked $mdnsent")
	}
	var using []any
	for _, r := range f.Seen {
		if calls, ok := r.Body["methodCalls"].([]any); ok && calls[0].([]any)[0] == "MDN/send" {
			using, _ = r.Body["using"].([]any)
		}
	}
	if !slices.Contains(using, any(capMail)) || !slices.Contains(using, any(capMDN)) {
		t.Errorf("using = %v", using)
	}
	// Asked again, it is a receipt sent: the core refuses a second (mdnAlreadySent), the front says it went.
	if err := s.SendReceipt(ctx, "m7"); err != nil || len(f.Receipts) != 1 {
		t.Errorf("again: %v, %d receipts", err, len(f.Receipts))
	}
}

// What the core refuses of a receipt, in the front's words or its kinds; and what is not offered, before any call.
func TestAReceiptTheCoreRefusesOrDoesNotOfferIsSaid(t *testing.T) {
	s, f, ctx := loggedIn(t)
	receiptWorld(f)
	if err := s.SendReceipt(ctx, "m1"); !errors.Is(err, errNoReceipt) {
		t.Errorf("a message that asks for none: %v", err)
	}
	f.MDNPerDay = 1
	if err := s.SendReceipt(ctx, "m7"); err != nil {
		t.Fatal(err)
	}
	another := email("m8", "t8", "u-inbox", "2026-12-08T10:00:00Z")
	another["headers"] = []map[string]any{{"name": "Disposition-Notification-To", "value": " <bob@example.org>"}}
	f.Emails = append(f.Emails, another)
	if err := s.SendReceipt(ctx, "m8"); !errors.Is(err, errReceiptLimit) {
		t.Errorf("the day's limit: %v", err)
	}
	f.Shared = map[string]*fakeShare{"S1": {Name: "team@example.org", Mailboxes: []map[string]any{{"id": "sb", "isSubscribed": true}}}}
	s.forget("tok-a")
	n := f.Called["MDN/send"]
	if err := s.SendReceipt(ctx, "S1:x1"); !errors.Is(err, mail.ErrNotOffered) || f.Called["MDN/send"] != n {
		t.Errorf("a message of a shared mailbox: %v", err)
	}
	f.NoMDN = true
	s.forget("tok-a")
	if err := s.SendReceipt(ctx, "m8"); !errors.Is(err, mail.ErrNotOffered) || f.Called["MDN/send"] != n {
		t.Errorf("without MDN: %v", err)
	}
}

// Declined, a receipt is not sent, and the message is marked so that it is not asked again.
func TestAReceiptDeclinedSendsNothing(t *testing.T) {
	s, f, ctx := loggedIn(t)
	receiptWorld(f)
	if err := s.DeclineReceipt(ctx, "m7"); err != nil {
		t.Fatal(err)
	}
	if len(f.Receipts) != 0 || !kw(f, "m7")[kwMDNSent] {
		t.Errorf("%d receipts, marked %v", len(f.Receipts), kw(f, "m7")[kwMDNSent])
	}
}

// Every message the account writes carries $mdnsent (RFC 3503, 3.3 and 3.4): the copy it keeps is not asked, to itself, for the
// receipt it asked of others, and is known as the account's own.
func TestWhatTheAccountSendsIsNeverAskedForItsOwnReceipt(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	d, err := s.Save(ctx, &mail.Compose{To: bob(), Subject: "x", Text: "y", Plain: true, Receipt: true})
	if err != nil {
		t.Fatal(err)
	}
	if !kw(f, d)[kwMDNSent] {
		t.Error("a draft saved is not marked $mdnsent")
	}
	if err := s.Send(ctx, &mail.Compose{To: bob(), Subject: "x", Text: "y", Plain: true, Receipt: true}); err != nil {
		t.Fatal(err)
	}
	sent := f.Submissions[0]["emailId"].(string)
	if !kw(f, sent)[kwMDNSent] {
		t.Fatalf("the copy sent has no $mdnsent: %v", kw(f, sent))
	}
	// Read back, it is the account's own, and its receipt is done.
	m, err := s.Message(ctx, sent)
	if err != nil || !m.FromMe || !m.ReceiptDone {
		t.Errorf("message = %+v, %v", m, err)
	}
	// A message sent before this was done has no $mdnsent, but it is in the sent mail: it is the account's own all the same.
	old := f.email("m3")
	old["headers"] = []map[string]any{{"name": "Disposition-Notification-To", "value": " <a@example.org>"}}
	if m, err := s.Message(ctx, "m3"); err != nil || !m.FromMe {
		t.Errorf("m3 = %+v, %v", m, err)
	}
}

// The receipt of a message of a shared mailbox is not offered: no banner for it, and declining it would mark the owner's message.
func TestTheReceiptOfASharedMessageIsNotOffered(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	shared := email("x1", "tx", "sb", "2026-12-08T10:00:00Z")
	shared["headers"] = []map[string]any{{"name": "Disposition-Notification-To", "value": " <bob@example.org>"}}
	f.Shared = map[string]*fakeShare{"S1": {Name: "team@example.org", Mailboxes: []map[string]any{{"id": "sb", "isSubscribed": true, "role": nil}}, Emails: []map[string]any{shared}}}
	m, err := s.Message(ctx, "S1:x1")
	if err != nil || len(m.ReceiptTo) != 0 {
		t.Errorf("message = %+v, %v", m, err)
	}
	if err := s.DeclineReceipt(ctx, "S1:x1"); !errors.Is(err, mail.ErrNotOffered) || shared["keywords"].(map[string]bool)[kwMDNSent] {
		t.Errorf("Decline = %v, marked %v", err, shared["keywords"])
	}
}
