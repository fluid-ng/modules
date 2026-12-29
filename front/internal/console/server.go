// SPDX-License-Identifier: AGPL-3.0-or-later

// Package console serves the administration console: server-side rendered HTML, htmx for
// navigation, sessions kept on the server side.
//
// Unlike the front, the Zimbra token never reaches the browser: the browser holds a random session
// identifier, and the console keeps the token (docs/admin/conception.md, § 2.3).
package console

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/easadmin"
	"github.com/fluid-ng/modules/front/internal/gwadmin"
	"github.com/fluid-ng/modules/front/internal/httpauth"
	"github.com/fluid-ng/modules/front/internal/httpsec"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/marque"
)

//go:embed templates/*.html
var templatesFS embed.FS

//go:embed static
var staticFS embed.FS

var randRead = rand.Read

const (
	cookieSession = "ngadmin_session"
	cookieCSRF    = "ngadmin_csrf"
	cookiePending = "ngadmin_code"
	// cookiePasswordChanged carries, to the sign-in page, why it shows.
	cookiePasswordChanged = "ngadmin_mdp"

	idleTimeout  = 30 * time.Minute
	maxLifetime  = 8 * time.Hour
	pendingAge   = 5 * time.Minute
	maxSessions  = 10_000
	maxFormBytes = 64 << 10
)

// Server is the console.
type Server struct {
	requireSecondFactor bool   // RequireSecondFactor
	csrfKey             []byte // drawn at start: the key of the sessions' CSRF tokens
	dir                 admin.Directory
	prefix              string
	log                 *slog.Logger
	audit               *Audit
	tpl                 *i18n.Set
	now                 func() time.Time
	// certWait: how long a page waits for the certificates (certReadWait; shorter in the tests).
	certWait time.Duration
	demo     bool
	// drafts: the server's administrator offers the unreviewed languages (OfferDrafts).
	drafts bool

	mu       sync.Mutex
	sessions map[string]*session
	pending  map[string]*pending
	host     string // the Zimbra server the console talks to (HostedOn)
	// readings: the queue readings the console has seen run, server and queue → the first page
	// that said so (files.go, readingFor).
	readings map[string]time.Time
	// lots: the deletion lots, by id (lots.go); lotsRunning counts those that run.
	lots        map[string]*lot
	lotsRunning sync.WaitGroup

	// eas: fluid-ng-eas's local interface, for the ActiveSync devices and their wipe; nil when the
	// console is not given it (UseEAS).
	eas easadmin.Service
	// gw: the gateway's administration socket, for the MCP door; nil when the console is not given it (UseGateway).
	gw gwadmin.Service
	// acme: the local interface of fluid-ng-admin-acme, the Let's Encrypt agent; nil when the console
	// is not given it (UseACME).
	acme acmeadmin.Service

	// modules: the loopback addresses the console probes for the modules page (UseModules).
	modules moduleProbes
	// packages reads the fluid-ng-* and zcs-ng-* packages installed on the console's server, for the modules page:
	// dpkg's status file; the demo's list in demo; nil reads dpkgStatusPath.
	packages func() (map[string]string, error)
	// zimbraVersion reads the version of Zimbra's mailbox package; ewsFlagFrom is the first build of it that carries the
	// Exchange flag, 0 for the one the sources hold (ewsFlagBuild). Both are set by the tests.
	zimbraVersion func() (string, error)
	ewsFlagFrom   int

	logins       *httpsec.LoginLimiter
	proxies      []netip.Prefix
	proxySocket  bool // -proxy unix: a peer on the Unix socket is Zimbra's nginx
	proxyWarning sync.Once
}

// session is a signed-in administrator. Who comes from the server (GetInfo), never from the form.
type session struct {
	id    string
	token string
	who   admin.Identity
	// reach is what the server-wide entries of the menu need, read at sign-in: a right granted
	// later shows at the next sign-in.
	reach   admin.Reach
	ip      string
	created time.Time
	last    time.Time
	flash   string
	// lang is the language the administrator chose for this session on the languages page, "" for the
	// account's and the browser's (langues.go).
	lang string
	// confirmed is when the administrator last gave a code the server accepted: at sign-in, then at
	// each second confirmation. Actions on rights ask again after confirmWindow.
	confirmed time.Time
	// reauth is when the administrator last gave their password and a code to a confirmation, never
	// at sign-in: the destructive gestures ask again after destroyWindow.
	reauth time.Time
	// acmeSummary: the last summary of the Let's Encrypt controls, kept for the order that may follow
	// it, until it expires.
	acmeSummary *acmeadmin.Summary
	// certReads: the readings of the certificates under way or not shown yet, by server
	// (certificates_read.go).
	certReads map[string]*certReading
	// acmeRun: when the checks were last sent, for the steps (letsencrypt_steps.go).
	acmeRun time.Time
	// selfSigned: what the console last read, for this sign-in, of the certificate its server serves, for the notice of
	// the domains page.
	selfSigned selfSignedRead
	// dkim: the keys made in this sign-in, by domain, for as long as the server may still answer without them
	// (mailcheck.go).
	dkim map[string]madeKey
}

// pending is a sign-in waiting for its code. The provisional token stays here, on the server.
type pending struct {
	account string
	token   string
	ends    time.Time
}

// New prepares the console. demo shows, on the sign-in page, how to sign in to the demo directory.
func New(dir admin.Directory, prefix string, audit *Audit, log *slog.Logger, demo bool) (*Server, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	s := &Server{csrfKey: key, dir: dir, prefix: strings.TrimRight(prefix, "/"), log: log, audit: audit, now: time.Now, demo: demo,
		sessions: map[string]*session{}, certWait: certReadWait, pending: map[string]*pending{}, readings: map[string]time.Time{},
		lots: map[string]*lot{}}
	if demo {
		s.packages = demoPackages
	}
	s.logins = httpsec.NewLoginLimiter(loginRules, maxLoginEntries, func() time.Time { return s.now() })
	t, err := i18n.NewSetLang(func(l *i18n.Lang) (*template.Template, error) {
		return template.New("").Funcs(s.funcs(l)).Funcs(l.Funcs()).ParseFS(templatesFS, "templates/*.html")
	})
	if err != nil {
		return nil, err
	}
	s.tpl = t
	return s, nil
}

// Handler returns the routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(staticFS, "static")
	files := http.StripPrefix(s.prefix+"/static/", http.FileServerFS(static))
	mux.HandleFunc("GET "+s.prefix+"/static/logo.svg", marque.ServeFavicon) // the logo, and the favicon drawn from it
	mux.Handle("GET "+s.prefix+"/static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The files, never a listing of their directory.
		if strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		files.ServeHTTP(w, r)
	}))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET "+s.prefix+"/connexion", s.signInPage)
	mux.HandleFunc("POST "+s.prefix+"/connexion", s.signIn)
	mux.HandleFunc("POST "+s.prefix+"/connexion/code", s.signInCode)
	mux.HandleFunc("POST "+s.prefix+"/deconnexion", s.signOut)

	mux.HandleFunc("GET "+s.prefix+"/{$}", s.require(func(w http.ResponseWriter, r *http.Request, _ *session) {
		http.Redirect(w, r, s.prefix+"/domaines", http.StatusSeeOther)
	}))
	mux.HandleFunc("GET "+s.prefix+"/recherche", s.require(s.searchPage))
	mux.HandleFunc("GET "+s.prefix+"/domaines", s.require(s.domainsPage))
	mux.HandleFunc("GET "+s.prefix+"/domaines/nouveau", s.require(s.newDomainPage))
	mux.HandleFunc("POST "+s.prefix+"/domaines", s.require(s.createDomain))
	mux.HandleFunc("GET "+s.prefix+"/domaines/{domaine}", s.require(s.domainPage))
	mux.HandleFunc("POST "+s.prefix+"/domaines/{domaine}", s.require(s.modifyDomain))
	mux.HandleFunc("GET "+s.prefix+"/domaines/{domaine}/mail-check", s.require(s.mailCheckFragment))
	mux.HandleFunc("POST "+s.prefix+"/domaines/{domaine}/dkim", s.require(s.makeDKIM))
	mux.HandleFunc("GET "+s.prefix+"/domaines/{domaine}/nouveau", s.require(s.newAccountPage))
	mux.HandleFunc("POST "+s.prefix+"/domaines/{domaine}/comptes", s.require(s.createAccount))
	mux.HandleFunc("GET "+s.prefix+"/domaines/{domaine}/listes", s.require(s.listsPage))
	mux.HandleFunc("GET "+s.prefix+"/listes/{liste}", s.require(s.listPage))
	mux.HandleFunc("POST "+s.prefix+"/domaines/{domaine}/listes", s.require(s.createList))
	mux.HandleFunc("POST "+s.prefix+"/listes/{liste}", s.require(s.modifyList))
	mux.HandleFunc("POST "+s.prefix+"/listes/{liste}/membres", s.require(s.addListMembers))
	mux.HandleFunc("POST "+s.prefix+"/listes/{liste}/membres/retirer", s.require(s.removeListMembers))
	mux.HandleFunc("POST "+s.prefix+"/listes/{liste}/alias", s.require(s.addListAlias))
	mux.HandleFunc("POST "+s.prefix+"/listes/{liste}/alias/retirer", s.require(s.removeListAlias))
	mux.HandleFunc("POST "+s.prefix+"/listes/{liste}/proprietaires", s.require(s.addListOwner))
	mux.HandleFunc("POST "+s.prefix+"/listes/{liste}/proprietaires/retirer", s.require(s.removeListOwner))
	mux.HandleFunc("POST "+s.prefix+"/listes/{liste}/ecrire", s.require(s.addListSender))
	mux.HandleFunc("POST "+s.prefix+"/listes/{liste}/ecrire/retirer", s.require(s.removeListSender))
	mux.HandleFunc("POST "+s.prefix+"/listes/{liste}/renommer", s.require(s.renameList))
	mux.HandleFunc("POST "+s.prefix+"/listes/{liste}/supprimer", s.require(s.deleteList))
	mux.HandleFunc("GET "+s.prefix+"/comptes/{compte}", s.require(s.accountPage))
	mux.HandleFunc("POST "+s.prefix+"/comptes/{compte}", s.require(s.modifyAccount))
	mux.HandleFunc("POST "+s.prefix+"/comptes/{compte}/motdepasse", s.require(s.setPassword))
	mux.HandleFunc("POST "+s.prefix+"/comptes/{compte}/alias", s.require(s.addAlias))
	mux.HandleFunc("POST "+s.prefix+"/comptes/{compte}/alias/retirer", s.require(s.removeAlias))
	mux.HandleFunc("POST "+s.prefix+"/comptes/{compte}/renommer", s.require(s.renameAccount))
	mux.HandleFunc("POST "+s.prefix+"/comptes/{compte}/transfert", s.require(s.setForwarding))
	mux.HandleFunc("POST "+s.prefix+"/comptes/{compte}/activesync", s.require(s.setActiveSync))
	mux.HandleFunc("POST "+s.prefix+"/comptes/{compte}/ews", s.require(s.setEws))
	mux.HandleFunc("POST "+s.prefix+"/comptes/{compte}/second-facteur", s.require(s.clearTwoFactor))
	mux.HandleFunc("POST "+s.prefix+"/comptes/{account}/two-factor-settings", s.require(s.setTwoFactorSetting))
	mux.HandleFunc("POST "+s.prefix+"/lots", s.require(s.prepareAccounts))
	mux.HandleFunc("GET "+s.prefix+"/lots/{lot}", s.require(s.lotPage))
	mux.HandleFunc("POST "+s.prefix+"/lots/{lot}/lancer", s.require(s.launchLot))
	mux.HandleFunc("POST "+s.prefix+"/lots/{lot}/arreter", s.require(s.stopLot))
	mux.HandleFunc("POST "+s.prefix+"/domaines/{domaine}/supprimer", s.require(s.prepareDomain))
	mux.HandleFunc("GET "+s.prefix+"/comptes/{compte}/sessions", s.require(s.sessionsPage))
	mux.HandleFunc("POST "+s.prefix+"/comptes/{compte}/deverrouiller", s.require(s.unlock))
	mux.HandleFunc("POST "+s.prefix+"/comptes/{compte}/sessions/fermer", s.require(s.closeSessions))
	mux.HandleFunc("GET "+s.prefix+"/comptes/{compte}/appareils", s.require(s.devicesPage))
	mux.HandleFunc("POST "+s.prefix+"/comptes/{compte}/appareils/effacer", s.require(s.wipeDevice))
	mux.HandleFunc("GET "+s.prefix+"/domaines/{domaine}/appareils", s.require(s.domainDevicesPage))
	mux.HandleFunc("POST "+s.prefix+"/domaines/{domaine}/appareils", s.require(s.setDomainWipe))
	mux.HandleFunc("GET "+s.prefix+"/mcp", s.require(s.mcpPage))
	mux.HandleFunc("POST "+s.prefix+"/mcp/domains", s.require(s.mcpOpenDomain))
	mux.HandleFunc("POST "+s.prefix+"/mcp/domains/{domain}/policy", s.require(s.mcpSetPolicy))
	mux.HandleFunc("POST "+s.prefix+"/mcp/domains/{domain}/close", s.require(s.mcpCloseDomain))
	mux.HandleFunc("GET "+s.prefix+"/comptes/{account}/mcp", s.require(s.mcpAccountPage))
	mux.HandleFunc("POST "+s.prefix+"/comptes/{account}/mcp/close", s.require(s.mcpCloseAccount))
	mux.HandleFunc("POST "+s.prefix+"/comptes/{account}/mcp/reopen", s.require(s.mcpReopenAccount))
	mux.HandleFunc("POST "+s.prefix+"/comptes/{account}/mcp/access/revoke", s.require(s.mcpRevoke))
	mux.HandleFunc("GET "+s.prefix+"/certificats", s.require(s.certificatesPage))
	mux.HandleFunc("GET "+s.prefix+"/certificats/lecture", s.require(s.certificatesFragment))
	mux.HandleFunc("GET "+s.prefix+"/certificats/autosigne", s.require(s.selfSignedFragment))
	mux.HandleFunc("GET "+s.prefix+"/certificats/{serveur}/commercial/remplace", s.require(s.replacedFragment))
	mux.HandleFunc("GET "+s.prefix+"/certificats/{serveur}/letsencrypt/certificats", s.require(s.letsEncryptCertificates))
	mux.HandleFunc("GET "+s.prefix+"/certificats/{serveur}/letsencrypt/etapes", s.require(s.letsEncryptSteps))
	mux.HandleFunc("GET "+s.prefix+"/certificats/{serveur}/commercial", s.require(s.commercialPage))
	mux.HandleFunc("GET "+s.prefix+"/certificats/{serveur}/letsencrypt", s.require(s.letsEncryptPage))
	mux.HandleFunc("GET "+s.prefix+"/certificats/{serveur}/letsencrypt/obtenir", s.require(s.letsEncryptStartPage))
	mux.HandleFunc("POST "+s.prefix+"/certificats/{serveur}/letsencrypt/obtenir", s.require(s.letsEncryptStart))
	mux.HandleFunc("GET "+s.prefix+"/certificats/{serveur}/letsencrypt/compte", s.require(s.letsEncryptAccount))
	mux.HandleFunc("POST "+s.prefix+"/certificats/{serveur}/letsencrypt/compte", s.require(s.letsEncryptRegister))
	mux.HandleFunc("POST "+s.prefix+"/certificats/{serveur}/letsencrypt/controles", s.require(s.letsEncryptControls))
	mux.HandleFunc("GET "+s.prefix+"/certificats/{serveur}/letsencrypt/recapitulatif", s.require(s.letsEncryptRecap))
	mux.HandleFunc("POST "+s.prefix+"/certificats/{serveur}/letsencrypt/commande", s.require(s.letsEncryptOrder))
	mux.HandleFunc("POST "+s.prefix+"/certificats/{serveur}/letsencrypt/fenetre", s.require(s.letsEncryptWindow))
	mux.HandleFunc("POST "+s.prefix+"/certificats/{serveur}/letsencrypt/mode", s.require(s.letsEncryptMode))
	mux.HandleFunc("POST "+s.prefix+"/certificats/{serveur}/letsencrypt/redemarrer", s.require(s.letsEncryptPut(acmeadmin.ActionRestart)))
	mux.HandleFunc("POST "+s.prefix+"/certificats/{serveur}/letsencrypt/recharger", s.require(s.letsEncryptPut(acmeadmin.ActionReload)))
	mux.HandleFunc("POST "+s.prefix+"/certificats/{serveur}/letsencrypt/autosigne", s.require(s.letsEncryptPut(acmeadmin.ActionSelf)))
	mux.HandleFunc("GET "+s.prefix+"/certificats/{serveur}/letsencrypt/retirer", s.require(s.letsEncryptWithdrawPage))
	mux.HandleFunc("POST "+s.prefix+"/certificats/{serveur}/letsencrypt/retirer", s.require(s.letsEncryptWithdraw))
	mux.HandleFunc("GET "+s.prefix+"/certificats/{serveur}/demande.csr", s.require(s.csrDownload))
	mux.HandleFunc("POST "+s.prefix+"/certificats/{serveur}/demande", s.require(s.generateCSR))
	mux.HandleFunc("POST "+s.prefix+"/certificats/{serveur}/deployer", s.require(s.deployCommercial))
	mux.HandleFunc("GET "+s.prefix+"/reglages", s.require(s.settingsPage))
	mux.HandleFunc("POST "+s.prefix+"/reglages", s.require(s.modifySettings))
	mux.HandleFunc("GET "+s.prefix+"/serveurs", s.require(s.serversPage))
	mux.HandleFunc("GET "+s.prefix+"/serveurs/{serveur}", s.require(s.serverPage))
	mux.HandleFunc("POST "+s.prefix+"/serveurs/{serveur}", s.require(s.modifyServer))
	mux.HandleFunc("GET "+s.prefix+"/cos", s.require(s.cosListPage))
	mux.HandleFunc("POST "+s.prefix+"/cos", s.require(s.copyCOS))
	mux.HandleFunc("GET "+s.prefix+"/cos/{cos}", s.require(s.cosPage))
	mux.HandleFunc("POST "+s.prefix+"/cos/{cos}", s.require(s.modifyCOS))
	mux.HandleFunc("POST "+s.prefix+"/cos/{cos}/renommer", s.require(s.renameCOS))
	mux.HandleFunc("POST "+s.prefix+"/cos/{cos}/supprimer", s.require(s.deleteCOS))
	mux.HandleFunc("GET "+s.prefix+"/droits", s.require(s.rightsGlobal))
	mux.HandleFunc("GET "+s.prefix+"/domaines/{domaine}/droits", s.require(s.rightsDomain))
	mux.HandleFunc("POST "+s.prefix+"/domaines/{domaine}/droits/second-facteur", s.require(s.addTwoFactorRights))
	mux.HandleFunc("GET "+s.prefix+"/cos/{cos}/droits", s.require(s.rightsCOS))
	mux.HandleFunc("GET "+s.prefix+"/droits/catalogue", s.require(s.rightsCatalog))
	mux.HandleFunc("POST "+s.prefix+"/droits/accorder", s.require(s.grantRight))
	mux.HandleFunc("POST "+s.prefix+"/droits/retirer", s.require(s.revokeRight))
	mux.HandleFunc("GET "+s.prefix+"/administrateurs", s.require(s.adminsPage))
	mux.HandleFunc("GET "+s.prefix+"/administrateurs/{compte}", s.require(s.adminPage))
	mux.HandleFunc("GET "+s.prefix+"/administrateurs/nouveau", s.require(s.newDelegatePage))
	mux.HandleFunc("POST "+s.prefix+"/administrateurs/nouveau", s.require(s.delegateRecapPage))
	mux.HandleFunc("POST "+s.prefix+"/administrateurs/nouveau/creer", s.require(s.createDelegate))
	mux.HandleFunc("POST "+s.prefix+"/administrateurs/domaines/retirer", s.require(s.removalRecapPage))
	mux.HandleFunc("POST "+s.prefix+"/administrateurs/domaines/retirer/confirmer", s.require(s.removeDomain))
	mux.HandleFunc("POST "+s.prefix+"/administrateurs/classes", s.require(s.classesRecapPage))
	mux.HandleFunc("POST "+s.prefix+"/administrateurs/classes/confirmer", s.require(s.changeClasses))
	mux.HandleFunc("POST "+s.prefix+"/administrateurs/nommer", s.require(s.nameAdmin))
	mux.HandleFunc("POST "+s.prefix+"/administrateurs/retirer", s.require(s.removeAdmin))
	mux.HandleFunc("GET "+s.prefix+"/roles/{groupe}", s.require(s.rolePage))
	mux.HandleFunc("GET "+s.prefix+"/langues", s.require(s.languagesPage))
	mux.HandleFunc("POST "+s.prefix+"/langues", s.require(s.chooseLanguage))
	mux.HandleFunc("GET "+s.prefix+"/services", s.require(s.servicesPage))
	mux.HandleFunc("GET "+s.prefix+"/modules", s.require(s.modulesPage))
	mux.HandleFunc("GET "+s.prefix+"/files", s.require(s.queueServersPage))
	mux.HandleFunc("GET "+s.prefix+"/files/{serveur}", s.require(s.queueServerPage))
	mux.HandleFunc("GET "+s.prefix+"/files/{serveur}/{file}", s.require(s.queuePage))
	mux.HandleFunc("POST "+s.prefix+"/files/action", s.require(s.queueAction))
	mux.HandleFunc("POST "+s.prefix+"/files/relancer", s.require(s.queueFlush))
	mux.HandleFunc("GET "+s.prefix+"/roles/nouveau", s.require(s.newRolePage))
	mux.HandleFunc("POST "+s.prefix+"/roles", s.require(s.createRole))
	mux.HandleFunc("POST "+s.prefix+"/roles/donner", s.require(s.giveRole))
	mux.HandleFunc("POST "+s.prefix+"/roles/retirer", s.require(s.takeRole))
	return s.withLanguage(s.headers(mux))
}

// headers: the console shows personal data and acts with an administrator's rights. Nothing is
// cached, nothing runs that the console did not serve, nothing frames it.
func (s *Server) headers(next http.Handler) http.Handler {
	return httpauth.Challenge("console", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; "+
			"object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if !strings.HasPrefix(r.URL.Path, s.prefix+"/static/") {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	}))
}

// --- Sessions ---

func (s *Server) setCookie(w http.ResponseWriter, r *http.Request, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: s.prefix + "/", MaxAge: maxAge,
		HttpOnly: true, Secure: onHTTPS(r), SameSite: http.SameSiteStrictMode})
}

// session returns the live session of the request, or nil. An idle or too old session ends here.
func (s *Server) session(r *http.Request) *session {
	c, err := r.Cookie(cookieSession)
	if err != nil || c.Value == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	se := s.sessions[c.Value]
	if se == nil {
		return nil
	}
	now := s.now()
	if now.Sub(se.last) > idleTimeout || now.Sub(se.created) > maxLifetime {
		delete(s.sessions, se.id)
		go s.dir.Logout(context.WithoutCancel(r.Context()), se.token)
		return nil
	}
	se.last = now
	return se
}

// require lets a request through with its session, and sends the others to the sign-in page.
// The token, the client's address and an audit identifier travel in the context.
func (s *Server) require(h func(http.ResponseWriter, *http.Request, *session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost && !fetchAllowed(r) {
			// Before the session is even looked up: such a request neither keeps it alive nor writes
			// a reading in the journal.
			s.notOpened(w, r)
			return
		}
		se := s.session(r)
		if se == nil {
			s.toSignIn(w, r)
			return
		}
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
			if !s.verifySessionCSRF(r, se) {
				http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
				return
			}
			if field := formTrouble(r); field != "" {
				s.render(w, r, se, http.StatusBadRequest, "erreur", page{Title: "Input refused", Problem: &problem{
					lang(r).Tf("The field \"%s\" holds a control character, a line break where a single line is expected, or more than %d characters per line. Nothing was sent.", field, maxValue), ""}})
				return
			}
		}
		ctx := admin.WithToken(r.Context(), se.token)
		if addr := s.clientAddr(r); addr.IsValid() && !addr.IsLoopback() {
			ctx = admin.WithClientIP(ctx, addr.String())
		}
		ctx = admin.WithRequestID(ctx, randomID())
		ctx = i18n.With(ctx, s.sessionLanguage(se, r))
		h(w, r.WithContext(ctx), se)
	}
}

// multiLine names the fields a form may send on several lines: the textareas of the console, the
// members of a list among them.
func multiLine(name string) bool {
	if name == "noms" || name == "pem" || name == "membres" {
		return true
	}
	for _, lookup := range []func(string) (serverField, bool){fieldOf, settingOf} {
		if f, ok := lookup(name); ok && f.Kind.multiline() {
			return true
		}
	}
	return false
}

// formTrouble names the first field of a POST that holds a control character (line breaks aside,
// in a textarea), or a line longer than maxValue, but for the pasted certificate, bounded apart:
// what a form sends is text, one line unless it is a textarea. Empty when all is well.
func formTrouble(r *http.Request) string {
	for name, values := range r.PostForm {
		lines := multiLine(name)
		for _, v := range values {
			for _, l := range strings.Split(v, "\n") {
				if lines {
					l = strings.TrimSuffix(l, "\r")
				} else if strings.Contains(v, "\n") {
					return name
				}
				if name != "pem" && utf8.RuneCountInString(l) > maxValue {
					return name
				}
				if strings.ContainsFunc(l, func(c rune) bool { return c < 0x20 || c == 0x7f || (c >= 0x80 && c < 0xa0) }) {
					return name
				}
			}
		}
	}
	return ""
}

// fetchAllowed tells whether a request that changes nothing may read a page of the console. It may
// when it comes from the console itself, or when the administrator opens the page: typed or
// bookmarked (Sec-Fetch-Site: none), or a link followed by a click from another site. Anything else
// from another site, and anything loaded as a resource of a page (an image, a frame, a script, a
// style), is not let through. A browser that sends no Fetch Metadata is let through, as before.
func fetchAllowed(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Dest") {
	case "", "document", "empty":
	default:
		return false
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
		return true
	}
	return r.Header.Get("Sec-Fetch-Mode") == "navigate" && r.Header.Get("Sec-Fetch-Dest") == "document" &&
		r.Header.Get("Sec-Fetch-User") == "?1"
}

// notOpened answers a request fetchAllowed refuses, with a link the administrator can follow: from
// the console's own page, it comes back same-origin.
func (s *Server) notOpened(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	target := s.prefix + "/"
	if strings.HasPrefix(r.URL.Path, s.prefix+"/") {
		target = r.URL.RequestURI()
	}
	l, esc := lang(r), template.HTMLEscapeString
	fmt.Fprintf(w, "<!doctype html><html lang=\"%s\"><meta charset=\"utf-8\"><title>%s</title><p>%s <a href=\"%s\">%s</a></p>\n",
		esc(l.Code()), esc(l.T("Administration console")), esc(l.T("This page of the console opens from the console, or with a click.")),
		esc(target), esc(l.T("Open it")))
}

func (s *Server) toSignIn(w http.ResponseWriter, r *http.Request) {
	target := s.prefix + "/connexion"
	if r.Method == http.MethodGet && r.Header.Get("HX-Request") != "true" && r.URL.Path != s.prefix+"/" {
		target += "?suite=" + url.QueryEscape(r.URL.RequestURI())
	}
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", target)
		http.Error(w, lang(r).T("session expired"), http.StatusUnauthorized)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// continued returns the page to come back to after sign-in: a path of the console, nothing else.
func (s *Server) continued(v string) string {
	if !strings.HasPrefix(v, s.prefix+"/") || strings.HasPrefix(v, "//") || strings.ContainsAny(v, "\\\r\n") {
		return s.prefix + "/domaines"
	}
	return v
}

// sessionHash names a session in the audit log without giving its identifier away.
func sessionHash(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:8])
}

// expired ends a session the server no longer honours, and sends to the sign-in page.
func (s *Server) expired(w http.ResponseWriter, r *http.Request, se *session) {
	s.mu.Lock()
	delete(s.sessions, se.id)
	s.mu.Unlock()
	s.setCookie(w, r, cookieSession, "", -1)
	s.toSignIn(w, r)
}

// ownPasswordChanged ends the session of an administrator who has just changed their own password: the server ended its token with
// the change. The sign-in page says so.
func (s *Server) ownPasswordChanged(w http.ResponseWriter, r *http.Request, se *session) {
	s.mu.Lock()
	delete(s.sessions, se.id)
	s.mu.Unlock()
	// A server that keeps the token after the change is asked to end it; the others answer that it is already gone.
	if err := s.dir.Logout(r.Context(), se.token); err != nil {
		s.log.Debug("token already ended by the password change", "err", err)
	}
	if err := s.audit.Record(Event{ID: admin.RequestID(r.Context()), Admin: &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated},
		Session: sessionHash(se.id), IP: se.ip, Action: "sign_out", Result: "ok", Detail: "own password changed"}); err != nil {
		s.log.Error("audit journal", "err", err)
	}
	s.setCookie(w, r, cookieSession, "", -1)
	s.setCookie(w, r, cookiePasswordChanged, "1", 60)
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", s.prefix+"/connexion")
		return
	}
	http.Redirect(w, r, s.prefix+"/connexion", http.StatusSeeOther)
}

// --- Sign-in ---

type signInView struct {
	CSRF      string
	Prefix    string
	Continued string
	Account   string
	Code      bool
	Error     string
	Notice    string // what has just happened, when it is why the page shows
	Demo      bool
	DemoCode  string
	Require2F bool       // the console refuses an administrator who has no second factor: the page says so
	L         *i18n.Lang // the request's language: the page is not a page{} and has no other way to it
}

func (s *Server) signInPage(w http.ResponseWriter, r *http.Request) {
	if s.session(r) != nil {
		http.Redirect(w, r, s.continued(r.URL.Query().Get("suite")), http.StatusSeeOther)
		return
	}
	v := signInView{Continued: s.continued(r.URL.Query().Get("suite"))}
	if _, err := r.Cookie(cookiePasswordChanged); err == nil {
		s.setCookie(w, r, cookiePasswordChanged, "", -1)
		v.Notice = msgPasswordChanged
	}
	s.renderSignIn(w, r, http.StatusOK, v)
}

func (s *Server) renderSignIn(w http.ResponseWriter, r *http.Request, status int, v signInView) {
	v.Error = lang(r).T(v.Error)
	v.Notice = lang(r).T(v.Notice)
	v.L = lang(r)
	v.CSRF = s.csrfToken(w, r)
	v.Prefix = s.prefix
	v.Demo = s.demo
	v.Require2F = s.requireSecondFactor
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.tpl.For(lang(r)).ExecuteTemplate(w, "connexion", v); err != nil {
		s.log.Error("sign-in template", "err", err)
	}
}

var (
	msgPasswordChanged = i18n.Mark("Your password has changed. Sign in again with the new one.")
	msgCredentials     = i18n.Mark("Address, password or code incorrect.")
	msgNoSecond        = i18n.Mark("The console requires two-factor authentication, and this account has none: turn it on from the webmail, then come back. A technical account never opens the console.")
	msgSetup           = i18n.Mark("This account must first turn on its two-factor authentication, from the webmail.")
	msgExpired         = i18n.Mark("Password expired: change it from the webmail, then come back.")
	msgPendingGone     = i18n.Mark("This request has expired. Sign in again.")
	msgUnreachable     = i18n.Mark("The Zimbra server does not answer. Try again in a moment.")
	msgSystem          = i18n.Mark("This account is a technical account: it does not open the console.")
	msgUnreadAttr      = i18n.Mark("The console cannot tell whether this account is a technical one: it is not allowed to read its own zimbraIsSystemAccount attribute. Ask a global administrator to give it that right, then come back.")
)

func (s *Server) signIn(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	v := signInView{Account: strings.TrimSpace(r.PostFormValue("compte")), Continued: s.continued(r.PostFormValue("suite"))}
	password := r.PostFormValue("motdepasse")
	if v.Account == "" || password == "" {
		v.Error = i18n.Mark("Give your address and your password.")
		s.renderSignIn(w, r, http.StatusBadRequest, v)
		return
	}
	addr := s.clientAddr(r)
	if wait := s.logins.Reserve(addr, v.Account); wait > 0 {
		s.refuseSignIn(r, addr, v.Account, "too many attempts")
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		v.Error = lang(r).Tf("Too many attempts. Try again in %d minutes.", int(wait.Minutes())+1)
		s.renderSignIn(w, r, http.StatusTooManyRequests, v)
		return
	}
	ctx := r.Context()
	if addr.IsValid() && !addr.IsLoopback() {
		ctx = admin.WithClientIP(ctx, addr.String())
	}
	token, err := s.dir.Login(ctx, v.Account, password)
	var second *admin.SecondFactor
	switch {
	case errors.As(err, &second):
		s.logins.Release(addr, v.Account) // the code will take an attempt of its own
		id := randomToken()
		s.mu.Lock()
		s.prunePending()
		s.pending[id] = &pending{account: v.Account, token: second.Token, ends: s.now().Add(pendingAge)}
		s.mu.Unlock()
		s.setCookie(w, r, cookiePending, id, int(pendingAge.Seconds()))
		v.Code = true
		v.DemoCode = s.demoCode()
		s.renderSignIn(w, r, http.StatusOK, v)
	case err == nil && !s.requireSecondFactor:
		// The server opened a session on the password alone, and the console does not require more: the account
		// signs in as it is, and the journal says it had no second factor.
		s.openSession(w, r, ctx, addr, v.Account, token, v, true)
	case err == nil:
		// The server opened a session on the password alone: no second factor on this account.
		// The token is revoked at once, and nothing is opened. A system account never has a second
		// factor (AccountUtil.isTwoFactorAccount): it is told so, rather than sent to enrol, when it
		// may read its own zimbraIsSystemAccount. That attribute is not accountInfo: an exporter with
		// only its monitoring rights cannot, and gets the general message, which names that case too.
		why, message := "without a second factor", msgNoSecond
		if who, werr := s.dir.Whoami(admin.WithToken(ctx, token)); werr == nil && who.System {
			why, message = "system account", msgSystem
		}
		if lerr := s.dir.Logout(ctx, token); lerr != nil {
			s.log.Warn("token without a second factor not revoked", "err", lerr)
		}
		s.refuseSignIn(r, addr, v.Account, why)
		v.Error = message
		s.renderSignIn(w, r, http.StatusForbidden, v)
	case errors.Is(err, admin.ErrCredentials):
		s.refuseSignIn(r, addr, v.Account, "credentials refused")
		v.Error = msgCredentials
		s.renderSignIn(w, r, http.StatusUnauthorized, v)
	case errors.Is(err, admin.ErrTwoFactorSetup):
		s.refuseSignIn(r, addr, v.Account, "second factor to turn on")
		v.Error = msgSetup
		s.renderSignIn(w, r, http.StatusForbidden, v)
	case errors.Is(err, admin.ErrPasswordExpired):
		s.refuseSignIn(r, addr, v.Account, "password expired")
		v.Error = msgExpired
		s.renderSignIn(w, r, http.StatusForbidden, v)
	default:
		if neverSent(err) {
			s.logins.Release(addr, v.Account)
		}
		s.log.Warn("sign-in failed", "err", err)
		v.Error = msgUnreachable
		s.renderSignIn(w, r, http.StatusBadGateway, v)
	}
}

func (s *Server) demoCode() string {
	if s.demo {
		return "123456"
	}
	return ""
}

// prunePending takes the ended sign-ins out, under s.mu, and revokes their provisional tokens.
func (s *Server) prunePending() {
	now := s.now()
	var tokens []string
	for k, p := range s.pending {
		if now.After(p.ends) {
			delete(s.pending, k)
			tokens = append(tokens, p.token)
		}
	}
	if len(tokens) > 0 {
		go s.revoke(context.Background(), tokens)
	}
}

// refuseSignIn writes a refused sign-in. The account is the one typed: the server named no one.
func (s *Server) refuseSignIn(r *http.Request, addr netip.Addr, account, why string) {
	s.log.Info("sign-in refused", "account", account, "ip", addr.String(), "reason", why)
	if err := s.audit.Record(Event{ID: randomID(), IP: ipText(addr), Agent: agent(r), Action: "sign_in.refused",
		Target: &Target{Type: "account", Name: account}, Result: "refuse", Detail: why}); err != nil {
		s.log.Error("audit journal", "err", err)
	}
}

func agent(r *http.Request) string {
	a := r.UserAgent()
	if len(a) > 160 {
		a = a[:160]
	}
	return a
}

// neverSent says the request did not reach Zimbra: the connection could not even be opened. Only
// then is an attempt given back. A request the client gave up on, or that failed on its way, may
// have been judged by the server: it counts, or cutting the connection would try codes for free,
// and the code that consumed the provisional token would show itself by the next answer.
func neverSent(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

func (s *Server) signInCode(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	v := signInView{Continued: s.continued(r.PostFormValue("suite")), Code: true, DemoCode: s.demoCode()}
	var p *pending
	if c, err := r.Cookie(cookiePending); err == nil {
		s.mu.Lock()
		s.prunePending()
		p = s.pending[c.Value]
		s.mu.Unlock()
	}
	if p == nil {
		v.Code, v.Error = false, msgPendingGone
		s.setCookie(w, r, cookiePending, "", -1)
		s.renderSignIn(w, r, http.StatusUnauthorized, v)
		return
	}
	v.Account = p.account
	code := strings.Join(strings.Fields(r.PostFormValue("code")), "")
	if code == "" {
		v.Error = i18n.Mark("Give the code.")
		s.renderSignIn(w, r, http.StatusBadRequest, v)
		return
	}
	addr := s.clientAddr(r)
	if wait := s.logins.Reserve(addr, p.account); wait > 0 {
		s.refuseSignIn(r, addr, p.account, "too many attempts")
		v.Error = lang(r).Tf("Too many attempts. Try again in %d minutes.", int(wait.Minutes())+1)
		s.renderSignIn(w, r, http.StatusTooManyRequests, v)
		return
	}
	ctx := r.Context()
	if addr.IsValid() && !addr.IsLoopback() {
		ctx = admin.WithClientIP(ctx, addr.String())
	}
	token, err := s.dir.LoginCode(ctx, p.account, p.token, code)
	switch {
	case errors.Is(err, admin.ErrCredentials):
		s.refuseSignIn(r, addr, p.account, "code refused")
		v.Error = msgCredentials
		s.renderSignIn(w, r, http.StatusUnauthorized, v)
		return
	case errors.Is(err, admin.ErrSession):
		s.logins.Release(addr, p.account)
		s.dropPending(w, r)
		v.Code, v.Error = false, msgPendingGone
		s.renderSignIn(w, r, http.StatusUnauthorized, v)
		return
	case err != nil:
		if neverSent(err) {
			s.logins.Release(addr, p.account)
		}
		s.log.Warn("sign-in failed", "err", err)
		v.Error = msgUnreachable
		s.renderSignIn(w, r, http.StatusBadGateway, v)
		return
	}
	s.openSession(w, r, ctx, addr, p.account, token, v, false)
}

// openSession opens the console's session for a token Zimbra gave: who it is, a technical account refused, the session
// kept, the sign-in recorded, and on to the page asked for. passwordOnly: the session comes of the password, with no code
// (the account has no second factor, and the console does not require one). A technical account has none either, and
// is refused whatever the setting: it is let in only when its zimbraIsSystemAccount was read, and is false.
func (s *Server) openSession(w http.ResponseWriter, r *http.Request, ctx context.Context, addr netip.Addr, account, token string, v signInView, passwordOnly bool) {
	who, err := s.dir.Whoami(admin.WithToken(ctx, token))
	if err != nil {
		s.dir.Logout(ctx, token)
		s.log.Warn("identity not found", "err", err)
		v.Error = msgUnreachable
		s.renderSignIn(w, r, http.StatusBadGateway, v)
		return
	}
	if who.System {
		s.dir.Logout(ctx, token)
		s.dropPending(w, r)
		s.refuseSignIn(r, addr, who.Name, "system account")
		v.Code, v.Error = false, msgSystem
		s.renderSignIn(w, r, http.StatusForbidden, v)
		return
	}
	if passwordOnly && !who.SystemRead {
		// The account may not read its own attribute: nothing says it is not a technical one. The refusal stays, with
		// its own words.
		s.dir.Logout(ctx, token)
		s.refuseSignIn(r, addr, who.Name, "without a second factor, system attribute unreadable")
		v.Code, v.Error = false, msgUnreadAttr
		s.renderSignIn(w, r, http.StatusForbidden, v)
		return
	}
	s.dropPending(w, r)
	s.logins.Succeeded(addr, account)
	se := &session{id: randomToken(), token: token, who: who, reach: s.reachOf(admin.WithToken(ctx, token), who),
		ip: ipText(addr), created: s.now(), last: s.now(), confirmed: s.now()}
	s.mu.Lock()
	if len(s.sessions) >= maxSessions {
		s.pruneSessions()
	}
	s.sessions[se.id] = se
	s.mu.Unlock()
	if err := s.audit.Record(Event{ID: randomID(), Admin: &Who{ID: who.ID, Name: who.Name}, Session: sessionHash(se.id),
		IP: se.ip, Agent: agent(r), Action: "sign_in", Result: "ok", Detail: signInDetail(passwordOnly)}); err != nil {
		s.log.Error("audit journal", "err", err)
	}
	s.setCookie(w, r, cookieSession, se.id, 0)
	s.newCSRF(w, r)
	http.Redirect(w, r, v.Continued, http.StatusSeeOther)
}

// reachOf reads what the menu of a delegated administrator offers. A server that will not say
// leaves the whole menu, as before: each page then shows what the server lets through.
func (s *Server) reachOf(ctx context.Context, who admin.Identity) admin.Reach {
	if who.Global {
		return admin.FullReach
	}
	reach, err := s.dir.Reach(ctx)
	if err != nil {
		s.log.Warn("effective rights unreadable, whole menu", "err", err)
		return admin.Reach{}
	}
	return reach
}

func (s *Server) dropPending(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookiePending); err == nil {
		s.mu.Lock()
		delete(s.pending, c.Value)
		s.mu.Unlock()
	}
	s.setCookie(w, r, cookiePending, "", -1)
}

// pruneSessions takes the ended sessions out, under s.mu, and revokes their tokens at Zimbra.
func (s *Server) pruneSessions() {
	now := s.now()
	var tokens []string
	for k, se := range s.sessions {
		if now.Sub(se.last) > idleTimeout || now.Sub(se.created) > maxLifetime {
			delete(s.sessions, k)
			tokens = append(tokens, se.token)
		}
	}
	for k, p := range s.pending {
		if now.After(p.ends) {
			delete(s.pending, k)
			tokens = append(tokens, p.token)
		}
	}
	if len(tokens) > 0 {
		go s.revoke(context.Background(), tokens)
	}
}

// revoke ends tokens at Zimbra, one after the other; a failure is only logged: the token then ends
// by its own lifetime.
func (s *Server) revoke(ctx context.Context, tokens []string) {
	for _, t := range tokens {
		if err := s.dir.Logout(ctx, t); err != nil {
			s.log.Info("revocation of a token", "err", err)
		}
	}
}

// sweepEvery: how often ended sessions are taken out without waiting for their browser.
const sweepEvery = time.Minute

// Sweep takes the ended sessions out every minute, and revokes their tokens: an administrator who
// closes the tab leaves no token that Zimbra still honours. When ctx ends, every session ends, and
// its token with it, within the grace given.
func (s *Server) Sweep(ctx context.Context, grace time.Duration) {
	t := time.NewTicker(sweepEvery)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			s.mu.Lock()
			s.pruneSessions()
			s.mu.Unlock()
		case <-ctx.Done():
			s.EndSessions(grace)
			return
		}
	}
}

// EndSessions ends every session and revokes its token, as the console stops.
func (s *Server) EndSessions(grace time.Duration) {
	s.mu.Lock()
	var tokens []string
	for k, se := range s.sessions {
		delete(s.sessions, k)
		tokens = append(tokens, se.token)
	}
	for k, p := range s.pending {
		delete(s.pending, k)
		tokens = append(tokens, p.token)
	}
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	s.revoke(ctx, tokens)
}

func (s *Server) signOut(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	se := s.session(r)
	if se != nil && !s.verifySessionCSRF(r, se) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	if se != nil {
		s.mu.Lock()
		delete(s.sessions, se.id)
		s.mu.Unlock()
		if err := s.dir.Logout(r.Context(), se.token); err != nil {
			s.log.Warn("server-side sign-out failed", "err", err)
		}
		_ = s.audit.Record(Event{ID: randomID(), Admin: &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated}, Session: sessionHash(se.id),
			IP: se.ip, Action: "sign_out", Result: "ok"})
	}
	s.setCookie(w, r, cookieSession, "", -1)
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", s.prefix+"/connexion")
		return
	}
	http.Redirect(w, r, s.prefix+"/connexion", http.StatusSeeOther)
}

// --- Pages ---

// page is what every page of the console receives.
type page struct {
	CSRF    string
	Prefix  string
	Who     admin.Identity
	Reach   admin.Reach
	L       *i18n.Lang // the request's language, for the pages that are translated
	GW      bool       // the gateway's administration socket is there: the menu has its page
	Section string     // domaines, cos
	Title   string
	Flash   string
	Problem *problem
	Data    any
	// Languages: the menu has the page of the languages (langues.go).
	Languages bool
	// CodeOptional: the console does not require a second factor: the code asked beside a password is for an account that has one.
	CodeOptional bool
}

// problem is an error shown to the administrator: our wording, and the server's as a detail.
type problem struct {
	Message string
	Detail  string
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, se *session, status int, name string, p page) {
	// The titles and the wording of a problem are keys, or texts already made (with a name in them): they
	// come out in the language of the request. Say, not T: a "|" in a name does not cut the text. A key
	// of these two has no context.
	l := lang(r)
	p.Title = l.Say(p.Title)
	if p.Problem != nil {
		p.Problem = &problem{Message: l.Say(p.Problem.Message), Detail: p.Problem.Detail}
	}
	p.CSRF = s.sessionCSRF(se)
	p.Prefix = s.prefix
	p.Who = se.who
	p.Reach = se.reach
	p.GW = s.gwThere()
	p.Languages = s.offersDrafts(se)
	p.L = lang(r)
	p.CodeOptional = !s.requireSecondFactor
	s.mu.Lock()
	p.Flash, se.flash = se.flash, ""
	s.mu.Unlock()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if r.Method == http.MethodPost {
		// A form shown again after a failure: the address stays that of the page, not of the POST,
		// which has no GET route.
		w.Header().Set("HX-Push-Url", "false")
	}
	w.WriteHeader(status)
	if err := s.tpl.For(lang(r)).ExecuteTemplate(w, name, p); err != nil {
		s.log.Error("template", "name", name, "err", err)
	}
}

// done ends a successful form: a message for the next page, then the page itself.
func (s *Server) done(w http.ResponseWriter, r *http.Request, se *session, message, target string) {
	s.mu.Lock()
	se.flash = lang(r).T(message)
	s.mu.Unlock()
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// fail turns an error from the directory into a status and a problem. It returns false when the
// session is gone: the caller has nothing left to do.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, se *session, err error) (int, *problem, bool) {
	status, pb, ok := s.failKey(w, r, se, err)
	if pb != nil {
		pb = &problem{Message: lang(r).T(pb.Message), Detail: pb.Detail}
	}
	return status, pb, ok
}

// failKey is fail with the wording of the problem still a key.
func (s *Server) failKey(w http.ResponseWriter, r *http.Request, se *session, err error) (int, *problem, bool) {
	var refused *admin.Refused
	var invalid *admin.Invalid
	switch {
	case errors.Is(err, admin.ErrSession):
		s.expired(w, r, se)
		return 0, nil, false
	case errors.As(err, &refused):
		return http.StatusForbidden, &problem{"The server refused: you do not have the right to do this.", refused.Reason}, true
	case errors.As(err, &invalid):
		return http.StatusBadRequest, &problem{invalidMessage(invalid.Code), invalid.Reason}, true
	case errors.Is(err, admin.ErrExists):
		return http.StatusConflict, &problem{"This name is already taken, by an account, an alias or a list.", ""}, true
	case errors.Is(err, admin.ErrNotFound):
		return http.StatusNotFound, &problem{"Not found: it may have been deleted or renamed.", ""}, true
	}
	s.log.Error("zimbra", "err", err)
	return http.StatusBadGateway, &problem{"The Zimbra server did not answer as expected. Try again in a moment.", ""}, true
}

func invalidMessage(code string) string {
	switch code {
	case "account.INVALID_PASSWORD":
		return i18n.Mark("The password does not meet the policy of the class of service.")
	case "account.PASSWORD_RECENTLY_USED":
		return i18n.Mark("This password was used recently.")
	case "account.TOO_MANY_ACCOUNTS":
		return i18n.Mark("The domain has reached its maximum number of accounts.")
	case "account.DOMAIN_NOT_EMPTY":
		return i18n.Mark("The domain is not empty.")
	case "account.INVALID_ATTR_VALUE", "account.INVALID_ATTR_NAME":
		return i18n.Mark("A value is not accepted by the server.")
	}
	return i18n.Mark("The server refused this request.")
}

// asAbsent is the error of a page, or a form, about an account read by its name: a refusal of the server there is the answer of an
// account that is not there. A delegated administrator who asks for an account outside its domains learns nothing from the answer
// (RFC 9110 § 15.5.5). The refusal stays what it is in the directory, where the console decides or writes on it (a sender added to
// a list, a batch), and in the audit, which is given the original error.
func asAbsent(err error) error {
	var refused *admin.Refused
	if errors.As(err, &refused) {
		return admin.ErrNotFound
	}
	return err
}

// notFound renders a page for an object that is not there.
func (s *Server) notFound(w http.ResponseWriter, r *http.Request, se *session, section string, err error) {
	status, pb, ok := s.fail(w, r, se, err)
	if !ok {
		return
	}
	title := i18n.Mark("Error")
	switch status {
	case http.StatusForbidden:
		title = i18n.Mark("Access denied")
	case http.StatusNotFound:
		title = i18n.Mark("Not found")
	}
	s.render(w, r, se, status, "erreur", page{Section: section, Title: title, Problem: pb})
}

// --- Audit helpers ---

func (s *Server) begin(r *http.Request, se *session, action string, soap []string, t *Target, before admin.Attrs) (*Act, error) {
	return s.audit.Begin(Event{ID: admin.RequestID(r.Context()), Admin: &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated},
		Session: sessionHash(se.id), IP: se.ip, Agent: agent(r), Action: action, SOAP: soap, Target: t, Before: masked(before)})
}

// auditDown answers when the intention could not be written: the console does not act.
func (s *Server) auditDown(w http.ResponseWriter, r *http.Request, se *session, section string, err error) {
	s.log.Error("audit journal unavailable, action refused", "err", err)
	s.render(w, r, se, http.StatusServiceUnavailable, "erreur", page{Section: section, Title: "Journal unavailable",
		Problem: &problem{"The audit journal cannot be written: the console does not act without a trace. Tell the operator.", ""}})
}

// readRecord writes the reading of personal data.
func (s *Server) readRecord(r *http.Request, se *session, action string, t *Target) {
	s.readRecordDetail(r, se, action, t, "")
}

// readRecordDetail is readRecord with what was read, when the target alone does not say it.
func (s *Server) readRecordDetail(r *http.Request, se *session, action string, t *Target, detail string) {
	if err := s.audit.Record(Event{ID: admin.RequestID(r.Context()), Admin: &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated},
		Session: sessionHash(se.id), IP: se.ip, Action: action, Target: t, Result: "ok", Detail: detail}); err != nil {
		s.log.Error("audit journal", "err", err)
	}
}

// rights: a global administrator holds them all; for the others, the server says. When it will
// not say, the console shows everything and lets the server refuse.
func (s *Server) rights(ctx context.Context, se *session, targetType, target string) admin.Rights {
	if se.who.Global {
		return admin.AllRights
	}
	rg, err := s.dir.Rights(ctx, targetType, target)
	if err != nil {
		s.log.Info("effective rights unknown", "target", target, "err", err)
		return admin.Rights{}
	}
	return rg
}

// RequireSecondFactor says whether the console refuses an administrator who has no second factor, as it did before
// this was a setting. Off: such an administrator signs in on the password, and confirms a sensitive gesture with it
// alone; the journal says so. The requirement an account already carries at the server (a second factor to set up
// first) stays until it is taken away from that account.
func (s *Server) RequireSecondFactor(on bool) { s.requireSecondFactor = on }

// signInDetail says in the journal how a session was opened, when it was not by the code.
func signInDetail(passwordOnly bool) string {
	if passwordOnly {
		return "without a second factor"
	}
	return ""
}
