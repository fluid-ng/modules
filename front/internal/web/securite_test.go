// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"rsc.io/qr"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// fakeSecurity stands for the second factor of the server, in withSession.
type fakeSecurity struct {
	state        mail.TwoFactor
	codes        []string
	devices      mail.TrustedDevices
	apps         []mail.AppPassword
	disabled     bool
	revokedThis  string
	revokedOther string
	revokedApp   string
	revokedApps  []string     // every name revoked, in order
	appsErr      error        // AppPasswords fails with it
	revokeAppErr error        // RevokeAppPassword fails with it
	afterApps    func()       // called once the list is read, before it is answered
	stateErr     error        // TwoFactor fails with it
	loginErr     error        // Login fails with it, whatever the password
	identityErr  error        // Identity fails with it
	created      []createdApp // every application password made, in order
	unique       bool         // a name made once is refused again, as Zimbra does
	createErr    error        // CreateAppPassword fails with it
	secrets      []mail.McpSecret
	revokedSecs  []string // every MCP secret revoked, in order
	secretsErr   error    // McpSecrets fails with it

	policy   mail.PasswordPolicy
	changes  int    // calls of ChangePassword
	codeSeen string // the code ChangePassword received

	reauthErr    error    // Reauth fails with it
	reauthTokens []string // the passwords and codes Reauth took, "password/code"
}

// Reauth is the proof asked again: the right password is pwCurrent, the right code 123456.
func (a *withSession) Reauth(_ context.Context, password, code string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.security.reauthTokens = append(a.security.reauthTokens, password+"/"+code)
	if a.security.reauthErr != nil {
		return "", a.security.reauthErr
	}
	return "jeton-prouve", nil
}

func (a *withSession) TwoFactor(context.Context) (mail.TwoFactor, error) {
	return a.security.state, a.security.stateErr
}

func (a *withSession) Identity(ctx context.Context) (mail.Identity, error) {
	if a.security.identityErr != nil {
		return mail.Identity{}, a.security.identityErr
	}
	return a.Store.Identity(ctx)
}

func (a *withSession) ScratchCodes(context.Context) ([]string, error) { return a.security.codes, nil }

func (a *withSession) NewScratchCodes(context.Context) ([]string, error) {
	a.security.codes = []string{"55556666"}
	return a.security.codes, nil
}

func (a *withSession) DisableTwoFactor(context.Context) error {
	a.security.disabled = true
	return nil
}

func (a *withSession) AppPasswords(context.Context) ([]mail.AppPassword, error) {
	a.mu.Lock()
	apps, err, after := slices.Clone(a.security.apps), a.security.appsErr, a.security.afterApps
	a.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if after != nil {
		after()
	}
	return apps, nil
}

// addApp puts an application password in the account, as a creation elsewhere would.
func (a *withSession) addApp(p mail.AppPassword) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.security.apps = append(a.security.apps, p)
}

// createdApp is an application password the fake made, and the token it was made with.
type createdApp struct{ name, token string }

func (a *withSession) CreateAppPassword(ctx context.Context, name string) (string, error) {
	switch name {
	case "pris":
		return "", mail.ErrExistsAlready
	case "de trop":
		return "", mail.ErrTooManyAppPasswords
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.security.createErr != nil {
		return "", a.security.createErr
	}
	if a.security.unique && slices.ContainsFunc(a.security.created, func(c createdApp) bool { return strings.EqualFold(c.name, name) }) {
		return "", mail.ErrExistsAlready
	}
	a.security.created = append(a.security.created, createdApp{name, mail.Token(ctx)})
	return "mot-de-passe-neuf", nil
}

func (a *withSession) RevokeAppPassword(_ context.Context, name string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.security.revokeAppErr != nil {
		return a.security.revokeAppErr
	}
	a.security.revokedApp = name
	a.security.revokedApps = append(a.security.revokedApps, name)
	a.security.apps = slices.DeleteFunc(a.security.apps, func(p mail.AppPassword) bool { return p.Name == name })
	return nil
}

func (a *withSession) McpSecrets(context.Context) ([]mail.McpSecret, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.security.secrets), a.security.secretsErr
}

func (a *withSession) CreateMcpSecret(context.Context, string) (string, error) {
	return "", mail.ErrRefused
}

func (a *withSession) RevokeMcpSecret(_ context.Context, name string) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.security.revokedSecs = append(a.security.revokedSecs, name)
	n := len(a.security.secrets)
	a.security.secrets = slices.DeleteFunc(a.security.secrets, func(s mail.McpSecret) bool { return s.Name == name })
	return len(a.security.secrets) < n, nil
}

func (a *withSession) TrustedDevices(context.Context, string) (mail.TrustedDevices, error) {
	return a.security.devices, nil
}

func (a *withSession) RevokeTrustedDevice(_ context.Context, token string) error {
	a.security.revokedThis = token
	return nil
}

func (a *withSession) RevokeOtherTrustedDevices(_ context.Context, token string) error {
	a.security.revokedOther = token
	return nil
}

func cookieNamed(res *http.Response, name string) *http.Cookie {
	for _, c := range res.Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func sessionCookies() map[string]string {
	return map[string]string{cookieCSRF: tokenCSRFTest, cookieSession: sealedSession("jeton-c@exemple.fr")}
}

func TestOtpauthURI(t *testing.T) {
	got := otpauthURI("camille@exemple.fr", "ABC234")
	if got != "otpauth://totp/exemple.fr:camille@exemple.fr?issuer=exemple.fr&secret=ABC234" {
		t.Error(got)
	}
}

func TestQRCodeIsInline(t *testing.T) {
	got := string(qrCode(otpauthURI("camille@exemple.fr", "JBSWY3DPEHPK3PXP"), "QR code à scanner avec votre application", qr.M))
	if !strings.HasPrefix(got, `<svg class="qr"`) || !strings.Contains(got, `<path d="M`) || strings.Contains(got, "JBSWY3DPEHPK3PXP") {
		t.Errorf("%.120s", got)
	}
}

func TestDeviceBelongsToItsAccount(t *testing.T) {
	d := mail.Device{ID: "id/+=", Token: "tok.en"}
	value := encodeDevice("c@exemple.fr", d)
	if got := decodeDevice(value, "C@Exemple.fr"); got != d {
		t.Errorf("%+v", got)
	}
	if got := decodeDevice(value, "autre@exemple.fr"); got != (mail.Device{}) {
		t.Errorf("another account: %+v", got)
	}
	for _, broken := range []string{"", "a.b", "a.b.c.d", "!.!.!"} {
		if got := decodeDevice(broken, "c@exemple.fr"); got != (mail.Device{}) {
			t.Errorf("%q: %+v", broken, got)
		}
	}
}

// Unticked, nothing is remembered; ticked, the next login skips the code, for this account only.
func TestTrustedDeviceSkipsTheCode(t *testing.T) {
	h, st := serverSession(t)
	cookies := map[string]string{cookieCSRF: tokenCSRFTest}
	login := func(account string) (*http.Response, string) {
		return submit(t, h, http.MethodPost, "/ng/connexion", cookies,
			url.Values{"csrf": {tokenCSRFTest}, "compte": {account}, "motdepasse": {"second facteur"}}, nil)
	}
	res, body := login("c@exemple.fr")
	if !strings.Contains(body, `name="confiance"`) {
		t.Fatal("no choice offered")
	}
	cookies[cookieSecondFactor] = cookieNamed(res, cookieSecondFactor).Value
	code := func(extra url.Values) *http.Response {
		form := url.Values{"csrf": {tokenCSRFTest}, "compte": {"c@exemple.fr"}, "code": {"123456"}, "peut-confier": {"1"}}
		for k, v := range extra {
			form[k] = v
		}
		res, _ := submit(t, h, http.MethodPost, "/ng/connexion/code", cookies, form, nil)
		return res
	}
	if res = code(nil); cookieNamed(res, cookieDevice) != nil {
		t.Fatal("trust without asking")
	}
	res = code(url.Values{"confiance": {"1"}})
	device := cookieNamed(res, cookieDevice)
	if device == nil || !device.HttpOnly || device.MaxAge != 48*3600 {
		t.Fatalf("%+v", device)
	}
	cookies[cookieDevice] = device.Value
	if res, _ = login("c@exemple.fr"); res.StatusCode != http.StatusSeeOther || cookieNamed(res, cookieSession) == nil {
		t.Errorf("trusted: %d", res.StatusCode)
	}
	if res, _ = login("autre@exemple.fr"); res.StatusCode != http.StatusOK || cookieNamed(res, cookieSession) != nil {
		t.Errorf("other account: %d", res.StatusCode)
	}
	if last := st.devicesSeen[len(st.devicesSeen)-1]; last != (mail.Device{}) {
		t.Errorf("the token went out for another account: %+v", last)
	}
}

// A refused choice is not repeated from a form: only the login offers it.
func TestTrustNeedsTheOffer(t *testing.T) {
	h, _ := serverSession(t)
	cookies := map[string]string{cookieCSRF: tokenCSRFTest, cookieSecondFactor: "provisoire"}
	res, _ := submit(t, h, http.MethodPost, "/ng/connexion/code", cookies,
		url.Values{"csrf": {tokenCSRFTest}, "compte": {"c@exemple.fr"}, "code": {"123456"}, "confiance": {"1"}}, nil)
	if res.StatusCode != http.StatusSeeOther || cookieNamed(res, cookieDevice) != nil {
		t.Errorf("%d", res.StatusCode)
	}
}

// An account that must activate the factor can do it here, and sees its codes before the mail.
func TestEnrolmentAtLogin(t *testing.T) {
	h, _ := serverSession(t)
	cookies := map[string]string{cookieCSRF: tokenCSRFTest}
	res, body := submit(t, h, http.MethodPost, "/ng/connexion", cookies,
		url.Values{"csrf": {tokenCSRFTest}, "compte": {"c@exemple.fr"}, "motdepasse": {"à activer"}, "suite": {"/ng/d/2"}}, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `<svg class="qr"`) || !strings.Contains(body, "JBSWY3DPEHPK3PXP") {
		t.Fatalf("%d", res.StatusCode)
	}
	if cookieNamed(res, cookieSession) != nil {
		t.Fatal("a session without the code")
	}
	cookies[cookieSecondFactor] = cookieNamed(res, cookieSecondFactor).Value
	send := func(code string) (*http.Response, string) {
		return submit(t, h, http.MethodPost, "/ng/connexion/activation", cookies, url.Values{"csrf": {tokenCSRFTest},
			"compte": {"c@exemple.fr"}, "secret": {"JBSWY3DPEHPK3PXP"}, "code": {code}, "suite": {"/ng/d/2"}}, nil)
	}
	if res, body = send("000000"); res.StatusCode != http.StatusUnauthorized || !strings.Contains(body, "JBSWY3DPEHPK3PXP") {
		t.Errorf("wrong code: %d", res.StatusCode)
	}
	res, body = send("123 456")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "11112222") || !strings.Contains(body, `href="/ng/d/2"`) {
		t.Fatalf("%d", res.StatusCode)
	}
	if c := cookieNamed(res, cookieSession); c == nil || openedSession(c.Value) != "jeton-neuf" {
		t.Errorf("%+v", c)
	}
}

func TestSecuritySectionFollowsTheAccount(t *testing.T) {
	h, st := serverSession(t)
	read := func() string {
		res, body := submit(t, h, http.MethodGet, "/ng/reglages/securite", sessionCookies(), nil, nil)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%d", res.StatusCode)
		}
		return body
	}
	if body := read(); !strings.Contains(body, "ne l’a pas ouverte") || strings.Contains(body, "/reglages/securite/activer") {
		t.Error("not available")
	}
	st.security.state.Available = true
	if body := read(); !strings.Contains(body, "/reglages/securite/activer") || strings.Contains(body, "codes-secours") {
		t.Error("available")
	} else if !strings.Contains(body, "Avant de l’activer :") || !strings.Contains(body, "peut faire verrouiller le compte en répétant son ancien mot de passe") ||
		!strings.Contains(body, "Le mieux est de couper ces appareils d’abord.") {
		t.Error("the page does not say, before turning it on, that the devices already set up stop working and can lock the account")
	}
	st.security.state = mail.TwoFactor{Available: true, Enabled: true, AppPasswords: true, TrustedDevices: true}
	st.security.codes = []string{"1", "2", "3"}
	st.security.devices = mail.TrustedDevices{ThisOne: true, Others: 2}
	st.security.apps = []mail.AppPassword{{Name: "Thunderbird", Created: time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)}}
	body := read()
	for _, want := range []string{"Il reste 3 codes", "2 autres", "Thunderbird", "02/01/2026", "jamais utilisé", "/reglages/securite/desactiver"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	st.security.state.Required = true
	if body := read(); strings.Contains(body, "/reglages/securite/desactiver") {
		t.Error("a required factor cannot be disabled")
	}
}

func TestEnableFromTheSettings(t *testing.T) {
	h, st := serverSession(t)
	st.security.state.Available = true
	cookies := sessionCookies()
	res, body := submit(t, h, http.MethodPost, "/ng/reglages/securite/activer", cookies, url.Values{"csrf": {tokenCSRFTest}, "motdepasse": {"faux"}}, nil)
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Mot de passe incorrect") {
		t.Fatalf("%d", res.StatusCode)
	}
	res, body = submit(t, h, http.MethodPost, "/ng/reglages/securite/activer", cookies, url.Values{"csrf": {tokenCSRFTest}, "motdepasse": {"bon mot de passe"}}, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `<svg class="qr"`) {
		t.Fatalf("%d", res.StatusCode)
	}
	if !strings.Contains(body, "Avant de l’activer :") || !strings.Contains(body, "peut faire verrouiller le compte") {
		t.Error("the page that asks the first code does not say it again")
	}
	cookies[cookieSecondFactor] = cookieNamed(res, cookieSecondFactor).Value
	confirm := func(code string) (*http.Response, string) {
		return submit(t, h, http.MethodPost, "/ng/reglages/securite/confirmer", cookies,
			url.Values{"csrf": {tokenCSRFTest}, "secret": {"JBSWY3DPEHPK3PXP"}, "code": {code}}, nil)
	}
	if res, body = confirm("000000"); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "JBSWY3DPEHPK3PXP") {
		t.Fatalf("wrong code: %d", res.StatusCode)
	}
	res, body = confirm("123456")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "33334444") {
		t.Fatalf("%d", res.StatusCode)
	}
	if !strings.Contains(body, "Réglez maintenant ou coupez les anciens comptes sur vos appareils") || !strings.Contains(body, "dans le compte qui existe déjà, plutôt que de le recréer") {
		t.Error("after turning it on, the page does not remind of the old accounts")
	}
	if c := cookieNamed(res, cookieSession); c == nil || openedSession(c.Value) != "jeton-neuf" {
		t.Errorf("the new session must replace the old: %+v", c)
	}
}

// A session left open must not remove the second factor by itself.
func TestDisableNeedsThePassword(t *testing.T) {
	h, st := serverSession(t)
	cookies := sessionCookies()
	cookies[cookieDevice] = "x"
	res, _ := submit(t, h, http.MethodPost, "/ng/reglages/securite/desactiver", cookies, url.Values{"csrf": {tokenCSRFTest}, "motdepasse": {"faux"}}, nil)
	if res.StatusCode != http.StatusUnprocessableEntity || st.security.disabled {
		t.Fatalf("%d %v", res.StatusCode, st.security.disabled)
	}
	res, _ = submit(t, h, http.MethodPost, "/ng/reglages/securite/desactiver", cookies, url.Values{"csrf": {tokenCSRFTest}, "motdepasse": {"second facteur"}}, nil)
	if res.StatusCode != http.StatusSeeOther || !st.security.disabled {
		t.Fatalf("%d %v", res.StatusCode, st.security.disabled)
	}
	if c := cookieNamed(res, cookieDevice); c == nil || c.MaxAge >= 0 {
		t.Errorf("%+v", c)
	}
}

func TestPasswordChecksAreLimited(t *testing.T) {
	h, st := serverSession(t)
	last := 0
	for range 8 {
		res, _ := submit(t, h, http.MethodPost, "/ng/reglages/securite/desactiver", sessionCookies(), url.Values{"csrf": {tokenCSRFTest}, "motdepasse": {"faux"}}, nil)
		last = res.StatusCode
	}
	if last != http.StatusUnprocessableEntity {
		t.Errorf("%d", last)
	}
	_, body := submit(t, h, http.MethodPost, "/ng/reglages/securite/desactiver", sessionCookies(), url.Values{"csrf": {tokenCSRFTest}, "motdepasse": {"second facteur"}}, nil)
	if !strings.Contains(body, "Trop d") || st.security.disabled {
		t.Errorf("not limited: %v", st.security.disabled)
	}
}

func TestSecurityFormsNeedTheToken(t *testing.T) {
	h, st := serverSession(t)
	for _, path := range []string{"activer", "confirmer", "desactiver", "codes", "applications", "applications/revoquer", "appareils"} {
		res, _ := submit(t, h, http.MethodPost, "/ng/reglages/securite/"+path, sessionCookies(), url.Values{"csrf": {"faux"}, "motdepasse": {"second facteur"}, "nom": {"x"}}, nil)
		if res.StatusCode != http.StatusForbidden {
			t.Errorf("%s: %d", path, res.StatusCode)
		}
	}
	if st.security.disabled || st.security.revokedApp != "" {
		t.Error("acted without the token")
	}
}

func TestNewCodesReplaceTheOld(t *testing.T) {
	h, st := serverSession(t)
	st.security.codes = []string{"ancien"}
	_, body := submit(t, h, http.MethodGet, "/ng/reglages/securite/codes", sessionCookies(), nil, nil)
	if !strings.Contains(body, "ancien") {
		t.Error("list")
	}
	_, body = submit(t, h, http.MethodPost, "/ng/reglages/securite/codes", sessionCookies(), url.Values{"csrf": {tokenCSRFTest}}, nil)
	if !strings.Contains(body, "55556666") || strings.Contains(body, "ancien") {
		t.Error("new")
	}
}

func TestAppPasswordShownOnce(t *testing.T) {
	h, st := serverSession(t)
	st.security.state = mail.TwoFactor{Enabled: true, AppPasswords: true}
	new := func(name string) (*http.Response, string) {
		return submit(t, h, http.MethodPost, "/ng/reglages/securite/applications", sessionCookies(), url.Values{"csrf": {tokenCSRFTest}, "nom": {name}}, nil)
	}
	if res, body := new("Téléphone"); res.StatusCode != http.StatusOK || !strings.Contains(body, "mot-de-passe-neuf") {
		t.Errorf("%d", res.StatusCode)
	}
	if res, body := new("pris"); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "déjà pris") {
		t.Errorf("%d", res.StatusCode)
	}
	if res, body := new("de trop"); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "nombre maximum") {
		t.Errorf("%d", res.StatusCode)
	}
	if res, _ := new("  "); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("%d", res.StatusCode)
	}
	res, _ := submit(t, h, http.MethodPost, "/ng/reglages/securite/applications/revoquer", sessionCookies(), url.Values{"csrf": {tokenCSRFTest}, "nom": {"Téléphone"}}, nil)
	if res.StatusCode != http.StatusSeeOther || st.security.revokedApp != "Téléphone" {
		t.Errorf("%d %q", res.StatusCode, st.security.revokedApp)
	}
}

func TestDevicesAreRevoked(t *testing.T) {
	h, st := serverSession(t)
	identity, err := st.Identity(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cookies := sessionCookies()
	cookies[cookieDevice] = encodeDevice(identity.Account, mail.Device{ID: "d", Token: "t"})
	res, _ := submit(t, h, http.MethodPost, "/ng/reglages/securite/appareils", cookies, url.Values{"csrf": {tokenCSRFTest}, "appareils": {"autres"}}, nil)
	if st.security.revokedOther != "t" || cookieNamed(res, cookieDevice) != nil {
		t.Errorf("others: %q", st.security.revokedOther)
	}
	res, _ = submit(t, h, http.MethodPost, "/ng/reglages/securite/appareils", cookies, url.Values{"csrf": {tokenCSRFTest}, "appareils": {"celui-ci"}}, nil)
	if c := cookieNamed(res, cookieDevice); st.security.revokedThis != "t" || c == nil || c.MaxAge >= 0 {
		t.Errorf("this one: %q %+v", st.security.revokedThis, c)
	}
}

// A token the server no longer takes leads back to the password, at login and in the settings.
func TestSpentActivationGoesBackToThePassword(t *testing.T) {
	h, _ := serverSession(t)
	cookies := sessionCookies()
	cookies[cookieSecondFactor] = "perime"
	res, body := submit(t, h, http.MethodPost, "/ng/reglages/securite/confirmer", cookies,
		url.Values{"csrf": {tokenCSRFTest}, "secret": {"JBSWY3DPEHPK3PXP"}, "code": {"123456"}}, nil)
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "nouveau QR code") {
		t.Errorf("settings: %d", res.StatusCode)
	}
	if c := cookieNamed(res, cookieSecondFactor); c == nil || c.MaxAge >= 0 {
		t.Errorf("settings: the dead token stays: %+v", c)
	}
	res, body = submit(t, h, http.MethodPost, "/ng/connexion/activation", map[string]string{cookieCSRF: tokenCSRFTest, cookieSecondFactor: "perime"},
		url.Values{"csrf": {tokenCSRFTest}, "compte": {"c@exemple.fr"}, "secret": {"JBSWY3DPEHPK3PXP"}, "code": {"123456"}}, nil)
	if res.StatusCode != http.StatusUnauthorized || !strings.Contains(body, `name="motdepasse"`) || !strings.Contains(body, "nouveau QR code") {
		t.Errorf("login: %d", res.StatusCode)
	}
}

// The issuer is a label the application shows: the account's domain, or « Fluid-NG » for an account without
// one. The secret is the same either way and the label is no part of the key (RFC 6238), so an enrolment made
// before keeps its label and its codes.
func TestOtpauthURIIssuerIsOnlyALabel(t *testing.T) {
	const old = "JBSWY3DPEHPK3PXP"
	got := otpauthURI("admin", old)
	if got != "otpauth://totp/Fluid-NG:admin?issuer=Fluid-NG&secret="+old {
		t.Error(got)
	}
	u, err := url.Parse(got)
	if err != nil || u.Query().Get("secret") != old {
		t.Errorf("le secret change avec l'émetteur : %v %q", err, got)
	}
	if got := otpauthURI("camille@exemple.fr", old); !strings.Contains(got, "issuer=exemple.fr") || !strings.HasSuffix(got, "secret="+old) {
		t.Errorf("un compte avec domaine garde son domaine : %s", got)
	}
}

// A gesture the server keeps for a recent proof sends the browser to ask the password and the code again.
func TestAGestureUnderProofSendsToTheConfirmation(t *testing.T) {
	h, st := serverSession(t)
	st.security.state = mail.TwoFactor{Enabled: true, AppPasswords: true}
	st.security.createErr = mail.ErrReauth
	res, _ := submit(t, h, http.MethodPost, "/ng/reglages/securite/applications", sessionCookies(), url.Values{"csrf": {tokenCSRFTest}, "nom": {"Téléphone"}}, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/securite/prouver" {
		t.Fatalf("%d %q", res.StatusCode, res.Header.Get("Location"))
	}
	res, body := submit(t, h, http.MethodGet, "/ng/reglages/securite/prouver", sessionCookies(), nil, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `name="motdepasse"`) || !strings.Contains(body, `name="code"`) {
		t.Fatalf("%d", res.StatusCode)
	}
}

func TestTheProofReplacesTheSession(t *testing.T) {
	h, st := serverSession(t)
	st.security.state = mail.TwoFactor{Enabled: true, AppPasswords: true}
	send := func(password, code string) (*http.Response, string) {
		return submit(t, h, http.MethodPost, "/ng/reglages/securite/prouver", sessionCookies(),
			url.Values{"csrf": {tokenCSRFTest}, "motdepasse": {password}, "code": {code}}, nil)
	}
	if res, _ := send("", ""); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("empty: %d", res.StatusCode)
	}
	st.security.reauthErr = mail.ErrCode
	if res, body := send("x", "000000"); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, french.T(wrongCode)) {
		t.Errorf("wrong code: %d", res.StatusCode)
	}
	st.security.reauthErr = mail.ErrCredentials
	if res, body := send("x", "123456"); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, french.T(wrongPassword)) {
		t.Errorf("wrong password: %d", res.StatusCode)
	}
	st.security.reauthErr = nil
	res, _ := send(pwCurrent, " 123 456 ")
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/securite?ok=confirme" {
		t.Fatalf("right: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	new := false
	for _, c := range res.Cookies() {
		new = new || c.Name == cookieSession && openedSession(c.Value) == "jeton-prouve"
	}
	if !new {
		t.Error("the token of the proof does not replace the session")
	}
	if got := st.security.reauthTokens[len(st.security.reauthTokens)-1]; got != pwCurrent+"/123456" {
		t.Errorf("Reauth took %q", got)
	}
}

// A server that wants the code with a new password gets it from the form.
func TestPasswordChangeAsksTheCodeOfTheSecondFactor(t *testing.T) {
	h, st := serverSession(t)
	st.security.policy = mail.PasswordPolicy{CanChange: true, MinLength: 8}
	st.security.state = mail.TwoFactor{Enabled: true, PasswordNeedsCode: true}
	res, body := submit(t, h, http.MethodGet, "/ng/reglages/securite/mot-de-passe", sessionCookies(), nil, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `name="code"`) {
		t.Fatalf("the form has no code field (%d)", res.StatusCode)
	}
	form := func(code string) url.Values {
		return url.Values{"csrf": {tokenCSRFTest}, "actuel": {pwCurrent}, "nouveau": {"un tout nouveau mot de passe"},
			"confirmation": {"un tout nouveau mot de passe"}, "code": {code}}
	}
	if res, _ = submit(t, h, http.MethodPost, "/ng/reglages/securite/mot-de-passe", sessionCookies(), form(""), nil); res.StatusCode != http.StatusUnprocessableEntity || st.security.changes != 0 {
		t.Errorf("without a code: %d, %d calls", res.StatusCode, st.security.changes)
	}
	res, _ = submit(t, h, http.MethodPost, "/ng/reglages/securite/mot-de-passe", sessionCookies(), form(" 123 456"), nil)
	if res.StatusCode != http.StatusSeeOther || st.security.codeSeen != "123456" {
		t.Errorf("with a code: %d, code %q", res.StatusCode, st.security.codeSeen)
	}
}

// Without what the server says of the second factor, a form that may ask a code does not guess: it fails.
func TestTheFormsDoNotGuessTheCode(t *testing.T) {
	h, st := serverSession(t)
	st.security.policy = mail.PasswordPolicy{CanChange: true, MinLength: 8}
	st.security.stateErr = mail.ErrUnreached
	for _, target := range []string{"/ng/reglages/securite/mot-de-passe", "/ng/reglages/securite/prouver"} {
		res, body := submit(t, h, http.MethodGet, target, sessionCookies(), nil, nil)
		if res.StatusCode == http.StatusOK || strings.Contains(body, `name="motdepasse"`) {
			t.Errorf("%s: %d, a form without its code field", target, res.StatusCode)
		}
	}
}

// The backup codes the core cannot read back are not offered to be shown.
func TestMaskedCodesHaveNoShowLink(t *testing.T) {
	h, st := serverSession(t)
	st.security.state = mail.TwoFactor{Available: true, Enabled: true, AppPasswords: true}
	st.security.codes = []string{"1", "2"}
	_, body := submit(t, h, http.MethodGet, "/ng/reglages/securite", sessionCookies(), nil, nil)
	if !strings.Contains(body, `href="/ng/reglages/securite/codes"`) {
		t.Fatal("the link to the codes is not there for a source that can show them")
	}
	st.security.state.CodesMasked = true
	_, body = submit(t, h, http.MethodGet, "/ng/reglages/securite", sessionCookies(), nil, nil)
	if strings.Contains(body, `href="/ng/reglages/securite/codes"`) {
		t.Error("the link shows masked codes")
	}
}

// The two answers of a second factor already on, or not there, are said in their own words.
func TestSecondFactorRefusalsAreSaid(t *testing.T) {
	for err, want := range map[error]string{
		mail.ErrHasSecondFactor: french.T("Two-factor authentication is already on."),
		mail.ErrNoSecondFactor:  french.T("There is no second factor to turn off."),
	} {
		var logged bytes.Buffer
		s, e := New(demo.New(time.Now()), "/ng", slog.New(slog.NewTextHandler(&logged, nil)))
		if e != nil {
			t.Fatal(e)
		}
		r := httptest.NewRequest(http.MethodPost, "/ng/reglages/securite/desactiver", nil)
		r.Header.Set("Accept-Language", "fr")
		w := httptest.NewRecorder()
		s.failure(w, r, err)
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%v: %d %q", err, w.Code, w.Body.String())
		}
	}
}
