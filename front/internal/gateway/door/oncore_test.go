// SPDX-License-Identifier: AGPL-3.0-or-later

package door

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/fakecore"
	"github.com/fluid-ng/modules/front/internal/gateway/gocore"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// The Go core's fixture: its accounts are uuids, and the grant holds a gateway secret.
const (
	goAccountA = "0b6c2a1e-0000-4000-8000-00000000000a"
	goAccountB = "0b6c2a1e-0000-4000-8000-00000000000b"
	goSecret   = "secret-de-passerelle-de-synthese"
)

// newGoFixture is newFixture on the Go core: the door opens account A's mailbox through gocore,
// with the grant's gateway secret, on fakecore's GoSocket over the same synthetic mailbox.
func newGoFixture(t *testing.T, scopes ...tools.Scope) *fixture {
	t.Helper()
	return newFixtureOn(t, true, scopes...)
}

// goSocketCore serves mail's mailboxes as the Go core's socket for the gateway, account A's with
// goSecret, and returns gocore on it, as the door's core.
func goSocketCore(t *testing.T, mail *fakecore.Core) Core {
	t.Helper()
	sock := mail.GoSocket()
	sock.Secret(addressA, goSecret)
	// A socket's path is short: the test's own directory may not be.
	dir, err := os.MkdirTemp("", "dg")
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		os.RemoveAll(dir)
		t.Fatal(err)
	}
	srv := &http.Server{Handler: sock, ReadHeaderTimeout: 5 * time.Second}
	go srv.Serve(l)
	t.Cleanup(func() {
		srv.Close()
		os.RemoveAll(dir)
	})
	gc, err := gocore.New(gocore.Config{Socket: socket, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return Of[*gocore.Mailbox](gc)
}

// cid is a fakecore identifier as the fixture's core names it.
func (f *fixture) cid(id string) string {
	if f.onGo {
		return fakecore.UUID(id)
	}
	return id
}
