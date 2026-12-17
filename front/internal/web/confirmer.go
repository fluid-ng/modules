// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// ConfirmView is the page that asks for the password and the code again, before a gesture the server keeps for a
// recent proof (an application password, the second factor removed, new backup codes).
type ConfirmView struct {
	SettingsHeader
	Code  bool // the account has a second factor: its code is asked
	Error string
}

func (s *Server) confirmView(w http.ResponseWriter, r *http.Request) (ConfirmView, bool) {
	v := ConfirmView{SettingsHeader: s.settingsHeader(w, r, "securite")}
	if s.reauth == nil || s.auth == nil {
		http.NotFound(w, r)
		return v, false
	}
	state, err := s.store.TwoFactor(r.Context())
	if err != nil {
		s.failure(w, r, err) // without it the page would not know whether to ask the code
		return v, false
	}
	v.Code = state.Enabled
	return v, true
}

func (s *Server) confirmPage(w http.ResponseWriter, r *http.Request) {
	if v, ok := s.confirmView(w, r); ok {
		s.render(w, r, "securite-confirmer", v)
	}
}

// confirmProof takes the password and the code, as a login does: the same limiter, the same account. The token
// the server gives replaces this browser's: the former has ended.
func (s *Server) confirmProof(w http.ResponseWriter, r *http.Request) {
	if !s.securityForm(w, r) {
		return
	}
	v, ok := s.confirmView(w, r)
	if !ok {
		return
	}
	l := lang(r)
	refuse := func(code int, message string) {
		v.Error = message
		w.WriteHeader(code)
		s.render(w, r, "securite-confirmer", v)
	}
	password, code := r.PostFormValue("motdepasse"), oneCode(r)
	if password == "" || v.Code && code == "" {
		refuse(http.StatusUnprocessableEntity, l.T("Fill in the fields."))
		return
	}
	identity, err := s.store.Identity(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	addr := s.clientAddr(r)
	s.learnName(identity.Account, mail.Token(r.Context()))
	if wait := s.logins.Reserve(addr, s.limitName(identity.Account)); wait > 0 {
		w.Header().Set("Retry-After", fmt.Sprint(int(wait.Seconds())+1))
		refuse(http.StatusTooManyRequests, tooManyTries(l, wait))
		return
	}
	token, err := s.reauth.Reauth(r.Context(), password, code)
	switch {
	case errors.Is(err, mail.ErrCredentials):
		s.log.Info("proof: the password is refused", "account", identity.Account, "ip", addr.String())
		refuse(http.StatusUnprocessableEntity, l.T(wrongPassword))
		return
	case errors.Is(err, mail.ErrCode):
		s.log.Info("proof: the code is refused", "account", identity.Account, "ip", addr.String())
		refuse(http.StatusUnprocessableEntity, l.T(wrongCode))
		return
	case errors.Is(err, mail.ErrTooManyCodes):
		refuse(http.StatusTooManyRequests, l.T("Too many wrong codes. Try again in a few minutes."))
		return
	case errors.Is(err, mail.ErrSession):
		s.logins.Release(addr, s.limitName(identity.Account))
		s.failure(w, r, err)
		return
	case err != nil:
		s.releaseIfUnsent(r, addr, identity.Account, err)
		s.log.Warn("proof: the server did not answer", "account", identity.Account, "err", err)
		refuse(http.StatusBadGateway, l.T("The server is not answering. Try again in a moment."))
		return
	}
	s.logins.Succeeded(addr, s.limitName(identity.Account))
	s.setSession(w, r, token)
	http.Redirect(w, r, s.prefix+"/reglages/securite?ok=confirme", http.StatusSeeOther)
}
