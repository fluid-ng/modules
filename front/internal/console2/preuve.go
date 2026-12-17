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
type proofView struct{ Label string }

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
	s.render(w, r, se, http.StatusOK, "preuve", view{Title: i18n.Mark("Proof again"), Data: proofView{Label: p.label}})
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
	addr := s.limitAddr(r)
	if wait := s.logins.Reserve(addr, address); wait > 0 {
		s.giveBack(se, p)
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		s.render(w, r, se, http.StatusTooManyRequests, "preuve", view{Title: i18n.Mark("Proof again"), Error: lang(r).Tf(msgTooMany, int(wait.Minutes())+1), Data: proofView{Label: p.label}})
		return
	}
	fresh, err := s.core.Reauth(r.Context(), s.ip(r), token, r.PostFormValue("motdepasse"), strings.TrimSpace(r.PostFormValue("code")))
	if err != nil {
		if isToken(err) {
			s.expired(w, r, se)
			return
		}
		if errors.Is(err, ErrUnreachable) {
			s.logins.Release(addr, address)
		}
		s.giveBack(se, p)
		s.render(w, r, se, statusOf(err), "preuve", view{Title: i18n.Mark("Proof again"), Error: sentence(lang(r), err), Data: proofView{Label: p.label}})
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
		s.setFlash(se, "!"+sentence(lang(r), err))
	}
	http.Redirect(w, r, p.back, http.StatusSeeOther)
}
