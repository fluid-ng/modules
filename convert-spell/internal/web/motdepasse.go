// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Changing the password: in the settings, for the open session, and at login, for an account the
// server holds expired. Nothing of a password is logged, kept or sent back in a page: a refused form
// comes back empty. Zimbra's own words on a refusal are not kept either (see mail.PasswordRefused).

// cookiePasswordReset holds, between the login and the new password, the token the server gives to
// an expired password. It opens nothing but the change.
const (
	cookiePasswordReset = "front_mdp_a_changer"
	passwordResetAge    = 10 * 60
)

// PasswordFields are the three fields, and what the server asks of the new password.
type PasswordFields struct {
	Account   string // for password managers, which file the new password under it
	Rules     []string
	Pattern   string // passwordrules: the generators of Safari follow it
	MinLength int
}

// PasswordView is the page of the settings that changes it.
type PasswordView struct {
	SettingsHeader
	PasswordFields
	TwoFactor bool // its application passwords do not change
	Code      bool // the server asks the code of the second factor with the current password
}

// passwordForm reads the three fields. What is wrong in them is said before asking the server.
// Nothing is trimmed: a space is a character of a password.
func passwordForm(r *http.Request) (current, password, problem string) {
	l := lang(r)
	current, password = r.PostFormValue("actuel"), r.PostFormValue("nouveau")
	switch {
	case current == "" || password == "":
		problem = l.T("Fill in the three fields.")
	case password != r.PostFormValue("confirmation"):
		problem = l.T("The two entries of the new password differ.")
	case password == current:
		problem = l.T("The new password must differ from the current one.")
	}
	return current, password, problem
}

// wrongCurrentPassword and cannotChangePassword are keys: the page says them in its language.
var wrongCurrentPassword = i18n.Mark("Current password incorrect.")

// refusal says which rule the new password breaks, with the number the server gives.
func refusal(l *i18n.Lang, e *mail.PasswordRefused) string {
	atLeast := func(what string) string {
		if e.N > 0 {
			return l.Tf("Missing %s: at least %d.", l.T(what), e.N)
		}
		return l.Tf("Missing %s.", l.T(what))
	}
	switch e.Rule {
	case mail.PasswordTooShort:
		if e.N > 0 {
			return l.Tf("This password is too short: at least %d characters.", e.N)
		}
		return l.T("This password is too short.")
	case mail.PasswordTooLong:
		if e.N > 0 {
			return l.Tf("This password is too long: at most %d characters.", e.N)
		}
		return l.T("This password is too long.")
	case mail.PasswordCommon:
		return l.T("This password is too common. Choose a less predictable one.")
	case mail.PasswordUpper:
		return atLeast(i18n.Mark("uppercase letters"))
	case mail.PasswordLower:
		return atLeast(i18n.Mark("lowercase letters"))
	case mail.PasswordDigits:
		return atLeast(i18n.Mark("digits"))
	case mail.PasswordPunctuation:
		return atLeast(i18n.Mark("punctuation marks"))
	case mail.PasswordLetters:
		return atLeast(i18n.Mark("letters"))
	case mail.PasswordDigitsOrPunct:
		return atLeast(i18n.Mark("digits or punctuation marks"))
	case mail.PasswordCharacter:
		return l.T("This password has a character the server does not accept.")
	case mail.PasswordHasUsername:
		return l.T("This password contains your username.")
	case mail.PasswordRecentlyUsed:
		return l.T("You have already used this password. Choose another one.")
	case mail.PasswordTooSoon:
		return l.T("Your password changed too recently: the server requires a delay between two changes.")
	case mail.PasswordLocked:
		return l.T("Your administrator has locked the password of this account.")
	}
	return l.T("The server refuses this new password.")
}

func plural(n int, one, many string) string {
	if n > 1 {
		return fmt.Sprintf("%d %s", n, many)
	}
	return fmt.Sprintf("%d %s", n, one)
}

// passwordFields puts the policy in words, and in the syntax of passwordrules.
func passwordFields(l *i18n.Lang, account string, p mail.PasswordPolicy) PasswordFields {
	f := PasswordFields{Account: account, MinLength: p.MinLength}
	var pattern []string
	switch {
	case p.MinLength > 0 && p.MaxLength > 0:
		f.Rules = append(f.Rules, l.Tf("Between %d and %d characters.", p.MinLength, p.MaxLength))
	case p.MinLength > 0:
		f.Rules = append(f.Rules, l.Nf(p.MinLength, "At least %d character.", "At least %d characters."))
	case p.MaxLength > 0:
		f.Rules = append(f.Rules, l.Nf(p.MaxLength, "%d character at most.", "%d characters at most."))
	}
	if p.MinLength > 0 {
		pattern = append(pattern, fmt.Sprintf("minlength: %d", p.MinLength))
	}
	if p.MaxLength > 0 {
		pattern = append(pattern, fmt.Sprintf("maxlength: %d", p.MaxLength))
	}
	var with []string
	for _, c := range []struct {
		n         int
		one, many string
		classes   string
	}{
		{p.MinUpper, i18n.Mark("%d uppercase letter"), i18n.Mark("%d uppercase letters"), "upper"},
		{p.MinLower, i18n.Mark("%d lowercase letter"), i18n.Mark("%d lowercase letters"), "lower"},
		{p.MinLetters, i18n.Mark("%d letter"), i18n.Mark("%d letters"), "lower, upper"},
		{p.MinDigits, i18n.Mark("%d digit"), i18n.Mark("%d digits"), "digit"},
		{p.MinPunctuation, i18n.Mark("%d punctuation mark"), i18n.Mark("%d punctuation marks"), "special"},
		{p.MinDigitsOrPunctuation, i18n.Mark("%d digit or punctuation mark"), i18n.Mark("%d digits or punctuation marks"), "digit, special"},
	} {
		if c.n > 0 {
			with = append(with, l.Nf(c.n, c.one, c.many))
			pattern = append(pattern, "required: "+c.classes)
		}
	}
	if len(with) > 0 {
		f.Rules = append(f.Rules, l.Tf("Including at least %s.", strings.Join(with, ", ")))
	}
	switch {
	case p.History == 1:
		f.Rules = append(f.Rules, l.T("Different from the previous one."))
	case p.History > 1:
		f.Rules = append(f.Rules, l.Tf("Different from the previous %d.", p.History))
	}
	if p.BlockCommon {
		f.Rules = append(f.Rules, l.T("Not a common password."))
	}
	if len(pattern) > 0 {
		f.Pattern = strings.Join(pattern, "; ") + ";"
	}
	return f
}

// passwordView reads what the page shows. ErrRefused when the account may not change it here.
func (s *Server) passwordView(w http.ResponseWriter, r *http.Request) (PasswordView, error) {
	v := PasswordView{SettingsHeader: s.settingsHeader(w, r, "securite")}
	if s.auth == nil {
		return v, mail.ErrNotFound
	}
	ctx := r.Context()
	identity, err := s.store.Identity(ctx)
	if err != nil {
		return v, err
	}
	policy, err := s.store.PasswordPolicy(ctx)
	if err != nil {
		return v, err
	}
	if !policy.CanChange {
		return v, mail.ErrRefused
	}
	v.PasswordFields = passwordFields(lang(r), identity.Account, policy)
	state, err := s.store.TwoFactor(ctx)
	if err != nil {
		return v, err // without it the form would not know whether to ask the code
	}
	v.TwoFactor = state.Enabled && state.AppPasswords
	v.Code = state.PasswordNeedsCode
	return v, nil
}

var cannotChangePassword = i18n.Mark("Your administrator does not allow changing the password of this account here.")

// passwordViewFailed answers a page the account cannot have: the section says why, rather than the
// error of a shared folder.
func (s *Server) passwordViewFailed(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, mail.ErrRefused) {
		s.refusedSecurity(w, r, lang(r).T(cannotChangePassword))
		return
	}
	s.failure(w, r, err)
}

func (s *Server) passwordPage(w http.ResponseWriter, r *http.Request) {
	v, err := s.passwordView(w, r)
	if err != nil {
		s.passwordViewFailed(w, r, err)
		return
	}
	s.render(w, r, "securite-mot-de-passe", v)
}

// passwordChange changes it in the open session; the token the answer gives back replaces this
// browser's.
func (s *Server) passwordChange(w http.ResponseWriter, r *http.Request) {
	if !s.securityForm(w, r) {
		return
	}
	v, err := s.passwordView(w, r)
	if err != nil {
		s.passwordViewFailed(w, r, err)
		return
	}
	l := lang(r)
	refuse := func(code int, message string) {
		v.Error = message
		w.WriteHeader(code)
		s.render(w, r, "securite-mot-de-passe", v)
	}
	current, password, problem := passwordForm(r)
	if problem != "" {
		refuse(http.StatusUnprocessableEntity, problem)
		return
	}
	ctx := r.Context()
	if v.Code {
		code := oneCode(r)
		if code == "" {
			refuse(http.StatusUnprocessableEntity, l.T("Give the code."))
			return
		}
		ctx = mail.WithCode(ctx, code)
	}
	account, addr := v.Account, s.clientAddr(r)
	// The current password is tried like at login: same limiter, same account.
	s.learnName(account, mail.Token(r.Context()))
	if wait := s.logins.Reserve(addr, s.limitName(account)); wait > 0 {
		w.Header().Set("Retry-After", fmt.Sprint(int(wait.Seconds())+1))
		refuse(http.StatusTooManyRequests, tooManyTries(lang(r), wait))
		return
	}
	token, err := s.auth.ChangePassword(ctx, account, current, password)
	var refused *mail.PasswordRefused
	switch {
	case errors.Is(err, mail.ErrCredentials):
		s.log.Info("password: the current one is refused", "account", account, "ip", addr.String())
		refuse(http.StatusUnprocessableEntity, l.T(wrongCurrentPassword))
		return
	case errors.Is(err, mail.ErrCode):
		s.log.Info("password: the code is refused", "account", account, "ip", addr.String())
		refuse(http.StatusUnprocessableEntity, l.T(wrongCode))
		return
	case errors.Is(err, mail.ErrTooManyCodes):
		refuse(http.StatusTooManyRequests, l.T("Too many wrong codes. Try again in a few minutes."))
		return
	case errors.As(err, &refused):
		s.logins.Release(addr, s.limitName(account))
		s.log.Info("password: the new one is refused", "account", account, "rule", refused.Rule)
		refuse(http.StatusUnprocessableEntity, refusal(l, refused))
		return
	case errors.Is(err, mail.ErrRefused):
		s.logins.Release(addr, s.limitName(account))
		refuse(http.StatusForbidden, l.T(cannotChangePassword))
		return
	case errors.Is(err, mail.ErrSession):
		s.logins.Release(addr, s.limitName(account))
		s.failure(w, r, err)
		return
	case err != nil:
		s.releaseIfUnsent(r, addr, account, err)
		s.log.Warn("password: the change failed", "account", account, "err", err)
		refuse(http.StatusBadGateway, l.T("The server did not change the password. Try again in a moment."))
		return
	}
	s.logins.Succeeded(addr, s.limitName(account))
	s.log.Info("password changed", "account", account, "ip", addr.String())
	if token == "" {
		// The sessions are gone, this one with them, and the server gave none back.
		s.eraseSession(w, r)
		http.Redirect(w, r, s.prefix+"/connexion", http.StatusSeeOther)
		return
	}
	s.setSession(w, r, token)
	http.Redirect(w, r, s.prefix+"/reglages/securite?ok=mot-de-passe", http.StatusSeeOther)
}

// resetAge keeps the token of an expired password no longer than the server does.
func resetAge(lifetime time.Duration) int {
	if age := int(lifetime.Seconds()); age > 0 && age < passwordResetAge {
		return age
	}
	return passwordResetAge
}

// passwordAtLogin changes an expired password, then logs in with the new one: the second factor,
// if the account has one, comes after, as Zimbra orders it (Auth.authAccountInternal).
func (s *Server) passwordAtLogin(w http.ResponseWriter, r *http.Request) {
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
	provisional, err := r.Cookie(cookiePasswordReset)
	if err != nil || provisional.Value == "" || v.Account == "" {
		s.passwordResetExpired(w, r, &v)
		return
	}
	v.Reset = &PasswordFields{Account: v.Account}
	current, password, problem := passwordForm(r)
	if problem != "" {
		v.Error = problem
		w.WriteHeader(http.StatusBadRequest)
		s.render(w, r, "connexion", v)
		return
	}
	addr := s.clientAddr(r)
	if s.tooManyAttempts(w, r, addr, &v) {
		return
	}
	err = s.auth.ResetPassword(r.Context(), v.Account, provisional.Value, current, password)
	var refused *mail.PasswordRefused
	switch {
	case errors.Is(err, mail.ErrCredentials):
		s.log.Info("password to change: the current one is refused", "account", v.Account, "ip", addr.String())
		v.Error = lang(r).T(wrongCurrentPassword)
		w.WriteHeader(http.StatusUnauthorized)
		s.render(w, r, "connexion", v)
		return
	case errors.As(err, &refused):
		s.logins.Release(addr, s.limitName(v.Account))
		s.log.Info("password to change: the new one is refused", "account", v.Account, "rule", refused.Rule)
		v.Error = refusal(lang(r), refused)
		w.WriteHeader(http.StatusUnprocessableEntity)
		s.render(w, r, "connexion", v)
		return
	case errors.Is(err, mail.ErrSession):
		s.logins.Release(addr, s.limitName(v.Account))
		s.passwordResetExpired(w, r, &v)
		return
	case err != nil:
		s.serverUnreachable(w, r, addr, &v, err)
		return
	}
	s.log.Info("password changed at sign-in", "account", v.Account, "ip", addr.String())
	s.setCookie(w, r, cookiePasswordReset, "", -1)
	v.Reset, v.Notice = nil, lang(r).T("Password changed.")
	token, err := s.auth.Login(r.Context(), v.Account, password, s.trustedDevice(r, v.Account))
	s.afterLogin(w, r, addr, &v, password, token, err)
}

// passwordResetExpired goes back to the password: only a login gives a new token.
func (s *Server) passwordResetExpired(w http.ResponseWriter, r *http.Request, v *SignInView) {
	s.setCookie(w, r, cookiePasswordReset, "", -1)
	v.Reset = nil
	v.Error = lang(r).T("This request has expired. Sign in again with your current password.")
	w.WriteHeader(http.StatusUnauthorized)
	s.render(w, r, "connexion", *v)
}
