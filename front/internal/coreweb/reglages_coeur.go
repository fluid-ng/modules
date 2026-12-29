// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The settings of the webmail that the core keeps in its Preferences (the list is in docs/webmail-coeur.md). Each is
// written alone, by a patch of that property; the core refuses a value out of its list (invalidProperties), and the front refuses it first.
// A setting the core does not give is not offered (ErrNotOffered), and the page for it is not shown (SettingOffered).

// writePref writes properties the core must give: the account's Preferences are read first, and a setting the core does not keep is not offered.
func (s *Store) writePref(ctx context.Context, patch map[string]any, names ...string) error {
	p, offered, err := s.prefsFor(ctx)
	if err != nil {
		return err
	}
	if !offered || !p.has(names...) {
		return mail.ErrNotOffered
	}
	return s.prefsSet(ctx, patch)
}

// WriteDisplayImages sets whether the remote images always show (remoteImages).
func (s *Store) WriteDisplayImages(ctx context.Context, always bool) error {
	return s.writePref(ctx, map[string]any{"remoteImages": map[bool]string{true: "always", false: "blocked"}[always]}, "remoteImages")
}

// WriteByMessage sets how the list groups mail (groupBy).
func (s *Store) WriteByMessage(ctx context.Context, byMessage bool) error {
	return s.writePref(ctx, map[string]any{"groupBy": map[bool]string{true: "message", false: "conversation"}[byMessage]}, "groupBy")
}

// WriteAfterDelete sets what opens after a deletion or a move (afterRemoval).
func (s *Store) WriteAfterDelete(ctx context.Context, rule string) error {
	if mail.ReadAfterDelete(rule) != rule {
		return mail.ErrRefused
	}
	return s.writePref(ctx, map[string]any{"afterRemoval": rule}, "afterRemoval")
}

// WriteNewestFirst sets the order of a conversation's messages (newestFirst).
func (s *Store) WriteNewestFirst(ctx context.Context, newest bool) error {
	return s.writePref(ctx, map[string]any{"newestFirst": newest}, "newestFirst")
}

// WriteSending sets the copy of what is sent (saveSent). The copy that comes back when one writes to oneself (dedupe) is the core's delivery,
// not the front's: it is not a setting here, and a value asked for it is not kept.
func (s *Store) WriteSending(ctx context.Context, saveToSent bool, _ string) error {
	return s.writePref(ctx, map[string]any{"saveSent": saveToSent}, "saveSent")
}

// NoDedupe says that the copies sent to oneself are no choice here: the core's delivery decides, and the page does not offer one.
func (s *Store) NoDedupe() bool { return true }

// WriteSignatureBelow sets where the signature goes in a reply or a forward (signatureBelow).
func (s *Store) WriteSignatureBelow(ctx context.Context, below bool) error {
	return s.writePref(ctx, map[string]any{"signatureBelow": below}, "signatureBelow")
}

// WriteQuoting sets how a reply and a forward include the message they answer, and the character before each row of the text (replyQuoting,
// forwardQuoting, quotePrefix). The core keeps a forward's text or the message attached only, and the character is one of two.
func (s *Store) WriteQuoting(ctx context.Context, reply, forward mail.Quoting, prefix string) error {
	if prefix != ">" && prefix != "|" {
		return mail.ErrRefused
	}
	if forward.What != mail.QuoteBody && forward.What != mail.QuoteAttach {
		return mail.ErrRefused
	}
	r, f := quotingRowOf(reply), quotingRowOf(forward)
	return s.writePref(ctx, map[string]any{"replyQuoting": r, "forwardQuoting": f, "quotePrefix": prefix}, "replyQuoting", "forwardQuoting", "quotePrefix")
}

// WriteAttachmentReminder sets the reminder of a forgotten attachment (attachmentReminder).
func (s *Store) WriteAttachmentReminder(ctx context.Context, on bool) error {
	return s.writePref(ctx, map[string]any{"attachmentReminder": on}, "attachmentReminder")
}

// MarkReadDelay says when an opened conversation becomes read (markReadAfterSeconds): 0 at once, n seconds, MarkReadNever never.
func (s *Store) MarkReadDelay(ctx context.Context) (int, error) {
	p, offered, err := s.prefsFor(ctx)
	if err != nil {
		return 0, err
	}
	if !offered || !p.has("markReadAfterSeconds") {
		return 0, mail.ErrNotOffered
	}
	return *p.MarkReadAfterSeconds, nil
}

// WriteMarkReadDelay sets it: -1, 0, or 1 to MarkReadMax seconds. A longer delay is refused, not cut.
func (s *Store) WriteMarkReadDelay(ctx context.Context, seconds int) error {
	if seconds != mail.MarkReadNever && (seconds < 0 || seconds > mail.MarkReadMax) {
		return mail.ErrRefused
	}
	return s.writePref(ctx, map[string]any{"markReadAfterSeconds": seconds}, "markReadAfterSeconds")
}

// colorsOfCore are the accent colors by the name the core gives them; the front's "" is the default blue.
var colorsOfCore = map[string]string{"": "blue", "violet": "violet", "rose": "pink", "rouge": "red", "orange": "orange", "jaune": "yellow", "vert": "green", "graphite": "graphite"}

// FrontPrefs reads what the core keeps of the page's own settings: where the quick reply goes, the single-key shortcuts and the accent color.
// The archive folder and the mini calendar are not kept (NoMiniCalendar, and the card of the archiving is not offered).
func (s *Store) FrontPrefs(ctx context.Context) (mail.FrontPrefs, error) {
	p, offered, err := s.prefsFor(ctx)
	if err != nil {
		return mail.FrontPrefs{}, err
	}
	if !offered || !(p.has("quickReply") || p.has("singleKeyShortcuts") || p.has("accentColor") || p.has("miniCalendar") || p.has("sendAndArchive")) {
		return mail.FrontPrefs{}, mail.ErrNotOffered
	}
	out := mail.FrontPrefs{NoArchiveFolder: true}
	// The little calendar is drawn from the calendars the core holds: it is offered with them.
	if j, _, err := s.jmapSession(ctx); err != nil || !j.calendarsOffered() || !p.has("miniCalendar") {
		out.NoMiniCalendar = true
	}
	out.MiniCalendar = p.MiniCalendar != nil && *p.MiniCalendar && !out.NoMiniCalendar
	out.SendArchive = p.SendAndArchive != nil && *p.SendAndArchive
	if p.QuickReply != nil {
		switch *p.QuickReply {
		case "off":
			out.QuickOff = true
		case "above":
			out.QuickPlace = mail.QuickAbove
		case "below":
			out.QuickPlace = mail.QuickBelow
		}
	}
	if p.SingleKeyShortcuts != nil {
		out.NoKeys = !*p.SingleKeyShortcuts
	}
	if p.AccentColor != nil {
		for front, core := range colorsOfCore {
			if core == *p.AccentColor {
				out.Color = front
			}
		}
	}
	return out, nil
}

// WriteQuickReply sets where the quick reply goes, or none (quickReply).
func (s *Store) WriteQuickReply(ctx context.Context, off bool, place string) error {
	v := "order"
	switch {
	case off:
		v = "off"
	case place == mail.QuickAbove:
		v = "above"
	case place == mail.QuickBelow:
		v = "below"
	case place != mail.QuickByOrder:
		return mail.ErrRefused
	}
	return s.writePref(ctx, map[string]any{"quickReply": v}, "quickReply")
}

// WriteKeys sets whether the shortcuts of a single key are off (singleKeyShortcuts).
func (s *Store) WriteKeys(ctx context.Context, off bool) error {
	return s.writePref(ctx, map[string]any{"singleKeyShortcuts": !off}, "singleKeyShortcuts")
}

// WriteColor sets the accent color (accentColor).
func (s *Store) WriteColor(ctx context.Context, color string) error {
	core, ok := colorsOfCore[color]
	if !ok {
		return mail.ErrRefused
	}
	return s.writePref(ctx, map[string]any{"accentColor": core}, "accentColor")
}

// WriteMiniCalendar sets the little calendar at the bottom of the mail's folders (miniCalendar).
func (s *Store) WriteMiniCalendar(ctx context.Context, on bool) error {
	return s.writePref(ctx, map[string]any{"miniCalendar": on}, "miniCalendar")
}

// WriteArchiving sets the main button of a reply or a forward, « Envoyer et archiver » (sendAndArchive). The archive folder is not kept by the
// core: the card does not offer it (NoArchiveFolder), and one that is given is not kept.
func (s *Store) WriteArchiving(ctx context.Context, _ string, sendArchive bool) error {
	return s.writePref(ctx, map[string]any{"sendAndArchive": sendArchive}, "sendAndArchive")
}

// ReceiptPolicy is what the front does with the read receipts asked of the account: it asks each time, or sends none (receiptReply), and a
// new message asks for one or not (requestReceipts). « always » is not offered: it needs the sender of the envelope, which the core does not
// give yet (RFC 8098, 2.1: ask when the address of the request differs from the Return-Path).
func (s *Store) ReceiptPolicy(ctx context.Context) (mail.ReceiptPolicy, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return mail.ReceiptPolicy{}, err
	}
	_, offered := j.Capabilities[capMDN]
	out := mail.ReceiptPolicy{Enabled: offered, Send: mail.ReceiptsAsk}
	p, ok, err := s.prefsFor(ctx)
	if err != nil || !ok || !p.has("receiptReply", "requestReceipts") {
		return out, nil
	}
	if *p.ReceiptReply == "never" {
		out.Send = mail.ReceiptsNever
	}
	out.Request = *p.RequestReceipts
	return out, nil
}

// WriteReceiptPolicy sets the answer to a read receipt asked, and whether a new message asks for one.
func (s *Store) WriteReceiptPolicy(ctx context.Context, p mail.ReceiptPolicy) error {
	reply := ""
	switch p.Send {
	case mail.ReceiptsAsk:
		reply = "ask"
	case mail.ReceiptsNever:
		reply = "never"
	case mail.ReceiptsAlways:
		return mail.ErrNotOffered
	default:
		return mail.ErrRefused
	}
	return s.writePref(ctx, map[string]any{"receiptReply": reply, "requestReceipts": p.Request}, "receiptReply", "requestReceipts")
}

// NoReceiptAlways says that « always send a read receipt » is not offered: the core does not give the Return-Path yet.
func (s *Store) NoReceiptAlways() bool { return true }

// WriteAbsenceReminder sets the reminder, at the sign-in, that the automatic reply is on (vacationReminder).
func (s *Store) WriteAbsenceReminder(ctx context.Context, remind bool) error {
	return s.writePref(ctx, map[string]any{"vacationReminder": remind}, "vacationReminder")
}

// NoClassic says that the settings are the core's, not the classic version's: the pages say they apply to the account on all its devices.
func (s *Store) NoClassic() bool { return true }

// Unoffered says what the core does not hold yet for the webmail (the keys of mail.Unoffering): the files and the tasks, the external accounts, the forwarding, the
// lists of blocked and allowed senders, the import and the export of an archive. The menus leave them out; each leaves this list with the
// batch that offers it.
func (s *Store) Unoffered(key string) bool {
	switch key {
	case mail.UnofferedFiles, mail.UnofferedTasks, mail.UnofferedAccounts, mail.UnofferedForwarding, mail.UnofferedBlocked, mail.UnofferedArchive, mail.UnofferedCalendarNewEvent, mail.UnofferedCalendarRights, mail.UnofferedInvitations, mail.UnofferedSharedSearch:
		return true
	}
	return false
}

// SearchPrefs says whether a search of the whole account also looks into the junk and into the trash (searchJunk, searchTrash). The shared
// folders are not offered: the front's search reads the account's own mail, and a setting that changed nothing would not be shown.
func (s *Store) SearchPrefs(ctx context.Context) (mail.SearchPrefs, error) {
	p, offered, err := s.prefsFor(ctx)
	if err != nil {
		return mail.SearchPrefs{}, err
	}
	if !offered || !p.has("searchJunk", "searchTrash") {
		return mail.SearchPrefs{}, mail.ErrNotOffered
	}
	return mail.SearchPrefs{Junk: *p.SearchJunk, JunkOffered: true, Trash: *p.SearchTrash}, nil
}

// WriteSearchPrefs sets them; what the shared folders ask is not kept.
func (s *Store) WriteSearchPrefs(ctx context.Context, p mail.SearchPrefs) error {
	return s.writePref(ctx, map[string]any{"searchJunk": p.Junk, "searchTrash": p.Trash}, "searchJunk", "searchTrash")
}
