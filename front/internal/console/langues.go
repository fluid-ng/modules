// Copyright (C) 2026 Christophe BAILLON <cb@eyona.com> and <dev@fluid-ng.com>
// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The languages nobody whose language it is has read yet (i18n's drafts) are not chosen for anyone. With
// -language-drafts, the server's administrator, signed in as a global administrator, can choose one for
// their own session, to read it on the real pages.

// OfferDrafts gives the global administrators the page of the languages. Called before Handler serves.
func (s *Server) OfferDrafts() { s.drafts = true }

func (s *Server) offersDrafts(se *session) bool { return s.drafts && se.who.Global }

// sessionLanguage is the language of a request of se: the one chosen on the page, else languageOf's.
func (s *Server) sessionLanguage(se *session, r *http.Request) *i18n.Lang {
	if s.offersDrafts(se) {
		s.mu.Lock()
		code := se.lang
		s.mu.Unlock()
		if l, ok := i18n.Get(code); ok {
			return l
		}
	}
	return languageOf(se.who.Locale, r.Header.Get("Accept-Language"))
}

type languageChoice struct {
	Code, Name      string
	Draft, Selected bool
}

func (s *Server) languagesPage(w http.ResponseWriter, r *http.Request, se *session) {
	if !s.offersDrafts(se) {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	chosen := se.lang
	s.mu.Unlock()
	var out []languageChoice
	for _, c := range i18n.All() {
		out = append(out, languageChoice{Code: c, Name: i18n.Name(c), Draft: i18n.Draft(c), Selected: c == chosen})
	}
	s.render(w, r, se, http.StatusOK, "langues", page{Section: "langues", Title: "Languages", Data: out})
}

// chooseLanguage keeps the choice in the session; a code we have no file for clears it.
func (s *Server) chooseLanguage(w http.ResponseWriter, r *http.Request, se *session) {
	if !s.offersDrafts(se) {
		http.NotFound(w, r)
		return
	}
	code := r.PostFormValue("langue")
	if _, ok := i18n.Get(code); !ok {
		code = ""
	}
	s.mu.Lock()
	se.lang = code
	s.mu.Unlock()
	http.Redirect(w, r, s.prefix+"/langues", http.StatusSeeOther)
}
