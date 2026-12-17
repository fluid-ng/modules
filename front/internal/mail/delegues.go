// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	netmail "net/mail"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// Delegate is an address the account lets send for it, as Classic's « Délégués » list them
// (ZmAccountsPage): in its name (sendAs: the message seems to come from the account), on its
// behalf (sendOnBehalfOf: « X de la part de Y »), or both. The server finds the account, or the
// distribution list, at that address.
type Delegate struct {
	Address      string
	As, OnBehalf bool
}

// The account rights behind them (GrantRights, GetRights).
const (
	RightSendAs       = "sendAs"
	RightSendOnBehalf = "sendOnBehalfOf"
)

// ErrNoSuchAccount: the server has no account, nor list, at that address. A right to send goes only
// to one of its own.
var ErrNoSuchAccount = i18n.New("no account of this server at this address")

// Rights says what the delegate may do, in the words of the settings.
func (d Delegate) Rights() string {
	switch {
	case d.As && d.OnBehalf:
		return i18n.Mark("in your name and on your behalf")
	case d.As:
		return i18n.Mark("in your name")
	case d.OnBehalf:
		return i18n.Mark("on your behalf")
	}
	return ""
}

// ReadDelegate reads the form that adds one: an address, and at least one right. me is the
// account: it has every right on itself already.
func ReadDelegate(l *i18n.Lang, typed string, as, onBehalf bool, me string) (Delegate, string) {
	typed = strings.TrimSpace(typed)
	if typed == "" {
		return Delegate{}, l.T("Give the person's address.")
	}
	a, err := netmail.ParseAddress(typed)
	if err != nil {
		return Delegate{}, l.Tf("This address is not valid: %s", typed)
	}
	if strings.EqualFold(a.Address, me) {
		return Delegate{}, l.T("This is your own account: it already has these rights.")
	}
	if !as && !onBehalf {
		return Delegate{}, l.T("Choose at least one right: in your name, or on your behalf.")
	}
	return Delegate{Address: a.Address, As: as, OnBehalf: onBehalf}, ""
}
