// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	netmail "net/mail"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// Invitations are Classic's invitation preferences (Préférences › Agenda, ZmCalendarApp): an
// invitation added to the calendar by itself, a refusal sent to who may not invite, and a copy of
// each invitation to other addresses.
type Invitations struct {
	AutoAdd     bool // zimbraPrefCalendarAutoAddInvites: added as tentative
	DeniedReply bool // zimbraPrefCalendarSendInviteDeniedAutoReply
	// DeniedTargets is whom that refusal may go to, the value the server applies
	// (zimbraPrefCalendarAllowedTargetsForInviteDeniedAutoReply): DeniedInternal, DeniedSameDomain
	// or DeniedAll. The front reads it and never writes it: the administrator chooses it.
	DeniedTargets string
	ForwardTo     []string // zimbraPrefCalendarForwardInvitesTo
	// Forwarding is the mail's: the outside addresses follow its feature and its bound, and the
	// account's own addresses, where a copy would loop, are its Own.
	Forwarding Forwarding
}

// Whom the refusal may go to (zimbraPrefCalendarAllowedTargetsForInviteDeniedAutoReply).
const (
	DeniedInternal   = "internal"
	DeniedSameDomain = "sameDomain"
	DeniedAll        = "all"
)

// Inside says whether an address is in one of the account's domains, its name's or an alias's.
func (i Invitations) Inside(address string) bool {
	domain := func(a string) string {
		_, d, _ := strings.Cut(strings.ToLower(a), "@")
		return d
	}
	d := domain(address)
	return slices.ContainsFunc(i.Forwarding.Own, func(o string) bool { return domain(o) == d })
}

// Kept are the outside addresses the invitations still go to while the mail's forwarding is off:
// set before, or elsewhere. They stay until taken out.
func (i Invitations) Kept() []string {
	if i.Forwarding.Enabled {
		return nil
	}
	var out []string
	for _, a := range i.ForwardTo {
		if !i.Inside(a) {
			out = append(out, a)
		}
	}
	return out
}

// ReadForwardTo reads the addresses typed: plain addresses apart by commas, semicolons, spaces or
// lines, once each. The outside addresses follow the mail's forwarding: offered by the class of
// service, or already there; the account's own are refused; their number is the forwarding's bound.
func (i Invitations) ReadForwardTo(l *i18n.Lang, typed string) ([]string, string) {
	var out []string
	same := func(a string) func(string) bool { return func(o string) bool { return strings.EqualFold(o, a) } }
	for _, a := range strings.FieldsFunc(typed, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r' }) {
		p, err := netmail.ParseAddress(a)
		switch {
		case err != nil || p.Address != a:
			return nil, l.Tf("This is not an address: %s.", a)
		case slices.ContainsFunc(i.Forwarding.Own, same(a)):
			return nil, l.Tf("Invitations cannot be forwarded to this account itself: %s.", a)
		case !i.Forwarding.Enabled && !i.Inside(a) && !slices.ContainsFunc(i.ForwardTo, same(a)):
			return nil, l.Tf("The forwarding of mail is off for this account: invitations only go to the addresses of your domain. Refused: %s.", a)
		case !slices.ContainsFunc(out, same(a)):
			out = append(out, a)
		}
	}
	if len(out) > i.Forwarding.MaxAddrs {
		return nil, l.Tf("The server allows %d forwarding addresses at most.", i.Forwarding.MaxAddrs)
	}
	return out, ""
}
