package zimbra

import (
	"context"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func TestTrustCA(t *testing.T) {
	var forwarded string
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded = r.Header.Get("X-Forwarded-For")
		fmt.Fprint(w, `{"Body":{"NoOpResponse":{}}}`)
	}))
	t.Cleanup(ts.Close)
	ctx := mail.WithClientIP(context.Background(), "203.0.113.9")
	call := func(c *Client) error { return c.Call(ctx, "t", "NoOp", map[string]any{"_jsns": "urn:zimbraMail"}, nil) }

	if err := call(NewClient(ts.URL)); err == nil {
		t.Fatal("an unknown authority must stay refused")
	}

	ca := filepath.Join(t.TempDir(), "ca.pem")
	block := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw})
	if err := os.WriteFile(ca, block, 0o600); err != nil {
		t.Fatal(err)
	}
	c := NewClient(ts.URL)
	if err := c.TrustCA(ca); err != nil {
		t.Fatal(err)
	}
	if err := call(c); err != nil {
		t.Fatal(err)
	}
	if forwarded != "203.0.113.9" {
		t.Errorf("the client's address is lost: %q", forwarded)
	}
}

func TestTrustCARefusesAFileWithoutCertificate(t *testing.T) {
	empty := filepath.Join(t.TempDir(), "vide.pem")
	if err := os.WriteFile(empty, []byte("rien"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := NewClient("https://mail.exemple.fr")
	if err := c.TrustCA(empty); err == nil {
		t.Error("an unreadable authority must stop the server, not be left out")
	}
	if err := c.TrustCA(empty + ".absent"); err == nil {
		t.Error("a missing file must stop the server")
	}
}

func TestAgentNamesTheProgram(t *testing.T) {
	var body string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		fmt.Fprint(w, `{"Body":{"NoOpResponse":{}}}`)
	}))
	t.Cleanup(ts.Close)
	c := NewClient(ts.URL)
	if c.Agent != "fluid-ng front" {
		t.Errorf("default: %q", c.Agent)
	}
	c.Agent = "fluid-ng-eas"
	if err := c.Call(context.Background(), "t", "NoOp", map[string]any{"_jsns": "urn:zimbraMail"}, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, `"name":"fluid-ng-eas"`) {
		t.Errorf("request: %s", body)
	}
}
