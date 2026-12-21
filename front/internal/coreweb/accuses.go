// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

const capMDN = "urn:ietf:params:jmap:mdn"

var errNoReceipt = mail.Say(i18n.New("This message asks for no read receipt the server can send."))

var errReceiptLimit = mail.Say(i18n.New("The account has reached its limit of read receipts for the day."))

// ReceiptPolicy is what the front does with the read receipts that are asked of the account. The core keeps no preference about them
// and sends none by itself: the consent is the client's (RFC 8098, 2.1). The front therefore always asks, as the RFC advises, and
// asks for none of its own messages unless the writer ticks it. Nothing is offered where the core does not give MDN/send.
func (s *Store) ReceiptPolicy(ctx context.Context) (mail.ReceiptPolicy, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return mail.ReceiptPolicy{}, err
	}
	_, offered := j.Capabilities[capMDN]
	return mail.ReceiptPolicy{Enabled: offered, Send: mail.ReceiptsAsk}, nil
}

// SendReceipt sends the read receipt of a message (MDN/send, RFC 9007, 2.1), from the account's own identity, and marks the message
// $mdnsent by the patch the RFC requires of the call. The receipt of a message of a shared mailbox is not offered: the core's MDN/send
// is the account's own. A receipt already sent or queued is a receipt sent.
func (s *Store) SendReceipt(ctx context.Context, msg string) error {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return err
	}
	acct, raw, err := j.accountOf(msg)
	if err != nil {
		return err
	}
	if _, offered := j.Capabilities[capMDN]; !offered || acct != "" {
		return mail.ErrNotOffered
	}
	identity, err := s.identityFor(ctx, j.Username)
	if err != nil {
		return err
	}
	_, rs, err := s.api(ctx, []string{capCore, capMail, capMDN},
		call("MDN/send", map[string]any{
			"accountId":  j.mailAccount(),
			"identityId": identity,
			"send": map[string]any{"m": map[string]any{
				"forEmailId":  raw,
				"disposition": map[string]string{"actionMode": "manual-action", "sendingMode": "mdn-sent-manually", "type": "displayed"},
			}},
			"onSuccessUpdateEmail": map[string]any{"#m": map[string]any{"keywords/" + kwMDNSent: true}},
		}, "r"))
	if err != nil {
		return err
	}
	var got struct {
		NotSent map[string]setRefusal `json:"notSent"`
	}
	if err := decode(rs[0], "MDN/send", &got); err != nil {
		var me *MethodError
		if errors.As(err, &me) && (me.Type == "unknownMethod" || me.Type == "unknownCapability") {
			return mail.ErrNotOffered
		}
		return setError(err)
	}
	n, bad := got.NotSent["m"]
	if !bad {
		return nil
	}
	switch n.Type {
	case "mdnAlreadySent":
		return nil
	case "notFound": // no message of the account, or none that asks at an address the core can send to (RFC 9007, 2.1)
		return errNoReceipt
	case "forbidden":
		return mail.ErrNotOffered
	case "forbiddenFrom":
		return errForbiddenFrom
	case "rateLimit":
		return errReceiptLimit
	}
	return n.err()
}

// DeclineReceipt marks the message $mdnsent without sending anything, so that it is not asked again.
func (s *Store) DeclineReceipt(ctx context.Context, msg string) error {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return err
	}
	acct, raw, err := j.accountOf(msg)
	if err != nil {
		return err
	}
	if acct != "" {
		return mail.ErrNotOffered // it would mark the owner's message
	}
	return s.setEmails(ctx, j, acct, map[string]map[string]any{raw: {"keywords/" + kwMDNSent: true}}, nil)
}
