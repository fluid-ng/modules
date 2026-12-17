// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"rsc.io/qr"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

const (
	cookieDevice = "front_appareil"

	// Used when the server does not say how long it trusts a device. It is Zimbra's default.
	defaultTrust = 30 * 24 * time.Hour
	// Well above any lifetime a server sets, so that a wrong value cannot pin a cookie for years.
	longestTrust = 366 * 24 * time.Hour

	maxAppName = 64
)

// What the sign-in and the security pages say of a password or a code that fails: keys, translated where shown.
var (
	wrongPassword = i18n.Mark("Wrong password.")
	wrongCode     = i18n.Mark("This code is not valid. Check it, or wait for the next one.")
	// Only the password gives a new token, and a new secret with it, which the application must
	// load again. A wrong code does not get there: the token survives it.
	activationSpent = i18n.Mark("This activation is no longer valid. Enter your password again, then scan the new QR code in place of the old one.")
)

// encodeDevice keeps the account with the token: a browser used by two people must not present
// the trust of one to log the other in.
func encodeDevice(account string, d mail.Device) string {
	e := base64.RawURLEncoding
	return e.EncodeToString([]byte(account)) + "." + e.EncodeToString([]byte(d.ID)) + "." + e.EncodeToString([]byte(d.Token))
}

func decodeDevice(value, account string) mail.Device {
	parts := strings.Split(value, ".")
	if len(parts) != 3 {
		return mail.Device{}
	}
	var fields [3]string
	for i, part := range parts {
		raw, err := base64.RawURLEncoding.DecodeString(part)
		if err != nil {
			return mail.Device{}
		}
		fields[i] = string(raw)
	}
	if !strings.EqualFold(fields[0], account) {
		return mail.Device{}
	}
	return mail.Device{ID: fields[1], Token: fields[2]}
}

func (s *Server) trustedDevice(r *http.Request, account string) mail.Device {
	c, err := r.Cookie(cookieDevice)
	if err != nil {
		return mail.Device{}
	}
	return decodeDevice(c.Value, account)
}

func (s *Server) rememberDevice(w http.ResponseWriter, r *http.Request, account string, d mail.Device) {
	if d.Token == "" {
		return
	}
	lifetime := d.Lifetime
	if lifetime <= 0 || lifetime > longestTrust {
		lifetime = defaultTrust
	}
	s.setCookie(w, r, cookieDevice, encodeDevice(account, d), int(lifetime.Seconds()))
}

// Enrolment is what a person loads in their application.
type Enrolment struct {
	Secret string
	QR     template.HTML
}

// otpauthURI is the address authenticator applications read from a QR code. The server decides
// the digits and the period, and its defaults are those the format assumes.
func otpauthURI(account, secret string) string {
	issuer := "Fluid-NG"
	if _, domain, ok := strings.Cut(account, "@"); ok && domain != "" {
		issuer = domain
	}
	query := url.Values{"secret": {secret}, "issuer": {issuer}}
	return "otpauth://totp/" + url.PathEscape(issuer+":"+account) + "?" + query.Encode()
}

// qrCode draws text as inline SVG, label its accessible name, at that level of error correction.
// The secret stays in the page: no image request carries it.
func qrCode(text, label string, level qr.Level) template.HTML {
	code, err := qr.Encode(text, level)
	if err != nil {
		return ""
	}
	var path strings.Builder
	for y := range code.Size {
		for x := 0; x < code.Size; x++ {
			if !code.Black(x, y) {
				continue
			}
			start := x
			for x+1 < code.Size && code.Black(x+1, y) {
				x++
			}
			fmt.Fprintf(&path, "M%d %dh%dv1h-%dz", start, y, x-start+1, x-start+1)
		}
	}
	box := code.Size + 8 // the blank margin readers need
	return template.HTML(fmt.Sprintf(`<svg class="qr" viewBox="-4 -4 %d %d" role="img" aria-label="%s" shape-rendering="crispEdges"><path d="%s"/></svg>`,
		box, box, template.HTMLEscapeString(label), path.String()))
}

func enrolment(l *i18n.Lang, account, secret string) *Enrolment {
	return &Enrolment{Secret: secret, QR: qrCode(otpauthURI(account, secret), l.T("QR code to scan with your application"), qr.M)}
}

// oneCode reads a code, which applications show in groups.
func oneCode(r *http.Request) string {
	return strings.Join(strings.Fields(r.PostFormValue("code")), "")
}

// SecurityView is the content of the section.
type SecurityView struct {
	ChangePassword bool // the account may change its password here
	TwoFactor      mail.TwoFactor
	Codes          int
	Devices        mail.TrustedDevices
	Apps           []AppPasswordRow // the mail clients': those of the gateway are in Connected
	Connected      *ConnectedView   // the applications connected to the mailbox (connectees.go); nil: no card
}

// AppPasswordRow is one line of the mail clients.
type AppPasswordRow struct {
	Name, Created, LastUsed string
}

func (s *Server) securityView(r *http.Request, csrf string) (SecurityView, error) {
	ctx := r.Context()
	var v SecurityView
	var err error
	if s.auth != nil {
		policy, err := s.store.PasswordPolicy(ctx)
		if err != nil {
			return v, err
		}
		v.ChangePassword = policy.CanChange
	}
	// The gateway's grants before the application passwords: see stale.
	var a access
	if err := s.grantsOf(r, &a); err != nil {
		return v, err
	}
	if v.TwoFactor, err = s.store.TwoFactor(ctx); err != nil {
		return v, err
	}
	if !v.TwoFactor.Enabled {
		s.readSecrets(ctx, &a)
		v.Connected = s.connectedView(r, a, v.TwoFactor, csrf)
		return v, nil
	}
	codes, err := s.store.ScratchCodes(ctx)
	if err != nil {
		return v, err
	}
	v.Codes = len(codes)
	if v.TwoFactor.TrustedDevices {
		token, err := s.deviceToken(r)
		if err != nil {
			return v, err
		}
		if v.Devices, err = s.store.TrustedDevices(ctx, token); err != nil {
			return v, err
		}
	}
	if v.TwoFactor.AppPasswords {
		if a.apps, err = s.store.AppPasswords(ctx); err != nil {
			return v, err
		}
		a.appsWhole = true
		for _, p := range a.apps {
			if s.gateway != nil && strings.HasPrefix(p.Name, mcpPrefix) {
				continue // the gateway's: the card of the connected applications speaks for them
			}
			row := AppPasswordRow{Name: p.Name, Created: p.Created.Format("02/01/2006")} // in the account's zone (zonedStore)
			if !p.LastUsed.IsZero() {
				row.LastUsed = p.LastUsed.Format("02/01/2006")
			}
			v.Apps = append(v.Apps, row)
		}
	}
	s.readSecrets(ctx, &a)
	v.Connected = s.connectedView(r, a, v.TwoFactor, csrf)
	return v, nil
}

// readSecrets adds the account's MCP secrets to what the card judges the grants against. Unread,
// the card judges nothing from the lists: a grant is not told gone for want of a secret not read.
func (s *Server) readSecrets(ctx context.Context, a *access) {
	if err := s.addSecrets(ctx, a); err != nil {
		s.log.Warn("connected applications: MCP secrets unreadable", "err", err)
		a.secretsWhole = false
	}
}

// deviceToken is the trust of this browser, for the account of the session.
func (s *Server) deviceToken(r *http.Request) (string, error) {
	identity, err := s.store.Identity(r.Context())
	if err != nil {
		return "", err
	}
	return s.trustedDevice(r, identity.Account).Token, nil
}

// securityForm opens a form of the section, in the rules of the others.
func (s *Server) securityForm(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return false
	}
	if s.auth == nil {
		http.NotFound(w, r)
		return false
	}
	return true
}

func (s *Server) refusedSecurity(w http.ResponseWriter, r *http.Request, pattern string) {
	s.refuseSetting(w, r, "securite", pattern, func(*SettingsView) {})
}

// EnrolmentView is the page that loads the secret in the application.
type EnrolmentView struct {
	SettingsHeader
	Enrol *Enrolment
}

// securityEnable asks for the secret. The password again: a session left open must not be enough
// to bind the account to someone else's telephone.
func (s *Server) securityEnable(w http.ResponseWriter, r *http.Request) {
	if !s.securityForm(w, r) {
		return
	}
	identity, err := s.store.Identity(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	addr := s.clientAddr(r)
	s.learnName(identity.Account, mail.Token(r.Context())) // the account's own name counts with it
	if wait := s.logins.Reserve(addr, s.limitName(identity.Account)); wait > 0 {
		s.refusedSecurity(w, r, tooManyTries(lang(r), wait))
		return
	}
	secret, provisional, err := s.auth.BeginTwoFactor(r.Context(), identity.Account, r.PostFormValue("motdepasse"))
	switch {
	case errors.Is(err, mail.ErrCredentials):
		s.refusedSecurity(w, r, wrongPassword)
		return
	case errors.Is(err, mail.ErrSession):
		s.logins.Release(addr, s.limitName(identity.Account))
		s.failure(w, r, err)
		return
	case err != nil:
		s.releaseIfUnsent(r, addr, identity.Account, err)
		s.log.Warn("activation: secret refused", "err", err)
		s.refusedSecurity(w, r, lang(r).T("The server did not prepare two-factor authentication. Try again in a moment."))
		return
	}
	s.logins.Succeeded(addr, s.limitName(identity.Account))
	s.setCookie(w, r, cookieSecondFactor, provisional, secondFactorAge)
	s.render(w, r, "securite-activer", EnrolmentView{SettingsHeader: s.settingsHeader(w, r, "securite"), Enrol: enrolment(lang(r), identity.Account, secret)})
}

// CodesView shows the one-time codes.
type CodesView struct {
	SettingsHeader
	Codes []string
	Fresh bool
	// Activated: the second factor was just turned on, and the mail clients come next.
	Activated bool
}

// securityConfirm checks the first code; the token the answer gives back replaces the one in the
// cookie.
func (s *Server) securityConfirm(w http.ResponseWriter, r *http.Request) {
	if !s.securityForm(w, r) {
		return
	}
	identity, err := s.store.Identity(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	provisional, err := r.Cookie(cookieSecondFactor)
	if err != nil || provisional.Value == "" {
		s.refusedSecurity(w, r, lang(r).T("This request has expired. Start again."))
		return
	}
	page := EnrolmentView{SettingsHeader: s.settingsHeader(w, r, "securite"), Enrol: enrolment(lang(r), identity.Account, r.PostFormValue("secret"))}
	addr := s.clientAddr(r)
	s.learnName(identity.Account, mail.Token(r.Context())) // the account's own name counts with it
	if wait := s.logins.Reserve(addr, s.limitName(identity.Account)); wait > 0 {
		page.Error = tooManyTries(lang(r), wait)
		w.WriteHeader(http.StatusTooManyRequests)
		s.render(w, r, "securite-activer", page)
		return
	}
	token, scratch, err := s.auth.FinishTwoFactor(r.Context(), identity.Account, provisional.Value, oneCode(r))
	switch {
	case errors.Is(err, mail.ErrCredentials):
		s.log.Info("activation: code refused", "account", identity.Account, "ip", addr.String())
		page.Error = lang(r).T(wrongCode)
		w.WriteHeader(http.StatusUnprocessableEntity)
		s.render(w, r, "securite-activer", page)
		return
	case errors.Is(err, mail.ErrSession):
		s.log.Warn("activation: token refused", "err", err)
		s.logins.Release(addr, s.limitName(identity.Account))
		s.setCookie(w, r, cookieSecondFactor, "", -1)
		s.refusedSecurity(w, r, lang(r).T(activationSpent))
		return
	case err != nil:
		s.releaseIfUnsent(r, addr, identity.Account, err)
		s.log.Warn("activation: code not verified", "err", err)
		page.Error = lang(r).T("The server did not complete the activation. Try again in a moment.")
		w.WriteHeader(http.StatusBadGateway)
		s.render(w, r, "securite-activer", page)
		return
	}
	s.logins.Succeeded(addr, s.limitName(identity.Account))
	s.setCookie(w, r, cookieSecondFactor, "", -1)
	s.setSession(w, r, token)
	s.render(w, r, "securite-codes", CodesView{SettingsHeader: s.settingsHeader(w, r, "securite"), Codes: scratch, Fresh: true, Activated: true})
}

func (s *Server) securityCodes(w http.ResponseWriter, r *http.Request) {
	codes, err := s.store.ScratchCodes(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.render(w, r, "securite-codes", CodesView{SettingsHeader: s.settingsHeader(w, r, "securite"), Codes: codes})
}

func (s *Server) securityNewCodes(w http.ResponseWriter, r *http.Request) {
	if !s.securityForm(w, r) {
		return
	}
	codes, err := s.store.NewScratchCodes(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.render(w, r, "securite-codes", CodesView{SettingsHeader: s.settingsHeader(w, r, "securite"), Codes: codes, Fresh: true})
}

// securityDisable checks the password through a login: the answer that asks for the code proves
// it, and that token opens nothing.
func (s *Server) securityDisable(w http.ResponseWriter, r *http.Request) {
	if !s.securityForm(w, r) {
		return
	}
	identity, err := s.store.Identity(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	addr := s.clientAddr(r)
	s.learnName(identity.Account, mail.Token(r.Context())) // the account's own name counts with it
	if wait := s.logins.Reserve(addr, s.limitName(identity.Account)); wait > 0 {
		s.refusedSecurity(w, r, tooManyTries(lang(r), wait))
		return
	}
	token, err := s.auth.Login(r.Context(), identity.Account, r.PostFormValue("motdepasse"), mail.Device{})
	var second *mail.SecondFactor
	switch {
	case errors.As(err, &second):
	case errors.Is(err, mail.ErrCredentials):
		s.refusedSecurity(w, r, wrongPassword)
		return
	case err != nil:
		s.releaseIfUnsent(r, addr, identity.Account, err)
		s.log.Warn("cannot deactivate", "err", err)
		s.refusedSecurity(w, r, lang(r).T("The server is not answering. Try again in a moment."))
		return
	default:
		// The server did not ask for a code: this session has no reason to stay.
		_ = s.auth.Logout(r.Context(), token)
	}
	s.logins.Succeeded(addr, s.limitName(identity.Account))
	if err := s.store.DisableTwoFactor(r.Context()); err != nil {
		s.failure(w, r, err)
		return
	}
	s.setCookie(w, r, cookieDevice, "", -1)
	http.Redirect(w, r, s.prefix+"/reglages/securite?ok=double-auth-desactivee", http.StatusSeeOther)
}

// AppPasswordView shows a new password, for the only time.
type AppPasswordView struct {
	SettingsHeader
	Name, Password string
}

func (s *Server) securityNewApp(w http.ResponseWriter, r *http.Request) {
	if !s.securityForm(w, r) {
		return
	}
	name := strings.TrimSpace(r.PostFormValue("nom"))
	if name == "" || utf8.RuneCountInString(name) > maxAppName {
		s.refusedSecurity(w, r, lang(r).Tf("Give a name of %d characters at most.", maxAppName))
		return
	}
	if reservedAppName(name) {
		s.refusedSecurity(w, r, lang(r).T("Names that start with “MCP —” are reserved for connected applications. Choose another."))
		return
	}
	password, err := s.store.CreateAppPassword(r.Context(), name)
	switch {
	case errors.Is(err, mail.ErrExistsAlready):
		s.refusedSecurity(w, r, lang(r).T("This name is already taken. Revoke the old one or choose another."))
		return
	case errors.Is(err, mail.ErrTooManyAppPasswords):
		s.refusedSecurity(w, r, lang(r).T(connectTooMany))
		return
	case err != nil:
		s.failure(w, r, err)
		return
	}
	s.render(w, r, "securite-application", AppPasswordView{SettingsHeader: s.settingsHeader(w, r, "securite"), Name: name, Password: password})
}

// reservedAppName says whether a name is the gateway's, whatever its case: the gateway takes an
// application password of that form that no grant holds for a leftover of its own, and removes it.
func reservedAppName(name string) bool {
	return len(name) >= len(mcpPrefix) && strings.EqualFold(name[:len(mcpPrefix)], mcpPrefix)
}

func (s *Server) securityRevokeApp(w http.ResponseWriter, r *http.Request) {
	if !s.securityForm(w, r) {
		return
	}
	if err := s.store.RevokeAppPassword(r.Context(), r.PostFormValue("nom")); err != nil {
		s.failure(w, r, err)
		return
	}
	http.Redirect(w, r, s.prefix+"/reglages/securite?ok=application-revoquee", http.StatusSeeOther)
}

// securityDevices withdraws the trust of this browser, or of all the others.
func (s *Server) securityDevices(w http.ResponseWriter, r *http.Request) {
	if !s.securityForm(w, r) {
		return
	}
	token, err := s.deviceToken(r)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if r.PostFormValue("appareils") == "autres" {
		err = s.store.RevokeOtherTrustedDevices(r.Context(), token)
	} else {
		err = s.store.RevokeTrustedDevice(r.Context(), token)
		s.setCookie(w, r, cookieDevice, "", -1)
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	http.Redirect(w, r, s.prefix+"/reglages/securite?ok=appareil-revoque", http.StatusSeeOther)
}

// enrolAtLogin takes an account that must activate the second factor and has not: without it,
// that account could never open a session here.
func (s *Server) enrolAtLogin(w http.ResponseWriter, r *http.Request, addr netip.Addr, v *SignInView, password string) {
	secret, provisional, err := s.auth.BeginTwoFactor(r.Context(), v.Account, password)
	if err != nil {
		s.log.Warn("cannot activate", "account", v.Account, "err", err)
		switch {
		case errors.Is(err, mail.ErrCredentials):
			s.loginForbidden(w, r, addr, v, lang(r).T(wrongPassword))
		case errors.Is(err, mail.ErrEnrolRefused):
			s.loginForbidden(w, r, addr, v, lang(r).T("This account must turn on two-factor authentication, and the server does not start it from here. Ask your administrator."))
		default:
			s.loginForbidden(w, r, addr, v, lang(r).T("This account must turn on two-factor authentication. Do it in the classic interface, then come back here."))
		}
		return
	}
	s.logins.Release(addr, s.limitName(v.Account))
	s.setCookie(w, r, cookieSecondFactor, provisional, secondFactorAge)
	v.Enrol = enrolment(lang(r), v.Account, secret)
	s.render(w, r, "connexion", *v)
}

// finishEnrolment is the code of that case. It ends on the one-time codes, not on a redirect:
// this is the only time they show, and the session is already open behind them.
func (s *Server) finishEnrolment(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil {
		http.Redirect(w, r, s.prefix+"/", http.StatusSeeOther)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	v := SignInView{CSRF: tokenCSRF(w, r), Continued: s.continued(r.PostFormValue("suite")),
		Account: strings.TrimSpace(r.PostFormValue("compte")), Client: mail.ClientOf(r.PostFormValue("client"))}
	provisional, err := r.Cookie(cookieSecondFactor)
	if err != nil || provisional.Value == "" || v.Account == "" {
		s.secondFactorExpired(w, r, &v)
		return
	}
	v.Enrol = enrolment(lang(r), v.Account, r.PostFormValue("secret"))
	addr := s.clientAddr(r)
	if s.tooManyAttempts(w, r, addr, &v) {
		return
	}
	token, scratch, err := s.auth.FinishTwoFactor(r.Context(), v.Account, provisional.Value, oneCode(r))
	switch {
	case errors.Is(err, mail.ErrCredentials):
		s.log.Info("activation: code refused", "account", v.Account, "ip", addr.String())
		v.Error = lang(r).T(wrongCode)
		w.WriteHeader(http.StatusUnauthorized)
		s.render(w, r, "connexion", v)
		return
	case errors.Is(err, mail.ErrSession):
		s.log.Warn("activation: token refused", "account", v.Account, "err", err)
		s.logins.Release(addr, s.limitName(v.Account))
		s.setCookie(w, r, cookieSecondFactor, "", -1)
		v.Enrol, v.Error = nil, lang(r).T(activationSpent)
		w.WriteHeader(http.StatusUnauthorized)
		s.render(w, r, "connexion", v)
		return
	case err != nil:
		s.serverUnreachable(w, r, addr, &v, err)
		return
	}
	s.startSession(w, r, addr, v.Account, token)
	v.Continued = s.afterSignIn(r, token, v)
	v.Enrol, v.Scratch = nil, scratch
	s.render(w, r, "connexion", v)
}
