// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/admin/demo"
	"github.com/fluid-ng/modules/front/internal/i18n"

	"context"
	"github.com/fluid-ng/modules/front/internal/gateway/wire"
	"github.com/fluid-ng/modules/front/internal/gwadmin"
)

func (h *harness) tfPost(name, key, value string, extra url.Values) (*http.Response, string) {
	h.t.Helper()
	f := url.Values{"csrf": {h.csrf("/ngadmin/comptes/" + name)}, "setting": {key}, "value": {value}}
	for k, v := range extra {
		f[k] = v
	}
	return h.post("/ngadmin/comptes/"+name+"/two-factor-settings", f)
}

const confirmed = "confirmer"

// attenduOfCard reads the number of accesses the card of the application passwords sends back.
var attenduOfCard = regexp.MustCompile(`name="setting" value="app-passwords">\s*<input type="hidden" name="expected" value="(\d+)"`)

func confirmForm() url.Values {
	return url.Values{confirmed: {"1"}, "motdepasse": {"x-essai"}, "code": {demo.Code}}
}

// The card shows the three settings of the account over its class's, and each changes only its own attribute.
func TestTwoFactorCard(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	_, body := h.get("/ngadmin/comptes/" + syncName)
	for _, want := range []string{`id="two-factor"`, `name="setting" value="offered"`, `name="setting" value="required"`,
		`name="setting" value="app-passwords"`, "Mots de passe d&#39;application"} {
		if !strings.Contains(body, want) {
			t.Errorf("card: %q missing", want)
		}
	}
	// Setting one attribute does not touch the others.
	h.later(confirmWindow + time.Minute)
	before := h.fwdAttrs(syncName)
	if res, _ := h.tfPost(syncName, "offered", "TRUE", nil); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("proposee: %d", res.StatusCode)
	}
	after := h.fwdAttrs(syncName)
	if after.Get(tfAvailable) != "TRUE" || after.Get(tfRequired) != before.Get(tfRequired) || after.Get(tfAppPass) != before.Get(tfAppPass) {
		t.Errorf("attributes: %v -> %v", before, after)
	}
	// Back to the class.
	if res, _ := h.tfPost(syncName, "offered", "", nil); res.StatusCode != http.StatusSeeOther || h.fwdAttrs(syncName).Get(tfAvailable) != "" {
		t.Errorf("back to the class: %d", res.StatusCode)
	}
	if lines := h.auditLines(); !strings.Contains(lines, `"action":"account.two-factor-settings"`) {
		t.Error("the journal does not have the gesture")
	}
	// Unknown setting, unknown value.
	if res, _ := h.tfPost(syncName, "autre", "TRUE", nil); res.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown setting: %d", res.StatusCode)
	}
	if res, _ := h.tfPost(syncName, "required", "PEUT-ETRE", nil); res.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown value: %d", res.StatusCode)
	}
}

// « Required » asks the code in both directions: it is the setting a user cannot leave.
func TestTwoFactorRequiredAsksConfirmationBothWays(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	writes := h.accountWrites()
	res, body := h.tfPost(syncName, "required", "TRUE", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || h.accountWrites() != writes {
		t.Fatalf("opening: %d", res.StatusCode)
	}
	if res, _ = h.tfPost(syncName, "required", "TRUE", confirmForm()); res.StatusCode != http.StatusSeeOther || h.fwdAttrs(syncName).Get(tfRequired) != "TRUE" {
		t.Fatalf("confirmed: %d", res.StatusCode)
	}
	h.later(2*confirmWindow + time.Minute)
	if res, body = h.tfPost(syncName, "required", "FALSE", nil); res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") {
		t.Fatalf("closing: %d", res.StatusCode)
	}
	if h.fwdAttrs(syncName).Get(tfRequired) != "TRUE" {
		t.Error("closed before the confirmation")
	}
	if res, _ = h.tfPost(syncName, "required", "FALSE", confirmForm()); res.StatusCode != http.StatusSeeOther || h.fwdAttrs(syncName).Get(tfRequired) != "FALSE" {
		t.Fatalf("closing confirmed: %d", res.StatusCode)
	}
}

// Opening the application passwords opens an access by password; closing them may cut accesses, and the confirmation says how many
// MCP accesses the account has when the gateway is there to count them.
func TestApplicationPasswords(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	d := h.withGateway()
	h.setAccount(syncName, admin.Attrs{tfAppPass: {"TRUE"}})
	h.later(confirmWindow + time.Minute)
	// The card says how many live MCP accesses closing may cut, and carries that number in its form, as the browser sends it back.
	_, page := h.get("/ngadmin/comptes/" + syncName)
	m := attenduOfCard.FindStringSubmatch(page)
	if m == nil || m[1] != "2" || !strings.Contains(page, "dont 2 vivants") {
		t.Fatalf("the card does not carry the number of accesses: %v", m)
	}
	attendu := m[1]
	// A count that is not the true one is refused; the true one, read from the card, is said in the confirmation.
	if res, _ := h.tfPost(syncName, "app-passwords", "FALSE", url.Values{"expected": {"5"}}); res.StatusCode != http.StatusConflict {
		t.Fatalf("a wrong count: %d", res.StatusCode)
	}
	res, body := h.tfPost(syncName, "app-passwords", "FALSE", url.Values{"expected": {attendu}})
	if res.StatusCode != http.StatusOK || !strings.Contains(html.UnescapeString(body), "révoque tout de suite les accès MCP du compte (2 accès)") || h.fwdAttrs(syncName).Get(tfAppPass) != "TRUE" {
		t.Fatalf("closing: %d", res.StatusCode)
	}
	form := confirmForm()
	form.Set("expected", attendu)
	if res, _ = h.tfPost(syncName, "app-passwords", "FALSE", form); res.StatusCode != http.StatusSeeOther || h.fwdAttrs(syncName).Get(tfAppPass) != "FALSE" {
		t.Fatalf("closing confirmed: %d", res.StatusCode)
	}
	// the closing revokes the account's MCP accesses first, through the gateway, and erases no application password.
	if left := h.list(d).Grants; len(left) != 0 {
		t.Errorf("the MCP accesses of the account were not revoked: %d left", len(left))
	}
	if !strings.Contains(h.lastFlash(t), "2 accès MCP révoqués") {
		t.Error("the message does not say how many accesses were revoked")
	}
	if !strings.Contains(h.auditLines(), `"mcp_accesses_revoked":2`) {
		t.Error("the journal does not say the accesses were revoked")
	}
	// Opening: confirmed too.
	h.later(2*confirmWindow + time.Minute)
	if res, body = h.tfPost(syncName, "app-passwords", "TRUE", nil); res.StatusCode != http.StatusOK || !strings.Contains(body, "Un logiciel pourra se connecter") {
		t.Fatalf("opening: %d", res.StatusCode)
	}
}

// Without the gateway, closing says it may cut accesses, with no number.
func TestApplicationPasswordsWithoutTheGateway(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.setAccount(syncName, admin.Attrs{tfAppPass: {"TRUE"}})
	h.later(confirmWindow + time.Minute)
	_, card := h.get("/ngadmin/comptes/" + syncName)
	res, body := h.tfPost(syncName, "app-passwords", "FALSE", nil)
	body = html.UnescapeString(body)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "empêche les nouvelles connexions") {
		t.Fatalf("%d", res.StatusCode)
	}
	// No gateway on this server: nothing about the MCP, neither on the card nor in the confirmation, and no failure of a gateway.
	for name, text := range map[string]string{"card": html.UnescapeString(card), "confirmation": body} {
		if strings.Contains(text, "MCP") || strings.Contains(text, "passerelle") {
			t.Errorf("%s speaks of the MCP on a server without it", name)
		}
	}
	if res, _ = h.tfPost(syncName, "app-passwords", "FALSE", confirmForm()); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("confirmed: %d", res.StatusCode)
	}
	_, after := h.get("/ngadmin/comptes/" + syncName)
	if strings.Contains(html.UnescapeString(after), "passerelle") || strings.Contains(h.auditLines(), `"mcp_revocation`) {
		t.Error("a failure of a gateway that is not there")
	}
}

// A delegated administrator who holds the right on the account: the closing revokes the MCP accesses through the gateway, which judges
// the account with the administrator's own token, as for a global one. The page does not send it to a global administrator.
func TestApplicationPasswordsOfADelegatedAdministrator(t *testing.T) {
	h := newHarness(t)
	name := "hugo.lambert@filiale.test"
	h.setAccount(name, admin.Attrs{tfAppPass: {"TRUE"}})
	// The delegate holds, on the account's domain, the right to set the application passwords.
	h.grantTo(admin.Grant{TargetType: admin.TargetDomain, Target: "filiale.test", GranteeType: admin.GranteeAccount, Grantee: "domaine@filiale.test",
		Right: "set.account." + tfAppPass})
	h.signIn("domaine@filiale.test")
	h.withGateway()
	h.later(confirmWindow + time.Minute)
	_, card := h.get("/ngadmin/comptes/" + name)
	if strings.Contains(html.UnescapeString(card), "administrateur global sur la page MCP du compte") {
		t.Error("the card sends a delegated administrator to a global one")
	}
	res, body := h.tfPost(name, "app-passwords", "FALSE", nil)
	body = html.UnescapeString(body)
	if res.StatusCode != http.StatusOK || strings.Contains(body, "un administrateur global les révoque") || strings.Contains(body, "La passerelle ne répond pas") {
		t.Fatalf("the confirmation: %d", res.StatusCode)
	}
	if res, _ = h.tfPost(name, "app-passwords", "FALSE", confirmForm()); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("confirmed: %d", res.StatusCode)
	}
	lines := h.auditLines()
	if strings.Contains(lines, `"mcp_revocation":"not_global"`) || strings.Contains(lines, `"mcp_revocation":"failed"`) {
		t.Errorf("the journal: %s", lines)
	}
}

// An access held by the ceiling does not serve, and the ceiling may be raised: the closing revokes it all the same. The number announced,
// checked and revoked is every access of the account, and the card says how many of them live.
func TestApplicationPasswordsRevokeTheHeldAccesses(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	d := h.withGateway()
	h.setAccount(syncName, admin.Attrs{tfAppPass: {"TRUE"}})
	for _, g := range h.list(d).Grants {
		d.Hold(g.ID, time.Now().Add(-time.Hour))
	}
	_, card := h.get("/ngadmin/comptes/" + syncName)
	card = html.UnescapeString(card)
	m := attenduOfCard.FindStringSubmatch(card)
	if m == nil || m[1] != "2" || !strings.Contains(card, "dont 0 vivants") {
		t.Fatalf("the card does not announce the held accesses: %v", m)
	}
	h.later(confirmWindow + time.Minute)
	res, body := h.tfPost(syncName, "app-passwords", "FALSE", url.Values{"expected": {m[1]}})
	if res.StatusCode != http.StatusOK || !strings.Contains(html.UnescapeString(body), "(2 accès)") || strings.Contains(html.UnescapeString(body), "aucun accès MCP à révoquer") {
		t.Fatalf("the confirmation does not count the held accesses: %d", res.StatusCode)
	}
	form := confirmForm()
	form.Set("expected", m[1])
	if res, _ = h.tfPost(syncName, "app-passwords", "FALSE", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("confirmed: %d", res.StatusCode)
	}
	if left := d.Count(); left != 0 {
		t.Errorf("%d held accesses left: opening the passwords and raising the ceiling would give them back", left)
	}
}

// A class of service carries the application passwords, guarded as the second factor is.
func TestClassApplicationPasswordsAreGuarded(t *testing.T) {
	if got := cosGuardedChanges(i18n.English, admin.Attrs{}, admin.Attrs{tfAppPass: {"TRUE"}}); len(got) != 1 || !strings.Contains(got[0], "application passwords") {
		t.Fatalf("the application passwords of a class are not guarded: %v", got)
	}
	found := false
	for _, f := range cosFields() {
		found = found || f.form == "app-passwords"
	}
	if !found {
		t.Fatal("the class form has no field for them")
	}
}

// The MCP page of an account says what it lacks to have an access: the second factor, the application passwords.
func TestMCPAccountSaysWhatItLacks(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.withGateway()
	h.setAccount(syncName, admin.Attrs{tfAppPass: {"FALSE"}, tfAvailable: {"FALSE"}})
	_, body := h.get("/ngadmin/comptes/" + syncName + "/mcp")
	for _, want := range []string{"double authentification n&#39;est pas proposée", "mots de passe d&#39;application sont fermés"} {
		if !strings.Contains(body, want) {
			t.Errorf("%q missing", want)
		}
	}
}

// A gateway that is there and does not answer holds nothing back: the page of an account answers within the bound, without the
// number, and closing the application passwords is announced all the same, without a count, and cuts nothing in the gateway.
func TestApplicationPasswordsWithAGatewayThatDoesNotAnswer(t *testing.T) {
	old := mcpCountTime
	mcpCountTime = 200 * time.Millisecond
	t.Cleanup(func() { mcpCountTime = old })
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	d := h.withGateway()
	h.setAccount(syncName, admin.Attrs{tfAppPass: {"TRUE"}})
	d.Stall()
	start := time.Now()
	res, page := h.get("/ngadmin/comptes/" + syncName)
	if res.StatusCode != http.StatusOK || time.Since(start) > 3*time.Second {
		t.Fatalf("the account page held back by a gateway that does not answer: %d in %v", res.StatusCode, time.Since(start))
	}
	if strings.Contains(page, "vivants") || attenduOfCard.MatchString(page) {
		t.Error("a count is shown that nothing gave")
	}
	if !strings.Contains(page, `id="two-factor"`) {
		t.Error("the card is gone with the count")
	}
	h.later(confirmWindow + time.Minute)
	res, body := h.tfPost(syncName, "app-passwords", "FALSE", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(html.UnescapeString(body), "empêche les nouvelles connexions") || h.fwdAttrs(syncName).Get(tfAppPass) != "TRUE" {
		t.Fatalf("closing without a count: %d", res.StatusCode)
	}
	if res, _ = h.tfPost(syncName, "app-passwords", "FALSE", confirmForm()); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("closing confirmed: %d", res.StatusCode)
	}
	if grants := d.Count(); grants != 2 {
		t.Errorf("a gateway that does not answer lost %d accesses", 2-grants)
	}
	// The flash is read on the account's page (bounded), not on the MCP page, which waits for the gateway it is about.
	_, shown := h.get("/ngadmin/comptes/" + syncName)
	if flash := html.UnescapeString(shown); !strings.Contains(flash, "n'ont pas été révoqués") {
		t.Errorf("the closing does not say the accesses were not revoked: %s", flash)
	}
	if !strings.Contains(h.auditLines(), `"mcp_revocation":"failed"`) {
		t.Error("the journal does not say the revocation did not happen")
	}
}

// The card and the MCP page of an account in English, and the plural of a count (one access, not « 1 accès retirés »).
func TestTwoFactorAndMCPAccountInEnglish(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	d := h.withGateway()
	h.setAccount(syncName, admin.Attrs{tfAppPass: {"TRUE"}})
	get := func(path, lang string) string {
		req, _ := http.NewRequest(http.MethodGet, h.srv.URL+path, nil)
		if lang != "" {
			req.Header.Set("Accept-Language", lang)
		}
		res, err := h.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return html.UnescapeString(string(b))
	}
	card := get("/ngadmin/comptes/"+syncName, "en")
	for _, want := range []string{"Two-factor authentication and application passwords", "Two-factor authentication required", "2 MCP accesses", "2 of them live", "inherited from the class"} {
		if !strings.Contains(card, want) {
			t.Errorf("card in English: %q missing", want)
		}
	}
	base := "/ngadmin/comptes/" + syncName + "/mcp"
	page := get(base, "en")
	for _, want := range []string{"Close the account (2 accesses removed)", "Remove the 2 accesses of the account", "State", "turned on by the user"} {
		if !strings.Contains(page, want) {
			t.Errorf("MCP page of the account in English: %q missing", want)
		}
	}
	if strings.Contains(card+page, "Fiche du compte") || strings.Contains(page, "Fermer le compte") {
		t.Error("French in the English pages")
	}
	// One access left, then the account closed: the singular, in English and in French.
	id := h.list(d).Grants[0].ID
	if res, _ := h.post(base+"/access/revoke", h.mcpForm(base, url.Values{"access": {id}})); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("revoke: %d", res.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodPost, h.srv.URL+base+"/close", strings.NewReader(url.Values{"csrf": {h.csrf(base)}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Accept-Language", "en")
	if res, err := h.client.Do(req); err != nil || res.StatusCode != http.StatusSeeOther {
		t.Fatalf("close: %v %v", res, err)
	}
	if flash := get(base, "en"); !strings.Contains(flash, "1 access removed.") || strings.Contains(flash, "1 accesses") {
		t.Errorf("the singular in English: %s", flash)
	}
}

// Before closing or opening the application passwords, the page says what it does and what it leaves: the MCP accesses revoked, no
// password erased, all of them serving again once opened, a removal being the user's. French and English.
func TestApplicationPasswordsSayWhatTheyLeave(t *testing.T) {
	for _, c := range []struct {
		lang                   string
		card, closing, opening []string
	}{
		{"fr",
			[]string{"Fermer n'efface aucun mot de passe d'application", "les rouvrir les fait tous resservir", "dans le webmail de l'utilisateur", "révoque les accès MCP du compte", "2 accès MCP", "dont 2 vivants"},
			[]string{"Cela révoque tout de suite les accès MCP du compte (2 accès)", "empêche les nouvelles connexions", "durent encore un moment", "Fermer n'efface aucun mot de passe d'application"},
			[]string{"les rouvrir les fait tous resservir", "dans le webmail de l'utilisateur", "Un logiciel pourra se connecter"}},
		{"en",
			[]string{"Closing erases no application password", "opening them again makes every one serve again", "in the user's webmail", "revokes the account's MCP accesses", "2 MCP accesses", "2 of them live"},
			[]string{"This revokes the MCP accesses of the account (2 accesses) at once", "prevents new connections", "last a while", "Closing erases no application password"},
			[]string{"opening them again makes every one serve again", "in the user's webmail", "Software will be able to connect"}},
	} {
		h := newHarness(t)
		h.signIn("admin@exemple.test")
		h.withGateway()
		h.setAccount(syncName, admin.Attrs{tfAppPass: {"TRUE"}})
		h.later(confirmWindow + time.Minute)
		do := func(method, path string, form url.Values) string {
			var rd io.Reader
			if form != nil {
				rd = strings.NewReader(form.Encode())
			}
			rq, _ := http.NewRequest(method, h.srv.URL+path, rd)
			if form != nil {
				rq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				rq.Header.Set("Sec-Fetch-Site", "same-origin")
			}
			rq.Header.Set("Accept-Language", c.lang)
			rs, err := h.client.Do(rq)
			if err != nil {
				t.Fatal(err)
			}
			defer rs.Body.Close()
			body, _ := io.ReadAll(rs.Body)
			return html.UnescapeString(string(body))
		}
		page := "/ngadmin/comptes/" + syncName
		post := func(value string) string {
			return do(http.MethodPost, page+"/two-factor-settings", url.Values{"csrf": {h.csrf(page)}, "setting": {"app-passwords"}, "value": {value}, "expected": {"2"}})
		}
		check := func(name, text string, wants []string) {
			for _, want := range wants {
				if !strings.Contains(text, want) {
					t.Errorf("%s, %s: %q missing", c.lang, name, want)
				}
			}
		}
		check("card", do(http.MethodGet, page, nil), c.card)
		check("closing", post("FALSE"), c.closing)
		// Closed, then the confirmation of opening again.
		h.setAccount(syncName, admin.Attrs{tfAppPass: {"FALSE"}})
		h.later(2*confirmWindow + time.Minute)
		check("opening", post("TRUE"), c.opening)
	}
}

// What the console says of the MCP follows the kind of credential the gateway makes its accesses with: under an application password
// it needs the second factor and the application passwords, and says so; under an MCP secret it needs neither, and says nothing of
// it, on the MCP page of an account, in the help of a class, and in the note of the second factor no longer offered.
func TestConsoleTextsFollowTheGatewaysKind(t *testing.T) {
	const (
		lacksTwoFactor = "double authentification n&#39;est pas proposée"
		lacksAppPass   = "mots de passe d&#39;application sont fermés"
		classHelp      = "Le MCP, et les logiciels de messagerie"
		offeredMCP     = "ni créer d&#39;accès MCP"
	)
	for kind, secret := range map[string]bool{"app_password": false, "mcp": true} {
		h := newHarness(t)
		h.signIn("admin@exemple.test")
		d := h.withGateway()
		if secret {
			d.UseSecrets()
		}
		h.setAccount(syncName, admin.Attrs{tfAppPass: {"FALSE"}, tfAvailable: {"TRUE"}})
		_, page := h.get("/ngadmin/comptes/" + syncName + "/mcp")
		_, class := h.get("/ngadmin/cos/default")
		h.later(confirmWindow + time.Minute)
		_, offered := h.tfPost(syncName, "offered", "FALSE", nil)
		for name, c := range map[string]struct {
			text, want string
		}{
			"the page lacks the application passwords": {page, lacksAppPass},
			"the class help":   {class, classHelp},
			"the offered note": {offered, offeredMCP},
		} {
			if has := strings.Contains(c.text, c.want); has == secret {
				t.Errorf("%s, gateway %s: %q present %v", name, kind, c.want, has)
			}
		}
		if secret && strings.Contains(page, lacksTwoFactor) {
			t.Errorf("gateway %s: the page still says the second factor is lacking", kind)
		}
	}
}

// Closing the application passwords of an account that holds an access of each kind revokes the one by application password,
// counts only it, and leaves the one by secret serving, which the confirmation says.
func TestClosingApplicationPasswordsKeepsTheSecretAccesses(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	d := h.withGateway()
	d.UseSecrets()
	d.AddSecret(syncName, "Par secret")
	h.setAccount(syncName, admin.Attrs{tfAppPass: {"TRUE"}})
	_, card := h.get("/ngadmin/comptes/" + syncName)
	card = html.UnescapeString(card)
	m := attenduOfCard.FindStringSubmatch(card)
	if m == nil || m[1] != "2" {
		t.Fatalf("the card counts the accesses by secret: %v", m)
	}
	h.later(confirmWindow + time.Minute)
	res, body := h.tfPost(syncName, "app-passwords", "FALSE", url.Values{"expected": {m[1]}})
	if res.StatusCode != http.StatusOK || !strings.Contains(html.UnescapeString(body), "continuent de servir") {
		t.Fatalf("the confirmation does not say the secret accesses go on: %d", res.StatusCode)
	}
	form := confirmForm()
	form.Set("expected", m[1])
	if res, _ = h.tfPost(syncName, "app-passwords", "FALSE", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("confirmed: %d", res.StatusCode)
	}
	left := h.list(d).Grants
	if len(left) != 1 || left[0].Name != "Par secret" || left[0].Credential != wire.CredentialMCP {
		t.Fatalf("what is left: %+v", left)
	}
}

// A gateway turned back to the application passwords still lists accesses that hold a secret: closing the application passwords of
// an account that has one says that it goes on serving, and does not revoke it. With no access by application password left, it says
// that there is none to revoke.
func TestClosingSaysTheSecretAccessesGoOnUnderAnApplicationPasswordGateway(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	d := h.withGateway() // the application passwords, as the demonstration starts
	d.AddSecret(syncName, "Par secret")
	h.setAccount(syncName, admin.Attrs{tfAppPass: {"TRUE"}})
	h.later(confirmWindow + time.Minute)
	_, card := h.get("/ngadmin/comptes/" + syncName)
	m := attenduOfCard.FindStringSubmatch(html.UnescapeString(card))
	if m == nil || m[1] != "2" {
		t.Fatalf("the card counts the access by secret, or none: %v", m)
	}
	res, body := h.tfPost(syncName, "app-passwords", "FALSE", url.Values{"expected": {m[1]}})
	body = html.UnescapeString(body)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "(2 accès)") || !strings.Contains(body, "continuent de servir") {
		t.Fatalf("the confirmation: %d", res.StatusCode)
	}
	form := confirmForm()
	form.Set("expected", m[1])
	if res, _ = h.tfPost(syncName, "app-passwords", "FALSE", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("confirmed: %d", res.StatusCode)
	}
	if left := h.list(d).Grants; len(left) != 1 || left[0].Credential != wire.CredentialMCP {
		t.Fatalf("what is left: %+v", left)
	}
	// With the access by secret alone: nothing by application password to revoke.
	h2 := newHarness(t)
	h2.signIn("admin@exemple.test")
	d2 := h2.withGateway()
	d2.AddSecret(syncName, "Par secret")
	if _, err := d2.Revoke(context.Background(), gwadmin.Caller{Token: h2.sessionToken()}, wire.RevokeBody{Account: syncName, Credential: wire.CredentialAppPassword}); err != nil {
		t.Fatal(err)
	}
	h2.setAccount(syncName, admin.Attrs{tfAppPass: {"TRUE"}})
	h2.later(confirmWindow + time.Minute)
	_, card = h2.get("/ngadmin/comptes/" + syncName)
	m = attenduOfCard.FindStringSubmatch(html.UnescapeString(card))
	if m == nil || m[1] != "0" {
		t.Fatalf("the card: %v", m)
	}
	res, body = h2.tfPost(syncName, "app-passwords", "FALSE", url.Values{"expected": {"0"}})
	body = html.UnescapeString(body)
	if !strings.Contains(body, "aucun accès MCP par mot de passe d'application à révoquer") || !strings.Contains(body, "continuent de servir") {
		t.Fatalf("the confirmation with the access by secret alone: %d %s", res.StatusCode, body)
	}
}

// The summary and the message of a change say the value the setting takes, not the one it had: « yes → no », never « yes → yes », and
// the message after the gesture gives the new value, for the three settings and in both directions.
func TestTwoFactorChangeSaysTheNewValue(t *testing.T) {
	words := map[string]string{"TRUE": "oui", "FALSE": "non"}
	for _, key := range []string{"offered", "required", "app-passwords"} {
		for _, want := range []string{"TRUE", "FALSE"} {
			t.Run(key+"="+want, func(t *testing.T) {
				h := newHarness(t)
				h.signIn("admin@exemple.test")
				attr := map[string]string{"offered": tfAvailable, "required": tfRequired, "app-passwords": tfAppPass}[key]
				other := map[string]string{"TRUE": "FALSE", "FALSE": "TRUE"}[want]
				h.setAccount(syncName, admin.Attrs{attr: {other}})
				h.later(confirmWindow + time.Minute)
				// the first pass asks for the confirmation, with the summary: from the old value to the new one
				res, body := h.tfPost(syncName, key, want, nil)
				body = html.UnescapeString(body)
				if res.StatusCode == http.StatusOK {
					if strings.Contains(body, words[want]+" → "+words[want]) || !strings.Contains(body, words[other]+" → "+words[want]) {
						t.Errorf("the summary does not say %s → %s:\n%s", words[other], words[want], body)
					}
					res, _ = h.tfPost(syncName, key, want, confirmForm())
				}
				if res.StatusCode != http.StatusSeeOther {
					t.Fatalf("the change: %d", res.StatusCode)
				}
				if got := h.fwdAttrs(syncName).Get(attr); got != want {
					t.Fatalf("the attribute is %q, want %q", got, want)
				}
				_, page := h.get("/ngadmin/comptes/" + syncName)
				page = html.UnescapeString(page)
				if !strings.Contains(page, " de "+syncName+" : "+words[want]+".") {
					t.Errorf("the message after the gesture does not say %q:\n%s", words[want], page)
				}
			})
		}
	}
}
