// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// signInView is what the sign-in pages read.
type signInView struct {
	Account string
	// Stage: "" the password, "code" the code of the second factor, "enrol" the first code of a set-up.
	Stage string
	URI   string
	Codes []string
}

var (
	msgGiveBoth = i18n.Mark("Give your address and your password.")
	msgStepGone = i18n.Mark("This sign-in ended. Start again.")
	msgTooMany  = i18n.Mark("Too many attempts. Try again in %d minutes.")
	msgBusy     = i18n.Mark("The console is busy. Try again in a minute.")
)

func (s *Server) signInPage(w http.ResponseWriter, r *http.Request) {
	if se := s.lookup(r); se != nil && s.signedIn(se) {
		http.Redirect(w, r, s.prefix+"/", http.StatusSeeOther)
		return
	}
	se := s.visitor(w, r)
	if se == nil {
		w.Header().Set("Retry-After", "60")
		http.Error(w, lang(r).T(msgBusy), http.StatusServiceUnavailable)
		return
	}
	s.mu.Lock()
	se.stage, se.step, se.uri = "", "", ""
	s.mu.Unlock()
	s.render(w, r, se, http.StatusOK, "connexion", view{Title: "Sign-in", Data: signInView{}})
}

// again shows the sign-in's page for the stage the session is at.
func (s *Server) again(w http.ResponseWriter, r *http.Request, se *session, status int, v signInView, problem string) {
	s.mu.Lock()
	v.Stage, v.URI = se.stage, se.uri
	if v.Account == "" {
		v.Account = se.address
	}
	s.mu.Unlock()
	s.render(w, r, se, status, "connexion", view{Title: "Sign-in", Error: problem, Data: v})
}

// statusOf is the status a refusal of the core's socket of the console is shown with.
func statusOf(err error) int {
	var rf *Refusal
	switch {
	case errors.As(err, &rf):
		switch rf.Status {
		case http.StatusTooManyRequests, http.StatusForbidden, http.StatusUnauthorized:
			return rf.Status
		}
		return http.StatusBadGateway
	}
	return http.StatusBadGateway
}

func (s *Server) signIn(w http.ResponseWriter, r *http.Request) {
	se := s.lookup(r)
	if !s.formOK(w, r, se) {
		return
	}
	address, password := strings.TrimSpace(r.PostFormValue("compte")), r.PostFormValue("motdepasse")
	v := signInView{Account: address}
	if address == "" || password == "" {
		s.again(w, r, se, http.StatusBadRequest, v, msgGiveBoth)
		return
	}
	addr := s.limitAddr(r)
	if wait := s.logins.Reserve(addr, address); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		s.again(w, r, se, http.StatusTooManyRequests, v, lang(r).Tf(msgTooMany, int(wait.Minutes())+1))
		return
	}
	ctx := r.Context()
	step, tok, err := s.core.Login(ctx, s.ip(r), address, password)
	var rf *Refusal
	switch {
	case err == nil && step.Step != "":
		s.logins.Release(addr, address) // the code takes an attempt of its own
		s.mu.Lock()
		se.stage, se.step, se.address, se.ends = "code", step.Step, address, s.now().Add(stageAge)
		s.mu.Unlock()
		s.again(w, r, se, http.StatusOK, v, "")
	case err == nil:
		s.open(w, r, se, address, tok, false) // no code asked: the core lets the password alone in
	case errors.As(err, &rf) && rf.Code == "enrol":
		// A second factor is asked and the account has none: the set-up begins, the password read again by the core.
		e, berr := s.core.BeginTOTP(ctx, s.ip(r), address, password)
		if berr != nil {
			s.again(w, r, se, statusOf(berr), v, sentence(lang(r), berr))
			return
		}
		s.logins.Release(addr, address)
		s.mu.Lock()
		se.stage, se.step, se.address, se.uri, se.ends = "enrol", e.Step, address, e.URI, s.now().Add(stageAge)
		s.mu.Unlock()
		s.again(w, r, se, http.StatusOK, v, "")
	default:
		if errors.Is(err, ErrUnreachable) {
			s.logins.Release(addr, address)
		}
		s.log.Info("sign-in refused", "err", err)
		s.again(w, r, se, statusOf(err), v, sentence(lang(r), err))
	}
}

// staged says whether the session still waits at the stage, its step standing.
func (s *Server) staged(se *session, stage string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return se.stage == stage && se.step != "" && s.now().Before(se.ends)
}

func (s *Server) signInCode(w http.ResponseWriter, r *http.Request) {
	se := s.lookup(r)
	if !s.formOK(w, r, se) {
		return
	}
	if !s.staged(se, "code") {
		s.mu.Lock()
		se.stage, se.step = "", ""
		s.mu.Unlock()
		s.again(w, r, se, http.StatusForbidden, signInView{}, msgStepGone)
		return
	}
	s.mu.Lock()
	step, address := se.step, se.address
	s.mu.Unlock()
	addr := s.limitAddr(r)
	if wait := s.logins.Reserve(addr, address); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		s.again(w, r, se, http.StatusTooManyRequests, signInView{}, lang(r).Tf(msgTooMany, int(wait.Minutes())+1))
		return
	}
	tok, err := s.core.Code(r.Context(), s.ip(r), step, strings.TrimSpace(r.PostFormValue("code")))
	var rf *Refusal
	switch {
	case err == nil:
		s.open(w, r, se, address, tok, true)
	case errors.As(err, &rf) && rf.Code == "step":
		s.mu.Lock()
		se.stage, se.step = "", ""
		s.mu.Unlock()
		s.again(w, r, se, http.StatusForbidden, signInView{}, msgStepGone)
	default:
		if errors.Is(err, ErrUnreachable) {
			s.logins.Release(addr, address)
		}
		s.again(w, r, se, statusOf(err), signInView{}, sentence(lang(r), err))
	}
}

// enrolFinish takes the first code of the application: the second factor stands, the session opens, and the recovery
// codes are shown, once.
func (s *Server) enrolFinish(w http.ResponseWriter, r *http.Request) {
	se := s.lookup(r)
	if !s.formOK(w, r, se) {
		return
	}
	if !s.staged(se, "enrol") {
		s.mu.Lock()
		se.stage, se.step, se.uri = "", "", ""
		s.mu.Unlock()
		s.again(w, r, se, http.StatusForbidden, signInView{}, msgStepGone)
		return
	}
	s.mu.Lock()
	step, address := se.step, se.address
	s.mu.Unlock()
	addr := s.limitAddr(r)
	if wait := s.logins.Reserve(addr, address); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		s.again(w, r, se, http.StatusTooManyRequests, signInView{}, lang(r).Tf(msgTooMany, int(wait.Minutes())+1))
		return
	}
	tok, err := s.core.FinishTOTP(r.Context(), s.ip(r), step, strings.TrimSpace(r.PostFormValue("code")))
	var rf *Refusal
	switch {
	case err == nil:
		if s.openQuiet(w, r, se, address, tok, true) {
			s.render(w, r, se, http.StatusOK, "codes", view{Title: i18n.Mark("Recovery codes"), Data: signInView{Codes: tok.Codes}})
		}
	case errors.As(err, &rf) && rf.Code == "step":
		s.mu.Lock()
		se.stage, se.step, se.uri = "", "", ""
		s.mu.Unlock()
		s.again(w, r, se, http.StatusForbidden, signInView{}, msgStepGone)
	default:
		s.again(w, r, se, statusOf(err), signInView{}, sentence(lang(r), err))
	}
}

// open signs the session in with the token the core gave, and goes to the home page.
func (s *Server) open(w http.ResponseWriter, r *http.Request, se *session, address string, tok Token, factor bool) {
	if s.openQuiet(w, r, se, address, tok, factor) {
		http.Redirect(w, r, s.prefix+"/", http.StatusSeeOther)
	}
}

// openQuiet reads whose the token is, gives the session its token under a new identifier, and says whether it did.
func (s *Server) openQuiet(w http.ResponseWriter, r *http.Request, se *session, address string, tok Token, factor bool) bool {
	who, err := s.core.Whoami(r.Context(), s.ip(r), tok.Token)
	if err != nil {
		s.endToken(tok.Token)
		s.again(w, r, se, statusOf(err), signInView{Account: address}, sentence(lang(r), err))
		return false
	}
	// The service may have no token for an account the core let in (a delegate none of whose domains is active, which the
	// core refuses itself today, and says nothing of why): it is said at once, and the token ends, instead of an ended
	// session on every page.
	if _, err := s.admin.Me(r.Context(), Caller{Token: tok.Token, IP: s.ip(r)}); isToken(err) {
		s.endToken(tok.Token)
		s.again(w, r, se, http.StatusForbidden, signInView{Account: address}, lang(r).T(msgNothingToAdminister))
		return false
	}
	s.logins.Succeeded(s.limitAddr(r), address)
	s.mu.Lock()
	old := se.token
	se.token, se.who, se.pending, se.flash, se.factor = tok.Token, who, nil, "", factor
	se.stage, se.step, se.uri, se.address = "", "", "", ""
	s.mu.Unlock()
	if old != "" {
		// A sign-in on a session that was signed in: the former token ends, as the gesture that waited for it.
		s.endToken(old)
	}
	s.rotate(w, r, se)
	return true
}

func (s *Server) signOut(w http.ResponseWriter, r *http.Request, se *session) {
	s.mu.Lock()
	token := se.token
	delete(s.sessions, se.id)
	s.mu.Unlock()
	if err := s.core.Logout(r.Context(), s.ip(r), token); err != nil {
		s.log.Warn("token of the console not ended", "err", err)
	}
	s.setCookie(w, r, "", -1)
	http.Redirect(w, r, s.prefix+"/connexion", http.StatusSeeOther)
}

// formOK reads the start of a form of the sign-in: a session the server no longer has (it let it go, or the browser lost
// its cookie) is sent to the sign-in page, and a form without the session's token is refused.
func (s *Server) formOK(w http.ResponseWriter, r *http.Request, se *session) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if se == nil {
		http.Redirect(w, r, s.prefix+"/connexion", http.StatusSeeOther)
		return false
	}
	if !s.checkCSRF(r, se) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return false
	}
	return true
}
