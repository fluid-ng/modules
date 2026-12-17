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
)

func TestOutsideGrants(t *testing.T) {
	g := func(typ, target, right string, deny bool) admin.Grant {
		return admin.Grant{TargetType: typ, Target: target, GranteeType: admin.GranteeAccount, Grantee: "d@filiale.test", Right: right, Deny: deny}
	}
	held := []admin.Grant{
		g(admin.TargetDomain, "Filiale.test", "domainAdminRights", false),
		g(admin.TargetGlobal, "", "domainAdminZimletRights", false),
		g(admin.TargetCOS, "default", "domainAdminCosRights", false),
		g(admin.TargetDomain, "exemple.test", "setAccountPassword", false),
		g(admin.TargetGlobal, "", "getServerStats", false),
		g(admin.TargetCOS, "default", "modifyCos", false),
		g(admin.TargetAccount, "a@filiale.test", "adminLoginAs", false),
		g(admin.TargetAccount, "b@exemple.test", "adminLoginAs", false),
		g(admin.TargetServer, "mail.exemple.test", "manageMailQueue", false),
		g(admin.TargetDomain, "autre.test", "domainAdminRights", true),
		g("zimlet", "com_zimbra_x", "listZimlet", false),
	}
	got := outsideGrants(french, "filiale.test", held)
	want := []string{"setAccountPassword (domaine exemple.test)", "getServerStats (global)", "modifyCos (classe default)",
		"adminLoginAs (account b@exemple.test)", "manageMailQueue (server mail.exemple.test)"}
	if !slices.Equal(got, want) {
		t.Errorf("hors du domaine :\n%v\nattendu :\n%v", got, want)
	}
}

func TestOtherAdmins(t *testing.T) {
	g := func(typ, who string, deny bool) admin.Grant {
		return admin.Grant{TargetType: admin.TargetDomain, Target: "filiale.test", GranteeType: typ, Grantee: who, Right: "listAccount", Deny: deny}
	}
	got := otherAdmins(french, "D@filiale.test", []admin.Grant{g(admin.GranteeAccount, "d@filiale.test", false), g(admin.GranteeAccount, "e@filiale.test", false),
		g(admin.GranteeGroup, "role@filiale.test", false), g(admin.GranteeAccount, "f@filiale.test", true), g(admin.GranteeAccount, "e@filiale.test", false)})
	if want := []string{"e@filiale.test", "le groupe role@filiale.test"}; !slices.Equal(got, want) {
		t.Errorf("autres : %v", got)
	}
}

// The sheet warns only when both hold: rights beyond the domain, and others on the domain. Naming
// the account says it in the confirmation.
func TestExposureWarning(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	sheet := "/ngadmin/administrateurs/domaine@filiale.test"
	grant := func(target, grantee, right string) {
		t.Helper()
		if err := h.spy.Directory.GrantRight(h.adminCtx(), admin.Grant{TargetType: admin.TargetDomain, Target: target,
			GranteeType: admin.GranteeAccount, Grantee: grantee, Right: right}); err != nil {
			t.Fatal(err)
		}
	}
	if _, body := h.get(sheet); strings.Contains(body, `id="exposition"`) {
		t.Error("seuls les droits de son domaine : pas d'avertissement")
	}
	grant("exemple.test", "domaine@filiale.test", "setAccountPassword")
	if _, body := h.get(sheet); strings.Contains(body, `id="exposition"`) {
		t.Error("seul à administrer son domaine : pas d'avertissement")
	}
	grant("filiale.test", "assistance@exemple.test", "listAccount")
	_, body := h.get(sheet)
	for _, want := range []string{`id="exposition"`, "hors de son domaine filiale.test (setAccountPassword (domaine exemple.test))",
		"alors que d&#39;autres administrent ce domaine (assistance@exemple.test)"} {
		if !strings.Contains(body, want) {
			t.Errorf("fiche : %q absent", want)
		}
	}
	// Nommé de nouveau : l'avertissement dans la confirmation.
	acc, err := h.spy.Directory.Account(h.adminCtx(), "domaine@filiale.test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.spy.Directory.ModifyAccount(h.adminCtx(), acc.ID, admin.Attrs{"zimbraIsDelegatedAdminAccount": {"FALSE"}}); err != nil {
		t.Fatal(err)
	}
	h.later(confirmWindow + time.Minute)
	res, body := h.post("/ngadmin/administrateurs/nommer", url.Values{"csrf": {h.csrf("/ngadmin/administrateurs")}, "compte": {"domaine@filiale.test"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Attention : Ce compte tient des droits hors de son domaine filiale.test") {
		t.Errorf("nommer : %d, avertissement attendu dans la confirmation", res.StatusCode)
	}
}
