// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	netmail "net/mail"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// Forwarding is Classic's « Faire suivre une copie à » (zimbraPrefMailForwardingAddress, addresses
// apart by commas) and « Supprimer la copie locale du mail » (zimbraPrefMailLocalDeliveryDisabled).
// The class of service offers it or not (zimbraFeatureMailForwardingEnabled), and bounds it
// (zimbraMailForwardingAddressMaxNumAddrs, zimbraMailForwardingAddressMaxLength). Own are the
// account's addresses: forwarding to one of them would loop.
type Forwarding struct {
	Enabled             bool
	Addresses           []string
	NoLocalCopy         bool
	MaxAddrs, MaxLength int
	Own                 []string
}

// The server's defaults for the bounds, when it gives none.
const (
	ForwardingMaxAddrs  = 100
	ForwardingMaxLength = 4096
)

// ForwardingValue is the preference's value: the addresses apart by commas, as the server splits
// them.
func ForwardingValue(addresses []string) string { return strings.Join(addresses, ",") }

// ReadForwarding reads what was typed for the account f describes: plain addresses apart by
// commas, semicolons or spaces, once each. It says what is wrong with them. Without an address,
// no local copy cannot be asked: the mail would be lost, and Classic unticks it.
func (f Forwarding) ReadForwarding(l *i18n.Lang, typed string, noLocalCopy bool) ([]string, bool, string) {
	var out []string
	for _, a := range strings.FieldsFunc(typed, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r' }) {
		p, err := netmail.ParseAddress(a)
		switch {
		case err != nil || p.Address != a:
			return nil, false, l.Tf("This is not an address: %s.", a)
		case slices.ContainsFunc(f.Own, func(o string) bool { return strings.EqualFold(o, a) }):
			return nil, false, l.Tf("Mail cannot be forwarded to this account itself: %s.", a)
		case !slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, a) }):
			out = append(out, a)
		}
	}
	switch {
	case len(out) > f.MaxAddrs:
		return nil, false, l.Tf("The server allows %d forwarding addresses at most.", f.MaxAddrs)
	case len(ForwardingValue(out)) > f.MaxLength:
		return nil, false, l.Tf("The server allows %d characters at most for the forwarding addresses.", f.MaxLength)
	}
	return out, noLocalCopy && len(out) > 0, ""
}

// NeedsConfirming says whether saving sends mail somewhere it did not go, or stops keeping it
// here: an address added, or the local copy dropped.
func (f Forwarding) NeedsConfirming(addresses []string, noLocalCopy bool) bool {
	for _, a := range addresses {
		if !slices.ContainsFunc(f.Addresses, func(o string) bool { return strings.EqualFold(o, a) }) {
			return true
		}
	}
	return noLocalCopy && !f.NoLocalCopy
}
