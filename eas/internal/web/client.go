package web

import (
	"net/http"
	"net/netip"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// TrustProxies names the reverse proxies in front of this server (see clientaddr.Resolver.Trust).
func (s *Server) TrustProxies(list string) error { return s.clients.Trust(list) }

func (s *Server) clientAddr(r *http.Request) netip.Addr { return s.clients.Addr(r) }

// withClient attaches the browser's address to what is asked of the mail server. A loopback address
// stays out: it would tell the mail server nothing about the browser.
func (s *Server) withClient(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if addr := s.clientAddr(r); addr.IsValid() && !addr.IsLoopback() {
			r = r.WithContext(mail.WithClientIP(r.Context(), addr.String()))
		}
		next.ServeHTTP(w, r)
	})
}
