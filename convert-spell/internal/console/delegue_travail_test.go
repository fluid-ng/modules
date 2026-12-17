// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/easadmin"
)

// A delegated administrator made by the gesture works as its grants allow, in the demo as on a
// server: once its second factor activated, it signs in, sees its domain and no other, creates an
// account there and not elsewhere, gives it the classes it holds and, one taken away, no longer that
// one, a quota under its ceiling and not over it; the catalogue of rights stays the global
// administrators'.
func TestDelegateMadeWorks(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/administrateurs/nouveau")
	form := delegateForm(tok, "nouveau", "chef@filiale.test", "filiale.test")
	form["classes"] = []string{"default", "direction"}
	form.Set("plafond", "1024")
	res, body, sum := h.recap(form)
	if res.StatusCode != http.StatusOK || sum == "" {
		t.Fatalf("récapitulatif : %d\n%s", res.StatusCode, body)
	}
	form.Set("plan", sum)
	form.Set("motdepasse_compte", "Mdp-essai-a")
	form.Set("motdepasse_compte2", "Mdp-essai-a")
	if res, body := h.post("/ngadmin/administrateurs/nouveau/creer", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("création : %d\n%s", res.StatusCode, body)
	}
	// Its second factor activated in the webmail, as the end message asks.
	h.setAccount("chef@filiale.test", admin.Attrs{"zimbraTwoFactorAuthEnabled": {"TRUE"}})
	h.switchTo("chef@filiale.test")

	if _, body := h.get("/ngadmin/domaines"); !strings.Contains(body, `href="/ngadmin/domaines/filiale.test"`) ||
		strings.Contains(body, `href="/ngadmin/domaines/exemple.test"`) {
		t.Errorf("ses domaines :\n%s", body)
	}
	if res, _ := h.get("/ngadmin/domaines/exemple.test"); res.StatusCode != http.StatusForbidden && res.StatusCode != http.StatusNotFound {
		t.Errorf("un autre domaine : %d", res.StatusCode)
	}
	tok = h.csrf("/ngadmin/domaines/filiale.test")
	direction, def := h.cosID("direction"), h.cosID("default")
	created := url.Values{"csrf": {tok}, "adresse": {"essai"}, "motdepasse": {"Mdp-essai-longue"}, "nomaffiche": {"Essai"}, "cos": {direction}}
	if res, _ := h.post("/ngadmin/domaines/exemple.test/comptes", created); res.StatusCode < 400 {
		t.Errorf("compte dans un autre domaine : %d", res.StatusCode)
	}
	if _, err := h.demoDir().Account(h.asAdmin(), "essai@exemple.test"); err == nil {
		t.Error("compte dans un autre domaine : créé")
	}
	if res, body := h.post("/ngadmin/domaines/filiale.test/comptes", created); res.StatusCode != http.StatusSeeOther ||
		h.accountOf("essai@filiale.test").Attrs.Get("zimbraCOSId") != direction {
		t.Fatalf("compte dans son domaine, classe direction : %d\n%s", res.StatusCode, body)
	}

	path := "/ngadmin/comptes/essai@filiale.test"
	change := func(field, value string) (*http.Response, string) {
		return h.post(path, url.Values{"csrf": {tok}, "champs": {field}, field: {value}})
	}
	classOf := func() string { return h.accountOf("essai@filiale.test").Attrs.Get("zimbraCOSId") }
	if res, body := change("cos", def); res.StatusCode != http.StatusSeeOther || classOf() != def {
		t.Errorf("classe default, tenue : %d\n%s", res.StatusCode, body)
	}
	// direction taken away: no longer given, at the creation as on the screen.
	if err := h.demoDir().RevokeRight(h.asAdmin(), admin.Grant{TargetType: admin.TargetCOS, Target: "direction",
		GranteeType: admin.GranteeAccount, Grantee: "chef@filiale.test", Right: classRight}); err != nil {
		t.Fatal(err)
	}
	if res, _ := change("cos", direction); res.StatusCode < 400 || classOf() != def {
		t.Errorf("classe direction, retirée : %d", res.StatusCode)
	}
	created.Set("adresse", "essai2")
	if res, _ := h.post("/ngadmin/domaines/filiale.test/comptes", created); res.StatusCode < 400 {
		t.Errorf("création avec direction, retirée : %d", res.StatusCode)
	}
	if _, err := h.demoDir().Account(h.asAdmin(), "essai2@filiale.test"); err == nil {
		t.Error("création avec direction, retirée : créé")
	}
	if res, body := change("quota", "500"); res.StatusCode != http.StatusSeeOther ||
		h.accountOf("essai@filiale.test").Attrs.Get("zimbraMailQuota") != strconv.Itoa(500<<20) {
		t.Errorf("quota sous son plafond : %d\n%s", res.StatusCode, body)
	}
	if res, body := change("quota", "2048"); res.StatusCode != http.StatusForbidden || !strings.Contains(body, ceilingAttr) ||
		h.accountOf("essai@filiale.test").Attrs.Get("zimbraMailQuota") != strconv.Itoa(500<<20) {
		t.Errorf("quota au-delà de son plafond : %d", res.StatusCode)
	}
	if res, _ := h.getHX("/ngadmin/droits/catalogue?" + url.Values{"cible_type": {"domain"}, "cible": {"filiale.test"}}.Encode()); res.StatusCode != http.StatusForbidden {
		t.Errorf("catalogue des droits : %d", res.StatusCode)
	}
}

// A delegated administrator reaches only the domains its list shows: any other is not found, its
// page, its forms and its screens alike, even when the directory answers for it, and nothing is
// written; its own domain stays as it was, and a global administrator still reaches the other.
// The module of devices answers for any domain here, so that its form reaches the confirmation
// and the change but for the guard. The screen of rights reads only grants, refused as
// TestDelegatedAdminAndRights shows.
func TestDelegateOtherDomainNotFound(t *testing.T) {
	h := newHarness(t)
	h.spy.described = "exemple.test"
	h.signIn("domaine@filiale.test")
	anyone := func(context.Context, string, string, string, string) (bool, error) { return true, nil }
	h.server.UseEAS(easadmin.NewDemo(time.Now(), anyone, "exemple.test"))
	tok := h.csrf("/ngadmin/domaines/filiale.test")
	writes := h.writes()
	for _, path := range []string{"", "/nouveau", "/appareils"} {
		if res, body := h.get("/ngadmin/domaines/exemple.test" + path); res.StatusCode != http.StatusNotFound || !strings.Contains(body, "Introuvable") {
			t.Errorf("GET %s : %d", path, res.StatusCode)
		}
	}
	posts := map[string]url.Values{
		"":           {"champs": {"description"}, "description": {"Essai"}},
		"/comptes":   {"adresse": {"essai"}, "motdepasse": {"Mdp-essai-longue"}, "nomaffiche": {"Essai"}},
		"/supprimer": {},
		"/appareils": {"effacement": {"refuse"}},
	}
	for path, form := range posts {
		form.Set("csrf", tok)
		if res, body := h.post("/ngadmin/domaines/exemple.test"+path, form); res.StatusCode != http.StatusNotFound || !strings.Contains(body, "Introuvable") {
			t.Errorf("POST %s : %d", path, res.StatusCode)
		}
	}
	if h.writes() != writes {
		t.Errorf("écritures : %d, attendu %d", h.writes(), writes)
	}
	if _, err := h.demoDir().Account(h.asAdmin(), "essai@exemple.test"); !errors.Is(err, admin.ErrNotFound) {
		t.Errorf("compte dans un autre domaine : %v", err)
	}
	if res, _ := h.get("/ngadmin/domaines/filiale.test"); res.StatusCode != http.StatusOK {
		t.Errorf("son domaine : %d", res.StatusCode)
	}
	h.switchTo("admin@exemple.test")
	if res, _ := h.get("/ngadmin/domaines/exemple.test"); res.StatusCode != http.StatusOK {
		t.Errorf("administrateur global : %d", res.StatusCode)
	}
}
