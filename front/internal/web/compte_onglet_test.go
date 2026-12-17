// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

func strict(t *testing.T) {
	t.Helper()
	strictTab = true
	t.Cleanup(func() { strictTab = false })
}

const (
	textOtherAccount = "Un autre compte est connecté dans ce navigateur : reconnectez-vous avec celui-ci."
	textOldVersion   = "Cette page vient d’une version précédente : rechargez-la."
)

// tabPost sends a form as the interface does, under the session of token, with the account the page
// carried (none if account is nil).
func tabPost(t *testing.T, h http.Handler, token, target string, account *string, extraCookies map[string]string) (*http.Response, string) {
	t.Helper()
	headers := map[string]string{"X-Front": "1", "X-CSRF-Token": tokenTest}
	if account != nil {
		headers["X-Front-Compte"] = *account
	}
	cookies := map[string]string{cookieCSRF: tokenTest, cookieSession: sealedSession(token)}
	for k, v := range extraCookies {
		cookies[k] = v
	}
	return submit(t, h, http.MethodPost, target, cookies,
		url.Values{"a": {"compta@exemple.fr"}, "objet": {"Vu"}, "texte": {"Vu."}, "format": {"texte"}, "csrf": {tokenTest}}, headers)
}

func ptr(s string) *string { return &s }

// A page writes only with the session of its own account: the one in the token, whatever the
// address typed or the alias; another account, or none at all (an older page), is refused before
// anything is done.
func TestTabAccountIsTheSessions(t *testing.T) {
	strict(t)
	s, _ := accountsServer(t)
	h := s.Handler()
	const target = "/ng/redaction/brouillon"
	if res, body := tabPost(t, h, "jeton-a#1", target, ptr("a"), nil); res.StatusCode == http.StatusForbidden {
		t.Errorf("le compte de la session est refusé : %d %q", res.StatusCode, body)
	}
	// The same account, signed in again (another session), and typed in capitals: the same identifier.
	if res, body := tabPost(t, h, "jeton-a#2", target, ptr("a"), map[string]string{cookieAccount: "A@Exemple.FR"}); res.StatusCode == http.StatusForbidden {
		t.Errorf("une reconnexion au même compte est refusée : %d %q", res.StatusCode, body)
	}
	for _, c := range []struct {
		name    string
		account *string
		want    string
	}{{"un autre compte", ptr("b"), textOtherAccount}, {"un compte vide", ptr(""), textOtherAccount}, {"aucun compte", nil, textOldVersion}} {
		res, body := tabPost(t, h, "jeton-a#1", target, c.account, nil)
		if res.StatusCode != http.StatusForbidden || strings.TrimSpace(body) != c.want {
			t.Errorf("%s : %d %q", c.name, res.StatusCode, body)
		}
	}
	// What only reads is let through without the account; with another's, it is refused.
	if res, _ := submit(t, h, http.MethodGet, "/ng/d/2", map[string]string{cookieSession: sealedSession("jeton-a#1")}, nil, map[string]string{"HX-Request": "true"}); res.StatusCode == http.StatusForbidden {
		t.Errorf("une lecture sans compte est refusée : %d", res.StatusCode)
	}
	if res, body := submit(t, h, http.MethodGet, "/ng/d/2", map[string]string{cookieSession: sealedSession("jeton-a#1")}, nil, map[string]string{"HX-Request": "true", "X-Front-Compte": "b"}); res.StatusCode != http.StatusForbidden || strings.TrimSpace(body) != textOtherAccount {
		t.Errorf("une lecture d'une page d'un autre compte : %d %q", res.StatusCode, body)
	}
}

// Every route that writes and that the session guards refuses another account and the absence of
// any, without doing anything: the list is read from routes(), so that a route added later is
// swept without anyone thinking of it. The exempt ones come before a session, or have their own seal.
func TestEveryWritingRouteRefusesAnotherAccount(t *testing.T) {
	strict(t)
	exempt := map[string]bool{
		"/connexion": true, "/connexion/code": true, "/connexion/activation": true, "/connexion/mot-de-passe": true,
		"/deconnexion": true, "/profil/{scelle}": true, "/office/callback/{access}": true,
	}
	routes := writingRoutes(t)
	if len(routes) < 100 {
		t.Fatalf("seulement %d routes lues dans routes() : la lecture est cassée", len(routes))
	}
	s, _ := accountsServer(t)
	h := s.Handler()
	braces := regexp.MustCompile(`\{[^}]*\}`)
	for _, path := range routes {
		if exempt[path] {
			continue
		}
		target := "/ng" + braces.ReplaceAllString(path, "x")
		for _, c := range []struct {
			name    string
			account *string
			want    string
		}{{"un autre compte", ptr("b"), textOtherAccount}, {"aucun compte", nil, textOldVersion}} {
			res, body := tabPost(t, h, "jeton-a#1", target, c.account, nil)
			if res.StatusCode != http.StatusForbidden || strings.TrimSpace(body) != c.want {
				t.Errorf("POST %s, %s : %d %.80q", path, c.name, res.StatusCode, body)
			}
		}
	}
}

// writingRoutes reads the paths of the POST routes that routes() registers.
func writingRoutes(t *testing.T) []string {
	t.Helper()
	fset := gotoken.NewFileSet()
	file, err := parser.ParseFile(fset, "server.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) < 2 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "HandleFunc" {
			return true
		}
		var parts []string
		ast.Inspect(call.Args[0], func(m ast.Node) bool {
			if lit, ok := m.(*ast.BasicLit); ok && lit.Kind == gotoken.STRING {
				if s, err := strconv.Unquote(lit.Value); err == nil {
					parts = append(parts, s)
				}
			}
			return true
		})
		if len(parts) == 1 && strings.HasPrefix(parts[0], "POST ") {
			t.Errorf("un motif d'un seul morceau, que la lecture ne sait pas compléter : %q", parts[0])
		}
		if len(parts) > 1 && strings.HasPrefix(parts[0], "POST ") {
			out = append(out, strings.Join(parts, "")[len("POST "):])
		}
		return true
	})
	return out
}

// After a refusal, the page asks for the token again: the account of the session, and its token, as
// JSON, never kept; no session, no redirection, a plain 401.
func TestTokenRenewal(t *testing.T) {
	s, _ := accountsServer(t)
	h := s.Handler()
	res, body := submit(t, h, http.MethodGet, "/ng/compte/jeton", map[string]string{cookieSession: sealedSession("jeton-a#1"), cookieCSRF: tokenTest}, nil, nil)
	if res.StatusCode != http.StatusOK || res.Header.Get("Cache-Control") != "no-store" || !strings.Contains(body, `"compte":"a"`) || !strings.Contains(body, `"jeton":"`+tokenTest+`"`) {
		t.Errorf("avec session : %d %q %q", res.StatusCode, res.Header.Get("Cache-Control"), body)
	}
	res, _ = submit(t, h, http.MethodGet, "/ng/compte/jeton", nil, nil, nil)
	if res.StatusCode != http.StatusUnauthorized || res.Header.Get("Location") != "" || res.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("sans session : %d, Location %q", res.StatusCode, res.Header.Get("Location"))
	}
}

// What writes goes through front.js's one place, which carries the account and takes the token again:
// no other script replaces fetch or XMLHttpRequest, and the beacon of a leaving page stays the
// composer's, on the way without script that the rotation of the token guards.
func TestWritesGoThroughOnePlace(t *testing.T) {
	files, _ := filepath.Glob("static/*.js")
	for _, f := range files {
		name := filepath.Base(f)
		if name == "htmx.min.js" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		if name != "front.js" && (strings.Contains(src, "window.fetch =") || strings.Contains(src, "XMLHttpRequest.prototype")) {
			t.Errorf("%s remplace fetch ou XMLHttpRequest : seul front.js le fait", name)
		}
		if name != "redaction.js" && strings.Contains(src, "sendBeacon") {
			t.Errorf("%s : sendBeacon est réservé à la rédaction", name)
		}
		if name == "front.js" && (!strings.Contains(src, "window.fetch = function") || !strings.Contains(src, "X-Front-Compte") || !strings.Contains(src, "/compte/jeton")) {
			t.Errorf("front.js ne porte plus le compte ni le renouvellement du jeton")
		}
	}
	if len(files) < 5 {
		t.Errorf("%d scripts lus : le motif static/*.js est cassé", len(files))
	}
}

// Every whole page the session guards carries the account (data-compte) and ends: a page of the
// settings, the mail's page. What a page carries is then what writes: the account of the page and the
// token of the page, with nothing else, are accepted.
func TestPagesCarryTheAccountAndWriteWithIt(t *testing.T) {
	strict(t)
	s, _ := accountsServer(t)
	h := s.Handler()
	cookies := map[string]string{cookieSession: sealedSession("jeton-a#1"), cookieCSRF: tokenTest}
	attr := regexp.MustCompile(`data-compte="([^"]*)"`)
	pages := []string{"/ng/d/2"}
	for _, section := range settingsSections {
		pages = append(pages, "/ng/reglages/"+section.ID)
	}
	if len(pages) < 8 {
		t.Fatalf("%d pages seulement : la liste des sections est cassée", len(pages))
	}
	for _, page := range pages {
		res, body := submit(t, h, http.MethodGet, page, cookies, nil, nil)
		if res.StatusCode != http.StatusOK {
			t.Errorf("%s : %d au lieu d'une page", page, res.StatusCode)
			continue
		}
		m := attr.FindStringSubmatch(body)
		if !strings.Contains(body, "</html>") || m == nil || m[1] != "a" {
			t.Errorf("%s : page coupée ou sans le compte de la session (%d octets, compte %q)", page, len(body), m)
		}
	}
	_, mail := submit(t, h, http.MethodGet, "/ng/d/2", cookies, nil, nil)
	if !strings.Contains(mail, `"X-Front-Compte": "a"`) || !strings.Contains(mail, `"X-CSRF-Token": "`+tokenTest+`"`) {
		t.Errorf("hx-headers de la page de messagerie sans le compte ou le jeton")
	}
	headers := map[string]string{"HX-Request": "true", "X-Front-Compte": "a", "X-CSRF-Token": tokenTest}
	for _, c := range []struct {
		target string
		form   url.Values
	}{
		{"/ng/reglages/liste", url.Values{"par": {"message"}}},
		{"/ng/redaction/brouillon", url.Values{"a": {"compta@exemple.fr"}, "objet": {"Vu"}, "texte": {"Vu."}, "format": {"texte"}}},
	} {
		if res, body := submit(t, h, http.MethodPost, c.target, cookies, c.form, headers); res.StatusCode == http.StatusForbidden {
			t.Errorf("%s avec ce que portent les pages : refusé : %q", c.target, body)
		}
	}
}

// What front.js takes for a refusal of the token, the session or the account (tokenRefusal) is what the
// server says when it refuses so, and nothing a business refusal says: the pattern is read from the
// script, and set against the server's own texts.
func TestTokenRefusalPatternMatchesTheServersTexts(t *testing.T) {
	b, err := os.ReadFile("static/front.js")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`function tokenRefusal\(text\) \{ return /(.+)/\.test\(`).FindSubmatch(b)
	if m == nil {
		t.Fatal("tokenRefusal n'est plus lisible dans front.js : le motif ne se lie plus aux textes du serveur")
	}
	pattern, err := regexp.Compile(string(m[1]))
	if err != nil {
		t.Fatalf("le motif de front.js ne se lit pas : %v", err)
	}
	// In each language of the interface: the browser reads the server's words, whatever the language.
	for _, l := range []*i18n.Lang{french, english} {
		for _, key := range []string{"CSRF token missing or invalid", "Another account is signed in in this browser: sign in again with this one.",
			"This page comes from a previous version: reload it.", "session expired"} {
			if text := l.T(key); !pattern.MatchString(text) {
				t.Errorf("un refus du serveur que le navigateur ne reconnaît pas, en %s : %q", l.Code(), text)
			}
		}
	}
	for _, text := range []string{"jeton CSRF absent ou invalide", textOtherAccount, textOldVersion, "session expirée"} {
		if !pattern.MatchString(text) {
			t.Errorf("un refus du serveur que le navigateur ne reconnaît pas : %q", text)
		}
	}
	for _, text := range []string{
		"Vous n’avez pas ce droit sur ce dossier partagé.",
		"Seul ce qui est dans la corbeille peut être supprimé définitivement.",
		"Trop d’envois en cours pour ce compte : réessayez quand ils seront finis.",
		"Déjà dans la corbeille.",
		"Donnez un nom au dossier.",
	} {
		if pattern.MatchString(text) {
			t.Errorf("un refus d'un droit ou d'une règle que le navigateur prend pour un refus du jeton : %q", text)
		}
	}
	// Every text the server writes for a refused token is one the pattern knows.
	files, _ := filepath.Glob("*.go")
	literal := regexp.MustCompile(`T\("(CSRF token[^"]*)"\)`)
	seen := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range literal.FindAllSubmatch(src, -1) {
			seen++
			if !pattern.Match(l[1]) {
				t.Errorf("%s : le refus %q n'est pas reconnu par front.js", f, l[1])
			}
		}
	}
	if seen < 10 {
		t.Errorf("%d textes « jeton CSRF » lus dans les sources : la lecture est cassée", seen)
	}
}
