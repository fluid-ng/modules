// SPDX-License-Identifier: AGPL-3.0-or-later

// Command admin: the Fluid-NG administration console.
//
//	admin -demo                                  fictitious directory, to work on the console without Zimbra
//	admin -zimbra https://127.0.0.1:7071 -zimbra-name mail.example.org -zimbra-ca /path/ca.pem -audit /var/log/fluid-ng/admin/audit.jsonl
//	admin audit verify file…                     checks the chain of the audit log, oldest file first
//	admin -health unix:/run/fluid-ng-admin/admin.sock   health check of a running console
//
// The console is served under -prefix (/ngadmin by default) behind Zimbra's proxy, on the
// administration port, over HTTPS. It speaks to mailboxd's administration API, which only answers
// on the administration port (7071 by default). In the package (paquets/fluid-ng-admin), it listens on
// the socket systemd holds (-listen systemd), trusts whoever reaches it there (-proxy unix), and
// copies each audit line to journald.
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
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/admin/demo"
	"github.com/fluid-ng/modules/front/internal/cli"
	"github.com/fluid-ng/modules/front/internal/console"
	"github.com/fluid-ng/modules/front/internal/easadmin"
	"github.com/fluid-ng/modules/front/internal/gateway/order"
	gwwire "github.com/fluid-ng/modules/front/internal/gateway/wire"
	"github.com/fluid-ng/modules/front/internal/gwadmin"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "audit" {
		os.Exit(auditCommand(i18n.Process(), os.Args[2:]))
	}
	listening := flag.String("listen", "127.0.0.1:7094", `address to listen on, or "systemd" for the socket systemd passes`)
	healthOf := flag.String("health", "", "asks the console listening at this address (host:port, or unix:/path) whether it answers, then exits")
	prefix := flag.String("prefix", "/ngadmin", "path the console is served under")
	modeDemo := flag.Bool("demo", false, "fictitious directory in memory, without a Zimbra server")
	serverZimbra := flag.String("zimbra", "", "Zimbra's administration API (https://127.0.0.1:7071)")
	serverName := flag.String("zimbra-name", "", "name carried by the administration port's certificate, when -zimbra designates 127.0.0.1")
	caFile := flag.String("zimbra-ca", "", "authority to add to the system's for this certificate (Zimbra's ca.pem, usually); empty: the system's alone")
	requireSecond := flag.Bool("require-second-factor", false, "refuses an administrator who has no second factor: off, such an administrator signs in and confirms with its password (the requirement an account carries at Zimbra stays until it is taken away from it)")
	auditPath := flag.String("audit", "", "audit log (required with -zimbra)")
	gwKeys := flag.String("gateway-keys", "", "directory the console writes its public key to, for the gateway to prove its orders with (with -gateway-admin): a directory of the console's account, that the gateway reads and cannot write")
	gwSocket := flag.String("gateway-admin", "", "administration socket of fluid-ng-gateway for the console (unix:/run/fluid-ng-gateway/admin.sock), for the MCP door; empty: without the MCP page")
	easSocket := flag.String("eas", "", "socket of fluid-ng-eas for the console (unix:/run/fluid-ng-eas/admin.sock), for the ActiveSync devices; empty: without them")
	acmeSocket := flag.String("acme", acmeDefault, "socket of the Let's Encrypt agent, fluid-ng-admin-acme, for the console; empty: without it")
	exporterAddr := flag.String("exporter", "127.0.0.1:10062", "local address of fluid-ng-exporter for the modules' state; empty: not probed")
	spellAddr := flag.String("spell", "127.0.0.1:7780", "local address of fluid-ng-spell for the modules' state; empty: not probed")
	webmailSocket := flag.String("webmail", webmailDefault, "health socket of the webmail (fluid-ng-front-health.socket) for the modules' state; empty: not probed")
	languageDrafts := flag.Bool("language-drafts", false, "offers the global administrators, for their own session, the languages no native speaker has reviewed yet; off in service")
	proxies := flag.String("proxy", "", `trusted proxies, separated by commas (127.0.0.1, 10.0.0.0/8, or "unix" for whoever reaches the socket); required behind Zimbra's nginx`)
	// Former option names, French, read as aliases of the English ones: an exemption written and dated,
	// as the plan asks. They go once the units and scripts (the packages of lot 4) name the new options and a GA has gone
	// by with both; Usage hides them from the help.
	cli.Alias(flag.CommandLine, "listen", "ecoute")
	cli.Alias(flag.CommandLine, "health", "sante")
	cli.Alias(flag.CommandLine, "prefix", "prefixe")
	cli.Alias(flag.CommandLine, "zimbra-name", "zimbra-nom")
	cli.Alias(flag.CommandLine, "exporter", "exporteur")
	cli.Alias(flag.CommandLine, "spell", "correcteur")
	l := i18n.Process() // FLUID_NG_LANG, English by default
	flag.Usage = cli.Usage(flag.CommandLine, l, l.Tf("Usage of %s:", flag.CommandLine.Name()))
	flag.Parse()

	if *healthOf != "" {
		if err := health(*healthOf, 2*time.Second); err != nil {
			fmt.Fprintln(os.Stderr, "fluid-ng-admin: -health:", i18n.In(l, err))
			os.Exit(1)
		}
		return
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	var dir admin.Directory
	switch {
	case *modeDemo && *serverZimbra != "":
		log.Error("-demo and -zimbra exclude each other")
		os.Exit(2)
	case *modeDemo:
		dir = demo.New(time.Now())
	case *serverZimbra != "":
		if err := verifyZimbra(*serverZimbra); err != nil {
			log.Error("-zimbra", "err", err)
			os.Exit(2)
		}
		if *auditPath == "" {
			log.Error("-audit is required with -zimbra: the console does not act without a trace")
			os.Exit(2)
		}
		c, err := zimbra.NewAdminClient(*serverZimbra, *serverName, *caFile)
		if err != nil {
			log.Error("-zimbra-ca", "err", err)
			os.Exit(2)
		}
		dir = zimbra.NewAdminStore(c)
	default:
		log.Error("no source: -zimbra https://127.0.0.1:7071, or -demo")
		os.Exit(2)
	}

	if err := checkSecondFactor(*requireSecond, *modeDemo, console.DpkgStatusPath); err != nil {
		log.Error("-require-second-factor", "err", err)
		os.Exit(2)
	}

	audit, err := console.OpenAudit(*auditPath, log)
	if err != nil {
		log.Error("-audit", "err", err)
		os.Exit(1)
	}
	defer audit.Close()
	// journald may not be up yet at start: the journal connects on its first send, so the copy is
	// set up all the same and reaches journald once it reads (OpenJournal, console).
	journal, err := console.OpenJournal(console.JournalSocket)
	if err != nil {
		log.Error("audit journal: journald unreachable", "err", err)
	} else if journal != nil {
		defer journal.Close()
		audit.CopyTo(journal)
	}
	// logrotate renames the file, then sends SIGHUP: the console reopens it under its name.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go func() {
		for range hup {
			if err := audit.Reopen(); err != nil {
				log.Error("audit journal: cannot reopen", "err", err)
			}
		}
	}()

	srv, err := console.New(dir, *prefix, audit, log, *modeDemo)
	if err != nil {
		log.Error("gabarits", "err", err)
		os.Exit(1)
	}
	if *languageDrafts {
		srv.OfferDrafts()
	}
	srv.RequireSecondFactor(*requireSecond)
	if *modeDemo {
		srv.HostedOn(demo.Host)
	} else {
		srv.HostedOn(hostedOn(*serverZimbra, *serverName))
	}
	switch {
	case *modeDemo:
		srv.UseEAS(easadmin.NewDemo(time.Now(), easadmin.DirectoryCheck(dir), "exemple.test"))
	case *easSocket != "":
		path, ok := unixSocket(*easSocket)
		if !ok {
			log.Error("-eas: a unix:/path socket expected", "eas", *easSocket)
			os.Exit(2)
		}
		srv.UseEAS(easadmin.New(path))
	}
	switch {
	case *modeDemo:
		srv.UseGateway(gwadmin.NewDemo(time.Now, func(address string) string {
			a, err := dir.Account(context.Background(), address)
			if err != nil {
				return address
			}
			return a.ID
		}))
	case *gwSocket != "":
		path, ok := unixSocket(*gwSocket)
		if !ok {
			log.Error("-gateway-admin: a unix:/path socket expected", "gateway-admin", *gwSocket)
			os.Exit(2)
		}
		// The console signs the orders it gives the gateway with a pair it makes at each start: the private key stays in this
		// process, the public one is written for the gateway before the console takes a request.
		signer, err := order.NewSigner(gwwire.OrderAudience)
		if err == nil {
			if *gwKeys == "" || !filepath.IsAbs(*gwKeys) {
				err = errors.New("-gateway-keys: an absolute directory expected")
			} else {
				err = order.WriteKey(*gwKeys, signer.Public())
			}
		}
		if err != nil {
			log.Error("the MCP page is off: the key of the console's orders could not be made or written", "error", err.Error())
			break
		}
		store, ok := dir.(*zimbra.AdminStore)
		if !ok {
			log.Error("-gateway-admin: the MCP page needs Zimbra's administration port (-zimbra)")
			break
		}
		gw := gwadmin.New(path, signer)
		gw.UseScope(gwScope{store})
		srv.UseGateway(gw)
	}
	switch {
	case *modeDemo:
		srv.UseACME(demoACME(dir))
	case *acmeSocket != "":
		path, ok := unixSocket(*acmeSocket)
		if !ok {
			log.Error("-acme: a unix:/path socket expected", "acme", *acmeSocket)
			os.Exit(2)
		}
		srv.UseACME(acmeadmin.New(path))
	}
	srv.UseModules(*exporterAddr, *spellAddr)
	if *webmailSocket != "" {
		path, ok := unixSocket(*webmailSocket)
		if !ok {
			log.Error("-webmail: a unix:/path socket expected", "webmail", *webmailSocket)
			os.Exit(2)
		}
		srv.UseWebmail(path)
	}
	if err := srv.TrustProxies(*proxies); err != nil {
		log.Error("-proxy", "err", err)
		os.Exit(2)
	}
	listener, err := listenOn(*listening)
	if err != nil {
		log.Error("-listen", "err", err)
		os.Exit(1)
	}
	// Who started the console, against what: the first line of each run.
	if err := audit.Record(console.Event{ID: console.NewEventID(), Action: "console.start", Detail: startDetail(*modeDemo, *serverZimbra)}); err != nil {
		log.Error("audit journal: cannot write, the console does not start", "err", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	swept := make(chan struct{})
	go func() { srv.Sweep(ctx, stopGrace); close(swept) }()
	log.Info("console ready", "listen", listener.Addr().String(), "prefix", *prefix+"/", "demo", *modeDemo, "zimbra", *serverZimbra)
	err = serve(ctx, listener, srv.Handler(), stopGrace)
	stop()
	<-swept // the sessions' tokens revoked at Zimbra
	_ = audit.Record(console.Event{ID: console.NewEventID(), Action: "console.stop"})
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("server", "err", err)
		os.Exit(1)
	}
}

// stopGrace is what an action under way gets to finish when the service stops.
const stopGrace = 10 * time.Second

func startDetail(demo bool, zimbraURL string) string {
	if demo {
		return "demo"
	}
	return "zimbra " + zimbraURL
}

// auditCommand: « audit verify file… ».
func auditCommand(l *i18n.Lang, args []string) int {
	// "verifier" is the former name of "verify": scripts written for it go on working.
	if len(args) < 2 || args[0] != "verify" && args[0] != "verifier" {
		fmt.Fprintln(os.Stderr, l.T("usage: admin audit verify file… (oldest first)"))
		return 2
	}
	n, notes, err := console.VerifyAuditNotes(args[1:])
	for _, note := range notes {
		fmt.Println(note)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, l.Tf("chain broken after %d lines: %v", n, err))
		return 1
	}
	fmt.Println(l.Tf("%d lines, chain intact", n))
	return 0
}

// verifyZimbra rejects an address that would send passwords and tokens in clear over the network:
// HTTPS required, except to the machine itself.
// hostedOn names the Zimbra server the console talks to, for its guards: -zimbra-name, which the
// package sets to zimbra_server_hostname, else the host of -zimbra when it is a name. An address
// (127.0.0.1) names no server: "" then, and the console protects its services everywhere.
func hostedOn(address, name string) string {
	if name != "" {
		return name
	}
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	h := u.Hostname()
	if h == "localhost" || net.ParseIP(h) != nil {
		return ""
	}
	return h
}

func verifyZimbra(address string) error {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return fmt.Errorf("unreadable address: %q", address)
	}
	if u.Path != "" && u.Path != "/" {
		return fmt.Errorf("the address stops at the server, without a path (%q)", u.Path)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if h := u.Hostname(); h == "localhost" || net.ParseIP(h).IsLoopback() {
			return nil
		}
		return errors.New("http only to the machine itself; elsewhere, https")
	}
	return fmt.Errorf("scheme %q: https expected", u.Scheme)
}

// acmeDefault is where the agent's socket unit puts console.sock.
const acmeDefault = "unix:/run/fluid-ng-admin-acme/console.sock"

// webmailDefault is where fluid-ng-front-health.socket puts the webmail's health socket (sante.sock, as it was, is tried when it is not there).
const webmailDefault = "unix:/run/fluid-ng-front/health.sock"

// unixSocket reads a flag of the form unix:/absolute/path.
func unixSocket(v string) (string, bool) {
	path, ok := strings.CutPrefix(v, "unix:")
	return path, ok && strings.HasPrefix(path, "/")
}

// demoACME is the demo's agent: it judges getCertificateInfo on the demo's server by the demo
// directory, as the agent asks Zimbra.
func demoACME(dir admin.Directory) *acmeadmin.Demo {
	check := easadmin.DirectoryCheck(dir)
	return acmeadmin.NewDemo(time.Now(), func(ctx context.Context, token, right string) (bool, error) {
		return check(ctx, token, "server", demo.Host, right)
	}, demo.Host)
}

// checkSecondFactor refuses, at the start, a requirement of the second factor that this server cannot meet: the extension
// that gives it (fluid-ng-2fa, once fluid-ng-2fa) is a recommendation of the package, not a dependency, so a console
// installed without it starts with the requirement off, and says plainly why it will not start with it on. The demo
// has no server to ask.
func checkSecondFactor(require, demoMode bool, statusPath string) error {
	if !require || demoMode {
		return nil
	}
	name, _, err := console.SecondFactorInstalled(statusPath)
	if err != nil {
		return fmt.Errorf("the packages of this server cannot be read (%s) to see whether %s is installed: %w", statusPath, console.SecondFactorPackages[0], err)
	}
	if name == "" {
		return fmt.Errorf("the second factor is required, and the package that gives it (%s, once %s) is not installed on this server: install it, or start the console without -require-second-factor", console.SecondFactorPackages[0], console.SecondFactorPackages[1])
	}
	return nil
}
