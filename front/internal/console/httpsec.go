// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The login limiter is internal/httpsec, shared with the front, with the console's own rules. The
// client's address and the CSRF tokens were taken from internal/web (client.go, csrf.go) on
// 2026-11-08, and go to internal/httpsec too once admin is merged: see docs/admin/conception.md, § 1.2.

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/httpsec"
)

// --- Login limiter: internal/httpsec, with the console's rules ---

// The pair is the real limit; the two others stop guessing across accounts from one address, and
// one account from many addresses. Tighter than the front's: administrators are few.
var loginRules = httpsec.Rules{
	Pair:    httpsec.Rule{Limit: 5, Window: 15 * time.Minute},
	Address: httpsec.Rule{Limit: 15, Window: 15 * time.Minute},
	Account: httpsec.Rule{Limit: 30, Window: time.Hour},
}

const maxLoginEntries = 100_000

// ipText is the address as the audit writes it: nothing when it is unknown, as on a Unix socket that
// no proxy header names (netip would write « invalid IP »).
func ipText(addr netip.Addr) string {
	if !addr.IsValid() {
		return ""
	}
	return addr.String()
}

// --- Client address behind trusted proxies (internal/web/client.go) ---

// TrustProxies sets the reverse proxies allowed to name the client in X-Forwarded-For.
//
// "unix" trusts whoever reaches the console over a Unix socket (internal/clientaddr of the EAS
// module): there, the socket's mode decides who may connect, and a socket only the proxy's group can
// open names the proxy.
func (s *Server) TrustProxies(list string) error {
	s.proxies, s.proxySocket = nil, false
	for _, item := range strings.Split(list, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if item == "unix" {
			s.proxySocket = true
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

// clientAddr reads X-Forwarded-For from the right: the first address that is not one of our
// proxies is the client.
func (s *Server) clientAddr(r *http.Request) netip.Addr {
	forwarded := r.Header.Values("X-Forwarded-For")
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		// A Unix socket has no peer address: only the proxy's header can name the client.
		if s.proxySocket {
			return s.walk(forwarded, netip.Addr{})
		}
		return netip.Addr{}
	}
	addr := peer.Addr().Unmap()
	if !s.isProxy(addr) {
		if len(forwarded) > 0 {
			s.proxyWarning.Do(func() {
				s.log.Warn("X-Forwarded-For ignored: declare this proxy with -proxy", "address", addr.String())
			})
		}
		return addr
	}
	return s.walk(forwarded, addr)
}

// walk reads X-Forwarded-For from the right, past our proxies. addr is the proxy that sent it, and
// what is returned when the header names no one usable.
func (s *Server) walk(forwarded []string, addr netip.Addr) netip.Addr {
	if len(forwarded) == 0 {
		return addr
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

// --- CSRF by double submit (internal/web/csrf.go) ---

func randomToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// csrfToken returns the browser's token, and sets one if it has none.
func (s *Server) csrfToken(w http.ResponseWriter, r *http.Request) string {
	if c, err := r.Cookie(cookieCSRF); err == nil && len(c.Value) >= 32 {
		return c.Value
	}
	return s.newCSRF(w, r)
}

func (s *Server) newCSRF(w http.ResponseWriter, r *http.Request) string {
	t := randomToken()
	http.SetCookie(w, &http.Cookie{Name: cookieCSRF, Value: t, Path: s.prefix + "/", HttpOnly: true, Secure: onHTTPS(r),
		SameSite: http.SameSiteStrictMode})
	return t
}

// sameOrigin tells whether a modifying request comes from the console's own pages: Sec-Fetch-Site
// says same-origin, or, from a browser that sends no Fetch Metadata, Origin names the console's host.
// A request that says neither is refused.
func sameOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
		return site == "same-origin"
	}
	o, err := url.Parse(r.Header.Get("Origin"))
	if err != nil || o.Host == "" || (o.Scheme != "https" && o.Scheme != "http") {
		return false
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.EqualFold(o.Hostname(), strings.Trim(host, "[]"))
}

// sessionCSRF is the token of a session's forms: derived from the session by a key drawn at start,
// so that no cookie another page of the same host could set stands for it.
func (s *Server) sessionCSRF(se *session) string {
	mac := hmac.New(sha256.New, s.csrfKey)
	mac.Write([]byte("csrf\x00" + se.id))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// verifySessionCSRF rejects a modifying request of a session without its token, or coming from
// elsewhere.
func (s *Server) verifySessionCSRF(r *http.Request, se *session) bool {
	if !sameOrigin(r) {
		return false
	}
	presented := r.Header.Get("X-CSRF-Token")
	if presented == "" {
		presented = r.PostFormValue("csrf")
	}
	return subtle.ConstantTimeCompare([]byte(s.sessionCSRF(se)), []byte(presented)) == 1
}

// verifyCSRF rejects a modifying request without a session (signing in) without a valid token, or
// coming from elsewhere: the token there is the cookie's, sent back in the form.
func verifyCSRF(r *http.Request) bool {
	if !sameOrigin(r) {
		return false
	}
	c, err := r.Cookie(cookieCSRF)
	if err != nil || len(c.Value) < 32 {
		return false
	}
	presented := r.Header.Get("X-CSRF-Token")
	if presented == "" {
		presented = r.PostFormValue("csrf")
	}
	return subtle.ConstantTimeCompare([]byte(c.Value), []byte(presented)) == 1
}

// onHTTPS tells whether the browser speaks HTTPS, directly or behind Zimbra's proxy.
func onHTTPS(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}
