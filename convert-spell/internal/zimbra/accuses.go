// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"errors"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Read receipts, as Classic does them (ZmMailListController.sendReadReceipt): the server sends a
// report when asked (SendDeliveryReport), then marks the message \Notified (flag n). Declining
// marks it the same way, without sending, so that it is not asked again.

// ReceiptPolicy reads the feature from the attributes, and the two preferences.
func (s *Store) ReceiptPolicy(ctx context.Context) (mail.ReceiptPolicy, error) {
	var rep struct {
		Attrs struct {
			Attrs struct {
				Enabled string `json:"zimbraFeatureReadReceiptsEnabled"`
			} `json:"_attrs"`
		} `json:"attrs"`
		Prefs struct {
			Attrs struct {
				Send    string `json:"zimbraPrefMailSendReadReceipts"`
				Request string `json:"zimbraPrefMailRequestReadReceipts"`
			} `json:"_attrs"`
		} `json:"prefs"`
	}
	if err := s.call(ctx, "GetInfo", map[string]any{"_jsns": nsAccount, "sections": "attrs,prefs"}, &rep); err != nil {
		return mail.ReceiptPolicy{}, err
	}
	p := mail.ReceiptPolicy{Enabled: strings.EqualFold(rep.Attrs.Attrs.Enabled, "TRUE"),
		Send: rep.Prefs.Attrs.Send, Request: strings.EqualFold(rep.Prefs.Attrs.Request, "TRUE")}
	switch p.Send {
	case mail.ReceiptsAsk, mail.ReceiptsAlways:
	default:
		p.Send = mail.ReceiptsNever // missing or unknown: nothing goes
	}
	return p, nil
}

// WriteReceiptPolicy writes the preferences, for Classic too.
func (s *Store) WriteReceiptPolicy(ctx context.Context, p mail.ReceiptPolicy) error {
	switch p.Send {
	case mail.ReceiptsNever, mail.ReceiptsAsk, mail.ReceiptsAlways:
	default:
		return errors.New("zimbra: unknown read-receipt preference")
	}
	request := "FALSE"
	if p.Request {
		request = "TRUE"
	}
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": nsAccount, "_attrs": map[string]string{
		"zimbraPrefMailSendReadReceipts": p.Send, "zimbraPrefMailRequestReadReceipts": request}}, nil)
}

// SendReceipt sends the report; the server marks the message itself.
func (s *Store) SendReceipt(ctx context.Context, msg string) error {
	return s.call(ctx, "SendDeliveryReport", map[string]any{"_jsns": nsMail, "mid": msg}, nil)
}

// DeclineReceipt sets the flag n alone. MsgAction has no operation for it: « update » takes the
// whole set of flags, read again just before, as Classic sends them. The server keeps the system
// flags whatever is sent (MailItem.setTags), and the labels when none is named.
func (s *Store) DeclineReceipt(ctx context.Context, msg string) error {
	var rm struct {
		M []msgZ `json:"m"`
	}
	if err := s.call(ctx, "GetMsg", map[string]any{"_jsns": nsMail, "m": map[string]any{"id": msg}}, &rm); err != nil {
		return err
	}
	if len(rm.M) == 0 {
		return mail.ErrNotFound
	}
	flags := rm.M[0].F
	if strings.ContainsRune(flags, 'n') {
		return nil
	}
	return s.call(ctx, "MsgAction", map[string]any{"_jsns": nsMail, "action": map[string]any{"op": "update", "id": msg, "f": flags + "n"}}, nil)
}
