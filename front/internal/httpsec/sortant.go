// SPDX-License-Identifier: AGPL-3.0-or-later

package httpsec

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
	"strings"
	"time"
)

// Transport is how the front reaches the servers it trusts through Zimbra's proxy, Zimbra and
// Document Server by its public address: under the authorities of roots (the system's and
// -zimbra-ca). nil roots: the default transport, the system's authorities. Go's client offers
// nothing under TLS 1.2 unless told to.
func Transport(roots *x509.CertPool) http.RoundTripper {
	if roots == nil {
		return http.DefaultTransport
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = &tls.Config{RootCAs: roots}
	return t
}

// TransportVia is Transport, but each connection goes to dial, an address and its port, whatever
// the host of the address asked: the server's own proxy on the loopback, without a hairpin NAT or
// an internal DNS. The name stays that of the address asked, for TLS (SNI, and the certificate,
// checked under roots) and in Host. No proxy of the environment is used. Empty dial: Transport.
func TransportVia(roots *x509.CertPool, dial string) http.RoundTripper {
	if dial == "" {
		return Transport(roots)
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	if roots != nil {
		t.TLSClientConfig = &tls.Config{RootCAs: roots}
	}
	t.Proxy = nil
	d := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	t.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return d.DialContext(ctx, network, dial)
	}
	return t
}

// DialAddress reads an address to dial: an IP, never a name (dialing serves to avoid the DNS), and
// a port. It gives it back in its usual form: 127.0.0.1:443, [::1]:443.
func DialAddress(s string) (string, error) {
	ap, err := netip.ParseAddrPort(s)
	if err != nil || ap.Port() == 0 || ap.Addr().Zone() != "" {
		return "", fmt.Errorf("%q: an IP address and its port expected, like 127.0.0.1:443 or [::1]:443", s)
	}
	return ap.String(), nil
}

// Do sends req with c, as c.Do does, but a failed call names its address without its query: « ?- »
// takes its place, as nginx logs it. The query may hold what the user typed (the search of an
// export) or a signed link (Document Server's), and such an error ends in the log. The cause stays:
// errors.Is and errors.As still find it, and a timeout is still one.
func Do(c *http.Client, req *http.Request) (*http.Response, error) {
	res, err := c.Do(req)
	return res, WithoutQuery(err)
}

// WithoutQuery cuts the query out of the address that err names, when it holds a *url.Error.
func WithoutQuery(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		ue.URL = AddressWithoutQuery(ue.URL)
	}
	return err
}

// AddressWithoutQuery is the address up to its path, followed by « ?- » when it had a query.
func AddressWithoutQuery(address string) string {
	address, _, _ = strings.Cut(address, "#")
	if base, _, ok := strings.Cut(address, "?"); ok {
		return base + "?-"
	}
	return address
}
