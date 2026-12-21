package web

import (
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

	"github.com/fluid-ng/modules/front/internal/mail"
)

const (
	cookieDevice = "front_appareil"

	// Used when the server does not say how long it trusts a device. It is Zimbra's default.
	defaultTrust = 30 * 24 * time.Hour
	// Well above any lifetime a server sets, so that a wrong value cannot pin a cookie for years.
	longestTrust = 366 * 24 * time.Hour

	maxAppName = 64

	wrongPassword = "Mot de passe incorrect."
	wrongCode     = "Ce code n’est pas valable. Vérifiez-le, ou attendez le suivant."

	// Only the password gives a new token, and a new secret with it, which the application must
	// load again. A wrong code does not get there: the token survives it.
	activationSpent = "Cette activation n’est plus valable. Entrez de nouveau votre mot de passe, puis scannez le nouveau QR code à la place de l’ancien."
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
	issuer := "fluid-ng"
	if _, domain, ok := strings.Cut(account, "@"); ok && domain != "" {
		issuer = domain
	}
	query := url.Values{"secret": {secret}, "issuer": {issuer}}
	return "otpauth://totp/" + url.PathEscape(issuer+":"+account) + "?" + query.Encode()
}

// qrCode draws text as inline SVG. The secret stays in the page: no image request carries it.
func qrCode(text string) template.HTML {
	code, err := qr.Encode(text, qr.M)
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
	return template.HTML(fmt.Sprintf(`<svg class="qr" viewBox="-4 -4 %d %d" role="img" aria-label="QR code à scanner avec votre application" shape-rendering="crispEdges"><path d="%s"/></svg>`,
		box, box, path.String()))
}

func enrolment(account, secret string) *Enrolment {
	return &Enrolment{Secret: secret, QR: qrCode(otpauthURI(account, secret))}
}

// oneCode reads a code, which applications show in groups.
func oneCode(r *http.Request) string {
	return strings.Join(strings.Fields(r.PostFormValue("code")), "")
}

// SecurityView is the content of the section.
type SecurityView struct {
	TwoFactor mail.TwoFactor
	Codes     int
	Devices   mail.TrustedDevices
	Apps      []AppPasswordRow
}

// AppPasswordRow is one line of the mail clients.
type AppPasswordRow struct {
	Name, Created, LastUsed string
}

func (s *Server) securityView(r *http.Request) (SecurityView, error) {
	ctx := r.Context()
	var v SecurityView
	var err error
	if v.TwoFactor, err = s.store.TwoFactor(ctx); err != nil || !v.TwoFactor.Enabled {
		return v, err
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
		apps, err := s.store.AppPasswords(ctx)
		if err != nil {
			return v, err
		}
		for _, a := range apps {
			row := AppPasswordRow{Name: a.Name, Created: a.Created.In(s.now().Location()).Format("02/01/2006")}
			if !a.LastUsed.IsZero() {
				row.LastUsed = a.LastUsed.In(s.now().Location()).Format("02/01/2006")
			}
			v.Apps = append(v.Apps, row)
		}
	}
	return v, nil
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
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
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
	if wait := s.logins.reserve(addr, identity.Account); wait > 0 {
		s.refusedSecurity(w, r, tooManyTries(wait))
		return
	}
	secret, provisional, err := s.auth.BeginTwoFactor(r.Context(), identity.Account, r.PostFormValue("motdepasse"))
	switch {
	case errors.Is(err, mail.ErrCredentials):
		s.refusedSecurity(w, r, wrongPassword)
		return
	case errors.Is(err, mail.ErrSession):
		s.logins.release(addr, identity.Account)
		s.failure(w, r, err)
		return
	case err != nil:
		s.logins.release(addr, identity.Account)
		s.log.Warn("activation : secret refusé", "err", err)
		s.refusedSecurity(w, r, "Le serveur n’a pas préparé la double authentification. Réessayez dans un instant.")
		return
	}
	s.logins.succeeded(addr, identity.Account)
	s.setCookie(w, r, cookieSecondFactor, provisional, secondFactorAge)
	s.render(w, "securite-activer", EnrolmentView{SettingsHeader: s.settingsHeader(w, r, "securite"), Enrol: enrolment(identity.Account, secret)})
}

// CodesView shows the one-time codes.
type CodesView struct {
	SettingsHeader
	Codes []string
	Fresh bool
}

// securityConfirm checks the first code. The server then ends every session of the account and
// gives a new one, which replaces the one in the cookie.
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
		s.refusedSecurity(w, r, "Cette demande a expiré. Recommencez.")
		return
	}
	page := EnrolmentView{SettingsHeader: s.settingsHeader(w, r, "securite"), Enrol: enrolment(identity.Account, r.PostFormValue("secret"))}
	addr := s.clientAddr(r)
	if wait := s.logins.reserve(addr, identity.Account); wait > 0 {
		page.Error = tooManyTries(wait)
		w.WriteHeader(http.StatusTooManyRequests)
		s.render(w, "securite-activer", page)
		return
	}
	token, scratch, err := s.auth.FinishTwoFactor(r.Context(), identity.Account, provisional.Value, oneCode(r))
	switch {
	case errors.Is(err, mail.ErrCredentials):
		s.log.Info("activation : code refusé", "compte", identity.Account, "ip", addr.String())
		page.Error = wrongCode
		w.WriteHeader(http.StatusUnprocessableEntity)
		s.render(w, "securite-activer", page)
		return
	case errors.Is(err, mail.ErrSession):
		s.log.Warn("activation : jeton refusé", "err", err)
		s.logins.release(addr, identity.Account)
		s.setCookie(w, r, cookieSecondFactor, "", -1)
		s.refusedSecurity(w, r, activationSpent)
		return
	case err != nil:
		s.logins.release(addr, identity.Account)
		s.log.Warn("activation : code non vérifié", "err", err)
		page.Error = "Le serveur n’a pas terminé l’activation. Réessayez dans un instant."
		w.WriteHeader(http.StatusBadGateway)
		s.render(w, "securite-activer", page)
		return
	}
	s.logins.succeeded(addr, identity.Account)
	s.setCookie(w, r, cookieSecondFactor, "", -1)
	s.setCookie(w, r, cookieSession, token, 0)
	s.render(w, "securite-codes", CodesView{SettingsHeader: s.settingsHeader(w, r, "securite"), Codes: scratch, Fresh: true})
}

func (s *Server) securityCodes(w http.ResponseWriter, r *http.Request) {
	codes, err := s.store.ScratchCodes(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.render(w, "securite-codes", CodesView{SettingsHeader: s.settingsHeader(w, r, "securite"), Codes: codes})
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
	s.render(w, "securite-codes", CodesView{SettingsHeader: s.settingsHeader(w, r, "securite"), Codes: codes, Fresh: true})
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
	if wait := s.logins.reserve(addr, identity.Account); wait > 0 {
		s.refusedSecurity(w, r, tooManyTries(wait))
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
		s.logins.release(addr, identity.Account)
		s.log.Warn("désactivation impossible", "err", err)
		s.refusedSecurity(w, r, "Le serveur ne répond pas. Réessayez dans un instant.")
		return
	default:
		// The server did not ask for a code: this session has no reason to stay.
		_ = s.auth.Logout(r.Context(), token)
	}
	s.logins.succeeded(addr, identity.Account)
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
		s.refusedSecurity(w, r, fmt.Sprintf("Indiquez un nom de %d caractères au plus.", maxAppName))
		return
	}
	password, err := s.store.CreateAppPassword(r.Context(), name)
	switch {
	case errors.Is(err, mail.ErrExistsAlready):
		s.refusedSecurity(w, r, "Ce nom est déjà pris. Révoquez l’ancien ou choisissez-en un autre.")
		return
	case errors.Is(err, mail.ErrTooManyAppPasswords):
		s.refusedSecurity(w, r, "Vous avez atteint le nombre maximum de mots de passe d’application. Révoquez-en un d’abord.")
		return
	case err != nil:
		s.failure(w, r, err)
		return
	}
	s.render(w, "securite-application", AppPasswordView{SettingsHeader: s.settingsHeader(w, r, "securite"), Name: name, Password: password})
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
		s.log.Warn("activation impossible", "compte", v.Account, "err", err)
		s.loginForbidden(w, addr, v, "Ce compte doit activer la double authentification. Faites-le dans l’ancienne interface, puis revenez ici.")
		return
	}
	s.logins.release(addr, v.Account)
	s.setCookie(w, r, cookieSecondFactor, provisional, secondFactorAge)
	v.Enrol = enrolment(v.Account, secret)
	s.render(w, "connexion", *v)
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
	v.Enrol = enrolment(v.Account, r.PostFormValue("secret"))
	addr := s.clientAddr(r)
	if s.tooManyAttempts(w, r, addr, &v) {
		return
	}
	token, scratch, err := s.auth.FinishTwoFactor(r.Context(), v.Account, provisional.Value, oneCode(r))
	switch {
	case errors.Is(err, mail.ErrCredentials):
		s.log.Info("activation : code refusé", "compte", v.Account, "ip", addr.String())
		v.Error = wrongCode
		w.WriteHeader(http.StatusUnauthorized)
		s.render(w, "connexion", v)
		return
	case errors.Is(err, mail.ErrSession):
		s.log.Warn("activation : jeton refusé", "compte", v.Account, "err", err)
		s.logins.release(addr, v.Account)
		s.setCookie(w, r, cookieSecondFactor, "", -1)
		v.Enrol, v.Error = nil, activationSpent
		w.WriteHeader(http.StatusUnauthorized)
		s.render(w, "connexion", v)
		return
	case err != nil:
		s.serverUnreachable(w, r, addr, &v, err)
		return
	}
	s.startSession(w, r, addr, v.Account, token)
	v.Enrol, v.Scratch = nil, scratch
	s.render(w, "connexion", v)
}
