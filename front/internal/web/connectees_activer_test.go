// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// serveActivation plays /v1/activation: an account the administrator lets in activates; a
// deactivation revokes every grant and names their application passwords.
func (f *falseGateway) serveActivation(w http.ResponseWriter, r *http.Request) {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var q gatewayActivationRequest
	if err := dec.Decode(&q); err != nil || r.Method != http.MethodPost {
		gwAnswer(w, http.StatusBadRequest, map[string]string{"error": "invalid"})
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths, f.clients, f.activations = append(f.paths, r.URL.Path), append(f.clients, q.Client), append(f.activations, q.Active)
	switch {
	case q.Session != f.known:
		gwAnswer(w, http.StatusUnauthorized, map[string]string{"error": gatewaySessionRefused})
	case f.activationStatus != 0:
		gwAnswer(w, f.activationStatus, map[string]any{"error": f.activationError, "app_passwords": f.activationNames})
	case q.Active && !f.door:
		gwAnswer(w, http.StatusForbidden, map[string]string{"error": refusedDoorClosed})
	case q.Active:
		f.inactive = false
		gwAnswer(w, http.StatusOK, gatewayActivation{Active: true, AppPasswords: []string{}, Secrets: []string{}})
	default:
		names, secrets := []string{}, []string{}
		for _, g := range f.grants {
			if g.Credential == credentialMCP {
				secrets = append(secrets, g.AppPassword)
			} else {
				names = append(names, g.AppPassword)
			}
		}
		f.grants, f.inactive = nil, true
		gwAnswer(w, http.StatusOK, gatewayActivation{Active: false, AppPasswords: names, Secrets: secrets})
	}
}

func (f *falseGateway) activated() []bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.activations)
}

const (
	pathActivate   = "/ng/reglages/securite/applications-connectees/activer"
	pathDeactivate = "/ng/reglages/securite/applications-connectees/desactiver"
	switchForm     = `<form class="regle" method="post" action="` + pathActivate + `"><input type="hidden" name="csrf" value="` + tokenCSRFTest + `">`
	deactivateForm = `<form class="regle" method="post" action="` + pathDeactivate + `"><input type="hidden" name="csrf" value="` + tokenCSRFTest + `">`
	createLink     = `href="/ng/reglages/securite/applications-connectees/nouvelle"`
	secondFactor   = `<a href="#double-auth">Double authentification</a>`
)

// The card's states: allowed and not active, a switch, once the second factor lets the account
// connect applications, and what is missing otherwise, with a link to the second factor's card when
// it is the second factor; active, the creation and the deactivation. A gateway of the first format,
// which says nothing of the activation, offers the creation as before.
func TestConnectedCardStates(t *testing.T) {
	for _, c := range []struct {
		name     string
		inactive bool
		state    mail.TwoFactor
		raw      string
		want     []string
		not      []string
	}{
		{"not active", true, mail.TwoFactor{Available: true, Enabled: true, AppPasswords: true}, "",
			[]string{switchForm, "Activer l’accès MCP", "L’activer ne donne accès à rien", "Aucune application n’a accès à votre boîte."},
			[]string{createLink, deactivateForm, secondFactor, "Votre administrateur a fermé"}},
		{"no second factor", true, mail.TwoFactor{Available: true}, "",
			[]string{french.T(connectNoSecondFactor) + " " + secondFactor},
			[]string{switchForm, createLink, deactivateForm}},
		{"no application passwords", true, mail.TwoFactor{Available: true, Enabled: true}, "",
			[]string{french.T(connectNoAppPasswords) + "</p>"},
			[]string{switchForm, createLink, deactivateForm, secondFactor}},
		{"active", false, mail.TwoFactor{Available: true, Enabled: true, AppPasswords: true}, "",
			[]string{createLink, deactivateForm, "Désactiver l’accès MCP", `data-confirme="Confirmer"`, "le réactiver ne le leur rend pas"},
			[]string{switchForm, secondFactor}},
		{"active, no second factor", false, mail.TwoFactor{Available: true}, "",
			[]string{deactivateForm, french.T(connectNoSecondFactor) + " " + secondFactor},
			[]string{switchForm, createLink}},
		{"first format", false, mail.TwoFactor{Available: true, Enabled: true, AppPasswords: true}, `{"door":true,"complete":true,"grants":[]}`,
			[]string{createLink},
			[]string{switchForm, deactivateForm, "Votre administrateur a fermé"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, st, f := serverGateway(t)
			f.inactive, f.listRaw = c.inactive, c.raw
			st.security.state = c.state
			body := readSecurity(t, h)
			for _, want := range c.want {
				if !strings.Contains(body, want) {
					t.Errorf("missing %q", want)
				}
			}
			for _, not := range c.not {
				if strings.Contains(body, not) {
					t.Errorf("shows %q", not)
				}
			}
			if strings.Contains(body, "data-lot") {
				t.Error("a data-lot in the settings")
			}
		})
	}
	// Closed by the administrator, with nothing, no card; with a grant, the card, and no switch.
	h, _, f := serverGateway(t)
	f.door = false
	if body := readSecurity(t, h); strings.Contains(body, "Applications connectées") {
		t.Error("closed: a card")
	}
	f.add(liveGrant("l1", "Claude"))
	if body := readSecurity(t, h); !strings.Contains(body, "Votre administrateur a fermé") || strings.Contains(body, switchForm) {
		t.Error("closed, a grant")
	}
}

// Activating asks the gateway with the session and the browser's address, once the second factor
// lets the account connect applications, which the webmail asks Zimbra: the gateway does not see
// it. What it refuses, the page says.
func TestConnectedActivate(t *testing.T) {
	h, st, f := serverGateway(t)
	f.inactive = true
	activate := func() (*http.Response, string) {
		return submit(t, h, http.MethodPost, pathActivate, sessionCookies(), url.Values{"csrf": {tokenCSRFTest}}, nil)
	}
	res, _ := activate()
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/securite?ok=mcp-active" {
		t.Fatalf("%d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if got := f.activated(); !slices.Equal(got, []bool{true}) {
		t.Fatalf("%v", got)
	}
	if body := readSecurity(t, h); !strings.Contains(body, createLink) || strings.Contains(body, switchForm) {
		t.Error("activated: no creation, or still the switch")
	}

	st.security.state = mail.TwoFactor{Available: true}
	res, body := activate()
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, french.T(connectNoSecondFactor)) || len(f.activated()) != 1 {
		t.Errorf("no second factor: %d %v", res.StatusCode, f.activated())
	}
	st.security.state = mail.TwoFactor{Available: true, Enabled: true, AppPasswords: true}

	for _, c := range []struct {
		name string
		set  func()
		want string
	}{
		{"closed", func() { f.door = false }, french.T(connectDoorClosed)},
		{"down", func() { f.activationStatus, f.activationError = http.StatusServiceUnavailable, "unavailable" }, french.T(activateUnavailable)},
	} {
		f.door, f.activationStatus, f.activationError = true, 0, ""
		c.set()
		if res, body := activate(); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, c.want) {
			t.Errorf("%s: %d", c.name, res.StatusCode)
		}
	}
	f.door, f.activationStatus = true, 0
	f.known = "another session"
	if res, _ := activate(); res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/ng/connexion") {
		t.Errorf("session refused: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	f.known = gwSession
	n := len(f.activated())
	if res, _ := submit(t, h, http.MethodPost, pathActivate, sessionCookies(), url.Values{}, nil); res.StatusCode != http.StatusForbidden || len(f.activated()) != n {
		t.Errorf("csrf: %d", res.StatusCode)
	}
	plain, _ := serverSession(t)
	if res, _ := submit(t, plain, http.MethodPost, pathActivate, sessionCookies(), url.Values{"csrf": {tokenCSRFTest}}, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("without the gateway: %d", res.StatusCode)
	}
	if got := settingsMessage(french, "mcp-active"); got != "Accès MCP activé : vous pouvez connecter une application." {
		t.Errorf("%q", got)
	}
}

// Deactivating revokes every grant at the gateway, then removes from the account the application
// passwords it names, under the gateway's prefix only; without the second factor, Zimbra removed
// them already. A deactivation stopped half way says so, and removes those its refusal names.
func TestConnectedDeactivate(t *testing.T) {
	h, st, f := serverGateway(t)
	other := liveGrant("l2", "Autre")
	other.AppPassword = "Thunderbird"
	f.add(liveGrant("l1", "Claude"), other)
	st.security.apps = []mail.AppPassword{appPassword(mcpPrefix+"Claude", time.Hour), appPassword("Thunderbird", time.Hour)}
	deactivate := func() (*http.Response, string) {
		return submit(t, h, http.MethodPost, pathDeactivate, sessionCookies(), url.Values{"csrf": {tokenCSRFTest}}, nil)
	}
	res, _ := deactivate()
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/securite?ok=mcp-desactive" {
		t.Fatalf("%d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if got := st.security.revokedApps; !slices.Equal(got, []string{mcpPrefix + "Claude"}) {
		t.Fatalf("removed %q", got)
	}
	if got := f.activated(); !slices.Equal(got, []bool{false}) {
		t.Fatalf("%v", got)
	}
	body := readSecurity(t, h)
	if !strings.Contains(body, switchForm) || strings.Contains(body, deactivateForm) {
		t.Error("deactivated: no switch, or still the deactivation")
	}

	// A password the account cannot remove now stays, said.
	st.security.revokedApps = nil
	f.inactive = false
	f.add(liveGrant("l3", "Trois"))
	st.security.revokeAppErr = errTest
	if res, _ := deactivate(); res.Header.Get("Location") != "/ng/reglages/securite?ok=mcp-desactive-reste" {
		t.Errorf("left: %q", res.Header.Get("Location"))
	}
	st.security.revokeAppErr = nil

	// Without the second factor, nothing to remove.
	f.inactive = false
	f.add(liveGrant("l4", "Quatre"))
	st.security.state = mail.TwoFactor{Available: true}
	if res, _ := deactivate(); res.Header.Get("Location") != "/ng/reglages/securite?ok=mcp-desactive" || st.security.revokedApps != nil {
		t.Errorf("no second factor: %q %q", res.Header.Get("Location"), st.security.revokedApps)
	}
	st.security.state = mail.TwoFactor{Available: true, Enabled: true, AppPasswords: true}

	// Stopped half way: what it revoked is named, and removed.
	f.activationStatus, f.activationError, f.activationNames = http.StatusServiceUnavailable, "unavailable", []string{mcpPrefix + "Cinq", "Thunderbird"}
	res, body = deactivate()
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "n’a pas pu désactiver l’accès MCP jusqu’au bout") ||
		!slices.Equal(st.security.revokedApps, []string{mcpPrefix + "Cinq"}) {
		t.Errorf("stopped: %d %q", res.StatusCode, st.security.revokedApps)
	}
	st.security.revokedApps = nil
	f.activationNames = nil
	if res, body = deactivate(); res.StatusCode != http.StatusUnprocessableEntity || st.security.revokedApps != nil ||
		strings.Contains(body, french.T(mcpLeftBehind)) {
		t.Errorf("down: %d %q", res.StatusCode, st.security.revokedApps)
	}
	f.activationStatus = 0

	f.known = "another session"
	if res, _ := deactivate(); res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/ng/connexion") {
		t.Errorf("session refused: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	f.known = gwSession
	n := len(f.activated())
	if res, _ := submit(t, h, http.MethodPost, pathDeactivate, sessionCookies(), url.Values{}, nil); res.StatusCode != http.StatusForbidden || len(f.activated()) != n {
		t.Errorf("csrf: %d", res.StatusCode)
	}
	for ok, want := range map[string]string{
		"mcp-desactive":       "Accès MCP désactivé : aucune application connectée ne lit plus votre boîte.",
		"mcp-desactive-reste": "Accès MCP désactivé : aucune application connectée ne lit plus votre boîte." + french.T(mcpLeftBehind),
	} {
		if got := settingsMessage(french, ok); got != want {
			t.Errorf("%s: %q", ok, got)
		}
	}
}

// The form of a creation asks for the activation first, when the account may activate and has not.
func TestConnectNeedsTheActivation(t *testing.T) {
	h, _, f := serverGateway(t)
	f.inactive = true
	res, body := submit(t, h, http.MethodGet, "/ng/reglages/securite/applications-connectees/nouvelle", sessionCookies(), nil, nil)
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, french.T(connectNotActive)) {
		t.Errorf("%d", res.StatusCode)
	}
}
