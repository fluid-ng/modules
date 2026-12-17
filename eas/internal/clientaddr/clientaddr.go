// Package clientaddr finds the address of a client behind reverse proxies.
package clientaddr

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
)

// Resolver knows which proxies may name the client.
type Resolver struct {
	log     *slog.Logger
	proxies []netip.Prefix
	socket  bool // a peer reached over a Unix socket is a proxy of ours
	warning sync.Once
}

// New returns a resolver that trusts no proxy.
func New(log *slog.Logger) *Resolver { return &Resolver{log: log} }

// Trust names the reverse proxies in front of this server, as a comma-separated list of networks.
// Only they may say who the client is: from anyone else, X-Forwarded-For is a claim made by the
// client itself, and would let it pick the address that login limits count.
//
// "unix" trusts whoever reaches this server over a Unix socket: there, the socket's file mode decides
// who may connect, not an address, and a socket that only the proxy's group can open names the proxy.
func (c *Resolver) Trust(list string) error {
	c.proxies, c.socket = nil, false
	for _, item := range strings.Split(list, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if item == "unix" {
			c.socket = true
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
		c.proxies = append(c.proxies, network.Masked())
	}
	return nil
}

func (c *Resolver) isProxy(addr netip.Addr) bool {
	return slices.ContainsFunc(c.proxies, func(p netip.Prefix) bool { return p.Contains(addr) })
}

// Addr finds the client's address. X-Forwarded-For is read from the right, since each proxy appends
// what it saw: the first address that is not a proxy of ours is the client, and whatever stands to
// its left was written by that client.
func (c *Resolver) Addr(r *http.Request) netip.Addr {
	forwarded := r.Header.Values("X-Forwarded-For")
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		// A Unix socket has no peer address: only the proxy's header can name the client.
		if c.socket {
			return c.walk(forwarded, netip.Addr{})
		}
		return netip.Addr{}
	}
	addr := peer.Addr().Unmap()
	if !c.isProxy(addr) {
		if len(forwarded) > 0 {
			c.warning.Do(func() {
				c.log.Warn("X-Forwarded-For ignored: declare this proxy with -proxy, otherwise all clients count as one address",
					"address", addr.String())
			})
		}
		return addr
	}
	return c.walk(forwarded, addr)
}

// walk reads X-Forwarded-For from the right, past our proxies. addr is the proxy that sent it, and
// what is returned when the header names no one usable.
func (c *Resolver) walk(forwarded []string, addr netip.Addr) netip.Addr {
	if len(forwarded) == 0 {
		return addr
	}
	hops := strings.Split(strings.Join(forwarded, ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		hop, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			return addr
		}
		if addr = hop.Unmap(); !c.isProxy(addr) {
			return addr
		}
	}
	return addr
}
