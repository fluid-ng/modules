// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/admin/demo"
)

// delegate runs the gesture for an existing account and its domains, and checks it went through.
func (h *harness) delegate(account string, domains ...string) {
	h.t.Helper()
	tok := h.csrf("/ngadmin/administrateurs/nouveau")
	form := delegateForm(tok, "existant", account, domains...)
	_, _, sum := h.recap(form)
	form.Set("plan", sum)
	if res, body := h.post("/ngadmin/administrateurs/nouveau/creer", form); res.StatusCode != http.StatusSeeOther {
		h.t.Fatalf("parcours : %d\n%s", res.StatusCode, body)
	}
}

func removalForm(tok, account, domain string) url.Values {
	return url.Values{"csrf": {tok}, "compte": {account}, "domaine": {domain}}
}

// removalRecap posts « Retirer », and returns the recap with the plan's sum.
func (h *harness) removalRecap(form url.Values) (*http.Response, string, string) {
	h.t.Helper()
	res, body := h.post("/ngadmin/administrateurs/domaines/retirer", form)
	var sum string
	if m := planField.FindStringSubmatch(body); m != nil {
		sum = m[1]
	}
	return res, body, sum
}

func (h *harness) grantTo(g admin.Grant) {
	h.t.Helper()
	if err := h.demoDir().GrantRight(h.asAdmin(), g); err != nil {
		h.t.Fatal(err)
	}
}

// The sheet of a delegated administrator lists its domains and how it holds them. « Ajouter un domaine »
// is the gesture on one domain; « Retirer » takes the account out of the domain's role and revokes the
// model's rights it holds directly there, the others left, said; the last domain gone, it stays a
// delegated administrator, and the sheet says so. A recap always comes first, and changes nothing.
func TestDelegateDomains(t *testing.T) {
	const who = "camille.bernard@exemple.test"
	sheet := "/ngadmin/administrateurs/" + who
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.delegate(who, "exemple.test")
	_, body := h.get(sheet)
	for _, want := range []string{
		`<h2>Domaines administrés <span class="sous">· 1</span></h2>`,
		`rôle <a href="/ngadmin/roles/admin-domaine@exemple.test">admin-domaine@exemple.test</a>`,
		`<input type="hidden" name="domaine" value="exemple.test">`,
		`id="ajouter-domaine"`, `<option value="filiale.test">filiale.test</option>`,
		`<input type="hidden" name="exiger_2fa" value="1">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("fiche : %s absent", want)
		}
	}
	if strings.Contains(body, `<option value="exemple.test">`) {
		t.Error("fiche : un domaine administré ne s'ajoute pas")
	}

	// Add filiale.test, as the sheet's form does.
	tok := h.csrf(sheet)
	add := url.Values{"csrf": {tok}, "type_compte": {"existant"}, "compte": {who}, "domaines": {"filiale.test"}, "exiger_2fa": {"1"}}
	// The first pass shows the classes and the ceiling, filled after the domain: default, the class of
	// filiale.test, and its quota as the ceiling. The test unticks them, to keep to the domain.
	res, body, _ := h.recap(add)
	for _, want := range []string{`id="classes-preremplies"`, `name="classes" value="default" checked`, `name="plafond" value="2048"`,
		`name="domaines_vus" value="filiale.test"`, ">Voir le récapitulatif</button>"} {
		if res.StatusCode != http.StatusOK || !strings.Contains(body, want) {
			t.Fatalf("ajouter un domaine, première passe : %d, %s absent\n%s", res.StatusCode, want, body)
		}
	}
	add.Set("domaines_vus", "filiale.test")
	res, body, sum := h.recap(add)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Créer le rôle admin-domaine@filiale.test") || strings.Contains(body, "Nommer") ||
		!strings.Contains(body, ">Confirmer</button>") || strings.Contains(body, "motdepasse_compte") {
		t.Fatalf("ajouter un domaine : %d\n%s", res.StatusCode, body)
	}
	add.Set("plan", sum)
	if res, _ := h.post("/ngadmin/administrateurs/nouveau/creer", add); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("ajouter un domaine : %d", res.StatusCode)
	}
	if _, body := h.get(sheet); !strings.Contains(body, who+" administre filiale.test.") || !strings.Contains(body, `<span class="sous">· 2</span></h2>`) {
		t.Error("ajouter un domaine : le message, la liste")
	}

	// Take exemple.test away: the recap changes nothing.
	grants, writes, from := h.grants(), h.writes(), h.auditCount()
	res, body, sum = h.removalRecap(removalForm(tok, who, "exemple.test"))
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Lui retirer le rôle admin-domaine@exemple.test, qui administre exemple.test.") ||
		stepCount(body) != 1 || strings.Contains(body, "plus aucun domaine") || sum == "" {
		t.Fatalf("retirer, récapitulatif : %d\n%s", res.StatusCode, body)
	}
	if h.grants() != grants || h.writes() != writes || h.auditCount() != from {
		t.Fatal("le récapitulatif ne change rien")
	}
	form := removalForm(tok, who, "exemple.test")
	form.Set("plan", sum)
	if res, _ := h.post("/ngadmin/administrateurs/domaines/retirer/confirmer", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("retirer : %d", res.StatusCode)
	}
	if g := h.groupOf("admin-domaine@exemple.test"); slices.Contains(g.Members, who) {
		t.Error("retirer : le rôle reste donné")
	}
	if ids := h.auditIDs(from); len(ids["role.remove"]) != 2 {
		t.Errorf("journal : role.remove, %d ligne(s)", len(ids["role.remove"]))
	}
	if _, body := h.get(sheet); !strings.Contains(body, who+" n&#39;administre plus exemple.test.") {
		t.Error("retirer : le message")
	}

	// filiale.test, by its role and directly: the model's rights held directly are revoked, another
	// right is left and said; the last domain gone, the account stays a delegated administrator.
	direct := func(right string) admin.Grant {
		g := onDomain(right, "filiale.test")
		g.GranteeType, g.Grantee = admin.GranteeAccount, who
		return g
	}
	h.grantTo(direct("domainAdminRights"))
	h.grantTo(direct("set.account.zimbraTwoFactorAuthSecret"))
	h.grantTo(direct("listAccount"))
	res, body, sum = h.removalRecap(removalForm(tok, who, "filiale.test"))
	for _, want := range []string{
		"Révoquer son droit direct « Admin de domaine : comptes, alias, listes, ressources » (domainAdminRights) sur le domaine filiale.test.",
		"Révoquer son droit direct « set.account.zimbraTwoFactorAuthSecret » sur le domaine filiale.test.",
		"Lui retirer le rôle admin-domaine@filiale.test, qui administre filiale.test.",
		"Il garde ses autres droits directs sur filiale.test (listAccount)",
		"Il n&#39;administrera plus aucun domaine. Il reste administrateur délégué",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("dernier domaine, récapitulatif : %s absent (%d)", want, res.StatusCode)
		}
	}
	form = removalForm(tok, who, "filiale.test")
	form.Set("plan", sum)
	if res, _ := h.post("/ngadmin/administrateurs/domaines/retirer/confirmer", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("dernier domaine : %d", res.StatusCode)
	}
	held, _ := h.demoDir().GranteeGrants(h.asAdmin(), admin.GranteeAccount, who, true)
	if len(held) != 1 || held[0].Right != "listAccount" {
		t.Errorf("dernier domaine : il tient encore %+v", held)
	}
	if !h.accountOf(who).Attrs.Bool("zimbraIsDelegatedAdminAccount") {
		t.Error("dernier domaine : il reste administrateur délégué")
	}
	_, body = h.get(sheet)
	for _, want := range []string{
		"Il n&#39;administre plus aucun domaine, et reste administrateur délégué.",
		"Il n&#39;administre aucun domaine. Il reste administrateur délégué : « Retirer la qualité »",
		`<span class="sous">· 0</span></h2>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("dernier domaine, fiche : %s absent", want)
		}
	}
	res, body, _ = h.removalRecap(removalForm(tok, who, "filiale.test"))
	if res.StatusCode != http.StatusNotFound || !strings.Contains(body, "n&#39;administre pas filiale.test : rien à retirer.") {
		t.Errorf("plus rien à retirer : %d", res.StatusCode)
	}
}

// A role that covers more than the domain is never touched, nor a role held through another group:
// with nothing else to do, the sheet says why; with other steps, the recap says what stays.
func TestDelegateDomainsKept(t *testing.T) {
	const who = "camille.bernard@exemple.test"
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.delegate(who, "exemple.test")
	tok := h.csrf("/ngadmin/administrateurs/" + who)
	form := removalForm(tok, who, "exemple.test")
	if err := h.demoDir().RemoveGroupMembers(h.asAdmin(), h.groupOf("admin-domaine@exemple.test").ID, []string{who}); err != nil {
		t.Fatal(err)
	}
	h.role("large@exemple.test", []admin.Grant{onDomain("domainAdminRights", "exemple.test"), onDomain("domainAdminRights", "filiale.test")}, who)
	grants, writes, calls := h.grants(), h.writes(), h.groupCalls()
	res, body, _ := h.removalRecap(form)
	if res.StatusCode != http.StatusConflict || !strings.Contains(body, "Rien que la console puisse retirer") ||
		!strings.Contains(body, "Le rôle large@exemple.test tient aussi domainAdminRights sur le domaine filiale.test") ||
		strings.Contains(body, `name="plan"`) || h.grants() != grants || h.writes() != writes || h.groupCalls() != calls {
		t.Errorf("rôle plus large : %d\n%s", res.StatusCode, body)
	}
	g := onDomain("domainAdminRights", "exemple.test")
	g.GranteeType, g.Grantee = admin.GranteeAccount, who
	h.grantTo(g)
	res, body, sum := h.removalRecap(form)
	if res.StatusCode != http.StatusOK || stepCount(body) != 1 || !strings.Contains(body, "Il garde exemple.test par ce rôle") ||
		strings.Contains(body, "plus aucun domaine") {
		t.Fatalf("rôle plus large et droit direct : %d\n%s", res.StatusCode, body)
	}
	form.Set("plan", sum)
	if res, _ := h.post("/ngadmin/administrateurs/domaines/retirer/confirmer", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("rôle plus large et droit direct : %d", res.StatusCode)
	}
	if _, body := h.get("/ngadmin/administrateurs/" + who); !strings.Contains(body, "Fait. "+who+" administre encore exemple.test, par un rôle") {
		t.Error("le message dit ce qui reste")
	}
	if !slices.Contains(h.groupOf("large@exemple.test").Members, who) || h.groupCalls() != calls {
		t.Error("le rôle plus large n'est pas touché")
	}
	if held, _ := h.demoDir().GranteeGrants(h.asAdmin(), admin.GranteeAccount, who, false); len(held) != 0 {
		t.Errorf("le droit direct est révoqué : %+v", held)
	}

	// A role whose parent group holds another domain does more too: it is read with its parents' grants.
	h = newHarness(t)
	h.signIn("admin@exemple.test")
	h.role("chefs@exemple.test", []admin.Grant{onDomain("domainAdminRights", "exemple.test")}, who)
	h.role("tous@exemple.test", []admin.Grant{onDomain("domainAdminRights", "filiale.test")}, "chefs@exemple.test")
	tok = h.csrf("/ngadmin/administrateurs/" + who)
	grants, writes, calls = h.grants(), h.writes(), h.groupCalls()
	res, body, _ = h.removalRecap(removalForm(tok, who, "exemple.test"))
	if res.StatusCode != http.StatusConflict || !strings.Contains(body, "Le rôle chefs@exemple.test tient aussi domainAdminRights sur le domaine filiale.test") ||
		strings.Contains(body, `name="plan"`) || h.grants() != grants || h.writes() != writes || h.groupCalls() != calls {
		t.Errorf("rôle dont le groupe parent en fait plus : %d\n%s", res.StatusCode, body)
	}
}

// The plan is read again before acting; the window closed asks the password and a code; a delegated
// administrator has no form and is refused before the server is asked.
func TestDelegateDomainsConfirm(t *testing.T) {
	const who = "camille.bernard@exemple.test"
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.delegate(who, "exemple.test")
	tok := h.csrf("/ngadmin/administrateurs/" + who)
	form := removalForm(tok, who, "exemple.test")
	_, _, sum := h.removalRecap(form)
	form.Set("plan", strings.Repeat("0", 64))
	if res, body := h.post("/ngadmin/administrateurs/domaines/retirer/confirmer", form); res.StatusCode != http.StatusConflict ||
		!strings.Contains(body, "La situation a changé") || !strings.Contains(body, `value="`+sum+`"`) {
		t.Errorf("somme d'un autre plan : %d", res.StatusCode)
	}
	h.later(6 * time.Minute)
	form.Set("plan", sum)
	if res, body := h.post("/ngadmin/administrateurs/domaines/retirer/confirmer", form); res.StatusCode != http.StatusOK ||
		!strings.Contains(body, "redonnez votre mot de passe") || !strings.Contains(body, demo.Code) {
		t.Errorf("fenêtre fermée : %d", res.StatusCode)
	}
	form.Set("confirmer", "1")
	form.Set("motdepasse", "x-essai")
	form.Set("code", "000000")
	if res, _ := h.post("/ngadmin/administrateurs/domaines/retirer/confirmer", form); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("mauvais code : %d", res.StatusCode)
	}
	if !slices.Contains(h.groupOf("admin-domaine@exemple.test").Members, who) {
		t.Fatal("rien ne part avant la confirmation")
	}
	form.Set("code", demo.Code)
	if res, _ := h.post("/ngadmin/administrateurs/domaines/retirer/confirmer", form); res.StatusCode != http.StatusSeeOther {
		t.Errorf("confirmé : %d", res.StatusCode)
	}

	h = newHarness(t)
	h.signIn("domaine@filiale.test")
	if _, body := h.get("/ngadmin/administrateurs/assistance@exemple.test"); strings.Contains(body, "/administrateurs/domaines/retirer") ||
		strings.Contains(body, `id="ajouter-domaine"`) {
		t.Error("pas de formulaire pour un délégué")
	}
	tok = h.csrf("/ngadmin/administrateurs")
	writes, grants := h.writes(), h.grants()
	form = removalForm(tok, "assistance@exemple.test", "exemple.test")
	form.Set("plan", strings.Repeat("0", 64))
	for _, path := range []string{"/ngadmin/administrateurs/domaines/retirer", "/ngadmin/administrateurs/domaines/retirer/confirmer"} {
		if res, body := h.post(path, form); res.StatusCode != http.StatusForbidden || !strings.Contains(body, "réservé aux administrateurs globaux") {
			t.Errorf("%s : %d", path, res.StatusCode)
		}
	}
	if h.writes() != writes || h.grants() != grants || h.spy.groupCalls != 0 {
		t.Error("rien ne doit atteindre le serveur")
	}
}
