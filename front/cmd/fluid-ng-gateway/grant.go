// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/issue"
	"github.com/fluid-ng/modules/front/internal/gateway/soapcore"
	"github.com/fluid-ng/modules/front/internal/gateway/soapcore/wire"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

const (
	day           = 24 * time.Hour
	maxWindowDays = issue.MaxWindowDays
	// cleanupTime bounds what grant does once interrupted: revoke what it created, end the session.
	cleanupTime = issue.CleanupTime
)

type stringList []string

func (l *stringList) String() string     { return strings.Join(*l, ", ") }
func (l *stringList) Set(s string) error { *l = append(*l, s); return nil }

type grantOptions struct {
	account, name, scopes, label, since, allowedFrom string
	folders, exclude                                 stringList
	windowDays, days                                 int
	activate                                         bool
}

// grantFlags gives grant its options. Their help is English, said in the language of the help
// (cli.Usage); the one of --days has its number, and is given in l.
func grantFlags(fl *flag.FlagSet, l *i18n.Lang) *grantOptions {
	o := &grantOptions{}
	fl.StringVar(&o.account, "account", "", "the mailbox's address")
	fl.StringVar(&o.name, "name", "", "the application's name, which also names its application password")
	fl.StringVar(&o.scopes, "scopes", string(tools.ScopeSearch)+","+string(tools.ScopeRead), "the scopes, separated by commas")
	fl.Var(&o.folders, "folder", "a folder of the perimeter, by its path (Inbox/Projects); repeatable")
	fl.Var(&o.exclude, "exclude", "an excluded folder, by its path; repeatable")
	fl.StringVar(&o.label, "label", "", "keep only the messages of this label, by its exact name")
	fl.StringVar(&o.since, "since", "", "give nothing from before this date, YYYY-MM-DD")
	fl.IntVar(&o.windowDays, "window-days", 0, "give nothing older than this number of days, counted at each call")
	fl.IntVar(&o.days, "days", int(grant.DefaultLifetime/day), l.Tf("the grant's lifetime, in days (%d at most)", grant.MaxLifetime/day))
	fl.StringVar(&o.allowedFrom, "allowed-from", "", "the only network the token is accepted from, for example 192.0.2.0/24")
	fl.BoolVar(&o.activate, "activate", false, "on the Go core: activate MCP for the account too, with its password")
	return o
}

// plan is a grant as the options ask for it, before the account is open. The folders and the label
// are names here: the account turns them into identifiers.
type plan struct {
	terms            grant.Terms
	folders, exclude []string
	label            string
	lifetime         time.Duration
}

// accountPending stands for the account's identifier while the terms are checked before login.
const accountPending = "pending"

func (o *grantOptions) plan(l *i18n.Lang) (*plan, error) {
	if o.account == "" || o.name == "" {
		return nil, usageError(l.T("mcp grant: --account and --name are required"))
	}
	address, err := grant.NormalizeAddress(o.account)
	if err != nil {
		return nil, usageError(l.Tf("mcp grant: --account: %v", err))
	}
	var scopes []tools.Scope
	for _, s := range strings.Split(o.scopes, ",") {
		if s = strings.TrimSpace(s); s != "" {
			scopes = append(scopes, tools.Scope(s))
		}
	}
	p := &plan{label: o.label}
	if o.since != "" {
		if p.terms.Perimeter.Since, err = time.ParseInLocation("2006-01-02", o.since, time.UTC); err != nil {
			return nil, usageError(l.Tf("mcp grant: --since %q: YYYY-MM-DD expected", o.since))
		}
	}
	if o.windowDays < 0 || o.windowDays > maxWindowDays {
		return nil, usageError(l.Tf("mcp grant: --window-days from 0 to %d", maxWindowDays))
	}
	if o.days < 1 || time.Duration(o.days)*day > grant.MaxLifetime {
		return nil, usageError(l.Tf("mcp grant: --days from 1 to %d", grant.MaxLifetime/day))
	}
	p.lifetime = time.Duration(o.days) * day
	p.terms.Account, p.terms.Address, p.terms.Name, p.terms.Scopes = accountPending, address, o.name, scopes
	p.terms.Perimeter.Window = time.Duration(o.windowDays) * day
	p.terms.Caps, p.terms.AllowedFrom = grant.DefaultCaps, o.allowedFrom
	if err := p.terms.Validate(); err != nil {
		return nil, usageError(l.Tf("mcp grant: %v", err))
	}
	for _, paths := range []struct {
		in  stringList
		out *[]string
	}{{o.folders, &p.folders}, {o.exclude, &p.exclude}} {
		for _, path := range paths.in {
			if path = strings.Trim(path, "/"); path == "" {
				return nil, usageError(l.T("mcp grant: an empty folder path"))
			}
			*paths.out = append(*paths.out, path)
		}
	}
	return p, nil
}

// request is the grant as the command asks for it, for the issuer.
func (p *plan) request() *issue.Request {
	return &issue.Request{Terms: p.terms, Folders: p.folders, Exclude: p.exclude, Label: p.label, Lifetime: p.lifetime}
}

// asRoot says whether the command runs as root. It is a variable for the tests, which may run as
// root.
var asRoot = func() bool { return os.Geteuid() == 0 }

// grantCommand gives a token. A grant opens: its intention is written to the audit log before
// anything else, and nothing is done when it cannot be; its result follows, the grant's identifier
// with it. On the Go core, root is refused before anything is asked: the core's socket closes any
// connection but the gateway user's.
func grantCommand(cfg *config, l *i18n.Lang, o *grantOptions, out, errOut io.Writer, openTerm func() (terminal, error)) error {
	p, err := o.plan(l)
	if err != nil {
		return err
	}
	switch {
	case cfg.goCore() && asRoot():
		return usageError(l.T("mcp grant: on the Go core, the core's socket serves the gateway's user alone: " +
			"run mcp grant as that user, the owner of the state directory"))
	case cfg.goCore():
	case o.activate:
		return usageError(l.T("mcp grant: --activate is for the Go core: on Zimbra, the account's user activates MCP in the webmail"))
	case cfg.SOAP == "":
		return i18n.New("configuration: soap is missing, and grant needs it")
	}
	s, err := grant.Open(cfg.State)
	if err != nil {
		return i18n.Errorf("state directory: %w", err)
	}
	tr := openTrail(cfg, l, errOut)
	defer tr.close()
	asked := p.request().Asked()
	if o.activate {
		asked += "; with the activation of MCP"
	}
	a, err := tr.begin(audit.Event{Action: audit.ActionGrant, Account: &audit.Account{Address: p.terms.Address},
		Grant: &audit.Grant{Name: p.terms.Name}, Detail: asked})
	if err != nil {
		return err
	}
	var gr *grant.Grant
	if cfg.goCore() {
		gr, err = grantOnCore(cfg, l, s, tr, a, p, o.activate, out, errOut, openTerm)
	} else {
		g := &granter{Issuer: &issue.Issuer{Store: s, Out: out, ErrOut: errOut, Lang: l, Now: time.Now, Credential: cfg.issuerCredential()}}
		gr, err = g.start(cfg, p, a, openTerm)
	}
	var r audit.Event
	var kept error
	switch {
	case gr != nil && gr.OnCore():
		r = audit.Event{Account: &audit.Account{ID: gr.Account, Address: gr.Address}, Grant: &audit.Grant{ID: gr.ID, Name: gr.Name},
			Detail: issue.Granted(gr)}
		kept = i18n.Errorf("the grant %s is kept: mcp revoke --id %s removes it", gr.ID, gr.ID)
	case gr != nil:
		r = audit.Event{Account: &audit.Account{ID: gr.Account, Address: gr.Address}, Grant: &audit.Grant{ID: gr.ID, Name: gr.Name},
			Detail: issue.Granted(gr)}
		kept = i18n.Errorf("the grant %s is kept: mcp revoke --id %s --in-account removes it", gr.ID, gr.ID)
	}
	return unlogged(err, a.end(r, err), kept)
}

// start reaches mailboxd once nothing is left that could refuse the grant before it. The account is
// read in the core first (account.go), for the door, which keeps an account by its identifier.
// Nothing is asked, and nothing reaches mailboxd, while the account cannot be read, the store would
// refuse the grant or the configuration cannot reach mailboxd; nothing reaches mailboxd while there
// is no terminal to show the token on.
func (g *granter) start(cfg *config, p *plan, a *act, openTerm func() (terminal, error)) (*grant.Grant, error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	found, err := cfg.lookup(ctx, p.terms.Address)
	if err != nil {
		return nil, i18n.Errorf("%w; nothing is asked", err)
	}
	if err := g.Free(found.name, found.id, p.terms.Name); err != nil {
		return nil, err
	}
	if g.Mail, err = cfg.mailClient(nil); err != nil {
		return nil, err
	}
	authTLS, err := cfg.tlsTo(cfg.MTAAuth)
	if err != nil {
		return nil, err
	}
	sc, err := soapcore.New(soapcore.Config{Mail: wire.New(g.Mail), AuthURL: cfg.MTAAuth, AuthTLS: authTLS})
	if err != nil {
		return nil, err
	}
	g.Core = issue.Of[*soapcore.Mailbox](sc)
	if g.term, err = openTerm(); err != nil {
		return nil, err
	}
	if t, ok := g.term.(interruptible); ok {
		// A signal during a question ends the process: the result line is written before.
		t.OnInterrupt(func() {
			if err := a.end(audit.Event{}, errInterrupted); err != nil {
				fmt.Fprintln(g.ErrOut, g.Lang.Tf("fluid-ng-gateway: audit log: the line could not be written (%v)", err))
			}
		})
	}
	g.User = zimbra.New(g.Mail)
	return g.grant(ctx, p)
}

// granter writes one grant: it logs the mailbox in on the terminal, and the issuer does the rest.
type granter struct {
	*issue.Issuer
	term terminal
}

// grant logs the mailbox in with its password and its code, turns the perimeter's names into
// identifiers, creates the application password, proves it on the authentication port, writes the
// grant, and shows the token on the terminal. Whatever fails after the application password is
// created revokes it with the session, and the session is ended in all cases.
func (g *granter) grant(ctx context.Context, p *plan) (*grant.Grant, error) {
	address := p.terms.Address
	session, second, err := g.login(ctx, address)
	if err != nil {
		return nil, err
	}
	defer g.logout(ctx, session)
	if !second && !g.UsesSecret() {
		return nil, i18n.Errorf("%s has no two-factor authentication: no token without it", address)
	}

	gr, err := g.Issue(ctx, session, p.request(), func(tok grant.Token, gr *grant.Grant) error {
		return showToken(g.term, g.Lang, tok, gr)
	})
	if err != nil {
		return nil, err
	}
	fmt.Fprintln(g.Out, g.Lang.Tf(`grant %s: %s, "%s", until %s`, gr.ID, gr.Address, gr.Name, gr.Expires.UTC().Format(dateFormat)))
	return gr, nil
}

// showToken shows a grant's token on the terminal, and nowhere else: once.
func showToken(term terminal, l *i18n.Lang, tok grant.Token, gr *grant.Grant) error {
	return term.Show("\n" + l.Tf(`Token of "%s" for %s, shown only once:`, gr.Name, gr.Address) + "\n\n" + tok.Reveal() + "\n\n" +
		l.T("This token gives the application that holds it the reading of the mailbox. The application sends "+
			"what it reads to the AI model of its choice; Fluid-NG cannot check it.") + "\n\n")
}

// login opens a session of the mailbox with its password typed on the terminal, then its code
// when the account asks for one; second says whether it did. The device is never trusted.
func (g *granter) login(ctx context.Context, address string) (session string, second bool, err error) {
	password, err := g.term.Secret(g.Lang.Tf("Password of %s:", address) + " ")
	if err != nil {
		return "", false, err
	}
	early, err := g.User.Login(ctx, address, string(password), mail.Device{})
	clear(password)
	var factor *mail.SecondFactor
	switch {
	case err == nil:
		return early, false, nil
	case errors.As(err, &factor):
	case errors.Is(err, mail.ErrCredentials):
		return "", false, i18n.Errorf("password refused for %s", address)
	default:
		return "", false, i18n.Errorf("login of %s: %w", address, err)
	}
	code, err := g.term.Secret(g.Lang.T("Two-factor authentication code:") + " ")
	if err != nil {
		return "", false, err
	}
	session, _, err = g.User.LoginCode(ctx, address, factor.Token, string(code), false)
	clear(code)
	switch {
	case errors.Is(err, mail.ErrCredentials):
		return "", false, i18n.New("code refused")
	case err != nil:
		return "", false, i18n.Errorf("code: %w", err)
	}
	return session, true, nil
}

func (g *granter) logout(ctx context.Context, session string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTime)
	defer cancel()
	if err := g.User.Logout(ctx, session); err != nil {
		fmt.Fprintln(g.ErrOut, g.Lang.Tf("the mailbox's session could not be closed: %v", i18n.In(g.Lang, err)))
	}
}

// mailClient is the front's SOAP client toward mailboxd, without the environment's proxy: a
// mailbox's password goes through it. Its reads of messages, the header blocks of the sort headers,
// go through the same transport, and neither follows a redirection. wrap, when not nil, goes around
// that transport: serve's forwarding.
func (c *config) mailClient(wrap func(http.RoundTripper) http.RoundTripper) (*zimbra.Client, error) {
	tc, err := c.tlsTo(c.SOAP)
	if err != nil {
		return nil, err
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	t.TLSClientConfig = tc
	rt := zimbra.WithHost(t, tc.ServerName)
	if wrap != nil {
		rt = wrap(rt)
	}
	return zimbra.NewClientVia(c.SOAP, rt, func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }), nil
}

// systemRoots is the pool tlsTo adds ca_file to; a variable so a test can give its own.
var systemRoots = func() *x509.CertPool {
	if pool, err := x509.SystemCertPool(); err == nil && pool != nil {
		return pool
	}
	return x509.NewCertPool()
}

// tlsTo trusts the system's authorities and, when the configuration names one, Zimbra's with them: the
// certificate may pass from the one Zimbra signed to a public one while the service runs. It gives the
// name the certificate must carry toward a loopback address.
func (c *config) tlsTo(base string) (*tls.Config, error) {
	u, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	out := &tls.Config{MinVersion: tls.VersionTLS12}
	if c.CAFile != "" {
		pem, err := os.ReadFile(c.CAFile)
		if err != nil {
			return nil, i18n.Errorf("configuration: ca_file: %w", err)
		}
		pool := systemRoots()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, i18n.Errorf("configuration: ca_file: no certificate in %s", c.CAFile)
		}
		out.RootCAs = pool
	}
	if ip := net.ParseIP(u.Hostname()); c.ServerName != "" && (u.Hostname() == "localhost" || ip != nil && ip.IsLoopback()) {
		out.ServerName = c.ServerName
	}
	return out, nil
}
