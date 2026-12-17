// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The front's rules for an external account's server: a public address,
// a standard port, an encrypted connection. The operator opens exceptions (-comptes-externes-plages,
// -comptes-externes-ports).

// defaultSourcePorts: POP3 over TLS and with STARTTLS, then IMAP likewise.
var defaultSourcePorts = []int{995, 110, 993, 143}

// sourcePolicy is the server's part of these rules.
type sourcePolicy struct {
	allowed []netip.Prefix // ranges the operator opens, private ones included
	ports   []int
	resolve func(ctx context.Context, host string) ([]netip.Addr, error)
}

func newSourcePolicy() sourcePolicy {
	return sourcePolicy{ports: slices.Clone(defaultSourcePorts), resolve: func(ctx context.Context, host string) ([]netip.Addr, error) {
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	}}
}

// AllowSourceRanges opens ranges, separated by commas, to external accounts.
func (s *Server) AllowSourceRanges(list string) error {
	for _, p := range splitList(list) {
		prefix, err := netip.ParsePrefix(p)
		if err != nil {
			addr, errAddr := netip.ParseAddr(p)
			if errAddr != nil {
				return errors.New("unreadable range: " + p)
			}
			prefix = netip.PrefixFrom(addr, addr.BitLen())
		}
		s.sources.allowed = append(s.sources.allowed, prefix.Masked())
	}
	return nil
}

// AllowSourcePorts adds ports, separated by commas, to the standard ones.
func (s *Server) AllowSourcePorts(list string) error {
	for _, p := range splitList(list) {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return errors.New("unreadable port: " + p)
		}
		if !slices.Contains(s.sources.ports, n) {
			s.sources.ports = append(s.sources.ports, n)
		}
	}
	return nil
}

// UseResolver replaces the name resolution, for the demo and the tests.
func (s *Server) UseResolver(resolve func(ctx context.Context, host string) ([]netip.Addr, error)) {
	s.sources.resolve = resolve
}

func splitList(list string) []string {
	var out []string
	for _, p := range strings.Split(list, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

var hostName = regexp.MustCompile(`^(?i)[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+\.?$`)

// checkServer says why a server may not be reached, or nothing. Every address the name gives must
// be allowed: the server will choose among them.
func (p sourcePolicy) checkServer(ctx context.Context, host string, port int) string {
	if !slices.Contains(p.ports, port) {
		return i18n.From(ctx).Tf("This port is not allowed: %s.", portsText(i18n.From(ctx), p.ports))
	}
	var addrs []netip.Addr
	if a, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		addrs = []netip.Addr{a}
	} else {
		if len(host) > 128 || !hostName.MatchString(host) {
			return i18n.From(ctx).T("This server name is not valid.")
		}
		if addrs, err = p.resolve(ctx, host); err != nil || len(addrs) == 0 {
			return i18n.From(ctx).T("This server cannot be found: check its name.")
		}
	}
	for _, a := range addrs {
		a = a.Unmap()
		if internetAddress(a) || slices.ContainsFunc(p.allowed, func(r netip.Prefix) bool { return r.Contains(a) }) {
			continue
		}
		return i18n.From(ctx).T("This server cannot be reached from here: only public addresses can.")
	}
	return ""
}

func portsText(lg *i18n.Lang, ports []int) string {
	var l []string
	for _, n := range ports {
		l = append(l, strconv.Itoa(n))
	}
	if len(l) > 1 {
		return lg.Tf("the ports %s and %s", strings.Join(l[:len(l)-1], ", "), l[len(l)-1])
	}
	return lg.Tf("the port %s", strings.Join(l, ""))
}

// defaultPort is the usual one for a kind and a security.
func defaultPort(kind, security string) int {
	switch {
	case kind == mail.ExternalPOP && security == mail.SecuritySSL:
		return 995
	case kind == mail.ExternalPOP:
		return 110
	case security == mail.SecuritySSL:
		return 993
	}
	return 143
}
