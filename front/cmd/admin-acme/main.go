// SPDX-License-Identifier: AGPL-3.0-or-later

// Command admin-acme: the console's Let's Encrypt agent (docs/admin/certificats.md, § 3.2). It runs
// as fluid-ng-acme, answers the console on console.sock and the challenges on challenge.sock, two sockets
// systemd holds, and writes each step to its journal. When the journal no longer writes, it does
// nothing more: it stops, in error.
//
//	admin-acme -zimbra-name mail.example.org -zimbra-ca /opt/zimbra/conf/ca/ca.pem
//	admin-acme -listen unix:/path/console.sock -challenge unix:/path/challenge.sock -state … -journal … -zimbra-name …
//	admin-acme -health unix:/run/fluid-ng-admin-acme/console.sock   health check of a running agent
//
// Under systemd (-listen systemd), console.sock is the main socket and challenge.sock the one named
// "challenge" (or "defi", as it was); the state is the StateDirectory systemd gives ($STATE_DIRECTORY).
package main

import (
	"context"
	"crypto/x509"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/fluid-ng/modules/front/internal/acme"
	"github.com/fluid-ng/modules/front/internal/cli"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/journald"
	"github.com/fluid-ng/modules/front/internal/maildns"
	"github.com/fluid-ng/modules/front/internal/sdsocket"
)

// name is the agent's name in its messages.
const name = "fluid-ng-admin-acme"

// stopGrace is what a request under way gets to finish when the agent stops.
const stopGrace = 10 * time.Second

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	// logrotate renames the journal, then sends SIGHUP: the agent reopens it under its name.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	code := run(ctx, os.Args[1:], os.Stderr, hup)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stderr io.Writer, hup <-chan os.Signal) int {
	o, ok := parse(args, stderr)
	if !ok {
		return 2
	}
	l := i18n.Process()
	if o.health != "" {
		if err := health(o.health, healthTimeout); err != nil {
			fmt.Fprintln(stderr, l.Tf("%s: -health: %s", name, i18n.In(l, err)))
			return 1
		}
		return 0
	}
	log := slog.New(slog.NewTextHandler(stderr, nil))
	// journald may not be up yet at start: the journal connects on its first send.
	journal, err := acme.OpenJournal(o.journalPath, log, journald.Open(journald.Socket))
	if err != nil {
		fmt.Fprintln(stderr, l.Tf("%s: journal: %s", name, i18n.In(l, err)))
		return 1
	}
	defer journal.Close()
	consoleL, challengeLs, err := listen(o.listening, o.challenge)
	if err != nil {
		fmt.Fprintln(stderr, l.Tf("%s: -listen: %s", name, i18n.In(l, err)))
		return 2
	}
	defer consoleL.Close()
	for _, l := range challengeLs {
		defer l.Close()
	}

	fatal := make(chan error, 1)
	w := build(ctx, o, journal, log, func(err error) {
		select {
		case fatal <- err:
		default:
		}
	})
	// Who started the agent, against what: the first line of each run.
	start := acme.Event{Action: acme.ActionStart, Detail: fmt.Sprintf("zimbra %s, port %d; directories %s and %s",
		o.server, o.port, o.dirs.Production, o.dirs.Staging)}
	if o.dirs.RootsFile != "" {
		// A test root: which one, so that a run against it is seen as such.
		start.Detail += fmt.Sprintf("; extra roots %s, sha256 %s", o.dirs.RootsFile, o.dirs.RootsHash)
	}
	if len(o.rootServers) > 0 {
		// The bench's DNS in place of the roots: the public view is then that of the bench.
		start.Detail += "; DNS roots " + o.dnsRoots
	}
	if len(o.public) > 0 {
		start.Detail += "; ranges held as public " + rangeList(o.public)
	}
	if err := w.agent.Trace(start); err != nil {
		fmt.Fprintln(stderr, l.Tf("%s: journal: cannot write, the agent does not start: %s", name, i18n.In(l, err)))
		return 1
	}

	// The timer of the window stops before Wait, whatever ends the run.
	wctx, stopWatch := context.WithCancel(ctx)
	defer stopWatch()
	w.agent.Watch(wctx)

	served := make(chan error, 2)
	go func() { served <- w.console.Serve(consoleL) }()
	for _, l := range challengeLs {
		go func() { served <- w.challenge.Serve(l) }()
	}
	log.Info("agent ready", "console", consoleL.Addr().String(), "challenge", challengeLs[0].Addr().String(), "zimbra", o.server)

	code := 0
wait:
	for {
		select {
		case <-ctx.Done():
			break wait
		case <-hup:
			// A failure reaches fatal: nothing more is written after it.
			_ = w.agent.Reopen()
		case err := <-fatal:
			fmt.Fprintln(stderr, l.Tf("%s: the journal is no longer written, the agent stops: %s", name, i18n.In(l, err)))
			code = 1
			break wait
		case err := <-served:
			fmt.Fprintln(stderr, l.Tf("%s: server: %s", name, i18n.In(l, err)))
			code = 1
			break wait
		}
	}
	// The request that met the failure still answers: Shutdown waits for it.
	sctx, cancel := context.WithTimeout(context.Background(), stopGrace)
	defer cancel()
	_ = w.console.Shutdown(sctx)
	_ = w.challenge.Shutdown(sctx)
	// An order or a restart under way writes its lines before the stop: once deployer or redemarrer
	// is sent, it goes to its end.
	stopWatch()
	w.agent.Wait()
	if code == 0 {
		if err := w.agent.Trace(acme.Event{Action: acme.ActionStop}); err != nil {
			fmt.Fprintln(stderr, l.Tf("%s: journal: the stop is not written: %s", name, i18n.In(l, err)))
			code = 1
		}
	}
	return code
}

// options are the flags of run, read and checked.
type options struct {
	// health: the path of console.sock given to -sante. The other options are then not read.
	health               string
	listening, challenge string
	dir, journalPath     string
	// server: -zimbra-name in lower case, before any use. A DNS name has no case, and the rule of the
	// names (§ 5) compares names in lower case: a server's name with capitals would never pass it.
	server      string
	port        uint16
	roots       *x509.CertPool
	dirs        acme.Directories
	dnsRoots    string
	rootServers []netip.AddrPort
	// public: the ranges of -public-ranges.
	public []netip.Prefix
	// resolvConf and resolvedConf: the files of the system's DNS servers, read at each run of the
	// controls (§ 5.2).
	resolvConf, resolvedConf string
}

// parse reads the flags. A fault is said on stderr, and ok is false.
func parse(args []string, stderr io.Writer) (o options, ok bool) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	healthOf := fs.String("health", "", "asks the agent listening on this socket (unix:/path of console.sock) whether it answers, then exits")
	listening := fs.String("listen", "systemd", `"systemd" for the sockets systemd passes (console.sock, and challenge.sock named challenge), or unix:/path of console.sock for a test`)
	challenge := fs.String("challenge", "", "unix:/path of challenge.sock, with -listen unix:")
	stateDir := fs.String("state", "", "the agent's state, in 0700; empty: $STATE_DIRECTORY")
	journalPath := fs.String("journal", acme.PlaceOf("journal", acme.JournalPath, acme.FormerJournalPath, stderr), "the agent's journal")
	server := fs.String("zimbra-name", "", "name of the server, taken in lower case: the target of CheckRight, and the name carried by mailboxd's certificate (required)")
	caFile := fs.String("zimbra-ca", "", "authority to add to the system's for mailboxd's certificate (Zimbra's ca.pem)")
	port := fs.Uint("zimbra-port", acme.AdminPort, "mailboxd's administration port, on 127.0.0.1")
	confPath := fs.String("acme-conf", acme.PlaceOf("acme.conf", acme.ConfigPath, acme.FormerConfigPath, stderr), "ACME directories, production and staging, and extra roots for tests")
	dnsRoots := fs.String("dns-roots", "", "address:port servers that replace the DNS roots, separated by commas, for the test bench: they then answer for any name")
	ranges := fs.String("public-ranges", "", "private ranges held as public, separated by commas, for the test bench's network; with -dns-roots")
	// Former option names, French, read as aliases of the English ones: an exemption written and dated,
	// as the plan asks. They go once the units and scripts (the packages of lot 4) name the new options and a GA has gone
	// by with both; Usage hides them from the help.
	cli.Alias(fs, "health", "sante")
	cli.Alias(fs, "listen", "ecoute")
	cli.Alias(fs, "challenge", "defi")
	cli.Alias(fs, "state", "etat")
	cli.Alias(fs, "zimbra-name", "zimbra-nom")
	cli.Alias(fs, "dns-roots", "dns-racines")
	cli.Alias(fs, "public-ranges", "plages-publiques")
	l := i18n.Process() // FLUID_NG_LANG, English by default
	fs.Usage = cli.Usage(fs, l, l.Tf("Usage of %s:", fs.Name()))
	if err := fs.Parse(args); err != nil {
		return o, false
	}
	if *healthOf != "" {
		path, ok := strings.CutPrefix(*healthOf, "unix:")
		if !ok || path == "" || fs.NArg() > 0 {
			fmt.Fprintln(stderr, l.Tf("%s: -health: a unix:/path of console.sock expected, with no further argument", name))
			return o, false
		}
		return options{health: path}, true
	}
	if fs.NArg() > 0 || *server == "" || *port == 0 || *port > 65535 {
		fmt.Fprintln(stderr, l.Tf("%s: -zimbra-name is required, and -zimbra-port goes from 1 to 65535", name))
		return o, false
	}
	dir := *stateDir
	if dir == "" {
		dir = os.Getenv("STATE_DIRECTORY")
	}
	if dir == "" {
		fmt.Fprintln(stderr, l.Tf("%s: neither -state nor $STATE_DIRECTORY", name))
		return o, false
	}
	roots, err := trusted(*caFile)
	if err != nil {
		fmt.Fprintln(stderr, l.Tf("%s: -zimbra-ca: %s", name, i18n.In(l, err)))
		return o, false
	}
	dirs, err := acme.ReadConfig(*confPath)
	if err != nil {
		fmt.Fprintln(stderr, l.Tf("%s: %s", name, i18n.In(l, err)))
		return o, false
	}
	rootServers, err := parseRoots(*dnsRoots)
	if err != nil {
		fmt.Fprintln(stderr, l.Tf("%s: -dns-roots: %s", name, i18n.In(l, err)))
		return o, false
	}
	public, err := parseRanges(*ranges)
	if err != nil {
		fmt.Fprintln(stderr, l.Tf("%s: -public-ranges: %s", name, i18n.In(l, err)))
		return o, false
	}
	// Without the bench's roots, the public view is that of the Internet: a private range is never
	// public there.
	if len(public) > 0 && len(rootServers) == 0 {
		fmt.Fprintln(stderr, l.Tf("%s: -public-ranges goes with -dns-roots", name))
		return o, false
	}
	return options{listening: *listening, challenge: *challenge, dir: dir, journalPath: *journalPath, server: strings.ToLower(*server),
		port: uint16(*port), roots: roots, dirs: dirs, dnsRoots: *dnsRoots, rootServers: rootServers, public: public,
		resolvConf: acme.ResolvConf, resolvedConf: acme.ResolvedConf}, true
}

// wiring is what run serves: the agent, and the servers of console.sock and challenge.sock.
type wiring struct {
	agent              *acme.Agent
	console, challenge *http.Server
}

// build makes the agent and its two servers. An order under way follows base: when base ends, its
// step under way is cut and nothing follows, until deployer is sent.
func build(base context.Context, o options, journal *acme.Journal, log *slog.Logger, stop func(error)) *wiring {
	// One challenge server: the orders put their tokens in it, and challenge.sock serves them.
	challenges := acme.NewChallenges()
	views := acme.Views{ResolvConf: o.resolvConf, ResolvedConf: o.resolvedConf, Roots: o.rootServers, Public: o.public}
	agent := &acme.Agent{
		Rights:     &acme.Rights{Server: o.server, Port: o.port, Roots: o.roots},
		Store:      &acme.StateStore{Dir: o.dir},
		Journal:    journal,
		CA:         &acme.Authority{Dirs: o.dirs},
		Challenges: challenges,
		Gestures:   &acme.Gestures{},
		Names:      views.Rule,
		Mail:       func() *maildns.Checker { return views.Mail(o.server) },
		Ports:      &acme.Prober{ServerName: o.server},
		Base:       base,
		Stop:       stop,
	}
	errorLog := slog.NewLogLogger(log.Handler(), slog.LevelWarn)
	return &wiring{
		agent: agent,
		console: &http.Server{Handler: agent.Handler(), ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout: 30 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 16 << 10, ErrorLog: errorLog},
		challenge: &http.Server{Handler: challenges, ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: time.Minute,
			MaxHeaderBytes: 16 << 10, ErrorLog: errorLog},
	}
}

// trusted: the system's authorities, and caFile's.
func trusted(caFile string) (*x509.CertPool, error) {
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	if caFile == "" {
		return pool, nil
	}
	b, err := os.ReadFile(caFile)
	if err != nil {
		return nil, err
	}
	if !pool.AppendCertsFromPEM(b) {
		return nil, i18n.Errorf("no PEM certificate in %s", caFile)
	}
	return pool, nil
}

// listen opens console.sock and challenge.sock: systemd's, or two unix paths for a test. Under systemd the socket of the challenge
// is named challenge, or defi as it was: both are served when the unit of before and the one of now are both there, so that
// the challenge falls on a socket whenever the proxy's relay is rewritten.
func listen(spec, challenge string) (consoleL net.Listener, challengeLs []net.Listener, err error) {
	if spec == "systemd" {
		if challenge != "" {
			return nil, nil, i18n.New("-challenge goes with -listen unix:; under systemd, challenge.sock is the socket named challenge")
		}
		consoleL, named, err := sdsocket.ListenSockets("systemd", "challenge", "defi")
		if err != nil {
			return nil, nil, err
		}
		for _, n := range []string{"challenge", "defi"} {
			if l := named[n]; l != nil {
				challengeLs = append(challengeLs, l)
			}
		}
		if len(challengeLs) == 0 {
			consoleL.Close()
			return nil, nil, i18n.New("systemd: the challenge socket (challenge) is missing")
		}
		return consoleL, challengeLs, nil
	}
	consolePath, ok1 := unixPath(spec)
	challengePath, ok2 := unixPath(challenge)
	if !ok1 || !ok2 {
		return nil, nil, i18n.New("-listen systemd, or -listen unix:/path and -challenge unix:/path")
	}
	if consoleL, err = net.Listen("unix", consolePath); err != nil {
		return nil, nil, err
	}
	l, err := net.Listen("unix", challengePath)
	if err != nil {
		consoleL.Close()
		return nil, nil, err
	}
	return consoleL, []net.Listener{l}, nil
}

// maxRoots: the root servers of the IANA are thirteen.
const maxRoots = 13

// parseRoots reads -dns-roots: address:port, separated by commas; "" is the roots of the IANA.
func parseRoots(s string) ([]netip.AddrPort, error) {
	if s == "" {
		return nil, nil
	}
	var out []netip.AddrPort
	for _, f := range strings.Split(s, ",") {
		ap, err := netip.ParseAddrPort(strings.TrimSpace(f))
		if err != nil || ap.Port() == 0 {
			return nil, i18n.Errorf("%q is not an address:port", f)
		}
		out = append(out, ap)
	}
	if len(out) > maxRoots {
		return nil, i18n.Errorf("%d servers, at most %d", len(out), maxRoots)
	}
	return out, nil
}

// maxRanges bounds -plages-publiques: a bench's network takes one or two ranges.
const maxRanges = 4

// benchBlocks: where a range of -plages-publiques may be. None is reachable from the Internet, so
// none can make a name Let's Encrypt could reach seem otherwise.
var benchBlocks = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("fc00::/7"),
}

// parseRanges reads -public-ranges: ranges in their masked form, each within a block of
// benchBlocks.
func parseRanges(s string) ([]netip.Prefix, error) {
	if s == "" {
		return nil, nil
	}
	var out []netip.Prefix
	for _, f := range strings.Split(s, ",") {
		p, err := netip.ParsePrefix(strings.TrimSpace(f))
		if err != nil {
			return nil, i18n.Errorf("%q is not a range", f)
		}
		if p != p.Masked() {
			return nil, i18n.Errorf("%q is written %s", f, p.Masked())
		}
		if !slices.ContainsFunc(benchBlocks, func(b netip.Prefix) bool { return b.Bits() <= p.Bits() && b.Contains(p.Addr()) }) {
			return nil, i18n.Errorf("%q is not in 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 100.64.0.0/10 or fc00::/7", f)
		}
		out = append(out, p)
	}
	if len(out) > maxRanges {
		return nil, i18n.Errorf("%d ranges, at most %d", len(out), maxRanges)
	}
	return out, nil
}

func rangeList(ps []netip.Prefix) string {
	var parts []string
	for _, p := range ps {
		parts = append(parts, p.String())
	}
	return strings.Join(parts, ",")
}

func unixPath(spec string) (string, bool) {
	p, ok := strings.CutPrefix(spec, "unix:")
	return p, ok && strings.HasPrefix(p, "/")
}
