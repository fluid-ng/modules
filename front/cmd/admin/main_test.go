// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/admin/demo"
)

func unixListener(t *testing.T) (*net.UnixListener, string) {
	t.Helper()
	// Short path: a Unix socket name is limited to about a hundred bytes.
	dir, err := os.MkdirTemp("", "adm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l, path
}

func env(vars map[string]string) func(string) string { return func(k string) string { return vars[k] } }

func healthz() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) })
	return mux
}

// The socket systemd holds is the one served: what nginx sends reaches the console through it.
func TestSystemdListener(t *testing.T) {
	held, path := unixListener(t)
	f, err := held.File()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// What systemd would have put at descriptor 3, owned by nobody else: systemdListener closes it.
	fd, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	pid := os.Getpid()
	l, err := systemdListener(env(map[string]string{"LISTEN_PID": strconv.Itoa(pid), "LISTEN_FDS": "1"}), pid, uintptr(fd))
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, l, healthz(), time.Second) }()
	if err := health("unix:"+path, 2*time.Second); err != nil {
		t.Errorf("santé par le socket de systemd : %v", err)
	}
	stop()
	if err := <-done; err != nil {
		t.Error(err)
	}
}

func TestSystemdListenerRefusesWhatIsNotForIt(t *testing.T) {
	pid := os.Getpid()
	for name, vars := range map[string]map[string]string{
		"rien de transmis":           {},
		"destiné à un autre":         {"LISTEN_PID": strconv.Itoa(pid + 1), "LISTEN_FDS": "1"},
		"deux sockets":               {"LISTEN_PID": strconv.Itoa(pid), "LISTEN_FDS": "2"},
		"sans nombre":                {"LISTEN_PID": strconv.Itoa(pid)},
		"nombre qui n'en est pas un": {"LISTEN_PID": strconv.Itoa(pid), "LISTEN_FDS": "x"},
	} {
		if _, err := systemdListener(env(vars), pid, 1<<20); err == nil {
			t.Errorf("%s : accepté", name)
		}
	}
}

func TestHealth(t *testing.T) {
	l, path := unixListener(t)
	var code atomic.Int32
	code.Store(http.StatusOK)
	go http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(int(code.Load()))
	}))
	if err := health("unix:"+path, 2*time.Second); err != nil {
		t.Errorf("200 : %v", err)
	}
	code.Store(http.StatusServiceUnavailable)
	if err := health("unix:"+path, 2*time.Second); err == nil {
		t.Error("503 pris pour une console saine")
	}
	if err := health("unix:"+path+".absent", 2*time.Second); err == nil {
		t.Error("aucune console, prise pour une console saine")
	}
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	ts := httptest.NewServer(healthz())
	t.Cleanup(ts.Close)
	if err := health(strings.TrimPrefix(ts.URL, "http://"), 2*time.Second); err != nil {
		t.Errorf("en TCP, avec un HTTP_PROXY dans l'environnement : %v", err)
	}
}

func TestVerifyZimbra(t *testing.T) {
	for addr, ok := range map[string]bool{
		"https://127.0.0.1:7071":       true,
		"https://mail.exemple.fr:7071": true,
		"http://127.0.0.1:7071":        true,
		"http://mail.exemple.fr:7071":  false,
		"https://127.0.0.1:7071/admin": false,
		"ftp://127.0.0.1":              false,
	} {
		if err := verifyZimbra(addr); (err == nil) != ok {
			t.Errorf("%s : %v", addr, err)
		}
	}
}

// hostedOn names the server the console talks to, for its guards on the services: -zimbra-nom,
// else the host of -zimbra when it is a name; an address names no server.
func TestHostedOn(t *testing.T) {
	for _, c := range []struct{ address, name, want string }{
		{"https://127.0.0.1:7071", "mail.exemple.fr", "mail.exemple.fr"},
		{"https://127.0.0.1:7071", "", ""},
		{"https://[::1]:7071", "", ""},
		{"http://localhost:7071", "", ""},
		{"https://mail.exemple.fr:7071", "", "mail.exemple.fr"},
	} {
		if got := hostedOn(c.address, c.name); got != c.want {
			t.Errorf("hostedOn(%q, %q) = %q, attendu %q", c.address, c.name, got, c.want)
		}
	}
}

func TestUnixSocket(t *testing.T) {
	for _, c := range []struct {
		v, path string
		ok      bool
	}{
		{acmeDefault, "/run/fluid-ng-admin-acme/console.sock", true},
		{webmailDefault, "/run/fluid-ng-front/health.sock", true},
		{"unix:/essai/admin.sock", "/essai/admin.sock", true},
		{"unix:essai.sock", "", false},
		{"/essai/admin.sock", "", false},
		{"unix:", "", false},
		{"127.0.0.1:7094", "", false},
	} {
		if path, ok := unixSocket(c.v); ok != c.ok || ok && path != c.path {
			t.Errorf("unixSocket(%q) = %q, %v", c.v, path, ok)
		}
	}
}

// The demo's agent judges by the demo directory: a global administrator reads, the administrator
// of a domain is refused, getCertificateInfo named.
func TestDemoACME(t *testing.T) {
	ctx := context.Background()
	dir := demo.New(time.Now())
	login := func(account string) string {
		tok, err := dir.Login(ctx, account, "x-essai")
		var second *admin.SecondFactor
		if errors.As(err, &second) {
			tok, err = dir.LoginCode(ctx, account, second.Token, demo.Code)
		}
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	ag := demoACME(dir)
	if _, err := ag.State(ctx, acmeadmin.Caller{Token: login("admin@exemple.test")}); err != nil {
		t.Errorf("administrateur global : %v", err)
	}
	_, err := ag.Events(ctx, acmeadmin.Caller{Token: login("domaine@filiale.test")})
	if acmeadmin.ReasonOf(err) != acmeadmin.ReasonRight || acmeadmin.RightOf(err) != acmeadmin.RightRead ||
		!strings.HasSuffix(acmeadmin.MessageOf(err), demo.Host) {
		t.Errorf("administrateur de domaine : %v", err)
	}
	if _, err := ag.State(ctx, acmeadmin.Caller{Token: "inconnu"}); acmeadmin.ReasonOf(err) != acmeadmin.ReasonZimbra {
		t.Errorf("jeton inconnu : %v", err)
	}
}

// A console installed without the second-factor package starts with the requirement off, and refuses to start with it on,
// in words that say why; with the package, or in the demo, it starts either way.
func TestCheckSecondFactor(t *testing.T) {
	status := func(content string) string {
		p := filepath.Join(t.TempDir(), "status")
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	without := status("Package: zimbra-core\nStatus: install ok installed\nVersion: 10.1.21\n")
	with := status("Package: fluid-ng-2fa\nStatus: install ok installed\nVersion: 0.9.5-zcsng5\n")
	if err := checkSecondFactor(false, false, without); err != nil {
		t.Errorf("requirement off, no package: %v", err)
	}
	err := checkSecondFactor(true, false, without)
	if err == nil || !strings.Contains(err.Error(), "is not installed on this server") || !strings.Contains(err.Error(), "-require-second-factor") {
		t.Errorf("requirement on, no package: %v", err)
	}
	if err := checkSecondFactor(true, false, with); err != nil {
		t.Errorf("requirement on, package installed: %v", err)
	}
	if err := checkSecondFactor(true, true, without); err != nil {
		t.Errorf("the demo has nothing to ask: %v", err)
	}
	// What cannot be read is not taken for absent, and not for present.
	if err := checkSecondFactor(true, false, filepath.Join(t.TempDir(), "absent")); err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Errorf("unreadable status: %v", err)
	}
}
