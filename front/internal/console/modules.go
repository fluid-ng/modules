// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The health of the Fluid-NG modules (docs/admin/conception.md, § 4.2): the webmail (fluid-ng-front),
// EAS, the spell corrector (fluid-ng-spell), the exporter. Each has its own systemd unit and a health
// point. Unlike the services page, which reads Zimbra's own reading (GetServiceStatus), this page
// probes the modules live, with only what the console already reaches: the file sockets and the
// loopback its unit allows (IPAddressAllow=localhost), never a public address, never the zimbra
// group, never a root command. EAS and the webmail are read on the sockets they open to the
// fluid-ng-admin group, the exporter and the corrector on the loopback. What it cannot reach it says
// it cannot, with the command to run on the server; it never guesses "down" nor "up". No new
// privilege.
//
// Before probing, the page reads what dpkg holds as installed on the console's own server
// (/var/lib/dpkg/status, readable by all; the unit's ProtectSystem=strict leaves it readable): a
// module whose package is not there reads "non installé sur ce serveur", with no probe.

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/httpsec"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// dpkgStatusPath is where dpkg keeps the state of the packages.
const dpkgStatusPath = "/var/lib/dpkg/status"

// maxDpkgStatus bounds the reading: a server's status file is a few megabytes.
const maxDpkgStatus = 64 << 20

// installedPackages reads, from a dpkg status file, the fluid-ng-* packages (and the zcs-ng-* of before the
// renaming) dpkg holds as installed
// (« Status: … installed »), with their version. A package removed but whose configuration stays
// (config-files) is not installed.
func installedPackages(path string) (map[string]string, error) {
	return dpkgInstalled(path, func(name string) bool {
		return strings.HasPrefix(name, "zcs-ng-") || strings.HasPrefix(name, "fluid-ng-")
	})
}

// dpkgInstalled reads, from a dpkg status file, the packages keep says yes to that dpkg holds as installed, with their version.
func dpkgInstalled(path string, keep func(name string) bool) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxDpkgStatus+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxDpkgStatus {
		return nil, i18n.Errorf("%s: more than %d bytes", path, maxDpkgStatus)
	}
	out := map[string]string{}
	for _, stanza := range bytes.Split(b, []byte("\n\n")) {
		var name, status, version string
		sc := bufio.NewScanner(bytes.NewReader(stanza))
		sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
		for sc.Scan() {
			k, v, ok := strings.Cut(sc.Text(), ":")
			if !ok || strings.HasPrefix(k, " ") {
				continue
			}
			switch k {
			case "Package":
				name = strings.TrimSpace(v)
			case "Status":
				status = strings.TrimSpace(v)
			case "Version":
				version = strings.TrimSpace(v)
			}
		}
		if f := strings.Fields(status); keep(name) && len(f) == 3 && f[2] == "installed" {
			out[name] = version
		}
	}
	return out, nil
}

// SecondFactorPackages are the names the second-factor extension has had as a package, the current one first.
var SecondFactorPackages = []string{"fluid-ng-2fa", "zcs-ng-2fa"}

// SecondFactorInstalled says which package of the second factor dpkg holds as installed on this server, read in the
// status file at path, and its version; "" when none. The package is a recommendation of the console, not a
// dependency: a console without it signs in with the password, and the requirement of a second factor
// (-require-second-factor) asks for it.
func SecondFactorInstalled(path string) (name, version string, err error) {
	pkgs, err := installedPackages(path)
	if err != nil {
		return "", "", err
	}
	for _, n := range SecondFactorPackages {
		if v, ok := pkgs[n]; ok {
			return n, v, nil
		}
	}
	return "", "", nil
}

// DpkgStatusPath is where the console reads what dpkg holds.
const DpkgStatusPath = dpkgStatusPath

// demoPackages: what the demo shows installed.
func demoPackages() (map[string]string, error) {
	return map[string]string{"fluid-ng-admin": "0.7.5-demo", "fluid-ng-front": "0.4.3-demo", "fluid-ng-eas": "0.1.0-demo",
		"fluid-ng-spell": "0.2.0-demo", "fluid-ng-exporter": "0.1.1-demo", "fluid-ng-2fa": "0.9.5-demo", "fluid-ng-office": "0.1.0-demo"}, nil
}

// moduleProbes: where the console reaches the modules it probes over the loopback, as cmd/admin
// gives them. An empty address means the console was not told where the module listens: the page
// then says "non indiqué à la console", it does not probe a guess.
type moduleProbes struct {
	exporter string // host:port on the loopback, e.g. 127.0.0.1:10062
	spell    string // host:port on the loopback, e.g. 127.0.0.1:7780
	// webmail: the webmail's health socket; nil when the console was not given it (UseWebmail).
	webmail *webmailHealth
}

// UseModules tells the console where the exporter and the spell corrector listen, for the modules
// page. An address must be a loopback host:port; anything else is dropped (the console never reaches
// past the loopback, in code as in its unit) and the module is shown "non indiqué à la console".
func (s *Server) UseModules(exporter, spell string) {
	s.modules.exporter = keepLoopback(exporter, s.log)
	s.modules.spell = keepLoopback(spell, s.log)
}

// probeTimeout bounds each loopback connection: on the loopback a connection is immediate when
// something listens and refused at once when nothing does; this only guards a blackhole.
const probeTimeout = 2 * time.Second

// moduleState is how sure the console is of a module, from what it could reach by itself.
type moduleState int

const (
	// modOpen: the console could not judge from here — not told how to reach it, or reached past
	// what it may. Shown neutral, never as a failure.
	modOpen moduleState = iota
	// modListening: the console reached the module's listen point. Not a full health: it says the
	// point answers, not that the module is well.
	modListening
	// modInstalled: dpkg holds the package as installed, and the console reads nothing more of it.
	modInstalled
)

// moduleRow is one module on the page.
type moduleRow struct {
	Name    string // webmail, eas, exporteur, correcteur: the unit's short name; or the package's name
	Label   string
	Version string // the package's version, as dpkg holds it; "" when the list was not read
	State   moduleState
	// Signal is the short word shown: "répond", "ne répond pas", "socket absent", "écoute",
	// "non joignable d'ici", "non indiqué à la console".
	Signal string
	// Upstream is a second word, after Signal, for the webmail only: whether it reaches Zimbra, as
	// it says on its health socket; "" for the other modules. UpstreamOK shows it as reached.
	Upstream   string
	UpstreamOK bool
	// Note says what the signal means, and what it does not.
	Note string
	// Command is what to run on the server to judge when the console cannot from here; "" otherwise.
	Command string
	// Detail is a muted sub-line, the connection's own error; a fact, never a guess.
	Detail string
}

// Listening tells the template whether to show the signal as reached (green) or as to-be-checked.
func (m moduleRow) Listening() bool { return m.State != modOpen }

type modulesView struct {
	Modules []moduleRow
	Demo    bool
	// Packages is false when the list of installed packages could not be read: every module is
	// then probed, as before, and PackagesError says why.
	Packages      bool
	PackagesError string
	// Empty counts the transition packages without files, under the former names zcs-ng-*, that the page does not list.
	Empty int
}

// formerName is the name a package had before the renaming to Fluid-NG: zcs-ng-<module> for fluid-ng-<module>.
func formerName(pkg string) string {
	if m, ok := strings.CutPrefix(pkg, "fluid-ng-"); ok {
		return "zcs-ng-" + m
	}
	return ""
}

// knownModule is a module the console knows: its package, its row's name, and how it is probed when
// installed (nil: nothing to probe, the row says « installé »).
type knownModule struct {
	pkg, name, label, note string
	probe                  func(context.Context) moduleRow
	// self: the console's own package. It runs, so a list without it (a console run from its
	// sources) says nothing of it.
	self bool
}

func (s *Server) modulesPage(w http.ResponseWriter, r *http.Request, se *session) {
	// Infrastructure, across all domains: reserved to global administrators. No Zimbra right is
	// involved (the probes are purely local), so the console judges it here.
	if !se.who.Global {
		s.render(w, r, se, http.StatusForbidden, "erreur", page{Section: "modules", Title: "Access denied",
			Problem: &problem{lang(r).T("The state of the Fluid-NG modules is reserved to global administrators."), ""}})
		return
	}
	l := lang(r)
	v := modulesView{Demo: s.demo}
	ctx := r.Context()
	known := []knownModule{
		{pkg: "fluid-ng-eas", name: "eas", label: i18n.Mark("ActiveSync (fluid-ng-eas)"), probe: s.easModule},
		{pkg: "fluid-ng-exporter", name: "exporteur", label: i18n.Mark("Metrics exporter (fluid-ng-exporter)"), probe: func(ctx context.Context) moduleRow {
			return s.tcpModule(ctx, "exporteur", i18n.From(ctx).T("Metrics exporter (fluid-ng-exporter)"), s.modules.exporter, "fluid-ng-exporter")
		}},
		{pkg: "fluid-ng-spell", name: "correcteur", label: i18n.Mark("Spell checker (fluid-ng-spell)"), probe: func(ctx context.Context) moduleRow {
			return s.tcpModule(ctx, "correcteur", i18n.From(ctx).T("Spell checker (fluid-ng-spell)"), s.modules.spell, "fluid-ng-spell")
		}},
		{pkg: "fluid-ng-front", name: "webmail", label: i18n.Mark("Webmail (fluid-ng-front)"), probe: s.webmailModule},
		{pkg: "fluid-ng-2fa", name: "fluid-ng-2fa", label: i18n.Mark("Second factor (fluid-ng-2fa)"),
			note: i18n.Mark("The extension lives in mailboxd, with no daemon of its own: the console probes nothing more of it.")},
		{pkg: "fluid-ng-admin", name: "fluid-ng-admin", label: i18n.Mark("Administration console (fluid-ng-admin)"),
			note: i18n.Mark("The console itself, which serves this page."), self: true},
	}
	if s.ewsOffered() {
		known = append(known, knownModule{pkg: ewsPackage, name: "exchange", label: i18n.Mark("Exchange (fluid-ng-exchange-zimbra)"),
			note: i18n.Mark("The program starts on the first request of a client: the console probes nothing more of it.")})
	}
	read := s.packages
	if read == nil {
		read = func() (map[string]string, error) { return installedPackages(dpkgStatusPath) }
	}
	pkgs, err := read()
	if err != nil {
		s.log.Warn("package list unreadable", "err", err)
		v.PackagesError = i18n.In(lang(r), err)
	}
	v.Packages = err == nil
	if !s.ewsOffered() {
		delete(pkgs, ewsPackage) // not offered: no line for it, as no card
	}
	for _, k := range known {
		version, installed := pkgs[k.pkg]
		_, hasNew := pkgs[k.pkg]
		// Before the renaming to Fluid-NG the package had its former name, and after it the former name is a
		// package without files that stands for the new one: the new name is read first, the former one serves
		// only while the new one is not installed, and neither is listed twice.
		former := formerName(k.pkg)
		if !installed && former != "" {
			version, installed = pkgs[former]
		}
		if former != "" {
			if _, ok := pkgs[former]; ok && hasNew {
				v.Empty++ // the former name beside the new one: a package without files
			}
			delete(pkgs, former)
		}
		var m moduleRow
		switch {
		case !v.Packages && k.probe == nil, !installed && k.self:
			continue // nothing to say of a module the console does not probe, nor of itself unlisted
		case !v.Packages:
			m = k.probe(ctx)
		case !installed:
			m = moduleRow{Name: k.name, Label: l.T(k.label), Signal: l.T("not installed on this server"),
				Note: l.T("dpkg does not hold this package as installed on the console's server: nothing to probe.")}
		case k.probe == nil:
			m = moduleRow{Name: k.name, Label: l.T(k.label), Version: version, State: modInstalled, Signal: l.T("installed"), Note: l.T(k.note)}
		default:
			m = k.probe(ctx)
			m.Version = version
		}
		v.Modules = append(v.Modules, m)
		delete(pkgs, k.pkg)
	}
	// The former name of any module that has its new one installed is a package without files, whether the console probes
	// the module or not: it stands for the new one, and is no module to list.
	for name := range pkgs {
		if m, ok := strings.CutPrefix(name, "zcs-ng-"); ok {
			if _, renamed := pkgs["fluid-ng-"+m]; renamed {
				delete(pkgs, name)
				v.Empty++
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(pkgs)) {
		v.Modules = append(v.Modules, moduleRow{Name: name, Label: name, Version: pkgs[name], State: modInstalled,
			Signal: l.T("installed"), Note: l.T("The console does not read its state.")})
	}
	s.render(w, r, se, http.StatusOK, "modules", page{Section: "modules", Title: "Fluid-NG modules", Data: v})
}

// easModule reads EAS on the socket the console is already branched to: Available() is os.Stat on
// the socket, and Health a light GET /healthz over it (served since zcsng10). "répond" is a fact —
// it answered; "ne répond pas" and "socket absent" are facts too, not a guess of "down".
func (s *Server) easModule(ctx context.Context) moduleRow {
	l := i18n.From(ctx)
	m := moduleRow{Name: "eas", Label: l.T("ActiveSync (fluid-ng-eas)")}
	switch {
	case s.eas == nil:
		m.Signal = l.T("not given to the console")
		m.Note = l.T("The console was not given the fluid-ng-eas socket (option -eas): the ActiveSync devices are hidden.")
		m.Command = "systemctl status fluid-ng-eas"
	case !s.eas.Available():
		m.Signal = l.T("socket missing")
		m.Note = l.T("The administration socket of fluid-ng-eas is not there: the module may be stopped, or not installed on this server.")
		m.Command = "systemctl status fluid-ng-eas"
	default:
		hctx, cancel := context.WithTimeout(ctx, probeTimeout)
		defer cancel()
		if err := s.eas.Health(hctx); err != nil {
			m.Signal = l.T("does not answer")
			m.Note = l.T("The fluid-ng-eas socket is there, but its health route did not answer: the module may be starting. Check it on the server.")
			m.Command = "systemctl status fluid-ng-eas"
			m.Detail = i18n.In(l, err)
		} else {
			m.State = modListening
			m.Signal = l.T("answers")
			m.Note = l.T("The ActiveSync module answers on its administration socket (GET /healthz).")
		}
	}
	return m
}

// tcpModule opens a short loopback connection to the module's listen point. A successful connection
// says the systemd listen point answers — "écoute", not "en bonne santé"; the console does not ask
// for /metrics (costly). A failure is never read as "down": "non joignable d'ici", with the command.
func (s *Server) tcpModule(ctx context.Context, name, label, addr, unit string) moduleRow {
	l := i18n.From(ctx)
	m := moduleRow{Name: name, Label: label}
	switch {
	case addr == "":
		m.Signal = l.T("not given to the console")
		m.Note = l.T("The console does not know where this module listens on the loopback (address not given).")
		m.Command = "systemctl status " + unit
	case s.demo:
		m.State = modListening
		m.Signal = l.T("listening")
		m.Note = l.T("Demonstration: the listen point is simulated.")
	default:
		if err := dialLoopback(ctx, addr); err != nil {
			m.Signal = l.T("not reachable from here")
			m.Note = l.T("The console could not open a connection to this module: it may be stopped. Check it on the server.")
			m.Command = "systemctl status " + unit
			m.Detail = i18n.In(l, err)
		} else {
			m.State = modListening
			m.Signal = l.T("listening")
			m.Note = l.T("The listen point answers the connection. “Listening” does not say “in good health”: a dedicated health route will come.")
		}
	}
	return m
}

// upstreamProbeTimeout bounds the webmail's answer on Zimbra. The webmail waits up to 10 s for
// Zimbra; the console does not hold its page that long, and says it had no answer in time.
const upstreamProbeTimeout = 3 * time.Second

// maxHealthAnswer bounds what the console reads of a health answer: "ok", or one error line.
const maxHealthAnswer = 4 << 10

// maxHealthDetail bounds the webmail's error shown on the page, in characters.
const maxHealthDetail = 200

// webmailCommand says, on the server, whether the webmail's socket for the console is up
// (sante_console=), and whether the webmail reaches Zimbra.
const webmailCommand = "fluid-ng-front-config status"

// webmailHealth reads the webmail's health socket (fluid-ng-front-health.socket), opened to the
// fluid-ng-admin group: GET /healthz says the process serves, GET /healthz/zimbra whether it reaches
// Zimbra. No session, no token: the socket serves nothing else.
type webmailHealth struct {
	socket string
	http   *http.Client
	// alive and upstream bound the two requests: probeTimeout and upstreamProbeTimeout.
	alive, upstream time.Duration
}

// formerHealth is the socket of the webmail's health before it went English: health.sock was sante.sock. The
// console of now asks the one of before when the new one is not there, for the webmail that was not updated.
func formerHealth(path string) string {
	if dir, file := filepath.Split(path); file == "health.sock" {
		return dir + "sante.sock"
	}
	return ""
}

func newWebmailHealth(path string) *webmailHealth {
	return &webmailHealth{socket: path, alive: probeTimeout, upstream: upstreamProbeTimeout, http: &http.Client{
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				conn, err := d.DialContext(ctx, "unix", path)
				if former := formerHealth(path); err != nil && former != "" && errors.Is(err, fs.ErrNotExist) {
					return d.DialContext(ctx, "unix", former)
				}
				return conn, err
			},
			DisableKeepAlives: true,
		}}}
}

// UseWebmail tells the console where the webmail's health socket is, for the modules page; "" leaves
// the webmail unprobed ("non indiqué à la console").
func (s *Server) UseWebmail(socket string) {
	s.modules.webmail = nil
	if socket != "" {
		s.modules.webmail = newWebmailHealth(socket)
	}
}

// available: the socket exists. The webmail may still not answer: the page says so.
func (h *webmailHealth) available() bool {
	for _, p := range []string{h.socket, formerHealth(h.socket)} {
		if p == "" {
			continue
		}
		if st, err := os.Stat(p); err == nil && st.Mode()&os.ModeSocket != 0 {
			return true
		}
	}
	return false
}

// get asks one route of the socket, within d: its status and the start of its body.
func (h *webmailHealth) get(ctx context.Context, path string, d time.Duration) (int, string, error) {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://fluid-ng-front"+path, nil)
	if err != nil {
		return 0, "", err
	}
	res, err := httpsec.Do(h.http, req)
	if err != nil {
		return 0, "", err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxHealthAnswer))
	return res.StatusCode, string(b), err
}

// healthDetail turns the webmail's answer into one short line for the page.
func healthDetail(body string) string {
	line, _, _ := strings.Cut(strings.ToValidUTF8(body, "?"), "\n")
	line = strings.TrimSpace(line)
	if r := []rune(line); len(r) > maxHealthDetail {
		line = string(r[:maxHealthDetail]) + "…"
	}
	return line
}

// webmailModule reads the webmail on its health socket, as EAS on its own: "socket absent", "ne
// répond pas", "répond" are facts. Once it answers, a second word says whether it reaches Zimbra, as
// the webmail says: "joint Zimbra", "ne joint pas Zimbra", or no answer in time; never "down".
func (s *Server) webmailModule(ctx context.Context) moduleRow {
	l := i18n.From(ctx)
	m := moduleRow{Name: "webmail", Label: l.T("Webmail (fluid-ng-front)")}
	h := s.modules.webmail
	switch {
	case h == nil:
		m.Signal = l.T("not given to the console")
		m.Note = l.T("The console was not given the webmail health socket (option -webmail): it does not probe it.")
		m.Command = webmailCommand
		return m
	case s.demo:
		m.State, m.Signal = modListening, l.T("answers")
		m.Upstream, m.UpstreamOK = l.T("reaches Zimbra"), true
		m.Note = l.T("Demonstration: the webmail health socket is simulated.")
		return m
	case !h.available():
		m.Signal = l.T("socket missing")
		m.Note = l.T("The webmail health socket is not there. The webmail opens it when its installation finds the fluid-ng-admin group: a console installed after the webmail asks for “fluid-ng-front-config install” to be run again. The webmail may also be stopped. The sante_console line of the command below says.")
		m.Command = webmailCommand
		return m
	}
	code, _, err := h.get(ctx, "/healthz", h.alive)
	if err != nil || code != http.StatusOK {
		m.Signal = l.T("does not answer")
		m.Note = l.T("The webmail health socket is there, but its health route did not answer: the webmail may be starting. Check it on the server.")
		m.Command = webmailCommand
		if m.Detail = l.Tf("response %d", code); err != nil {
			m.Detail = i18n.In(l, err)
		}
		return m
	}
	m.State, m.Signal = modListening, l.T("answers")
	m.Note = l.T("The webmail answers on its health socket (GET /healthz).")
	code, body, err := h.get(ctx, "/healthz/zimbra", h.upstream)
	switch {
	case err == nil && code == http.StatusOK:
		m.Upstream, m.UpstreamOK = l.T("reaches Zimbra"), true
		m.Note += " " + l.T("It reaches Zimbra (GET /healthz/zimbra).")
	case err == nil && code == http.StatusServiceUnavailable:
		m.Upstream = l.T("does not reach Zimbra")
		m.Note += " " + l.T("It says it does not reach Zimbra (GET /healthz/zimbra); its error is below.")
		m.Detail = healthDetail(body)
		m.Command = webmailCommand
	case errors.Is(err, context.DeadlineExceeded):
		m.Upstream = l.T("Zimbra: no answer in time")
		m.Note += " " + l.Tf("It did not say within %s whether it reaches Zimbra: it waits for Zimbra up to 10 s, and keeps its answer for a few seconds. An unreachable Zimbra often reads this way; “Refresh” may give its answer.", h.upstream)
		m.Command = webmailCommand
	default:
		m.Upstream = l.T("Zimbra: not read")
		m.Note += " " + l.T("Its answer about Zimbra (GET /healthz/zimbra) could not be read.")
		m.Command = webmailCommand
		if m.Detail = l.Tf("response %d", code); err != nil {
			m.Detail = i18n.In(l, err)
		}
	}
	return m
}

// dialLoopback opens a short TCP connection to addr, which must be a loopback host:port. It refuses
// any other address outright: the console never reaches past the loopback, in code as in its unit.
func dialLoopback(ctx context.Context, addr string) error {
	if !isLoopback(addr) {
		return i18n.Errorf("non-local address refused: %s", addr)
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	return c.Close()
}

// isLoopback tells whether addr is a host:port whose host is a loopback IP literal.
func isLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

// keepLoopback returns addr when it is a loopback host:port, else "" with a warning: the console is
// configured to reach only the loopback, so a non-loopback module address is not probed at all.
func keepLoopback(addr string, log *slog.Logger) string {
	if addr == "" {
		return ""
	}
	if isLoopback(addr) {
		return addr
	}
	log.Warn("module ignored: non-local address", "address", addr)
	return ""
}
