// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// InvitationsView is the card « Invitations » of the calendar's settings, Classic's three
// preferences: added by themselves, the refusal to who may not invite, a copy elsewhere.
type InvitationsView struct {
	mail.Invitations
	Typed string // the addresses as the field shows them
}

// TargetsSentence says whom the refusal goes to, as the server applies it.
func (v InvitationsView) TargetsSentence() string {
	switch v.DeniedTargets {
	case mail.DeniedSameDomain:
		return i18n.Mark("The refusal only goes to the addresses of your domain.")
	case mail.DeniedAll:
		return i18n.Mark("The refusal goes to any sender, even an outside one.")
	}
	return i18n.Mark("The refusal only goes to the addresses of this server.")
}

// KeptText names the outside addresses kept while the mail's forwarding is off.
func (v InvitationsView) KeptText() string { return strings.Join(v.Kept(), ", ") }

func invitationsView(i mail.Invitations) *InvitationsView {
	return &InvitationsView{Invitations: i, Typed: strings.Join(i.ForwardTo, "\n")}
}

// invitations reads the card; unreadable, it is not offered.
func (s *Server) invitations(ctx context.Context) *InvitationsView {
	i, err := s.store.Invitations(ctx)
	if err != nil {
		s.log.Warn("calendar invitations", "err", err)
		return nil
	}
	return invitationsView(i)
}

// writeInvitations writes the card. The outside addresses follow the mail's forwarding: offered by
// the class of service, or kept from before; what is refused writes nothing, the typed kept.
func (s *Server) writeInvitations(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	current, err := s.store.Invitations(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	typed := r.PostFormValue("transfert")
	addresses, problem := current.ReadForwardTo(lang(r), typed)
	if problem != "" {
		s.refuseSetting(w, r, "agenda", problem, func(v *SettingsView) {
			if v.Invitations != nil {
				v.Invitations.Typed = typed
			}
		})
		return
	}
	want := current
	want.AutoAdd, want.DeniedReply, want.ForwardTo = r.PostFormValue("ajout") == "1", r.PostFormValue("refus") == "1", addresses
	if err := s.store.WriteInvitations(ctx, want); err != nil {
		s.failure(w, r, err)
		return
	}
	http.Redirect(w, r, s.prefix+"/reglages/agenda?ok=invitations#invitations", http.StatusSeeOther)
}
