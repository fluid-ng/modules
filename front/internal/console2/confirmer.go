// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"net/http"
	"net/url"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The page that comes before the closing of an account and of a domain: it says what the gesture does, and the button that
// does it is on that page alone. The gesture itself, and its fresh proof, are the ones of the first tranche.

const tplConfirm = "confirmer"

func (s *Server) routesConfirm(mux *http.ServeMux) {
	p := s.prefix
	mux.HandleFunc("GET "+p+"/comptes/{id}/fermer", s.require(s.accountClosePage))
	mux.HandleFunc("GET "+p+"/domaines/{id}/fermer", s.require(s.serverOnly(s.domainClosePage)))
}

type confirmView struct {
	Intro  string // what the gesture does
	Action string // where the button posts
	Label  string // the button's words
	Back   string // where "keep it" goes
	Keep   string // the words of the way back; "Keep it" when empty
	Plain  bool   // the gesture is not a destruction: its button is not the red one
	Fields []kv   // what the form posts besides the token: the account found, for instance
}

var (
	msgAccountClosing = i18n.Mark("Closing the account %s: it no longer signs in, its mail is refused, its sessions end, and it leaves the address book and the shares. Its state, active or locked, is kept to open it again; an account in maintenance does not keep it.")
	msgDomainClosing  = i18n.Mark("Closing the domain %s hands it to the eraser: it is deleted when its month is over, unless it is reopened.")
	msgAskedAgain     = i18n.Mark("You will be asked for your password and a code again.")
)

func (s *Server) accountClosePage(w http.ResponseWriter, r *http.Request, se *session) {
	id := idOf(r, "id")
	if id == "" {
		s.notFound(w, r, se)
		return
	}
	a, err := s.admin.Account(r.Context(), s.caller(r, se), id)
	if err != nil {
		s.failed(w, r, se, secDomains, err)
		return
	}
	if a.Status == StatusClosed || a.Admin { // nothing to confirm: the page of the account says why
		http.Redirect(w, r, s.accountBack(id), http.StatusSeeOther)
		return
	}
	l := lang(r)
	name := a.Address
	if name == "" {
		name = a.ID
	}
	s.render(w, r, se, http.StatusOK, tplConfirm, view{Title: l.Tf("Close %s", name), Section: secDomains, Data: confirmView{
		Intro: l.Tf(msgAccountClosing, name), Action: s.prefix + "/comptes/" + url.PathEscape(id) + "/fermer",
		Label: l.T("Close the account"), Back: s.accountBack(id)}})
}

func (s *Server) domainClosePage(w http.ResponseWriter, r *http.Request, se *session) {
	id := idOf(r, "id")
	if id == "" {
		s.notFound(w, r, se)
		return
	}
	d, err := s.admin.Domain(r.Context(), s.caller(r, se), id)
	if err != nil {
		s.failed(w, r, se, secDomains, err)
		return
	}
	if d.Status == "closed" {
		http.Redirect(w, r, s.domainBack(id), http.StatusSeeOther)
		return
	}
	l := lang(r)
	s.render(w, r, se, http.StatusOK, tplConfirm, view{Title: l.Tf("Close %s", d.Domain), Section: secDomains, Data: confirmView{
		Intro: l.Tf(msgDomainClosing, d.Domain), Action: s.prefix + "/domaines/" + url.PathEscape(id) + "/fermer",
		Label: l.T("Close the domain"), Back: s.domainBack(id)}})
}
