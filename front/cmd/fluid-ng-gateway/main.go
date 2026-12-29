// SPDX-License-Identifier: AGPL-3.0-or-later

// Command fluid-ng-gateway is the MCP gateway of Fluid-NG: its server, and its administration commands.
//
//	fluid-ng-gateway serve
//	fluid-ng-gateway mcp grant  --account <address> --name <name> [options]
//	fluid-ng-gateway mcp list
//	fluid-ng-gateway mcp revoke --id <id> | --account <address> [--name <name>] | --all  [--in-account]
//	fluid-ng-gateway mcp open   --domain <domain> [--shares] [--max <days>] | --account <address>
//	fluid-ng-gateway mcp policy --domain <domain> [--shares[=false]] [--max <days>]
//	fluid-ng-gateway mcp close  --domain <domain> | --account <address>
//
// serve answers MCP on the local socket systemd holds for the gateway, behind the front proxy's
// /mcp route, until SIGTERM. At every request the door judges the token against the state directory
// (package door); it logs in on mailboxd's authentication port with the grant's application
// password and keeps the Zimbra token five minutes at most. The state directory also holds the key
// of the opaque identifiers, made at the first start.
//
// grant gives a mailbox a token before the webmail has its page for it: the administrator runs it
// for a test mailbox, over ssh, and types that mailbox's password and second-factor code. Both are
// read on the controlling terminal without echo, and the token is shown there once: never on the
// standard output, never in a file or a log. Without a terminal, grant refuses before it reaches
// Zimbra.
//
// revoke removes grants' files: the gateway refuses their tokens from the next call on. With
// --in-account, the administrator types the mailbox's password and code in the same way, and the
// command then revokes, in the account, the application password of each grant it removed.
//
// open --domain opens a domain under its policy: whether a grant may reach the folders shared with
// the account (--shares, no by default), and the longest grant, in days (--max, 365 at most and by
// default). policy changes the policy of an open domain; what it does not name stays. An account of
// an open domain is open once its user activates MCP in the webmail's preferences.
//
// close --account closes one account, whatever its domain, and open --account lifts that closure.
// They, and revoke --account, read the account named in the core first, with zmprov run as the
// Zimbra user (account.go): the door keeps an account by its identifier, which a rename keeps, and
// an alias names the account it is an alias of. An account that cannot be read is a refusal, never
// a fallback to the address typed. A closure revokes, at once, the grants of what it closes:
// reopening gives none back. close --domain also reads, by their identifier, the accounts that may
// have been renamed into that domain, deactivates them, and revokes their grants.
//
// grant, revoke, open, policy and close write their acts to the gateway's audit log, in the chain the server
// writes, with the unix user who ran them (trail.go).
//
// With "core": "zcsng" in its configuration, the gateway reaches the Go core instead, on its socket for the
// gateway (core_socket), and never Zimbra nor zmprov (oncore.go). grant then asks the account's password,
// and its code when the core asks for it, and the core makes the grant's secret with them; an account that
// has not activated MCP is refused, unless --activate activates it with that password. revoke --account,
// close --account and open --account read the account in the state directory: its grants, its activation,
// its closure. revoke --in-account is for Zimbra alone.
//
// Every command takes -config, a JSON file (see config). The grants and the door live in the state
// directory, which belongs to the gateway's user: run as root, the commands give it what they write.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	_ "time/tzdata" // the account's time zone loads even where the system has no zone database

	"github.com/fluid-ng/modules/front/internal/cli"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

const (
	exitOK      = 0
	exitRefused = 1 // refused, or failed: the message says which
	exitUsage   = 2
)

const (
	defaultConfig = "/etc/fluid-ng-gateway/gateway.json"
	defaultState  = "/var/lib/fluid-ng-gateway"
	defaultAudit  = "/var/log/fluid-ng/gateway/audit.jsonl"
	defaultAuth   = "https://127.0.0.1:7073"
	maxConfig     = 64 << 10
)

// The places before the renaming to Fluid-NG. A default place is the new one; while it is absent and the
// former one is there, the former one serves and a line says so: a fallback must not hide a migration that
// did not happen. The audit log is the case that matters: a new chain must never be born next to the one
// that exists, so the former file serves, and the chain goes on in it, until it is moved.
const (
	formerConfig = "/etc/zcs-ng-gateway/gateway.json"
	formerState  = "/var/lib/zcs-ng-gateway"
	formerAudit  = "/var/log/zcs-ng/gateway/audit.jsonl"
)

// formerLog is where the line of a fallback goes: the service's journal, through its error output. The
// line is English, as the journal is.
var formerLog io.Writer = os.Stderr

// placeOf is the place to use: the new one when it exists, else the former one when that exists, else the
// new one, which a command may then create.
func placeOf(what, now, former string) string {
	if _, err := os.Lstat(now); err == nil {
		return now
	}
	if _, err := os.Lstat(former); err == nil {
		fmt.Fprintf(formerLog, "fluid-ng-gateway: %s: %s does not exist, the former place %s serves; the migration did not happen\n", what, now, former)
		return former
	}
	return now
}

// config is how the gateway reaches mailboxd, and where it keeps its state. Only grant needs the
// addresses; the other commands read the state directory alone.
type config struct {
	SOAP       string `json:"soap"`        // mailboxd's ordinary SOAP base, as the front has it
	AdminSOAP  string `json:"admin_soap"`  // no longer read: the console's socket holds no access to the administration port; accepted so an older file starts
	MTAAuth    string `json:"mta_auth"`    // the MTA authentication port, on the loopback
	CAFile     string `json:"ca_file"`     // Zimbra's authority, added to the system's
	ServerName string `json:"server_name"` // the name on Zimbra's certificate, toward loopback addresses
	State      string `json:"state"`       // the grants and the door
	Audit      string `json:"audit"`       // the audit log (framing 1.7)
	Zmprov     string `json:"zmprov"`      // the program that reads an account in the core (account.go)
	ZimbraUser string `json:"zimbra_user"` // the user zmprov runs as
	// Credential is what a new grant holds to open the account: "" or "mcp", an MCP secret (McpAuthRequest of
	// fluid-ng-2fa), which needs neither a second factor nor application passwords; "app", an application
	// password, for a Zimbra whose extension does not have McpAuthRequest yet. Grants already made keep theirs.
	Credential string `json:"credential"`
	// Core is the core the gateway serves: "" or "zimbra", Zimbra's mailboxd, through soap; "zcsng", the Go core,
	// through core_socket, where soap, admin_soap, credential, ca_file and server_name stay empty.
	Core       string `json:"core"`
	CoreSocket string `json:"core_socket"` // the Go core's socket for the gateway, an absolute path
	// ModulesKeys is the directory of the keys trusted to sign a module's manifest, on the Go core: each
	// <name>.pub holds one ssh-ed25519 key. Needed when systemd passes the modules' socket.
	ModulesKeys string `json:"modules_keys"`
	// OrderKeys is the directory the console writes its public key to, which the console's socket proves its orders with
	// (internal/gateway/order): an absolute path, that the account of the service cannot write. Needed when systemd passes
	// that socket.
	OrderKeys string `json:"order_keys"`
	// OrderKeysOwner is the console's account: the key and its directory must belong to it. Empty: to any account but the service's.
	OrderKeysOwner string `json:"order_keys_owner"`
}

// issuerCredential is the Credential the issuer of new grants is given.
func (c *config) issuerCredential() string {
	if c.Credential == "app" {
		return ""
	}
	return grant.CredentialSecret
}

func main() {
	l := i18n.Process() // FLUID_NG_LANG, English by default
	os.Exit(run(l, os.Args[1:], os.Stdout, os.Stderr, openTerminal))
}

// usage is the commands' synopsis. Its key ends with a context, "|usage": the "|" of the synopsis
// would otherwise be taken for the separator of one (i18n.Lang.T).
func usage(l *i18n.Lang) string {
	return l.Tf(`usage:
  fluid-ng-gateway serve
  fluid-ng-gateway mcp grant  --account <address> --name <name> [--scopes mail.search,mail.read]
                            [--folder <path>]... [--exclude <path>]... [--label <label>]
                            [--since YYYY-MM-DD] [--window-days <n>] [--days <n>] [--allowed-from <network>]
                            [--activate]
  fluid-ng-gateway mcp list
  fluid-ng-gateway mcp revoke --id <id> | --account <address> [--name <name>] | --all  [--in-account]
  fluid-ng-gateway mcp open   --domain <domain> [--shares] [--max <days>] | --account <address>
  fluid-ng-gateway mcp policy --domain <domain> [--shares[=false]] [--max <days>]
  fluid-ng-gateway mcp close  --domain <domain> | --account <address>
  fluid-ng-gateway modules activate  <module> [<scope>]...
  fluid-ng-gateway modules approve   <module> <scope>...
  fluid-ng-gateway modules withdraw  <module> <scope>...
  fluid-ng-gateway modules available <module> <domain>|<address> !|+|-|none
  fluid-ng-gateway modules remove    <module>
  fluid-ng-gateway modules off | on | list
  fluid-ng-gateway modules require-second-factor <domain> on|off
Every command also takes -config <file> (%s by default), before its operands.
|usage`, defaultConfig)
}

// run is the command, in the language l, with its streams and its terminal given: the tests play
// it whole. Its errors are English for the audit log, and are said in l on errOut.
func run(l *i18n.Lang, args []string, out, errOut io.Writer, openTerm func() (terminal, error)) int {
	var name, command, verb string
	var rest []string
	switch {
	case len(args) >= 1 && args[0] == "serve":
		name, command, rest = "serve", "serve", args[1:]
	case len(args) >= 2 && args[0] == "mcp" && args[1] != "serve":
		name, command, rest = args[1], "mcp "+args[1], args[2:]
	case len(args) >= 2 && args[0] == "modules" && moduleSyntax[args[1]] != "":
		name, command, verb, rest = "modules", "modules "+args[1], args[1], args[2:]
	default:
		fmt.Fprint(errOut, usage(l))
		return exitUsage
	}
	fl := flag.NewFlagSet(command, flag.ContinueOnError)
	fl.SetOutput(errOut)
	configPath := fl.String("config", placeOf("configuration", defaultConfig, formerConfig), "configuration file")
	var do func(cfg *config) error
	switch name {
	case "serve":
		do = func(cfg *config) error { return serveCommand(cfg, errOut) }
	case "grant":
		o := grantFlags(fl, l)
		do = func(cfg *config) error { return grantCommand(cfg, l, o, out, errOut, openTerm) }
	case "list":
		do = func(cfg *config) error {
			return withStore(cfg, func(s *grant.Store) error { return list(s, l, out, time.Now()) })
		}
	case "revoke":
		o := &revokeOptions{}
		fl.StringVar(&o.id, "id", "", "the grant to remove")
		fl.StringVar(&o.account, "account", "", "remove the grants of this account")
		fl.StringVar(&o.name, "name", "", "with --account: the grant of this name only")
		fl.BoolVar(&o.all, "all", false, "remove every grant")
		fl.BoolVar(&o.inAccount, "in-account", false,
			"also revoke \"MCP — <name>\" in the account, with the mailbox's password and code")
		do = func(cfg *config) error { return revokeCommand(cfg, l, o, out, errOut, openTerm) }
	case "open", "policy", "close":
		o := &doorOptions{verb: name, given: map[string]bool{}}
		fl.StringVar(&o.domain, "domain", "", "a domain")
		if name != "policy" {
			fl.StringVar(&o.account, "account", "", "an account")
		}
		if name != "close" {
			fl.BoolVar(&o.shares, "shares", false, "the domain's grants may reach the folders shared with the account")
			fl.Var(&o.max, "max", l.Tf("the longest grant of the domain, in days (%d at most and by default)", grant.MaxDaysCeiling))
		}
		do = func(cfg *config) error {
			fl.Visit(func(f *flag.Flag) { o.given[f.Name] = true })
			return doorCommand(cfg, l, o, out, errOut)
		}
	case "modules":
		do = func(cfg *config) error { return modulesCommand(cfg, l, verb, fl.Args(), out, errOut) }
	default:
		fmt.Fprint(errOut, usage(l))
		return exitUsage
	}
	fl.Usage = cli.Usage(fl, l, l.Tf("Usage of %s:", command))
	if err := fl.Parse(rest); err != nil {
		return exitUsage
	}
	// The operands of a gesture on the modules are its own: modulesCommand reads them.
	if fl.NArg() > 0 && name != "modules" {
		fmt.Fprintln(errOut, l.Tf("extra argument: %q", fl.Arg(0)))
		return exitUsage
	}
	explicit := false
	fl.Visit(func(f *flag.Flag) { explicit = explicit || f.Name == "config" })
	cfg, err := loadConfig(*configPath, explicit)
	if err == nil {
		err = do(cfg)
	}
	var u usageError
	switch {
	case errors.As(err, &u):
		fmt.Fprintln(errOut, i18n.In(l, err))
		return exitUsage
	case err != nil:
		fmt.Fprintln(errOut, l.Tf("fluid-ng-gateway: %s", i18n.In(l, err)))
		return exitRefused
	}
	return exitOK
}

// usageError is a command written wrong, as opposed to a command refused: it is written in the
// command's language, and is never in the audit log.
type usageError string

func (u usageError) Error() string { return string(u) }

// loadConfig reads the configuration. The default file may be missing: the commands that only read
// the state directory then use its default place. A file others can write is refused: it says where
// a mailbox's password and its application password go.
func loadConfig(path string, explicit bool) (*config, error) {
	cfg := &config{MTAAuth: defaultAuth, State: placeOf("state", defaultState, formerState), Audit: placeOf("audit log", defaultAudit, formerAudit), Zmprov: defaultZmprov, ZimbraUser: defaultZimbraUser}
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) && !explicit {
		return cfg, nil
	}
	if err != nil {
		return nil, i18n.Errorf("configuration: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, i18n.Errorf("configuration: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o022 != 0 {
		return nil, i18n.Errorf("configuration: %s must be a file only its owner can change (%v)", path, info.Mode())
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxConfig+1))
	if err != nil {
		return nil, i18n.Errorf("configuration: %w", err)
	}
	if len(raw) > maxConfig {
		return nil, i18n.Errorf("configuration: %s is over %d bytes", path, maxConfig)
	}
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if err := d.Decode(cfg); err != nil {
		return nil, i18n.Errorf("configuration: %s unreadable (%v)", path, err)
	}
	// The file must end with the object: More would let a stray "]" or "}" through.
	if _, err := d.Token(); err != io.EOF {
		return nil, i18n.Errorf("configuration: %s unreadable (something else after the object)", path)
	}
	if cfg.Credential != "" && cfg.Credential != "mcp" && cfg.Credential != "app" {
		return nil, i18n.Errorf("configuration: credential %q: \"mcp\" or \"app\"", cfg.Credential)
	}
	if cfg.MTAAuth == "" {
		cfg.MTAAuth = defaultAuth
	}
	if cfg.State == "" {
		cfg.State = placeOf("state", defaultState, formerState)
	}
	if cfg.Audit == "" {
		cfg.Audit = placeOf("audit log", defaultAudit, formerAudit)
	}
	if cfg.Zmprov == "" {
		cfg.Zmprov = defaultZmprov
	}
	if cfg.ZimbraUser == "" {
		cfg.ZimbraUser = defaultZimbraUser
	}
	if !strings.HasPrefix(cfg.Zmprov, "/") || lookupKey(cfg.ZimbraUser) != nil {
		return nil, i18n.Errorf("configuration: zmprov must be an absolute path and zimbra_user a user name (%q, %q)", cfg.Zmprov, cfg.ZimbraUser)
	}
	if cfg.SOAP != "" {
		u, err := url.Parse(cfg.SOAP)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			return nil, i18n.Errorf("configuration: soap must be an https:// address (%q)", cfg.SOAP)
		}
	}
	switch cfg.Core {
	case "", coreZimbra:
		if cfg.CoreSocket != "" {
			return nil, i18n.New("configuration: core_socket goes with core \"zcsng\" alone")
		}
		if cfg.ModulesKeys != "" {
			return nil, i18n.New("configuration: modules_keys goes with core \"zcsng\" alone")
		}
	case coreGo:
		if cfg.SOAP != "" || cfg.AdminSOAP != "" || cfg.Credential != "" || cfg.CAFile != "" || cfg.ServerName != "" {
			return nil, i18n.New("configuration: with core \"zcsng\", soap, admin_soap, credential, ca_file and server_name stay empty")
		}
		if !filepath.IsAbs(cfg.CoreSocket) || filepath.Clean(cfg.CoreSocket) != cfg.CoreSocket {
			return nil, i18n.Errorf("configuration: core_socket must be an absolute path (%q)", cfg.CoreSocket)
		}
		if cfg.ModulesKeys != "" && (!filepath.IsAbs(cfg.ModulesKeys) || filepath.Clean(cfg.ModulesKeys) != cfg.ModulesKeys) {
			return nil, i18n.Errorf("configuration: modules_keys must be an absolute path (%q)", cfg.ModulesKeys)
		}
	default:
		return nil, i18n.Errorf("configuration: core %q: \"zimbra\" or \"zcsng\"", cfg.Core)
	}
	return cfg, nil
}

func withStore(cfg *config, fn func(*grant.Store) error) error {
	s, err := grant.Open(cfg.State)
	if err != nil {
		return i18n.Errorf("state directory: %w", err)
	}
	return fn(s)
}
