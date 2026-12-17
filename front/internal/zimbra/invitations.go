// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

const (
	prefAutoAddInvites = "zimbraPrefCalendarAutoAddInvites"
	prefDeniedReply    = "zimbraPrefCalendarSendInviteDeniedAutoReply"
	prefDeniedTargets  = "zimbraPrefCalendarAllowedTargetsForInviteDeniedAutoReply"
	prefForwardInvites = "zimbraPrefCalendarForwardInvitesTo"
)

// Invitations reads the invitation preferences (GetPrefs gives the values the account gets, its
// own or its class of service's), and the mail's forwarding the outside addresses follow.
func (s *Store) Invitations(ctx context.Context) (mail.Invitations, error) {
	f, err := s.Forwarding(ctx)
	if err != nil {
		return mail.Invitations{}, err
	}
	var rep struct {
		Attrs struct {
			AutoAdd *string    `json:"zimbraPrefCalendarAutoAddInvites"`
			Denied  string     `json:"zimbraPrefCalendarSendInviteDeniedAutoReply"`
			Targets string     `json:"zimbraPrefCalendarAllowedTargetsForInviteDeniedAutoReply"`
			Forward valuesPref `json:"zimbraPrefCalendarForwardInvitesTo"`
		} `json:"_attrs"`
	}
	if err := s.call(ctx, "GetPrefs", map[string]any{"_jsns": nsAccount, "pref": []any{map[string]any{"name": prefAutoAddInvites},
		map[string]any{"name": prefDeniedReply}, map[string]any{"name": prefDeniedTargets}, map[string]any{"name": prefForwardInvites}}}, &rep); err != nil {
		return mail.Invitations{}, err
	}
	a := rep.Attrs
	targets := a.Targets
	switch targets {
	case mail.DeniedInternal, mail.DeniedSameDomain, mail.DeniedAll:
	default:
		targets = mail.DeniedInternal // the class of service's default
	}
	return mail.Invitations{AutoAdd: a.AutoAdd == nil || strings.EqualFold(*a.AutoAdd, "TRUE"), DeniedReply: strings.EqualFold(a.Denied, "TRUE"),
		DeniedTargets: targets, ForwardTo: a.Forward, Forwarding: f}, nil
}

// WriteInvitations writes the three preferences the account chooses (ModifyPrefs); whom the
// refusal may go to is not among them. No address unsets the copy.
func (s *Store) WriteInvitations(ctx context.Context, i mail.Invitations) error {
	var forward any = ""
	if len(i.ForwardTo) > 0 {
		forward = i.ForwardTo
	}
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": nsAccount, "_attrs": map[string]any{
		prefAutoAddInvites: map[bool]string{true: "TRUE", false: "FALSE"}[i.AutoAdd],
		prefDeniedReply:    map[bool]string{true: "TRUE", false: "FALSE"}[i.DeniedReply],
		prefForwardInvites: forward}}, nil)
}
