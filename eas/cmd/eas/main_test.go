package main

import (
	"context"
	"io"
	"log/slog"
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

	"github.com/fluid-ng/modules/front/internal/eas"
)

// testServer is a minimal EAS server for the routing and listener tests, which do not exercise the
// ActiveSync handler itself.
func testServer(t *testing.T) *eas.Server {
	t.Helper()
	store, err := eas.NewStateStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return eas.NewServer(eas.NewMemory(), store, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestHealthz(t *testing.T) {
	ts := httptest.NewServer(routes(testServer(t)))
	t.Cleanup(ts.Close)
	res, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || string(b) != "ok\n" {
		t.Fatalf("%d %q", res.StatusCode, b)
	}
}

// The console socket answers /healthz without a token (for the module panel), but never the
// ActiveSync route.
func TestAdminRoutesHealthz(t *testing.T) {
	ts := httptest.NewServer(adminRoutes(testServer(t)))
	t.Cleanup(ts.Close)
	res, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || string(b) != "ok\n" {
		t.Fatalf("admin /healthz: %d %q", res.StatusCode, b)
	}
	res2, err := http.Get(ts.URL + eas.Path)
	if err != nil {
		t.Fatal(err)
	}
	res2.Body.Close()
	if res2.StatusCode != http.StatusNotFound {
		t.Errorf("the ActiveSync route must not be on the admin socket, got %d", res2.StatusCode)
	}
}

// TestAdminRoutesAnswerTheFormerPaths: the console's easadmin calls the former paths until it moves
// , on the console socket and on the development listener alike. Without rights, the handler
// itself answers "console interface off": a path the mux does not know would not.
func TestAdminRoutesAnswerTheFormerPaths(t *testing.T) {
	for name, h := range map[string]http.Handler{"admin": adminRoutes(testServer(t)), "routes": routes(testServer(t))} {
		ts := httptest.NewServer(h)
		for _, p := range []string{eas.AdminPath, eas.AdminDomainPath, eas.FormerAdminPath, eas.FormerAdminDomainPath} {
			res, err := http.Get(ts.URL + p)
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if !strings.Contains(string(b), "console interface off") {
				t.Errorf("%s %s: %d %q, not the handler", name, p, res.StatusCode, b)
			}
		}
		ts.Close()
	}
}

// allowAll lets every administrator act: the rights themselves are tested in package eas.
type allowAll struct{}

func (allowAll) AdminAccount(context.Context, string) (eas.Admin, error) {
	return eas.Admin{Name: "admin@x.test", ID: "id:admin@x.test"}, nil
}

func (allowAll) CheckRight(context.Context, string, string, string, string, string) (bool, error) {
	return true, nil
}

// TestAdminRoutesServeBothNames: on the console socket, each path, new and former, with each name of
// its query and of its body, new and former, is answered as before, until the console's easadmin moves
// ; the registry keeps the stored wipe kind.
func TestAdminRoutesServeBothNames(t *testing.T) {
	store, err := eas.NewStateStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Record("u@x.test", "devA", "iPhone"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetDomainSetting("x.test", eas.DomainSetting{AllowWipe: true}); err != nil {
		t.Fatal(err)
	}
	srv := eas.NewServer(eas.NewMemory(), store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv.SetRights(allowAll{})
	ts := httptest.NewServer(adminRoutes(srv))
	t.Cleanup(ts.Close)
	do := func(method, target, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, ts.URL+target, strings.NewReader(body))
		req.Header.Set("X-Admin-Token", "admintok")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		return res.StatusCode, string(b)
	}
	for _, p := range []string{eas.AdminPath, eas.FormerAdminPath} {
		for _, q := range []string{"?account=u@x.test", "?compte=u@x.test"} {
			if code, b := do(http.MethodGet, p+q, ""); code != http.StatusOK || !strings.Contains(b, `"appareil":"devA"`) {
				t.Errorf("GET %s%s: %d %q", p, q, code, b)
			}
			for _, body := range []string{`{"device":"devA","type":"full"}`, `{"appareil":"devA","type":"complet"}`} {
				if code, b := do(http.MethodPost, p+q, body); code != http.StatusNoContent {
					t.Errorf("POST %s%s %s: %d %q", p, q, body, code, b)
				}
				if k, _ := store.WipePending("u@x.test", "devA"); k != "complet" {
					t.Errorf("POST %s%s %s: stored kind %q", p, q, body, k)
				}
			}
		}
	}
	for _, p := range []string{eas.AdminDomainPath, eas.FormerAdminDomainPath} {
		for _, q := range []string{"?domain=x.test", "?domaine=x.test"} {
			if code, b := do(http.MethodGet, p+q, ""); code != http.StatusOK || !strings.Contains(b, `"allow_wipe":true`) {
				t.Errorf("GET %s%s: %d %q", p, q, code, b)
			}
		}
	}
}

// start runs serve on a free port, and gives its address, the way to stop it and its result.
func start(t *testing.T, h http.Handler, grace time.Duration) (string, context.CancelFunc, <-chan error) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	done := make(chan error, 1)
	go func() { done <- serve(ctx, l, h, grace) }()
	return "http://" + l.Addr().String(), stop, done
}

func TestStopLetsACommandFinish(t *testing.T) {
	arrived, release := make(chan struct{}), make(chan struct{})
	url, stop, done := start(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(arrived)
		<-release
		if r.Context().Err() != nil {
			t.Error("the command lost its context during the grace")
		}
		io.WriteString(w, "écrit")
	}), time.Minute)
	got := make(chan string, 1)
	go func() {
		res, err := http.Get(url)
		if err != nil {
			got <- err.Error()
			return
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		got <- string(b)
	}()
	<-arrived
	stop()
	select {
	case err := <-done:
		t.Fatalf("stopped before the command: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if b := <-got; b != "écrit" {
		t.Errorf("response: %q", b)
	}
	if err := <-done; err != nil {
		t.Error(err)
	}
}

// A Ping can hold its connection for an hour: it must not hold the stop as well.
func TestStopEndsAPing(t *testing.T) {
	arrived := make(chan struct{})
	url, stop, done := start(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(arrived)
		<-r.Context().Done()
	}), 50*time.Millisecond)
	go func() {
		if res, err := http.Get(url); err == nil {
			res.Body.Close()
		}
	}()
	<-arrived
	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting for the Ping")
	}
}

// unixListener listens on a fresh socket. Not t.TempDir: its path can outgrow sun_path on macOS.
func unixListener(t *testing.T) (*net.UnixListener, string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "eas")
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

// The socket systemd holds is the one served: what nginx sends reaches the service through it. An
// unnamed socket is the nginx one.
func TestSystemdListener(t *testing.T) {
	held, path := unixListener(t)
	f, err := held.File()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// What systemd would have put at descriptor 3, owned by nobody else: systemdListeners closes it.
	fd, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	pid := os.Getpid()
	ls, err := systemdListeners(env(map[string]string{"LISTEN_PID": strconv.Itoa(pid), "LISTEN_FDS": "1"}), pid, uintptr(fd))
	if err != nil {
		t.Fatal(err)
	}
	l, ok := ls["nginx"]
	if !ok || len(ls) != 1 {
		t.Fatalf("want one socket named nginx, got %d: %v", len(ls), ls)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, l, routes(testServer(t)), time.Second) }()
	if err := health("unix:"+path, 2*time.Second); err != nil {
		t.Errorf("health through the systemd socket: %v", err)
	}
	stop()
	if err := <-done; err != nil {
		t.Error(err)
	}
}

// A socket systemd names (FileDescriptorName, in LISTEN_FDNAMES) is keyed by that name: this is how
// the console's "admin" socket is told apart from the nginx one.
func TestSystemdListenerNamesTheConsoleSocket(t *testing.T) {
	held, _ := unixListener(t)
	f, err := held.File()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fd, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	pid := os.Getpid()
	ls, err := systemdListeners(env(map[string]string{
		"LISTEN_PID": strconv.Itoa(pid), "LISTEN_FDS": "1", "LISTEN_FDNAMES": "admin",
	}), pid, uintptr(fd))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ls["admin"]; !ok || len(ls) != 1 {
		t.Fatalf("want the socket named admin, got %v", ls)
	}
	for _, l := range ls {
		l.Close()
	}
}

func TestSystemdListenerRefusesWhatIsNotForIt(t *testing.T) {
	pid := os.Getpid()
	for name, vars := range map[string]map[string]string{
		"nothing passed":         {},
		"meant for another":      {"LISTEN_PID": strconv.Itoa(pid + 1), "LISTEN_FDS": "1"},
		"none at all":            {"LISTEN_PID": strconv.Itoa(pid), "LISTEN_FDS": "0"},
		"no count":               {"LISTEN_PID": strconv.Itoa(pid)},
		"not a socket, a number": {"LISTEN_PID": strconv.Itoa(pid), "LISTEN_FDS": "x"},
	} {
		if _, err := systemdListeners(env(vars), pid, 1<<20); err == nil {
			t.Errorf("%s: accepted", name)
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
		t.Errorf("200: %v", err)
	}
	code.Store(http.StatusServiceUnavailable)
	if err := health("unix:"+path, 2*time.Second); err == nil {
		t.Error("503 taken for healthy")
	}
	if err := health("unix:"+path+".absent", 2*time.Second); err == nil {
		t.Error("no service taken for healthy")
	}
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	ts := httptest.NewServer(routes(testServer(t)))
	t.Cleanup(ts.Close)
	if err := health(strings.TrimPrefix(ts.URL, "http://"), 2*time.Second); err != nil {
		t.Errorf("over TCP, with an HTTP_PROXY in the environment: %v", err)
	}
}
