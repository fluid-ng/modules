// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/admin/demo"
)

// asAdmin: a context of the global administrator, for what a test sets up in the demo directly.
func (h *harness) asAdmin() context.Context {
	return admin.WithToken(context.Background(), h.demoToken())
}

// role sets up a role in the demo: an admin group, its grants, its members.
func (h *harness) role(name string, grants []admin.Grant, members ...string) {
	h.t.Helper()
	ctx := h.asAdmin()
	g, err := h.demoDir().CreateGroup(ctx, name, admin.Attrs{"zimbraIsAdminGroup": {"TRUE"}})
	if err != nil {
		h.t.Fatal(err)
	}
	for _, gr := range grants {
		gr.GranteeType, gr.Grantee = admin.GranteeGroup, name
		if err := h.demoDir().GrantRight(ctx, gr); err != nil {
			h.t.Fatal(err)
		}
	}
	if len(members) > 0 {
		if err := h.demoDir().AddGroupMembers(ctx, g.ID, members); err != nil {
			h.t.Fatal(err)
		}
	}
}

func onDomain(right, domain string) admin.Grant {
	return admin.Grant{TargetType: admin.TargetDomain, Target: domain, Right: right}
}

// delegateForm: the form of the gesture, its second pass: the classes and the ceiling seen for these
// domains (none of either, unless the test adds them).
func delegateForm(tok, kind, account string, domains ...string) url.Values {
	seen := slices.Sorted(slices.Values(domains))
	return url.Values{"csrf": {tok}, "type_compte": {kind}, "compte": {account}, "exiger_2fa": {"on"}, "domaines": domains,
		"domaines_vus": {strings.Join(seen, " ")}}
}

// stepCount: the steps a recap lists, the card « Hors de portée » aside.
func stepCount(body string) int {
	_, steps, _ := strings.Cut(body, `<ol class="etapes">`)
	steps, _, _ = strings.Cut(steps, "</ol>")
	return strings.Count(steps, "<li>")
}

var planField = regexp.MustCompile(`name="plan" value="([0-9a-f]{64})"`)

// recap posts the form, and returns the recap with the plan's sum.
func (h *harness) recap(form url.Values) (*http.Response, string, string) {
	h.t.Helper()
	res, body := h.post("/ngadmin/administrateurs/nouveau", form)
	var sum string
	if m := planField.FindStringSubmatch(body); m != nil {
		sum = m[1]
	}
	return res, body, sum
}

func (h *harness) accountOf(name string) *admin.Account {
	h.t.Helper()
	a, err := h.demoDir().Account(h.asAdmin(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	return a
}

func (h *harness) groupOf(name string) *admin.Group {
	h.t.Helper()
	g, err := h.demoDir().Group(h.asAdmin(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	return g
}

// auditIDs: the request id of each action of the log, from the line given on.
func (h *harness) auditIDs(from int) map[string][]string {
	h.t.Helper()
	out := map[string][]string{}
	for i, line := range strings.Split(strings.TrimSpace(h.auditLines()), "\n") {
		if i < from {
			continue
		}
		var e struct{ ID, Action string }
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			h.t.Fatal(err)
		}
		out[e.Action] = append(out[e.Action], e.ID)
	}
	return out
}

func (h *harness) auditCount() int { return strings.Count(h.auditLines(), "\n") }

// A new account, a domain without a role: the recap says the eleven steps and changes nothing; the
// gesture creates the account, names it, creates admin-domaine@filiale.test with the model's rights and
// gives it. The account's password is typed on the recap, never carried, and the log says « défini ».
func TestDelegateNewAccount(t *testing.T) {
	h := newHarness(t)
	h.server.RequireSecondFactor(true) // the form asks the requirement by default only then
	h.signIn("admin@exemple.test")
	if _, body := h.get("/ngadmin/administrateurs"); !strings.Contains(body, `href="/ngadmin/administrateurs/nouveau"`) {
		t.Error("le bouton « Nouvel administrateur délégué »")
	}
	tok := h.csrf("/ngadmin/administrateurs/nouveau")
	if _, body := h.get("/ngadmin/administrateurs/nouveau"); !strings.Contains(body, `name="domaines" value="filiale.test" >`) ||
		!strings.Contains(body, `name="exiger_2fa" checked`) || !strings.Contains(body, `value="existant" checked`) {
		t.Errorf("le formulaire :\n%s", body)
	}
	form := delegateForm(tok, "nouveau", "Chef@Filiale.test", "filiale.test")
	form.Set("nom", "Chef de la filiale")
	form.Set("doitchanger", "on")
	grants, writes := h.grants(), h.writes()
	res, body, sum := h.recap(form)
	for _, want := range []string{
		"Créer le compte chef@filiale.test, nom affiché « Chef de la filiale », classe de service : celle du domaine, mot de passe à changer à sa première connexion.",
		"Nommer chef@filiale.test administrateur délégué, et exiger son second facteur.",
		"Créer le rôle admin-domaine@filiale.test (« Admin de domaine filiale.test »)",
		"Lui donner le rôle admin-domaine@filiale.test.",
		`<input type="password" name="motdepasse_compte" autocomplete="new-password" required>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("récapitulatif : %s absent", want)
		}
	}
	if res.StatusCode != http.StatusOK || sum == "" || stepCount(body) != 11 || strings.Contains(body, `name="code"`) {
		t.Fatalf("récapitulatif : %d, %d étapes\n%s", res.StatusCode, stepCount(body), body)
	}
	if h.grants() != grants || h.writes() != writes || h.spy.groupCalls != 0 {
		t.Fatal("le récapitulatif ne change rien")
	}
	form.Set("plan", sum)
	if res, body := h.post("/ngadmin/administrateurs/nouveau/creer", form); res.StatusCode != http.StatusBadRequest ||
		!strings.Contains(body, "Indiquez deux fois le mot de passe initial") || h.grants() != grants || h.writes() != writes ||
		h.spy.groupCalls != 0 {
		t.Errorf("sans mot de passe : %d", res.StatusCode)
	}
	if _, err := h.demoDir().Account(h.asAdmin(), "chef@filiale.test"); !errors.Is(err, admin.ErrNotFound) {
		t.Errorf("sans mot de passe, le compte est créé : %v", err)
	}
	form.Set("motdepasse_compte", "Mdp-essai-a")
	form.Set("motdepasse_compte2", "Mdp-essai-b")
	if res, body := h.post("/ngadmin/administrateurs/nouveau/creer", form); res.StatusCode != http.StatusBadRequest ||
		!strings.Contains(body, "diffèrent") || strings.Contains(body, "Mdp-essai") {
		t.Errorf("deux saisies différentes : %d", res.StatusCode)
	}
	form.Set("motdepasse_compte2", "Mdp-essai-a")
	from := h.auditCount()
	res, _ = h.post("/ngadmin/administrateurs/nouveau/creer", form)
	if loc := res.Header.Get("Location"); res.StatusCode != http.StatusSeeOther || loc != "/ngadmin/administrateurs/chef@filiale.test" {
		t.Fatalf("création : %d %s", res.StatusCode, loc)
	}
	if _, body := h.get("/ngadmin/administrateurs/chef@filiale.test"); !strings.Contains(body, "chef@filiale.test est administrateur délégué de filiale.test.") ||
		!strings.Contains(body, "il active d&#39;abord son second facteur dans le webmail") {
		t.Error("le message de fin")
	}
	a := h.accountOf("chef@filiale.test")
	for n, v := range map[string]string{"zimbraIsDelegatedAdminAccount": "TRUE", "zimbraFeatureTwoFactorAuthRequired": "TRUE",
		"displayName": "Chef de la filiale", "zimbraPasswordMustChange": "TRUE"} {
		if a.Attrs.Get(n) != v {
			t.Errorf("compte : %s = %q", n, a.Attrs.Get(n))
		}
	}
	g := h.groupOf("admin-domaine@filiale.test")
	if !g.AdminGroup() || !slices.Equal(g.Members, []string{"chef@filiale.test"}) {
		t.Errorf("rôle : %+v", g)
	}
	held, _ := h.demoDir().GranteeGrants(h.asAdmin(), admin.GranteeGroup, g.Name, false)
	if len(held) != 7 {
		t.Errorf("droits du rôle : %d", len(held))
	}
	ids := h.auditIDs(from)
	var all []string
	for action, n := range map[string]int{"account.create": 2, "administrator.name": 2, "role.create": 2, "right.grant": 14, "role.give": 2} {
		if len(ids[action]) != n {
			t.Errorf("journal : %s, %d ligne(s)", action, len(ids[action]))
		}
		all = append(all, ids[action]...)
	}
	if len(slices.Compact(slices.Sorted(slices.Values(all)))) != 1 {
		t.Error("journal : un seul identifiant de requête pour toutes les étapes")
	}
	if log := h.auditLines(); strings.Contains(log, "Mdp-essai") || !strings.Contains(log, `"motdepasse":"set"`) {
		t.Error("journal : le mot de passe ne s'écrit pas, il est seulement « défini »")
	}
	// Once more: it administers the domain already.
	form = delegateForm(tok, "existant", "chef@filiale.test", "filiale.test")
	if res, _, _ := h.recap(form); res.StatusCode != http.StatusSeeOther {
		t.Errorf("rien à faire : %d", res.StatusCode)
	}
	if _, body := h.get("/ngadmin/administrateurs/chef@filiale.test"); !strings.Contains(body, "administre déjà filiale.test : rien à faire.") {
		t.Error("rien à faire : le message")
	}
}

// An existing account, a domain whose role holds domainAdminRights only: the role is reused, given
// the model's rights it lacks, and the recap names its other members, who receive them too, in the
// order of their names, not the order they were added in.
func TestDelegateReusesRole(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.role("chefs@exemple.test", []admin.Grant{onDomain("domainAdminRights", "exemple.test")}, "louis.moreau@exemple.test",
		"assistance@exemple.test")
	tok := h.csrf("/ngadmin/administrateurs/nouveau")
	form := delegateForm(tok, "existant", "camille.bernard@exemple.test", "exemple.test")
	res, body, sum := h.recap(form)
	for _, want := range []string{
		"Nommer camille.bernard@exemple.test administrateur délégué, et exiger son second facteur.",
		"Ajouter au rôle chefs@exemple.test « set.account.zimbraTwoFactorAuthSecret » sur le domaine exemple.test, un droit du modèle qui lui manque.",
		"Ajouter au rôle chefs@exemple.test « Zimlets des admins de domaine » (domainAdminZimletRights) au niveau global",
		"Les autres membres du rôle chefs@exemple.test (assistance@exemple.test, louis.moreau@exemple.test) reçoivent aussi les droits ajoutés.",
		"Lui donner le rôle chefs@exemple.test, qui administre déjà exemple.test.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("récapitulatif : %s absent", want)
		}
	}
	if res.StatusCode != http.StatusOK || strings.Contains(body, "Créer le rôle") || stepCount(body) != 8 ||
		strings.Contains(body, "motdepasse_compte") {
		t.Fatalf("récapitulatif : %d, %d étapes\n%s", res.StatusCode, stepCount(body), body)
	}
	form.Set("plan", sum)
	if res, _ := h.post("/ngadmin/administrateurs/nouveau/creer", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("création : %d", res.StatusCode)
	}
	if g := h.groupOf("chefs@exemple.test"); !slices.Contains(g.Members, "camille.bernard@exemple.test") {
		t.Error("le rôle donné")
	}
	if held, _ := h.demoDir().GranteeGrants(h.asAdmin(), admin.GranteeGroup, "chefs@exemple.test", false); len(held) != 7 {
		t.Errorf("droits du rôle : %d", len(held))
	}
}

// The rule of the reused role: several roles of the domain without admin-domaine@domain stop the
// gesture, admin-domaine@domain among them is taken; a role that does more than administer the domain,
// or may delegate, is not reused; a refusal on a model right stops; the address taken stops.
func TestDelegateRoleRule(t *testing.T) {
	recapOf := func(h *harness) (*http.Response, string) {
		h.t.Helper()
		tok := h.csrf("/ngadmin/administrateurs/nouveau")
		res, body, _ := h.recap(delegateForm(tok, "existant", "camille.bernard@exemple.test", "exemple.test"))
		return res, body
	}
	full := func(domain string) []admin.Grant {
		var out []admin.Grant
		for _, g := range modelGrants(domainModel(), domain, "") {
			out = append(out, admin.Grant{TargetType: g.TargetType, Target: g.Target, Right: g.Right})
		}
		return out
	}
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.role("r1@exemple.test", full("exemple.test"))
	h.role("r2@exemple.test", full("exemple.test"))
	if res, body := recapOf(h); res.StatusCode != http.StatusConflict || !strings.Contains(body, "Plusieurs rôles administrent exemple.test") ||
		!strings.Contains(body, "r1@exemple.test") || !strings.Contains(body, "r2@exemple.test") || strings.Contains(body, `name="plan"`) {
		t.Errorf("plusieurs rôles : %d", res.StatusCode)
	}
	h.role("admin-domaine@exemple.test", full("exemple.test"))
	if res, body := recapOf(h); res.StatusCode != http.StatusOK || !strings.Contains(body, "Lui donner le rôle admin-domaine@exemple.test, qui administre déjà") {
		t.Errorf("plusieurs rôles, admin-domaine parmi eux : %d", res.StatusCode)
	}

	h = newHarness(t)
	h.signIn("admin@exemple.test")
	h.role("large@exemple.test", append(full("exemple.test"), onDomain("domainAdminRights", "filiale.test")))
	relay := onDomain("domainAdminRights", "exemple.test")
	relay.CanDelegate = true
	h.role("relais@exemple.test", []admin.Grant{relay})
	res, body := recapOf(h)
	for _, want := range []string{
		"Le rôle large@exemple.test tient domainAdminRights sur exemple.test, mais aussi domainAdminRights sur le domaine filiale.test",
		"Le rôle relais@exemple.test tient domainAdminRights sur exemple.test, mais aussi domainAdminRights sur le domaine exemple.test, qu&#39;il peut déléguer",
		"Créer le rôle admin-domaine@exemple.test",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("rôles qui en font plus : %s absent (%d)", want, res.StatusCode)
		}
	}

	h = newHarness(t)
	h.signIn("admin@exemple.test")
	deny := onDomain("set.account.zimbraTwoFactorAuthSecret", "exemple.test")
	deny.Deny = true
	h.role("admin-domaine@exemple.test", []admin.Grant{onDomain("domainAdminRights", "exemple.test"), deny})
	if res, body := recapOf(h); res.StatusCode != http.StatusConflict ||
		!strings.Contains(body, "refuse explicitement « set.account.zimbraTwoFactorAuthSecret » sur le domaine exemple.test") {
		t.Errorf("refus sur un droit du modèle : %d", res.StatusCode)
	}

	h = newHarness(t)
	h.signIn("admin@exemple.test")
	if _, err := h.demoDir().CreateAccount(h.asAdmin(), "admin-domaine@exemple.test", "", nil); err != nil {
		t.Fatal(err)
	}
	if res, body := recapOf(h); res.StatusCode != http.StatusConflict || !strings.Contains(body, "est prise par un compte") {
		t.Errorf("adresse prise : %d", res.StatusCode)
	}

	// A role is read with the grants of the groups it belongs to: here its parent holds another domain.
	h = newHarness(t)
	h.signIn("admin@exemple.test")
	h.role("chefs@exemple.test", full("exemple.test"))
	h.role("tous@exemple.test", []admin.Grant{onDomain("domainAdminRights", "filiale.test")}, "chefs@exemple.test")
	if res, body := recapOf(h); res.StatusCode != http.StatusOK ||
		!strings.Contains(body, "Le rôle chefs@exemple.test tient domainAdminRights sur exemple.test, mais aussi domainAdminRights sur le domaine filiale.test") ||
		!strings.Contains(body, "Créer le rôle admin-domaine@exemple.test") {
		t.Errorf("rôle dont le groupe parent en fait plus : %d\n%s", res.StatusCode, body)
	}

	// A group refused domainAdminRights there, or not marked as administrators, is no role of the domain.
	h = newHarness(t)
	h.signIn("admin@exemple.test")
	refused := onDomain("domainAdminRights", "exemple.test")
	refused.Deny = true
	h.role("refus@exemple.test", []admin.Grant{refused})
	h.role("liste@exemple.test", full("exemple.test"))
	h.spy.unmarked = "liste@exemple.test"
	if res, body := recapOf(h); res.StatusCode != http.StatusOK || !strings.Contains(body, "Créer le rôle admin-domaine@exemple.test") ||
		!strings.Contains(body, "Le groupe liste@exemple.test tient domainAdminRights sur exemple.test, mais il n&#39;est pas marqué groupe d&#39;administrateurs") ||
		strings.Contains(body, "refus@exemple.test") {
		t.Errorf("groupe refusé, groupe non marqué : %d\n%s", res.StatusCode, body)
	}
}

// What makes a role more than an administrator of its domain.
func TestBeyondDomain(t *testing.T) {
	m := domainModel()
	for _, c := range []struct {
		g      admin.Grant
		beyond bool
	}{
		{admin.Grant{TargetType: admin.TargetDomain, Target: "exemple.test", Right: "domainAdminRights"}, false},
		{admin.Grant{TargetType: admin.TargetDomain, Target: "Exemple.TEST", Right: "createAccount", Deny: true}, false},
		{admin.Grant{TargetType: admin.TargetDomain, Target: "exemple.test", Right: "domainAdminRights", SubDomain: true}, true},
		{admin.Grant{TargetType: admin.TargetDomain, Target: "exemple.test", Right: "domainAdminRights", CanDelegate: true}, true},
		{admin.Grant{TargetType: admin.TargetDomain, Target: "filiale.test", Right: "listAccount"}, true},
		{admin.Grant{TargetType: admin.TargetGlobal, Right: "domainAdminZimletRights"}, false},
		{admin.Grant{TargetType: admin.TargetGlobal, Right: "domainAdminZimletRights", Deny: true}, true},
		{admin.Grant{TargetType: admin.TargetGlobal, Right: "getServerStats"}, true},
		{admin.Grant{TargetType: admin.TargetCOS, Target: "default", Right: "assignCos"}, true},
		{admin.Grant{TargetType: "account", Target: "x@exemple.test", Right: "setAccountPassword"}, false},
		{admin.Grant{TargetType: "dl", Target: "liste@filiale.test", Right: "addDistributionListMember"}, true},
		{admin.Grant{TargetType: admin.TargetServer, Target: "mail.exemple.test", Right: "listServer"}, true},
	} {
		if got := len(beyondDomain(french, []admin.Grant{c.g}, "exemple.test", m)) > 0; got != c.beyond {
			t.Errorf("%+v : au-delà %t, attendu %t", c.g, got, c.beyond)
		}
	}
}

// A refusal half way: what is done stays done, the page says each step's state, and the rest did
// not reach the server. A refusal at the first step leaves the recap, to try again.
func TestDelegateRefusedHalfway(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/administrateurs/nouveau")
	form := delegateForm(tok, "nouveau", "adjoint@filiale.test", "filiale.test")
	_, _, sum := h.recap(form)
	form.Set("plan", sum)
	form.Set("motdepasse_compte", "Mdp-essai-c")
	form.Set("motdepasse_compte2", "Mdp-essai-c")
	h.spy.mu.Lock()
	h.spy.failRight = "set.account.zimbraTwoFactorAuthSecret"
	h.spy.mu.Unlock()
	res, body := h.post("/ngadmin/administrateurs/nouveau/creer", form)
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "Le parcours s&#39;est arrêté à l&#39;étape 7, refusée") ||
		strings.Count(body, `etiquette actif">fait<`) != 6 || strings.Count(body, `etiquette locked">refusé<`) != 1 ||
		strings.Count(body, `etiquette">pas fait<`) != 4 || !strings.Contains(body, `href="/ngadmin/administrateurs/adjoint@filiale.test"`) ||
		strings.Contains(body, `name="plan"`) {
		t.Fatalf("refus à mi-chemin : %d\n%s", res.StatusCode, body)
	}
	if g := h.groupOf("admin-domaine@filiale.test"); len(g.Members) != 0 {
		t.Error("le rôle n'est pas donné après le refus")
	}
	if a := h.accountOf("adjoint@filiale.test"); !a.Attrs.Bool("zimbraIsDelegatedAdminAccount") {
		t.Error("ce qui est fait reste fait")
	}

	h = newHarness(t)
	h.signIn("admin@exemple.test")
	h.role("chefs@exemple.test", []admin.Grant{onDomain("domainAdminRights", "exemple.test")})
	tok = h.csrf("/ngadmin/administrateurs/nouveau")
	form = delegateForm(tok, "existant", "assistance@exemple.test", "exemple.test")
	_, body, sum = h.recap(form)
	if !strings.Contains(body, "Ajouter au rôle chefs@exemple.test « Zimlets des admins de domaine » (domainAdminZimletRights)") || strings.Contains(body, "Nommer") {
		t.Fatalf("délégué déjà nommé, second facteur exigé : %s", body)
	}
	form.Set("plan", sum)
	h.spy.mu.Lock()
	h.spy.failRight = "domainAdminZimletRights"
	h.spy.mu.Unlock()
	res, body = h.post("/ngadmin/administrateurs/nouveau/creer", form)
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "Rien n&#39;est fait") || !strings.Contains(body, `name="plan"`) {
		t.Errorf("refus à la première étape : %d", res.StatusCode)
	}
}

// The gesture is the global administrators': no link for a delegated one, and the console refuses
// before asking the server anything.
func TestDelegateGlobalOnly(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	if _, body := h.get("/ngadmin/administrateurs"); strings.Contains(body, "/ngadmin/administrateurs/nouveau") {
		t.Error("pas de bouton pour un délégué")
	}
	if res, _ := h.get("/ngadmin/administrateurs/nouveau"); res.StatusCode != http.StatusForbidden {
		t.Errorf("formulaire : %d", res.StatusCode)
	}
	tok := h.csrf("/ngadmin/administrateurs")
	writes, grants := h.writes(), h.grants()
	form := delegateForm(tok, "nouveau", "x@filiale.test", "filiale.test")
	form.Set("motdepasse_compte", "Mdp-essai-d")
	form.Set("motdepasse_compte2", "Mdp-essai-d")
	for _, path := range []string{"/ngadmin/administrateurs/nouveau", "/ngadmin/administrateurs/nouveau/creer"} {
		if res, _ := h.post(path, form); res.StatusCode != http.StatusForbidden {
			t.Errorf("%s : %d", path, res.StatusCode)
		}
	}
	if h.writes() != writes || h.grants() != grants || h.spy.groupCalls != 0 {
		t.Error("rien ne doit atteindre le serveur")
	}
}

// The plan is read again before acting: a sum that is not the plan's shows the recap again, read
// anew; an account created meanwhile stops the gesture. « Modifier » brings the form back, filled.
func TestDelegatePlanChanged(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/administrateurs/nouveau")
	form := delegateForm(tok, "nouveau", "tiers@filiale.test", "filiale.test")
	_, _, sum := h.recap(form)
	form.Set("motdepasse_compte", "Mdp-essai-e")
	form.Set("motdepasse_compte2", "Mdp-essai-e")
	form.Set("plan", strings.Repeat("0", 64))
	if res, body := h.post("/ngadmin/administrateurs/nouveau/creer", form); res.StatusCode != http.StatusConflict ||
		!strings.Contains(body, "La situation a changé") || !strings.Contains(body, `value="`+sum+`"`) {
		t.Errorf("somme d'un autre plan : %d", res.StatusCode)
	}
	if _, err := h.demoDir().CreateAccount(h.asAdmin(), "tiers@filiale.test", "", nil); err != nil {
		t.Fatal(err)
	}
	form.Set("plan", sum)
	if res, body := h.post("/ngadmin/administrateurs/nouveau/creer", form); res.StatusCode != http.StatusConflict ||
		!strings.Contains(body, "Un compte existe déjà à cette adresse") || strings.Contains(body, "Mdp-essai") {
		t.Errorf("compte créé entre-temps : %d", res.StatusCode)
	}
	form = delegateForm(tok, "nouveau", "tiers2@filiale.test", "filiale.test")
	form.Set("modifier", "1")
	if res, body := h.post("/ngadmin/administrateurs/nouveau", form); res.StatusCode != http.StatusOK ||
		!strings.Contains(body, `name="domaines" value="filiale.test" checked>`) || !strings.Contains(body, `value="tiers2@filiale.test"`) ||
		!strings.Contains(body, `value="nouveau" checked`) {
		t.Errorf("modifier : %d", res.StatusCode)
	}
	for _, c := range []struct {
		form url.Values
		want string
	}{
		{delegateForm(tok, "existant", "personne@exemple.test", "exemple.test"), "choisissez « Nouveau compte »"},
		{delegateForm(tok, "existant", "admin@exemple.test", "exemple.test"), "est administrateur global"},
		{delegateForm(tok, "existant", "zcs-ng-exporter@exemple.test", "exemple.test"), "est un compte technique"},
		{delegateForm(tok, "existant", "camille.bernard@exemple.test"), "Cochez au moins un domaine"},
		{delegateForm(tok, "existant", "camille.bernard@exemple.test", "absent.test"), "Domaine absent.test introuvable"},
		{delegateForm(tok, "nouveau", "x@absent.test", "exemple.test"), "n&#39;existe pas : créez-le d&#39;abord"},
	} {
		if res, body, _ := h.recap(c.form); res.StatusCode < 400 || !strings.Contains(body, c.want) {
			t.Errorf("%v : %d", c.form["compte"], res.StatusCode)
		}
	}
}

// With the last code more than five minutes old, the recap asks the password and a code of the
// administrator; the server judges them, then the gesture runs.
func TestDelegateWindowClosed(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.later(6 * time.Minute)
	tok := h.csrf("/ngadmin/administrateurs/nouveau")
	form := delegateForm(tok, "existant", "camille.bernard@exemple.test", "exemple.test")
	_, body, sum := h.recap(form)
	if !strings.Contains(body, `name="code"`) || !strings.Contains(body, `name="confirmer" value="1"`) || !strings.Contains(body, demo.Code) {
		t.Fatal("récapitulatif, fenêtre fermée : mot de passe et code")
	}
	form.Set("plan", sum)
	if res, body := h.post("/ngadmin/administrateurs/nouveau/creer", form); res.StatusCode != http.StatusOK || !strings.Contains(body, "redonnez votre mot de passe") {
		t.Errorf("sans confirmation : %d", res.StatusCode)
	}
	form.Set("confirmer", "1")
	form.Set("motdepasse", "x-essai")
	form.Set("code", "000000")
	if res, _ := h.post("/ngadmin/administrateurs/nouveau/creer", form); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("mauvais code : %d", res.StatusCode)
	}
	if h.accountOf("camille.bernard@exemple.test").Attrs.Bool("zimbraIsDelegatedAdminAccount") {
		t.Fatal("rien ne part avant la confirmation")
	}
	form.Set("code", demo.Code)
	if res, _ := h.post("/ngadmin/administrateurs/nouveau/creer", form); res.StatusCode != http.StatusSeeOther {
		t.Errorf("confirmé : %d", res.StatusCode)
	}
}
