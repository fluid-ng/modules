// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// pendingGesture is a gesture that the service refused for want of a fresh proof of the administrator (a refusal
// "reauth"). It is kept in the session, in the server's memory: one at a time, for proofAge. It is not written into any
// page, and the proof page holds none of it, so what it carries (the new password of an account) stays here, and goes
// when the gesture is replayed, abandoned, or the session ends.
type pendingGesture struct {
	run   func(ctx context.Context, who Caller) (flash string, err error)
	back  string // where to go afterwards
	label string // what the proof page says it is for, a catalogue key
	ends  time.Time
}

var (
	msgProofGone = i18n.Mark("The request waiting for your proof ended. Start it again.")
	msgProofFor  = i18n.Mark("To do this, give your password and a code again.")
)

// withoutCode is each sentence of the proof page, as it reads for a session whose sign-in went through no second factor:
// the core takes the password alone from such an administrator (a code left empty is accepted), so the page asks nothing
// else, and does not say it does. A sentence that is not here is said with its code, as before.
var withoutCode = map[string]string{
	msgProofFor:     i18n.Mark("To do this, give your password again."),
	proofDelegate:   i18n.Mark("To name or remove a delegate, give your password again."),
	proofClose:      i18n.Mark("To close this, give your password again."),
	proofReopen:     i18n.Mark("To reopen this, give your password again."),
	proofFactor:     i18n.Mark("To reset this second factor, give your password again."),
	proofPass:       i18n.Mark("To set this password, give your password again."),
	proofDeleteList: i18n.Mark("To delete this list, give your password again."),
	proofRetention:  i18n.Mark("To set the retention, give your password again."),
	proofColdDays:   i18n.Mark("To set the age of the cold tier, give your password again."),
	proofKeys:       i18n.Mark("To change these keys, give your password again."),
	proofTarget:     i18n.Mark("To add this target, give your password again."),
	proofStart:      i18n.Mark("To put the backup on this target, give your password again."),
	proofMove:       i18n.Mark("To move the backup, give your password again."),
}

// proofWords is a sentence of the proof as the session reads it: with the code where its sign-in had a second factor.
func proofWords(l *i18n.Lang, label string, factor bool) string {
	if !factor {
		if w, ok := withoutCode[label]; ok {
			label = w
		}
	}
	return l.T(label)
}

// What a session with no second factor reads when the core refuses its password alone. The core (proveAgain) refuses
// "invalid" for a wrong password only; "code" when the account has a factor now and the code is empty or wrong; "enrol"
// when the account, or the setting, now asks one it has not set up. A factor can come after the sign-in (set up
// elsewhere, or asked since); one taken away ends the tokens, so the session is then signed out, not asked a code.
var (
	msgProofWrongPassword = i18n.Mark("This password is not right.")
	msgProofSignInAgain   = i18n.Mark("A second factor is asked of you now. Sign out, then sign in again: the sign-in will ask for it, or set it up.")
	msgReauthPassword     = i18n.Mark("Give your password again to do this.")
)

// proofSentence is what a refusal of the proof, or of the gesture replayed after it, says to the session: as sentence(),
// but a session with no second factor is never told of a code its page does not ask.
func proofSentence(l *i18n.Lang, err error, factor bool) string {
	var rf *Refusal
	if factor || !errors.As(err, &rf) {
		return sentence(l, err)
	}
	switch rf.Code {
	case "invalid":
		return l.T(msgProofWrongPassword)
	case "code", "enrol":
		return l.T(msgProofSignInAgain)
	case "reauth":
		return l.T(msgReauthPassword)
	}
	return sentence(l, err)
}

// gesture runs a gesture of zcsng-admin for the session's administrator. A refusal "reauth" keeps the gesture and asks
// the proof; any other failure goes back to the page with the sentence for it; a success, with its message.
// A weak password after the proof is also a failure of the gesture: the form comes back empty with the rule.
func (s *Server) gesture(w http.ResponseWriter, r *http.Request, se *session, back, label string,
	run func(ctx context.Context, who Caller) (flash string, err error)) {
	if label == "" {
		label = msgProofFor
	}
	flash, err := run(r.Context(), s.caller(r, se))
	switch {
	case err == nil:
		s.setFlash(se, flash)
	case IsReauth(err):
		s.mu.Lock()
		se.pending = &pendingGesture{run: run, back: back, label: label, ends: s.now().Add(proofAge)}
		s.mu.Unlock()
		http.Redirect(w, r, s.prefix+"/preuve", http.StatusSeeOther)
		return
	case isToken(err):
		s.expired(w, r, se)
		return
	default:
		s.setFlash(se, "!"+sentence(lang(r), err))
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

func isToken(err error) bool {
	var rf *Refusal
	return errors.As(err, &rf) && rf.Code == "token"
}

// setFlash keeps a message for the next page; a message that starts with "!" is a problem.
func (s *Server) setFlash(se *session, m string) {
	s.mu.Lock()
	se.flash = m
	s.mu.Unlock()
}

// proofView is what the proof page reads.
type proofView struct {
	Label string // the sentence, said
	Code  bool   // the page asks the code of the second factor, besides the password
}

func (s *Server) waiting(se *session) *pendingGesture {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := se.pending; p != nil && s.now().Before(p.ends) {
		return p
	}
	se.pending = nil
	return nil
}

func (s *Server) proofPage(w http.ResponseWriter, r *http.Request, se *session) {
	p := s.waiting(se)
	if p == nil {
		s.setFlash(se, "!"+lang(r).T(msgProofGone))
		http.Redirect(w, r, s.prefix+"/", http.StatusSeeOther)
		return
	}
	s.render(w, r, se, http.StatusOK, "preuve", view{Title: i18n.Mark("Proof again"), Data: proofView{Label: proofWords(lang(r), p.label, se.factor), Code: se.factor}})
}

// takeProof takes the waiting gesture out of the session, with the token and the address the proof is for, all at once
// under the lock: a second request for the same proof finds nothing waiting, so no gesture is replayed twice and no token
// is proved against twice.
func (s *Server) takeProof(se *session) (p *pendingGesture, token, address string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g := se.pending; g != nil && s.now().Before(g.ends) {
		p = g
	}
	se.pending = nil
	return p, se.token, se.who.Address
}

// giveBack puts a gesture back when its proof was refused: the administrator may try again within the time left.
func (s *Server) giveBack(se *session, p *pendingGesture) {
	s.mu.Lock()
	if se.pending == nil && s.now().Before(p.ends) {
		se.pending = p
	}
	s.mu.Unlock()
}

// proof takes the password and a code, has the core give a new token (the former ends), and replays the waiting gesture
// once.
func (s *Server) proof(w http.ResponseWriter, r *http.Request, se *session) {
	p, token, address := s.takeProof(se)
	if p == nil {
		s.setFlash(se, "!"+lang(r).T(msgProofGone))
		http.Redirect(w, r, s.prefix+"/", http.StatusSeeOther)
		return
	}
	s.mu.Lock()
	factor := se.factor
	s.mu.Unlock()
	addr := s.limitAddr(r)
	if wait := s.logins.Reserve(addr, address); wait > 0 {
		s.giveBack(se, p)
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		s.render(w, r, se, http.StatusTooManyRequests, "preuve", view{Title: i18n.Mark("Proof again"), Error: lang(r).Tf(msgTooMany, int(wait.Minutes())+1), Data: proofView{Label: proofWords(lang(r), p.label, factor), Code: factor}})
		return
	}
	code := ""
	if factor { // the page of a session with no second factor has no field: what a form brings there is not read
		code = strings.TrimSpace(r.PostFormValue("code"))
	}
	fresh, err := s.core.Reauth(r.Context(), s.ip(r), token, r.PostFormValue("motdepasse"), code)
	if err != nil {
		if isToken(err) {
			s.expired(w, r, se)
			return
		}
		if errors.Is(err, ErrUnreachable) {
			s.logins.Release(addr, address)
		}
		s.giveBack(se, p)
		s.render(w, r, se, statusOf(err), "preuve", view{Title: i18n.Mark("Proof again"), Error: proofSentence(lang(r), err, factor), Data: proofView{Label: proofWords(lang(r), p.label, factor), Code: factor}})
		return
	}
	s.logins.Succeeded(addr, address)
	s.mu.Lock()
	se.token = fresh.Token
	s.mu.Unlock()
	// Replayed once: if the service asks the proof again, it is told as a failure, and not asked in a loop.
	flash, err := p.run(r.Context(), s.caller(r, se))
	switch {
	case err == nil:
		s.setFlash(se, flash)
	case isToken(err):
		s.expired(w, r, se)
		return
	default:
		s.setFlash(se, "!"+proofSentence(lang(r), err, factor))
	}
	http.Redirect(w, r, p.back, http.StatusSeeOther)
}
