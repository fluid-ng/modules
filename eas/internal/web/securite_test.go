package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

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
}

func (a *withSession) TwoFactor(context.Context) (mail.TwoFactor, error) {
	return a.security.state, nil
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
	return a.security.apps, nil
}

func (a *withSession) CreateAppPassword(_ context.Context, name string) (string, error) {
	switch name {
	case "pris":
		return "", mail.ErrExistsAlready
	case "de trop":
		return "", mail.ErrTooManyAppPasswords
	}
	return "mot-de-passe-neuf", nil
}

func (a *withSession) RevokeAppPassword(_ context.Context, name string) error {
	a.security.revokedApp = name
	return nil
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
	return map[string]string{cookieCSRF: tokenCSRFTest, cookieSession: "jeton-c@exemple.fr"}
}

func TestOtpauthURI(t *testing.T) {
	got := otpauthURI("camille@exemple.fr", "ABC234")
	if got != "otpauth://totp/exemple.fr:camille@exemple.fr?issuer=exemple.fr&secret=ABC234" {
		t.Error(got)
	}
}

// An account without a domain takes the name of the module as issuer, not the one it had before the renaming.
func TestOtpauthURIWithoutDomain(t *testing.T) {
	got := otpauthURI("camille", "ABC234")
	if got != "otpauth://totp/fluid-ng:camille?issuer=fluid-ng&secret=ABC234" {
		t.Error(got)
	}
}

func TestQRCodeIsInline(t *testing.T) {
	got := string(qrCode(otpauthURI("camille@exemple.fr", "JBSWY3DPEHPK3PXP")))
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
	if c := cookieNamed(res, cookieSession); c == nil || c.Value != "jeton-neuf" {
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
	if c := cookieNamed(res, cookieSession); c == nil || c.Value != "jeton-neuf" {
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
