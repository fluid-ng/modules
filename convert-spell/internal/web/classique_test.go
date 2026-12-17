// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
)

func serverClassic(t *testing.T) (http.Handler, *withSession) {
	t.Helper()
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	st := &withSession{Store: demo.New(now)}
	s, err := New(st, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UseClassic("/?client=advanced"); err != nil {
		t.Fatal(err)
	}
	return s.Handler(), st
}

func signInWith(t *testing.T, h http.Handler, password, client string) *http.Response {
	t.Helper()
	res, _ := submit(t, h, http.MethodPost, "/ng/connexion", map[string]string{cookieCSRF: tokenCSRFTest},
		url.Values{"csrf": {tokenCSRFTest}, "compte": {"camille.bernard@exemple.fr"}, "motdepasse": {password}, "suite": {"/ng/d/2"}, "client": {client}}, nil)
	return res
}

// One login page, three choices: as last time (the account's), this webmail, Classic. A choice
// made is kept for the account; never chosen, this webmail. Without -classique, no choice.
func TestSignInChoice(t *testing.T) {
	h, st := serverClassic(t)
	_, page := submit(t, h, http.MethodGet, "/ng/connexion", nil, nil, nil)
	for _, want := range []string{`<legend>Ouvrir</legend>`, `name="client" value="" checked> Comme la dernière fois`,
		`name="client" value="ng"> Le nouveau webmail`, `name="client" value="classique"> La version classique`} {
		if !strings.Contains(page, want) {
			t.Fatalf("page sans %q", want)
		}
	}
	if strings.Contains(page, `href="/?client=advanced"`) {
		t.Error("plus de lien vers la page de connexion de Classic")
	}
	if res := signInWith(t, h, "bon mot de passe", ""); res.Header.Get("Location") != "/ng/d/2" {
		t.Errorf("jamais choisi : %q", res.Header.Get("Location"))
	}
	if c, _ := st.ClientChoice(t.Context()); c != "" {
		t.Errorf("rien d'écrit sans choix : %q", c)
	}
	if res := signInWith(t, h, "bon mot de passe", "classique"); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/classique" {
		t.Errorf("Classic choisi : %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if res := signInWith(t, h, "bon mot de passe", ""); res.Header.Get("Location") != "/ng/classique" {
		t.Errorf("comme la dernière fois : %q", res.Header.Get("Location"))
	}
	if res := signInWith(t, h, "bon mot de passe", "ng"); res.Header.Get("Location") != "/ng/d/2" {
		t.Errorf("le nouveau : %q", res.Header.Get("Location"))
	}
	if c, _ := st.ClientChoice(t.Context()); c != "ng" {
		t.Errorf("gardé : %q", c)
	}
	if res := signInWith(t, h, "bon mot de passe", "autre"); res.Header.Get("Location") != "/ng/d/2" {
		t.Errorf("un choix inconnu n'en est pas un : %q", res.Header.Get("Location"))
	}
	// Without -classique: no choice offered, none followed, no way to Classic.
	plain, st2 := serverSession(t)
	if res := signInWith(t, plain, "bon mot de passe", ""); true {
		if r2, _ := submit(t, plain, http.MethodGet, "/ng/classique", map[string]string{cookieSession: cookie(res, cookieSession).Value}, nil, nil); r2.StatusCode != http.StatusNotFound {
			t.Errorf("sans -classique, /classique : %d", r2.StatusCode)
		}
	}
	if _, page = submit(t, plain, http.MethodGet, "/ng/connexion", nil, nil, nil); strings.Contains(page, `name="client"`) {
		t.Error("sans -classique, pas de choix")
	}
	if res := signInWith(t, plain, "bon mot de passe", "classique"); res.Header.Get("Location") != "/ng/d/2" {
		t.Errorf("sans -classique : %q", res.Header.Get("Location"))
	}
	if c, _ := st2.ClientChoice(t.Context()); c != "" {
		t.Errorf("sans -classique, rien d'écrit : %q", c)
	}
}

// The choice goes through the second factor: Classic opens only once the code is right.
func TestSignInChoiceSecondFactor(t *testing.T) {
	h, _ := serverClassic(t)
	res, body := submit(t, h, http.MethodPost, "/ng/connexion", map[string]string{cookieCSRF: tokenCSRFTest},
		url.Values{"csrf": {tokenCSRFTest}, "compte": {"c@exemple.fr"}, "motdepasse": {"second facteur"}, "suite": {"/ng/d/2"}, "client": {"classique"}}, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `<input type="hidden" name="client" value="classique">`) || cookie(res, cookieZimbra) != nil || cookie(res, cookieSession) != nil {
		t.Fatalf("étape du code : %d", res.StatusCode)
	}
	provisional := cookie(res, cookieSecondFactor)
	res, _ = submit(t, h, http.MethodPost, "/ng/connexion/code", map[string]string{cookieCSRF: tokenCSRFTest, cookieSecondFactor: provisional.Value},
		url.Values{"csrf": {tokenCSRFTest}, "compte": {"c@exemple.fr"}, "code": {"123456"}, "suite": {"/ng/d/2"}, "client": {"classique"}}, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/classique" || cookie(res, cookieZimbra) != nil {
		t.Errorf("code juste : %d %q", res.StatusCode, res.Header.Get("Location"))
	}
}

// /classique hands Classic the session: its cookie on the whole origin, HttpOnly, Lax, Secure in
// HTTPS, for the browser's session, never the token in an address. Only from the front itself;
// POST keeps the choice, behind its CSRF token. The logout takes it back.
func TestOpenClassic(t *testing.T) {
	h, st := serverClassic(t)
	session := signInWith(t, h, "bon mot de passe", "ng")
	cookies := map[string]string{cookieCSRF: tokenCSRFTest, cookieSession: cookie(session, cookieSession).Value}
	res, _ := submit(t, h, http.MethodGet, "/ng/classique", cookies, nil, map[string]string{"Sec-Fetch-Site": "same-origin"})
	z := cookie(res, cookieZimbra)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/?client=advanced" || z == nil || z.Value != "jeton-camille.bernard@exemple.fr" ||
		z.Path != "/" || !z.HttpOnly || z.SameSite != http.SameSiteLaxMode || z.Secure || z.MaxAge != 0 {
		t.Fatalf("ouverture : %d %q %+v", res.StatusCode, res.Header.Get("Location"), z)
	}
	if strings.Contains(res.Header.Get("Location"), "jeton") {
		t.Error("jamais de jeton dans une adresse")
	}
	if res, _ = submit(t, h, http.MethodGet, "/ng/classique", cookies, nil, map[string]string{"X-Forwarded-Proto": "https"}); !cookie(res, cookieZimbra).Secure {
		t.Error("en HTTPS, Secure")
	}
	if res, _ = submit(t, h, http.MethodGet, "/ng/classique", cookies, nil, map[string]string{"Sec-Fetch-Site": "cross-site"}); res.StatusCode != http.StatusForbidden || cookie(res, cookieZimbra) != nil {
		t.Errorf("depuis un autre site : %d", res.StatusCode)
	}
	if res, _ = submit(t, h, http.MethodGet, "/ng/classique", map[string]string{}, nil, nil); res.StatusCode != http.StatusSeeOther || cookie(res, cookieZimbra) != nil ||
		!strings.HasPrefix(res.Header.Get("Location"), "/ng/connexion") {
		t.Errorf("sans session : %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	// The link of the webmail: POST, its token, the choice kept.
	if res, _ = submit(t, h, http.MethodPost, "/ng/classique", cookies, url.Values{}, nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("sans jeton CSRF : %d", res.StatusCode)
	}
	if c, _ := st.ClientChoice(t.Context()); c != "ng" {
		t.Fatalf("avant : %q", c)
	}
	res, _ = submit(t, h, http.MethodPost, "/ng/classique", cookies, url.Values{"csrf": {tokenCSRFTest}}, nil)
	if res.StatusCode != http.StatusSeeOther || cookie(res, cookieZimbra) == nil {
		t.Errorf("lien : %d", res.StatusCode)
	}
	if c, _ := st.ClientChoice(t.Context()); c != "classique" {
		t.Errorf("gardé : %q", c)
	}
	_, page := submit(t, h, http.MethodGet, "/ng/d/2", cookies, nil, nil)
	if !strings.Contains(page, `action="/ng/classique"`) || !strings.Contains(page, ">Version classique</button>") {
		t.Error("le lien manque dans le webmail")
	}
	// Logging out takes Classic's cookie back, when the browser has one.
	cookies[cookieZimbra] = "jeton-camille.bernard@exemple.fr"
	res, _ = submit(t, h, http.MethodPost, "/ng/deconnexion", cookies, url.Values{"csrf": {tokenCSRFTest}}, nil)
	if z := cookie(res, cookieZimbra); z == nil || z.MaxAge >= 0 || z.Path != "/" {
		t.Errorf("déconnexion : %+v", z)
	}
	delete(cookies, cookieZimbra)
	if res, _ = submit(t, h, http.MethodPost, "/ng/deconnexion", cookies, url.Values{"csrf": {tokenCSRFTest}}, nil); cookie(res, cookieZimbra) != nil {
		t.Error("sans cookie de Classic, rien à reprendre")
	}
}

// An account that must first activate its second factor: the choice goes through, and the codes'
// page continues to Classic.
func TestSignInChoiceEnrolment(t *testing.T) {
	h, _ := serverClassic(t)
	cookies := map[string]string{cookieCSRF: tokenCSRFTest}
	res, body := submit(t, h, http.MethodPost, "/ng/connexion", cookies,
		url.Values{"csrf": {tokenCSRFTest}, "compte": {"c@exemple.fr"}, "motdepasse": {"à activer"}, "suite": {"/ng/d/2"}, "client": {"classique"}}, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `<input type="hidden" name="client" value="classique">`) {
		t.Fatalf("activation : %d", res.StatusCode)
	}
	cookies[cookieSecondFactor] = cookie(res, cookieSecondFactor).Value
	res, body = submit(t, h, http.MethodPost, "/ng/connexion/activation", cookies, url.Values{"csrf": {tokenCSRFTest},
		"compte": {"c@exemple.fr"}, "secret": {"JBSWY3DPEHPK3PXP"}, "code": {"123456"}, "suite": {"/ng/d/2"}, "client": {"classique"}}, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `href="/ng/classique"`) || cookie(res, cookieZimbra) != nil {
		t.Errorf("codes de secours : %d", res.StatusCode)
	}
}
