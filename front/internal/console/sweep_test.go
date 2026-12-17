// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"slices"
	"testing"
	"time"
)

func (h *harness) revoked(token string) bool {
	h.spy.mu.Lock()
	defer h.spy.mu.Unlock()
	return slices.Contains(h.spy.logouts, token)
}

func (h *harness) sessionToken() string {
	h.server.mu.Lock()
	defer h.server.mu.Unlock()
	for _, se := range h.server.sessions {
		return se.token
	}
	return ""
}

// An ended session is taken out without waiting for its browser, and its token revoked at Zimbra;
// a live one stays.
func TestSweepRevokesEndedSessions(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	token := h.sessionToken()
	h.server.mu.Lock()
	h.server.pruneSessions()
	h.server.mu.Unlock()
	if h.sessionToken() != token || h.revoked(token) {
		t.Fatal("une session vivante a été retirée")
	}
	h.later(idleTimeout + time.Minute)
	h.server.mu.Lock()
	h.server.pruneSessions()
	h.server.mu.Unlock()
	for i := 0; i < 100 && !h.revoked(token); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if h.sessionToken() != "" || !h.revoked(token) {
		t.Error("la session échue doit être retirée, et son jeton révoqué")
	}
}

// When the console stops, every session ends, and its token with it.
func TestEndSessionsRevokesAll(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	token := h.sessionToken()
	h.server.EndSessions(time.Second)
	if !h.revoked(token) {
		t.Error("le jeton doit être révoqué à l'arrêt")
	}
	if res, _ := h.get("/ngadmin/domaines"); res.StatusCode != http.StatusSeeOther {
		t.Errorf("après l'arrêt, la session ne doit plus ouvrir de page : %d", res.StatusCode)
	}
}
