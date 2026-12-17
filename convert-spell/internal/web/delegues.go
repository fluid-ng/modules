// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// DelegatesView is the Délégués section. A right given waits for a confirmation that names it: the
// delegate could then write as the account.
type DelegatesView struct {
	List         []mail.Delegate
	Typed        string // the address as the field shows it
	As, OnBehalf bool   // the rights ticked
	Confirm      bool
	Pending      mail.Delegate // what the confirmation gives
}

// saveDelegates adds a delegate, after its confirmation, or takes a right back, without one, as
// removing a forwarding address needs none. Each change is told to the delegate, as Classic does.
func (s *Server) saveDelegates(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	switch r.PostFormValue("op") {
	case "ajouter":
		typed, as, onBehalf := r.PostFormValue("adresse"), r.PostFormValue("en-nom") == "1", r.PostFormValue("de-part") == "1"
		keep := func(v *SettingsView) {
			if v.Delegates != nil {
				v.Delegates.Typed, v.Delegates.As, v.Delegates.OnBehalf = typed, as, onBehalf
			}
		}
		d, problem := mail.ReadDelegate(lang(r), typed, as, onBehalf, s.account(r))
		if problem != "" {
			s.refuseSetting(w, r, "delegues", problem, keep)
			return
		}
		if r.PostFormValue("confirme") != "1" {
			v, ok := s.viewSettings(w, r, "delegues")
			if !ok {
				return
			}
			v.Delegates = &DelegatesView{Confirm: true, Pending: d}
			s.render(w, r, "reglages", v)
			return
		}
		err := s.store.GrantSend(ctx, d)
		if errors.Is(err, mail.ErrNoSuchAccount) {
			s.refuseSetting(w, r, "delegues", lang(r).Tf("No account of this server has the address %s: a right to send is only given to an account of the same server.", d.Address), keep)
			return
		}
		if err != nil {
			s.failure(w, r, err)
			return
		}
		s.doneDelegates(w, r, "delegue", s.noticeDelegate(ctx, d, true))
	case "retirer":
		right := r.PostFormValue("droit")
		d := mail.Delegate{Address: strings.TrimSpace(r.PostFormValue("adresse")), As: right == "en-nom", OnBehalf: right == "de-part"}
		if d.Address == "" || !d.As && !d.OnBehalf {
			http.Error(w, lang(r).T("Unknown setting."), http.StatusBadRequest)
			return
		}
		if err := s.store.RevokeSend(ctx, d); err != nil {
			s.failure(w, r, err)
			return
		}
		s.doneDelegates(w, r, "delegue-retire", s.noticeDelegate(ctx, d, false))
	case "copie":
		target := r.PostFormValue("copie")
		if mail.ReadDelegatedSave(target) != target {
			http.Error(w, lang(r).T("Unknown setting."), http.StatusBadRequest)
			return
		}
		if err := s.store.WriteDelegatedSave(ctx, target); err != nil {
			s.failure(w, r, err)
			return
		}
		http.Redirect(w, r, s.prefix+"/reglages/delegues?ok=copie-delegue", http.StatusSeeOther)
	default:
		http.Error(w, lang(r).T("Unknown setting."), http.StatusBadRequest)
	}
}

// doneDelegates goes back to the section, saying whether the delegate was told.
func (s *Server) doneDelegates(w http.ResponseWriter, r *http.Request, done string, told bool) {
	if !told {
		done += "-sans-avis"
	}
	http.Redirect(w, r, s.prefix+"/reglages/delegues?ok="+done, http.StatusSeeOther)
}

// noticeDelegate writes to the delegate, as Classic does (ZmAccountsPage._sendGrantRightsMessage):
// the rights given, or taken back, and where to use them. The rights stand whether it leaves or
// not: it says whether it did.
func (s *Server) noticeDelegate(ctx context.Context, d mail.Delegate, granted bool) bool {
	id, err := s.store.Identity(ctx)
	if err != nil {
		s.log.Warn("delegates: identity", "err", err)
		return false
	}
	name := cmp.Or(id.Name, id.Account)
	l := i18n.From(ctx)
	rights := l.T(map[[2]bool]string{{true, false}: i18n.Mark("send messages in their name"), {false, true}: i18n.Mark("send messages on their behalf"),
		{true, true}: i18n.Mark("send messages in their name and on their behalf")}[[2]bool{d.As, d.OnBehalf}])
	subject := l.Tf("%s lets you %s", name, rights)
	text := l.Tf("%s (%s) gave you the right to %s.\n\nTo use it, choose their address in the “From” field of the composer.", name, id.Account, rights)
	if !granted {
		subject = l.Tf("%s removes from you the right to %s", name, rights)
		text = l.Tf("%s (%s) took away from you the right to %s.", name, id.Account, rights)
	}
	if err := s.store.Send(ctx, &mail.Compose{To: []mail.Address{{Email: d.Address}}, Subject: subject, Text: text, Plain: true}); err != nil {
		s.log.Warn("delegates: notice", "err", err)
		return false
	}
	return true
}
