// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// TrustProxies names the reverse proxies in front of this server, as a comma-separated list of
// networks. Only they may say who the client is: from anyone else, X-Forwarded-For is a claim made
// by the client itself, and would let it pick the address that login limits count. « unix » names
// whoever reaches the server by a local socket, which its file's rights reserve to the proxy.
func (s *Server) TrustProxies(list string) error {
	s.proxies, s.trustUnix = nil, false
	for _, item := range strings.Split(list, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if item == "unix" {
			s.trustUnix = true
			continue
		}
		network, err := netip.ParsePrefix(item)
		if err != nil {
			addr, addrErr := netip.ParseAddr(item)
			if addrErr != nil {
				return fmt.Errorf("proxy %q: %w", item, err)
			}
			network = netip.PrefixFrom(addr, addr.BitLen())
		}
		s.proxies = append(s.proxies, network.Masked())
	}
	return nil
}

func (s *Server) isProxy(addr netip.Addr) bool {
	return slices.ContainsFunc(s.proxies, func(p netip.Prefix) bool { return p.Contains(addr) })
}

// clientAddr finds the browser's address. X-Forwarded-For is read from the right, since each proxy
// appends what it saw: the first address that is not a proxy of ours is the client, and whatever
// stands to its left was written by that client.
func (s *Server) clientAddr(r *http.Request) netip.Addr {
	forwarded := r.Header.Values("X-Forwarded-For")
	var addr netip.Addr
	switch peer, err := netip.ParseAddrPort(r.RemoteAddr); {
	case err == nil:
		addr = peer.Addr().Unmap()
		if !s.isProxy(addr) {
			if len(forwarded) > 0 {
				s.proxyWarning.Do(func() {
					s.log.Warn("X-Forwarded-For ignored: declare this proxy with -proxy, otherwise all clients count as one address",
						"adresse", addr.String())
				})
			}
			return addr
		}
	case !s.trustUnix:
		return netip.Addr{} // a local socket that was not declared: no address
	}
	hops := strings.Split(strings.Join(forwarded, ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		hop, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			return addr
		}
		if addr = hop.Unmap(); !s.isProxy(addr) {
			return addr
		}
	}
	return addr
}

// withClient attaches the browser's address to what is asked of the mail server. A loopback address
// stays out: it would tell the mail server nothing about the browser.
func (s *Server) withClient(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if addr := s.clientAddr(r); addr.IsValid() && (!addr.IsLoopback() || s.keepLoopback) {
			r = r.WithContext(mail.WithClientIP(r.Context(), addr.String()))
		}
		next.ServeHTTP(w, r)
	})
}

// KeepLoopback has the browser's loopback address go to the mail server as any other. The core of Fluid-NG wants an
// address on every call, and counts its attempts by it; with Zimbra, the loopback stays out.
func (s *Server) KeepLoopback(keep bool) { s.keepLoopback = keep }

// CheckUpstream gives /healthz/zimbra the way to ask the mail server.
func (s *Server) CheckUpstream(check func(context.Context) error) { s.upstream = check }
