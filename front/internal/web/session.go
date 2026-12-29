// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/fluid-ng/modules/front/internal/httpsec"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Session: the Zimbra token is kept in an HttpOnly cookie limited to the front's path, sealed by the
// front (httpsec.Seal) with its term, and presented to Zimbra on every call. require opens the seal
// before any handler: a cookie the front did not make, or past its term, leads to the login page,
// and nothing is computed for it. The front keeps no other state: with the same key file
// (-cle-session), it can be restarted, or several can be launched, without logging anyone out. The
// account is kept apart, for display only (initials, label): it serves no decision.

const (
	cookieSession = "front_session"
	cookieAccount = "front_compte"

	// cookieSecondFactor holds the token between the password and the code, for less time than
	// the server keeps it. It opens nothing without the code.
	cookieSecondFactor = "front_second_facteur"
	secondFactorAge    = 10 * 60

	// cookieView keeps how the list groups mail, « message » or « conversation », as the account
	// says (zimbraPrefGroupMailBy): read at login, written with the setting. A display choice, it
	// decides nothing else.
	cookieView = "front_vue"

	// cookieAfter keeps what opens after a deletion or a move (zimbraPrefMailSelectAfterDelete),
	// as cookieView keeps the grouping: read at login, written with the setting, a display choice.
	cookieAfter = "front_apres"

	// cookieOrder keeps the order of a conversation's messages, « recent » first or « ancien »
	// (zimbraPrefConversationOrder), likewise.
	cookieOrder = "front_ordre"

	// cookieAbsence says, once, that the reminder of the automatic reply is due
	// (mail.Info.AbsenceReminderDue): set at login, read and erased by the first page of the mail.
	// « rappel », or « arret » when the class of service no longer offers the reply, whose stop is
	// then all that is offered. The banner's choices are checked by their own handler.
	cookieAbsence = "front_rappel_absence"
)

// sessionTerm is how long a session's seal is good when Zimbra's token does not say: the default of
// zimbraAuthTokenLifetime. Zimbra still judges its token on every call.
const sessionTerm = 48 * time.Hour

// newSessionKey draws the key of a server started without -cle-session; the tests fix it.
var newSessionKey = httpsec.NewKey

// UseSessionKeys takes the keys of the session's seal: the current one, then the previous one.
func (s *Server) UseSessionKeys(keys ...[]byte) error {
	seal, err := httpsec.NewSeal(keys...)
	if err != nil {
		return err
	}
	s.seal = seal
	return nil
}

// sealSession seals Zimbra's token with its term: the one Zimbra wrote in it, or sessionTerm.
func (s *Server) sealSession(token string) string {
	term := s.now().Add(sessionTerm)
	if t, ok := s.auth.(interface {
		TokenExpiry(string) (time.Time, bool)
	}); ok {
		if e, ok := t.TokenExpiry(token); ok && e.After(s.now()) {
			term = e
		}
	}
	plain := binary.BigEndian.AppendUint64(nil, uint64(term.Unix()))
	return s.seal.Seal(cookieSession, append(plain, token...))
}

// sessionToken opens the session's seal: Zimbra's token, if the front sealed it and its term has
// not come.
func (s *Server) sessionToken(r *http.Request) (string, bool) {
	c, err := r.Cookie(cookieSession)
	if err != nil || c.Value == "" {
		return "", false
	}
	plain, err := s.seal.Open(cookieSession, c.Value)
	if err != nil || len(plain) <= 8 {
		return "", false
	}
	if term := time.Unix(int64(binary.BigEndian.Uint64(plain)), 0); !s.now().Before(term) {
		return "", false
	}
	return string(plain[8:]), true
}

func (s *Server) setSession(w http.ResponseWriter, r *http.Request, token string) {
	s.setCookie(w, r, cookieSession, s.sealSession(token), 0)
}

// onHTTPS tells whether the browser speaks HTTPS, directly or behind Zimbra's proxy.
func onHTTPS(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}

func (s *Server) setCookie(w http.ResponseWriter, r *http.Request, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: s.prefix + "/", MaxAge: maxAge,
		HttpOnly: true, Secure: onHTTPS(r), SameSite: http.SameSiteLaxMode})
}

func (s *Server) eraseSession(w http.ResponseWriter, r *http.Request) {
	if _, err := r.Cookie(cookieZimbra); err == nil {
		s.setZimbraCookie(w, r, "", -1) // Classic's, handed by /classique: the same session ends
	}
	s.setCookie(w, r, cookieSession, "", -1)
	s.setCookie(w, r, cookieAccount, "", -1)
	s.setCookie(w, r, cookieSecondFactor, "", -1)
	s.setCookie(w, r, cookieView, "", -1)
	s.dropFront(w, r)
	s.tellKeys(w, r, false)
	s.dropPasswordReset(w, r)
	s.dropGrantSecond(w, r)
}

// dropPasswordReset forgets the token of an expired password, if this browser holds one: a cookie
// set for nothing would only make a header longer.
func (s *Server) dropPasswordReset(w http.ResponseWriter, r *http.Request) {
	if _, err := r.Cookie(cookiePasswordReset); err == nil {
		s.setCookie(w, r, cookiePasswordReset, "", -1)
	}
}

// keepView remembers how the list groups mail, for the requests to come.
func (s *Server) keepView(w http.ResponseWriter, r *http.Request, byMessage bool) {
	v := "conversation"
	if byMessage {
		v = "message"
	}
	s.setCookie(w, r, cookieView, v, 0)
}

func (s *Server) keepAfter(w http.ResponseWriter, r *http.Request, rule string) {
	s.setCookie(w, r, cookieAfter, mail.ReadAfterDelete(rule), 0)
}

// afterKept says what opens after a deletion for this browser, and whether it knows: unknown, the
// server's default.
func afterKept(r *http.Request) (string, bool) {
	c, err := r.Cookie(cookieAfter)
	if err != nil {
		return mail.SelectNext, false
	}
	return mail.ReadAfterDelete(c.Value), true
}

func (s *Server) keepOrder(w http.ResponseWriter, r *http.Request, newest bool) {
	s.setCookie(w, r, cookieOrder, map[bool]string{true: "recent", false: "ancien"}[newest], 0)
}

// orderKept says whether a conversation shows its most recent message first for this browser, and
// whether it knows: unknown, as the server's default.
func orderKept(r *http.Request) (bool, bool) {
	c, err := r.Cookie(cookieOrder)
	if err != nil {
		return true, false
	}
	return c.Value != "ancien", true
}

// viewKept says whether the list groups mail by message for this browser, and whether it knows.
func viewKept(r *http.Request) (byMessage, known bool) {
	c, err := r.Cookie(cookieView)
	if err != nil {
		return false, false
	}
	return c.Value == "message", true
}

// require lets through a request whose session the front sealed and whose term has not come, and
// sends the others to the login page, before anything is read of them. Then it reads the form,
// within the route's bound (limitForms). Without an authenticated source (demo), everything passes.
func (s *Server) require(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		byMessage, _ := viewKept(r)
		newest, _ := orderKept(r)
		front, _ := frontKept(r)
		ctx := withFront(mail.WithNewestFirst(mail.WithMessages(r.Context(), byMessage), newest), front)
		if s.auth != nil {
			token, ok := s.sessionToken(r)
			if !ok {
				s.toSignIn(w, r)
				return
			}
			ctx = mail.WithToken(ctx, token)
		}
		// A source without sessions (the demo) may still have a language of its own.
		ctx = s.accountLanguage(ctx, r)
		if refusal := s.tabRefusal(r); refusal != "" {
			http.Error(w, refusal, http.StatusForbidden)
			return
		}
		// The front's own settings, from the mailbox when the session has no copy of them, whatever
		// the request: the composer and « Archiver » need them too. The mail's page keeps the copy
		// (box): an image or a body sets no cookie.
		if _, known := frontKept(r); !known {
			if p, err := s.store.FrontPrefs(ctx); err == nil {
				ctx = context.WithValue(withFront(ctx, p), frontReadKey{}, true)
			}
		}
		if pool, ok := r.Context().Value(rawKey{}).(*holds); ok {
			key := s.accountKey(mail.Token(ctx))
			if !pool.take(key) {
				http.Error(w, lang(r).T("Too many sendings in progress for this account: try again when they are finished."), http.StatusTooManyRequests)
				return
			}
			defer pool.give(key)
		}
		if !s.readForm(w, r) {
			return
		}
		h(w, r.WithContext(ctx))
	}
}

// strictTab says whether the account an open page carries is demanded of every request of the
// interface that writes. True in service; the package's own tests, which build their requests by
// hand, put it down, and the tests of the rule put it back.
var strictTab = true

// tabAccount is the identifier of the account of the session, which a page carries (data-compte)
// and sends back with each request of the interface (X-Front-Compte): the account the server wrote
// in the sealed token, so that an address typed another way, in capitals or by an alias, is still the
// same account. Where the source cannot read it (the demonstration, the tests), the account's name,
// in lower case.
func (s *Server) tabAccount(r *http.Request) string {
	if s.auth != nil {
		if token, ok := s.sessionToken(r); ok {
			if id, ok := s.tokenAccount(token); ok && id != "" {
				return id
			}
		}
	}
	return strings.ToLower(strings.TrimSpace(s.account(r)))
}

// tabRefusal says why a request of the interface is not for this session's account, "" when it is.
// A page of another account, or of a version that did not carry the account yet, never writes with
// the session of the account now signed in; what only reads is let through without it.
func (s *Server) tabRefusal(r *http.Request) string {
	l := lang(r)
	if !strictTab || !scripted(r) {
		return ""
	}
	writes := r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
	sent, present := r.Header["X-Front-Compte"]
	switch {
	case !present && writes:
		return l.T("This page comes from a previous version: reload it.")
	case present && sent[0] != s.tabAccount(r):
		return l.T("Another account is signed in in this browser: sign in again with this one.")
	}
	return ""
}

// token answers the page's renewal after a refusal: the CSRF token and the account of the session,
// as JSON, never kept. 401, without redirection, when there is no session: the page says so.
func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.auth != nil {
		if _, ok := s.sessionToken(r); !ok {
			http.Error(w, lang(r).T("session expired"), http.StatusUnauthorized)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"compte": s.tabAccount(r), "jeton": tokenCSRF(w, r)})
}

// toSignIn redirects to the login page: by HX-Redirect for htmx (which would otherwise slip the
// login page into a panel), by an ordinary redirect otherwise, with the requested page to come back
// to afterwards.
func (s *Server) toSignIn(w http.ResponseWriter, r *http.Request) {
	if _, err := r.Cookie(cookieSession); err == nil {
		s.eraseSession(w, r)
	}
	target := s.prefix + "/connexion"
	if r.Method == http.MethodGet && r.Header.Get("HX-Request") != "true" && r.URL.Path != s.prefix+"/" {
		target += "?suite=" + url.QueryEscape(r.URL.RequestURI())
	}
	// The interface's own requests (htmx, the composer's fetch) get the refusal itself: a redirect
	// they would follow, and take the login page for the answer.
	if scripted(r) {
		w.Header().Set("HX-Redirect", target)
		http.Error(w, lang(r).T("session expired"), http.StatusUnauthorized)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// continued returns the page to come back to after login: a path of the front, never another origin
// (« //ailleurs.fr », « /\ailleurs.fr »…).
func (s *Server) continued(v string) string {
	if !strings.HasPrefix(v, s.prefix+"/") || strings.HasPrefix(v, "//") || strings.ContainsRune(v, '\\') || strings.ContainsFunc(v, unicode.IsControl) {
		return s.prefix + "/"
	}
	return v
}

// SignInView is what the login page template receives.
type SignInView struct {
	CSRF      string
	Continued string
	Account   string
	Error     string
	Code      bool // the password is right, the code remains
	Notice    string

	Reset *PasswordFields // the password is right, but must change first

	Client string // the webmail picked on the page: mail.ClientNew, mail.ClientClassic, or "" as last time

	CanTrust bool // the account may skip the code on this browser
	Trusting bool // and the person asked for it

	Enrol   *Enrolment // the account must activate the second factor first
	Scratch []string   // it just did: the one-time codes, shown this once
}

func (s *Server) signIn(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil {
		http.Redirect(w, r, s.prefix+"/", http.StatusSeeOther)
		return
	}
	v := SignInView{CSRF: tokenCSRF(w, r), Continued: s.continued(r.URL.Query().Get("suite"))}
	if r.Method != http.MethodPost {
		s.render(w, r, "connexion", v)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if !verifyCSRF(r) {
		refuseCSRF(w, r)
		return
	}
	v.Account = strings.TrimSpace(r.PostFormValue("compte"))
	v.Client = mail.ClientOf(r.PostFormValue("client"))
	v.Continued = s.continued(r.PostFormValue("suite"))
	password := r.PostFormValue("motdepasse")
	if v.Account == "" || password == "" {
		v.Error = lang(r).T("Give your address and your password.")
		w.WriteHeader(http.StatusBadRequest)
		s.render(w, r, "connexion", v)
		return
	}
	addr := s.clientAddr(r)
	if s.tooManyAttempts(w, r, addr, &v) {
		return
	}
	token, err := s.auth.Login(r.Context(), v.Account, password, s.trustedDevice(r, v.Account))
	s.afterLogin(w, r, addr, &v, password, token, err)
}

// afterLogin follows what Login answered: a session, or the step that remains before one.
func (s *Server) afterLogin(w http.ResponseWriter, r *http.Request, addr netip.Addr, v *SignInView, password, token string, err error) {
	var second *mail.SecondFactor
	var reset *mail.PasswordReset
	switch {
	case errors.As(err, &second):
		// Each code takes an attempt of its own: this one tested a right password.
		s.logins.Release(addr, s.limitName(v.Account))
		s.setCookie(w, r, cookieSecondFactor, second.Token, secondFactorAge)
		v.Code, v.CanTrust = true, second.CanTrust
		s.render(w, r, "connexion", *v)
		return
	case errors.As(err, &reset):
		// The password was right, but must change. The form asks for it again, as the server
		// checks it once more: nothing keeps it in between.
		s.logins.Release(addr, s.limitName(v.Account))
		s.setCookie(w, r, cookiePasswordReset, reset.Token, resetAge(reset.Lifetime))
		v.Reset = &PasswordFields{Account: v.Account}
		s.render(w, r, "connexion", *v)
		return
	case errors.Is(err, mail.ErrCredentials):
		s.log.Info("sign-in refused", "account", v.Account, "ip", addr.String())
		v.Error = lang(r).T("Address or password incorrect.")
		w.WriteHeader(http.StatusUnauthorized)
		s.render(w, r, "connexion", *v)
		return
	case errors.Is(err, mail.ErrAddressSuspended):
		// The filter of failed sign-ins refused the address before any password was read: the attempt is given back, and the
		// person is told to wait, as it is neither a wrong password nor a server that is down.
		s.releaseIfUnsent(r, addr, v.Account, err)
		s.log.Warn("sign-in refused by the filter of failed sign-ins", "account", v.Account, "ip", addr.String())
		v.Error = lang(r).T(addressSuspended)
		w.WriteHeader(http.StatusServiceUnavailable)
		s.render(w, r, "connexion", *v)
		return
	case errors.Is(err, mail.ErrPasswordExpired):
		s.loginForbidden(w, r, addr, v, lang(r).T(passwordToChange))
		return
	case errors.Is(err, mail.ErrTwoFactorSetup):
		s.enrolAtLogin(w, r, addr, v, password)
		return
	case err != nil:
		s.serverUnreachable(w, r, addr, v, err)
		return
	}
	s.openSession(w, r, addr, *v, token)
}

// secondFactor reads the code of an account that asks for one. The password is behind us: what
// proves it is the token in the cookie, which the server ties to the account.
func (s *Server) secondFactor(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil {
		http.Redirect(w, r, s.prefix+"/", http.StatusSeeOther)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if !verifyCSRF(r) {
		refuseCSRF(w, r)
		return
	}
	v := SignInView{CSRF: tokenCSRF(w, r), Continued: s.continued(r.PostFormValue("suite")),
		Account: strings.TrimSpace(r.PostFormValue("compte")), Client: mail.ClientOf(r.PostFormValue("client"))}
	provisional, err := r.Cookie(cookieSecondFactor)
	if err != nil || provisional.Value == "" || v.Account == "" {
		s.secondFactorExpired(w, r, &v)
		return
	}
	v.Code = true
	v.CanTrust = r.PostFormValue("peut-confier") == "1"
	v.Trusting = v.CanTrust && r.PostFormValue("confiance") == "1"
	code := oneCode(r)
	if code == "" {
		v.Error = lang(r).T("Give the code.")
		w.WriteHeader(http.StatusBadRequest)
		s.render(w, r, "connexion", v)
		return
	}
	addr := s.clientAddr(r)
	if s.tooManyAttempts(w, r, addr, &v) {
		return
	}
	token, device, err := s.auth.LoginCode(r.Context(), v.Account, provisional.Value, code, v.Trusting)
	switch {
	case errors.Is(err, mail.ErrCredentials):
		s.log.Info("code refused", "account", v.Account, "ip", addr.String())
		v.Error = lang(r).T(wrongCode)
		w.WriteHeader(http.StatusUnauthorized)
		s.render(w, r, "connexion", v)
		return
	case errors.Is(err, mail.ErrTooManyCodes):
		s.log.Info("code blocked", "account", v.Account, "ip", addr.String())
		v.Error = lang(r).T("Too many wrong codes. Try again in a few minutes.")
		w.WriteHeader(http.StatusTooManyRequests)
		s.render(w, r, "connexion", v)
		return
	case errors.Is(err, mail.ErrSession):
		s.logins.Release(addr, s.limitName(v.Account))
		s.secondFactorExpired(w, r, &v)
		return
	case errors.Is(err, mail.ErrPasswordExpired):
		v.Code = false
		s.loginForbidden(w, r, addr, &v, lang(r).T(passwordToChange))
		return
	case err != nil:
		s.serverUnreachable(w, r, addr, &v, err)
		return
	}
	s.rememberDevice(w, r, v.Account, device)
	s.openSession(w, r, addr, v, token)
}

var addressSuspended = i18n.Mark("Too many failed sign-ins from your address. Try again in a quarter of an hour.")

var passwordToChange = i18n.Mark("Your password must be changed. Do it in the old interface, then come back here.")

// secondFactorExpired goes back to the password, the only thing that gives a new token.
func (s *Server) secondFactorExpired(w http.ResponseWriter, r *http.Request, v *SignInView) {
	s.setCookie(w, r, cookieSecondFactor, "", -1)
	v.Code = false
	v.Error = lang(r).T("This request has expired. Sign in again.")
	w.WriteHeader(http.StatusUnauthorized)
	s.render(w, r, "connexion", *v)
}

func (s *Server) loginForbidden(w http.ResponseWriter, r *http.Request, addr netip.Addr, v *SignInView, message string) {
	s.logins.Release(addr, s.limitName(v.Account))
	v.Error = lang(r).Say(message)
	w.WriteHeader(http.StatusForbidden)
	s.render(w, r, "connexion", *v)
}

// tooManyAttempts takes one attempt from the limiter, or answers that none is left.
func (s *Server) tooManyAttempts(w http.ResponseWriter, r *http.Request, addr netip.Addr, v *SignInView) bool {
	wait := s.logins.Reserve(addr, s.limitName(v.Account))
	if wait <= 0 {
		return false
	}
	s.log.Warn("sign-in blocked", "account", v.Account, "ip", addr.String())
	w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
	v.Error = tooManyTries(lang(r), wait)
	w.WriteHeader(http.StatusTooManyRequests)
	s.render(w, r, "connexion", *v)
	return true
}

func tooManyTries(l *i18n.Lang, wait time.Duration) string {
	if minutes := int(wait.Minutes()) + 1; minutes > 1 {
		return l.Tf("Too many attempts. Try again in %d minutes.", minutes)
	}
	return l.T("Too many attempts. Try again in 1 minute.")
}

func (s *Server) serverUnreachable(w http.ResponseWriter, r *http.Request, addr netip.Addr, v *SignInView, err error) {
	s.releaseIfUnsent(r, addr, v.Account, err)
	s.log.Warn("sign-in failed", "account", v.Account, "err", err)
	v.Error = lang(r).T("The mail server does not answer. Try again in a moment.")
	w.Header().Set("Retry-After", "5")
	w.WriteHeader(http.StatusServiceUnavailable) // RFC 9110, 15.6.4: the server is not there, which a 502 (a bad answer from upstream) does not say
	s.render(w, r, "connexion", *v)
}

// releaseIfUnsent gives an attempt back only when the call never reached the mail server
// (mail.ErrUnreached) and the browser is still there. Any other failure, the server may have
// judged the password or the code: a client that leaves while it answers keeps its attempt counted.
func (s *Server) releaseIfUnsent(r *http.Request, addr netip.Addr, account string, err error) {
	if r.Context().Err() == nil && errors.Is(err, mail.ErrUnreached) {
		s.logins.Release(addr, s.limitName(account))
	}
}

// openSession ends a login. Session cookies (no expiry date): closing the browser logs out, and
// Zimbra keeps control of the token's lifetime anyway. New CSRF token: the one from before the
// login is no longer good.
func (s *Server) openSession(w http.ResponseWriter, r *http.Request, addr netip.Addr, v SignInView, token string) {
	s.startSession(w, r, addr, v.Account, token)
	http.Redirect(w, r, s.afterSignIn(r, token, v), http.StatusSeeOther)
}

// afterSignIn is where a login leads: the webmail the account chose, the one picked on the page
// first, which the account then keeps. Never chosen, this one. Classic opens through
// /classique, which hands it the session (classique.go).
func (s *Server) afterSignIn(r *http.Request, token string, v SignInView) string {
	if s.classic == "" {
		return v.Continued
	}
	ctx := mail.WithToken(r.Context(), token)
	choice := v.Client
	if choice == "" {
		c, err := s.store.ClientChoice(ctx)
		if err != nil {
			s.log.Warn("webmail choice: read", "err", err)
		}
		choice = c
	} else if err := s.store.WriteClientChoice(ctx, choice); err != nil {
		s.log.Warn("webmail choice: write", "err", err)
	}
	if choice == mail.ClientClassic {
		return s.prefix + "/classique"
	}
	return v.Continued
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, addr netip.Addr, account, token string) {
	s.logins.Succeeded(addr, s.limitName(account))
	s.setCookie(w, r, cookieSecondFactor, "", -1)
	s.dropPasswordReset(w, r)
	s.setSession(w, r, token)
	s.learnName(account, token)
	s.setCookie(w, r, cookieAccount, account, 0)
	// The view is the account's: another one may have used this browser before.
	if info, err := s.store.Info(mail.WithToken(r.Context(), token)); err == nil {
		s.keepView(w, r, info.ByMessage)
		s.keepAfter(w, r, info.AfterDelete)
		s.keepOrder(w, r, info.NewestFirst)
		s.dropFront(w, r) // another account may have had this browser: its first page reads them
		if info.AbsenceReminderDue(s.now()) {
			kind := map[bool]string{true: "rappel", false: "arret"}[info.AbsenceOffered]
			if kind == "rappel" && s.plainAbsence() {
				kind = "simple" // no reminder to turn off: the source keeps none
			}
			s.setCookie(w, r, cookieAbsence, kind, 0)
		} else {
			s.setCookie(w, r, cookieAbsence, "", -1)
		}
	} else {
		s.setCookie(w, r, cookieView, "", -1)
		s.setCookie(w, r, cookieAfter, "", -1)
		s.setCookie(w, r, cookieOrder, "", -1)
		s.setCookie(w, r, cookieAbsence, "", -1)
	}
	newCSRF(w, r)
}

func (s *Server) signOut(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		refuseCSRF(w, r)
		return
	}
	if s.auth != nil {
		if token, ok := s.sessionToken(r); ok {
			if err := s.auth.Logout(r.Context(), token); err != nil {
				s.log.Warn("server-side sign-out failed", "err", err)
			}
		}
	}
	s.eraseSession(w, r)
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", s.prefix+"/connexion")
		return
	}
	http.Redirect(w, r, s.prefix+"/connexion", http.StatusSeeOther)
}

// account returns the address displayed in the bar: the session's, or that of the demo account.
func (s *Server) account(r *http.Request) string {
	if s.auth == nil {
		if m, ok := s.store.(interface{ Me() string }); ok {
			return m.Me()
		}
		return ""
	}
	if c, err := r.Cookie(cookieAccount); err == nil {
		return c.Value
	}
	return ""
}

// initialsAccount : « camille.bernard@exemple.fr » → « CB ».
func initialsAccount(address string) string {
	local, _, _ := strings.Cut(address, "@")
	words := strings.FieldsFunc(local, func(r rune) bool { return r == '.' || r == '-' || r == '_' })
	var r []rune
	switch {
	case len(words) >= 2:
		r = []rune{[]rune(words[0])[0], []rune(words[len(words)-1])[0]}
	case len(words) == 1:
		r = []rune(words[0])
		r = r[:min(2, len(r))]
	}
	return strings.ToUpper(string(r))
}
