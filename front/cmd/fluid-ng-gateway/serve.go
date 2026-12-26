// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/adminapi"
	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	gatedoor "github.com/fluid-ng/modules/front/internal/gateway/door" // door is the admin command's
	"github.com/fluid-ng/modules/front/internal/gateway/frontapi"
	"github.com/fluid-ng/modules/front/internal/gateway/gocore"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/issue"
	"github.com/fluid-ng/modules/front/internal/gateway/mcp"
	"github.com/fluid-ng/modules/front/internal/gateway/modules"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/order"
	"github.com/fluid-ng/modules/front/internal/gateway/slots"
	"github.com/fluid-ng/modules/front/internal/gateway/soapcore"
	"github.com/fluid-ng/modules/front/internal/gateway/soapcore/wire"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
	adminwire "github.com/fluid-ng/modules/front/internal/gateway/wire"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/sdsocket"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

// version is the gateway's, as the MCP server names itself; the package sets it at build time.
var version = "dev"

// The HTTP server's own bounds. A call has its own deadline in the door (one minute); writeTime
// leaves it room. Variables for the tests only.
var (
	readHeaderTime = 10 * time.Second
	readTime       = 30 * time.Second // the whole request, its body included: 1 MiB at most
	writeTime      = 2 * time.Minute  // from the end of the headers to the end of the answer
	idleTime       = 2 * time.Minute
	maxHeader      = 32 << 10
	stopTime       = 20 * time.Second
	journalSocket  = audit.JournalSocket
)

// frontSocket, adminSocket and modulesSocket are the names of the webmail's socket, of the console's and of the
// modules' among those systemd passes (FileDescriptorName).
const (
	frontSocket   = "front"
	adminSocket   = "admin"
	modulesSocket = "modules"
)

// Who is at the other end of a connection on the webmail's socket, and the uid it must have. Nil:
// the kernel's answer (SO_PEERCRED) and fluid-ng-front's uid. Variables for the tests only.
var (
	frontPeerOf   func(net.Conn) (frontapi.Peer, error)
	frontUID      func() (uint32, error)
	modulesPeerOf func(net.Conn) (frontapi.Peer, error)
)

// serveCommand serves MCP on the socket systemd holds for the gateway, and the webmail on the one
// named front when systemd holds it too, until SIGTERM or SIGINT.
func serveCommand(cfg *config, errOut io.Writer) error {
	l, named, err := sdsocket.ListenSockets("systemd", frontSocket, adminSocket, modulesSocket)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serveSockets(ctx, cfg, sockets{l, named[frontSocket], named[adminSocket], named[modulesSocket]},
		slog.New(slog.NewTextHandler(errOut, nil)))
}

// sockets are those serve serves: MCP's, always, and the webmail's, the console's and the modules'
// when systemd passes them (nil otherwise).
type sockets struct {
	mcp, front, admin, modules net.Listener
}

// serve serves MCP on l, and the webmail on fl when it is not nil, until ctx is done, then lets the
// requests under way finish and ends every token the door holds in the core. l must be a local socket:
// the client's address is read from X-Forwarded-For, which only the proxy in front may write, and
// the socket's rights reserve it to that proxy. fl must be one too: only the webmail's system user
// is let in, and the kernel tells who the peer is on a local socket alone.
func serve(ctx context.Context, cfg *config, l, fl net.Listener, log *slog.Logger) error {
	return serveAll(ctx, cfg, l, fl, nil, log)
}

// serveAll is serve with the console's socket al, when systemd passes it: only a global administrator's token is let in there
// (internal/gateway/adminapi), and the socket's own group, fluid-ng-admin, reserves it to the console.
func serveAll(ctx context.Context, cfg *config, l, fl, al net.Listener, log *slog.Logger) error {
	return serveSockets(ctx, cfg, sockets{l, fl, al, nil}, log)
}

// serveSockets is serveAll with the modules' socket ml, on the Go core alone: only the user of an
// active module is let in there, and each call bears a ticket of that module (internal/gateway/modules).
func serveSockets(ctx context.Context, cfg *config, socks sockets, log *slog.Logger) error {
	l, fl, al, ml := socks.mcp, socks.front, socks.admin, socks.modules
	if ml != nil {
		defer ml.Close()
	}
	defer l.Close()
	if al != nil {
		defer al.Close()
	}
	if fl != nil {
		defer fl.Close()
	}
	if l.Addr().Network() != "unix" {
		return i18n.Errorf("serve: the socket must be local (unix), not %s: the client's address is believed there from the proxy alone", l.Addr().Network())
	}
	if fl != nil && fl.Addr().Network() != "unix" {
		return i18n.Errorf("serve: the webmail's socket must be local (unix), not %s: the kernel does not say there who speaks", fl.Addr().Network())
	}
	if al != nil && al.Addr().Network() != "unix" {
		return i18n.Errorf("serve: the administration socket must be local (unix), not %s: its group is what reserves it", al.Addr().Network())
	}
	if ml != nil && ml.Addr().Network() != "unix" {
		return i18n.Errorf("serve: the modules' socket must be local (unix), not %s: the kernel does not say there who speaks", ml.Addr().Network())
	}
	if ml != nil && !cfg.goCore() {
		return i18n.Errorf("serve: the modules are served on the Go core alone: systemd passes the socket named %s, remove it", modulesSocket)
	}
	if cfg.goCore() {
		// The console of Zimbra's deployment speaks there for Zimbra's accounts: the Go core's comes
		// with its own ways. The webmail's socket serves there the modules' routes alone, which need
		// the modules' keys, as their socket does.
		if al != nil {
			return i18n.Errorf("serve: the Go core has no administration socket here: systemd passes the one named %s, remove it", adminSocket)
		}
		if (ml != nil || fl != nil) && cfg.ModulesKeys == "" {
			return i18n.New("configuration: modules_keys is missing: on the Go core, the modules' socket and the webmail's need it")
		}
	} else {
		if cfg.SOAP == "" {
			return i18n.New("configuration: soap is missing, and serve needs it")
		}
		// A file from before has no order_keys: the service starts all the same, and the console's socket answers 503, no key, until the
		// package gives it one. A path that is not absolute is a mistake, and stops it.
		if al != nil && cfg.OrderKeys == "" {
			log.Warn("configuration: order_keys is missing: the administration socket refuses every order until it is set")
		}
		if al != nil && cfg.OrderKeys != "" && (!filepath.IsAbs(cfg.OrderKeys) || filepath.Clean(cfg.OrderKeys) != cfg.OrderKeys) {
			return i18n.Errorf("configuration: order_keys must be an absolute path, and the administration socket needs it (%q)", cfg.OrderKeys)
		}
		if al != nil && cfg.AdminSOAP != "" {
			log.Info("configuration: admin_soap is no longer read: the console proves the administrator, the service has no access to the administration port")
		}
	}
	store, err := grant.Open(cfg.State)
	if err != nil {
		return i18n.Errorf("state directory: %w", err)
	}
	key, err := store.OpaqueKey(opaque.KeySize)
	if err != nil {
		return i18n.Errorf("key of the opaque identifiers (%s/opaque.key): %w", cfg.State, err)
	}
	ids, err := opaque.New(key)
	clear(key)
	if err != nil {
		return err
	}
	// The core the door opens the mailboxes on: the Go core through its socket, or mailboxd. The
	// webmail's socket and the console's are Zimbra's alone (above): mailc and sc serve them.
	var (
		dc    gatedoor.Core
		gc    *gocore.Core
		mailc *zimbra.Client
		sc    *soapcore.Core
	)
	if cfg.goCore() {
		if gc, err = gocore.New(gocore.Config{Socket: cfg.CoreSocket, Log: log}); err != nil {
			return err
		}
		dc = gatedoor.Of[*gocore.Mailbox](gc)
	} else {
		if mailc, err = cfg.mailClient(func(t http.RoundTripper) http.RoundTripper { return forwarding{t} }); err != nil {
			return err
		}
		authTLS, err := cfg.tlsTo(cfg.MTAAuth)
		if err != nil {
			return err
		}
		if sc, err = soapcore.New(soapcore.Config{Mail: wire.New(mailc), AuthURL: cfg.MTAAuth, AuthTLS: authTLS, Log: log}); err != nil {
			return err
		}
		dc = gatedoor.Of[*soapcore.Mailbox](sc)
	}
	// The audit log: no call is served without it. Under systemd, each line is copied to journald.
	trail, err := audit.Open(cfg.Audit, "fluid-ng-gateway", log)
	if err != nil {
		return i18n.Errorf("audit log: %w", err)
	}
	if j, err := audit.OpenJournal(journalSocket); err != nil {
		log.Warn("mcp: no copy of the audit log to journald", "error", err.Error())
	} else if j != nil {
		defer j.Close()
		trail.CopyTo(j)
	}
	// The caps are counted in memory (door): this start counts every grant's bytes of the day from
	// zero, whatever was given before it. The audit log says so.
	if err := trail.Record(audit.Event{Action: audit.ActionStart, Detail: "version " + version +
		"; the day's bytes of each grant start again from zero"}); err != nil {
		return i18n.Errorf("audit log: %w", err)
	}
	// The places towards the core: the door and the modules' socket take theirs from the same ones.
	shared := slots.New(slots.InAll, slots.PerAccount)
	d, err := gatedoor.New(gatedoor.Config{Store: store, Core: dc, OnCore: cfg.goCore(), IDs: ids,
		Extract: tools.ModelText, Audit: trail, Log: log, Slots: shared})
	if err != nil {
		return err
	}
	h, err := mcp.New(mcp.Config{Auth: d, ClientAddr: gatedoor.ClientAddr, Version: version})
	if err != nil {
		return err
	}
	servers := []served{{"mcp", l, httpServer(h, log)}}
	var registry *modules.Registry
	if ml != nil || fl != nil && cfg.goCore() {
		parts, err := newModulesParts(cfg, store, trail, log)
		if err != nil {
			return err
		}
		registry = parts.registry
		if ml != nil {
			s, err := parts.server(ml, modules.CatalogConfig{Core: modules.CoreOf[*gocore.Mailbox](gc), IDs: ids,
				Extract: tools.ModelText, Slots: shared, Audit: trail, Log: log, Version: version})
			if err != nil {
				return err
			}
			servers = append(servers, s)
		}
		if fl != nil {
			// The webmail's socket on the Go core: the same guard as Zimbra's, and the modules' routes:
			// the sessions of the gateway, the tickets, the modules offered, the consents and the
			// proposals.
			guarded := frontapi.Guard(fl, frontapi.Config{Alert: parts.alert, Log: log, PeerOf: frontPeerOf,
				FrontUID: frontUID})
			fh, err := modules.NewFront(modules.FrontConfig{Tickets: parts.tickets, Judge: parts.judge, Core: gc,
				IDs: ids, Audit: trail, Alert: parts.alert, Log: log, Proposals: parts.proposals})
			if err != nil {
				return err
			}
			servers = append(servers, served{"front", guarded, httpServer(fh, log)})
		}
	}
	if fl != nil && !cfg.goCore() {
		// The webmail's socket: any peer but the webmail's user is refused before a byte of its
		// request is read, with an alert. The webmail lists, revokes, creates and renews there its
		// user's grants; it creates them as mcp grant does, through the same issuer. It opens there
		// the links of the tools, with the key that sealed them.
		guarded := frontapi.Guard(fl, frontapi.Config{Alert: alertTo(trail, log), Log: log, PeerOf: frontPeerOf,
			FrontUID: frontUID})
		user := zimbra.New(mailc)
		is := &issue.Issuer{Store: store, Mail: mailc, User: user, Core: issue.Of[*soapcore.Mailbox](sc),
			Out: said{log, slog.LevelInfo}, ErrOut: said{log, slog.LevelWarn}, Now: time.Now,
			Credential: cfg.issuerCredential()}
		fh := frontapi.Handler(frontapi.API{Mail: mailc, Store: store, Forget: d.Forget, Issuer: is, Login: user, IDs: ids,
			Audit: trail, Log: log})
		servers = append(servers, served{"front", guarded, httpServer(fh, log)})
	}
	if al != nil {
		keys := order.NewKeyDir(cfg.OrderKeys)
		if cfg.OrderKeysOwner != "" {
			u, err := user.Lookup(cfg.OrderKeysOwner)
			if err != nil {
				return i18n.Errorf("configuration: order_keys_owner %q: %w", cfg.OrderKeysOwner, err)
			}
			uid, err := strconv.Atoi(u.Uid)
			if err != nil {
				return i18n.Errorf("configuration: order_keys_owner %q: %w", cfg.OrderKeysOwner, err)
			}
			keys.OwnedBy(uid)
		}
		ah := adminapi.Handler(adminapi.Config{Store: store, Orders: order.NewVerifier(adminwire.OrderAudience, keys.Key), Ready: keys.Ready,
			Audit: trail, Log: log, Alert: alertTo(trail, log), Secret: cfg.issuerCredential() == grant.CredentialSecret})
		servers = append(servers, served{"admin", al, httpServer(ah, log)})
	}
	sweeping, stopSweep := context.WithCancel(context.Background())
	swept := make(chan struct{})
	go func() {
		var vouching sync.WaitGroup
		if registry != nil {
			vouching.Go(func() { registry.Run(sweeping) })
		}
		d.Run(sweeping)
		vouching.Wait()
		close(swept)
	}()
	ended := make(chan error, len(servers))
	for _, s := range servers {
		go func() { ended <- s.srv.Serve(s.l) }()
	}
	coreName := coreZimbra
	if cfg.goCore() {
		coreName = coreGo
	}
	log.Info("mcp: serving", "version", version, "core", coreName)
	log.Info("mcp: daily byte counts start from zero at this start")
	if al == nil {
		log.Info("admin: no socket for the console: it cannot manage the door")
	}
	if fl == nil {
		log.Info("front: no socket for the webmail: its users cannot manage their grants")
	}
	if ml == nil {
		log.Info("modules: no socket for the modules: none is served")
	}

	var failed error
	select {
	case <-ctx.Done():
	case failed = <-ended:
	}
	stopping, cancel := context.WithTimeout(context.Background(), stopTime)
	defer cancel()
	for _, s := range servers {
		if err := s.srv.Shutdown(stopping); err != nil {
			log.Warn(s.name+": requests still running at the stop", "error", err.Error())
		}
	}
	stopSweep()
	<-swept
	d.Close()
	if failed != nil && !errors.Is(failed, http.ErrServerClosed) {
		return i18n.Errorf("serve: %w", failed)
	}
	log.Info("mcp: stopped")
	return nil
}

// modulesParts are what the modules' socket and the webmail's share on the Go core: the state under
// the gateway's, the active modules vouched once now, then every hour and at each change of an
// activation, the judge, and the sessions, tickets and proposals in memory. A vouching that fails leaves no
// module active, and serve goes on.
type modulesParts struct {
	registry  *modules.Registry
	judge     *modules.Judge
	tickets   *modules.Tickets
	proposals *modules.Proposals
	alert     func(code, detail string)
}

func newModulesParts(cfg *config, store *grant.Store, trail *audit.Log, log *slog.Logger) (*modulesParts, error) {
	files, err := store.Files(modules.StateDirs...)
	if err != nil {
		return nil, i18n.Errorf("state directory: %w", err)
	}
	state := modules.NewState(files)
	alert := alertTo(trail, log)
	reg, err := modules.NewRegistry(modules.RegistryConfig{State: state, Keys: cfg.ModulesKeys, Taken: takenUIDs,
		Alert: alert, Log: log})
	if err != nil {
		return nil, err
	}
	if err := reg.Load(); err != nil {
		log.Error("modules: no module is active", "error", err.Error())
	}
	return &modulesParts{registry: reg, judge: &modules.Judge{Registry: reg, State: state, Log: log},
		tickets: modules.NewTickets(nil), proposals: modules.NewProposals(nil), alert: alert}, nil
}

// server is the server of the modules' socket, behind the guard that lets in the user of an active
// module alone, with the catalogue's routes: cc without its tickets nor its alerts, which are the
// parts', nor the proposals, which the webmail's routes share.
func (p *modulesParts) server(ml net.Listener, cc modules.CatalogConfig) (served, error) {
	log := cc.Log
	api, err := modules.NewAPI(modules.APIConfig{Tickets: p.tickets, Judge: p.judge, Alert: p.alert, Log: log,
		Audit: cc.Audit})
	if err != nil {
		return served{}, err
	}
	cc.Tickets, cc.Alert, cc.Proposals = p.tickets, p.alert, p.proposals
	catalog, err := modules.NewCatalog(cc)
	if err != nil {
		return served{}, err
	}
	catalog.Routes(api)
	srv := httpServer(api, log)
	srv.ConnContext = modules.ConnContext
	guarded := modules.Guard(ml, modules.GuardConfig{Registry: p.registry, Alert: p.alert, Log: log,
		PeerOf: modulesPeerOf})
	return served{"modules", guarded, srv}, nil
}

// gatewayUser is the system user the gateway's service runs as, the one its package makes.
const gatewayUser = "fluid-ng-gateway"

// takenUIDs are the uids no module may have: the gateway's and the webmail's, each when its user
// exists, and the process's own.
func takenUIDs() (map[int]string, error) { return takenOf(user.Lookup, os.Getuid()) }

// takenOf finds the gateway's user by its name, as the webmail's: the modules command runs as
// root, where the process's own uid names root alone, and an activation must refuse the
// gateway's uid at once, not at the gateway's next Load.
func takenOf(lookup func(name string) (*user.User, error), self int) (map[int]string, error) {
	taken := map[int]string{self: "this process"}
	users := []struct{ name, whose string }{{gatewayUser, "the gateway"}, {frontapi.FrontUser, "the webmail"}}
	for _, u := range users {
		found, err := lookup(u.name)
		if _, unknown := errors.AsType[user.UnknownUserError](err); unknown {
			continue
		}
		if err != nil {
			return nil, err
		}
		uid, err := strconv.Atoi(found.Uid)
		if err != nil {
			return nil, err
		}
		taken[uid] = u.whose
	}
	return taken, nil
}

// served is one socket and the server on it, named in the process log.
type served struct {
	name string
	l    net.Listener
	srv  *http.Server
}

// httpServer is h with the server's own bounds.
func httpServer(h http.Handler, log *slog.Logger) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: readHeaderTime, ReadTimeout: readTime, WriteTimeout: writeTime,
		IdleTimeout: idleTime, MaxHeaderBytes: maxHeader, ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn)}
}

// alertTo writes an alert to the audit log. One that cannot be written is said in the process log.
func alertTo(trail *audit.Log, log *slog.Logger) func(code, detail string) {
	return func(code, detail string) {
		if err := trail.Record(audit.Event{Action: audit.ActionAlert, Code: code, Detail: detail}); err != nil {
			log.Error("front: alert not written to the audit log", "alert", code, "error", err.Error())
		}
	}
}

// said is what the issuer says, toward the process log: a line a write. Its words are the
// command's, and quote no session, no token and no code.
type said struct {
	log   *slog.Logger
	level slog.Level
}

func (s said) Write(p []byte) (int, error) {
	s.log.Log(context.Background(), s.level, "front: issuer", "said", strings.TrimSpace(string(p)))
	return len(p), nil
}

// forwarding passes the MCP client's address on to mailboxd's ordinary port, as the webmail's client
// does for the browser's (zimbra.originTransport): mailboxd's audit log then tells whose request it
// is. Login on the authentication port sends it already (soapcore).
type forwarding struct{ next http.RoundTripper }

func (f forwarding) RoundTrip(req *http.Request) (*http.Response, error) {
	if ip := mail.ClientIP(req.Context()); ip != "" {
		req = req.Clone(req.Context())
		req.Header.Set("X-Forwarded-For", ip)
	}
	return f.next.RoundTrip(req)
}
