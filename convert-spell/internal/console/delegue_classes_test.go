// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// heldClassesOf: the classes the account holds domainAdminCosRights on, directly, as the server says.
func (h *harness) heldClassesOf(account string) []string {
	h.t.Helper()
	gs, err := h.demoDir().GranteeGrants(h.asAdmin(), admin.GranteeAccount, account, true)
	if err != nil {
		h.t.Fatal(err)
	}
	return classNamesOf(heldClasses(gs, account))
}

func (h *harness) cosID(name string) string {
	h.t.Helper()
	c, err := h.demoDir().COS(h.asAdmin(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	return c.ID
}

// setUp changes the demo directly, as a global administrator.
func (h *harness) setDomain(name string, attrs admin.Attrs) {
	h.t.Helper()
	d, err := h.demoDir().Domain(h.asAdmin(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.demoDir().ModifyDomain(h.asAdmin(), d.ID, attrs); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) setAccount(name string, attrs admin.Attrs) {
	h.t.Helper()
	if _, err := h.demoDir().ModifyAccount(h.asAdmin(), h.accountOf(name).ID, attrs); err != nil {
		h.t.Fatal(err)
	}
}

// delegateWith runs the gesture with classes and a ceiling, and checks it went through.
func (h *harness) delegateWith(account string, classes []string, ceiling string, domains ...string) {
	h.t.Helper()
	tok := h.csrf("/ngadmin/administrateurs/nouveau")
	form := delegateForm(tok, "existant", account, domains...)
	form["classes"] = classes
	form.Set("plafond", ceiling)
	res, body, sum := h.recap(form)
	if res.StatusCode != http.StatusOK || sum == "" {
		h.t.Fatalf("parcours : %d\n%s", res.StatusCode, body)
	}
	form.Set("plan", sum)
	if res, body := h.post("/ngadmin/administrateurs/nouveau/creer", form); res.StatusCode != http.StatusSeeOther {
		h.t.Fatalf("parcours : %d\n%s", res.StatusCode, body)
	}
}

// The first pass of the gesture fills the classes and the ceiling after the domains: the default
// class of each, those it holds already, the largest quota of the classes, never « sans limite » unless
// it holds it. It changes nothing.
func TestDelegateClassesPrefill(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/administrateurs/nouveau")
	first := url.Values{"csrf": {tok}, "type_compte": {"nouveau"}, "compte": {"chef@filiale.test"}, "domaines": {"filiale.test", "exemple.test"}}
	grants, writes := h.grants(), h.writes()

	res, body, sum := h.recap(first)
	for _, want := range []string{`id="classes-preremplies"`, `name="classes" value="default" checked`, `name="classes" value="direction" >`,
		"par défaut de exemple.test, filiale.test", `name="plafond" value="2048"`, `name="sans_limite" >`,
		`name="domaines_vus" value="exemple.test filiale.test"`, ">Voir le récapitulatif</button>"} {
		if !strings.Contains(body, want) {
			t.Errorf("première passe : %s absent", want)
		}
	}
	if res.StatusCode != http.StatusOK || sum != "" {
		t.Fatalf("première passe : %d, un plan\n%s", res.StatusCode, body)
	}
	if _, body := h.get("/ngadmin/administrateurs/nouveau"); !strings.Contains(body, ">Suivant</button>") || strings.Contains(body, `name="plafond"`) {
		t.Error("le formulaire vide : les classes après les domaines")
	}

	// direction, the default of filiale.test: checked too, and its quota is the larger.
	h.setDomain("filiale.test", admin.Attrs{"zimbraDomainDefaultCOSId": {h.cosID("direction")}})
	_, body, _ = h.recap(first)
	for _, want := range []string{`name="classes" value="default" checked`, `name="classes" value="direction" checked`, `name="plafond" value="10240"`} {
		if !strings.Contains(body, want) {
			t.Errorf("deux classes : %s absent", want)
		}
	}

	// direction without limit: the field stays empty, and « sans limite » is not ticked.
	c, err := h.demoDir().COS(h.asAdmin(), "direction")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.demoDir().ModifyCOS(h.asAdmin(), c.ID, admin.Attrs{"zimbraMailQuota": {"0"}}); err != nil {
		t.Fatal(err)
	}
	_, body, _ = h.recap(first)
	if !strings.Contains(body, `name="plafond" value=""`) || !strings.Contains(body, `name="sans_limite" >`) {
		t.Errorf("une classe sans limite : le champ vide, la case pas cochée\n%s", body)
	}

	// An existing delegate: the classes it holds, and its ceiling as it is, « sans limite » included.
	h.grantTo(admin.Grant{TargetType: admin.TargetCOS, Target: "direction", GranteeType: admin.GranteeAccount, Grantee: "assistance@exemple.test",
		Right: classRight})
	h.setAccount("assistance@exemple.test", admin.Attrs{ceilingAttr: {"0"}})
	h.setDomain("filiale.test", admin.Attrs{"zimbraDomainDefaultCOSId": {h.cosID("default")}})
	held := url.Values{"csrf": {tok}, "type_compte": {"existant"}, "compte": {"assistance@exemple.test"}, "domaines": {"exemple.test"}}
	_, body, _ = h.recap(held)
	for _, want := range []string{`name="classes" value="default" checked`, `name="classes" value="direction" checked`, `name="plafond" value=""`,
		`name="sans_limite" checked`} {
		if !strings.Contains(body, want) {
			t.Errorf("délégué existant : %s absent", want)
		}
	}
	if h.grants() != grants || h.writes() != writes {
		t.Error("la première passe ne change rien")
	}
}

// The gesture grants domainAdminCosRights on each class ticked, to the account, and sets the ceiling.
// The recap says it, and the card « Hors de portée » says what stays out of reach.
func TestDelegateClassesGranted(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	who := "louis.moreau@exemple.test"
	tok := h.csrf("/ngadmin/administrateurs/nouveau")
	form := delegateForm(tok, "existant", who, "filiale.test")
	form["classes"] = []string{"default", "direction"}
	form.Set("plafond", "2048")
	res, body, sum := h.recap(form)
	for _, want := range []string{
		"Lui accorder « Voir et attribuer cette classe (admin de domaine) » (domainAdminCosRights) sur la classe default : il pourra la donner",
		"Lui accorder « Voir et attribuer cette classe (admin de domaine) » (domainAdminCosRights) sur la classe direction : il pourra la donner",
		"Poser son plafond de quota, 2 Go : il peut donner à un compte un quota de moins de 2 Go.",
		`id="hors-de-portee"`, "Classes de service qu&#39;il peut donner : default, direction.", "zimbraDomainAggregateQuota",
		`name="classes" value="default"`, `name="plafond" value="2048"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("récapitulatif : %s absent", want)
		}
	}
	if res.StatusCode != http.StatusOK || sum == "" {
		t.Fatalf("récapitulatif : %d\n%s", res.StatusCode, body)
	}
	from := h.auditCount()
	form.Set("plan", sum)
	if res, body := h.post("/ngadmin/administrateurs/nouveau/creer", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("parcours : %d\n%s", res.StatusCode, body)
	}
	if got := h.heldClassesOf(who); !slices.Equal(got, []string{"default", "direction"}) {
		t.Errorf("classes tenues : %v", got)
	}
	if got := h.accountOf(who).Attrs.Get(ceilingAttr); got != strconv.Itoa(2048<<20) {
		t.Errorf("plafond : %q", got)
	}
	// Two lines for each event: the intention, then the result.
	ids := h.auditIDs(from)
	if len(ids["administrator.ceiling"]) != 2 || len(ids["right.grant"]) < 4 {
		t.Errorf("journal : %v", ids)
	}

	// The sheet says them, and offers to change them.
	sheet := "/ngadmin/administrateurs/" + who
	_, body = h.get(sheet)
	for _, want := range []string{`id="classes"`, "Classes de service qu&#39;il peut donner : default, direction.",
		"Plafond de quota : 2 Go : il peut donner à un compte un quota de moins de 2 Go.", `id="changer-classes"`,
		`name="classes" value="direction" checked`, `name="plafond" value="2048"`, `id="hors-de-portee"`} {
		if !strings.Contains(body, want) {
			t.Errorf("fiche : %s absent", want)
		}
	}
}

// On the sheet: a class unticked is revoked, the ceiling changes or goes; the same again changes
// nothing. The recap changes nothing before « Confirmer ».
func TestDelegateClassesSheet(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	who := "louis.moreau@exemple.test"
	h.delegateWith(who, []string{"default", "direction"}, "2048", "filiale.test")
	tok := h.csrf("/ngadmin/administrateurs/" + who)
	change := url.Values{"csrf": {tok}, "compte": {who}, "classes": {"default"}, "plafond": {"2048"}}
	grants, writes := h.grants(), h.writes()
	res, body := h.post("/ngadmin/administrateurs/classes", change)
	m := planField.FindStringSubmatch(body)
	if res.StatusCode != http.StatusOK || m == nil || stepCount(body) != 1 ||
		!strings.Contains(body, "Lui retirer « Voir et attribuer cette classe (admin de domaine) » (domainAdminCosRights) sur la classe direction.") ||
		!strings.Contains(body, `action="/ngadmin/administrateurs/classes/confirmer"`) {
		t.Fatalf("récapitulatif : %d\n%s", res.StatusCode, body)
	}
	if h.grants() != grants || h.writes() != writes {
		t.Fatal("le récapitulatif ne change rien")
	}
	change.Set("plan", m[1])
	if res, body := h.post("/ngadmin/administrateurs/classes/confirmer", change); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("confirmer : %d\n%s", res.StatusCode, body)
	}
	if got := h.heldClassesOf(who); !slices.Equal(got, []string{"default"}) {
		t.Errorf("après retrait de direction : %v", got)
	}

	// The same again: nothing to change.
	change.Del("plan")
	grants = h.grants()
	if res, _ := h.post("/ngadmin/administrateurs/classes", change); res.StatusCode != http.StatusSeeOther || h.grants() != grants {
		t.Errorf("rien à changer : %d", res.StatusCode)
	}

	// The ceiling goes: it changes no quota any more.
	change.Set("plafond", "")
	res, body = h.post("/ngadmin/administrateurs/classes", change)
	m = planField.FindStringSubmatch(body)
	if res.StatusCode != http.StatusOK || m == nil || !strings.Contains(body, "Retirer son plafond de quota : il ne pourra plus changer le quota d&#39;un compte.") {
		t.Fatalf("plafond retiré : %d\n%s", res.StatusCode, body)
	}
	change.Set("plan", m[1])
	if res, _ := h.post("/ngadmin/administrateurs/classes/confirmer", change); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("plafond retiré : %d", res.StatusCode)
	}
	if got := h.accountOf(who).Attrs.Get(ceilingAttr); got != "" {
		t.Errorf("plafond : %q", got)
	}
	if !strings.Contains(h.auditLines(), `"action":"administrator.ceiling"`) {
		t.Error("journal : le plafond")
	}
}

// In the gesture too, the classes ticked are what it holds after: adding a domain with a class
// unticked takes that class away, and the recap says so.
func TestDelegateGestureUntickRevokes(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	who := "louis.moreau@exemple.test"
	h.delegateWith(who, []string{"direction"}, "2048", "filiale.test")
	tok := h.csrf("/ngadmin/administrateurs/" + who)
	form := delegateForm(tok, "existant", who, "exemple.test")
	form["classes"] = []string{"default"}
	form.Set("plafond", "2048")
	res, body, sum := h.recap(form)
	if res.StatusCode != http.StatusOK || sum == "" ||
		!strings.Contains(body, "Lui retirer « Voir et attribuer cette classe (admin de domaine) » (domainAdminCosRights) sur la classe direction.") ||
		!strings.Contains(body, "sur la classe default : il pourra la donner") || strings.Contains(body, "Poser son plafond") {
		t.Fatalf("récapitulatif : %d\n%s", res.StatusCode, body)
	}
	form.Set("plan", sum)
	if res, body := h.post("/ngadmin/administrateurs/nouveau/creer", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("parcours : %d\n%s", res.StatusCode, body)
	}
	if got := h.heldClassesOf(who); !slices.Equal(got, []string{"default"}) {
		t.Errorf("classes tenues : %v", got)
	}
}

// The ceiling is MB greater than 0, or « sans limite » ticked; never both, never 0 typed. A class must
// be the server's. The console refuses before asking anything.
func TestDelegateCeilingRefusals(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	who := "louis.moreau@exemple.test"
	h.delegate(who, "filiale.test")
	tok := h.csrf("/ngadmin/administrateurs/" + who)
	grants, writes := h.grants(), h.writes()
	for _, c := range []struct {
		classes  []string
		ceiling  string
		noLimit  bool
		want     string
		parcours bool
	}{
		{nil, "0", false, "Le serveur lit 0 comme « sans limite »", false},
		{nil, "-5", false, "un nombre de mégaoctets plus grand que 0", false},
		{nil, "abc", false, "un nombre de mégaoctets plus grand que 0", false},
		{nil, "12", true, "mais pas les deux", false},
		{[]string{"inconnue"}, "", false, "Classe de service inconnue introuvable.", false},
		{nil, "0", false, "Le serveur lit 0 comme « sans limite »", true},
		{nil, "12", true, "mais pas les deux", true},
		{[]string{"inconnue"}, "", false, "Classe de service inconnue introuvable.", true},
	} {
		form := url.Values{"csrf": {tok}, "compte": {who}, "classes": c.classes, "plafond": {c.ceiling}}
		path := "/ngadmin/administrateurs/classes"
		if c.parcours {
			form = delegateForm(tok, "existant", "camille.bernard@exemple.test", "exemple.test")
			form["classes"] = c.classes
			form.Set("plafond", c.ceiling)
			path = "/ngadmin/administrateurs/nouveau"
		}
		if c.noLimit {
			form.Set("sans_limite", "on")
		}
		res, body := h.post(path, form)
		if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, c.want) || planField.MatchString(body) {
			t.Errorf("%+v : %d\n%s", c, res.StatusCode, body)
		}
	}
	if h.grants() != grants || h.writes() != writes {
		t.Error("rien n'est écrit")
	}

	// « Sans limite », ticked: said as such, set as 0.
	form := url.Values{"csrf": {tok}, "compte": {who}, "sans_limite": {"on"}}
	res, body := h.post("/ngadmin/administrateurs/classes", form)
	m := planField.FindStringSubmatch(body)
	if res.StatusCode != http.StatusOK || m == nil ||
		!strings.Contains(body, "Poser son plafond de quota, sans limite : il peut donner à un compte tout quota, sans limite comprise.") {
		t.Fatalf("sans limite : %d\n%s", res.StatusCode, body)
	}
	form.Set("plan", m[1])
	if res, _ := h.post("/ngadmin/administrateurs/classes/confirmer", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("sans limite : %d", res.StatusCode)
	}
	if got := h.accountOf(who).Attrs.Get(ceilingAttr); got != "0" {
		t.Errorf("sans limite : %q", got)
	}
}

// Taking the last domain away leaves nothing of the classes and the ceiling behind.
func TestDelegateLastDomainRevokesClasses(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	who := "louis.moreau@exemple.test"
	h.delegateWith(who, []string{"direction"}, "2048", "filiale.test")
	tok := h.csrf("/ngadmin/administrateurs/" + who)
	res, body, sum := h.removalRecap(removalForm(tok, who, "filiale.test"))
	for _, want := range []string{"Lui retirer le rôle admin-domaine@filiale.test",
		"Lui retirer « Voir et attribuer cette classe (admin de domaine) » (domainAdminCosRights) sur la classe direction.",
		"Retirer son plafond de quota", "Ses classes de service et son plafond de quota lui sont retirés aussi."} {
		if !strings.Contains(body, want) {
			t.Errorf("récapitulatif : %s absent", want)
		}
	}
	if res.StatusCode != http.StatusOK || sum == "" || stepCount(body) != 3 {
		t.Fatalf("récapitulatif : %d, %d étapes\n%s", res.StatusCode, stepCount(body), body)
	}
	form := removalForm(tok, who, "filiale.test")
	form.Set("plan", sum)
	if res, body := h.post("/ngadmin/administrateurs/domaines/retirer/confirmer", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("retrait : %d\n%s", res.StatusCode, body)
	}
	if got := h.heldClassesOf(who); len(got) != 0 {
		t.Errorf("classes restées : %v", got)
	}
	if got := h.accountOf(who).Attrs.Get(ceilingAttr); got != "" {
		t.Errorf("plafond resté : %q", got)
	}
	if !h.accountOf(who).Attrs.Bool("zimbraIsDelegatedAdminAccount") {
		t.Error("la qualité reste")
	}
}

// Taking the quality away revokes the classes, then clears the flag and the ceiling in one request.
// Another than a global administrator is refused, rather than leave them behind.
func TestRemoveAdminRevokesClasses(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	who := "louis.moreau@exemple.test"
	h.delegateWith(who, []string{"default", "direction"}, "2048", "filiale.test")
	tok := h.csrf("/ngadmin/administrateurs/" + who)
	from := h.auditCount()
	res, body := h.post("/ngadmin/administrateurs/retirer", url.Values{"csrf": {tok}, "compte": {who}, "retour": {"fiche"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("retrait : %d\n%s", res.StatusCode, body)
	}
	a := h.accountOf(who)
	if got := h.heldClassesOf(who); len(got) != 0 || a.Attrs.Get(ceilingAttr) != "" || a.Attrs.Bool("zimbraIsDelegatedAdminAccount") {
		t.Errorf("restés : classes %v, plafond %q, qualité %v", got, a.Attrs.Get(ceilingAttr), a.Attrs.Bool("zimbraIsDelegatedAdminAccount"))
	}
	lines := h.auditLines()
	i, j := strings.LastIndex(lines, `"action":"right.revoke"`), strings.LastIndex(lines, `"action":"administrator.remove"`)
	if ids := h.auditIDs(from); len(ids["right.revoke"]) != 4 || i < 0 || j < i || !strings.Contains(lines[j:], `"`+ceilingAttr+`"`) {
		t.Errorf("journal : les classes, puis la qualité et le plafond : %v", ids)
	}

	// A delegated administrator cannot read what another of its domain holds: refused, nothing written.
	d := newHarness(t)
	d.setAccount("hugo.lambert@filiale.test", admin.Attrs{"zimbraIsDelegatedAdminAccount": {"TRUE"}})
	d.signIn("domaine@filiale.test")
	writes := d.writes()
	tok = d.csrf("/ngadmin/administrateurs")
	res, body = d.post("/ngadmin/administrateurs/retirer", url.Values{"csrf": {tok}, "compte": {"hugo.lambert@filiale.test"}})
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body, "seul un administrateur global") || d.writes() != writes {
		t.Errorf("délégué : %d\n%s", res.StatusCode, body)
	}
}

// A delegated administrator never changes the class of a domain or of an account to one the server
// does not list to them: the screen shows it read-only, and the save leaves it as it is.
func TestClassLockedForDelegate(t *testing.T) {
	h := newHarness(t)
	direction := h.cosID("direction")
	h.setDomain("filiale.test", admin.Attrs{"zimbraDomainDefaultCOSId": {direction}})
	h.setAccount("hugo.lambert@filiale.test", admin.Attrs{"zimbraCOSId": {direction}})
	h.signIn("domaine@filiale.test")

	_, body := h.get("/ngadmin/domaines/filiale.test")
	if !strings.Contains(body, `id="cosdefaut-verrouillee"`) || strings.Contains(body, `name="cosdefaut"`) {
		t.Fatalf("domaine : la classe en lecture seule\n%s", body)
	}
	tok := h.csrf("/ngadmin/domaines/filiale.test")
	res, body := h.post("/ngadmin/domaines/filiale.test", url.Values{"csrf": {tok}, "champs": {"description cosdefaut"},
		"description": {"Filiale, relue"}, "cosdefaut": {""}})
	d, err := h.demoDir().Domain(h.asAdmin(), "filiale.test")
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusSeeOther || d.Attrs.Get("zimbraDomainDefaultCOSId") != direction || d.Attrs.Get("description") != "Filiale, relue" {
		t.Errorf("domaine enregistré : %d, classe %q\n%s", res.StatusCode, d.Attrs.Get("zimbraDomainDefaultCOSId"), body)
	}

	_, body = h.get("/ngadmin/comptes/hugo.lambert@filiale.test")
	if !strings.Contains(body, `id="cos-verrouillee"`) || strings.Contains(body, `name="cos"`) {
		t.Fatalf("compte : la classe en lecture seule\n%s", body)
	}
	res, body = h.post("/ngadmin/comptes/hugo.lambert@filiale.test", url.Values{"csrf": {tok}, "champs": {"nomaffiche cos"},
		"nomaffiche": {"Hugo L."}, "cos": {""}})
	a := h.accountOf("hugo.lambert@filiale.test")
	if res.StatusCode != http.StatusSeeOther || a.Attrs.Get("zimbraCOSId") != direction || a.Attrs.Get("displayName") != "Hugo L." {
		t.Errorf("compte enregistré : %d, classe %q\n%s", res.StatusCode, a.Attrs.Get("zimbraCOSId"), body)
	}

	// The right on direction given: the list again.
	h.grantTo(admin.Grant{TargetType: admin.TargetCOS, Target: "direction", GranteeType: admin.GranteeAccount, Grantee: "domaine@filiale.test",
		Right: classRight})
	if _, body := h.get("/ngadmin/domaines/filiale.test"); strings.Contains(body, `id="cosdefaut-verrouillee"`) || !strings.Contains(body, `name="cosdefaut"`) {
		t.Error("domaine : avec le droit, la liste")
	}
}

// The classes and the ceiling are a global administrator's: a delegated one gets neither the form
// nor the route.
func TestDelegateClassesGlobalOnly(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	tok := h.csrf("/ngadmin/administrateurs")
	for _, path := range []string{"/ngadmin/administrateurs/classes", "/ngadmin/administrateurs/classes/confirmer"} {
		res, body := h.post(path, url.Values{"csrf": {tok}, "compte": {"assistance@exemple.test"}, "classes": {"default"}})
		if res.StatusCode != http.StatusForbidden || !strings.Contains(body, "affaire des administrateurs globaux") {
			t.Errorf("%s : %d", path, res.StatusCode)
		}
	}
}
