// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
)

// The health socket serves /healthz and /healthz/zimbra only; the mail server's answer is kept a
// few seconds, an error as well as a success.
func TestHealthHandler(t *testing.T) {
	s, err := New(demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return clock }
	calls, answer := 0, error(nil)
	s.upstream = func(ctx context.Context) error {
		calls++
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return answer
	}
	h := s.HealthHandler()
	ask := func(method, target string) (int, string) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, target, nil))
		return w.Code, w.Body.String()
	}
	if code, body := ask("GET", "/healthz"); code != 200 || body != "ok\n" || calls != 0 {
		t.Errorf("/healthz : %d %q, %d appels", code, body, calls)
	}
	if code, body := ask("GET", "/healthz/zimbra"); code != 200 || body != "ok\n" || calls != 1 {
		t.Errorf("premier : %d %q, %d appels", code, body, calls)
	}
	answer = errors.New("injoignable")
	clock = clock.Add(upstreamKeptFor - time.Second)
	if code, _ := ask("GET", "/healthz/zimbra"); code != 200 || calls != 1 {
		t.Errorf("gardé : %d, %d appels", code, calls)
	}
	clock = clock.Add(time.Second)
	if code, body := ask("GET", "/healthz/zimbra"); code != http.StatusServiceUnavailable || body != "injoignable\n" || calls != 2 {
		t.Errorf("redemandé : %d %q, %d appels", code, body, calls)
	}
	answer = nil
	if code, _ := ask("GET", "/healthz/zimbra"); code != http.StatusServiceUnavailable || calls != 2 {
		t.Errorf("erreur gardée : %d, %d appels", code, calls)
	}
	for _, c := range []struct{ method, target string }{{"GET", "/ng/connexion"}, {"GET", "/"}, {"POST", "/healthz"}, {"GET", "/ng/static/front.css"}} {
		if code, _ := ask(c.method, c.target); code != http.StatusNotFound && code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s : %d", c.method, c.target, code)
		}
	}
	// A caller gone does not cut the call short for the others.
	clock = clock.Add(upstreamKeptFor)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/healthz/zimbra", nil).WithContext(ctx))
	if w.Code != 200 || calls != 3 {
		t.Errorf("appelant parti : %d, %d appels", w.Code, calls)
	}
}
