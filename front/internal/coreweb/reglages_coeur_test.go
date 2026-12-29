// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// prefsWorld is an account on a core that gives the settings of the contract (fakeprefs_test.go), with the world of a draft to send.
func prefsWorld(t *testing.T) (*Store, *fakeCore, context.Context) {
	t.Helper()
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	withCalendars(f)
	f.Prefs = map[string]any{"id": "singleton"}
	f.PrefsContract = true
	return s, f, ctx
}

// What the core says of a setting is read, and what the account did not set is the default of the contract, never the zero of Go.
func TestTheSettingsAreReadWithTheirDefaults(t *testing.T) {
	s, _, ctx := prefsWorld(t)
	info, err := s.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !info.SaveToSent || !info.NewestFirst || !info.AttachmentReminder || info.AfterDelete != mail.SelectNext || info.QuotePrefix != ">" ||
		info.ByMessage || info.SignatureBelow || info.ReplyQuoting != (mail.Quoting{What: mail.QuoteBody, Headers: true}) || info.ForwardQuoting != info.ReplyQuoting {
		t.Errorf("defaults = %+v", info)
	}
	if n, err := s.MarkReadDelay(ctx); err != nil || n != 0 {
		t.Errorf("MarkReadDelay = %d, %v", n, err)
	}
	if p, err := s.ImagePolicy(ctx); err != nil || p.Always {
		t.Errorf("the remote images are blocked by default: %+v, %v", p, err)
	}
	if fp, err := s.FrontPrefs(ctx); err != nil || fp.QuickOff || fp.QuickPlace != "" || fp.NoKeys || fp.Color != "" || fp.NoMiniCalendar || fp.MiniCalendar || fp.SendArchive || !fp.NoArchiveFolder {
		t.Errorf("FrontPrefs = %+v, %v", fp, err)
	}
}

// A core that gives none of them is read with the same defaults, and nothing is offered.
func TestACoreWithoutTheSettingsIsReadWithTheDefaultsAndOffersNone(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withCalendars(f)
	f.Prefs = map[string]any{"id": "singleton"} // no contract
	info, err := s.Info(ctx)
	if err != nil || !info.SaveToSent || !info.NewestFirst || info.AfterDelete != mail.SelectNext {
		t.Errorf("Info = %+v, %v", info, err)
	}
	for _, card := range []string{mail.CardList, mail.CardReading, mail.CardQuoting, mail.CardAfterDel, mail.CardOrder, mail.CardSending, mail.CardImages, mail.CardReceipts, mail.CardReminder} {
		if s.SettingOffered(ctx, card) {
			t.Errorf("%s is offered by a core that does not give it", card)
		}
	}
	if !s.SettingOffered(ctx, mail.CardCompose) {
		t.Errorf("the format of a new message is offered: the core has Preferences")
	}
	if err := s.WriteNewestFirst(ctx, false); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("WriteNewestFirst = %v", err)
	}
	if _, err := s.MarkReadDelay(ctx); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("MarkReadDelay = %v", err)
	}
	if _, err := s.FrontPrefs(ctx); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("FrontPrefs = %v", err)
	}
}

// Each setting is written alone, by a patch of its property, and read back in the next reading; the core's refusal is the front's before the call.
func TestEachSettingIsWrittenAloneAndReadBack(t *testing.T) {
	s, f, ctx := prefsWorld(t)
	reply := mail.Quoting{What: mail.QuoteSmart, Prefix: true, Headers: true}
	forward := mail.Quoting{What: mail.QuoteAttach}
	steps := []struct {
		name  string
		write func() error
		want  map[string]any
	}{
		{"images", func() error { return s.WriteDisplayImages(ctx, true) }, map[string]any{"remoteImages": "always"}},
		{"by message", func() error { return s.WriteByMessage(ctx, true) }, map[string]any{"groupBy": "message"}},
		{"after removal", func() error { return s.WriteAfterDelete(ctx, mail.SelectPrevious) }, map[string]any{"afterRemoval": "previous"}},
		{"order", func() error { return s.WriteNewestFirst(ctx, false) }, map[string]any{"newestFirst": false}},
		{"sending", func() error { return s.WriteSending(ctx, false, "dedupeAll") }, map[string]any{"saveSent": false}}, // the dedupe is the delivery's
		{"signature", func() error { return s.WriteSignatureBelow(ctx, true) }, map[string]any{"signatureBelow": true}},
		{"quoting", func() error { return s.WriteQuoting(ctx, reply, forward, "|") }, map[string]any{
			"replyQuoting": quotingRow{Include: "smart", Prefix: true, Headers: true}, "forwardQuoting": quotingRow{Include: "attachment"}, "quotePrefix": "|"}},
		{"reminder", func() error { return s.WriteAttachmentReminder(ctx, false) }, map[string]any{"attachmentReminder": false}},
		{"read after", func() error { return s.WriteMarkReadDelay(ctx, 600) }, map[string]any{"markReadAfterSeconds": 600}},
		{"quick reply", func() error { return s.WriteQuickReply(ctx, false, mail.QuickBelow) }, map[string]any{"quickReply": "below"}},
		{"keys", func() error { return s.WriteKeys(ctx, true) }, map[string]any{"singleKeyShortcuts": false}},
		{"color", func() error { return s.WriteColor(ctx, "rouge") }, map[string]any{"accentColor": "red"}},
		{"absence reminder", func() error { return s.WriteAbsenceReminder(ctx, false) }, map[string]any{"vacationReminder": false}},
		{"mini calendar", func() error { return s.WriteMiniCalendar(ctx, true) }, map[string]any{"miniCalendar": true}},
		{"send and archive", func() error { return s.WriteArchiving(ctx, "ignored", true) }, map[string]any{"sendAndArchive": true}}, // the folder is not kept
		{"receipts", func() error {
			return s.WriteReceiptPolicy(ctx, mail.ReceiptPolicy{Send: mail.ReceiptsNever, Request: true})
		}, map[string]any{
			"receiptReply": "never", "requestReceipts": true}},
	}
	for _, st := range steps {
		n := len(f.PrefsSets)
		if err := st.write(); err != nil {
			t.Errorf("%s: %v", st.name, err)
			continue
		}
		if len(f.PrefsSets) != n+1 || len(f.PrefsSets[n]) != len(st.want) {
			t.Errorf("%s: one patch of its own properties, got %+v", st.name, f.PrefsSets[n:])
		}
	}
	info, _ := s.Info(ctx)
	if info.AfterDelete != "previous" || info.NewestFirst || info.SaveToSent || !info.SignatureBelow || info.AttachmentReminder || info.QuotePrefix != "|" ||
		info.ReplyQuoting != reply || info.ForwardQuoting != forward || !info.ByMessage {
		t.Errorf("Info after the writes = %+v", info)
	}
	if n, _ := s.MarkReadDelay(ctx); n != 600 {
		t.Errorf("MarkReadDelay = %d", n)
	}
	if p, _ := s.ImagePolicy(ctx); !p.Always {
		t.Errorf("the images always show: %+v", p)
	}
	if fp, _ := s.FrontPrefs(ctx); fp.QuickPlace != mail.QuickBelow || !fp.NoKeys || fp.Color != "rouge" || !fp.MiniCalendar || fp.NoMiniCalendar || !fp.SendArchive {
		t.Errorf("FrontPrefs = %+v", fp)
	}
	if rp, _ := s.ReceiptPolicy(ctx); rp.Send != mail.ReceiptsNever || !rp.Request {
		t.Errorf("ReceiptPolicy = %+v", rp)
	}
	if a, _ := s.Absence(ctx); a.Remind {
		t.Errorf("the reminder of the automatic reply is off")
	}
}

// A value out of the contract is refused by the front, before any call: never cut, never kept.
func TestAValueOutOfTheContractIsRefusedBeforeAnyCall(t *testing.T) {
	s, f, ctx := prefsWorld(t)
	n := len(f.PrefsSets)
	for name, err := range map[string]error{
		"read after 3601":   s.WriteMarkReadDelay(ctx, 3601),
		"read after -2":     s.WriteMarkReadDelay(ctx, -2),
		"a prefix":          s.WriteQuoting(ctx, mail.Quoting{What: mail.QuoteBody}, mail.Quoting{What: mail.QuoteBody}, "#"),
		"a smart forward":   s.WriteQuoting(ctx, mail.Quoting{What: mail.QuoteBody}, mail.Quoting{What: mail.QuoteSmart}, ">"),
		"a rule":            s.WriteAfterDelete(ctx, "left"),
		"a color":           s.WriteColor(ctx, "turquoise"),
		"a quick reply":     s.WriteQuickReply(ctx, false, "côté"),
		"receipts: nothing": s.WriteReceiptPolicy(ctx, mail.ReceiptPolicy{Send: "whenever"}),
	} {
		if !errors.Is(err, mail.ErrRefused) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(f.PrefsSets) != n {
		t.Errorf("the core was asked: %+v", f.PrefsSets[n:])
	}
	// 3600 is the most, -1 never, and a read receipt « always » is not offered (no sender of the envelope yet).
	if err := s.WriteMarkReadDelay(ctx, 3600); err != nil {
		t.Errorf("3600: %v", err)
	}
	if err := s.WriteMarkReadDelay(ctx, mail.MarkReadNever); err != nil {
		t.Errorf("never: %v", err)
	}
	if err := s.WriteReceiptPolicy(ctx, mail.ReceiptPolicy{Send: mail.ReceiptsAlways}); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("always: %v", err)
	}
	if !s.NoReceiptAlways() || !s.NoDedupe() {
		t.Errorf("the pages must not offer « always » nor a choice for the copies to oneself")
	}
}

// A setting is offered only when the core gives its properties.
func TestTheCardsAreOfferedByTheProperties(t *testing.T) {
	s, _, ctx := prefsWorld(t)
	for _, card := range []string{mail.CardCompose, mail.CardReminder, mail.CardList, mail.CardReading, mail.CardQuoting, mail.CardAfterDel, mail.CardOrder, mail.CardSending, mail.CardImages, mail.CardReceipts} {
		if !s.SettingOffered(ctx, card) {
			t.Errorf("%s is not offered by a core that gives it", card)
		}
	}
	if !s.SettingOffered(ctx, mail.CardArchiving) {
		t.Errorf("the archiving card (the main button) is offered by a core that gives sendAndArchive")
	}
}

// With no copy in Sent, the message is destroyed once submitted, and the browser holds it, not the core; with the copy, as before.
func TestNoCopyInSentDestroysTheMessageOnceSubmitted(t *testing.T) {
	s, f, ctx := prefsWorld(t)
	if err := s.Send(ctx, &mail.Compose{To: bob(), Subject: "a", Text: "b", Plain: true}); err != nil {
		t.Fatal(err)
	}
	if len(f.Submissions) != 1 {
		t.Fatalf("submissions = %v", f.Submissions)
	}
	id := f.Submissions[0]["emailId"].(string)
	if where := f.where(id); where[id] != "u-sent $mdnsent,$seen" {
		t.Errorf("with the copy kept: %v", where)
	}
	if s.UndoWindow(ctx) == 0 {
		t.Errorf("the copy kept: the core holds the message")
	}
	if err := s.WriteSending(ctx, false, ""); err != nil {
		t.Fatal(err)
	}
	if s.UndoWindow(ctx) != 0 {
		t.Errorf("no copy: the core holds nothing, the browser does")
	}
	if err := s.Send(ctx, &mail.Compose{To: bob(), Subject: "c", Text: "d", Plain: true}); err != nil {
		t.Fatal(err)
	}
	id2 := f.Submissions[1]["emailId"].(string)
	if where := f.where(id2); where[id2] != "gone" {
		t.Errorf("the second message has no copy in Sent: %v", where)
	}
	// A held send asks no hold of the core and gives nothing to take back.
	undo, err := s.SendHeld(ctx, &mail.Compose{To: bob(), Subject: "e", Text: "f", Plain: true}, 10_000_000_000)
	if err != nil || undo != "" {
		t.Errorf("SendHeld without a copy = %q, %v", undo, err)
	}
	if _, held := f.Submissions[2]["envelope"]; held {
		t.Errorf("the message was held by the core: %v", f.Submissions[2])
	}
	// The answer to a message is marked answered all the same: the copy has nothing to do with it.
	if err := s.Send(ctx, &mail.Compose{To: bob(), Subject: "Re: g", Text: "h", Plain: true, Origin: "m3", ReplyType: "r"}); err != nil {
		t.Fatal(err)
	}
	if w := f.where("m3"); !strings.Contains(w["m3"], "$answered") {
		t.Errorf("the message answered is marked answered, whatever the copy: %v", w)
	}
}

// A composition is sent once, with no copy in Sent as with one: the same composition sent twice (a double click, a reply lost and the same
// form sent again) is one submission, though the first message is no longer in the account to be found.
func TestNoCopyInSentSendsACompositionOnce(t *testing.T) {
	s, f, ctx := prefsWorld(t)
	if err := s.WriteSending(ctx, false, ""); err != nil {
		t.Fatal(err)
	}
	c := func() *mail.Compose {
		return &mail.Compose{Token: "tok-once", To: bob(), Subject: "a", Text: "b", Plain: true}
	}
	if err := s.Send(ctx, c()); err != nil {
		t.Fatal(err)
	}
	if err := s.Send(ctx, c()); err != nil { // the same form again
		t.Fatal(err)
	}
	if len(f.Submissions) != 1 {
		t.Errorf("%d submissions: the composition went twice", len(f.Submissions))
	}
	// Two clicks at once: the second waits for the first, then finds it made.
	c2 := func() *mail.Compose {
		return &mail.Compose{Token: "tok-two", To: bob(), Subject: "c", Text: "d", Plain: true}
	}
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- s.Send(ctx, c2()) }()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if len(f.Submissions) != 2 {
		t.Errorf("%d submissions after the double click: one more is expected", len(f.Submissions))
	}
}

// The copy is destroyed after the answer is read, by a call of its own: a refused destruction leaves the message in Sent, and the sending is
// not an error.
func TestADestructionRefusedLeavesTheMessageInSent(t *testing.T) {
	s, f, ctx := prefsWorld(t)
	if err := s.WriteSending(ctx, false, ""); err != nil {
		t.Fatal(err)
	}
	f.NoDestroy = true
	if err := s.Send(ctx, &mail.Compose{Token: "tok-keep", To: bob(), Subject: "a", Text: "b", Plain: true}); err != nil {
		t.Fatal(err)
	}
	id := f.Submissions[0]["emailId"].(string)
	if where := f.where(id); where[id] != "u-sent $mdnsent,$seen" {
		t.Errorf("the copy stays in Sent: %v", where)
	}
	// The same composition again is found by what is in the account: one submission.
	if err := s.Send(ctx, &mail.Compose{Token: "tok-keep", To: bob(), Subject: "a", Text: "b", Plain: true}); err != nil || len(f.Submissions) != 1 {
		t.Errorf("sent again: %v, %d submissions", err, len(f.Submissions))
	}
}

// The front's defaults stand when the Preferences cannot be read: the login does not fail, and the zero of Go is not a setting.
func TestTheDefaultsStandWhenThePreferencesCannotBeRead(t *testing.T) {
	s, f, ctx := prefsWorld(t)
	f.PrefsFail = true
	info, err := s.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !info.SaveToSent || !info.NewestFirst || !info.AttachmentReminder || info.AfterDelete != mail.SelectNext || info.QuotePrefix != ">" ||
		info.ReplyQuoting != (mail.Quoting{What: mail.QuoteBody, Headers: true}) {
		t.Errorf("Info with the Preferences unreadable = %+v", info)
	}
}

// The archiving card of the core is the main button only (the core keeps no archive folder), and the little calendar is offered with the
// calendars it is drawn from.
func TestTheArchivingCardIsTheButtonOnly(t *testing.T) {
	s, _, ctx := prefsWorld(t)
	if !s.SettingOffered(ctx, mail.CardArchiving) {
		t.Error("the main button is offered: the core has sendAndArchive")
	}
	if fp, err := s.FrontPrefs(ctx); err != nil || fp.NoMiniCalendar || !fp.NoArchiveFolder {
		t.Errorf("FrontPrefs = %+v, %v", fp, err)
	}
	var f *fakeCore
	s, f, ctx = loggedIn(t) // a core of before: its Preferences have none of these
	withCalendars(f)
	f.Prefs = map[string]any{"id": "singleton"} // no contract
	if s.SettingOffered(ctx, mail.CardArchiving) {
		t.Error("an older core does not offer the archiving card")
	}
	if err := s.WriteArchiving(ctx, "", true); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("WriteArchiving on an older core = %v", err)
	}
	if err := s.WriteMiniCalendar(ctx, true); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("WriteMiniCalendar on an older core = %v", err)
	}
}
