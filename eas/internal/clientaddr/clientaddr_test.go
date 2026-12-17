package clientaddr

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func resolver(t *testing.T, proxies string) *Resolver {
	t.Helper()
	c := New(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := c.Trust(proxies); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAddr(t *testing.T) {
	const client = "203.0.113.9"
	cases := []struct {
		name, proxies, peer, forwarded, want string
	}{
		{"no proxy declared: the header is the client's own word", "", "192.0.2.1:5", client, "192.0.2.1"},
		{"a stranger cannot claim to be a proxy", "10.0.0.0/8", "192.0.2.1:5", client, "192.0.2.1"},
		{"a declared proxy names the client", "10.0.0.0/8", "10.0.0.1:5", client, client},
		{"what the client wrote stands to the left", "10.0.0.0/8", "10.0.0.1:5", "6.6.6.6, " + client, client},
		{"each proxy is walked past", "10.0.0.0/8", "10.0.0.1:5", client + ", 10.0.0.2", client},
		{"garbage to the left does not matter", "10.0.0.0/8", "10.0.0.1:5", "x, " + client, client},
		{"garbage from the proxy stops the walk", "10.0.0.0/8", "10.0.0.1:5", "x", "10.0.0.1"},
		{"no header: the proxy itself", "10.0.0.0/8", "10.0.0.1:5", "", "10.0.0.1"},
		{"mapped IPv4", "10.0.0.1", "[::ffff:10.0.0.1]:5", client, client},
		{"IPv6 proxy", "2001:db8::/32", "[2001:db8::1]:5", "2001:db8:1::1, 2001:db9::7", "2001:db9::7"},
		// Over a Unix socket, net/http gives "@" or nothing as the peer.
		{"Unix socket of the proxy names the client", "unix", "@", client, client},
		{"Unix socket, no peer at all", "unix", "", client, client},
		{"Unix socket: what the client wrote stands to the left", "unix", "@", "6.6.6.6, " + client, client},
		{"Unix socket without a header: no one", "unix", "@", "", "invalid IP"},
		{"Unix socket, garbage from the proxy: no one", "unix", "@", "x", "invalid IP"},
		{"Unix socket not trusted: no one", "10.0.0.0/8", "@", client, "invalid IP"},
		{"unix does not make every TCP peer a proxy", "unix", "192.0.2.1:5", client, "192.0.2.1"},
		{"unix and a network together", "unix, 10.0.0.0/8", "@", client + ", 10.0.0.2", client},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = c.peer
		if c.forwarded != "" {
			r.Header.Set("X-Forwarded-For", c.forwarded)
		}
		if got := resolver(t, c.proxies).Addr(r).String(); got != c.want {
			t.Errorf("%s: %s", c.name, got)
		}
	}
}

func TestTrustRefusesNonsense(t *testing.T) {
	c := resolver(t, "")
	if err := c.Trust("10.0.0.1, partout"); err == nil {
		t.Error("an unreadable proxy must stop the server, not be left out")
	}
}

func TestTrustAgainForgetsTheSocket(t *testing.T) {
	c := resolver(t, "unix")
	if err := c.Trust("10.0.0.1"); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "@"
	r.Header.Set("X-Forwarded-For", "203.0.113.9")
	if got := c.Addr(r); got.IsValid() {
		t.Errorf("a new list keeps the socket trusted: %s", got)
	}
}
