package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Session: the Zimbra token is kept in an HttpOnly cookie limited to the front's path, and
// presented to Zimbra on every call. The front therefore keeps no state: it can be restarted or
// several can be launched without logging anyone out. The account is kept apart, for display only
// (initials, label): it serves no decision.

const (
	cookieSession = "front_session"
	cookieAccount = "front_compte"

	// cookieSecondFactor holds the token between the password and the code, for less time than
	// the server keeps it. It opens nothing without the code.
	cookieSecondFactor = "front_second_facteur"
	secondFactorAge    = 10 * 60
)

// onHTTPS tells whether the browser speaks HTTPS, directly or behind Zimbra's proxy.
func onHTTPS(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}

func (s *Server) setCookie(w http.ResponseWriter, r *http.Request, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: s.prefix + "/", MaxAge: maxAge,
		HttpOnly: true, Secure: onHTTPS(r), SameSite: http.SameSiteLaxMode})
}

func (s *Server) eraseSession(w http.ResponseWriter, r *http.Request) {
	s.setCookie(w, r, cookieSession, "", -1)
	s.setCookie(w, r, cookieAccount, "", -1)
	s.setCookie(w, r, cookieSecondFactor, "", -1)
}

// require lets through a request that presents a session, and sends the others to the login page.
// Without an authenticated source (demo), everything passes.
func (s *Server) require(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.auth == nil {
			h(w, r)
			return
		}
		c, err := r.Cookie(cookieSession)
		if err != nil || c.Value == "" {
			s.toSignIn(w, r)
			return
		}
		h(w, r.WithContext(mail.WithToken(r.Context(), c.Value)))
	}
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
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", target)
		http.Error(w, "session expirée", http.StatusUnauthorized)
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
		s.render(w, "connexion", v)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	v.Account = strings.TrimSpace(r.PostFormValue("compte"))
	v.Continued = s.continued(r.PostFormValue("suite"))
	password := r.PostFormValue("motdepasse")
	if v.Account == "" || password == "" {
		v.Error = "Indiquez votre adresse et votre mot de passe."
		w.WriteHeader(http.StatusBadRequest)
		s.render(w, "connexion", v)
		return
	}
	addr := s.clientAddr(r)
	if s.tooManyAttempts(w, r, addr, &v) {
		return
	}
	token, err := s.auth.Login(r.Context(), v.Account, password, s.trustedDevice(r, v.Account))
	var second *mail.SecondFactor
	switch {
	case errors.As(err, &second):
		// Each code takes an attempt of its own: this one tested a right password.
		s.logins.release(addr, v.Account)
		s.setCookie(w, r, cookieSecondFactor, second.Token, secondFactorAge)
		v.Code, v.CanTrust = true, second.CanTrust
		s.render(w, "connexion", v)
		return
	case errors.Is(err, mail.ErrCredentials):
		s.log.Info("connexion refusée", "compte", v.Account, "ip", addr.String())
		v.Error = "Adresse ou mot de passe incorrect."
		w.WriteHeader(http.StatusUnauthorized)
		s.render(w, "connexion", v)
		return
	case errors.Is(err, mail.ErrPasswordExpired):
		s.loginForbidden(w, addr, &v, passwordToChange)
		return
	case errors.Is(err, mail.ErrTwoFactorSetup):
		s.enrolAtLogin(w, r, addr, &v, password)
		return
	case err != nil:
		s.serverUnreachable(w, r, addr, &v, err)
		return
	}
	s.openSession(w, r, addr, v, token)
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
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	v := SignInView{CSRF: tokenCSRF(w, r), Continued: s.continued(r.PostFormValue("suite")),
		Account: strings.TrimSpace(r.PostFormValue("compte"))}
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
		v.Error = "Indiquez le code."
		w.WriteHeader(http.StatusBadRequest)
		s.render(w, "connexion", v)
		return
	}
	addr := s.clientAddr(r)
	if s.tooManyAttempts(w, r, addr, &v) {
		return
	}
	token, device, err := s.auth.LoginCode(r.Context(), v.Account, provisional.Value, code, v.Trusting)
	switch {
	case errors.Is(err, mail.ErrCredentials):
		s.log.Info("code refusé", "compte", v.Account, "ip", addr.String())
		v.Error = wrongCode
		w.WriteHeader(http.StatusUnauthorized)
		s.render(w, "connexion", v)
		return
	case errors.Is(err, mail.ErrSession):
		s.logins.release(addr, v.Account)
		s.secondFactorExpired(w, r, &v)
		return
	case errors.Is(err, mail.ErrPasswordExpired):
		v.Code = false
		s.loginForbidden(w, addr, &v, passwordToChange)
		return
	case err != nil:
		s.serverUnreachable(w, r, addr, &v, err)
		return
	}
	s.rememberDevice(w, r, v.Account, device)
	s.openSession(w, r, addr, v, token)
}

const passwordToChange = "Votre mot de passe doit être changé. Faites-le dans l’ancienne interface, puis revenez ici."

// secondFactorExpired goes back to the password, the only thing that gives a new token.
func (s *Server) secondFactorExpired(w http.ResponseWriter, r *http.Request, v *SignInView) {
	s.setCookie(w, r, cookieSecondFactor, "", -1)
	v.Code = false
	v.Error = "Cette demande a expiré. Reconnectez-vous."
	w.WriteHeader(http.StatusUnauthorized)
	s.render(w, "connexion", *v)
}

func (s *Server) loginForbidden(w http.ResponseWriter, addr netip.Addr, v *SignInView, message string) {
	s.logins.release(addr, v.Account)
	v.Error = message
	w.WriteHeader(http.StatusForbidden)
	s.render(w, "connexion", *v)
}

// tooManyAttempts takes one attempt from the limiter, or answers that none is left.
func (s *Server) tooManyAttempts(w http.ResponseWriter, r *http.Request, addr netip.Addr, v *SignInView) bool {
	wait := s.logins.reserve(addr, v.Account)
	if wait <= 0 {
		return false
	}
	s.log.Warn("connexion bloquée", "compte", v.Account, "ip", addr.String())
	w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
	v.Error = tooManyTries(wait)
	w.WriteHeader(http.StatusTooManyRequests)
	s.render(w, "connexion", *v)
	return true
}

func tooManyTries(wait time.Duration) string {
	if minutes := int(wait.Minutes()) + 1; minutes > 1 {
		return fmt.Sprintf("Trop d'essais. Réessayez dans %d minutes.", minutes)
	}
	return "Trop d'essais. Réessayez dans 1 minute."
}

func (s *Server) serverUnreachable(w http.ResponseWriter, r *http.Request, addr netip.Addr, v *SignInView, err error) {
	s.logins.release(addr, v.Account)
	s.log.Warn("connexion impossible", "compte", v.Account, "err", err)
	v.Error = "Le serveur de messagerie ne répond pas. Réessayez dans un instant."
	w.WriteHeader(http.StatusBadGateway)
	s.render(w, "connexion", *v)
}

// openSession ends a login. Session cookies (no expiry date): closing the browser logs out, and
// Zimbra keeps control of the token's lifetime anyway. New CSRF token: the one from before the
// login is no longer good.
func (s *Server) openSession(w http.ResponseWriter, r *http.Request, addr netip.Addr, v SignInView, token string) {
	s.startSession(w, r, addr, v.Account, token)
	http.Redirect(w, r, v.Continued, http.StatusSeeOther)
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, addr netip.Addr, account, token string) {
	s.logins.succeeded(addr, account)
	s.setCookie(w, r, cookieSecondFactor, "", -1)
	s.setCookie(w, r, cookieSession, token, 0)
	s.setCookie(w, r, cookieAccount, account, 0)
	newCSRF(w, r)
}

func (s *Server) signOut(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	if s.auth != nil {
		if c, err := r.Cookie(cookieSession); err == nil && c.Value != "" {
			if err := s.auth.Logout(r.Context(), c.Value); err != nil {
				s.log.Warn("déconnexion côté serveur impossible", "err", err)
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
