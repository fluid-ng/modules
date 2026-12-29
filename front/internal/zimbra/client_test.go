// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func dialFails(errno syscall.Errno) roundTripFunc {
	return func(*http.Request) (*http.Response, error) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", errno)}
	}
}

// A connection the unit's firewall refuses says so, in the error and once in the journal, with the
// remedy; any other failure stays what it is.
func TestFirewallRefusal(t *testing.T) {
	var journal bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&journal, nil)))
	firewallSaid.Store(0)

	c := &Client{Base: "https://zimbra.exemple.test", HTTP: &http.Client{Transport: originTransport{dialFails(syscall.EPERM)}}}
	err := c.Ping(context.Background())
	if !errors.Is(err, ErrFirewall) {
		t.Fatalf("EPERM : %v", err)
	}
	for _, want := range []string{"connection refused by the unit's firewall", "IPAddressAllow", "zimbra.exemple.test", "run \"fluid-ng-front-config install\" again"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("le message ne dit pas %q : %v", want, err)
		}
	}
	c.Ping(context.Background())
	if n := strings.Count(journal.String(), "the unit's firewall"); n != 1 {
		t.Errorf("journal : %d lignes, une seule par minute attendue\n%s", n, journal.String())
	}

	c.HTTP.Transport = originTransport{dialFails(syscall.ECONNREFUSED)}
	if err := c.Ping(context.Background()); err == nil || errors.Is(err, ErrFirewall) || strings.Contains(err.Error(), "firewall") {
		t.Errorf("un serveur arrêté n'est pas le pare-feu : %v", err)
	}
}

// Zimbra's own authority is trusted when given; without it, the system's only.
func TestClientTLS(t *testing.T) {
	var method, path, forwarded string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path, forwarded = r.Method, r.URL.Path, r.Header.Get("X-Forwarded-For")
		w.WriteHeader(http.StatusFound) // any answer will do
	}))
	defer srv.Close()

	if err := NewClient(srv.URL).Ping(context.Background()); err == nil {
		t.Error("certificat d'une autorité inconnue accepté")
	}
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	ctx := mail.WithClientIP(context.Background(), "198.51.100.7")
	if err := NewClientTLS(srv.URL+"/", roots).Ping(ctx); err != nil {
		t.Fatalf("avec l'autorité de Zimbra : %v", err)
	}
	if method != http.MethodHead || path != "/" || forwarded != "198.51.100.7" {
		t.Errorf("sonde : %s %s, X-Forwarded-For %q", method, path, forwarded)
	}
	if d, ok := http.DefaultTransport.(*http.Transport); !ok || d.TLSClientConfig != nil && d.TLSClientConfig.RootCAs != nil {
		t.Error("l'autorité de Zimbra a gagné les autres connexions du front")
	}
}

// A call that never reached Zimbra says so (mail.ErrUnreached): the name does not resolve, the
// connection or the TLS handshake fails, or the gateway answers in its place. Anything Zimbra may
// have read does not.
func TestUnreached(t *testing.T) {
	ctx := context.Background()
	call := func(c *Client) error { return c.Call(ctx, "", "Auth", map[string]any{}, nil) }
	answering := func(code int, body string) *Client {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
			io.WriteString(w, body)
		}))
		t.Cleanup(srv.Close)
		return NewClient(srv.URL)
	}

	tlsSrv := httptest.NewTLSServer(http.NotFoundHandler())
	defer tlsSrv.Close()
	hangUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		conn, _, _ := w.(http.Hijacker).Hijack()
		conn.(*net.TCPConn).SetLinger(0) // a reset: the client reads an error, not an end of file
		conn.Close()
	}))
	defer hangUp.Close()

	for _, c := range []struct {
		name   string
		client *Client
		want   bool
	}{
		// A refusal the transport makes up: a port that was closed and given back may be taken by another
		// test's server, which answers.
		{"connexion refusée", &Client{Base: "http://zimbra.exemple.test", HTTP: &http.Client{Transport: originTransport{dialFails(syscall.ECONNREFUSED)}}}, true},
		{"nom inconnu", NewClient("https://zimbra.exemple.invalid"), true},
		{"certificat refusé", NewClient(tlsSrv.URL), true},
		{"pare-feu", &Client{Base: "https://zimbra.exemple.test", HTTP: &http.Client{Transport: originTransport{dialFails(syscall.EPERM)}}}, true},
		{"passerelle 502", answering(http.StatusBadGateway, "<html>502 Bad Gateway</html>"), true},
		{"passerelle 503", answering(http.StatusServiceUnavailable, "<html>503</html>"), true},
		{"500 illisible", answering(http.StatusInternalServerError, "<html>500</html>"), false},
		{"502 de Zimbra", answering(http.StatusBadGateway, `{"Body":{"Fault":{"Reason":{"Text":"x"},"Detail":{"Error":{"Code":"service.FAILURE"}}}}}`), false},
		{"coupé après l'envoi", NewClient(hangUp.URL), false},
	} {
		err := call(c.client)
		if err == nil || errors.Is(err, mail.ErrUnreached) != c.want {
			t.Errorf("%s : %v", c.name, err)
		}
		// Said to a person in French, the error that wraps the sentinel keeps its language.
		if c.want && !strings.Contains(i18n.In(i18n.Choose("fr"), err), "serveur de messagerie injoignable") {
			t.Errorf("%s en français : %q", c.name, i18n.In(i18n.Choose("fr"), err))
		}
	}
}

// A connection that only times out, where a datagram to the same address gets EPERM at once, is the
// unit's firewall: said as such, and as never sent. A timeout without it stays a timeout; no other
// failure sends a datagram.
func TestFirewallThatDrops(t *testing.T) {
	defer func(l func(context.Context, string) ([]string, error), s func(string) error) {
		lookupHost, sendUDP = l, s
	}(lookupHost, sendUDP)
	var probed []string
	answer := error(nil)
	lookupHost = func(_ context.Context, host string) ([]string, error) {
		if host != "zimbra.exemple.test" {
			return nil, errors.New("inconnu")
		}
		return []string{"192.0.2.9", "198.51.100.50"}, nil
	}
	sendUDP = func(at string) error {
		probed = append(probed, at)
		if at == "198.51.100.50:8443" || at == "198.51.100.50:443" {
			return answer
		}
		return nil
	}
	fails := func(err error) *Client {
		return &Client{Base: "https://zimbra.exemple.test:8443", HTTP: &http.Client{Transport: originTransport{roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, err })}}}
	}
	firewallSaid.Store(0)
	answer = os.NewSyscallError("write", syscall.EPERM)
	err := fails(context.DeadlineExceeded).Ping(context.Background())
	if !errors.Is(err, ErrFirewall) || !errors.Is(err, mail.ErrUnreached) || !strings.Contains(err.Error(), "to 198.51.100.50:8443") ||
		!strings.Contains(err.Error(), "run \"fluid-ng-front-config install\" again") {
		t.Errorf("dropped: %v", err)
	}
	if strings.Join(probed, " ") != "192.0.2.9:8443 198.51.100.50:8443" {
		t.Errorf("probed %v", probed)
	}
	probed = nil
	c443 := fails(context.DeadlineExceeded)
	c443.Base = "https://zimbra.exemple.test"
	if err := c443.Ping(context.Background()); !errors.Is(err, ErrFirewall) || !strings.Contains(err.Error(), "to 198.51.100.50:443;") {
		t.Errorf("default port: %v, %v", err, probed)
	}
	for _, a := range []error{nil, os.NewSyscallError("write", syscall.ECONNREFUSED)} {
		answer, probed = a, nil
		if err := fails(&net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}).Ping(context.Background()); errors.Is(err, ErrFirewall) || errors.Is(err, mail.ErrUnreached) || len(probed) != 2 {
			t.Errorf("%v: a timeout let through: %v, %v", a, err, probed)
		}
	}
	probed = nil
	if err := fails(&net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ECONNRESET)}).Ping(context.Background()); errors.Is(err, ErrFirewall) || len(probed) != 0 {
		t.Errorf("not a timeout: %v, %v", err, probed)
	}
	c := fails(context.DeadlineExceeded)
	c.Base = "https://ailleurs.exemple.test"
	if err := c.Ping(context.Background()); errors.Is(err, ErrFirewall) || len(probed) != 0 {
		t.Errorf("unresolved: %v, %v", err, probed)
	}
}
