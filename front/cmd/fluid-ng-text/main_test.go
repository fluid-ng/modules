// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/textservice"
)

func TestListenRefuses(t *testing.T) {
	dir := t.TempDir()
	taken := filepath.Join(dir, "taken.sock")
	if err := os.WriteFile(taken, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, spec := range []string{"127.0.0.1:7790", ":7790", "unix:relative.sock", "unix:", "tcp:/x", "", "unix:" + taken} {
		if ln, err := listen(spec); err == nil {
			ln.Close()
			t.Errorf("%q accepted", spec)
		}
	}
	if _, err := os.Stat(taken); err != nil {
		t.Errorf("the file at the path was replaced: %v", err)
	}
	ln, err := listen("unix:" + filepath.Join(dir, "fresh.sock"))
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
}

func TestHealth(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "h.sock")
	if err := health(sock, time.Second); err == nil {
		t.Error("no service, and health says yes")
	}
	ln, err := listen("unix:" + sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: textservice.New(textservice.Handler{})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	if err := health(sock, 2*time.Second); err != nil {
		t.Errorf("health: %v", err)
	}
	if err := health("relative", time.Second); err == nil {
		t.Error("a relative path accepted")
	}
}

// The service links what it needs and no more: not the webmail's server, not the Zimbra client, not the gateway. The list of the
// packages of this module it links is pinned: a package added to it is a decision, written here.
func TestDependencies(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", ".").Output()
	if errors.Is(err, exec.ErrNotFound) {
		t.Skip("no go command here")
	}
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	const prefix = "github.com/fluid-ng/modules/front/"
	var mine []string
	for _, p := range strings.Fields(string(out)) {
		if rest, ok := strings.CutPrefix(p, prefix); ok {
			mine = append(mine, rest)
		}
	}
	for _, p := range mine {
		for _, banned := range []string{"internal/web", "internal/zimbra", "internal/gateway", "internal/httpsec", "internal/coreweb"} {
			if p == banned || strings.HasPrefix(p, banned+"/") {
				t.Errorf("the service links %s", p)
			}
		}
	}
	slices.Sort(mine)
	want := []string{
		"cmd/fluid-ng-text", "internal/cli", "internal/i18n", "internal/lecture", "internal/mail", "internal/modeltext",
		"internal/sdsocket", "internal/textproto", "internal/textservice",
	}
	if got := strings.Join(mine, " "); got != strings.Join(want, " ") {
		t.Errorf("the packages of the module that it links:\n got: %s\nwant: %s", got, strings.Join(want, " "))
	}
}
