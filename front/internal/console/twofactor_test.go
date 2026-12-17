// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/admin/demo"
)

// switchTo signs in as another account, in a browser of its own.
func (h *harness) switchTo(account string) {
	h.t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		h.t.Fatal(err)
	}
	h.client.Jar = jar
	h.signIn(account)
}

func (h *harness) tfaPost(name string, form url.Values) (*http.Response, string) {
	h.t.Helper()
	if form.Get("csrf") == "" {
		form.Set("csrf", h.csrf("/ngadmin/comptes/"+name))
	}
	return h.post("/ngadmin/comptes/"+name+"/second-facteur", form)
}

func TestTwoFactorGaps(t *testing.T) {
	dom := func(grantee, typ, right string, deny bool) admin.Grant {
		return admin.Grant{TargetType: admin.TargetDomain, Target: "d.test", GranteeType: typ, Grantee: grantee, Right: right, Deny: deny}
	}
	grants := []admin.Grant{
		dom("ancien@d.test", admin.GranteeAccount, "domainAdminRights", false),
		dom("complet@d.test", admin.GranteeAccount, "domainAdminRights", false),
		dom("refuse@d.test", admin.GranteeAccount, "domainAdminRights", false),
		dom("refuse@d.test", admin.GranteeAccount, "set.account.zimbraAppSpecificPassword", true),
		dom("assistance@d.test", admin.GranteeAccount, "setAccountPassword", false),
		dom("Role@d.test", admin.GranteeGroup, "domainAdminRights", false),
		dom("role@d.test", admin.GranteeGroup, "set.account.zimbraTwoFactorAuthEnabled", false),
	}
	for _, r := range twoFactorRights {
		grants = append(grants, dom("complet@d.test", admin.GranteeAccount, r, false))
	}
	gaps := twoFactorGaps(french, grants)
	var got []string
	for _, g := range gaps {
		got = append(got, g.Grantee+"/"+g.GranteeType+"/"+strings.Join(g.Missing, ","))
	}
	want := []string{
		"ancien@d.test/usr/" + strings.Join(twoFactorRights, ","),
		"refuse@d.test/usr/set.account.zimbraTwoFactorAuthEnabled,set.account.zimbraTwoFactorAuthSecret,set.account.zimbraTwoFactorAuthScratchCodes,set.account.zimbraTwoFactorAuthTrustedDevices",
		"Role@d.test/grp/" + strings.Join(twoFactorRights[1:], ","),
	}
	if !slices.Equal(got, want) {
		t.Errorf("manques :\n%v\nattendu :\n%v", got, want)
	}
}

// A global administrator: the card, the summary, the password and a code, then the reset. The
// journal says the state and which data existed, never a value.
func TestClearTwoFactorGlobal(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	name := "camille.bernard@exemple.test"
	_, body := h.get("/ngadmin/comptes/" + name)
	if !strings.Contains(body, `id="second-facteur"`) || !strings.Contains(body, "Le compte a un secret, des codes de secours, des mots de passe d&#39;application.") {
		t.Fatal("la carte du second facteur doit dire ce qui existe")
	}
	res, body := h.tfaPost(name, url.Values{})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `id="second-facteur-recap"`) || !h.fwdAttrs(name).Bool(tfaEnabled) {
		t.Fatalf("récapitulatif attendu : %d", res.StatusCode)
	}
	for _, want := range []string{"devront en recevoir un nouveau", "Le second facteur est exigé pour ce compte", "/sessions\">Sessions et verrou</a> les ferme",
		`name="certain" value="1"`, "Votre mot de passe vous sera ensuite demandé, et un code si votre compte a un second facteur."} {
		if !strings.Contains(body, want) {
			t.Errorf("récapitulatif : %q absent", want)
		}
	}
	form := url.Values{"certain": {"1"}}
	res, body = h.tfaPost(name, form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || !h.fwdAttrs(name).Bool(tfaEnabled) {
		t.Fatalf("réauthentification attendue, même dans les 5 minutes : %d", res.StatusCode)
	}
	res, _ = h.tfaPost(name, confirmWith(form, "x-essai", demo.Code))
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("après la confirmation : %d", res.StatusCode)
	}
	a := h.fwdAttrs(name)
	if a.Bool(tfaEnabled) || a.Get("zimbraTwoFactorAuthSecret") != "" || a.Get("zimbraTwoFactorAuthScratchCodes") != "" || a.Get("zimbraAppSpecificPassword") != "" {
		t.Errorf("après la remise à zéro : %v", a)
	}
	log := h.auditLines()
	for _, want := range []string{`"action":"account.second_factor.reset"`, `"ClearTwoFactorAuthData"`,
		`"donnees":["zimbraTwoFactorAuthSecret","zimbraTwoFactorAuthScratchCodes","zimbraAppSpecificPassword"]`, `"donnees":[]`} {
		if !strings.Contains(log, want) {
			t.Errorf("journal : %q absent", want)
		}
	}
	if strings.Contains(log, "VALUE-BLOCKED") {
		t.Error("le journal ne garde aucune valeur")
	}
	if _, body = h.get("/ngadmin/comptes/" + name); strings.Contains(body, `id="second-facteur"`) || !strings.Contains(body, "remis à zéro") {
		t.Error("plus rien à remettre à zéro : la carte part, le message reste")
	}
	// La fenêtre des gestes destructeurs est ouverte : le récapitulatif vient encore, puis l'action.
	other := "chloe.michel@exemple.test"
	if res, body = h.tfaPost(other, url.Values{}); res.StatusCode != http.StatusOK || !strings.Contains(body, "vaut encore 15 min") {
		t.Errorf("récapitulatif dans la fenêtre : %d", res.StatusCode)
	}
	if res, _ = h.tfaPost(other, url.Values{"certain": {"1"}}); res.StatusCode != http.StatusSeeOther || h.fwdAttrs(other).Bool(tfaEnabled) {
		t.Errorf("dans la fenêtre : %d", res.StatusCode)
	}
}

// Leftover data, the second factor off: the card still offers the reset.
func TestClearTwoFactorLeftovers(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	_, body := h.get("/ngadmin/comptes/nathan.fournier@filiale.test")
	if !strings.Contains(body, "Désactivé, mais il en reste des données. Le compte a des appareils de confiance.") {
		t.Error("données restantes : la carte doit le dire")
	}
	_, body = h.get("/ngadmin/comptes/louis.moreau@exemple.test")
	if strings.Contains(body, `id="second-facteur"`) {
		t.Error("rien à remettre à zéro : pas de carte")
	}
	if res, _ := h.tfaPost("louis.moreau@exemple.test", url.Values{"certain": {"1"}}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("rien à remettre à zéro : %d", res.StatusCode)
	}
}

// Its own account: the console says where it is done, and sends nothing.
func TestClearTwoFactorOwnAccount(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	_, body := h.get("/ngadmin/comptes/admin@exemple.test")
	if !strings.Contains(body, "Votre propre second facteur se gère dans le webmail.") || strings.Contains(body, "/second-facteur\"") {
		t.Error("son propre compte : le refus, sans formulaire")
	}
	h.later(destroyWindow + time.Minute)
	res, _ := h.tfaPost("admin@exemple.test", url.Values{"certain": {"1"}})
	if res.StatusCode != http.StatusForbidden || !h.fwdAttrs("admin@exemple.test").Bool(tfaEnabled) {
		t.Errorf("son propre compte : %d", res.StatusCode)
	}
}

// A role made before the model granted the five rights: the delegate has no card, a global
// administrator adds them from the domain's rights, then the delegate resets, except on an
// administrator's account.
func TestClearTwoFactorDelegate(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	name := "hugo.lambert@filiale.test"
	if _, body := h.get("/ngadmin/comptes/" + name); strings.Contains(body, `id="second-facteur"`) {
		t.Error("sans les cinq droits : pas de carte")
	}
	if res, body := h.tfaPost(name, url.Values{"certain": {"1"}}); res.StatusCode != http.StatusForbidden || !strings.Contains(body, "Un administrateur global les ajoute") {
		t.Errorf("sans les cinq droits : %d", res.StatusCode)
	}

	h.switchTo("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	page := "/ngadmin/domaines/filiale.test/droits"
	_, body := h.get(page)
	if !strings.Contains(body, `action="/ngadmin/domaines/filiale.test/droits/second-facteur"`) || !strings.Contains(body, `name="beneficiaire" value="domaine@filiale.test"`) {
		t.Fatal("le délégué sans les cinq droits doit être proposé")
	}
	tok := h.csrf(page)
	form := url.Values{"csrf": {tok}, "beneficiaire": {"domaine@filiale.test"}, "type_beneficiaire": {admin.GranteeAccount}}
	res, body := h.post(page+"/second-facteur", form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || h.grants() != 0 {
		t.Fatalf("seconde confirmation attendue : %d, %d", res.StatusCode, h.grants())
	}
	if res, _ = h.post(page+"/second-facteur", confirmWith(form, "x-essai", demo.Code)); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("après la confirmation : %d", res.StatusCode)
	}
	if n := strings.Count(h.auditLines(), `"action":"right.grant"`); n != 2*len(twoFactorRights) {
		t.Errorf("un right.grant par droit, intention et résultat : %d lignes", n)
	}
	if _, body = h.get(page); strings.Contains(body, `/droits/second-facteur"`) {
		t.Error("les cinq droits tenus : plus rien à ajouter")
	}
	// Un compte d'administrateur délégué dans le domaine du délégué.
	acc, err := h.spy.Directory.Account(h.adminCtx(), "paul.simon@filiale.test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.spy.Directory.ModifyAccount(h.adminCtx(), acc.ID, admin.Attrs{"zimbraIsDelegatedAdminAccount": {"TRUE"}}); err != nil {
		t.Fatal(err)
	}

	h.switchTo("domaine@filiale.test")
	if _, body = h.get("/ngadmin/comptes/" + name); !strings.Contains(body, `id="second-facteur"`) {
		t.Fatal("avec les cinq droits : la carte")
	}
	if res, _ = h.tfaPost(name, url.Values{"certain": {"1"}}); res.StatusCode != http.StatusOK {
		t.Fatalf("réauthentification attendue : %d", res.StatusCode)
	}
	if res, _ = h.tfaPost(name, confirmWith(url.Values{"certain": {"1"}}, "x-essai", demo.Code)); res.StatusCode != http.StatusSeeOther || h.fwdAttrs(name).Bool(tfaEnabled) {
		t.Fatalf("délégué : %d", res.StatusCode)
	}
	if _, body = h.get("/ngadmin/comptes/paul.simon@filiale.test"); !strings.Contains(body, "seul un administrateur global remet son second facteur à zéro") {
		t.Error("compte d'administrateur, pour un délégué : le refus")
	}
	if res, _ = h.tfaPost("paul.simon@filiale.test", url.Values{"certain": {"1"}}); res.StatusCode != http.StatusForbidden || !h.fwdAttrs("paul.simon@filiale.test").Bool(tfaEnabled) {
		t.Errorf("compte d'administrateur, pour un délégué : %d", res.StatusCode)
	}
	// Ce que l'écran des droits n'offre qu'à un global.
	if res, _ = h.post(page+"/second-facteur", url.Values{"csrf": {h.csrf("/ngadmin/comptes/" + name)}, "beneficiaire": {"domaine@filiale.test"},
		"type_beneficiaire": {admin.GranteeAccount}}); res.StatusCode != http.StatusForbidden {
		t.Errorf("un délégué n'ajoute pas ces droits : %d", res.StatusCode)
	}
}

// The model « Admin de domaine » grants the five rights.
func TestRoleModelGrantsTwoFactorRights(t *testing.T) {
	m, ok := roleModelNamed("admin-domaine")
	if !ok {
		t.Fatal("modèle absent")
	}
	for _, r := range twoFactorRights {
		if !slices.Contains(m.Grants, modelGrant{admin.TargetDomain, r}) {
			t.Errorf("%s absent du modèle", r)
		}
	}
}
