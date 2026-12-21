// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/httpsec"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/marque"
	"github.com/fluid-ng/modules/front/internal/qrcode"
)

//go:embed templates/*.html
var templatesFS embed.FS

//go:embed static
var staticFS embed.FS

const (
	cookieSession = "c2session"
	idleTimeout   = 30 * time.Minute
	maxLifetime   = 8 * time.Hour
	// stageAge is how long a login waits for its code (or its set-up): the core's steps end sooner or as soon.
	stageAge = 5 * time.Minute
	// proofAge is how long a gesture waits for the proof again.
	proofAge = 5 * time.Minute
	// maxSessions bounds what is kept: a session that was never signed in is dropped first.
	maxSessions = 10_000
	// visitorAge is how long a session that never got past the password page is kept: the sign-in page needs one for its
	// token, nobody keeps it.
	visitorAge = 5 * time.Minute
	// maxVisitorsPerAddr is how many sessions that never signed in one address keeps: past it, its oldest goes, so a source
	// that floods the sign-in page uses its own room and not the others'.
	maxVisitorsPerAddr = 50
)

// The limits of the sign-in, tighter than the webmail's: the administrators are few.
var loginRules = httpsec.Rules{
	Pair:    httpsec.Rule{Limit: 5, Window: 15 * time.Minute},
	Address: httpsec.Rule{Limit: 15, Window: 15 * time.Minute},
	Account: httpsec.Rule{Limit: 30, Window: time.Hour},
}

// Config is what New needs.
type Config struct {
	Core   *Core
	Admin  *Admin
	Prefix string
	Log    *slog.Logger
	// TrustProxy: the browser's address is the X-Real-IP of the proxy in front of the console. Without it, it is the
	// peer's.
	TrustProxy bool
	Now        func() time.Time
	// Commit is the commit of the console's binary (marque.BuildCommit), shown at the foot of the pages beside the
	// link to the source; empty when it is unknown.
	Commit string
}

// Server is the console's web server. Its sessions are kept here: the cookie holds an identifier and nothing else; the
// token of the console never leaves it.
type Server struct {
	commit string // the commit of the binary, or ""
	core   *Core
	admin  *Admin
	prefix string
	log    *slog.Logger
	proxy  bool
	now    func() time.Time
	logins *httpsec.LoginLimiter
	tpl    *i18n.Set

	mu       sync.Mutex
	sessions map[string]*session
	max      int // what is kept at most; maxSessions
	perAddr  int // visitors one address keeps at most; maxVisitorsPerAddr
}

// session is a visitor's: before the sign-in, the stage it is at; after, the token and whose it is.
type session struct {
	id, csrf string
	created  time.Time
	last     time.Time
	addr     string // the address it was made for (limitAddr)

	// The sign-in in progress: "code" waits for the code of the second factor, "enrol" for the first code of a set-up.
	stage   string
	step    string
	address string
	uri     string
	ends    time.Time

	// Signed in.
	token string
	who   Identity
	// factor says whether this sign-in went through a second factor: the code was asked, or the factor was set up. Where it
	// did not, the core lets the password alone prove the administrator again, and the proof page does not ask a code.
	factor bool
	flash  string

	// pending is the gesture that waits for the proof again: one per session, for a short while. It stays here, in
	// the server's memory, and is never written into a page: the proof page carries nothing of it.
	pending *pendingGesture

	// draft is what a refused form had, but the password: the page it goes back to gives it back, once.
	draft   map[string]string
	draftOf string // the domain the draft is for

	// move is the move of the backup that this session asked, kept to follow it (sauvegardes_gestes.go).
	move *moveFollow
}

// New builds the server.
func New(c Config) (*Server, error) {
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
	if c.Commit != "" && !marque.CommitPattern.MatchString(c.Commit) {
		return nil, fmt.Errorf("commit %q: 7 to 64 hexadecimal digits, in lower case", c.Commit)
	}
	s := &Server{commit: c.Commit, core: c.Core, admin: c.Admin, prefix: strings.TrimRight(c.Prefix, "/"), log: c.Log, proxy: c.TrustProxy, now: c.Now,
		sessions: map[string]*session{}, max: maxSessions, perAddr: maxVisitorsPerAddr}
	s.logins = httpsec.NewLoginLimiter(loginRules, 100_000, func() time.Time { return s.now() })
	t, err := i18n.NewSetLang(func(l *i18n.Lang) (*template.Template, error) {
		return template.New("").Funcs(s.funcs(l)).Funcs(l.Funcs()).ParseFS(templatesFS, "templates/*.html")
	})
	if err != nil {
		return nil, err
	}
	s.tpl = t
	return s, nil
}

func (s *Server) funcs(l *i18n.Lang) template.FuncMap {
	return template.FuncMap{
		"p":      func(path string) string { return s.prefix + path },
		"marque": marque.HTML,
		"seg":    url.PathEscape,
		"at":     domainOfAddress,
		"qr":     func(text string) template.HTML { return qrcode.SVG(text, l.T("QR code to scan with your application")) },
		"size":   func(n int64) string { return sizeText(l, n) },
		"limit":  func(u UsageLine) string { return limitText(l, u) },
		"source": func() string { return marque.SourceAddress },
		"commit": func() string { return marque.ShortCommit(s.commit) },
		// when writes a date of the contract (RFC 3339) as a reader wants it; a null is nothing.
		"when": func(v *string) string {
			if v == nil {
				return ""
			}
			// The core writes the time it read from its base, to the microsecond: the screen gives the second. A date that is not
			// RFC 3339 is shown as it came.
			if t, err := time.Parse(time.RFC3339, *v); err == nil {
				return t.UTC().Format("2006-01-02 15:04:05")
			}
			return strings.Replace(strings.TrimSuffix(*v, "Z"), "T", " ", 1)
		},
		"flat":  flat,
		"dayOf": dayOf,
		"ref":   func(s string) *string { return &s },
		"outcome": func(o string) string {
			if t, ok := moveOutcomes[o]; ok {
				return l.T(t)
			}
			return o
		},
		"deref": func(n *int) int { return *n },
		"under": func(prefix string, m map[string]any) []kv {
			out := flat(m)
			for i := range out {
				out[i].Key = prefix + "." + out[i].Key
			}
			return out
		},
	}
}

// Handler returns the routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(staticFS, "static")
	files := http.StripPrefix(s.prefix+"/static/", http.FileServerFS(static))
	mux.HandleFunc("GET "+s.prefix+"/static/logo.svg", marque.ServeFavicon)
	mux.Handle("GET "+s.prefix+"/static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	mux.HandleFunc("POST "+s.prefix+"/connexion/inscription", s.enrolFinish)
	mux.HandleFunc("POST "+s.prefix+"/deconnexion", s.require(s.signOut))
	mux.HandleFunc("GET "+s.prefix+"/preuve", s.require(s.proofPage))
	mux.HandleFunc("POST "+s.prefix+"/preuve", s.require(s.proof))
	mux.HandleFunc("GET "+s.prefix+"/{$}", s.require(s.homePage))
	s.routesTranche1(mux)
	s.routesLists(mux)
	s.routesConfirm(mux)
	s.routesDelegates(mux)
	return s.headers(s.withLanguage(mux))
}

func (s *Server) headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	})
}

// withLanguage gives each request the language its browser asks for.
func (s *Server) withLanguage(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l := i18n.Choose(append(i18n.AcceptLanguage(r.Header.Get("Accept-Language")), "en")...)
		next.ServeHTTP(w, r.WithContext(i18n.With(r.Context(), l)))
	})
}

func lang(r *http.Request) *i18n.Lang { return i18n.From(r.Context()) }

// clientAddr is the browser's address, which both sockets ask of each request: the proxy's X-Real-IP when it is trusted,
// else the peer's.
func (s *Server) clientAddr(r *http.Request) netip.Addr {
	if s.proxy {
		if a, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("X-Real-IP"))); err == nil {
			return a.Unmap()
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	return a.Unmap()
}

// ip is the address as the sockets are told it. A request that no address names (a Unix socket without a proxy) goes
// as the loopback: the sockets refuse a call without one.
func (s *Server) ip(r *http.Request) string {
	if a := s.clientAddr(r); a.IsValid() {
		return a.String()
	}
	return "127.0.0.1"
}

func randomID() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// onHTTPS says whether the browser reached the console over TLS: the connection's, or, behind the proxy that is trusted,
// what it says (X-Forwarded-Proto). Without it, a header from the browser does not make a cookie Secure or not.
func (s *Server) onHTTPS(r *http.Request) bool {
	return r.TLS != nil || (s.proxy && r.Header.Get("X-Forwarded-Proto") == "https")
}

// limitAddr is the address the limits of the sign-in count by: the browser's, or, when none is known, the loopback, the
// same everywhere the limiter is asked (Reserve, Release, Succeeded).
func (s *Server) limitAddr(r *http.Request) netip.Addr {
	if a := s.clientAddr(r); a.IsValid() {
		return a
	}
	return netip.MustParseAddr("127.0.0.1")
}

func (s *Server) setCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: cookieSession, Value: value, Path: s.prefix + "/", MaxAge: maxAge,
		HttpOnly: true, Secure: s.onHTTPS(r), SameSite: http.SameSiteStrictMode})
}

// lookup returns the live session of the request, or nil. An idle or too old session ends here.
func (s *Server) lookup(r *http.Request) *session {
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
		if se.token != "" {
			go s.endToken(se.token)
		}
		return nil
	}
	se.last = now
	return se
}

// endToken ends a token of the console at the core, whatever became of the session.
func (s *Server) endToken(token string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.core.Logout(ctx, "127.0.0.1", token); err != nil {
		s.log.Warn("token of the console not ended", "err", err)
	}
}

// visitor gives the session of the request, a new one when it has none: the sign-in page needs one for its CSRF token.
// It gives nil when the server holds as many sessions as it keeps and none of them can be let go.
func (s *Server) visitor(w http.ResponseWriter, r *http.Request) *session {
	if se := s.lookup(r); se != nil {
		return se
	}
	se := &session{id: randomID(), csrf: randomID(), created: s.now(), last: s.now(), addr: s.limitAddr(r).String()}
	s.mu.Lock()
	s.capVisitors(se.addr)
	if len(s.sessions) >= s.max {
		s.sweep()
	}
	if len(s.sessions) >= s.max {
		s.mu.Unlock()
		return nil
	}
	id := se.id
	s.sessions[id] = se
	s.mu.Unlock()
	s.setCookie(w, r, id, 0)
	return se
}

// capVisitors lets the oldest visitors of an address go when it keeps as many as it may: a visitor is a session that has
// not typed a password (no token, no step). The lock is held.
func (s *Server) capVisitors(addr string) {
	var mine []*session
	for _, se := range s.sessions {
		if se.addr == addr && se.token == "" && se.stage == "" {
			mine = append(mine, se)
		}
	}
	if len(mine) < s.perAddr {
		return
	}
	slices.SortFunc(mine, func(a, b *session) int { return a.last.Compare(b.last) })
	for _, se := range mine[:len(mine)-s.perAddr+1] {
		delete(s.sessions, se.id)
	}
}

// sweep lets go of what no one is using: the visitors that never typed a password for visitorAge, the steps that ended,
// the sessions past their idleness or their life. A session at its code or its set-up, within its step, stays: a flood of
// visitors cannot push an administrator out of his sign-in. The lock is held.
func (s *Server) sweep() {
	now := s.now()
	for id, se := range s.sessions {
		stepStands := se.stage != "" && now.Before(se.ends)
		switch {
		case se.token != "" && (now.Sub(se.last) > idleTimeout || now.Sub(se.created) > maxLifetime):
			delete(s.sessions, id)
			go s.endToken(se.token)
		case se.token == "" && !stepStands && now.Sub(se.last) > visitorAge:
			delete(s.sessions, id)
		}
	}
}

// rotate gives a session that just signed in a new identifier: what an attacker knew of the old one opens nothing.
func (s *Server) rotate(w http.ResponseWriter, r *http.Request, se *session) {
	id := randomID()
	s.mu.Lock()
	delete(s.sessions, se.id)
	se.id, se.csrf = id, randomID()
	s.sessions[id] = se
	s.mu.Unlock()
	s.setCookie(w, r, id, 0)
}

// checkCSRF says whether a form carries the session's token.
func (s *Server) checkCSRF(r *http.Request, se *session) bool {
	if se == nil {
		return false
	}
	s.mu.Lock()
	want := se.csrf
	s.mu.Unlock()
	got := r.PostFormValue("csrf")
	return len(got) == len(want) && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// signedIn says whether a session has its token. What rotate and the sign-in write is read under the same lock.
func (s *Server) signedIn(se *session) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return se.token != ""
}

// require lets a request through with its signed-in session, and sends the others to the sign-in page.
func (s *Server) require(h func(http.ResponseWriter, *http.Request, *session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		se := s.lookup(r)
		if se == nil || !s.signedIn(se) {
			http.Redirect(w, r, s.prefix+"/connexion", http.StatusSeeOther)
			return
		}
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
			if !s.checkCSRF(r, se) {
				http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
				return
			}
		}
		r, err := s.withMe(r, se)
		if err != nil {
			s.expired(w, r, se)
			return
		}
		h(w, r, se)
	}
}

// caller is who a gesture is for: the session's token, and the browser's address.
func (s *Server) caller(r *http.Request, se *session) Caller {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Caller{Token: se.token, IP: s.ip(r)}
}

// expired ends a session the core no longer knows (a refusal "token"): the administrator signs in again.
func (s *Server) expired(w http.ResponseWriter, r *http.Request, se *session) {
	s.mu.Lock()
	token := se.token
	delete(s.sessions, se.id)
	s.mu.Unlock()
	// The service has no token for it (a delegate's last domain closed, an account closed): the core may still have one.
	if token != "" {
		s.endToken(token)
	}
	s.setCookie(w, r, "", -1)
	http.Redirect(w, r, s.prefix+"/connexion", http.StatusSeeOther)
}

// view is what a template reads.
type view struct {
	L        *i18n.Lang
	Prefix   string
	CSRF     string
	Title    string
	Section  string
	Who      Identity
	Delegate bool // the caller administers some domains and not the server: the menu is shorter
	Factor   bool // the session's sign-in went through a second factor: a proof again asks its code too
	Flash    string
	Error    string
	Refresh  int // seconds after which the page reads itself again, 0: it does not
	Data     any
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, se *session, status int, name string, p view) {
	l := lang(r)
	p.L, p.Prefix = l, s.prefix
	p.Delegate = isDelegate(r)
	p.Title = l.T(p.Title)
	if p.Error != "" {
		p.Error = l.T(p.Error)
	}
	if se != nil {
		s.mu.Lock()
		p.CSRF, p.Who, p.Factor = se.csrf, se.who, se.factor
		p.Flash, se.flash = se.flash, ""
		s.mu.Unlock()
		// A message that starts with "!" is a problem, already in the language of the page.
		if strings.HasPrefix(p.Flash, "!") {
			p.Error, p.Flash = p.Flash[1:], ""
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.tpl.For(l).ExecuteTemplate(w, name, p); err != nil {
		s.log.Error("template", "name", name, "err", err)
	}
}

// sentence is what the administrator reads of a refusal or a failure: the sentence of the code, the rule of a weak
// password, or, for a socket that does not answer or an answer not understood, its own.
func sentence(l *i18n.Lang, err error) string {
	var rf *Refusal
	switch {
	case errors.As(err, &rf):
		if rf.Code == "weak" {
			return WeakText(l, rf.Rule, rf.N)
		}
		if t := RefusalText(rf.Code); t != "" {
			return l.T(t)
		}
		return l.Tf("The server refused (%d).", rf.Status)
	case errors.Is(err, errBackupRunning):
		return l.T(errBackupRunning.Error())
	case errors.Is(err, errLocalOnly):
		return l.T(errLocalOnly.Error())
	case errors.Is(err, ErrUnreachable):
		return l.T(ErrUnreachable.Error())
	case errors.Is(err, ErrVersion):
		return l.T(ErrVersion.Error())
	}
	return l.T(ErrBadAnswer.Error())
}

// kv is a line of a setting: a name, and what it holds.
type kv struct{ Key, Value string }

// flat lists the fields of a map the core gives as they come, nested ones by their path: the settings of the backups are
// the core's, and the console shows them without naming each.
func flat(m map[string]any) []kv {
	var out []kv
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		switch x := v.(type) {
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				walk(prefix+"."+k, x[k])
			}
		case nil:
			out = append(out, kv{strings.TrimPrefix(prefix, "."), ""})
		default:
			out = append(out, kv{strings.TrimPrefix(prefix, "."), fmt.Sprint(x)})
		}
	}
	walk("", m)
	return out
}
