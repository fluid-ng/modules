// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// parseProperties are what the core is asked of a message attached, by Email/parse (RFC 8621, 4.9): the properties of the reading that
// it can give of a blob. It has no id, no thread, no mailbox, no keywords and no date received: the date is the one it was sent.
var parseProperties = []string{"from", "to", "cc", "replyTo", "subject", "sentAt", "hasAttachment", "preview", "messageId",
	"textBody", "htmlBody", "attachments", "bodyValues"}

// parsedMessage is an Email as Email/parse gives it.
type parsedMessage struct {
	coreMessage
	SentAt string `json:"sentAt"`
}

// AttachedMessage loads a message attached to msg: its message/rfc822 part, read by Email/parse from the blob of the part, as it
// stands, without importing it. It shows the sender, the recipients, the date it was sent, the subject and the body.
//
// What it does not give is a part of the message attached. The ids of its parts (partId) are those of the message attached, not of the
// one that carries it, and the contract of the store serves a part from the address of the carrying message: giving one would link
// another part of the carrying message, so another file. Its files are therefore counted (UnofferedFiles) and not listed; a message
// attached to it is one of them: only one level is read.
func (s *Store) AttachedMessage(ctx context.Context, msg, part string) (*mail.Message, error) {
	if !mail.ValidPart(part) {
		return nil, mail.ErrNotFound
	}
	acct, raw, err := s.accountOf(ctx, msg)
	if err != nil {
		return nil, err
	}
	api := s.coreAccount(ctx, acct)
	_, rs, err := s.api(ctx, []string{capCore, capMail}, call("Email/get", map[string]any{"accountId": api, "ids": []string{raw},
		"properties": []string{"bodyStructure"}}, "e"))
	if err != nil {
		return nil, err
	}
	var got struct {
		List []struct {
			Structure corePartTree `json:"bodyStructure"`
		} `json:"list"`
	}
	if err := decode(rs[0], "Email/get", &got); err != nil {
		return nil, err
	}
	if len(got.List) == 0 {
		return nil, mail.ErrNotFound
	}
	p, ok := got.List[0].Structure.find(part)
	if !ok || p.BlobID == "" || !strings.EqualFold(p.Type, "message/rfc822") {
		return nil, mail.ErrNotFound
	}
	// The core gives the values of the body only when they are asked for (RFC 8621, 4.9, as for Email/get), and cuts them at the bound
	// that is asked: the same as for a message read (emails).
	_, rs, err = s.api(ctx, []string{capCore, capMail}, call("Email/parse", map[string]any{"accountId": api, "blobIds": []string{p.BlobID},
		"properties": parseProperties, "fetchTextBodyValues": true, "fetchHTMLBodyValues": true, "maxBodyValueBytes": maxBody}, "p"))
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Parsed map[string]parsedMessage `json:"parsed"`
	}
	if err := decode(rs[0], "Email/parse", &parsed); err != nil {
		return nil, err
	}
	e, ok := parsed.Parsed[p.BlobID]
	if !ok { // not parsable, or not found: the block says the message could not be read
		return nil, mail.ErrNotFound
	}
	return attachedOf(e), nil
}

// attachedOf gives the message attached as the reading shows it.
func attachedOf(e parsedMessage) *mail.Message {
	names, email, initials := sendersOf(e.From)
	out := mail.Message{Subject: e.Subject, From: names, Email: email, Initials: initials, Snippet: mail.Excerpt(e.Preview), Charge: true,
		To: namesOf(e.To), Cc: namesOf(e.Cc), ListTo: addressesOf(e.To), ListCc: addressesOf(e.Cc)}
	out.Date, _ = time.Parse(time.RFC3339, e.SentAt)
	if len(e.ReplyTo) > 0 {
		out.ReplyTo = mail.Address{Name: nameOf(e.ReplyTo[0]), Email: e.ReplyTo[0].Email}
	} else if len(e.From) > 0 {
		out.ReplyTo = mail.Address{Name: nameOf(e.From[0]), Email: e.From[0].Email}
	}
	if html := fillHTML(&out, e.coreMessage); len(html) == 0 {
		fillText(&out, e.coreMessage)
	}
	// Its files: counted, never listed (see AttachedMessage). A message that says it has one without naming it counts for one.
	out.UnofferedFiles = len(e.Parts)
	if out.UnofferedFiles == 0 && e.HasAttachment {
		out.UnofferedFiles = 1
	}
	return &out
}
