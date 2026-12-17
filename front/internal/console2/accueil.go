// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"net/http"
)

// homeView is the home page: the state of the server as the core says it, and its units as systemd does. Each part
// fails on its own: the other is shown.
type homeView struct {
	Status      *Status
	StatusError string
	Services    []ServiceLine
	ServiceErr  string

	// A delegate has no state of the server nor units to read (the service keeps them to the administrators of the server):
	// its home is its domains, as the service lists them.
	Delegate   bool
	Domains    []DomainLine
	DomainsErr string
}

func (s *Server) homePage(w http.ResponseWriter, r *http.Request, se *session) {
	l := lang(r)
	who := s.caller(r, se)
	v := homeView{}
	if isDelegate(r) {
		v.Delegate = true
		if list, err := s.admin.Domains(r.Context(), who, "", 0); err != nil {
			if isToken(err) {
				s.expired(w, r, se)
				return
			}
			v.DomainsErr = sentence(l, err)
		} else {
			v.Domains = list.Domains
		}
		s.render(w, r, se, http.StatusOK, "accueil", view{Title: "Home", Section: "accueil", Data: v})
		return
	}
	if st, err := s.core.Status(r.Context(), who.IP, who.Token); err != nil {
		if isToken(err) {
			s.expired(w, r, se)
			return
		}
		v.StatusError = sentence(l, err)
	} else {
		v.Status = &st
	}
	if sv, err := s.admin.Services(r.Context(), who); err != nil {
		if isToken(err) {
			s.expired(w, r, se)
			return
		}
		v.ServiceErr = sentence(l, err)
	} else {
		v.Services = sv.Services
	}
	s.render(w, r, se, http.StatusOK, "accueil", view{Title: "Home", Section: "accueil", Data: v})
}
