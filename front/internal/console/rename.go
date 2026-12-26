// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// Renaming an account (conception § 4.3). Deleting one goes through a lot (lots.go).

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// renameAccount gives an account a new address and, unless the administrator unticked it, keeps the
// old one as an alias: without it, mail sent to the old address is refused. The alias is a second
// action, with its own lines in the journal. The page carries the account's id: an address that
// names another account by the time the form comes back changes nothing.
func (s *Server) renameAccount(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	a, err := s.dir.Account(ctx, r.PathValue("compte"))
	if err != nil {
		s.notFound(w, r, se, "domaines", asAbsent(err))
		return
	}
	lg := lang(r)
	again := func(status int, message string) {
		s.accountAgain(w, r, se, a, status, &problem{lg.T(message), ""}, nil)
	}
	name := strings.ToLower(strings.TrimSpace(r.PostFormValue("adresse")))
	local, dom, _ := strings.Cut(name, "@")
	keep := r.PostFormValue("garder") == "on"
	switch {
	case a.ID == se.who.ID:
		again(http.StatusConflict, i18n.Mark("This is your own account: the console does not rename it, the session carries its address. Another administrator will do it."))
		return
	case r.PostFormValue("id") != a.ID:
		again(http.StatusConflict, i18n.Mark("This account is no longer the one the page showed: it was deleted, recreated or renamed in the meantime. Nothing was done."))
		return
	case local == "" || dom == "" || strings.Contains(dom, "@") || strings.ContainsAny(name, " \t/"):
		again(http.StatusBadRequest, i18n.Mark("Give the full new address, like firstname@domain."))
		return
	case name == a.Name:
		again(http.StatusBadRequest, i18n.Mark("This is already the address of the account."))
		return
	}
	if _, err := s.dir.Domain(ctx, dom); errors.Is(err, admin.ErrNotFound) {
		again(http.StatusNotFound, lg.Tf("The domain %s does not exist: create it first.", dom))
		return
	}
	then := " " + lg.T("The old address will no longer receive mail.")
	if keep {
		then = " " + lg.T("The old address stays an alias of the account.")
	}
	back := s.prefix + "/comptes/" + url.PathEscape(a.Name)
	if s.adminAccount(r, se, a) && !s.secondConfirmation(w, r, se, confirmable{Section: "domaines", Back: back,
		Fields: []string{"id", "adresse", "garder"}}, lg.Tf("Rename the account of the administrator %s to %s.", a.Name, name)+then) {
		return
	}
	t := &Target{Type: "account", ID: a.ID, Name: a.Name}
	act, err := s.begin(r, se, "account.rename", []string{"RenameAccount"}, t, admin.Attrs{"adresse": {a.Name}})
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	na, err := s.dir.RenameAccount(ctx, a.ID, name)
	var res map[string]any
	if err == nil {
		res = map[string]any{"adresse": na.Name}
	}
	act.End(err, res)
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.accountAgain(w, r, se, a, status, pb, nil)
		}
		return
	}
	// Its sessions in the console carry the old name: they end, and their tokens with them; the
	// administrator signs in again under the new address.
	s.endSessionsOf(a.ID, true)
	target := s.prefix + "/comptes/" + url.PathEscape(na.Name)
	if !keep {
		s.done(w, r, se, lg.Tf("Account renamed to %s. The old address, %s, no longer receives mail.", na.Name, a.Name), target)
		return
	}
	t = &Target{Type: "account", ID: na.ID, Name: na.Name}
	act, err = s.begin(r, se, "account.alias.add", []string{"AddAccountAlias"}, t, nil)
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	err = s.dir.AddAlias(ctx, na.ID, a.Name)
	act.End(err, map[string]any{"alias": a.Name})
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			pb.Message = lg.Tf("Account renamed to %s, but the old address did not become an alias: %s", na.Name, pb.Message)
			s.accountAgain(w, r, se, na, status, pb, nil)
		}
		return
	}
	s.done(w, r, se, lg.Tf("Account renamed to %s. The old address, %s, stays an alias.", na.Name, a.Name), target)
}

// endSessionsOf ends the console's sessions of an account, and revokes their tokens when asked: the
// tokens of an account that is gone open nothing any more.
func (s *Server) endSessionsOf(id string, revoke bool) {
	s.mu.Lock()
	var tokens []string
	for k, se := range s.sessions {
		if se.who.ID == id {
			delete(s.sessions, k)
			tokens = append(tokens, se.token)
		}
	}
	s.mu.Unlock()
	if revoke && len(tokens) > 0 {
		go s.revoke(context.Background(), tokens)
	}
}
