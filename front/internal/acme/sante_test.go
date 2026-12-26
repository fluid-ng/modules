// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// The check of fluid-ng-admin-config: 200 without a token, nothing asked of Zimbra, nothing written,
// 503 once the agent has stopped, and only GET.
func TestHealth(t *testing.T) {
	m := newMailboxd(t, granting(infoOK, nil))
	ta := newTestAgent(t, m)

	// A deployment under way holds act, and opMu for a moment: the check waits for neither.
	ta.act.Lock()
	ta.opMu.Lock()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- ta.do(http.MethodGet, HealthPath, "", "") }()
	var w *httptest.ResponseRecorder
	select {
	case w = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("la santé attend le verrou d'une action")
	}
	ta.opMu.Unlock()
	ta.act.Unlock()
	if w.Code != http.StatusOK || w.Body.String() != "ok\n" || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("sain : %d %q %q", w.Code, w.Body.String(), w.Header().Get("Cache-Control"))
	}
	if w.Header().Get(CommandHeader) != "" {
		t.Error("une commande ouverte pour la santé")
	}
	if w := ta.do(http.MethodPost, HealthPath, "", ""); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST : %d", w.Code)
	}

	ta.fail(errors.New("staging"))
	w = ta.do(http.MethodGet, HealthPath, "", "")
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("arrêté : %d %q", w.Code, w.Body.String())
	}

	if got := m.asked(); len(got) != 0 {
		t.Errorf("Zimbra interrogé : %+v", got)
	}
	if got := ta.lines(t); len(got) != 0 {
		t.Errorf("journal écrit : %+v", got)
	}
	entries, err := os.ReadDir(ta.state)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("état écrit : %v", entries)
	}
}
