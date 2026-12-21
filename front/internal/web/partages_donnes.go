// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The shares the account gives, as Classic's Préférences › Partage lists them (« Dossiers partagés
// par moi », ZmSharingView.showGrants): with whom, which folder, its kind, the rights, and the
// actions Modifier, Renvoyer and Retirer. Modifier changes the rights, as ZmSharePropsDialog does;
// Retirer asks first, as ZmRevokeShareDialog does. Both offer to tell the grantee by a message,
// which the server writes (SendShareNotification, action « edit » or « revoke »). A word goes
// with the first only: the server leaves it out of a revoke notice, which Classic writes itself.

// maxNoteShare bounds the word added to a message.
const maxNoteShare = 2000

// GivenView is a row: a folder of the account and one who sees it.
type GivenView struct {
	Folder mail.Folder
	Kind   string
	Access mail.Access
	lang   *i18n.Lang // the language of the page; English when nil
	// offered are the rights the source gives; none says the three. notifies: the source tells the grantee itself.
	offered  []string
	notifies bool
}

// Tell says whether a message can go to the grantee, from this source: a source that tells the grantee itself sends none.
func (v GivenView) Tell() bool { return v.Access.Notifiable() && !v.notifies }

// Editable says whether the share dialog can change it: an account or a list, as in Classic,
// which edits neither the public, nor all, nor a guest.
func (v GivenView) Editable() bool {
	return !v.Access.Gone && (v.Access.Type == mail.GranteeUser || v.Access.Type == mail.GranteeGroup)
}

// Rights are those offered, the grant's chosen; rights the server set otherwise stay chosen
// under the name of what they allow.
func (v GivenView) Rights() []Choice {
	var out []Choice
	offered := v.offered
	if len(offered) == 0 {
		offered = []string{mail.ReadRight, mail.WriteRight, mail.ManageRight}
	}
	for _, d := range offered {
		out = append(out, Choice{Value: d, Label: v.lang.T(mail.RightsKey(d)), Selected: mail.RightsKey(d) == mail.RightsKey(v.Access.Rights)})
	}
	return out
}

// kindOfView names a folder's module.
func kindOfView(view string) string {
	switch view {
	case "contact":
		return i18n.Mark("Contacts")
	case "appointment":
		return i18n.Mark("Calendar")
	case "task":
		return i18n.Mark("Tasks")
	case "document":
		return i18n.Mark("Files")
	}
	return i18n.Mark("Mail")
}

// sharesGiven lists the rows, sorted as Classic sorts them (sortCompareGrant): by grantee, then
// by folder.
func (s *Server) sharesGiven(ctx context.Context) ([]GivenView, error) {
	given, err := s.store.SharesGiven(ctx)
	if err != nil || len(given) == 0 {
		return nil, err
	}
	var out []GivenView
	seen := map[string]bool{}
	for _, read := range []func(context.Context) ([]mail.Folder, error){s.store.Folders, s.store.AddressBooks, s.store.ListsTasks, s.store.FoldersFiles, s.store.Calendars} {
		folders, err := read(ctx)
		if errors.Is(err, mail.ErrNotOffered) {
			continue // a source that shares without serving tasks, files or calendars: nothing of them is shared
		}
		if err != nil {
			return nil, err
		}
		for _, f := range folders {
			if f.Share || f.Link || seen[f.ID] {
				continue
			}
			seen[f.ID] = true
			for _, a := range given[f.ID] {
				a.Expires = a.Expires.In(s.store.Timezone(ctx))
				out = append(out, GivenView{Folder: f, Kind: i18n.From(ctx).T(kindOfView(f.View)), Access: a, lang: i18n.From(ctx),
					offered: s.offeredRights(ctx), notifies: s.notifiesItself()})
			}
		}
	}
	slices.SortStableFunc(out, func(a, b GivenView) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Access.Label(i18n.From(ctx))), strings.ToLower(b.Access.Label(i18n.From(ctx)))),
			strings.Compare(strings.ToLower(a.Folder.Name), strings.ToLower(b.Folder.Name)))
	})
	return out, nil
}

// writeGiven revokes a share or sends its message again. The grant is looked for among the
// account's: the message goes to its grantee, never to an address of the form.
func (s *Server) writeGiven(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	folder, zid := r.PostFormValue("dossier"), r.PostFormValue("zid")
	given, err := s.store.SharesGiven(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	i := slices.IndexFunc(given[folder], func(a mail.Access) bool { return a.ID == zid })
	if i < 0 {
		s.refuseSetting(w, r, "partages", lang(r).T("This share no longer exists: the page has just been reloaded."), func(*SettingsView) {})
		return
	}
	a := given[folder][i]
	note := strings.TrimSpace(r.PostFormValue("mot"))
	if utf8.RuneCountInString(note) > maxNoteShare {
		s.refuseSetting(w, r, "partages", lang(r).T("The note to add is too long."), func(*SettingsView) {})
		return
	}
	// tell sends the message the box asks for, and says what became of it.
	tell := func(action, done string) string {
		if r.PostFormValue("prevenir") == "" || !a.Notifiable() || s.notifiesItself() {
			return done
		}
		if err := s.store.NotifyShare(ctx, folder, a.Name, action, note); err != nil {
			s.log.Warn("share notice", "action", action, "err", err)
			return done + "-sans-avis"
		}
		return done + "-prevenu"
	}
	ok := ""
	switch r.PostFormValue("op") {
	case "droits":
		rights := r.PostFormValue("droits")
		if !(GivenView{Access: a}).Editable() || !mail.ValidRight(rights) {
			s.refuseSetting(w, r, "partages", lang(r).T("These rights cannot be given here."), func(*SettingsView) {})
			return
		}
		for _, kept := range []string{mail.PrivateRight, mail.FreeBusyRight} {
			if strings.Contains(a.Rights, kept) {
				rights += kept // what the form does not offer stays as it was
			}
		}
		if err := s.store.ChangeRights(ctx, folder, a, rights); err != nil {
			s.failure(w, r, err)
			return
		}
		ok = tell(mail.ShareEdit, "partage-modifie")
	case "retirer":
		// The server writes a revoke notice without the word (ShareInfo.genRevokePart): none is sent.
		note = ""
		switch err := s.revokeAccess(ctx, folder, zid); {
		case errors.Is(err, errAccessKept):
			s.refuseSetting(w, r, "partages", lang(r).T(accessKept), func(*SettingsView) {})
			return
		case err != nil:
			s.failure(w, r, err)
			return
		}
		ok = tell(mail.ShareRevoke, "partage-retire")
	case "renvoyer":
		if !a.Notifiable() || s.notifiesItself() {
			s.refuseSetting(w, r, "partages", lang(r).T("No message can go to this share."), func(*SettingsView) {})
			return
		}
		if err := s.store.NotifyShare(ctx, folder, a.Name, mail.ShareNew, ""); err != nil {
			s.failure(w, r, err)
			return
		}
		ok = "partage-renvoye"
	default:
		http.Error(w, lang(r).T("Unknown action."), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, s.prefix+"/reglages/partages?ok="+ok+"#partages-donnes", http.StatusSeeOther)
}
