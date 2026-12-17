package zimbra

import (
	"context"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// CallAuth sends the AuthRequest to the authentication endpoint when one is set, and to Base
// otherwise; Call always goes to Base.
func TestCallAuthRoutesToAuthEndpoint(t *testing.T) {
	var base, auth atomic.Int32
	answer := func(hit *atomic.Int32) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			hit.Add(1)
			io.WriteString(w, `{"Body":{"AuthResponse":{}}}`)
		}
	}
	baseSrv := httptest.NewServer(answer(&base))
	defer baseSrv.Close()
	authSrv := httptest.NewServer(answer(&auth))
	defer authSrv.Close()

	c := NewClient(baseSrv.URL)
	ctx := context.Background()

	// No endpoint configured: CallAuth falls back to Base.
	if err := c.CallAuth(ctx, "", "Auth", map[string]any{}, nil); err != nil {
		t.Fatal(err)
	}
	if base.Load() != 1 || auth.Load() != 0 {
		t.Fatalf("without endpoint: base=%d auth=%d", base.Load(), auth.Load())
	}

	// Endpoint set: CallAuth goes there, Call still goes to Base.
	c.authBase = strings.TrimRight(authSrv.URL, "/")
	c.authPath = adminSOAPPath
	c.authHTTP = authSrv.Client()
	if err := c.CallAuth(ctx, "", "Auth", map[string]any{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(ctx, "", "Auth", map[string]any{}, nil); err != nil {
		t.Fatal(err)
	}
	if auth.Load() != 1 {
		t.Errorf("CallAuth with an endpoint: auth=%d, want 1", auth.Load())
	}
	if base.Load() != 2 {
		t.Errorf("Call must still reach Base: base=%d, want 2", base.Load())
	}
}

func TestAuthEndpointValidates(t *testing.T) {
	c := NewClient("https://mail.test")
	if err := c.AuthEndpoint("http://127.0.0.1:7073", "mail.test"); err == nil {
		t.Error("a non-https endpoint was accepted")
	}
	if err := c.AuthEndpoint("https://127.0.0.1:7073", ""); err == nil {
		t.Error("an empty server name was accepted")
	}
	if err := c.AuthEndpoint("https://127.0.0.1:7073", "mail.test"); err != nil {
		t.Fatal(err)
	}
	if c.authBase != "https://127.0.0.1:7073" || c.authHTTP == nil || c.authPath != adminSOAPPath {
		t.Errorf("endpoint not set: authBase=%q authPath=%q authHTTP=%v", c.authBase, c.authPath, c.authHTTP)
	}
}

// The auth endpoint is reached over the loopback but verified under the server's name, which the
// client sends in SNI. Zimbra's Jetty then checks the Host header against that name and refuses a
// mismatch with "400: Host does not match SNI", so the Host must carry the server's name, with the
// endpoint's port. The test server checks Host against SNI the same way.
func TestAuthEndpointHostMatchesSNI(t *testing.T) {
	var sni, host string
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sni, host = r.TLS.ServerName, r.Host
		name, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			name = r.Host
		}
		if sni != "" && !strings.EqualFold(name, sni) {
			http.Error(w, "Host does not match SNI", http.StatusBadRequest)
			return
		}
		io.WriteString(w, `{"Body":{"AuthResponse":{}}}`)
	}))
	ts.StartTLS()
	t.Cleanup(ts.Close)

	// The test certificate names example.com and the loopback.
	ca := filepath.Join(t.TempDir(), "ca.pem")
	block := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw})
	if err := os.WriteFile(ca, block, 0o600); err != nil {
		t.Fatal(err)
	}
	c := NewClient("https://example.com")
	if err := c.TrustCA(ca); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(ts.URL, "https://127.0.0.1:") {
		t.Fatalf("the test server is not on the loopback: %s", ts.URL)
	}
	if err := c.AuthEndpoint(ts.URL, "example.com"); err != nil {
		t.Fatal(err)
	}
	if err := c.CallAuth(context.Background(), "", "Auth", map[string]any{}, nil); err != nil {
		t.Fatalf("AuthRequest over the loopback: %v (SNI %q, Host %q)", err, sni, host)
	}
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(ts.URL, "https://"))
	if sni != "example.com" || host != "example.com:"+port {
		t.Errorf("SNI %q, Host %q; want example.com and example.com:%s", sni, host, port)
	}
}
