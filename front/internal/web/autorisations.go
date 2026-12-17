// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// RightsView is the card « Autorisations » of the calendar's settings, as Classic's
// (ZmCalendarPrefsPage): who may see the free and busy times, who may invite.
type RightsView struct {
	FreeBusy, Invite PermissionView
	Unmanaged        bool // other permissions, set elsewhere, count as well
}

// PermissionView is one right's choices, the one in force checked.
type PermissionView struct {
	Field, Legend, Note string // the form's name for it, its title, what its first choice lets out
	Who                 string
	Users               string // the accounts and lists named, one a line
	Choices             []Choice
}

// All are both rights, in the card's order.
func (v RightsView) All() []PermissionView { return []PermissionView{v.FreeBusy, v.Invite} }

// The choices, in Classic's order (ZmCalendarApp: CAL_FREE_BUSY_ACL, CAL_INVITE_ACL); the invitations
// have no « mon domaine », unless it is in force.
var (
	choicesFreeBusy = []Choice{{Value: mail.GranteePublic, Label: i18n.Mark("Everyone, even without an account")}, {Value: mail.GranteeAll, Label: i18n.Mark("The users of this server")},
		{Value: mail.GranteeDomain, Label: i18n.Mark("The users of my domain")}, {Value: mail.GranteeNone, Label: i18n.Mark("Nobody")},
		{Value: mail.GranteeUser, Label: i18n.Mark("Only these people or lists of this server")}}
	choicesInvite = []Choice{{Value: mail.GranteePublic, Label: i18n.Mark("Everyone, even without an account")}, {Value: mail.GranteeAll, Label: i18n.Mark("The users of this server")},
		{Value: mail.GranteeNone, Label: i18n.Mark("Nobody")}, {Value: mail.GranteeUser, Label: i18n.Mark("Only these people or lists of this server")}}
)

func permissionView(l *i18n.Lang, field, right string, aces []mail.ACE, choices []Choice) PermissionView {
	p := mail.PermissionOf(right, aces)
	if !slices.ContainsFunc(choices, func(c Choice) bool { return c.Value == p.Who }) {
		choices = slices.Insert(slices.Clone(choices), 2, Choice{Value: p.Who, Label: i18n.Mark("The users of my domain")})
	}
	v := PermissionView{Field: field, Who: p.Who, Users: strings.Join(p.Users, "\n")}
	for _, c := range choices {
		c.Label, c.Selected = l.T(c.Label), c.Value == p.Who
		v.Choices = append(v.Choices, c)
	}
	return v
}

func rightsView(l *i18n.Lang, aces []mail.ACE) *RightsView {
	v := &RightsView{FreeBusy: permissionView(l, "dispo", mail.RightFreeBusy, aces, choicesFreeBusy),
		Invite: permissionView(l, "invitation", mail.RightInvite, aces, choicesInvite), Unmanaged: mail.Unmanaged(aces)}
	v.FreeBusy.Legend = l.T("Who can see my busy and free hours")
	v.FreeBusy.Note = l.T("Only the busy and free hours, without the detail of the events. “Everyone, even without an account” makes them readable from the Internet, absences included. A calendar shared with the free/busy access shows your busy hours too.")
	v.Invite.Legend = l.T("Who can invite me to meetings")
	v.Invite.Note = l.T("“Everyone, even without an account” lets anyone invite you; depending on your settings, the invitation adds itself to your calendar.")
	return v
}

// writeRights reads the card and writes what changed, granting first, then revoking. Whatever
// fails, the card shows again what the server keeps, read anew, and never says it was saved.
func (s *Server) writeRights(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	current, err := s.store.CalendarRights(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	me := s.account(r)
	_, domain, _ := strings.Cut(me, "@")
	var grant, revoke []mail.ACE
	typed := map[string]string{}
	for _, f := range []struct {
		field, right string
		choices      []Choice
	}{{"dispo", mail.RightFreeBusy, choicesFreeBusy}, {"invitation", mail.RightInvite, choicesInvite}} {
		want := mail.Permission{Who: r.PostFormValue(f.field)}
		offered := permissionView(lang(r), f.field, f.right, current, f.choices).Choices
		if !slices.ContainsFunc(offered, func(c Choice) bool { return c.Value == want.Who }) {
			http.Error(w, lang(r).T("Unknown choice."), http.StatusBadRequest)
			return
		}
		if want.Who == mail.GranteeUser {
			typed[f.field] = r.PostFormValue(f.field + "-noms")
			users, problem := mail.ReadGrantees(lang(r), typed[f.field], me)
			if problem == "" && len(users) == 0 {
				problem = lang(r).T("Name at least one person or list, or choose “Nobody”.")
			}
			if problem != "" {
				s.refuseRights(w, r, problem, typed)
				return
			}
			want.Users = users
		}
		g, rv := mail.Changes(f.right, current, want, domain)
		grant, revoke = append(grant, g...), append(revoke, rv...)
	}
	if err := s.store.WriteRights(ctx, grant, revoke); err != nil {
		problem := lang(r).T("The saving did not go through: here is what the server keeps now.")
		if errors.Is(err, mail.ErrNoSuchAccount) {
			problem = lang(r).T("One of these addresses is neither an account nor a list of this server: nothing changed for it. Here is what the server keeps now.")
		} else {
			s.log.Warn("calendar permissions", "err", err)
		}
		s.refuseRights(w, r, problem, typed)
		return
	}
	http.Redirect(w, r, s.prefix+"/reglages/agenda?ok=autorisations", http.StatusSeeOther)
}

// refuseRights shows the calendar's settings again, the permissions read anew from the server,
// with what was typed in the lists.
func (s *Server) refuseRights(w http.ResponseWriter, r *http.Request, problem string, typed map[string]string) {
	s.refuseSetting(w, r, "agenda", problem, func(v *SettingsView) {
		if v.Rights == nil {
			return
		}
		for _, p := range []*PermissionView{&v.Rights.FreeBusy, &v.Rights.Invite} {
			if t, ok := typed[p.Field]; ok {
				p.Users = t
			}
		}
	})
}

// calendarRights reads the card's permissions; unreadable, the card is not offered.
func (s *Server) calendarRights(ctx context.Context) *RightsView {
	aces, err := s.store.CalendarRights(ctx)
	if err != nil {
		s.log.Warn("calendar permissions", "err", err)
		return nil
	}
	return rightsView(i18n.From(ctx), aces)
}
