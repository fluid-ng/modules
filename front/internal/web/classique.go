// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// cookieZimbra is the cookie Classic reads its session from. The front sets it only to open
// Classic, after a whole login, second factor included: the session is the same, never a token in
// an address.
const cookieZimbra = "ZM_AUTH_TOKEN"

// setZimbraCookie writes it for the whole origin, as Zimbra does, for the browser's session: the
// front's own cookies have no expiry date either.
func (s *Server) setZimbraCookie(w http.ResponseWriter, r *http.Request, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: cookieZimbra, Value: token, Path: "/", MaxAge: maxAge, HttpOnly: true,
		Secure: onHTTPS(r), SameSite: http.SameSiteLaxMode})
}

// openClassic hands Classic the session and opens it (GET, after a login that chose it). POST, from
// the link of the webmail, also keeps the choice for the account. Only from the front itself.
func (s *Server) openClassic(w http.ResponseWriter, r *http.Request) {
	if s.classic == "" {
		http.NotFound(w, r)
		return
	}
	if !fromThisSite(r) {
		http.Error(w, lang(r).T("This address opens from the webmail."), http.StatusForbidden)
		return
	}
	if r.Method == http.MethodPost {
		if !verifyCSRF(r) {
			http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
			return
		}
		if err := s.store.WriteClientChoice(r.Context(), mail.ClientClassic); err != nil {
			s.log.Warn("webmail choice: write", "err", err)
		}
	}
	token, _ := s.sessionToken(r) // s.require has seen it
	s.setZimbraCookie(w, r, token, 0)
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", s.classic)
		return
	}
	http.Redirect(w, r, s.classic, http.StatusSeeOther)
}
