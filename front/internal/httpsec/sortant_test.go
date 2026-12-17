// SPDX-License-Identifier: AGPL-3.0-or-later

package httpsec

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestAddressWithoutQuery(t *testing.T) {
	for address, want := range map[string]string{
		"https://zimbra.exemple.invalid/service/home/~/?auth=co&fmt=tgz&query=secret": "https://zimbra.exemple.invalid/service/home/~/?-",
		"http://ds.exemple.invalid/cache/files/data/k_1/output.docx?md5=secret":       "http://ds.exemple.invalid/cache/files/data/k_1/output.docx?-",
		"https://zimbra.exemple.invalid/service/soap/NoOpRequest":                     "https://zimbra.exemple.invalid/service/soap/NoOpRequest",
		"https://zimbra.exemple.invalid/a#secret":                                     "https://zimbra.exemple.invalid/a",
		"https://zimbra.exemple.invalid/a?q=secret#ancre":                             "https://zimbra.exemple.invalid/a?-",
		"https://zimbra.exemple.invalid/a?":                                           "https://zimbra.exemple.invalid/a?-",
		"":                                                                            "",
	} {
		if got := AddressWithoutQuery(address); got != want {
			t.Errorf("%q : %q, attendu %q", address, got, want)
		}
	}
}

// cut is a server that closes each connection without answering: a call fails in its transport.
func cut(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			c.Close()
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A failed call says where it went, without the query, and why, as before.
func TestDoWithoutQuery(t *testing.T) {
	srv := cut(t)
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/service/home/~/?fmt=tgz&query=secret", nil)
	res, err := Do(srv.Client(), req)
	if res != nil || err == nil {
		t.Fatalf("%v %v", res, err)
	}
	var ue *url.Error
	if !errors.As(err, &ue) || ue.Op != "Get" || ue.Err == nil || strings.Contains(err.Error(), "secret") ||
		!strings.Contains(err.Error(), srv.URL+"/service/home/~/?-") {
		t.Errorf("%v", err)
	}
	// The cause stays: a request given up is one, and a timeout too.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req, _ = http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/?query=secret", nil)
	if _, err := Do(srv.Client(), req); !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "secret") {
		t.Errorf("abandon : %v", err)
	}
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer slow.Close()
	c := slow.Client()
	c.Timeout = 50 * time.Millisecond
	req, _ = http.NewRequest(http.MethodGet, slow.URL+"/?query=secret", nil)
	_, err = Do(c, req)
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() || strings.Contains(err.Error(), "secret") {
		t.Errorf("délai : %v", err)
	}
	// An answer, even an error status, is not touched.
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	defer ok.Close()
	req, _ = http.NewRequest(http.MethodGet, ok.URL+"/?query=secret", nil)
	if res, err := Do(ok.Client(), req); err != nil || res.StatusCode != http.StatusTeapot {
		t.Errorf("réponse : %v %v", res, err)
	} else {
		res.Body.Close()
	}
}

// An error that holds no *url.Error stays as it is.
func TestWithoutQueryOther(t *testing.T) {
	plain := errors.New("https://exemple.invalid/?q=pas-une-adresse-d-appel")
	if WithoutQuery(plain) != plain || WithoutQuery(nil) != nil {
		t.Error("une autre erreur est changée")
	}
}

// Dialed, the connection goes to the address given, under the name asked: SNI, certificate and Host.
func TestTransportVia(t *testing.T) {
	var host, sni string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { host, sni = r.Host, r.TLS.ServerName }))
	defer srv.Close()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	c := &http.Client{Transport: TransportVia(roots, srv.Listener.Addr().String())}
	// example.com is a name the test certificate covers, and no name this test resolves.
	res, err := c.Get("https://example.com/ds/cache/files/a")
	if err != nil || host != "example.com" || sni != "example.com" {
		t.Fatalf("%v : Host %q, SNI %q", err, host, sni)
	}
	res.Body.Close()
	// Another name, at the same address: its certificate does not cover it.
	host = ""
	if _, err := c.Get("https://docs.exemple.test/"); err == nil || !strings.Contains(err.Error(), "x509") || host != "" {
		t.Errorf("autre nom : %v, Host %q", err, host)
	}
	// Without the authority, refused too.
	if _, err := (&http.Client{Transport: TransportVia(nil, srv.Listener.Addr().String())}).Get("https://example.com/"); err == nil {
		t.Error("sans l'autorité")
	}
	if TransportVia(nil, "") != http.DefaultTransport {
		t.Error("sans adresse : le transport par défaut")
	}
}

// A proxy of the environment is not taken: the connection goes where it is told. (Go reads the
// environment once per process: the transport itself is checked.)
func TestTransportViaNoProxy(t *testing.T) {
	if tr, ok := TransportVia(nil, "127.0.0.1:443").(*http.Transport); !ok || tr.Proxy != nil || tr.DialContext == nil {
		t.Errorf("%#v", tr)
	}
}

func TestDialAddress(t *testing.T) {
	for given, want := range map[string]string{"127.0.0.1:443": "127.0.0.1:443", "[::1]:443": "[::1]:443", "[0:0::1]:8443": "[::1]:8443"} {
		if got, err := DialAddress(given); err != nil || got != want {
			t.Errorf("%q : %q, %v", given, got, err)
		}
	}
	for _, s := range []string{"", "localhost:443", "mail.exemple.fr:443", "127.0.0.1", "127.0.0.1:0", "127.0.0.1:65536", "::1:443", "[fe80::1%en0]:443", "127.0.0.1:https"} {
		if got, err := DialAddress(s); err == nil {
			t.Errorf("%q accepté : %q", s, got)
		}
	}
}
