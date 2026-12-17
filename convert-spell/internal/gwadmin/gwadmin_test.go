// SPDX-License-Identifier: AGPL-3.0-or-later

package gwadmin

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/admin"
	"github.com/fluid-ng/modules/front/internal/gateway/adminapi"
	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
)

const token = "0_administration-token-of-the-test"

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
	h := adminapi.Handler(adminapi.Config{Store: store, Log: lg, Audit: trail,
		Verify: func(ctx context.Context, tok string) (adminapi.Identity, error) {
			if tok != token {
				return adminapi.Identity{}, adminapi.ErrNotAdmin
			}
			return adminapi.Identity{ID: "root", Name: "root@example.org"}, nil
		},
		Lookup: func(ctx context.Context, tok, key string) (admin.Account, error) {
			return admin.Account{ID: "a1", Name: "a1@example.org"}, nil
		}})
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
	return New(path), path
}

func TestClientAgainstTheGatewayHandler(t *testing.T) {
	c, path := serveGateway(t)
	ctx := context.Background()
	if !c.Available() || c.Health(ctx) != nil {
		t.Fatalf("available %v, health %v", c.Available(), c.Health(ctx))
	}
	me := Caller{Token: token}
	// A token the gateway does not vouch for: refused, by its code.
	if _, err := c.List(ctx, Caller{Token: "0_someone"}); CodeOf(err) != CodeNotGlobal {
		t.Fatalf("a wrong token: %v", err)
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
