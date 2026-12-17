// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// upstreamKeptFor is how long the health socket keeps the mail server's answer.
const upstreamKeptFor = 5 * time.Second

// upstreamKept is that answer, and when it came; ok once there is one.
type upstreamKept struct {
	mu  sync.Mutex
	at  time.Time
	err error
	ok  bool
}

// liveness says that the process serves: no session, no call to Zimbra.
func (s *Server) liveness(w http.ResponseWriter, _ *http.Request) {
	answerHealth(w, nil)
}

// checkUpstream asks the mail server, when the front has one to ask.
func (s *Server) checkUpstream(ctx context.Context) error {
	if s.upstream == nil {
		return nil
	}
	err := s.upstream(ctx)
	if err != nil {
		s.log.Warn("health: Zimbra is not answering", "err", err)
	}
	return err
}

func answerHealth(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(err.Error() + "\n"))
		return
	}
	_, _ = w.Write([]byte("ok\n"))
}

// HealthHandler serves the health socket (fluid-ng-front-sante.socket), which the administration
// console reads: /healthz and /healthz/zimbra, nothing else, no session, no prefix. The mail
// server's answer is kept upstreamKeptFor, one call at a time: a console that polls does not make
// the front call Zimbra as often, and a caller gone does not cut the call short for the others.
func (s *Server) HealthHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.liveness)
	mux.HandleFunc("GET /healthz/zimbra", func(w http.ResponseWriter, r *http.Request) {
		k := &s.kept
		k.mu.Lock()
		if !k.ok || s.now().Sub(k.at) >= upstreamKeptFor {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
			k.err, k.at, k.ok = s.checkUpstream(ctx), s.now(), true
			cancel()
		}
		err := k.err
		k.mu.Unlock()
		answerHealth(w, err)
	})
	return mux
}
