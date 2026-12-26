// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmegestes"
	"github.com/fluid-ng/modules/front/internal/httpsec"
)

// The probe of the challenge route (docs/admin/certificats.md, § 5.3): before each order, the agent
// serves a value of its own under a token, then asks for it through nginx, with each name as Host.
// The local probe asks the proxy on the loopback: when it fails, the route is missing and nothing
// is ordered. The public probe asks the addresses of the name, as Let's Encrypt will; a NAT that
// does not loop back fails it while Let's Encrypt would succeed, so it is only shown.
//
// Both follow one redirection, the proxy's in its redirect and mixed modes (§ 3.4): to
// https://<name>/<the same path>, with or without a query, joined at the same address on 443 with
// the name in SNI and Host. Any other redirection fails, and says where it led. The certificate on
// 443 is not checked: it may be the one being replaced, and the probe reads only its own value.

const (
	// probeLife: how long a probe is served.
	probeLife = 60 * time.Second
	// routeTimeout bounds one address, from the dial to the end of the answer, redirection included.
	routeTimeout = 10 * time.Second
	// maxProbeBody bounds the answer read.
	maxProbeBody = 1024
	// routeWorkers: the names probed at the same time.
	routeWorkers = 8
)

// Routed is what one probe gave for a name.
type Routed struct {
	OK bool `json:"ok"`
	// Addr is the address that answered, or the last one tried.
	Addr string `json:"address,omitempty" former:"adresse"`
	// Redirected: the value came from 443, after the proxy's redirection.
	Redirected bool   `json:"redirected,omitempty" former:"redirige"`
	Error      string `json:"error,omitempty" former:"erreur"`
}

// NameRoute is both probes of one name.
type NameRoute struct {
	Name   string `json:"name" former:"nom"`
	Local  Routed `json:"local" former:"locale"`
	Public Routed `json:"public" former:"publique"`
}

// Route probes the challenge route.
type Route struct {
	// Challenges serves the probes: the server behind defi.sock.
	Challenges *Challenges
	// Server holds the addresses of the server's name, the only ones the public probe dials (§ 3.2).
	Server []netip.Addr
	// Dial opens a connection to an address already checked; nil is a net.Dialer that checks it
	// again. For the tests.
	Dial func(ctx context.Context, address netip.AddrPort) (net.Conn, error)
	// Timeout bounds one address; 0 is routeTimeout.
	Timeout time.Duration
	// Rand makes the probes; nil is crypto/rand.
	Rand io.Reader
}

// routeLocal: the proxy on the loopback.
var routeLocal = []netip.Addr{loopback}

// routePort: the ports of the probe, the proxy's 80 and 443.
func routePort(port uint16) bool { return port == 80 || port == 443 }

// allowedLocal: 127.0.0.1, on 80 or 443.
func allowedLocal(ap netip.AddrPort) bool {
	return routePort(ap.Port()) && ap.Addr().Unmap() == loopback
}

// allowedPublic: an address of the server's name, on 80 or 443, never the loopback, a link-local
// or an unspecified address.
func (r *Route) allowedPublic(ap netip.AddrPort) bool {
	a := ap.Addr().Unmap()
	switch {
	case !routePort(ap.Port()), !a.IsValid(), a.IsUnspecified(), a.IsLoopback(), a.IsMulticast(),
		a.IsLinkLocalUnicast(), a.IsLinkLocalMulticast():
		return false
	}
	return slices.Contains(r.Server, a)
}

func (r *Route) dial(ctx context.Context, ap netip.AddrPort, allowed func(netip.AddrPort) bool) (net.Conn, error) {
	if !allowed(ap) {
		return nil, fmt.Errorf("%w: %s", ErrDestination, ap)
	}
	if r.Dial != nil {
		return r.Dial(ctx, ap)
	}
	d := net.Dialer{Control: func(_, address string, _ syscall.RawConn) error {
		got, err := netip.ParseAddrPort(address)
		if err != nil || !allowed(got) {
			return fmt.Errorf("%w: %s", ErrDestination, address)
		}
		return nil
	}}
	return d.DialContext(ctx, "tcp", ap.String())
}

// Local asks the proxy on the loopback for a probe, with name as Host.
func (r *Route) Local(ctx context.Context, name string) Routed {
	return r.ask(ctx, name, routeLocal, allowedLocal)
}

// Public asks the name's addresses for a probe. Only those of the server's name are dialled; they
// are tried in turn until one answers a dial.
func (r *Route) Public(ctx context.Context, name string, addrs []netip.Addr) Routed {
	var use []netip.Addr
	for _, a := range addrs {
		if a = a.Unmap(); r.allowedPublic(netip.AddrPortFrom(a, 80)) && !slices.Contains(use, a) {
			use = append(use, a)
		}
	}
	if len(use) == 0 {
		return Routed{Error: "no address of the name among those of the server's name: nothing is asked"}
	}
	return r.ask(ctx, name, use, r.allowedPublic)
}

// ProbeAddrs: the addresses the public probe aims at, those of the public view, or of the internal
// view when the public one did not answer.
func ProbeAddrs(n Name) []netip.Addr {
	if n.Public.Answered() {
		return n.Public.Addrs
	}
	return n.Internal.Addrs
}

// All probes the names, routeWorkers at a time, each locally and publicly, in their order.
func (r *Route) All(ctx context.Context, names []Name) []NameRoute {
	out := make([]NameRoute, len(names))
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range min(routeWorkers, len(names)) {
		wg.Go(func() {
			for i := range jobs {
				n := names[i]
				out[i] = NameRoute{Name: n.Name, Local: r.Local(ctx, n.Name), Public: r.Public(ctx, n.Name, ProbeAddrs(n))}
			}
		})
	}
	for i := range names {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return out
}

// ask serves a probe for name alone, asks each address in turn, and stops serving it.
func (r *Route) ask(ctx context.Context, name string, addrs []netip.Addr, allowed func(netip.AddrPort) bool) Routed {
	if err := acmegestes.CheckNames([]string{name}); err != nil {
		return Routed{Error: err.Error()}
	}
	tok, value, err := r.newProbe()
	if err != nil {
		return Routed{Error: "probe failed: " + err.Error()}
	}
	if !r.Challenges.Put(tok, value, []string{name}, probeLife) {
		return Routed{Error: "probe failed: too many challenges served at the same time"}
	}
	defer r.Challenges.Remove(tok)
	var res Routed
	for _, a := range addrs {
		var dialed bool
		res, dialed = r.get(ctx, a, name, tok, value, allowed)
		if res.OK || dialed {
			break
		}
	}
	return res
}

// newProbe: a token and a value, 16 random bytes each, in base64url without padding.
func (r *Route) newProbe() (tok, value string, err error) {
	src := r.Rand
	if src == nil {
		src = rand.Reader
	}
	var b [32]byte
	if _, err := io.ReadFull(src, b[:]); err != nil {
		return "", "", err
	}
	enc := base64.RawURLEncoding
	return enc.EncodeToString(b[:16]), enc.EncodeToString(b[16:]), nil
}

// get asks one address for the probe. dialed says whether port 80 answered a dial: an address that
// answered badly is not left for another.
func (r *Route) get(ctx context.Context, a netip.Addr, name, tok, value string, allowed func(netip.AddrPort) bool) (Routed, bool) {
	timeout := r.Timeout
	if timeout == 0 {
		timeout = routeTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res := Routed{Addr: a.String()}
	// dialed is set by the transport's dial, which may outlive the request.
	var dialed atomic.Bool
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
			_, p, err := net.SplitHostPort(address)
			port, perr := strconv.ParseUint(p, 10, 16)
			if err != nil || perr != nil {
				return nil, fmt.Errorf("%w: %s", ErrDestination, address)
			}
			c, err := r.dial(ctx, netip.AddrPortFrom(a, uint16(port)), allowed)
			if err == nil && port == 80 {
				dialed.Store(true)
			}
			return c, err
		},
		// The probe reads only its own value; the certificate on 443 may be the one being replaced.
		TLSClientConfig:        &tls.Config{ServerName: name, InsecureSkipVerify: true, MinVersion: tls.VersionTLS12},
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: 16 << 10,
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	path := ChallengePrefix + tok
	first := &url.URL{Scheme: "http", Host: name, Path: path}
	body, loc, err := fetch(ctx, client, first)
	if err == nil && loc != nil {
		var next *url.URL
		if next, err = redirection(loc, name, path); err == nil {
			res.Redirected = true
			body, loc, err = fetch(ctx, client, next)
			if err == nil && loc != nil {
				err = fmt.Errorf("a second redirection, to %s: the probe follows only one", quote(loc.String()))
			}
		}
	}
	switch {
	case err != nil:
		res.Error = err.Error()
	case !bytes.Equal(body, []byte(value)):
		res.Error = "the route answered 200 without the probe's value: it is not the agent answering"
	default:
		res.OK = true
	}
	return res, dialed.Load()
}

// fetch asks for u. It returns the body of a 200, or the target of a redirection.
func fetch(ctx context.Context, client *http.Client, u *url.URL) ([]byte, *url.URL, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "fluid-ng-admin-acme")
	resp, err := httpsec.Do(client, req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, nil, fmt.Errorf("%s: %w", u.Scheme, err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect,
		http.StatusPermanentRedirect:
		loc, err := resp.Location()
		if err != nil {
			return nil, nil, fmt.Errorf("%s: redirection %d without a readable address", u.Scheme, resp.StatusCode)
		}
		return nil, loc, nil
	case http.StatusNotFound:
		return nil, nil, fmt.Errorf("%s: 404, the route does not lead to the agent", u.Scheme)
	default:
		return nil, nil, fmt.Errorf("%s: the route answered %d", u.Scheme, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxProbeBody+1))
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", u.Scheme, err)
	}
	if len(body) > maxProbeBody {
		return nil, nil, fmt.Errorf("%s: a response of more than %d bytes", u.Scheme, maxProbeBody)
	}
	return body, nil, nil
}

// redirection: the proxy's, to https://<name>/<path> on 443, with or without a query. It returns
// what is asked next, with the name alone as Host.
func redirection(loc *url.URL, name, path string) (*url.URL, error) {
	if loc.Scheme != "https" || loc.User != nil || strings.ToLower(loc.Hostname()) != name || (loc.Port() != "" && loc.Port() != "443") ||
		loc.EscapedPath() != path || loc.Fragment != "" {
		return nil, fmt.Errorf("a redirection to %s: the probe follows only the proxy's, to https://%s%s",
			quote(loc.String()), name, path)
	}
	return &url.URL{Scheme: "https", Host: name, Path: path, RawQuery: loc.RawQuery}, nil
}
