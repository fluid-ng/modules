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

func (h *harness) groupCalls() int {
	h.spy.mu.Lock()
	defer h.spy.mu.Unlock()
	return h.spy.groupCalls
}

// confirmWith sends the form again with the confirmation: the password, and the code.
func confirmWith(form url.Values, password, code string) url.Values {
	c := url.Values{}
	for k, v := range form {
		c[k] = slices.Clone(v)
	}
	c.Set("confirmer", "1")
	c.Set("motdepasse", password)
	c.Set("code", code)
	return c
}

// The dedicated test of giving a role: after five minutes, nothing reaches the server before the
// password and the code; a wrong code changes nothing; the confirmation's token is revoked; the
// audit holds the confirmation, then the intention with the members before, and the members after.
func TestGiveRoleAsksSecondConfirmation(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	tok := h.csrf("/ngadmin/roles/support@exemple.test")
	form := url.Values{"csrf": {tok}, "role": {"support@exemple.test"}, "membre": {"Domaine@filiale.test"}}
	calls := h.groupCalls()
	res, body := h.post("/ngadmin/roles/donner", form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || h.groupCalls() != calls {
		t.Fatalf("confirmation attendue : %d, %d appel(s)", res.StatusCode, h.groupCalls()-calls)
	}
	for _, f := range []string{`name="role" value="support@exemple.test"`, `name="membre" value="Domaine@filiale.test"`,
		"Donner le rôle support@exemple.test à domaine@filiale.test", `href="/ngadmin/roles/support@exemple.test">Annuler`} {
		if !strings.Contains(body, f) {
			t.Errorf("confirmation : %s absent", f)
		}
	}
	const secret = "mot-de-passe-de-confirmation"
	if res, body = h.post("/ngadmin/roles/donner", confirmWith(form, secret, "000000")); res.StatusCode != http.StatusUnauthorized ||
		h.groupCalls() != calls || strings.Contains(body, secret) {
		t.Fatalf("mauvais code : %d, %d appel(s)", res.StatusCode, h.groupCalls()-calls)
	}
	res, _ = h.post("/ngadmin/roles/donner", confirmWith(form, secret, demo.Code))
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ngadmin/roles/support@exemple.test" || h.groupCalls() != calls+1 {
		t.Fatalf("bon code : %d %s, %d appel(s)", res.StatusCode, res.Header.Get("Location"), h.groupCalls()-calls)
	}
	h.spy.mu.Lock()
	revoked := slices.Contains(h.spy.logouts, h.spy.tokens[len(h.spy.tokens)-2])
	h.spy.mu.Unlock()
	if !revoked {
		t.Error("le jeton de la confirmation doit être révoqué")
	}
	if _, body = h.get("/ngadmin/roles/support@exemple.test"); !strings.Contains(body, "domaine@filiale.test a le rôle support@exemple.test.") ||
		!strings.Contains(body, `href="/ngadmin/administrateurs/domaine@filiale.test"`) {
		t.Error("le nouveau membre doit être listé, avec un message")
	}
	lines := h.auditLines()
	if strings.Contains(lines, secret) {
		t.Error("le mot de passe est dans le journal")
	}
	i := strings.Index(lines, `"action":"confirmation","resultat":"ok"`)
	j := strings.Index(lines, `"action":"role.give","soap":["AddDistributionListMember"],"cible":{"type":"dl"`)
	if i < 0 || j < i {
		t.Fatal("journal : la confirmation, puis l'intention")
	}
	for _, want := range []string{`"avant":{"membres":["assistance@exemple.test"]}`, `"membres":["assistance@exemple.test","domaine@filiale.test"]`} {
		if !strings.Contains(lines[j:], want) {
			t.Errorf("journal : %s absent", want)
		}
	}

	// Within the five minutes, the role is taken back from the administrator's sheet, at once.
	res, _ = h.post("/ngadmin/roles/retirer", url.Values{"csrf": {tok}, "role": {"support@exemple.test"}, "membre": {"domaine@filiale.test"}, "retour": {"fiche"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ngadmin/administrateurs/domaine@filiale.test" || h.groupCalls() != calls+2 {
		t.Fatalf("retrait : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if _, body = h.get("/ngadmin/administrateurs/domaine@filiale.test"); !strings.Contains(body, "plus le rôle support@exemple.test") ||
		!strings.Contains(body, `<option value="support@exemple.test">`) {
		t.Error("retiré : le rôle est de nouveau proposé sur la fiche")
	}
	if !strings.Contains(h.auditLines(), `"action":"role.remove","soap":["RemoveDistributionListMember"]`) {
		t.Error("journal : retrait absent")
	}
}

// The dedicated test of creating a role: confirmation first, then the group, marked as a role,
// then each right of the model, each with its intention in the audit.
func TestCreateRoleAsksSecondConfirmation(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	tok := h.csrf("/ngadmin/roles/nouveau")
	form := url.Values{"csrf": {tok}, "adresse": {"listes@filiale.test"}, "nom": {"Rôle Listes"}, "modele": {"listes"}}
	calls, grants := h.groupCalls(), h.grants()
	res, body := h.post("/ngadmin/roles", form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || h.groupCalls() != calls || h.grants() != grants {
		t.Fatalf("confirmation attendue : %d", res.StatusCode)
	}
	if !strings.Contains(body, "Créer le rôle listes@filiale.test") || !strings.Contains(body, "« Listes de distribution » sur le domaine filiale.test") {
		t.Error("la confirmation dit le rôle et ses droits")
	}
	if res, _ = h.post("/ngadmin/roles", confirmWith(form, "x", "000000")); res.StatusCode != http.StatusUnauthorized || h.groupCalls() != calls {
		t.Fatalf("mauvais code : %d", res.StatusCode)
	}
	if res, _ = h.get("/ngadmin/roles/listes@filiale.test"); res.StatusCode != http.StatusNotFound {
		t.Fatal("rien ne doit être créé avant le bon code")
	}
	res, _ = h.post("/ngadmin/roles", confirmWith(form, "x", demo.Code))
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ngadmin/roles/listes@filiale.test" ||
		h.groupCalls() != calls+1 || h.grants() != grants+1 {
		t.Fatalf("bon code : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	_, body = h.get("/ngadmin/roles/listes@filiale.test")
	if !strings.Contains(body, "créé, avec domainAdminDistributionListRights") || !strings.Contains(body, ">rôle<") ||
		!strings.Contains(body, `href="/ngadmin/domaines/filiale.test/droits">domaine filiale.test`) {
		t.Error("le rôle, marqué, avec son droit sur filiale.test")
	}
	if _, body = h.get("/ngadmin/administrateurs"); !strings.Contains(body, `href="/ngadmin/roles/listes@filiale.test"`) {
		t.Error("le rôle doit être dans la liste")
	}
	lines := h.auditLines()
	i := strings.Index(lines, `"action":"confirmation","resultat":"ok"`)
	j := strings.Index(lines, `"action":"role.create","soap":["CreateDistributionList"]`)
	k := strings.Index(lines, `"action":"right.grant","soap":["GrantRight"],"cible":{"type":"domain","nom":"filiale.test"}`)
	if i < 0 || j < i || k < j {
		t.Fatal("journal : la confirmation, la création, puis le droit")
	}
	for _, want := range []string{`"zimbraIsAdminGroup":"TRUE"`, `"droits":["domainAdminDistributionListRights@filiale.test"]`,
		`"beneficiaire":"listes@filiale.test","droit":"domainAdminDistributionListRights","type":"grp"`} {
		if !strings.Contains(lines[j:], want) {
			t.Errorf("journal : %s absent", want)
		}
	}
}

// A right refused halfway: the role stays, with the rights granted before; the others are not
// sent, and the page says which.
func TestCreateRoleRightRefusedHalfway(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.spy.failRight = "getAccountInfo"
	tok := h.csrf("/ngadmin/roles/nouveau")
	grants := h.grants()
	res, body := h.post("/ngadmin/roles", url.Values{"csrf": {tok}, "adresse": {"aide@exemple.test"}, "modele": {"assistance"}})
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "Rôle aide@exemple.test créé, mais le serveur a refusé « getAccountInfo »") ||
		!strings.Contains(body, "Accordés : setAccountPassword, listAccount.") || h.grants() != grants+3 {
		t.Errorf("refus en cours : %d, %d appel(s)", res.StatusCode, h.grants()-grants)
	}
}

// What the console refuses by itself, before asking anything; nothing reaches the server.
func TestRoleRefusals(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/roles/nouveau")
	calls := h.groupCalls()
	for _, c := range []struct {
		path string
		form url.Values
		want string
	}{
		{"/ngadmin/roles/donner", url.Values{"role": {"support@exemple.test"}, "membre": {"absent@exemple.test"}}, `value="absent@exemple.test"`},
		{"/ngadmin/roles/donner", url.Values{"role": {"support@exemple.test"}, "membre": {"absent@exemple.test"}}, "Aucun compte à cette adresse"},
		{"/ngadmin/roles/donner", url.Values{"role": {"support@exemple.test"}, "membre": {"assistance"}}, "adresse complète"},
		{"/ngadmin/roles/donner", url.Values{"role": {"absent@exemple.test"}, "membre": {"assistance@exemple.test"}}, "Introuvable"},
		{"/ngadmin/roles", url.Values{"adresse": {"support"}, "modele": {"aucun"}}, "adresse complète du rôle"},
		{"/ngadmin/roles", url.Values{"adresse": {"r@exemple.test"}, "modele": {"tout"}}, "modèle de droits"},
		{"/ngadmin/roles", url.Values{"adresse": {"r@exemple.test"}, "modele": {"assistance"}, "domaine": {"absent.test"}}, "Domaine absent.test introuvable"},
	} {
		c.form.Set("csrf", tok)
		res, body := h.post(c.path, c.form)
		if res.StatusCode < 400 || !strings.Contains(body, c.want) {
			t.Errorf("%s %v : %d, %q attendu", c.path, c.form, res.StatusCode, c.want)
		}
	}
	if res, body := h.post("/ngadmin/roles/donner", url.Values{"csrf": {tok}, "role": {"support@exemple.test"}, "membre": {"assistance@exemple.test"}}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("déjà membre : %d %s", res.StatusCode, body)
	}
	if h.groupCalls() != calls {
		t.Errorf("%d appel(s)", h.groupCalls()-calls)
	}
	// An address taken: the server says it.
	if res, body := h.post("/ngadmin/roles", url.Values{"csrf": {tok}, "adresse": {"support@exemple.test"}, "modele": {"aucun"}}); res.StatusCode != http.StatusConflict ||
		!strings.Contains(body, "déjà prise") {
		t.Errorf("adresse prise : %d", res.StatusCode)
	}
}

// A delegated administrator has no « Nouveau rôle »; forced, the request is the server's to refuse.
func TestDelegatedAdminCannotCreateRole(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	if _, body := h.get("/ngadmin/administrateurs"); strings.Contains(body, "/ngadmin/roles/nouveau") {
		t.Error("pas de bouton « Nouveau rôle » pour un délégué")
	}
	tok := h.csrf("/ngadmin/administrateurs")
	res, body := h.post("/ngadmin/roles", url.Values{"csrf": {tok}, "adresse": {"r@filiale.test"}, "modele": {"aucun"}})
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body, "Le serveur a refusé") {
		t.Errorf("rôle créé par un délégué : %d", res.StatusCode)
	}
	if !strings.Contains(h.auditLines(), `"action":"role.create"`) {
		t.Error("journal : la tentative et le refus")
	}
}

// With the audit closed, neither a role given nor a role created reaches the server.
func TestAuditDownMeansNoRoleChange(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/administrateurs")
	h.server.audit.Close()
	calls := h.groupCalls()
	res, _ := h.post("/ngadmin/roles/donner", url.Values{"csrf": {tok}, "role": {"support@exemple.test"}, "membre": {"domaine@filiale.test"}})
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("donner, journal fermé : %d", res.StatusCode)
	}
	res, _ = h.post("/ngadmin/roles", url.Values{"csrf": {tok}, "adresse": {"r@exemple.test"}, "modele": {"supervision"}})
	if res.StatusCode != http.StatusServiceUnavailable || h.groupCalls() != calls {
		t.Errorf("créer, journal fermé : %d, %d appel(s)", res.StatusCode, h.groupCalls()-calls)
	}
}

// Each right of a new role has its own intention before it is granted: with the audit gone once
// the group is made, no right leaves.
func TestAuditDownAfterRoleCreatedMeansNoGrant(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/roles/nouveau")
	h.spy.afterGroup = func() { h.server.audit.Close() }
	grants := h.grants()
	res, body := h.post("/ngadmin/roles", url.Values{"csrf": {tok}, "adresse": {"supervision@exemple.test"}, "modele": {"supervision"}})
	if res.StatusCode != http.StatusServiceUnavailable || h.grants() != grants || !strings.Contains(body, "sans trace") {
		t.Errorf("journal fermé après la création : %d, %d droit(s) partis", res.StatusCode, h.grants()-grants)
	}
}
