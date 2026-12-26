// SPDX-License-Identifier: AGPL-3.0-or-later

package gwadmin

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/adminapi"
	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/order"
	"github.com/fluid-ng/modules/front/internal/gateway/wire"
)

const token = "0_administration-token-of-the-test"

var root = order.Admin{ID: "root", Name: "root@example.org"}

// serveGateway serves the real handler of the gateway's administration socket on a Unix socket, and returns a client of it.
func serveGateway(t *testing.T) (*Client, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := grant.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	lg := slog.New(slog.NewTextHandler(io.Discard, nil))
	trail, err := audit.Open(filepath.Join(t.TempDir(), "audit.log"), "test", lg)
	if err != nil {
		t.Fatal(err)
	}
	// The service has run a full second when the orders are made: the clock is the test's.
	now := time.Unix(1_800_000_000, 0)
	prev := order.Now
	order.Now = func() time.Time { return now }
	t.Cleanup(func() { order.Now = prev })
	signer, err := order.NewSigner(wire.OrderAudience)
	if err != nil {
		t.Fatal(err)
	}
	verifier := order.NewVerifier(wire.OrderAudience, func(kid string) (ed25519.PublicKey, bool) {
		return signer.Public(), kid == signer.KID()
	})
	now = now.Add(2 * time.Second)
	h := adminapi.Handler(adminapi.Config{Store: store, Log: lg, Audit: trail, Orders: verifier})
	sock, err := os.MkdirTemp("", "gwa") // a socket's path is short on macOS
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(sock) })
	path := filepath.Join(sock, "a")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	c := New(path, signer)
	c.retry = time.Millisecond
	return c, path
}

func TestClientAgainstTheGatewayHandler(t *testing.T) {
	c, path := serveGateway(t)
	ctx := context.Background()
	if !c.Available() || c.Health(ctx) != nil {
		t.Fatalf("available %v, health %v", c.Available(), c.Health(ctx))
	}
	me := Caller{Token: token, Admin: root}
	// An order the gateway does not know the key of: refused, by its code, after the one new try.
	stranger, err := order.NewSigner(wire.OrderAudience)
	if err != nil {
		t.Fatal(err)
	}
	other := &Client{socket: c.socket, http: c.http, signer: stranger, retry: time.Millisecond}
	if _, err := other.List(ctx, me); CodeOf(err) != CodeOrderRefused {
		t.Fatalf("an order of another key: %v", err)
	}
	// A caller the console did not prove, or a delegated one the console has no way to judge: nothing is sent.
	if _, err := c.List(ctx, Caller{Token: token}); CodeOf(err) != CodeNotGlobal {
		t.Fatalf("no administrator: %v", err)
	}
	if _, err := c.List(ctx, Caller{Token: token, Admin: order.Admin{ID: "d", Name: "d@example.org", Delegated: true}}); CodeOf(err) != CodeScopeDown {
		t.Fatalf("a delegated administrator: %v", err)
	}
	if _, err := c.Door(ctx, me, VerbPolicy, adminapi.DoorBody{Domain: "example.org", Shares: ptr(true)}); CodeOf(err) != CodeNotOpen {
		t.Fatalf("policy of a closed domain: %v", err)
	}
	a, err := c.Door(ctx, me, VerbOpen, adminapi.DoorBody{Domain: "example.org", MaxDays: ptr(90)})
	if err != nil || a.Door == nil || len(a.Door.Domains) != 1 || a.Door.Domains[0].MaxDays != 90 {
		t.Fatalf("open: %+v %v", a, err)
	}
	_, err = c.Door(ctx, me, VerbOpen, adminapi.DoorBody{Domain: "example.org"})
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeAlreadyOpen || e.Status != http.StatusConflict || e.Fields["current"] == nil {
		t.Fatalf("open twice: %v", err)
	}
	l, err := c.List(ctx, me)
	if err != nil || l.Door == nil || len(l.Door.Domains) != 1 {
		t.Fatalf("list: %+v %v", l, err)
	}
	if _, err := c.Revoke(ctx, me, adminapi.RevokeBody{ID: "00000000000000000000000000000000"}); CodeOf(err) != CodeNoGrant {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := c.Door(ctx, me, "explode", adminapi.DoorBody{}); CodeOf(err) != CodeBadRequest {
		t.Fatalf("an unknown verb is not sent: %v", err)
	}
	// Nothing listens: unreachable, said as such, and the token is not in the error.
	os.Remove(path)
	c.http.CloseIdleConnections() // a connection kept open would still reach the old listener
	_, err = c.List(ctx, me)
	if CodeOf(err) != ReasonUnreachable || containsToken(err) || c.Available() {
		t.Fatalf("no socket: %v", err)
	}
}

func containsToken(err error) bool { return err != nil && strings.Contains(err.Error(), token) }

func ptr[T any](v T) *T { return &v }

// The administrator's token never leaves the console: a gateway that records what it receives sees an order, never the token, in
// a header or anywhere else of the request.
func TestTokenIsNeverSent(t *testing.T) {
	sock, err := os.MkdirTemp("", "gwa")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(sock) })
	path := filepath.Join(sock, "a")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var seen []string
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, r.URL.String()+"\n"+fmt.Sprint(r.Header)+"\n"+string(b))
		mu.Unlock()
		if r.Header.Get(wire.OrderHeader) == "" || r.Header.Get(wire.TokenHeader) != "" {
			t.Errorf("headers: %v", r.Header)
		}
		w.Write([]byte(`{}`))
	})}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	signer, err := order.NewSigner(wire.OrderAudience)
	if err != nil {
		t.Fatal(err)
	}
	c := New(path, signer)
	if _, err := c.List(context.Background(), Caller{Token: token, Admin: root}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Door(context.Background(), Caller{Token: token, Admin: root}, VerbOpen, wire.DoorBody{Domain: "example.org"}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 {
		t.Fatalf("%d requests", len(seen))
	}
	for _, s := range seen {
		if strings.Contains(s, token) {
			t.Errorf("the token is in a request: %s", s)
		}
	}
}
