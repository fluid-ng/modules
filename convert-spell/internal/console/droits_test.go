// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin/demo"
)

// later moves the console's clock: the second factor of the session ages.
func (h *harness) later(d time.Duration) {
	h.server.now = func() time.Time { return time.Now().Add(d) }
}

func (h *harness) grantForm(tok string) url.Values {
	return url.Values{"csrf": {tok}, "cible_type": {"domain"}, "cible": {"exemple.test"}, "beneficiaire": {"domaine@filiale.test"},
		"type_beneficiaire": {"usr"}, "droit": {"setAccountPassword"}}
}

func (h *harness) grants() int {
	h.spy.mu.Lock()
	defer h.spy.mu.Unlock()
	return h.spy.grantCalls
}

func TestRightsScreenListsGrants(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	res, body := h.get("/ngadmin/domaines/filiale.test/droits")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "domaine@filiale.test") || !strings.Contains(body, "domainAdminRights") ||
		!strings.Contains(body, "Admin de domaine") {
		t.Errorf("droits du domaine : %d", res.StatusCode)
	}
	if _, body := h.get("/ngadmin/domaines/filiale.test"); !strings.Contains(body, `/ngadmin/domaines/filiale.test/droits"`) {
		t.Error("lien vers les droits absent de la fiche du domaine")
	}
	if _, body := h.get("/ngadmin/droits"); !strings.Contains(body, "zcs-ng-exporter@exemple.test") || !strings.Contains(body, "getServerStats") {
		t.Error("droits globaux : le compte de l'exporteur et ses droits")
	}
	if _, body := h.get("/ngadmin/cos/default/droits"); !strings.Contains(body, "domainAdminCosRights") {
		t.Error("droits sur la classe default")
	}
}

// Right after sign-in, the code is fresh: the grant goes through, written to the audit with what
// was granted, before and after the server's answer.
func TestGrantWithFreshCode(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/domaines/exemple.test/droits")
	res, _ := h.post("/ngadmin/droits/accorder", h.grantForm(tok))
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ngadmin/domaines/exemple.test/droits" {
		t.Fatalf("octroi : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if _, body := h.get("/ngadmin/domaines/exemple.test/droits"); !strings.Contains(body, "Accordé : ") || !strings.Contains(body, "setAccountPassword") {
		t.Error("le droit accordé doit être listé, avec un message")
	}
	lines := h.auditLines()
	for _, want := range []string{`"phase":"intention","admin":{"id":`, `"action":"right.grant","soap":["GrantRight"],"cible":{"type":"domain","nom":"exemple.test"}`,
		`"beneficiaire":"domaine@filiale.test"`, `"phase":"resultat"`, `"resultat":"ok"`} {
		if !strings.Contains(lines, want) {
			t.Errorf("journal : %s absent", want)
		}
	}
	if strings.Contains(lines, `"action":"confirmation"`) {
		t.Error("code frais : pas de confirmation attendue")
	}
}

// After five minutes, the action waits for the password and a code, which the server checks; a
// wrong code changes nothing; the token of the confirmation is revoked at once; the password never
// reaches the page or the audit.
func TestRightsActionAsksSecondConfirmation(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	tok := h.csrf("/ngadmin/domaines/exemple.test/droits")
	form := h.grantForm(tok)
	res, body := h.post("/ngadmin/droits/accorder", form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || !strings.Contains(body, `name="confirmer"`) {
		t.Fatalf("confirmation attendue : %d", res.StatusCode)
	}
	for _, f := range []string{`name="beneficiaire" value="domaine@filiale.test"`, `name="droit" value="setAccountPassword"`, `name="cible" value="exemple.test"`} {
		if !strings.Contains(body, f) {
			t.Errorf("champ de l'action non repris : %s", f)
		}
	}
	if h.grants() != 0 {
		t.Fatal("rien ne doit partir avant la confirmation")
	}

	const secret = "mot-de-passe-de-confirmation"
	form.Set("confirmer", "1")
	form.Set("motdepasse", secret)
	form.Set("code", "000000")
	res, body = h.post("/ngadmin/droits/accorder", form)
	if res.StatusCode != http.StatusUnauthorized || !strings.Contains(body, "incorrect") || h.grants() != 0 {
		t.Fatalf("mauvais code : %d, %d appel(s)", res.StatusCode, h.grants())
	}
	if strings.Contains(body, secret) {
		t.Error("le mot de passe revient dans la page")
	}

	form.Set("code", demo.Code)
	res, _ = h.post("/ngadmin/droits/accorder", form)
	if res.StatusCode != http.StatusSeeOther || h.grants() != 1 {
		t.Fatalf("bon code : %d, %d appel(s)", res.StatusCode, h.grants())
	}
	h.spy.mu.Lock()
	confirmToken := h.spy.tokens[len(h.spy.tokens)-2]
	revoked := slices.Contains(h.spy.logouts, confirmToken)
	h.spy.mu.Unlock()
	if !revoked {
		t.Error("le jeton de la confirmation doit être révoqué : seul le résultat compte")
	}
	lines := h.auditLines()
	if strings.Contains(lines, secret) {
		t.Error("le mot de passe est dans le journal")
	}
	for _, want := range []string{`"action":"confirmation","resultat":"refuse","detail":"code refused"`, `"action":"confirmation","resultat":"ok"`} {
		if !strings.Contains(lines, want) {
			t.Errorf("journal : %s absent", want)
		}
	}
	if i, j := strings.Index(lines, `"action":"confirmation","resultat":"ok"`), strings.Index(lines, `"action":"right.grant"`); i < 0 || j < i {
		t.Error("la confirmation doit précéder l'action au journal")
	}

	// Confirmed: the next action within five minutes goes straight through.
	form = h.grantForm(tok)
	form.Set("droit", "listAccount")
	if res, _ := h.post("/ngadmin/droits/accorder", form); res.StatusCode != http.StatusSeeOther || h.grants() != 2 {
		t.Errorf("seconde action dans la fenêtre : %d", res.StatusCode)
	}
}

// The confirmation is that of the session's account: an account typed into the form is ignored.
func TestConfirmationUsesTheSessionAccount(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	h.later(confirmWindow + time.Minute)
	tok := h.csrf("/ngadmin/domaines/filiale.test")
	form := h.grantForm(tok)
	form.Set("cible", "filiale.test")
	form.Set("confirmer", "1")
	form.Set("compte", "admin@exemple.test")
	form.Set("motdepasse", "x")
	form.Set("code", demo.Code)
	res, body := h.post("/ngadmin/droits/accorder", form)
	h.spy.mu.Lock()
	logins := slices.Clone(h.spy.logins)
	h.spy.mu.Unlock()
	if got := logins[len(logins)-1]; got != "domaine@filiale.test" {
		t.Errorf("confirmation avec le compte %s", got)
	}
	// Confirmed, the server then refuses the grant itself: the delegated admin may not grant.
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body, "insufficient right to grant") {
		t.Errorf("refus du serveur attendu : %d", res.StatusCode)
	}
}

func TestDelegatedAdminAndRights(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	// viewGrants is reading zimbraACE: a domain administrator reads every attribute of his domain
	// (getDomain). The link and the page agree, as the server decides; nothing on another domain.
	if res, _ := h.get("/ngadmin/domaines/filiale.test/droits"); res.StatusCode != http.StatusOK {
		t.Errorf("droits de son domaine : %d", res.StatusCode)
	}
	if _, body := h.get("/ngadmin/domaines/filiale.test"); !strings.Contains(body, `/ngadmin/domaines/filiale.test/droits"`) {
		t.Error("lien vers les droits de son domaine")
	}
	res, body := h.get("/ngadmin/domaines/exemple.test/droits")
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body, "viewGrants") {
		t.Errorf("droits d'un autre domaine : %d", res.StatusCode)
	}
	if _, body := h.get("/ngadmin/domaines"); strings.Contains(body, "Droits globaux") {
		t.Error("les droits globaux ne sont proposés qu'aux administrateurs globaux")
	}
	// Passing on the right to delegate is for global administrators: refused before the server.
	tok := h.csrf("/ngadmin/domaines/filiale.test")
	form := h.grantForm(tok)
	form.Set("cible", "filiale.test")
	form.Set("delegation", "on")
	res, body = h.post("/ngadmin/droits/accorder", form)
	if res.StatusCode != http.StatusBadRequest && res.StatusCode != http.StatusForbidden || h.grants() != 0 {
		t.Errorf("délégation par un admin délégué : %d, %d appel(s)", res.StatusCode, h.grants())
	}
	_ = body
}

// The server's refusal shows with its own wording, and the form keeps what was typed.
func TestGrantRefusedKeepsInput(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/domaines/exemple.test/droits")
	form := h.grantForm(tok)
	form.Set("beneficiaire", "camille.bernard@exemple.test")
	res, body := h.post("/ngadmin/droits/accorder", form)
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "must be a delegated admin account") ||
		!strings.Contains(body, "doit être un administrateur délégué") {
		t.Errorf("bénéficiaire qui n'est pas administrateur : %d", res.StatusCode)
	}
	// A right the server does not declare: the console refuses it before asking the server.
	form.Set("beneficiaire", "domaine@filiale.test")
	form.Set("droit", "autre")
	form.Set("droit_autre", "droitInexistant")
	before := h.grants()
	if res, body := h.post("/ngadmin/droits/accorder", form); res.StatusCode != http.StatusBadRequest ||
		!strings.Contains(body, "Ce droit n&#39;est pas dans la liste du serveur.") || h.grants() != before {
		t.Errorf("droit inconnu : %d, %d appel(s) au serveur", res.StatusCode, h.grants()-before)
	}
	if !strings.Contains(body, `name="beneficiaire" value="camille.bernard@exemple.test"`) {
		t.Error("la saisie doit rester dans le formulaire")
	}
	if !strings.Contains(h.auditLines(), `"resultat":"refuse","code":"service.INVALID_REQUEST"`) {
		t.Error("le refus doit être au journal")
	}
}

func TestRevoke(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	const row = `<input type="hidden" name="droit" value="domainAdminRights">`
	if _, body := h.get("/ngadmin/domaines/filiale.test/droits"); !strings.Contains(body, row) {
		t.Fatal("témoin : le droit à retirer doit être listé")
	}
	tok := h.csrf("/ngadmin/domaines/filiale.test/droits")
	form := url.Values{"csrf": {tok}, "cible_type": {"domain"}, "cible": {"filiale.test"}, "beneficiaire": {"domaine@filiale.test"},
		"type_beneficiaire": {"usr"}, "droit": {"domainAdminRights"}}
	if res, _ := h.post("/ngadmin/droits/retirer", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("retrait : %d", res.StatusCode)
	}
	if _, body := h.get("/ngadmin/domaines/filiale.test/droits"); strings.Contains(body, row) {
		t.Error("le droit retiré est encore listé")
	}
	res, body := h.post("/ngadmin/droits/retirer", form)
	if res.StatusCode != http.StatusNotFound || !strings.Contains(body, "plus accordé") {
		t.Errorf("retrait d'un droit déjà retiré : %d", res.StatusCode)
	}
	if !strings.Contains(h.auditLines(), `"action":"right.revoke","soap":["RevokeRight"]`) {
		t.Error("retrait absent du journal")
	}
}

// getAccountInfo finds an account by its name, getAccount reads it: the choices say which is which.
func TestRightChoicesFindAndRead(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	_, body := h.get("/ngadmin/domaines/exemple.test/droits")
	if !strings.Contains(body, `<option value="getAccount" >Lire les fiches des comptes</option>`) ||
		!strings.Contains(body, `<option value="getAccountInfo" >Trouver un compte par son nom (sans ses attributs)</option>`) {
		t.Error("choix getAccount et getAccountInfo")
	}
}
