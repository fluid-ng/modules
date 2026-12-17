// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

const (
	pathConnectNew  = "/ng/reglages/securite/applications-connectees/nouvelle"
	pathConnectCode = "/ng/reglages/securite/applications-connectees/code"
	linkConnect     = `href="/ng/reglages/securite/applications-connectees/nouvelle"`

	// What tells the pages apart.
	onForm = `action="/ng/reglages/securite/applications-connectees/nouvelle"`
	onCode = `action="/ng/reglages/securite/applications-connectees/code"`

	wrongSecret = "Mauvais-Secret-17" // a password Zimbra refuses
	wrongDigits = "654321"            // a code Zimbra refuses
)

// grantForm is a whole form: two folders, a label, the last year, thirty days, one network.
func grantForm() url.Values {
	return url.Values{"csrf": {tokenCSRFTest}, "nom": {"Assistant"}, "chercher": {"1"}, "lire": {"1"},
		"perimetre": {"dossiers"}, "dossier": {"/Inbox", "/Archives"}, "etiquette": {"Planning"},
		"periode": {"fenetre"}, "fenetre": {"365"}, "depuis": {""}, "jours": {"30"}, "reseau": {"192.0.2.0/24"}}
}

func withPassword(v url.Values, password string) url.Values {
	v.Set("motdepasse", password)
	return v
}

func withCode(v url.Values, code string) url.Values {
	v.Set("code", code)
	return v
}

// secondCookies are the session's, with the provisional token of the password's step.
func secondCookies(early string) map[string]string {
	c := sessionCookies()
	c[cookieGrantSecond] = early
	return c
}

// dropped says whether the answer forgets the provisional token.
func dropped(res *http.Response) bool {
	c := cookieNamed(res, cookieGrantSecond)
	return c != nil && c.MaxAge < 0
}

// The card offers to connect an application when the door is open and the second factor active
// with its application passwords, after a visit too. Door open, it otherwise says why not; door
// closed, it says nothing of it.
func TestConnectOffered(t *testing.T) {
	h, st, f := serverGateway(t)
	if body := readSecurity(t, h); !strings.Contains(body, linkConnect+`>Connecter une application</a>`) {
		t.Error("pas de lien")
	}
	if _, body := visitFromPage(t, h); !strings.Contains(body, linkConnect) {
		t.Error("visite : pas de lien")
	}
	for _, c := range []struct {
		state mail.TwoFactor
		why   string
	}{
		{mail.TwoFactor{Available: true}, french.T(connectNoSecondFactor)},
		{mail.TwoFactor{Available: true, Enabled: true}, french.T(connectNoAppPasswords)},
	} {
		st.security.state = c.state
		if body := readSecurity(t, h); strings.Contains(body, linkConnect) || !strings.Contains(body, c.why) {
			t.Errorf("%+v", c.state)
		}
	}
	f.door = false
	f.add(liveGrant("l1", "Claude"))
	st.security.state = mail.TwoFactor{Available: true}
	body := readSecurity(t, h)
	if !strings.Contains(body, "<strong>Claude</strong>") || strings.Contains(body, linkConnect) || strings.Contains(body, french.T(connectNoSecondFactor)) {
		t.Error("porte fermée")
	}
}

// The form offers the account's own folders of mail, and its labels; the search and the reading
// checked, thirty days.
func TestConnectForm(t *testing.T) {
	h, st, f := serverGateway(t)
	st.moreFolders = []mail.Folder{
		{ID: "20", Name: "Clients", Path: "/Inbox/Clients"},
		{ID: "21", Name: "Partagé", Path: "/Partagé", Share: true},
		{ID: "22", Name: "Agenda", Path: "/Agenda", View: "appointment"},
		{ID: "23", Name: "Jeté", Path: "/Trash/Jeté", Trash: true},
		{ID: "24", Name: "Pourriel", Path: "/Pourriel", Icon: "junk"},
		{ID: "25", Name: "Poubelle", Path: "/Poubelle", Icon: "trash"},
	}
	res, body := submit(t, h, http.MethodGet, pathConnectNew, sessionCookies(), nil, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	for _, want := range []string{onForm, `name="nom" maxlength="64" required value=""`,
		`name="chercher" value="1" checked>`, `name="lire" value="1" checked>`, `name="perimetre" value="tout" checked>`,
		`name="dossier" value="/Inbox">`, `name="dossier" value="/Archives">`, `name="dossier" value="/Sent">`,
		`name="dossier" value="/Inbox/Clients">`, `<option value="Planning">Planning</option>`, `name="periode" value="" checked>`,
		`name="jours" type="number" min="1" max="365" required value="90">`, `name="motdepasse" type="password"`} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	for _, not := range []string{`value="/Junk"`, `value="/Trash"`, `value="/Partagé"`, `value="/Agenda"`, `value="/Trash/Jeté"`,
		`value="/Pourriel"`, `value="/Poubelle"`, `name="dossier" value="">`, `name="code"`, onCode} {
		if strings.Contains(body, not) {
			t.Errorf("en trop : %s", not)
		}
	}
	if got := f.asked(); !slices.Equal(got, []string{gatewayPathGrants}) {
		t.Errorf("%q", got)
	}
}

// The form offers the longest duration the domain allows, and no longer one: the ceiling the gateway tells, or
// 365 days when it tells none. Creating and renewing read it alike.
func TestGrantFormCeiling(t *testing.T) {
	for _, c := range []struct {
		name string
		max  int
		want int // the longest the form offers
		days int // the length it proposes: 90 days, or the ceiling when that is shorter
	}{{"sans plafond dit", 0, 365, 90}, {"90 jours", 90, 90, 90}, {"30 jours", 30, 30, 30}, {"60 jours", 60, 60, 60}, {"un an", 365, 365, 90}, {"plus que le plus long", 400, 365, 90}} {
		t.Run(c.name, func(t *testing.T) {
			h, _, f := serverRenew(t)
			f.maxDays = c.max
			_, body := submit(t, h, http.MethodGet, pathConnectNew, sessionCookies(), nil, nil)
			if want := fmt.Sprintf(`(%d au plus)</label>`, c.want); !strings.Contains(body, want) || !strings.Contains(body, fmt.Sprintf(`name="jours" type="number" min="1" max="%d" required`, c.want)) {
				t.Errorf("création : %d jours attendus", c.want)
			}
			if want := fmt.Sprintf(`required value="%d">`, c.days); !strings.Contains(body, want) {
				t.Errorf("création : %d jours proposés attendus", c.days)
			}
			_, body = submit(t, h, http.MethodGet, pathRenew+"?id=l1", sessionCookies(), nil, nil)
			if want := fmt.Sprintf(`(%d au plus)</label>`, c.want); !strings.Contains(body, want) || !strings.Contains(body, fmt.Sprintf(`name="jours" type="number" min="1" max="%d" required`, c.want)) {
				t.Errorf("renouvellement : %d jours attendus", c.want)
			}
			if want := fmt.Sprintf(`required value="%d">`, c.days); !strings.Contains(body, want) {
				t.Errorf("renouvellement : %d jours proposés attendus", c.days)
			}
		})
	}
}

// Without the gateway, nothing of it answers; without the login of Zimbra, the form does not show.
func TestConnectWithoutGateway(t *testing.T) {
	h, _ := serverSession(t)
	for _, c := range []struct {
		method, path string
		form         url.Values
	}{
		{http.MethodGet, pathConnectNew, nil},
		{http.MethodPost, pathConnectNew, withPassword(grantForm(), "second facteur")},
		{http.MethodPost, pathConnectCode, withCode(grantForm(), "123456")},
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
	if res, _ := submit(t, s.Handler(), http.MethodGet, pathConnectNew, sessionCookies(), nil, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("sans authentification : %d", res.StatusCode)
	}
	if got := f.asked(); len(got) != 0 {
		t.Errorf("%q", got)
	}
}

// The form, and the password, are refused when the account may not connect an application: the
// page of the settings says why, and the password is not tried.
func TestConnectRefused(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(*withSession, *falseGateway)
		want string
	}{
		{"porte fermée", func(_ *withSession, f *falseGateway) { f.door = false }, french.T(connectDoorClosed)},
		{"sans double authentification", func(st *withSession, _ *falseGateway) {
			st.security.state = mail.TwoFactor{Available: true}
		}, french.T(connectNoSecondFactor)},
		{"sans mots de passe d'application", func(st *withSession, _ *falseGateway) {
			st.security.state = mail.TwoFactor{Available: true, Enabled: true}
		}, french.T(connectNoAppPasswords)},
		{"passerelle muette", func(_ *withSession, f *falseGateway) { f.down = true }, french.T(connectUnavailable)},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, st, f := serverGateway(t)
			c.set(st, f)
			for _, form := range []url.Values{nil, withPassword(grantForm(), "second facteur")} {
				method := http.MethodGet
				if form != nil {
					method = http.MethodPost
				}
				res, body := submit(t, h, method, pathConnectNew, sessionCookies(), form, nil)
				if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, c.want) || strings.Contains(body, onForm) {
					t.Errorf("%s : %d", method, res.StatusCode)
				}
			}
			if len(st.devicesSeen) != 0 {
				t.Error("mot de passe essayé")
			}
		})
	}
	t.Run("formulaire refusé", func(t *testing.T) {
		h, st, _ := serverGateway(t)
		form := withPassword(grantForm(), "second facteur")
		form.Set("jours", "366")
		res, body := submit(t, h, http.MethodPost, pathConnectNew, sessionCookies(), form, nil)
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Indiquez une durée de 1 à 365 jours.") || !strings.Contains(body, onForm) {
			t.Errorf("%d", res.StatusCode)
		}
		if len(st.devicesSeen) != 0 || cookieNamed(res, cookieGrantSecond) != nil {
			t.Error("mot de passe essayé")
		}
	})
	t.Run("session refusée", func(t *testing.T) {
		h, _, f := serverGateway(t)
		f.listStatus, f.listError = http.StatusUnauthorized, gatewaySessionRefused
		res, _ := submit(t, h, http.MethodGet, pathConnectNew, sessionCookies(), nil, nil)
		if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/ng/connexion") {
			t.Errorf("%d", res.StatusCode)
		}
		// Straight to the sign-in: the page of the settings would ask the gateway again.
		if got := f.asked(); len(got) != 1 {
			t.Errorf("passerelle demandée %d fois : %q", len(got), got)
		}
	})
	t.Run("double authentification illisible", func(t *testing.T) {
		h, st, _ := serverGateway(t)
		st.security.stateErr = errTest
		if res, body := submit(t, h, http.MethodGet, pathConnectNew, sessionCookies(), nil, nil); res.StatusCode != http.StatusInternalServerError || strings.Contains(body, onForm) {
			t.Errorf("%d", res.StatusCode)
		}
	})
	t.Run("dossiers illisibles", func(t *testing.T) {
		h, st, _ := serverGateway(t)
		st.expire = true
		if res, _ := submit(t, h, http.MethodGet, pathConnectNew, sessionCookies(), nil, nil); res.StatusCode != http.StatusSeeOther {
			t.Errorf("%d", res.StatusCode)
		}
	})
	t.Run("sans CSRF", func(t *testing.T) {
		h, st, f := serverGateway(t)
		form := withPassword(grantForm(), "second facteur")
		form.Del("csrf")
		if res, _ := submit(t, h, http.MethodPost, pathConnectNew, sessionCookies(), form, nil); res.StatusCode != http.StatusForbidden {
			t.Errorf("%d", res.StatusCode)
		}
		form = withCode(grantForm(), "123456")
		form.Del("csrf")
		if res, _ := submit(t, h, http.MethodPost, pathConnectCode, secondCookies("provisoire"), form, nil); res.StatusCode != http.StatusForbidden {
			t.Errorf("%d", res.StatusCode)
		}
		if len(st.devicesSeen) != 0 || len(f.asked()) != 0 {
			t.Error("demande faite")
		}
	})
	t.Run("identité illisible", func(t *testing.T) {
		h, st, f := serverGateway(t)
		st.security.identityErr = errTest
		if res, _ := submit(t, h, http.MethodPost, pathConnectNew, sessionCookies(), withPassword(grantForm(), "second facteur"), nil); res.StatusCode != http.StatusInternalServerError {
			t.Errorf("mot de passe : %d", res.StatusCode)
		}
		if res, _ := submit(t, h, http.MethodPost, pathConnectCode, secondCookies("provisoire"), withCode(grantForm(), "123456"), nil); res.StatusCode != http.StatusInternalServerError {
			t.Errorf("code : %d", res.StatusCode)
		}
		if len(st.devicesSeen) != 0 || len(f.created()) != 0 {
			t.Error("demande faite")
		}
	})
}

// The password is tried without the browser's trusted device, so that the code is truly asked; the
// provisional token waits in its cookie, the form in the page of the code. Neither the password nor
// the token is in the page.
func TestConnectPassword(t *testing.T) {
	h, st, f := serverGateway(t)
	cookies := sessionCookies()
	cookies[cookieDevice] = encodeDevice("camille.bernard@exemple.fr", mail.Device{ID: "appareil", Token: "confiance"})
	res, body := submit(t, h, http.MethodPost, pathConnectNew, cookies, withPassword(grantForm(), "second facteur"), nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	if got := st.devicesSeen; len(got) != 1 || got[0] != (mail.Device{}) {
		t.Errorf("%+v", got)
	}
	c := cookieNamed(res, cookieGrantSecond)
	if c == nil || c.Value != "provisoire" || c.MaxAge != 300 || !c.HttpOnly || c.Path != "/ng/" || c.SameSite != http.SameSiteLaxMode {
		t.Errorf("%+v", c)
	}
	for _, want := range []string{onCode, `name="nom" value="Assistant"`, `name="chercher" value="1"`, `name="lire" value="1"`,
		`name="perimetre" value="dossiers"`, `name="dossier" value="/Inbox"`, `name="dossier" value="/Archives"`,
		`name="etiquette" value="Planning"`, `name="periode" value="fenetre"`, `name="fenetre" value="365"`, `name="depuis" value=""`,
		`name="jours" value="30"`, `name="reseau" value="192.0.2.0/24"`, `id="cx-code" name="code"`,
		"« Assistant » : chercher et lire ; 2 dossiers choisis, les messages étiquetés « Planning », les 365 derniers jours ; pendant 30 jours ; seulement depuis 192.0.2.0/24."} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	for _, not := range []string{"second facteur", "provisoire", `name="motdepasse"`, onForm} {
		if strings.Contains(body, not) {
			t.Errorf("en trop : %s", not)
		}
	}
	if got := f.asked(); !slices.Equal(got, []string{gatewayPathGrants}) {
		t.Errorf("%q", got)
	}
}

// A password that does not lead to the code gives the form again, with what was typed, or the page
// of the settings when the account cannot go on; the password is never in the page.
func TestConnectPasswordRefused(t *testing.T) {
	unreached := fmt.Errorf("%w : essai", mail.ErrUnreached)
	for _, c := range []struct {
		name, password string
		loginErr       error
		status         int
		want           string
		form           bool // the form again
	}{
		{"faux", wrongSecret, nil, http.StatusUnauthorized, french.T(wrongPassword), true},
		{"à changer", "à changer", nil, http.StatusForbidden, french.T(connectPasswordToChange), true},
		{"périmé", pwExpired, nil, http.StatusForbidden, french.T(connectPasswordToChange), true},
		{"à activer", "à activer", nil, http.StatusUnprocessableEntity, french.T(connectNoSecondFactor), false},
		{"sans second facteur", "bon mot de passe", nil, http.StatusUnprocessableEntity, french.T(connectNoSecondFactor), false},
		{"injoignable", "Secret-Unique-42", unreached, http.StatusBadGateway, french.T(connectMailbox), true},
		{"autre échec", "Secret-Unique-42", errTest, http.StatusBadGateway, french.T(connectMailbox), true},
		{"vide", "", nil, http.StatusUnprocessableEntity, french.T(connectNoPassword), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var logs bytes.Buffer
			h, st, _ := serverGatewayLog(t, &logs)
			st.security.loginErr = c.loginErr
			res, body := submit(t, h, http.MethodPost, pathConnectNew, sessionCookies(), withPassword(grantForm(), c.password), nil)
			if res.StatusCode != c.status || !strings.Contains(body, c.want) {
				t.Errorf("%d", res.StatusCode)
			}
			if form := strings.Contains(body, `name="nom" maxlength="64" required value="Assistant"`); form != c.form {
				t.Errorf("formulaire : %v", form)
			}
			if c.form {
				for _, want := range []string{`name="chercher" value="1" checked>`, `name="lire" value="1" checked>`,
					`name="perimetre" value="dossiers" checked>`, `name="dossier" value="/Inbox" checked>`,
					`name="dossier" value="/Archives" checked>`, `name="dossier" value="/Sent">`, `<option value="Planning" selected>`,
					`name="periode" value="fenetre" checked>`, `name="fenetre" type="number" min="1" max="36500" value="365"`,
					`name="jours" type="number" min="1" max="365" required value="30">`, `name="reseau" value="192.0.2.0/24"`} {
					if !strings.Contains(body, want) {
						t.Errorf("manque %s", want)
					}
				}
			}
			if c.password != "" && (strings.Contains(body, c.password) || strings.Contains(logs.String(), c.password)) {
				t.Error("mot de passe dans la page ou le journal")
			}
			if wrong := strings.Contains(logs.String(), "password refused") && strings.Contains(logs.String(), "ip=192.0.2.1"); wrong != (c.password == wrongSecret) {
				t.Errorf("journal : %s", logs.String())
			}
			if cookieNamed(res, cookieGrantSecond) != nil || strings.Contains(body, onCode) {
				t.Error("le code demandé")
			}
			if c.password == "" && len(st.devicesSeen) != 0 {
				t.Error("mot de passe vide essayé")
			}
			if want := c.password == "bon mot de passe"; want != slices.Equal(st.signedOut, []string{"jeton-camille.bernard@exemple.fr"}) {
				t.Errorf("%q", st.signedOut)
			}
		})
	}
}

// The password's step counts against the attempts of login what may have tested a wrong password:
// not a right one, nor what Zimbra did not judge.
func TestConnectPasswordAttempts(t *testing.T) {
	for _, c := range []struct {
		name, password string
		loginErr       error
		counted        bool
	}{
		{"bon", "second facteur", nil, false},
		{"faux", wrongSecret, nil, true},
		{"à changer", "à changer", nil, false},
		{"périmé", pwExpired, nil, false},
		{"à activer", "à activer", nil, false},
		{"sans second facteur", "bon mot de passe", nil, false},
		{"injoignable", "x", fmt.Errorf("%w : essai", mail.ErrUnreached), false},
		{"autre échec", "x", errTest, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, st, _ := serverGateway(t)
			send := func(password string) (*http.Response, string) {
				return submit(t, h, http.MethodPost, pathConnectNew, sessionCookies(), withPassword(grantForm(), password), nil)
			}
			st.security.loginErr = c.loginErr
			for range 5 {
				send(c.password)
			}
			st.security.loginErr = nil
			want := http.StatusUnauthorized
			if c.counted {
				want = http.StatusTooManyRequests
			}
			res, body := send(wrongSecret)
			if res.StatusCode != want {
				t.Fatalf("%d", res.StatusCode)
			}
			if c.counted && (res.Header.Get("Retry-After") == "" || !strings.Contains(body, "essais. Réessayez dans") || !strings.Contains(body, onForm)) {
				t.Error("page de l'attente")
			}
		})
	}
}

// The code goes to the gateway with the provisional token and the form; its token is shown once,
// never kept by the browser nor written in the log, with the two sentences.
func TestConnectCode(t *testing.T) {
	var logs bytes.Buffer
	h, st, f := serverGatewayLog(t, &logs)
	res, body := submit(t, h, http.MethodPost, pathConnectCode, secondCookies("provisoire"), withCode(grantForm(), "123 456"), nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	if got := res.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control %q", got)
	}
	for _, want := range []string{"<h2>Assistant</h2>", "<code>" + gwToken + "</code>",
		`data-action="copier" data-copier="` + gwToken + `" data-annonce="Jeton copié."`,
		"Donnez ce jeton à l’application. Il ne s’affichera plus. Il vaut jusqu’au 04/12/2026.",
		"Ce jeton ouvre la lecture de votre boîte à l’application qui le détient. L’application envoie ce qu’elle lit au modèle d’IA de son choix ; Fluid-NG ne peut pas le vérifier."} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	// The copy button announces its own text: front.js would otherwise say « Address copied: »
	// followed by the token.
	if front, err := os.ReadFile("static/front.js"); err != nil || !strings.Contains(string(front), "announce(copy.dataset.annonce || Tf('Address copied: %s.', text))") {
		t.Errorf("front.js n'annonce pas le texte du bouton : %v", err)
	}
	if !dropped(res) {
		t.Error("jeton provisoire gardé")
	}
	want := gatewayCreateRequest{gatewayCommon: gatewayCommon{Session: gwSession, Client: "192.0.2.1"}, Early: "provisoire",
		Code: "123456", Name: "Assistant", Scopes: []string{scopeSearch, scopeRead}, Folders: []string{"Inbox", "Archives"},
		Label: "Planning", WindowDays: 365, Days: 30, AllowedFrom: "192.0.2.0/24"}
	if got := f.created(); len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Errorf("%+v", got)
	}
	if got := f.asked(); !slices.Equal(got, []string{gatewayPathCreate}) {
		t.Errorf("%q", got)
	}
	log := logs.String()
	if !strings.Contains(log, "grant created") || !strings.Contains(log, "grant=n1") {
		t.Error(log)
	}
	for _, secret := range []string{gwToken, "provisoire", "123456", "123 456", gwSession} {
		if strings.Contains(log, secret) {
			t.Errorf("%q dans le journal", secret)
		}
	}
	// The end, in the account's zone: 12:00 UTC is already the next day in Auckland.
	if err := st.Store.WriteTimezone(context.Background(), "Pacific/Auckland"); err != nil {
		t.Fatal(err)
	}
	_, body = submit(t, h, http.MethodPost, pathConnectCode, secondCookies("provisoire"), withCode(grantForm(), "123456"), nil)
	if !strings.Contains(body, "Il vaut jusqu’au 05/12/2026.") {
		t.Error("fuseau")
	}
	// The name shown is the one the gateway wrote.
	f.createRaw = `{"id":"n2","name":"Nom écrit","app_password":"MCP — Nom écrit","expires":"2026-12-04T12:00:00Z","token":"` + gwToken + `"}`
	_, body = submit(t, h, http.MethodPost, pathConnectCode, secondCookies("provisoire"), withCode(grantForm(), "123456"), nil)
	if !strings.Contains(body, "<h2>Nom écrit</h2>") {
		t.Error("nom")
	}
}

// A creation that does not happen says what to do: the code again, the form again with what to
// fix, or the page of the settings with what may remain. The token of an answer that cannot serve
// is never shown. The two cases of an answer lost: the connection cut, and an answer without the
// token.
func TestConnectCodeRefused(t *testing.T) {
	const (
		toCode = iota
		toForm
		toSettings
	)
	type refusal struct {
		name   string
		set    func(*falseGateway)
		early  string
		code   string
		status int
		want   string
		page   int
		kept   bool // the provisional token stays
	}
	answer := func(status int, code string) func(*falseGateway) {
		return func(f *falseGateway) { f.createStatus, f.createError = status, code }
	}
	raw := func(body string) func(*falseGateway) { return func(f *falseGateway) { f.createRaw = body } }
	partial, lost := connectPartial(french, "Assistant"), connectLost(french, "Assistant")
	cases := []refusal{
		{"code refused", nil, "provisoire", wrongDigits, http.StatusUnauthorized, french.T(wrongCode), toCode, true},
		{"provisoire expiré", nil, "perime", "123456", http.StatusUnprocessableEntity, french.T(connectExpired), toForm, false},
		{"au-delà du plafond", answer(http.StatusUnprocessableEntity, refusedOverCeiling), "provisoire", "123456", http.StatusUnprocessableEntity, french.T(connectOverCeiling), toForm, false},
		{"porte fermée", answer(http.StatusForbidden, refusedDoorClosed), "provisoire", "123456", http.StatusUnprocessableEntity, french.T(connectDoorClosed), toSettings, false},
		{"indisponible", answer(http.StatusServiceUnavailable, refusedUnavailable), "provisoire", "123456", http.StatusUnprocessableEntity, partial, toSettings, false},
		{"refus inconnu", answer(http.StatusBadRequest, "autre"), "provisoire", "123456", http.StatusUnprocessableEntity, partial, toSettings, false},
		{"401 sans session_refused", answer(http.StatusUnauthorized, "autre"), "provisoire", "123456", http.StatusUnprocessableEntity, partial, toSettings, false},
		{"connexion coupée", func(f *falseGateway) { f.createCut = true }, "provisoire", "123456", http.StatusUnprocessableEntity, lost, toSettings, false},
		{"réponse sans jeton", raw(`{"id":"n1","name":"Assistant","app_password":"MCP — Assistant"}`), "provisoire", "123456", http.StatusUnprocessableEntity, lost, toSettings, false},
		{"réponse sans identifiant", raw(`{"name":"Assistant","token":"` + gwToken + `"}`), "provisoire", "123456", http.StatusUnprocessableEntity, lost, toSettings, false},
		{"réponse vide", raw(`{}`), "provisoire", "123456", http.StatusUnprocessableEntity, lost, toSettings, false},
		{"réponse coupée", raw(`{"id":"n1","token":"` + gwToken[:20]), "provisoire", "123456", http.StatusUnprocessableEntity, lost, toSettings, false},
	}
	for code, message := range connectRefusals {
		cases = append(cases, refusal{code, answer(http.StatusUnprocessableEntity, code), "provisoire", "123456", http.StatusUnprocessableEntity, french.T(message), toForm, false})
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var logs bytes.Buffer
			h, _, f := serverGatewayLog(t, &logs)
			if c.set != nil {
				c.set(f)
			}
			res, body := submit(t, h, http.MethodPost, pathConnectCode, secondCookies(c.early), withCode(grantForm(), c.code), nil)
			for _, secret := range []string{gwToken[:20], c.early, c.code, gwSession} {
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
			case strings.Contains(body, onCode) && strings.Contains(body, `name="nom" value="Assistant"`):
				page = toCode
			case strings.Contains(body, onForm) && strings.Contains(body, `name="nom" maxlength="64" required value="Assistant"`):
				page = toForm
			case strings.Contains(body, onCode) || strings.Contains(body, onForm):
				page = -1
			}
			if page != c.page {
				t.Errorf("page %d", page)
			}
			if c.kept == dropped(res) || (c.kept && cookieNamed(res, cookieGrantSecond) != nil) {
				t.Errorf("jeton provisoire : %v", cookieNamed(res, cookieGrantSecond))
			}
			if strings.Contains(body, gwToken[:20]) {
				t.Error("jeton montré")
			}
			if got := f.created(); len(got) != 1 {
				t.Errorf("%d demandes", len(got))
			}
		})
	}
	t.Run("session refusée", func(t *testing.T) {
		h, _, f := serverGateway(t)
		f.createStatus, f.createError = http.StatusUnauthorized, gatewaySessionRefused
		res, _ := submit(t, h, http.MethodPost, pathConnectCode, secondCookies("provisoire"), withCode(grantForm(), "123456"), nil)
		if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/connexion" || !dropped(res) {
			t.Errorf("%d %q", res.StatusCode, res.Header.Get("Location"))
		}
	})
}

// Nothing goes to the gateway without the provisional token, a code, a form it takes, or the
// browser's address.
func TestConnectCodeNotAsked(t *testing.T) {
	folders := make([]string, 300)
	for i := range folders {
		folders[i] = fmt.Sprintf("/dossier-numero-%03d-de-l-essai", i)
	}
	tooMany := withCode(grantForm(), "123456")
	tooMany["dossier"] = folders
	days := withCode(grantForm(), "123456")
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
		{"sans jeton provisoire", sessionCookies(), withCode(grantForm(), "123456"), http.StatusUnauthorized, french.T(connectExpired), onForm, false},
		{"jeton provisoire vide", secondCookies(""), withCode(grantForm(), "123456"), http.StatusUnauthorized, french.T(connectExpired), onForm, false},
		{"sans code", secondCookies("provisoire"), withCode(grantForm(), " "), http.StatusUnprocessableEntity, french.T(connectNoCode), onCode, false},
		{"code avec un tiret", secondCookies("provisoire"), withCode(grantForm(), "123-456"), http.StatusUnprocessableEntity, french.T(wrongCode), onCode, false},
		{"code trop long", secondCookies("provisoire"), withCode(grantForm(), strings.Repeat("1", 33)), http.StatusUnprocessableEntity, french.T(wrongCode), onCode, false},
		{"durée refusée", secondCookies("provisoire"), days, http.StatusUnprocessableEntity, "Indiquez une durée de 1 à 365 jours.", onForm, true},
		{"trop de dossiers", secondCookies("provisoire"), tooMany, http.StatusUnprocessableEntity, french.T(connectTooLarge), onForm, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, _, f := serverGateway(t)
			res, body := submit(t, h, http.MethodPost, pathConnectCode, c.cookies, c.form, nil)
			if res.StatusCode != c.status || !strings.Contains(body, c.want) || !strings.Contains(body, c.page) {
				t.Errorf("%d", res.StatusCode)
			}
			if dropped(res) != c.dropped {
				t.Error("jeton provisoire")
			}
			if got := f.asked(); len(got) != 0 {
				t.Errorf("%q", got)
			}
		})
	}
	t.Run("adresse inconnue", func(t *testing.T) {
		h, _, f := serverGateway(t)
		form := withCode(grantForm(), "123456")
		r := httptest.NewRequest(http.MethodPost, pathConnectCode, strings.NewReader(form.Encode()))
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
		if got := f.asked(); len(got) != 0 {
			t.Errorf("%q", got)
		}
	})
}

// A request of gatewayMaxAsked bytes goes to the gateway; one byte more is not sent.
func TestConnectAskedBound(t *testing.T) {
	size := func(folders []string) int {
		b, err := json.Marshal(gatewayCreateRequest{gatewayCommon: gatewayCommon{Session: gwSession, Client: "192.0.2.1"},
			Early: "provisoire", Code: "123456", Name: "Assistant", Scopes: []string{scopeSearch, scopeRead}, Folders: folders,
			Label: "Planning", WindowDays: 365, Days: 30, AllowedFrom: "192.0.2.0/24"})
		if err != nil {
			t.Fatal(err)
		}
		return len(b)
	}
	for _, target := range []int{gatewayMaxAsked, gatewayMaxAsked + 1} {
		folders := []string{"Inbox"}
		for size(append(folders, strings.Repeat("x", 100))) <= target-10 {
			folders = append(folders, strings.Repeat("x", 100))
		}
		folders = append(folders, strings.Repeat("y", target-size(folders)-3)) // `,""` and the name
		if size(folders) != target {
			t.Fatalf("%d bytes, not %d", size(folders), target)
		}
		form := withCode(grantForm(), "123456")
		form["dossier"] = nil
		for _, path := range folders {
			form.Add("dossier", "/"+path)
		}
		h, _, f := serverGateway(t)
		res, body := submit(t, h, http.MethodPost, pathConnectCode, secondCookies("provisoire"), form, nil)
		sent := len(f.created()) == 1
		if sent != (target == gatewayMaxAsked) {
			t.Errorf("%d bytes: sent %v", target, sent)
		}
		if !sent && (res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, french.T(connectTooLarge))) {
			t.Errorf("%d", res.StatusCode)
		}
	}
}

// The code's step counts what Zimbra may have judged a wrong code: a code refused, and a creation
// whose end is unknown; not a refusal before the code was sent, nor one after it was right. A
// creation forgets the mistakes before it.
func TestConnectCodeAttempts(t *testing.T) {
	answer := func(status int, code string) func(*falseGateway) {
		return func(f *falseGateway) { f.createStatus, f.createError = status, code }
	}
	folders := make([]string, 300)
	for i := range folders {
		folders[i] = fmt.Sprintf("/dossier-numero-%03d-de-l-essai", i)
	}
	cases := []struct {
		name    string
		set     func(*falseGateway)
		folders []string
		code    string
		counted bool
	}{
		{"créée", nil, nil, "123456", false},
		{"code refused", nil, nil, wrongDigits, true},
		{"porte fermée", answer(http.StatusForbidden, refusedDoorClosed), nil, "123456", false},
		{"session refusée", answer(http.StatusUnauthorized, gatewaySessionRefused), nil, "123456", false},
		{"trop de dossiers", nil, folders, "123456", false},
		{"indisponible", answer(http.StatusServiceUnavailable, refusedUnavailable), nil, "123456", true},
		{"connexion coupée", func(f *falseGateway) { f.createCut = true }, nil, "123456", true},
		{"réponse sans jeton", func(f *falseGateway) { f.createRaw = `{}` }, nil, "123456", true},
	}
	for code := range connectRefusals {
		cases = append(cases, struct {
			name    string
			set     func(*falseGateway)
			folders []string
			code    string
			counted bool
		}{code, answer(http.StatusUnprocessableEntity, code), nil, "123456", false})
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, _, f := serverGateway(t)
			send := func(code string, folders []string) (*http.Response, string) {
				form := withCode(grantForm(), code)
				if folders != nil {
					form["dossier"] = folders
				}
				return submit(t, h, http.MethodPost, pathConnectCode, secondCookies("provisoire"), form, nil)
			}
			if c.set != nil {
				c.set(f)
			}
			for range 5 {
				send(c.code, c.folders)
			}
			f.mu.Lock()
			f.createStatus, f.createError, f.createCut, f.createRaw = 0, "", false, ""
			f.mu.Unlock()
			want := http.StatusUnauthorized
			if c.counted {
				want = http.StatusTooManyRequests
			}
			res, body := send(wrongDigits, nil)
			if res.StatusCode != want {
				t.Fatalf("%d", res.StatusCode)
			}
			if c.counted && (res.Header.Get("Retry-After") == "" || !strings.Contains(body, "essais. Réessayez dans") || !strings.Contains(body, onCode)) {
				t.Error("page de l'attente")
			}
		})
	}
	t.Run("une création oublie les erreurs", func(t *testing.T) {
		h, _, _ := serverGateway(t)
		send := func(code string) int {
			res, _ := submit(t, h, http.MethodPost, pathConnectCode, secondCookies("provisoire"), withCode(grantForm(), code), nil)
			return res.StatusCode
		}
		for range 4 {
			send(wrongDigits)
		}
		if got := send("123456"); got != http.StatusOK {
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

// In an open session, the account's own name counts with the forms of its name that signed in
// here: a wrong password, or a wrong code, adds to their failures.
func TestConnectAttemptsCountWithTheAccount(t *testing.T) {
	for _, step := range []string{"mot de passe", "code"} {
		t.Run(step, func(t *testing.T) {
			st := &accounts{withSession: &withSession{Store: demo.New(gwNow)}, entered: make(chan string), release: make(chan struct{})}
			st.security.state = mail.TwoFactor{Available: true, Enabled: true, AppPasswords: true}
			s := testServer(t, aliases{st}, "")
			s.now = func() time.Time { return gwNow }
			f := newFalseGateway(t)
			f.known = "jeton-camille#session"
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
			path, form := pathConnectNew, withPassword(grantForm(), "faux")
			if step == "code" {
				path, form = pathConnectCode, withCode(grantForm(), wrongDigits)
			}
			if res, _ := submit(t, h, http.MethodPost, path, cookies, form, nil); res.StatusCode != http.StatusUnauthorized {
				t.Fatalf("en session : %d", res.StatusCode)
			}
			if code := try("cam", "bon mot de passe"); code != http.StatusTooManyRequests {
				t.Errorf("cinq échecs du compte : %d", code)
			}
		})
	}
}

// Signing out forgets the provisional token, when the browser holds one.
func TestConnectSignOut(t *testing.T) {
	h, _, _ := serverGateway(t)
	res, _ := submit(t, h, http.MethodPost, "/ng/deconnexion", secondCookies("provisoire"), url.Values{"csrf": {tokenCSRFTest}}, nil)
	if !dropped(res) {
		t.Error("gardé")
	}
	res, _ = submit(t, h, http.MethodPost, "/ng/deconnexion", sessionCookies(), url.Values{"csrf": {tokenCSRFTest}}, nil)
	if cookieNamed(res, cookieGrantSecond) != nil {
		t.Error("cookie écrit sans raison")
	}
}

// The form makes the request the gateway checks, or says what to fix, as the gateway would refuse.
func TestGrantFormRequest(t *testing.T) {
	read := func(v url.Values) GrantForm {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(v.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return readGrantForm(r)
	}
	base := func() url.Values {
		return url.Values{"nom": {" Assistant "}, "chercher": {"1"}, "lire": {"on"}, "perimetre": {"tout"}, "dossier": {"/Inbox"},
			"etiquette": {"Planning"}, "periode": {"depuis"}, "depuis": {" 2026-01-15 "}, "fenetre": {"7"}, "jours": {" 90 "}}
	}
	with := func(changes ...string) url.Values {
		v := base()
		for i := 0; i < len(changes); i += 2 {
			v.Set(changes[i], changes[i+1])
		}
		return v
	}
	q, problem := read(base()).request(french)
	want := gatewayCreateRequest{Name: "Assistant", Scopes: []string{scopeSearch}, Label: "Planning", Since: "2026-01-15", Days: 90}
	if problem != "" || !reflect.DeepEqual(q, want) {
		t.Errorf("%+v %q", q, problem)
	}
	for _, c := range []struct {
		form url.Values
		want func(*gatewayCreateRequest)
	}{
		{with("chercher", "", "lire", "1"), func(q *gatewayCreateRequest) { q.Scopes = []string{scopeRead} }},
		{with("nom", strings.Repeat("é", 64)), func(q *gatewayCreateRequest) { q.Name = strings.Repeat("é", 64) }},
		{with("periode", "fenetre", "fenetre", " 1 "), func(q *gatewayCreateRequest) { q.Since, q.WindowDays = "", 1 }},
		{with("periode", "fenetre", "fenetre", "36500"), func(q *gatewayCreateRequest) { q.Since, q.WindowDays = "", 36500 }},
		{with("periode", ""), func(q *gatewayCreateRequest) { q.Since = "" }},
		{with("jours", "1"), func(q *gatewayCreateRequest) { q.Days = 1 }},
		{with("etiquette", ""), func(q *gatewayCreateRequest) { q.Label = "" }},
		{with("reseau", " 2001:db8::/32 "), func(q *gatewayCreateRequest) { q.AllowedFrom = "2001:db8::/32" }},
		{with("reseau", "192.0.2.7"), func(q *gatewayCreateRequest) { q.AllowedFrom = "192.0.2.7" }},
		{with("reseau", "192.0.2.7/24"), func(q *gatewayCreateRequest) { q.AllowedFrom = "192.0.2.7/24" }},
		{with("reseau", "::ffff:192.0.2.0/120"), func(q *gatewayCreateRequest) { q.AllowedFrom = "::ffff:192.0.2.0/120" }},
		{with("reseau", "::ffff:192.0.2.0/96"), func(q *gatewayCreateRequest) { q.AllowedFrom = "::ffff:192.0.2.0/96" }},
		{func() url.Values {
			v := with("perimetre", "dossiers")
			v["dossier"] = []string{"/Inbox/Clients/", "/", "", "Archives"}
			return v
		}(), func(q *gatewayCreateRequest) { q.Folders = []string{"Inbox/Clients", "Archives"} }},
	} {
		q, problem := read(c.form).request(french)
		want := gatewayCreateRequest{Name: "Assistant", Scopes: []string{scopeSearch}, Label: "Planning", Since: "2026-01-15", Days: 90}
		c.want(&want)
		if problem != "" || !reflect.DeepEqual(q, want) {
			t.Errorf("%v : %+v %q", c.form, q, problem)
		}
	}
	name := "Donnez à l’application un nom de 64 caractères au plus."
	scopes := "Cochez ce que l’application peut faire : chercher, lire, ou les deux."
	folders := "Cochez au moins un dossier, ou ouvrez-lui tout le courrier."
	window := "Indiquez la période en jours, de 1 à 36500."
	since := "Indiquez la date de début de la période."
	period := "Choisissez la période."
	lifetime := "Indiquez une durée de 1 à 365 jours."
	network := "Indiquez une adresse IP (192.0.2.7) ou un réseau (192.0.2.0/24), ou laissez la case vide."
	for _, c := range []struct {
		form url.Values
		want string
	}{
		{with("nom", ""), name}, {with("nom", "  "), name}, {with("nom", strings.Repeat("é", 65)), name},
		{with("nom", "a\x01b"), name}, {with("nom", "a\xffb"), name}, {with("nom", "a b"), name},
		{with("chercher", ""), scopes}, {with("chercher", "on", "lire", ""), scopes},
		{with("perimetre", "dossiers", "dossier", "/"), folders},
		{func() url.Values { v := with("perimetre", "dossiers"); v.Del("dossier"); return v }(), folders},
		{with("periode", "fenetre", "fenetre", "0"), window}, {with("periode", "fenetre", "fenetre", "36501"), window},
		{with("periode", "fenetre", "fenetre", "x"), window},
		{with("depuis", "2026-02-30"), since}, {with("depuis", ""), since},
		{with("periode", "autre"), period},
		{with("jours", "0"), lifetime}, {with("jours", "366"), lifetime}, {with("jours", "x"), lifetime}, {with("jours", ""), lifetime},
		{with("reseau", "192.0.2.300"), network}, {with("reseau", "x"), network}, {with("reseau", "fe80::1%eth0"), network},
		{with("reseau", "::ffff:192.0.2.0/95"), network},
	} {
		q, problem := read(c.form).request(french)
		if problem != c.want || !reflect.DeepEqual(q, gatewayCreateRequest{}) {
			t.Errorf("%v : %q", c.form, problem)
		}
	}
}

// askGateway's contract: a failure other than a refused session is errGateway, a refusal of the
// gateway included, whose code the creation reads; a request too large has none.
func TestGatewayRefusalIsErrGateway(t *testing.T) {
	err := fmt.Errorf("création : %w", &gatewayRefusal{path: gatewayPathCreate, status: http.StatusServiceUnavailable, code: refusedUnavailable})
	if !errors.Is(err, errGateway) || refusalCode(err) != refusedUnavailable {
		t.Errorf("refus : %v, code %q", err, refusalCode(err))
	}
	if !errors.Is(errGatewayTooLarge, errGateway) || refusalCode(errGatewayTooLarge) != "" {
		t.Errorf("trop grande : %v", errGatewayTooLarge)
	}
}

// A code the gateway takes: letters and digits, 32 at most.
func TestCodeShaped(t *testing.T) {
	for code, want := range map[string]bool{"123456": true, "aZ09": true, strings.Repeat("9", 32): true,
		strings.Repeat("9", 33): false, "123-456": false, "12 34": false, "é1": false, "1/2": false, "1:2": false, "1@2": false, "1[2": false, "1`2": false, "1{2": false} {
		if got := codeShaped(code); got != want {
			t.Errorf("%q : %v", code, got)
		}
	}
}

// The summary says in a line what the form gives.
func TestGrantFormSummary(t *testing.T) {
	for _, c := range []struct {
		form GrantForm
		want string
	}{
		{GrantForm{Search: true, Read: true, Days: "30"}, "chercher et lire ; tout le courrier, sauf Indésirables et Corbeille ; pendant 30 jours."},
		{GrantForm{Search: true, Days: "30"}, "chercher ; tout le courrier, sauf Indésirables et Corbeille ; pendant 30 jours."},
		{GrantForm{Read: true, Only: true, Folders: []string{"/a", "/b", "/c"}, Days: "7"}, "lire ; 3 dossiers choisis ; pendant 7 jours."},
		{GrantForm{Read: true, Label: "RH", Period: periodWindow, Window: "10", Days: "1", AllowedFrom: "192.0.2.7"},
			"lire ; tout le courrier, sauf Indésirables et Corbeille, les messages étiquetés « RH », les 10 derniers jours ; pendant 1 jours ; seulement depuis 192.0.2.7."},
		{GrantForm{Read: true, Period: periodSince, Since: "2026-01-15", Days: "2"}, "lire ; tout le courrier, sauf Indésirables et Corbeille, depuis le 15/01/2026 ; pendant 2 jours."},
		{GrantForm{Read: true, Period: periodSince, Since: "x", Days: "2"}, "lire ; tout le courrier, sauf Indésirables et Corbeille ; pendant 2 jours."},
	} {
		if got := c.form.Summary(french); got != c.want {
			t.Errorf("%q", got)
		}
	}
}

// The form says a code will be asked only when it will: an account without a second factor connects with its password.
func TestTheCodeIsAnnouncedOnlyWhenItWillBeAsked(t *testing.T) {
	for _, c := range []struct {
		name       string
		state      mail.TwoFactor
		wantPhrase bool
	}{
		{"with a second factor", mail.TwoFactor{Available: true, Enabled: true, AppPasswords: true}, true},
		{"without a second factor", mail.TwoFactor{Available: true, Enabled: false, AppPasswords: true}, false},
	} {
		t.Run("new, "+c.name, func(t *testing.T) {
			h, st, f := serverGateway(t)
			f.credential = credentialMCP
			st.security.state = c.state
			res, body := submit(t, h, http.MethodGet, pathConnectNew, sessionCookies(), nil, nil)
			if res.StatusCode != http.StatusOK || !strings.Contains(body, onForm) {
				t.Fatalf("%d", res.StatusCode)
			}
			if strings.Contains(body, french.T("A two-factor authentication code will be asked next.")) != c.wantPhrase {
				t.Errorf("the phrase is %v, want %v", !c.wantPhrase, c.wantPhrase)
			}
		})
		t.Run("renew, "+c.name, func(t *testing.T) {
			h, st, f := serverGateway(t)
			f.credential = credentialMCP
			g := liveGrant("l1", "Claude")
			g.Credential = credentialMCP
			f.add(g)
			st.security.apps = []mail.AppPassword{appPassword(mcpPrefix+"Claude", 30*24*time.Hour)}
			st.security.state = c.state
			res, body := submit(t, h, http.MethodGet, pathRenew+"?id=l1", sessionCookies(), nil, nil)
			if res.StatusCode != http.StatusOK || !strings.Contains(body, onRenewForm) {
				t.Fatalf("%d", res.StatusCode)
			}
			if strings.Contains(body, french.T("A two-factor authentication code will be asked next.")) != c.wantPhrase {
				t.Errorf("the phrase is %v, want %v", !c.wantPhrase, c.wantPhrase)
			}
		})
	}
}
