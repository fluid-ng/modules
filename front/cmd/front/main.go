// SPDX-License-Identifier: AGPL-3.0-or-later

// Command front: the Fluid-NG webmail.
//
//	front -demo                              fictitious account, to work on the UI without Zimbra
//	front -zimbra https://mail.exemple.fr    accounts of the Zimbra server, password sign-in
//	front -zimbra http://127.0.0.1:8080      mailboxd on the same machine (http locally only)
//	front -ecoute systemd -proxy unix …      on the socket systemd holds (fluid-ng-front.socket), behind nginx,
//	                                         and its health routes on fluid-ng-front-sante.socket when it is there
//	front -sante unix:/run/fluid-ng-front/front.sock   asks a running front whether Zimbra answers it, then exits
//	front -montrer-source -code-source …     writes the « Code source » address the front would serve, then exits
//
// The front expects to be served under -prefixe (/ng by default) behind the Zimbra proxy, over
// HTTPS: cookies are marked Secure only if the request arrived over HTTPS (directly or with
// X-Forwarded-Proto: https).
package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	_ "time/tzdata" // the account's time zone loads even where the system has no zone database

	"github.com/fluid-ng/modules/front/internal/cli"
	"github.com/fluid-ng/modules/front/internal/coreweb"
	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/httpsec"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/office"
	"github.com/fluid-ng/modules/front/internal/sdsocket"
	"github.com/fluid-ng/modules/front/internal/web"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

func main() {
	listening := flag.String("listen", "127.0.0.1:7090", `address to listen on, or "systemd" for the socket systemd passes (TCP or Unix), with the health one named "sante" if it passes one`)
	prefix := flag.String("prefix", "/ng", "path the front is served under")
	modeDemo := flag.Bool("demo", false, "fictitious account in memory, without a Zimbra server")
	serverZimbra := flag.String("zimbra", "", "address of the Zimbra server (https://…, or http:// locally)")
	coreSocket := flag.String("core", "", "Unix socket the core of zcs-ng keeps for the webmail (ZCSNG_WEB_SOCKET): the account signs in and reads its mail there, instead of at Zimbra")
	zimbraCA := flag.String("zimbra-ca", "", "PEM file of one more authority for Zimbra's certificate (/opt/zimbra/conf/ca/ca.pem), and for Document Server by its public address (-office), -demo included; the rest keeps the system's authorities")
	healthOf := flag.String("health", "", "asks a running front (unix:/path, or host:port), then exits: 0 if it answers and Zimbra answers it")
	sessionKeys := flag.String("session-key", "", "file of the keys that seal the session cookie: the current one, then the previous one, 64 hexadecimal digits per line; without it, a key drawn at startup, and a restart signs everyone out")
	newSessionKeys := flag.String("create-session-key", "", "creates this key file, a randomly drawn key, if it does not exist, then exits")
	https := flag.Bool("https", false, "the front is reached over HTTPS only (behind nginx): Secure cookies and HSTS, whatever X-Forwarded-Proto says")
	showSource := flag.Bool("show-source", false, "writes the \"Source code\" address the front would serve with -source-code, then exits")
	proxies := flag.String("proxy", "", "trusted proxies, separated by commas (10.0.0.1, 10.0.0.0/8); required behind a proxy, otherwise all the clients count as a single address")
	officeURL := flag.String("office", "", "address of Document Server for the browsers; without it, editing goes through Zimbra's extension")
	officeFront := flag.String("office-front", "", "address of the front for Document Server, prefix included (https://…/ng)")
	officeSecret := flag.String("office-secret", "", "file that holds Document Server's JWT secret")
	officeKey := flag.String("office-key", "", "file that holds the sealing key, which Document Server must not know")
	officeDial := flag.String("office-dial", "", "IP address and port to reach -office at, its name kept for TLS and Host: this machine's proxy, 127.0.0.1:443; without it, the name of -office is resolved")
	convertSocket := flag.String("convert", "", "Unix socket of fluid-ng-convert: the preview of office documents, before Document Server")
	convertMax := flag.Int("convert-max", web.DefaultConvertMax, "conversions at a time for the whole front, from 1 to 64; two at most per account")
	gatewaySocket := flag.String("gateway", "", "Unix socket front.sock of fluid-ng-gateway: Settings › Security shows the applications connected to the mailbox, and removes what can no longer be used")
	measure := flag.Bool("measure", false, "each response says, in the Server-Timing header and the log, the calls it made to Zimbra and how long they took: for measuring, not in service")
	imagesProxy := flag.Bool("images-proxy", false, "a mail's remote images go through the front, which hides the reader's IP address from the origin server; the server must be able to go out over HTTP and HTTPS")
	languageDrafts := flag.Bool("language-drafts", false, "the languages whose texts no native speaker has reviewed yet (German, Italian, Spanish) are chosen by the browser and offered in the language setting: for the people who review them on a test server, off in service")
	importMax := flag.Int64("import-max", 2048, "maximum size of an imported archive (Settings › Import/Export), in MB: the front refuses a heavier archive, which bounds the space and the time an import takes on the server")
	source := flag.String("source-code", web.DefaultSource, "address of this front's source code, shown in Help and at the foot of the sign-in page, as the AGPL requires; {commit} becomes the binary's commit there, or HEAD if it is unknown")
	classic := flag.String("classic", "", "address of Classic, a path on the same origin as Zimbra (/?client=advanced): the sign-in page offers to open it, with the same session, and the choice stays with the account; empty: no choice")
	externalRanges := flag.String("external-accounts-ranges", "", "ranges, separated by commas, that external POP/IMAP accounts may reach besides the public addresses (10.0.0.0/8, 192.0.2.10)")
	clients := flag.String("clients", "", "public names of the server for the Apple devices' profiles (Settings › Security › Your mail clients): web=name[:port],imap=name[:port],smtp=name[:port][,eas=name[:port]][,dav=name[:port]]; default ports 443, 993, 587, 443 and 443; names, those of the certificates, not addresses; without eas, the iPhone gets IMAP; with dav, the profiles of the Mac and of an iPhone in IMAP also carry the calendar and the contacts (CalDAV and CardDAV, the name being the one that serves /dav); empty: no profile, the password alone, to copy")
	verifyClients := flag.String("verify-clients", "", "reaches this address, the machine's proxy (127.0.0.1:443), under each name of -clients, then exits: 0 if the certificate served covers the name and verifies against the system's authorities, which an iPhone will ask for")
	externalPorts := flag.String("external-accounts-ports", "", "ports, separated by commas, that external POP/IMAP accounts may reach besides 995, 110, 993 and 143")
	// Former option names, French, read as aliases of the English ones: an exemption written and dated,
	// as the plan asks. They go once the units and scripts (the packages of lot 4) name the new options and a GA has gone
	// by with both; Usage hides them from the help.
	cli.Alias(flag.CommandLine, "listen", "ecoute")
	cli.Alias(flag.CommandLine, "prefix", "prefixe")
	cli.Alias(flag.CommandLine, "health", "sante")
	cli.Alias(flag.CommandLine, "session-key", "cle-session")
	cli.Alias(flag.CommandLine, "create-session-key", "creer-cle-session")
	cli.Alias(flag.CommandLine, "show-source", "montrer-source")
	cli.Alias(flag.CommandLine, "office-key", "office-cle")
	cli.Alias(flag.CommandLine, "gateway", "passerelle")
	cli.Alias(flag.CommandLine, "measure", "mesure")
	cli.Alias(flag.CommandLine, "source-code", "code-source")
	cli.Alias(flag.CommandLine, "classic", "classique")
	cli.Alias(flag.CommandLine, "external-accounts-ranges", "comptes-externes-plages")
	cli.Alias(flag.CommandLine, "verify-clients", "verifier-clients")
	cli.Alias(flag.CommandLine, "external-accounts-ports", "comptes-externes-ports")
	l := i18n.Process() // FLUID_NG_LANG, English by default
	flag.Usage = cli.Usage(flag.CommandLine, l, l.Tf("Usage of %s:", flag.CommandLine.Name()))
	flag.Parse()
	i18n.ShowDrafts(*languageDrafts)
	// Empty, the setting is the default link: the package passes it as its configuration holds it.
	*source = cmp.Or(*source, web.DefaultSource)

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(log)
	if *healthOf != "" {
		if err := health(*healthOf, 15*time.Second); err != nil {
			fmt.Fprintln(os.Stderr, l.T("health:"), i18n.In(l, err))
			os.Exit(1)
		}
		return
	}
	if *newSessionKeys != "" {
		if err := createKeyFile(*newSessionKeys); err != nil {
			fmt.Fprintln(os.Stderr, "-create-session-key:", i18n.In(l, err))
			os.Exit(1)
		}
		return
	}
	if *verifyClients != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := web.VerifyClients(ctx, *clients, *verifyClients, nil)
		cancel()
		if err != nil {
			fmt.Fprintln(os.Stderr, "-verify-clients:", i18n.In(l, err))
			os.Exit(1)
		}
		return
	}
	if *showSource {
		link, err := web.ServedSource(*source, binaryCommit())
		if err != nil {
			fmt.Fprintln(os.Stderr, "-source-code:", i18n.In(l, err))
			os.Exit(2)
		}
		fmt.Println(link)
		return
	}

	var store mail.Store
	var client *zimbra.Client
	var ping func(context.Context) error // the core answers: /healthz/zimbra
	keepLoopback := false
	// Zimbra's authorities, which Document Server's public address shares. Read in every mode: with
	// -demo, they are those of Document Server alone, and the one line that hands them to its client
	// is the same.
	roots, err := authorities(*zimbraCA)
	if err != nil {
		log.Error("-zimbra-ca", "err", err)
		os.Exit(2)
	}
	switch {
	case (*modeDemo && *serverZimbra != "") || (*modeDemo && *coreSocket != "") || (*serverZimbra != "" && *coreSocket != ""):
		log.Error("-demo, -zimbra and -core exclude each other")
		os.Exit(2)
	case *coreSocket != "":
		if !filepath.IsAbs(*coreSocket) {
			log.Error("-core wants an absolute path", "path", *coreSocket)
			os.Exit(2)
		}
		cs := coreweb.NewStore(coreweb.New(*coreSocket))
		store, ping, keepLoopback = cs, cs.Ping, true
	case *modeDemo:
		store = demo.New(time.Now())
	case *serverZimbra != "":
		if err := verifyZimbra(*serverZimbra); err != nil {
			log.Error("-zimbra", "err", err)
			os.Exit(2)
		}
		client = zimbra.NewClientTLS(*serverZimbra, roots)
		store = zimbra.New(client)
	default:
		log.Error("no source: -zimbra https://mail.example.org, -core /path/to/web.sock, or -demo")
		os.Exit(2)
	}

	srv, err := web.New(store, *prefix, log)
	if err != nil {
		log.Error("gabarits", "err", err)
		os.Exit(1)
	}
	if client != nil {
		srv.CheckUpstream(client.Ping)
	}
	if ping != nil {
		srv.CheckUpstream(ping)
	}
	srv.KeepLoopback(keepLoopback)
	switch {
	case *sessionKeys != "":
		data, err := os.ReadFile(*sessionKeys)
		if err == nil {
			var keys [][]byte
			if keys, err = httpsec.ReadKeys(data); err == nil {
				err = srv.UseSessionKeys(keys...)
			}
		}
		if err != nil {
			log.Error("-session-key", "err", err)
			os.Exit(2)
		}
	case !*modeDemo:
		log.Warn("without -session-key, the session key is drawn at startup: a restart signs everyone out")
	}
	srv.UseHTTPS(*https)
	srv.UseMeasure(*measure)
	if err := srv.TrustProxies(*proxies); err != nil {
		log.Error("-proxy", "err", err)
		os.Exit(2)
	}
	if err := srv.LimitImport(*importMax << 20); err != nil {
		log.Error("-import-max", "err", err)
		os.Exit(2)
	}
	if *modeDemo {
		srv.UseResolver(demo.Resolve)
		*externalRanges = strings.Trim(*externalRanges+","+demo.DemoRanges, ",")
	}
	if err := srv.AllowSourceRanges(*externalRanges); err != nil {
		log.Error("-external-accounts-ranges", "err", err)
		os.Exit(2)
	}
	if err := srv.AllowSourcePorts(*externalPorts); err != nil {
		log.Error("-external-accounts-ports", "err", err)
		os.Exit(2)
	}
	if err := srv.UseSource(*source, binaryCommit()); err != nil {
		log.Error("-source-code", "err", err)
		os.Exit(2)
	}
	if err := srv.UseVersion(version); err != nil {
		log.Error("main.version", "err", err)
		os.Exit(2)
	}
	if err := srv.UseClassic(*classic); err != nil {
		log.Error("-classic", "err", err)
		os.Exit(2)
	}
	if err := srv.UseClients(*clients); err != nil {
		log.Error("-clients", "err", err)
		os.Exit(2)
	}
	if *imagesProxy {
		if err := srv.UseImageProxy(); err != nil {
			log.Error("-images-proxy", "err", err)
			os.Exit(1)
		}
	}
	if *officeDial != "" && *officeURL == "" {
		log.Error("-office-dial", "err", "without -office, there is nothing to reach")
		os.Exit(2)
	}
	if *officeURL != "" {
		o, err := openOffice(*officeURL, *officeFront, *officeSecret, *officeKey)
		if err != nil {
			log.Error("-office", "err", err)
			os.Exit(2)
		}
		dial := ""
		if *officeDial != "" {
			if dial, err = httpsec.DialAddress(*officeDial); err != nil {
				log.Error("-office-dial", "err", err)
				os.Exit(2)
			}
		}
		srv.UseOffice(o, roots, dial)
	}
	if *convertSocket != "" {
		if !filepath.IsAbs(*convertSocket) {
			log.Error("-convert", "err", "an absolute path expected")
			os.Exit(2)
		}
		if err := srv.UseConvert(*convertSocket, *convertMax); err != nil {
			log.Error("-convert-max", "err", err)
			os.Exit(2)
		}
	}
	if *gatewaySocket != "" {
		if !filepath.IsAbs(*gatewaySocket) {
			log.Error("-gateway", "err", "an absolute path expected")
			os.Exit(2)
		}
		srv.UseGateway(*gatewaySocket)
	}
	// systemd may pass a second socket, fluid-ng-front-health.socket, for the administration console:
	// it gets the health routes only (HealthHandler). Its descriptor is named health, or sante as it was:
	// both are served when both are passed, in the update between the unit of before and the one of now.
	ln, healths, err := sdsocket.ListenSockets(*listening, "health", "sante")
	if err != nil {
		log.Error("-listen", "err", err)
		os.Exit(1)
	}
	for _, health := range healths {
		hs := &http.Server{Handler: srv.HealthHandler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
			WriteTimeout: 20 * time.Second, IdleTimeout: 30 * time.Second}
		go func() {
			if err := hs.Serve(health); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Error("health", "err", err)
			}
		}()
		log.Info("health ready", "listen", health.Addr().String())
	}
	// No ReadTimeout, and none to add later: once it passes, the server's background read of the
	// connection fails, and that cancels the context of the event streams (/evenements), which hold
	// no body and last. Bodies get their own deadline, route by route (limitForms).
	h := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	log.Info("front ready", "version", version, "listen", ln.Addr().String(), "prefix", *prefix, "demo", *modeDemo, "zimbra", *serverZimbra, "core", *coreSocket)
	if err := h.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("server", "err", err)
		os.Exit(1)
	}
}

// openOffice reads the secret from a file: on a command line, anyone on the machine could read it.
func openOffice(public, front, secretFile, keyFile string) (*office.Office, error) {
	if front == "" || secretFile == "" || keyFile == "" {
		return nil, errors.New("-office also needs -office-front, -office-secret and -office-key")
	}
	secret, err := os.ReadFile(secretFile)
	if err != nil {
		return nil, err
	}
	key, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, err
	}
	return office.New(office.Config{PublicURL: public, FrontURL: front, Secret: bytes.TrimSpace(secret), SealKey: bytes.TrimSpace(key)})
}

// createKeyFile writes a key file for -session-key, readable by its owner and group only, and never
// over an existing one: it would log everyone out.
func createKeyFile(name string) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		return err
	}
	if _, err := f.Write(httpsec.FormatKeys(httpsec.NewKey())); err != nil {
		f.Close()
		os.Remove(name)
		return err
	}
	return f.Close()
}

// authorities are the system's, plus the PEM file's when there is one; nil means the system's.
func authorities(file string) (*x509.CertPool, error) {
	if file == "" {
		return nil, nil
	}
	pem, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("%s: no PEM certificate", file)
	}
	return pool, nil
}

// health asks a running front, by its socket or its address, whether Zimbra answers it.
func health(address string, timeout time.Duration) error {
	transport := &http.Transport{}
	base := "http://" + address
	if path, ok := strings.CutPrefix(address, "unix:"); ok {
		transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		}
		base = "http://fluid-ng-front"
	}
	client := &http.Client{Timeout: timeout, Transport: transport}
	res, err := client.Get(base + "/healthz/zimbra")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
	if res.StatusCode != http.StatusOK {
		return i18n.Errorf("%s: %s", res.Status, strings.TrimSpace(string(body)))
	}
	return nil
}

// verifyZimbra rejects an address that would send passwords and tokens in clear over the
// network: HTTPS required, except to the machine itself.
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

// commit is the source commit of the binary, for a build without the go command's record
// (-buildvcs=false, as the packages are built): go build -ldflags=-X=main.commit=<sha>.
var commit string

// version is the front's version, which the help shows to a signed-in user: the package's, given at
// the build (go build -ldflags=-X=main.version=1.2.3). Empty without it: no version is shown.
var version string

func binaryCommit() string {
	if commit != "" {
		return commit
	}
	return web.BuildCommit()
}
