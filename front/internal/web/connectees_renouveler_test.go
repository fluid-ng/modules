// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

const (
	pathRenew     = "/ng/reglages/securite/applications-connectees/renouveler"
	pathRenewCode = "/ng/reglages/securite/applications-connectees/renouveler/code"
	linkRenew     = `href="/ng/reglages/securite/applications-connectees/renouveler?id=l1">Renouveler</a>`

	// What tells the pages apart.
	onRenewForm = `action="/ng/reglages/securite/applications-connectees/renouveler"`
	onRenewCode = `action="/ng/reglages/securite/applications-connectees/renouveler/code"`
)

// serverRenew is serverGateway with the live grant l1, « Claude », and its application password.
func serverRenew(t *testing.T) (http.Handler, *withSession, *falseGateway) {
	t.Helper()
	return serverRenewLog(t, io.Discard)
}

func serverRenewLog(t *testing.T, w io.Writer) (http.Handler, *withSession, *falseGateway) {
	t.Helper()
	h, st, f := serverGatewayLog(t, w)
	f.add(liveGrant("l1", "Claude"))
	st.security.apps = []mail.AppPassword{appPassword(mcpPrefix+"Claude", 30*24*time.Hour)}
	return h, st, f
}

// expiredGrant is l1's neighbour, past its end three days ago.
func expiredGrant() gatewayGrant {
	g := liveGrant("e1", "Ancien")
	g.State, g.Expires = grantExpired, gwNow.AddDate(0, 0, -3)
	return g
}

func renewForm(password string) url.Values {
	return url.Values{"csrf": {tokenCSRFTest}, "id": {"l1"}, "jours": {"60"}, "motdepasse": {password}}
}

func renewCodeForm(code string) url.Values {
	return url.Values{"csrf": {tokenCSRFTest}, "id": {"l1"}, "jours": {"60"}, "code": {code}}
}

// A live grant is offered its renewal when the account may connect applications; a grant that can
// no longer serve is not, nor any when the account may not.
func TestRenewOffered(t *testing.T) {
	h, st, f := serverRenew(t)
	dead := liveGrant("d1", "Arrêté")
	dead.State, dead.Dead = grantDead, deadRefused
	gone := liveGrant("g1", "Perdu")
	f.add(expiredGrant(), dead, gone)
	body := readSecurity(t, h)
	if !strings.Contains(body, linkRenew) {
		t.Error("pas de lien pour l1")
	}
	if n := strings.Count(body, ">Renouveler</a>"); n != 1 {
		t.Errorf("%d liens", n)
	}
	if _, body := visitFromPage(t, h); !strings.Contains(body, linkRenew) {
		t.Error("visite : pas de lien")
	}
	for _, c := range []struct {
		name string
		set  func()
	}{
		{"sans double authentification", func() { st.security.state = mail.TwoFactor{Available: true} }},
		{"sans mots de passe d'application", func() { st.security.state = mail.TwoFactor{Available: true, Enabled: true} }},
		{"porte fermée", func() {
			st.security.state = mail.TwoFactor{Available: true, Enabled: true, AppPasswords: true}
			f.door = false
		}},
	} {
		c.set()
		if body := readSecurity(t, h); strings.Contains(body, "Renouveler") || !strings.Contains(body, "<strong>Claude</strong>") {
			t.Error(c.name)
		}
	}
}

// The form names the grant and its end, in the account's zone, and asks for the new lifetime and the
// password; nothing else of the grant can be changed.
func TestRenewForm(t *testing.T) {
	h, st, f := serverRenew(t)
	res, body := submit(t, h, http.MethodGet, pathRenew+"?id=l1", sessionCookies(), nil, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	for _, want := range []string{onRenewForm, "<h2>Renouveler « Claude »</h2>", `<input type="hidden" name="id" value="l1">`,
		"Son accès vaut jusqu’au 04/12/2026.", `name="jours" type="number" min="1" max="365" required value="90">`,
		`name="motdepasse" type="password"`, "La nouvelle date remplace l’ancienne, même si elle vient plus tôt."} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	for _, not := range []string{`name="code"`, onRenewCode, `name="nom"`, `name="dossier"`, `name="reseau"`} {
		if strings.Contains(body, not) {
			t.Errorf("en trop : %s", not)
		}
	}
	if got := f.asked(); !slices.Equal(got, []string{gatewayPathGrants}) {
		t.Errorf("%q", got)
	}
	// 12:00 UTC is already the next day in Auckland.
	if err := st.Store.WriteTimezone(context.Background(), "Pacific/Auckland"); err != nil {
		t.Fatal(err)
	}
	if _, body := submit(t, h, http.MethodGet, pathRenew+"?id=l1", sessionCookies(), nil, nil); !strings.Contains(body, "Son accès vaut jusqu’au 05/12/2026.") {
		t.Error("fuseau")
	}
}

// The form, the password and the code are refused for a grant the account cannot renew: the page of
// the settings says why, the password is not tried, the gateway is not asked to renew, and the
// provisional token is forgotten.
func TestRenewRefused(t *testing.T) {
	for _, c := range []struct {
		name string
		id   string
		set  func(*withSession, *falseGateway)
		want string
	}{
		{"inconnue", "x1", nil, french.T(renewGone)},
		{"sans identifiant", "", nil, french.T(renewGone)},
		{"échue", "e1", nil, french.T(renewNotLive)},
		{"porte fermée", "l1", func(_ *withSession, f *falseGateway) { f.door = false }, french.T(connectDoorClosed)},
		{"sans double authentification", "l1", func(st *withSession, _ *falseGateway) {
			st.security.state = mail.TwoFactor{Available: true}
		}, french.T(connectNoSecondFactor)},
		{"sans mots de passe d'application", "l1", func(st *withSession, _ *falseGateway) {
			st.security.state = mail.TwoFactor{Available: true, Enabled: true}
		}, french.T(connectNoAppPasswords)},
		{"passerelle muette", "l1", func(_ *withSession, f *falseGateway) { f.down = true }, french.T(connectUnavailable)},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, st, f := serverRenew(t)
			f.add(expiredGrant())
			if c.set != nil {
				c.set(st, f)
			}
			password, code := renewForm("second facteur"), renewCodeForm("123456")
			password.Set("id", c.id)
			code.Set("id", c.id)
			for _, step := range []struct {
				method, path string
				form         url.Values
			}{
				{http.MethodGet, pathRenew + "?id=" + url.QueryEscape(c.id), nil},
				{http.MethodPost, pathRenew, password},
				{http.MethodPost, pathRenewCode, code},
			} {
				res, body := submit(t, h, step.method, step.path, secondCookies("provisoire"), step.form, nil)
				if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, c.want) ||
					strings.Contains(body, onRenewForm) || strings.Contains(body, onRenewCode) {
					t.Errorf("%s %s : %d", step.method, step.path, res.StatusCode)
				}
				if !dropped(res) {
					t.Errorf("%s %s : jeton provisoire gardé", step.method, step.path)
				}
			}
			if len(st.devicesSeen) != 0 || len(f.renewed()) != 0 {
				t.Error("demande faite")
			}
		})
	}
	t.Run("session refusée", func(t *testing.T) {
		h, _, f := serverRenew(t)
		f.listStatus, f.listError = http.StatusUnauthorized, gatewaySessionRefused
		res, _ := submit(t, h, http.MethodGet, pathRenew+"?id=l1", sessionCookies(), nil, nil)
		if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/ng/connexion") {
			t.Errorf("%d", res.StatusCode)
		}
	})
	t.Run("sans CSRF", func(t *testing.T) {
		h, st, f := serverRenew(t)
		for _, c := range []struct {
			path string
			form url.Values
		}{{pathRenew, renewForm("second facteur")}, {pathRenewCode, renewCodeForm("123456")}} {
			c.form.Del("csrf")
			if res, _ := submit(t, h, http.MethodPost, c.path, secondCookies("provisoire"), c.form, nil); res.StatusCode != http.StatusForbidden {
				t.Errorf("%s : %d", c.path, res.StatusCode)
			}
		}
		if len(st.devicesSeen) != 0 || len(f.asked()) != 0 {
			t.Error("demande faite")
		}
	})
}

// Without the gateway, nothing of it answers.
func TestRenewWithoutGateway(t *testing.T) {
	h, _ := serverSession(t)
	for _, c := range []struct {
		method, path string
		form         url.Values
	}{
		{http.MethodGet, pathRenew + "?id=l1", nil},
		{http.MethodPost, pathRenew, renewForm("second facteur")},
		{http.MethodPost, pathRenewCode, renewCodeForm("123456")},
	} {
		if res, _ := submit(t, h, c.method, c.path, secondCookies("provisoire"), c.form, nil); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s %s : %d", c.method, c.path, res.StatusCode)
		}
	}
	f := newFalseGateway(t)
	s, err := New(demo.New(gwNow), "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.UseGateway(f.socket)
	if res, _ := submit(t, s.Handler(), http.MethodGet, pathRenew+"?id=l1", sessionCookies(), nil, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("sans authentification : %d", res.StatusCode)
	}
	if got := f.asked(); len(got) != 0 {
		t.Errorf("%q", got)
	}
}

// The password is tried without the browser's trusted device; the provisional token waits in its
// cookie, the grant and the lifetime in the page of the code. Neither the password nor the token is
// in the page.
func TestRenewPassword(t *testing.T) {
	h, st, f := serverRenew(t)
	cookies := sessionCookies()
	cookies[cookieDevice] = encodeDevice("camille.bernard@exemple.fr", mail.Device{ID: "appareil", Token: "confiance"})
	res, body := submit(t, h, http.MethodPost, pathRenew, cookies, renewForm("second facteur"), nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	if got := st.devicesSeen; len(got) != 1 || got[0] != (mail.Device{}) {
		t.Errorf("%+v", got)
	}
	if c := cookieNamed(res, cookieGrantSecond); c == nil || c.Value != "provisoire" || c.MaxAge != 300 || !c.HttpOnly {
		t.Errorf("%+v", c)
	}
	for _, want := range []string{onRenewCode, `<input type="hidden" name="id" value="l1">`, `<input type="hidden" name="jours" value="60">`,
		"Son accès vaudra 60 jours à partir d’aujourd’hui, au lieu de finir le 04/12/2026.", `id="rn-code" name="code"`} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	for _, not := range []string{"second facteur", "provisoire", `name="motdepasse"`, onRenewForm} {
		if strings.Contains(body, not) {
			t.Errorf("en trop : %s", not)
		}
	}
	if got := f.asked(); !slices.Equal(got, []string{gatewayPathGrants}) {
		t.Errorf("%q", got)
	}
}

// A password that does not lead to the code gives the form again, with the lifetime typed, or the
// page of the settings when the account cannot go on. A lifetime out of bounds is said before the
// password is tried.
func TestRenewPasswordRefused(t *testing.T) {
	for _, c := range []struct {
		name, password, days string
		status               int
		want                 string
		form                 bool
	}{
		{"faux", wrongSecret, "60", http.StatusUnauthorized, french.T(wrongPassword), true},
		{"à changer", "à changer", "60", http.StatusForbidden, french.T(connectPasswordToChange), true},
		{"à activer", "à activer", "60", http.StatusUnprocessableEntity, french.T(connectNoSecondFactor), false},
		{"sans second facteur", "bon mot de passe", "60", http.StatusUnprocessableEntity, french.T(connectNoSecondFactor), false},
		{"vide", "", "60", http.StatusUnprocessableEntity, french.T(connectNoPassword), true},
		{"durée nulle", "second facteur", "0", http.StatusUnprocessableEntity, "Indiquez une durée de 1 à 365 jours.", true},
		{"durée trop longue", "second facteur", "366", http.StatusUnprocessableEntity, "Indiquez une durée de 1 à 365 jours.", true},
		{"durée illisible", "second facteur", "trente", http.StatusUnprocessableEntity, "Indiquez une durée de 1 à 365 jours.", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var logs bytes.Buffer
			h, st, _ := serverRenewLog(t, &logs)
			form := renewForm(c.password)
			form.Set("jours", c.days)
			res, body := submit(t, h, http.MethodPost, pathRenew, sessionCookies(), form, nil)
			if res.StatusCode != c.status || !strings.Contains(body, c.want) {
				t.Errorf("%d", res.StatusCode)
			}
			if form := strings.Contains(body, onRenewForm) && strings.Contains(body, `required value="`+c.days+`">`); form != c.form {
				t.Errorf("formulaire : %v", form)
			}
			if c.password != "" && (strings.Contains(body, c.password) || strings.Contains(logs.String(), c.password)) {
				t.Error("mot de passe dans la page ou le journal")
			}
			if cookieNamed(res, cookieGrantSecond) != nil || strings.Contains(body, onRenewCode) {
				t.Error("le code demandé")
			}
			if tried := len(st.devicesSeen) != 0; tried != (c.password != "" && c.days == "60") {
				t.Errorf("mot de passe essayé : %v", tried)
			}
		})
	}
}

// The code goes to the gateway with the provisional token, the grant and the lifetime; the page of
// the settings then says it, and the card shows the new end. Nothing secret is written to the log.
func TestRenewCode(t *testing.T) {
	var logs bytes.Buffer
	h, _, f := serverRenewLog(t, &logs)
	res, _ := submit(t, h, http.MethodPost, pathRenewCode, secondCookies("provisoire"), renewCodeForm("123 456"), nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/securite?ok=application-renouvelee" {
		t.Fatalf("%d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if !dropped(res) {
		t.Error("jeton provisoire gardé")
	}
	want := gatewayRenewRequest{gatewayCommon: gatewayCommon{Session: gwSession, Client: "192.0.2.1"}, Early: "provisoire",
		Code: "123456", ID: "l1", Days: 60}
	if got := f.renewed(); len(got) != 1 || got[0] != want {
		t.Errorf("%+v", got)
	}
	if got := f.asked(); !slices.Equal(got, []string{gatewayPathGrants, gatewayPathRenew}) {
		t.Errorf("%q", got)
	}
	log := logs.String()
	if !strings.Contains(log, "grant renewed") || !strings.Contains(log, "grant=l1") {
		t.Error(log)
	}
	for _, secret := range []string{"provisoire", "123456", "123 456", gwSession} {
		if strings.Contains(log, secret) {
			t.Errorf("%q dans le journal", secret)
		}
	}
	_, body := submit(t, h, http.MethodGet, "/ng/reglages/securite?ok=application-renouvelee", sessionCookies(), nil, nil)
	for _, want := range []string{"Accès renouvelé : sa nouvelle date de fin est dans la liste des applications connectées.",
		"Peut lire votre boîte jusqu’au 03/01/2027"} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
}

// A renewal that does not happen says what to do: the code again, the form again, or the page of
// the settings, which shows the end the gateway holds.
func TestRenewCodeRefused(t *testing.T) {
	const (
		toCode = iota
		toForm
		toSettings
	)
	answer := func(status int, code string) func(*falseGateway) {
		return func(f *falseGateway) { f.renewStatus, f.renewError = status, code }
	}
	raw := func(body string) func(*falseGateway) { return func(f *falseGateway) { f.renewRaw = body } }
	for _, c := range []struct {
		name   string
		set    func(*falseGateway)
		early  string
		code   string
		status int
		want   string
		page   int
		kept   bool // the provisional token stays
	}{
		{"code refused", nil, "provisoire", wrongDigits, http.StatusUnauthorized, french.T(wrongCode), toCode, true},
		{"provisoire expiré", nil, "perime", "123456", http.StatusUnprocessableEntity, french.T(connectExpired), toForm, false},
		{"occupé", answer(http.StatusConflict, refusedBusy), "provisoire", "123456", http.StatusUnprocessableEntity, french.T(renewBusy), toForm, false},
		{"au-delà du plafond", answer(http.StatusUnprocessableEntity, refusedOverCeiling), "provisoire", "123456", http.StatusUnprocessableEntity, french.T(renewOverCeiling), toForm, false},
		{"mot de passe à changer", answer(http.StatusForbidden, refusedPasswordExpired), "provisoire", "123456", http.StatusUnprocessableEntity, french.T(connectPasswordToChange), toForm, false},
		{"plus là", answer(http.StatusNotFound, refusedGrantNotFound), "provisoire", "123456", http.StatusUnprocessableEntity, french.T(renewGone), toSettings, false},
		{"plus vivante", answer(http.StatusConflict, refusedNotLive), "provisoire", "123456", http.StatusUnprocessableEntity, french.T(renewNotLive), toSettings, false},
		{"porte fermée", answer(http.StatusForbidden, refusedDoorClosed), "provisoire", "123456", http.StatusUnprocessableEntity, french.T(renewDoorClosed), toSettings, false},
		{"indisponible", answer(http.StatusServiceUnavailable, refusedUnavailable), "provisoire", "123456", http.StatusUnprocessableEntity, french.T(renewFailed), toSettings, false},
		{"invalide", answer(http.StatusBadRequest, refusedInvalid), "provisoire", "123456", http.StatusUnprocessableEntity, french.T(renewFailed), toSettings, false},
		{"refus inconnu", answer(http.StatusBadRequest, "autre"), "provisoire", "123456", http.StatusUnprocessableEntity, french.T(renewFailed), toSettings, false},
		{"connexion coupée", func(f *falseGateway) { f.renewCut = true }, "provisoire", "123456", http.StatusUnprocessableEntity, french.T(renewLost), toSettings, false},
		{"réponse vide", raw(`{}`), "provisoire", "123456", http.StatusUnprocessableEntity, french.T(renewLost), toSettings, false},
		{"réponse d'une autre", raw(`{"id":"x1","expires":"2027-01-03T12:00:00Z"}`), "provisoire", "123456", http.StatusUnprocessableEntity, french.T(renewLost), toSettings, false},
		{"réponse sans fin", raw(`{"id":"l1"}`), "provisoire", "123456", http.StatusUnprocessableEntity, french.T(renewLost), toSettings, false},
		{"réponse coupée", raw(`{"id":"l1","expires":"2027-`), "provisoire", "123456", http.StatusUnprocessableEntity, french.T(renewLost), toSettings, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var logs bytes.Buffer
			h, _, f := serverRenewLog(t, &logs)
			if c.set != nil {
				c.set(f)
			}
			res, body := submit(t, h, http.MethodPost, pathRenewCode, secondCookies(c.early), renewCodeForm(c.code), nil)
			for _, secret := range []string{c.early, c.code, gwSession} {
				if strings.Contains(logs.String(), secret) {
					t.Errorf("%q dans le journal", secret)
				}
			}
			if refused := strings.Contains(logs.String(), "code refused") && strings.Contains(logs.String(), "ip=192.0.2.1"); refused != (c.code == wrongDigits) {
				t.Errorf("journal : %s", logs.String())
			}
			if res.StatusCode != c.status || !strings.Contains(body, c.want) {
				t.Errorf("%d", res.StatusCode)
			}
			page := toSettings
			switch {
			case strings.Contains(body, onRenewCode) && strings.Contains(body, `<input type="hidden" name="jours" value="60">`):
				page = toCode
			case strings.Contains(body, onRenewForm) && strings.Contains(body, `required value="60">`):
				page = toForm
			case strings.Contains(body, onRenewCode) || strings.Contains(body, onRenewForm):
				page = -1
			}
			if page != c.page {
				t.Errorf("page %d", page)
			}
			if page == toSettings && !strings.Contains(body, "Peut lire votre boîte jusqu’au 04/12/2026") {
				t.Error("la fin que tient la passerelle n'est pas montrée")
			}
			if c.kept == dropped(res) || (c.kept && cookieNamed(res, cookieGrantSecond) != nil) {
				t.Errorf("jeton provisoire : %v", cookieNamed(res, cookieGrantSecond))
			}
			if got := f.renewed(); len(got) != 1 {
				t.Errorf("%d demandes", len(got))
			}
		})
	}
	t.Run("session refusée", func(t *testing.T) {
		h, _, f := serverRenew(t)
		f.renewStatus, f.renewError = http.StatusUnauthorized, gatewaySessionRefused
		res, _ := submit(t, h, http.MethodPost, pathRenewCode, secondCookies("provisoire"), renewCodeForm("123456"), nil)
		if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/connexion" || !dropped(res) {
			t.Errorf("%d %q", res.StatusCode, res.Header.Get("Location"))
		}
	})
}

// Nothing goes to the gateway to renew without the provisional token, a code, a lifetime it takes,
// or the browser's address.
func TestRenewCodeNotAsked(t *testing.T) {
	days := renewCodeForm("123456")
	days.Set("jours", "366")
	for _, c := range []struct {
		name    string
		cookies map[string]string
		form    url.Values
		status  int
		want    string
		page    string
		dropped bool
	}{
		{"sans jeton provisoire", sessionCookies(), renewCodeForm("123456"), http.StatusUnauthorized, french.T(connectExpired), onRenewForm, false},
		{"jeton provisoire vide", secondCookies(""), renewCodeForm("123456"), http.StatusUnauthorized, french.T(connectExpired), onRenewForm, false},
		{"sans code", secondCookies("provisoire"), renewCodeForm(" "), http.StatusUnprocessableEntity, french.T(connectNoCode), onRenewCode, false},
		{"code avec un tiret", secondCookies("provisoire"), renewCodeForm("123-456"), http.StatusUnprocessableEntity, french.T(wrongCode), onRenewCode, false},
		{"code trop long", secondCookies("provisoire"), renewCodeForm(strings.Repeat("1", 33)), http.StatusUnprocessableEntity, french.T(wrongCode), onRenewCode, false},
		{"durée refusée", secondCookies("provisoire"), days, http.StatusUnprocessableEntity, "Indiquez une durée de 1 à 365 jours.", onRenewForm, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, _, f := serverRenew(t)
			res, body := submit(t, h, http.MethodPost, pathRenewCode, c.cookies, c.form, nil)
			if res.StatusCode != c.status || !strings.Contains(body, c.want) || !strings.Contains(body, c.page) {
				t.Errorf("%d", res.StatusCode)
			}
			if dropped(res) != c.dropped {
				t.Error("jeton provisoire")
			}
			if got := f.renewed(); len(got) != 0 {
				t.Errorf("%+v", got)
			}
		})
	}
	t.Run("adresse inconnue", func(t *testing.T) {
		h, _, f := serverRenew(t)
		r := httptest.NewRequest(http.MethodPost, pathRenewCode, strings.NewReader(renewCodeForm("123456").Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.RemoteAddr = "@" // a local socket the front was not told to trust
		for k, v := range secondCookies("provisoire") {
			r.AddCookie(&http.Cookie{Name: k, Value: v})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), french.T(connectUnavailable)) {
			t.Errorf("%d", w.Code)
		}
		if got := f.renewed(); len(got) != 0 {
			t.Errorf("%+v", got)
		}
	})
}

// The code's step counts what Zimbra may have judged a wrong code: a code refused, and a renewal
// whose end is unknown; not a refusal that says the code was not tried, nor one after it was right.
// A renewal forgets the mistakes before it.
func TestRenewCodeAttempts(t *testing.T) {
	answer := func(status int, code string) func(*falseGateway) {
		return func(f *falseGateway) { f.renewStatus, f.renewError = status, code }
	}
	for _, c := range []struct {
		name    string
		set     func(*falseGateway)
		code    string
		counted bool
	}{
		{"renouvelée", nil, "123456", false},
		{"code refused", nil, wrongDigits, true},
		{"session refusée", answer(http.StatusUnauthorized, gatewaySessionRefused), "123456", false},
		{"occupé", answer(http.StatusConflict, refusedBusy), "123456", false},
		{"provisoire expiré", answer(http.StatusForbidden, refusedProvisionalExpired), "123456", false},
		{"mot de passe à changer", answer(http.StatusForbidden, refusedPasswordExpired), "123456", false},
		{"plus là", answer(http.StatusNotFound, refusedGrantNotFound), "123456", false},
		{"plus vivante", answer(http.StatusConflict, refusedNotLive), "123456", false},
		{"porte fermée", answer(http.StatusForbidden, refusedDoorClosed), "123456", false},
		{"indisponible", answer(http.StatusServiceUnavailable, refusedUnavailable), "123456", true},
		{"connexion coupée", func(f *falseGateway) { f.renewCut = true }, "123456", true},
		{"réponse vide", func(f *falseGateway) { f.renewRaw = `{}` }, "123456", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, _, f := serverRenew(t)
			send := func(code string) (*http.Response, string) {
				return submit(t, h, http.MethodPost, pathRenewCode, secondCookies("provisoire"), renewCodeForm(code), nil)
			}
			if c.set != nil {
				c.set(f)
			}
			for range 5 {
				send(c.code)
			}
			f.mu.Lock()
			f.renewStatus, f.renewError, f.renewCut, f.renewRaw = 0, "", false, ""
			f.mu.Unlock()
			want := http.StatusUnauthorized
			if c.counted {
				want = http.StatusTooManyRequests
			}
			res, body := send(wrongDigits)
			if res.StatusCode != want {
				t.Fatalf("%d", res.StatusCode)
			}
			if c.counted && (res.Header.Get("Retry-After") == "" || !strings.Contains(body, "essais. Réessayez dans") || !strings.Contains(body, onRenewCode)) {
				t.Error("page de l'attente")
			}
		})
	}
	t.Run("un renouvellement oublie les erreurs", func(t *testing.T) {
		h, _, _ := serverRenew(t)
		send := func(code string) int {
			res, _ := submit(t, h, http.MethodPost, pathRenewCode, secondCookies("provisoire"), renewCodeForm(code), nil)
			return res.StatusCode
		}
		for range 4 {
			send(wrongDigits)
		}
		if got := send("123456"); got != http.StatusSeeOther {
			t.Fatalf("%d", got)
		}
		for i := range 5 {
			if got := send(wrongDigits); got != http.StatusUnauthorized {
				t.Fatalf("%d : %d", i, got)
			}
		}
		if got := send(wrongDigits); got != http.StatusTooManyRequests {
			t.Fatalf("%d", got)
		}
	})
}

// The code's attempts count with the account the session opened, under the name its other forms
// share once they signed in here: a renewal the gateway did not judge gives its attempt back there,
// and a renewal that succeeds forgets the mistakes made there under another form of the name.
func TestRenewCountsWithTheAccount(t *testing.T) {
	for _, c := range []struct {
		name     string
		busy     bool
		status   int
		mistakes int // made after the renewals, before signing in again
	}{
		{"occupé", true, http.StatusUnprocessableEntity, 0},
		{"renouvelée", false, http.StatusSeeOther, 4},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := &accounts{withSession: &withSession{Store: demo.New(gwNow)}, entered: make(chan string), release: make(chan struct{})}
			if err := st.Store.WriteTimezone(context.Background(), "UTC"); err != nil {
				t.Fatal(err)
			}
			st.security.state = mail.TwoFactor{Available: true, Enabled: true, AppPasswords: true}
			st.security.apps = []mail.AppPassword{appPassword(mcpPrefix+"Claude", 30*24*time.Hour)}
			s := testServer(t, aliases{st}, "")
			s.now = func() time.Time { return gwNow }
			f := newFalseGateway(t)
			f.known = "jeton-camille#session"
			f.add(liveGrant("l1", "Claude"))
			if c.busy {
				f.renewStatus, f.renewError = http.StatusConflict, refusedBusy
			}
			s.UseGateway(f.socket)
			h := s.Handler()
			try := func(account, password string) int {
				res, _ := submit(t, h, http.MethodPost, "/ng/connexion", map[string]string{cookieCSRF: tokenCSRFTest},
					url.Values{"csrf": {tokenCSRFTest}, "compte": {account}, "motdepasse": {password}}, nil)
				return res.StatusCode
			}
			for _, form := range []string{"cam", " Camille@Exemple.fr "} {
				if code := try(form, "bon mot de passe"); code != http.StatusSeeOther {
					t.Fatalf("%q: %d", form, code)
				}
			}
			for i, form := range []string{"cam", "camille@exemple.fr", "CAM", "camille@exemple.fr"} {
				if code := try(form, "faux"); code != http.StatusUnauthorized {
					t.Fatalf("échec %d : %d", i, code)
				}
			}
			cookies := map[string]string{cookieCSRF: tokenCSRFTest, cookieSession: sealedSession("jeton-camille#session"), cookieGrantSecond: "provisoire"}
			for i := range 3 {
				if res, _ := submit(t, h, http.MethodPost, pathRenewCode, cookies, renewCodeForm("123456"), nil); res.StatusCode != c.status {
					t.Fatalf("renouvellement %d : %d", i, res.StatusCode)
				}
			}
			for i := range c.mistakes {
				if code := try("cam", "faux"); code != http.StatusUnauthorized {
					t.Fatalf("échec après %d : %d", i, code)
				}
			}
			if code := try("cam", "bon mot de passe"); code != http.StatusSeeOther {
				t.Errorf("connexion : %d", code)
			}
		})
	}
}

// The lifetime is read as a creation reads it, without the spaces around it.
func TestRenewDaysSpaced(t *testing.T) {
	h, _, f := serverRenew(t)
	form := renewForm("second facteur")
	form.Set("jours", " 60 ")
	res, body := submit(t, h, http.MethodPost, pathRenew, sessionCookies(), form, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `<input type="hidden" name="jours" value="60">`) {
		t.Fatalf("mot de passe : %d", res.StatusCode)
	}
	code := renewCodeForm("123456")
	code.Set("jours", " 60 ")
	res, _ = submit(t, h, http.MethodPost, pathRenewCode, secondCookies("provisoire"), code, nil)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("code : %d", res.StatusCode)
	}
	if got := f.renewed(); len(got) != 1 || got[0].Days != 60 {
		t.Errorf("%+v", got)
	}
}

// The client of front.sock does not ask without the browser's address, which the gateway requires:
// the steps before refuse first, and this holds even if they no longer did.
func TestGatewayAsksWithTheAddress(t *testing.T) {
	f := newFalseGateway(t)
	s, err := New(&withSession{Store: demo.New(gwNow)}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.UseGateway(f.socket)
	r := httptest.NewRequest(http.MethodPost, pathRenewCode, nil)
	r.RemoteAddr = "@" // a local socket the front was not told to trust
	if _, err := s.gatewayRenew(r, gatewayRenewRequest{ID: "l1", Days: 60}); !errors.Is(err, errGateway) {
		t.Errorf("renouvellement : %v", err)
	}
	if _, err := s.gatewayCreate(r, gatewayCreateRequest{}); !errors.Is(err, errGateway) {
		t.Errorf("création : %v", err)
	}
	if got := f.asked(); len(got) != 0 {
		t.Errorf("%q", got)
	}
}
