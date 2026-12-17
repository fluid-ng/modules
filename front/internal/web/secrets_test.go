// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"errors"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// secretGrant is a live grant that holds an MCP secret.
func secretGrant(id, name string) gatewayGrant {
	g := liveGrant(id, name)
	g.Credential = credentialMCP
	return g
}

func secret(name string) mail.McpSecret {
	return mail.McpSecret{Name: name, Created: gwNow.AddDate(0, -1, 0)}
}

// A gateway whose grants hold an MCP secret asks neither the second factor nor the class of
// service's application passwords: the card offers to connect an application to an account with
// neither. A gateway of the application passwords still asks for them.
func TestConnectOfferedWithSecrets(t *testing.T) {
	h, st, f := serverGateway(t)
	f.credential = credentialMCP
	for _, state := range []mail.TwoFactor{{Available: true}, {Available: true, Enabled: true}} {
		st.security.state = state
		if body := readSecurity(t, h); !strings.Contains(body, linkConnect+`>Connecter une application</a>`) ||
			strings.Contains(body, french.T(connectNoSecondFactor)) || strings.Contains(body, french.T(connectNoAppPasswords)) {
			t.Errorf("%+v : pas de lien", state)
		}
	}
	f.credential = ""
	if body := readSecurity(t, h); strings.Contains(body, linkConnect) {
		t.Error("sans secret, un compte sans mots de passe d'application ne connecte rien")
	}
}

// An account without a second factor creates an application with its password alone: the gateway
// makes the whole login, the webmail sends the password and no provisional token.
func TestConnectByPasswordAlone(t *testing.T) {
	h, st, f := serverGateway(t)
	f.credential = credentialMCP
	st.security.state = mail.TwoFactor{Available: true}
	res, body := submit(t, h, http.MethodPost, pathConnectNew, sessionCookies(), withPassword(grantForm(), "bon-mot-de-passe"), nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "<code>"+gwToken+"</code>") {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	got := f.created()
	if len(got) != 1 || got[0].Password != "bon-mot-de-passe" || got[0].Early != "" || got[0].Code != "" || got[0].Name != "Assistant" {
		t.Fatalf("%+v", got)
	}
	// A password the gateway refuses shows the form again, with the wrong password said.
	res, body = submit(t, h, http.MethodPost, pathConnectNew, sessionCookies(), withPassword(grantForm(), wrongSecret), nil)
	if res.StatusCode != http.StatusUnauthorized || !strings.Contains(body, french.T(wrongPassword)) || !strings.Contains(body, onForm) {
		t.Fatalf("%d", res.StatusCode)
	}
	// No password: nothing is asked of the gateway.
	n := len(f.created())
	res, _ = submit(t, h, http.MethodPost, pathConnectNew, sessionCookies(), withPassword(grantForm(), ""), nil)
	if res.StatusCode != http.StatusUnprocessableEntity || len(f.created()) != n {
		t.Fatalf("%d", res.StatusCode)
	}
}

// An account with a second factor keeps the two steps, secrets or not.
func TestConnectWithSecondFactorKeepsTwoSteps(t *testing.T) {
	h, st, f := serverGateway(t)
	f.credential = credentialMCP
	st.security.state = mail.TwoFactor{Available: true, Enabled: true}
	_, body := submit(t, h, http.MethodPost, pathConnectNew, sessionCookies(), withPassword(grantForm(), "second facteur"), nil)
	if !strings.Contains(body, onCode) || len(f.created()) != 0 {
		t.Fatalf("la page du code attendue : %s", body)
	}
}

// A renewal of an access with a secret, by an account without a second factor, takes the password.
func TestRenewByPasswordAlone(t *testing.T) {
	h, st, f := serverGateway(t)
	f.credential = credentialMCP
	f.add(secretGrant("l1", "Claude"))
	st.security.state = mail.TwoFactor{Available: true}
	res, _ := submit(t, h, http.MethodPost, pathRenew, sessionCookies(), renewForm("bon-mot-de-passe"), nil)
	got := f.renewed()
	if res.StatusCode != http.StatusSeeOther || len(got) != 1 || got[0].Password != "bon-mot-de-passe" || got[0].Early != "" || got[0].ID != "l1" {
		t.Fatalf("%d %+v", res.StatusCode, got)
	}
}

// What a visit judges a grant against holds the secrets too: a live grant whose secret is in the
// account is not told gone, and a secret no grant holds, once it is old enough, is removed as a
// secret, not as an application password.
func TestVisitWithSecrets(t *testing.T) {
	h, st, f := serverGateway(t)
	f.credential = credentialMCP
	st.security.state = mail.TwoFactor{Available: true}
	f.add(secretGrant("l1", "Claude"))
	st.security.secrets = []mail.McpSecret{secret(mcpPrefix + "Claude"), secret(mcpPrefix + "Orphelin")}
	if body := readSecurity(t, h); strings.Contains(body, "Ne peut plus servir") {
		t.Error("l'accès dit mort alors que son secret est dans le compte")
	}
	res, _ := visitFromPage(t, h)
	if res.StatusCode != http.StatusOK || !slices.Equal(st.security.revokedSecs, []string{mcpPrefix + "Orphelin"}) || len(st.security.revokedApps) != 0 {
		t.Fatalf("%d secrets %v, mots de passe %v", res.StatusCode, st.security.revokedSecs, st.security.revokedApps)
	}
	// Its secret gone from the account, the grant can no longer serve.
	st.security.secrets = nil
	if body := readSecurity(t, h); !strings.Contains(body, "Ne peut plus servir") {
		t.Error("l'accès sans secret n'est pas dit mort")
	}
}

// Removing a grant that holds a secret removes the secret, not an application password.
func TestRevokeRemovesTheSecret(t *testing.T) {
	h, st, f := serverGateway(t)
	f.credential = credentialMCP
	f.add(secretGrant("l1", "Claude"))
	st.security.secrets = []mail.McpSecret{secret(mcpPrefix + "Claude")}
	res, _ := submit(t, h, http.MethodPost, pathRemove, sessionCookies(), url.Values{"csrf": {tokenCSRFTest}, "id": {"l1"}}, nil)
	if res.StatusCode != http.StatusSeeOther || !slices.Equal(st.security.revokedSecs, []string{mcpPrefix + "Claude"}) || len(st.security.revokedApps) != 0 {
		t.Fatalf("%d %v %v", res.StatusCode, st.security.revokedSecs, st.security.revokedApps)
	}
}

// Closing MCP removes the secrets the gateway names, whether or not the account has a second factor.
func TestDeactivateRemovesTheSecrets(t *testing.T) {
	h, st, f := serverGateway(t)
	f.credential = credentialMCP
	st.security.state = mail.TwoFactor{Available: true}
	f.add(secretGrant("l1", "Claude"), liveGrant("l2", "Ancien"))
	st.security.secrets = []mail.McpSecret{secret(mcpPrefix + "Claude")}
	res, _ := submit(t, h, http.MethodPost, pathDeactivate, sessionCookies(), url.Values{"csrf": {tokenCSRFTest}}, nil)
	if res.StatusCode != http.StatusSeeOther || !slices.Equal(st.security.revokedSecs, []string{mcpPrefix + "Claude"}) {
		t.Fatalf("%d %v", res.StatusCode, st.security.revokedSecs)
	}
}

// The refusals of the gateway to a creation by the password each have their words, and nothing is written.
func TestConnectByPasswordRefusals(t *testing.T) {
	for code, want := range map[string]string{refusedNoSecondFactor: french.T(connectNoSecondFactor), refusedTwoFactorSetup: french.T(connectNoSecondFactor),
		refusedCodeNeeded: french.T(connectNoCode), refusedPasswordExpired: french.T(connectPasswordToChange)} {
		h, st, f := serverGateway(t)
		f.credential = credentialMCP
		st.security.state = mail.TwoFactor{Available: true}
		f.createStatus, f.createError = http.StatusForbidden, code
		_, body := submit(t, h, http.MethodPost, pathConnectNew, sessionCookies(), withPassword(grantForm(), "bon-mot-de-passe"), nil)
		if !strings.Contains(html.UnescapeString(body), want) {
			t.Errorf("%s : %q absent", code, want)
		}
	}
}

// A gateway turned back to the application passwords still lists grants that hold a secret: their secrets are read, and a
// live grant whose secret is in the account is not told gone, nor revoked by the visit that fires on the page.
func TestSecretGrantUnderAnApplicationPasswordGateway(t *testing.T) {
	h, st, f := serverGateway(t) // credential "": the application passwords; the account has a second factor and the apps
	f.add(secretGrant("l1", "Claude"))
	st.security.secrets = []mail.McpSecret{secret(mcpPrefix + "Claude")}
	body := readSecurity(t, h)
	if strings.Contains(body, "Ne peut plus servir") || strings.Contains(body, `id="connectees-visite"`) {
		t.Error("l'accès à secret est dit mort, ou la visite s'annonce, alors que son secret est dans le compte")
	}
	if res, _ := visitFromPage(t, h); res.StatusCode != http.StatusOK || len(f.revoked()) != 0 || len(st.security.revokedSecs) != 0 {
		t.Fatalf("%d : la visite a retiré %v %v", res.StatusCode, f.revoked(), st.security.revokedSecs)
	}
	// Its secret really gone: the grant is told gone, and the visit removes it.
	st.security.secrets = nil
	if body := readSecurity(t, h); !strings.Contains(body, "Ne peut plus servir") {
		t.Error("l'accès sans secret n'est pas dit mort")
	}
}

// Secrets that cannot be read judge nothing: no grant is told gone, and the visit removes nothing.
func TestSecretsUnreadJudgeNothing(t *testing.T) {
	h, st, f := serverGateway(t)
	f.add(secretGrant("l1", "Claude"))
	st.security.secretsErr = errors.New("mailboxd ne répond pas")
	if body := readSecurity(t, h); strings.Contains(body, "Ne peut plus servir") {
		t.Error("la carte juge sans avoir lu les secrets")
	}
	if res, body := visitFromPage(t, h); res.StatusCode != http.StatusOK || !strings.Contains(body, french.T(visitNoSecrets)) || len(f.revoked()) != 0 {
		t.Fatalf("%d %s : la visite a retiré %v", res.StatusCode, body, f.revoked())
	}
}

// An application password that bears the name of a secret grant is nobody's: the visit removes it as an application
// password, and the secret stays.
func TestApplicationPasswordOfASecretGrantsName(t *testing.T) {
	h, st, f := serverGateway(t)
	f.add(secretGrant("l1", "Claude"))
	st.security.secrets = []mail.McpSecret{secret(mcpPrefix + "Claude")}
	st.addApp(appPassword(mcpPrefix+"Claude", 3*time.Hour))
	if res, _ := visitFromPage(t, h); res.StatusCode != http.StatusOK ||
		!slices.Equal(st.security.revokedApps, []string{mcpPrefix + "Claude"}) || len(st.security.revokedSecs) != 0 {
		t.Fatalf("%d apps %v secrets %v", res.StatusCode, st.security.revokedApps, st.security.revokedSecs)
	}
}
