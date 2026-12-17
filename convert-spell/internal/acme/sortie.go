// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The agent's network is bounded by its code (docs/admin/certificats.md, § 3.2): each HTTP client
// it makes reaches only the destinations of its purpose. The destination is checked twice: the host
// and port asked for, before the dial; then the address actually dialled, after resolution, so that
// a name that resolves elsewhere is refused too. No client follows a redirect, none uses a proxy
// from the environment, and link-local addresses, where hosting providers serve their metadata,
// are refused to all.

// ErrDestination: a destination outside what the client may reach.
var ErrDestination = errors.New("destination refused")

// Destinations is what one client may reach: hosts by name or address, with their ports, and the
// kinds of address a name may resolve to.
type Destinations struct {
	// Hosts maps a host, as it appears in a URL (lower case, an address without brackets), to the
	// ports allowed on it.
	Hosts map[string][]int
	// Loopback: a host may resolve to a loopback address. Without it, a loopback address is refused.
	Loopback bool
	// Addrs, when not empty, holds the only addresses a host may resolve to (the public probe: the
	// addresses of the server's name).
	Addrs []netip.Addr
	// RootCAs, when set, replaces the system's authorities for TLS (a test directory).
	RootCAs *x509.CertPool
}

// allowsHost: the host and port asked for.
func (d Destinations) allowsHost(host string, port int) bool {
	return slices.Contains(d.Hosts[strings.ToLower(host)], port)
}

// allowsAddr: the address actually dialled.
func (d Destinations) allowsAddr(a netip.Addr) bool {
	a = a.Unmap()
	switch {
	case !a.IsValid(), a.IsUnspecified(), a.IsMulticast(), a.IsLinkLocalUnicast(), a.IsLinkLocalMulticast():
		return false
	case a.IsLoopback() && !d.Loopback:
		return false
	case len(d.Addrs) > 0 && !slices.Contains(d.Addrs, a):
		return false
	}
	return true
}

// Client returns an HTTP client bounded to d.
func (d Destinations) Client(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{
		Timeout: 10 * time.Second,
		Control: func(network, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || !d.allowsAddr(ap.Addr()) {
				return fmt.Errorf("%w: %s", ErrDestination, address)
			}
			return nil
		},
	}
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, p, err := net.SplitHostPort(address)
			if err != nil {
				return nil, fmt.Errorf("%w: %s", ErrDestination, address)
			}
			port, err := strconv.Atoi(p)
			if err != nil || !d.allowsHost(host, port) {
				return nil, fmt.Errorf("%w: %s", ErrDestination, address)
			}
			return dialer.DialContext(ctx, network, address)
		},
		TLSClientConfig:       &tls.Config{RootCAs: d.RootCAs, MinVersion: tls.VersionTLS12},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// DirectoryDestinations: the host and port of the ACME directory, and nothing else. A directory on
// a loopback address or on localhost (a test server on the same machine) allows loopback.
func DirectoryDestinations(directory string) (Destinations, error) {
	u, err := url.Parse(directory)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return Destinations{}, fmt.Errorf("ACME directory %q: an https:// address without credentials", directory)
	}
	port := 443
	if p := u.Port(); p != "" {
		if port, err = strconv.Atoi(p); err != nil || port < 1 || port > 65535 {
			return Destinations{}, fmt.Errorf("ACME directory %q: unreadable port", directory)
		}
	}
	host := strings.ToLower(u.Hostname())
	d := Destinations{Hosts: map[string][]int{host: {port}}}
	if a, err := netip.ParseAddr(host); (err == nil && a.IsLoopback()) || host == "localhost" {
		d.Loopback = true
	}
	return d, nil
}
