// Command eas: proof of concept of an Exchange ActiveSync server.
//
//	eas -demo                               fictional in-memory account, any password
//	eas -zimbra https://mail.example.org    accounts of the Zimbra server
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata" // the zones of events, whatever the host has

	"github.com/fluid-ng/modules/front/internal/eas"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

// stopGrace is what each stage of a stop may last.
const stopGrace = 5 * time.Second

func main() {
	listen := flag.String("listen", "127.0.0.1:7096", `listen address, or "systemd" for the socket systemd passes`)
	healthOf := flag.String("health", "", "ask the service at this address (host:port, or unix:/path) whether it answers, then exit")
	zimbraURL := flag.String("zimbra", "", "Zimbra server address")
	zimbraCA := flag.String("zimbra-ca", "", "PEM file of the authority that signed Zimbra's certificate, on top of the system's")
	zimbraAdmin := flag.String("zimbra-admin", "", "Zimbra admin SOAP address for the console's right check (default: the -zimbra host on port 7071)")
	zimbraAuth := flag.String("zimbra-auth", "", "endpoint for the AuthRequest, so a two-factor account can use an app-specific password (production: https://127.0.0.1:<zimbraMtaAuthPort>); empty: the -zimbra address")
	demo := flag.Bool("demo", false, "fictional in-memory account, no Zimbra server")
	state := flag.String("state", "eas-state", "device state directory")
	accounts := flag.String("accounts", "", "comma-separated addresses allowed in; empty: every account")
	proxies := flag.String("proxy", "", `trusted proxies, comma-separated (10.0.0.1, 10.0.0.0/8, or "unix" for whoever reaches the Unix socket); required behind nginx`)
	flag.Parse()

	if *healthOf != "" {
		if err := health(*healthOf, 2*time.Second); err != nil {
			fmt.Fprintln(os.Stderr, "eas: -health:", err)
			os.Exit(1)
		}
		return
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	// -demo accepts any password: it must never be reachable in production. It refuses the systemd
	// socket (how the package runs) and any non-loopback bind.
	if *demo {
		if *listen == "systemd" {
			fmt.Fprintln(os.Stderr, "eas: -demo is for local development and does not take the systemd socket")
			os.Exit(2)
		}
		if host, _, err := net.SplitHostPort(*listen); err == nil {
			if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
				fmt.Fprintln(os.Stderr, "eas: -demo listens on loopback only (127.0.0.1 or [::1])")
				os.Exit(2)
			}
		}
	}
	var src eas.Source
	var rights eas.Rights // the console interface is on only with a Zimbra admin endpoint
	switch {
	case *demo:
		m := eas.NewMemory()
		m.Add("2", "Claire Martin", "claire.martin@example.org", "Cover schedule", "Here is the schedule for the week.")
		m.Add("2", "Accounting", "accounting@example.org", "Invoice to approve", "Could you approve the invoice before Friday?")
		go func() {
			for i := 1; ; i++ {
				time.Sleep(2 * time.Minute)
				m.Add("2", "Demo", "demo@example.org", fmt.Sprintf("Demo message %d", i), "A new message.")
			}
		}()
		src = m
	case *zimbraURL != "":
		client := zimbra.NewClient(*zimbraURL)
		client.Agent = "fluid-ng-eas"
		if *zimbraCA != "" {
			if err := client.TrustCA(*zimbraCA); err != nil {
				fmt.Fprintln(os.Stderr, "eas: -zimbra-ca:", err)
				os.Exit(2)
			}
		}
		// The AuthRequest goes to the MTA auth port (a two-factor account's app-specific password is
		// refused on 443); the certificate there is the server's own, verified under its name even over
		// the loopback.
		if *zimbraAuth != "" {
			name, err := hostOf(*zimbraURL)
			if err != nil {
				fmt.Fprintln(os.Stderr, "eas: -zimbra:", err)
				os.Exit(2)
			}
			if err := client.AuthEndpoint(*zimbraAuth, name); err != nil {
				fmt.Fprintln(os.Stderr, "eas: -zimbra-auth:", err)
				os.Exit(2)
			}
		}
		src = eas.NewZimbra(client)
		adminBase := *zimbraAdmin
		if adminBase == "" {
			b, err := adminBaseFrom(*zimbraURL)
			if err != nil {
				fmt.Fprintln(os.Stderr, "eas: -zimbra-admin:", err)
				os.Exit(2)
			}
			adminBase = b
		}
		// The admin right check reuses the client's HTTP, which already trusts Zimbra's CA.
		rights = eas.NewAdminRights(adminBase, client.HTTP)
	default:
		fmt.Fprintln(os.Stderr, "eas: -zimbra or -demo is required")
		os.Exit(2)
	}
	store, err := eas.NewStateStore(*state)
	if err != nil {
		fmt.Fprintln(os.Stderr, "eas:", err)
		os.Exit(1)
	}
	srv := eas.NewServer(src, store, logger)
	if err := srv.TrustProxies(*proxies); err != nil {
		fmt.Fprintln(os.Stderr, "eas: -proxy:", err)
		os.Exit(2)
	}
	if *accounts != "" {
		srv.Accounts = map[string]bool{}
		for a := range strings.SplitSeq(*accounts, ",") {
			srv.Accounts[strings.ToLower(strings.TrimSpace(a))] = true
		}
	}
	if rights != nil {
		srv.SetRights(rights)
	}
	listeners, err := listenAll(*listen)
	if err != nil {
		fmt.Fprintln(os.Stderr, "eas:", err)
		os.Exit(1)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	// Each listener is served on its own, under the same stop signal. The nginx-facing socket answers
	// the ActiveSync route; the "admin" socket (a second systemd socket, owned by the console's group)
	// answers only the console interface — which therefore never rides the nginx socket. Over TCP, for
	// development, the one listener answers both.
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	for name, l := range listeners {
		h := nginxRoutes(srv)
		switch {
		case name == "admin":
			h = adminRoutes(srv)
		case *listen != "systemd":
			h = routes(srv)
		}
		logger.Info("eas: listening", "socket", name, "address", l.Addr().String())
		wg.Add(1)
		go func(l net.Listener, h http.Handler) {
			defer wg.Done()
			if err := serve(ctx, l, h, stopGrace); err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				cancel() // one listener failing stops the others
			}
		}(l, h)
	}
	wg.Wait()
	if firstErr != nil {
		fmt.Fprintln(os.Stderr, "eas:", firstErr)
		os.Exit(1)
	}
	logger.Info("eas: stopped")
}

// listenAll opens the listen address. "systemd" takes the sockets systemd holds for this service (one
// or more, by name): they stay systemd's while the service stops, restarts or crashes, so no other
// local account can take an endpoint in between to collect the passwords nginx forwards.
func listenAll(spec string) (map[string]net.Listener, error) {
	if spec == "systemd" {
		return systemdListeners(os.Getenv, os.Getpid(), sdListenFDsStart)
	}
	l, err := net.Listen("tcp", spec)
	if err != nil {
		return nil, err
	}
	return map[string]net.Listener{"nginx": l}, nil
}

// sdListenFDsStart is the first descriptor systemd passes (SD_LISTEN_FDS_START).
const sdListenFDsStart = 3

// systemdListeners reads the sd_listen_fds protocol: the sockets meant for this very process, keyed
// by their FileDescriptorName (LISTEN_FDNAMES); the first unnamed one is "nginx". The console socket
// is optional, so one socket is enough — the admin interface is simply off without it.
func systemdListeners(getenv func(string) string, pid int, startFD uintptr) (map[string]net.Listener, error) {
	if getenv("LISTEN_PID") != strconv.Itoa(pid) {
		return nil, errors.New("-listen systemd: no socket passed by systemd to this process (LISTEN_PID)")
	}
	n, err := strconv.Atoi(getenv("LISTEN_FDS"))
	if err != nil || n < 1 {
		return nil, fmt.Errorf("-listen systemd: at least one socket expected, LISTEN_FDS=%q", getenv("LISTEN_FDS"))
	}
	names := strings.Split(getenv("LISTEN_FDNAMES"), ":")
	// What a child would inherit is not meant for it.
	for _, k := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"} {
		os.Unsetenv(k)
	}
	out := map[string]net.Listener{}
	for i := 0; i < n; i++ {
		name := "nginx"
		if i < len(names) && names[i] != "" && names[i] != "unknown" {
			name = names[i]
		} else if i > 0 {
			name = fmt.Sprintf("socket%d", i)
		}
		f := os.NewFile(startFD+uintptr(i), name)
		l, err := net.FileListener(f)
		f.Close() // FileListener keeps its own copy
		if err != nil {
			return nil, fmt.Errorf("-listen systemd: socket %q: %w", name, err)
		}
		out[name] = l
	}
	return out, nil
}

// health asks a running service for /healthz, over TCP or a Unix socket: the installer's check.
// Never through an HTTP proxy of the environment.
func health(target string, timeout time.Duration) error {
	network, address := "tcp", target
	if path, ok := strings.CutPrefix(target, "unix:"); ok {
		network, address = "unix", path
	}
	client := &http.Client{Timeout: timeout, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, address)
		},
	}}
	res, err := client.Get("http://localhost/healthz")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("/healthz: %s", res.Status)
	}
	return nil
}

// healthz answers that the service is up, with no token and no right check. It is the installer's
// check on the nginx socket, and the console's "is the module answering" on the admin socket.
func healthz(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") }

// nginxRoutes is what the nginx-facing socket answers: the ActiveSync route, which nginx passes on
// (an exact-match location), and /healthz, which reaches the service only over the local socket, for
// the installer's check. Never the console paths — in production those live on the admin socket alone.
func nginxRoutes(srv *eas.Server) http.Handler {
	mux := http.NewServeMux()
	mux.Handle(eas.Path, srv)
	mux.HandleFunc("GET /healthz", healthz)
	return mux
}

// adminRoutes is what the console socket answers: the device and domain interfaces, a tokenless
// /healthz for the console's module panel, and nothing else. That socket is owned by the console's
// group (SocketGroup), so only the console can open it; nginx never sees it.
func adminRoutes(srv *eas.Server) http.Handler {
	mux := http.NewServeMux()
	adminPaths(mux, srv)
	mux.HandleFunc("GET /healthz", healthz)
	return mux
}

// adminPaths serves the device and domain interfaces, under their paths and their former ones.
func adminPaths(mux *http.ServeMux, srv *eas.Server) {
	mux.HandleFunc(eas.AdminPath, srv.ServeAdmin)
	mux.HandleFunc(eas.AdminDomainPath, srv.ServeDomain)
	mux.HandleFunc(eas.FormerAdminPath, srv.ServeAdmin)
	mux.HandleFunc(eas.FormerAdminDomainPath, srv.ServeDomain)
}

// routes serves both on one listener, for local development over TCP (no nginx, no separate socket).
// In production the two never share a listener: see nginxRoutes and adminRoutes.
func routes(srv *eas.Server) http.Handler {
	mux := http.NewServeMux()
	mux.Handle(eas.Path, srv)
	adminPaths(mux, srv)
	mux.HandleFunc("GET /healthz", healthz)
	return mux
}

// adminBaseFrom derives the admin SOAP address from the -zimbra address: the same host, on 7071.
func adminBaseFrom(zimbra string) (string, error) {
	host, err := hostOf(zimbra)
	if err != nil {
		return "", err
	}
	return "https://" + net.JoinHostPort(host, "7071"), nil
}

// hostOf is the host of a URL, without the port: the name the certificate must carry.
func hostOf(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if u.Hostname() == "" {
		return "", fmt.Errorf("no host in %q", raw)
	}
	return u.Hostname(), nil
}

// serve answers until ctx ends. A stop gives commands the time to finish and to write their state,
// then ends what still holds its connection: a Ping can wait for an hour.
func serve(ctx context.Context, l net.Listener, h http.Handler, grace time.Duration) error {
	requests, abort := context.WithCancel(context.Background())
	defer abort()
	server := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second,
		BaseContext: func(net.Listener) context.Context { return requests }}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(l) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	shutdown := func() error {
		wait, cancel := context.WithTimeout(context.Background(), grace)
		defer cancel()
		return server.Shutdown(wait)
	}
	if err := shutdown(); !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	abort()
	return shutdown()
}
