// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acme"
)

// shortDir: a Unix socket's path holds 104 bytes on macOS, and t.TempDir is long there.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sante")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// serveUnix answers on a Unix socket of dir with h, until the test ends.
func serveUnix(t *testing.T, dir string, h http.Handler) string {
	t.Helper()
	path := filepath.Join(dir, "console.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return path
}

// -sante: 0 when /sante answers 200, without the flags a run needs; 1 on another status or no
// socket; 2 for an address other than unix:, or an argument more.
func TestHealthFlag(t *testing.T) {
	dir := shortDir(t)
	var asked []string
	status := http.StatusOK
	path := serveUnix(t, dir, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Method+" "+r.URL.Path)
		w.WriteHeader(status)
	}))
	run1 := func(args ...string) (int, string) {
		var stderr strings.Builder
		return run(context.Background(), args, &stderr, nil), stderr.String()
	}

	if code, out := run1("-sante", "unix:"+path); code != 0 || out != "" {
		t.Errorf("sain : %d %q", code, out)
	}
	if len(asked) != 1 || asked[0] != "GET "+acme.HealthPath {
		t.Errorf("demandé : %v", asked)
	}
	status = http.StatusServiceUnavailable
	if code, out := run1("-sante", "unix:"+path); code != 1 || !strings.Contains(out, "503") {
		t.Errorf("arrêté : %d %q", code, out)
	}
	if code, out := run1("-sante", "unix:"+filepath.Join(dir, "absent.sock")); code != 1 || !strings.Contains(out, "-health") {
		t.Errorf("sans socket : %d %q", code, out)
	}
	for _, args := range [][]string{{"-sante", path}, {"-sante", "unix:"}, {"-sante", "127.0.0.1:1"},
		{"-sante", "unix:" + path, "plus"}} {
		if code, out := run1(args...); code != 2 || !strings.Contains(out, "-health") {
			t.Errorf("%q : %d %q", args, code, out)
		}
	}
	if len(asked) != 2 {
		t.Errorf("demandé hors des cas valides : %v", asked)
	}
}

// An agent that does not answer: health gives up at its timeout, and -sante's stays under the 5 s
// that fluid-ng-admin-config waits.
func TestHealthTimeout(t *testing.T) {
	if healthTimeout <= 0 || healthTimeout >= 5*time.Second {
		t.Errorf("healthTimeout : %v", healthTimeout)
	}
	release := make(chan struct{})
	path := serveUnix(t, shortDir(t), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer close(release)
	done := make(chan error, 1)
	go func() { done <- health(path, 200*time.Millisecond) }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("sans réponse : pas d'erreur")
		}
	case <-time.After(3 * time.Second):
		t.Error("sans réponse : health attend encore")
	}
	// -sante itself: 1 after healthTimeout, not a wait without end.
	code := make(chan int, 1)
	go func() { code <- run(context.Background(), []string{"-sante", "unix:" + path}, io.Discard, nil) }()
	select {
	case c := <-code:
		if c != 1 {
			t.Errorf("-sante sans réponse : %d", c)
		}
	case <-time.After(healthTimeout + 2*time.Second):
		t.Error("-sante sans réponse : attend encore")
	}
}
