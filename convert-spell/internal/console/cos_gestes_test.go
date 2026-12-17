// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/admin/demo"
)

// libre makes a class of service nothing holds, by copy.
func (h *harness) libre(name string) *admin.COS {
	h.t.Helper()
	c, err := h.demoDir().CopyCOS(h.asAdmin(), "default", name)
	if err != nil {
		h.t.Fatal(err)
	}
	return c
}

func (h *harness) cosExists(name string) bool {
	_, err := h.demoDir().COS(h.asAdmin(), name)
	return err == nil
}

// Renaming keeps the class, its id and what holds it: only its name changes, and the journal says it.
func TestCOSRename(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	c := h.libre("ancienne")
	tok := h.csrf("/ngadmin/cos/ancienne")
	res, _ := h.post("/ngadmin/cos/ancienne/renommer", url.Values{"csrf": {tok}, "nom": {"Nouvelle"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ngadmin/cos/nouvelle" {
		t.Fatalf("renommer : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	got, err := h.demoDir().COS(h.asAdmin(), "nouvelle")
	if err != nil || got.ID != c.ID || h.cosExists("ancienne") {
		t.Fatalf("la classe garde son id et change de nom : %v %v", got, err)
	}
	if !strings.Contains(h.auditLines(), `"action":"cos.rename","soap":["RenameCos"]`) {
		t.Error("journal : cos.rename")
	}
}

// « default » and « defaultExternal » are found by their name: neither renamed, nor given as a name;
// a name already there, the same name, or an unusable one is refused.
func TestCOSRenameRefusals(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.libre("libre")
	tok := h.csrf("/ngadmin/cos/libre")
	for _, c := range []struct{ from, to string }{
		{"default", "autre"}, {"defaultexternal", "autre"}, {"libre", "default"}, {"libre", "defaultExternal"}, {"libre", "DEFAULT"},
		{"libre", "libre"}, {"libre", ""}, {"libre", "a b"}, {"libre", "a@b"},
	} {
		if !h.cosExists(c.from) { // defaultExternal may be absent from the demo: the refusal is the same
			continue
		}
		res, _ := h.post("/ngadmin/cos/"+c.from+"/renommer", url.Values{"csrf": {tok}, "nom": {c.to}})
		if res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s en %q : %d", c.from, c.to, res.StatusCode)
		}
	}
	if !h.cosExists("default") || !h.cosExists("libre") {
		t.Error("une classe a été renommée")
	}
}

// Without the right, a delegated administrator renames nothing.
func TestCOSRenameNeedsTheRight(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	tok := h.csrf("/ngadmin/cos")
	if res, _ := h.post("/ngadmin/cos/default/renommer", url.Values{"csrf": {tok}, "nom": {"autre"}}); res.StatusCode != http.StatusForbidden || !h.cosExists("default") {
		t.Errorf("sans le droit : %d", res.StatusCode)
	}
}

// Deleting a free class: the summary, then the password and a code, then the class is gone; the count
// is made again in the request that deletes, and the journal holds the intention.
func TestCOSDelete(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.libre("libre")
	form := url.Values{"csrf": {h.csrf("/ngadmin/cos/libre")}}
	res, body := h.post("/ngadmin/cos/libre/supprimer", form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") ||
		!strings.Contains(body, "Supprimer la classe de service libre, sans retour. Rien ne la porte.") || !h.cosExists("libre") {
		t.Fatalf("récapitulatif : %d", res.StatusCode)
	}
	if res, _ = h.post("/ngadmin/cos/libre/supprimer", confirmWith(form, "x-essai", "000000")); res.StatusCode == http.StatusSeeOther || !h.cosExists("libre") {
		t.Errorf("mauvais code : %d", res.StatusCode)
	}
	h.spy.mu.Lock()
	before := h.spy.holderCalls
	h.spy.mu.Unlock()
	res, _ = h.post("/ngadmin/cos/libre/supprimer", confirmWith(form, "x-essai", demo.Code))
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ngadmin/cos" || h.cosExists("libre") {
		t.Fatalf("suppression : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	h.spy.mu.Lock()
	n := h.spy.holderCalls - before
	h.spy.mu.Unlock()
	if n != 2 {
		t.Errorf("le décompte doit être fait avant et après la confirmation, dans la requête : %d", n)
	}
	if !strings.Contains(h.auditLines(), `"action":"cos.delete","soap":["DeleteCos"]`) {
		t.Error("journal : cos.delete")
	}
}

// A class an account holds, or a domain has as its default, is not deleted: the refusal says how many
// and which, and nothing is deleted.
func TestCOSDeleteRefusesAClassThatIsHeld(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	byAccount, byDomain := h.libre("portee"), h.libre("domaine-defaut")
	if _, err := h.demoDir().ModifyAccount(h.asAdmin(), h.accountOf("louis.moreau@exemple.test").ID, admin.Attrs{"zimbraCOSId": {byAccount.ID}}); err != nil {
		t.Fatal(err)
	}
	d, err := h.demoDir().Domain(h.asAdmin(), "exemple.test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.demoDir().ModifyDomain(h.asAdmin(), d.ID, admin.Attrs{"zimbraDomainDefaultExternalUserCOSId": {byDomain.ID}}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, said string }{
		{"portee", "1 compte ou ressource"}, {"domaine-defaut", "les domaines exemple.test"},
	} {
		form := url.Values{"csrf": {h.csrf("/ngadmin/cos/" + c.name)}}
		for _, certain := range []url.Values{form, confirmWith(form, "x-essai", demo.Code)} {
			res, body := h.post("/ngadmin/cos/"+c.name+"/supprimer", certain)
			if res.StatusCode != http.StatusConflict || !strings.Contains(body, c.said) || !strings.Contains(body, "Déplacez-les d’abord") || !h.cosExists(c.name) {
				t.Errorf("%s : %d", c.name, res.StatusCode)
			}
		}
	}
}

// « default » and « defaultExternal » are never deleted.
func TestCOSDeleteRefusesTheDefaultClasses(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	for _, name := range []string{"default", "defaultexternal"} {
		if !h.cosExists(name) {
			continue
		}
		form := url.Values{"csrf": {h.csrf("/ngadmin/cos/" + name)}}
		res, _ := h.post("/ngadmin/cos/"+name+"/supprimer", confirmWith(form, "x-essai", demo.Code))
		if res.StatusCode != http.StatusBadRequest || !h.cosExists(name) {
			t.Errorf("%s : %d", name, res.StatusCode)
		}
	}
}

// Deleting is the global administrator's alone: a delegated administrator's count covers only what it
// sees, and a class held out of its view would read as free. Neither the button nor the route, even on a
// free class, with the count empty and the right held (as a grant on the class can give).
func TestCOSDeleteIsForTheGlobalAdministratorOnly(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	h.libre("libre")
	// The class is in its view: a grant on it, as a delegated administrator's own.
	if err := h.demoDir().GrantRight(h.asAdmin(), admin.Grant{TargetType: admin.TargetCOS, Target: "libre",
		GranteeType: admin.GranteeAccount, Grantee: "domaine@filiale.test", Right: "domainAdminCosRights"}); err != nil {
		t.Fatal(err)
	}
	h.spy.mu.Lock()
	h.spy.holdersEmpty = true
	h.spy.rights = &admin.AllRights
	h.spy.mu.Unlock()
	if res, body := h.get("/ngadmin/cos/libre"); res.StatusCode != http.StatusOK || !strings.Contains(body, "libre") || strings.Contains(body, "/supprimer") {
		t.Errorf("la page de la classe doit s'ouvrir sans le bouton de suppression : %d", res.StatusCode)
	}
	form := url.Values{"csrf": {h.csrf("/ngadmin/cos")}}
	res, _ := h.post("/ngadmin/cos/libre/supprimer", confirmWith(form, "x-essai", demo.Code))
	if res.StatusCode != http.StatusForbidden || !h.cosExists("libre") {
		t.Errorf("suppression par un délégué : %d", res.StatusCode)
	}
	// Refused by the console before any intention is journaled: not by the directory, which refuses it too.
	if strings.Contains(h.auditLines(), `"action":"cos.delete"`) {
		t.Error("la console a engagé la suppression pour un délégué")
	}
	// The global administrator, on the same free class, is offered the button.
	g := newHarness(t)
	g.signIn("admin@exemple.test")
	g.libre("libre")
	if _, body := g.get("/ngadmin/cos/libre"); !strings.Contains(body, "/supprimer") {
		t.Error("le bouton de suppression manque à l'administrateur global")
	}
}

// A class renamed stays in the list of a delegated administrator who holds a right on it, under its new
// name: the grant is on the entry.
func TestCOSRenamedClassStaysInTheListOfItsGrantee(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	c := h.libre("direction-bis")
	if err := h.demoDir().GrantRight(h.asAdmin(), admin.Grant{TargetType: admin.TargetCOS, Target: "direction-bis",
		GranteeType: admin.GranteeAccount, Grantee: "domaine@filiale.test", Right: "domainAdminCosRights"}); err != nil {
		t.Fatal(err)
	}
	if _, body := h.get("/ngadmin/cos"); !strings.Contains(body, "direction-bis") {
		t.Fatal("la classe doit être dans la liste avant le renommage")
	}
	if _, err := h.demoDir().RenameCOS(h.asAdmin(), c.ID, "pilotage"); err != nil {
		t.Fatal(err)
	}
	_, body := h.get("/ngadmin/cos")
	if !strings.Contains(body, "pilotage") || strings.Contains(body, "direction-bis") {
		t.Errorf("la liste du délégué après le renommage : %q", body)
	}
}

// The count stops at a limit, and says there are more.
func TestCOSHoldersStopsAtItsLimit(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	def, _ := h.demoDir().COS(h.asAdmin(), "default")
	got, err := h.demoDir().COSHolders(h.asAdmin(), def.ID, 1)
	if err != nil || !got.More || got.Accounts != 1 || !got.Held() {
		t.Errorf("%+v %v", got, err)
	}
}

// A class given to an account between the first count and the deletion is found by the count made again
// in the request that deletes: nothing is deleted.
func TestCOSDeleteCountsAgainBeforeDeleting(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.libre("libre")
	form := url.Values{"csrf": {h.csrf("/ngadmin/cos/libre")}}
	h.post("/ngadmin/cos/libre/supprimer", form)
	h.spy.mu.Lock()
	h.spy.holdersFlipAt = h.spy.holderCalls + 2 // the confirmed request counts twice: before and after the reauthentication
	h.spy.mu.Unlock()
	res, body := h.post("/ngadmin/cos/libre/supprimer", confirmWith(form, "x-essai", demo.Code))
	if res.StatusCode != http.StatusConflict || !strings.Contains(body, "depuis la confirmation") || !h.cosExists("libre") {
		t.Errorf("%d", res.StatusCode)
	}
}
