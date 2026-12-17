// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The passwords of these tests. None may come back in a page or in the logs.
const (
	pwExpired  = "Périmé-2025!"
	pwNew      = "Neuf-et-long-2026"
	pwNew2FA   = "Neuf-avec-code-2026"
	pwShort    = "Court-1"
	pwBroken   = "Le-serveur-tombe"
	pwWrong    = "Pas-le-bon"
	pwCurrent  = "bon mot de passe"
	tokenReset = "a-changer"
)

func (a *withSession) PasswordPolicy(context.Context) (mail.PasswordPolicy, error) {
	return a.security.policy, nil
}

// ChangePassword wants the right current password, refuses pwShort as Zimbra would, and fails
// on pwBroken as a server out of order.
func (a *withSession) ChangePassword(ctx context.Context, account, current, password string) (string, error) {
	a.mu.Lock()
	a.security.changes++
	a.security.codeSeen = mail.Code(ctx)
	a.mu.Unlock()
	switch {
	case current != pwCurrent:
		return "", mail.ErrCredentials
	case password == pwShort:
		return "", &mail.PasswordRefused{Rule: mail.PasswordTooShort, N: 12}
	case password == pwBroken:
		return "", errors.New("zimbra : ChangePasswordRequest refusée : service.FAILURE")
	}
	return "jeton-change", nil
}

// ResetPassword takes the token Login gives to pwExpired, then lets Login accept the new password.
func (a *withSession) ResetPassword(_ context.Context, account, provisional, current, password string) error {
	switch {
	case provisional != tokenReset:
		return mail.ErrSession
	case current != pwExpired:
		return mail.ErrCredentials
	case password == pwShort:
		return &mail.PasswordRefused{Rule: mail.PasswordTooShort, N: 12}
	}
	return nil
}

func passwordForm3(current, password, confirmation string) url.Values {
	return url.Values{"csrf": {tokenCSRFTest}, "actuel": {current}, "nouveau": {password}, "confirmation": {confirmation}}
}

// serverLogged is serverSession, with its logs kept.
func serverLogged(t *testing.T) (http.Handler, *withSession, *bytes.Buffer) {
	t.Helper()
	st := &withSession{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}
	var logs bytes.Buffer
	s, err := New(st, "/ng", slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return s.Handler(), st, &logs
}

func noPasswordIn(t *testing.T, where, text string) {
	t.Helper()
	for _, pw := range []string{pwExpired, pwNew, pwNew2FA, pwShort, pwBroken, pwWrong, pwCurrent} {
		if strings.Contains(text, pw) {
			t.Errorf("%s : %q y figure", where, pw)
		}
	}
}

// The section offers the change only to an account the server lets do it; the page puts its rules
// in words, and in passwordrules for the generators of Safari.
func TestPasswordPageFollowsThePolicy(t *testing.T) {
	h, st := serverSession(t)
	_, body := submit(t, h, http.MethodGet, "/ng/reglages/securite", sessionCookies(), nil, nil)
	if strings.Contains(body, "Changer le mot de passe") {
		t.Error("offert sans zimbraFeatureChangePasswordEnabled")
	}
	if res, body := submit(t, h, http.MethodGet, "/ng/reglages/securite/mot-de-passe", sessionCookies(), nil, nil); res.StatusCode != http.StatusUnprocessableEntity ||
		!strings.Contains(body, french.T(cannotChangePassword)) || strings.Contains(body, "dossier partagé") {
		t.Errorf("page sans le droit : %d", res.StatusCode)
	}
	if res, _ := submit(t, h, http.MethodPost, "/ng/reglages/securite/mot-de-passe", sessionCookies(), passwordForm3(pwCurrent, pwNew, pwNew), nil); res.StatusCode != http.StatusUnprocessableEntity || st.security.changes != 0 {
		t.Errorf("changement sans le droit : %d, serveur interrogé %d fois", res.StatusCode, st.security.changes)
	}
	st.security.policy = mail.PasswordPolicy{CanChange: true, MinLength: 12, MaxLength: 64, MinUpper: 1, MinDigits: 2, History: 5, BlockCommon: true}
	if _, body = submit(t, h, http.MethodGet, "/ng/reglages/securite", sessionCookies(), nil, nil); !strings.Contains(body, `href="/ng/reglages/securite/mot-de-passe"`) {
		t.Error("la section ne mène pas au changement")
	}
	_, body = submit(t, h, http.MethodGet, "/ng/reglages/securite/mot-de-passe", sessionCookies(), nil, nil)
	for _, want := range []string{"Entre 12 et 64 caractères.", "Dont au moins 1 majuscule, 2 chiffres.", "Différent des 5 précédents.", "Pas un mot de passe courant.",
		`autocomplete="current-password"`, `name="nouveau" type="password" autocomplete="new-password" required minlength="12" passwordrules="minlength: 12; maxlength: 64; required: upper; required: digit;"`,
		`autocomplete="username" hidden`} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	// A maxlength would cut a generated password without a word: the server says it is too long.
	if strings.Contains(body, "maxlength=") {
		t.Error("maxlength sur un champ de mot de passe")
	}
}

func TestPasswordChange(t *testing.T) {
	h, st, logs := serverLogged(t)
	st.security.policy = mail.PasswordPolicy{CanChange: true}
	send := func(form url.Values) (*http.Response, string) {
		res, body := submit(t, h, http.MethodPost, "/ng/reglages/securite/mot-de-passe", sessionCookies(), form, nil)
		noPasswordIn(t, "page", body)
		return res, body
	}
	for _, c := range []struct {
		form    url.Values
		code    int
		message string
		asked   bool
	}{
		{passwordForm3(pwCurrent, pwNew, pwNew+"x"), http.StatusUnprocessableEntity, "Les deux saisies du nouveau mot de passe diffèrent.", false},
		{passwordForm3(pwCurrent, "", ""), http.StatusUnprocessableEntity, "Remplissez les trois champs.", false},
		{passwordForm3(pwCurrent, pwCurrent, pwCurrent), http.StatusUnprocessableEntity, "doit différer de l’actuel", false},
		{passwordForm3(pwWrong, pwNew, pwNew), http.StatusUnprocessableEntity, "Mot de passe actuel incorrect.", true},
		{passwordForm3(pwCurrent, pwShort, pwShort), http.StatusUnprocessableEntity, "trop court : 12 caractères au moins.", true},
		{passwordForm3(pwCurrent, pwBroken, pwBroken), http.StatusBadGateway, "Le serveur n’a pas changé le mot de passe.", true},
	} {
		before := st.security.changes
		res, body := send(c.form)
		if res.StatusCode != c.code || !strings.Contains(body, c.message) || (st.security.changes > before) != c.asked {
			t.Errorf("%s : %d, serveur interrogé %v", c.message, res.StatusCode, st.security.changes > before)
		}
		if cookieNamed(res, cookieSession) != nil {
			t.Errorf("%s : la session change", c.message)
		}
	}
	res, _ := send(passwordForm3(pwCurrent, pwNew, pwNew))
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/securite?ok=mot-de-passe" {
		t.Fatalf("%d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if c := cookieNamed(res, cookieSession); c == nil || openedSession(c.Value) != "jeton-change" || !c.HttpOnly {
		t.Errorf("le jeton neuf ne remplace pas la session : %+v", c)
	}
	if _, body := submit(t, h, http.MethodGet, "/ng/reglages/securite?ok=mot-de-passe", sessionCookies(), nil, nil); !strings.Contains(body, "Mot de passe changé.") {
		t.Error("pas de confirmation")
	}
	noPasswordIn(t, "journal", logs.String())
	if !strings.Contains(logs.String(), "rule=trop-court") || !strings.Contains(logs.String(), "password changed") {
		t.Errorf("journal : %s", logs.String())
	}
}

func TestPasswordChangeNeedsTokenAndSession(t *testing.T) {
	h, st := serverSession(t)
	st.security.policy = mail.PasswordPolicy{CanChange: true}
	cookies := sessionCookies()
	if res, _ := submit(t, h, http.MethodPost, "/ng/reglages/securite/mot-de-passe", cookies,
		url.Values{"actuel": {pwCurrent}, "nouveau": {pwNew}, "confirmation": {pwNew}}, nil); res.StatusCode != http.StatusForbidden || st.security.changes != 0 {
		t.Errorf("sans jeton CSRF : %d", res.StatusCode)
	}
	delete(cookies, cookieSession)
	if res, _ := submit(t, h, http.MethodPost, "/ng/reglages/securite/mot-de-passe", cookies,
		passwordForm3(pwCurrent, pwNew, pwNew), nil); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/connexion" {
		t.Errorf("sans session : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	// The demo has no password.
	_, demoH := serverAccount(t)
	if res, _ := submit(t, demoH, http.MethodGet, "/ng/reglages/securite/mot-de-passe", nil, nil, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("démo : %d", res.StatusCode)
	}
}

func (a *withSession) loginExpired(account, password string, device mail.Device) (string, error, bool) {
	switch password {
	case pwExpired:
		return "", &mail.PasswordReset{Token: tokenReset, Lifetime: 2 * time.Minute}, true
	case pwNew:
		return "jeton-" + account, nil, true
	case pwNew2FA:
		return "", &mail.SecondFactor{Token: "provisoire"}, true
	}
	return "", nil, false
}

// At login, an expired password asks for a new one, then opens the session.
func TestExpiredPasswordAtLogin(t *testing.T) {
	h, _, logs := serverLogged(t)
	cookies := map[string]string{cookieCSRF: tokenCSRFTest}
	res, body := submit(t, h, http.MethodPost, "/ng/connexion", cookies,
		url.Values{"csrf": {tokenCSRFTest}, "compte": {"c@exemple.fr"}, "motdepasse": {pwExpired}, "suite": {"/ng/d/2"}}, nil)
	noPasswordIn(t, "page", body)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Mot de passe à changer") || !strings.Contains(body, `action="/ng/connexion/mot-de-passe"`) ||
		!strings.Contains(body, `name="compte" type="email" value="c@exemple.fr" autocomplete="username" hidden`) || !strings.Contains(body, `name="suite" value="/ng/d/2"`) {
		t.Fatalf("%d", res.StatusCode)
	}
	if cookieNamed(res, cookieSession) != nil {
		t.Fatal("une session avant le changement")
	}
	reset := cookieNamed(res, cookiePasswordReset)
	if reset == nil || reset.Value != tokenReset || !reset.HttpOnly || reset.MaxAge != 120 {
		t.Fatalf("cookie : %+v", reset)
	}
	cookies[cookiePasswordReset] = reset.Value
	send := func(form url.Values) (*http.Response, string) {
		form.Set("compte", "c@exemple.fr")
		form.Set("suite", "/ng/d/2")
		res, body := submit(t, h, http.MethodPost, "/ng/connexion/mot-de-passe", cookies, form, nil)
		noPasswordIn(t, "page", body)
		return res, body
	}
	if res, body = send(passwordForm3(pwWrong, pwNew, pwNew)); res.StatusCode != http.StatusUnauthorized || !strings.Contains(body, french.T(wrongCurrentPassword)) || !strings.Contains(body, "Mot de passe à changer") {
		t.Errorf("actuel faux : %d", res.StatusCode)
	}
	if res, body = send(passwordForm3(pwExpired, pwShort, pwShort)); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "trop court") {
		t.Errorf("nouveau refusé : %d", res.StatusCode)
	}
	if res, body = send(passwordForm3(pwExpired, pwNew, pwNew+"x")); res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "diffèrent") {
		t.Errorf("confirmation : %d", res.StatusCode)
	}
	res, _ = send(passwordForm3(pwExpired, pwNew, pwNew))
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/d/2" {
		t.Fatalf("%d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if c := cookieNamed(res, cookieSession); c == nil || openedSession(c.Value) != "jeton-c@exemple.fr" {
		t.Errorf("session : %+v", c)
	}
	if c := cookieNamed(res, cookiePasswordReset); c == nil || c.MaxAge >= 0 {
		t.Errorf("le jeton de changement reste : %+v", c)
	}
	noPasswordIn(t, "journal", logs.String())
}

// With a second factor, the code comes after the new password, as Zimbra orders it.
func TestExpiredPasswordThenCode(t *testing.T) {
	h, _ := serverSession(t)
	cookies := map[string]string{cookieCSRF: tokenCSRFTest, cookiePasswordReset: tokenReset}
	form := passwordForm3(pwExpired, pwNew2FA, pwNew2FA)
	form.Set("compte", "c@exemple.fr")
	res, body := submit(t, h, http.MethodPost, "/ng/connexion/mot-de-passe", cookies, form, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `action="/ng/connexion/code"`) || !strings.Contains(body, "Mot de passe changé.") {
		t.Fatalf("%d", res.StatusCode)
	}
	if c := cookieNamed(res, cookieSecondFactor); c == nil || c.Value != "provisoire" {
		t.Errorf("code : %+v", c)
	}
	if cookieNamed(res, cookieSession) != nil {
		t.Error("une session sans le code")
	}
}

// Without its token, or with a dead one, the change goes back to the password.
func TestExpiredPasswordTokenSpent(t *testing.T) {
	h, _ := serverSession(t)
	for _, token := range []string{"", "perime"} {
		cookies := map[string]string{cookieCSRF: tokenCSRFTest}
		if token != "" {
			cookies[cookiePasswordReset] = token
		}
		form := passwordForm3(pwExpired, pwNew, pwNew)
		form.Set("compte", "c@exemple.fr")
		res, body := submit(t, h, http.MethodPost, "/ng/connexion/mot-de-passe", cookies, form, nil)
		if res.StatusCode != http.StatusUnauthorized || !strings.Contains(body, "Cette demande a expiré") || !strings.Contains(body, `name="motdepasse"`) {
			t.Errorf("%q : %d", token, res.StatusCode)
		}
		if cookieNamed(res, cookieSession) != nil {
			t.Errorf("%q : une session", token)
		}
	}
	if res, _ := submit(t, h, http.MethodPost, "/ng/connexion/mot-de-passe", map[string]string{cookiePasswordReset: tokenReset},
		url.Values{"actuel": {pwExpired}, "nouveau": {pwNew}, "confirmation": {pwNew}, "compte": {"c@exemple.fr"}}, nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("sans jeton CSRF : %d", res.StatusCode)
	}
}

// The words of a refusal, with the number the server gives.
func TestRefusalWords(t *testing.T) {
	for _, c := range []struct {
		e    mail.PasswordRefused
		want string
	}{
		{mail.PasswordRefused{Rule: mail.PasswordUpper, N: 2}, "Il manque des majuscules : 2 au moins."},
		{mail.PasswordRefused{Rule: mail.PasswordDigitsOrPunct}, "Il manque des chiffres ou signes de ponctuation."},
		{mail.PasswordRefused{Rule: mail.PasswordRecentlyUsed}, "déjà utilisé"},
		{mail.PasswordRefused{Rule: mail.PasswordCharacter}, "un caractère que le serveur n’accepte pas"},
		{mail.PasswordRefused{Rule: "inconnue"}, "Le serveur refuse ce nouveau mot de passe."},
	} {
		if got := refusal(french, &c.e); !strings.Contains(got, c.want) {
			t.Errorf("%s : %q", c.e.Rule, got)
		}
	}
	f := passwordFields(french, "c@exemple.fr", mail.PasswordPolicy{MinLetters: 1, MinDigitsOrPunctuation: 1, History: 1, MinLength: 8})
	if f.Pattern != "minlength: 8; required: lower, upper; required: digit, special;" || !strings.Contains(strings.Join(f.Rules, " "), "Au moins 8 caractères. Dont au moins 1 lettre, 1 chiffre ou signe de ponctuation. Différent du précédent.") {
		t.Errorf("%+v", f)
	}
}

// The refusals of a new password and the rules of the policy read in English too.
func TestPasswordInEnglish(t *testing.T) {
	if got := refusal(english, &mail.PasswordRefused{Rule: mail.PasswordUpper, N: 2}); got != "Missing uppercase letters: at least 2." {
		t.Errorf("%q", got)
	}
	if got := refusal(french, &mail.PasswordRefused{Rule: mail.PasswordUpper, N: 2}); got != "Il manque des majuscules : 2 au moins." {
		t.Errorf("%q", got)
	}
	f := passwordFields(english, "c@example.test", mail.PasswordPolicy{MinLength: 8, MinDigits: 1, MinUpper: 2, History: 3})
	want := []string{"At least 8 characters.", "Including at least 2 uppercase letters, 1 digit.", "Different from the previous 3."}
	if !slices.Equal(f.Rules, want) {
		t.Errorf("%q", f.Rules)
	}
}
