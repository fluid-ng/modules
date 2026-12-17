// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"context"
	"errors"
	"fmt"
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

// GroupMembers: the list named by roleKept comes back with zimbraIsAdminGroup kept back (pd), the
// one named by dynamic as a dynamic group.
func (s *spy) GroupMembers(ctx context.Context, name string, offset, limit int) (*admin.Group, error) {
	g, err := s.Directory.GroupMembers(ctx, name, offset, limit)
	s.mu.Lock()
	defer s.mu.Unlock()
	if g != nil && s.roleKept != "" && strings.EqualFold(g.Name, s.roleKept) {
		g.Denied = append(g.Denied, "zimbraIsAdminGroup")
	}
	if g != nil && s.dynamic != "" && strings.EqualFold(g.Name, s.dynamic) {
		g.Dynamic = true
	}
	return g, err
}

// newList creates a list in the demo, with its members.
func (h *harness) newList(name string, members ...string) *admin.Group {
	h.t.Helper()
	ctx := h.asAdmin()
	g, err := h.demoDir().CreateGroup(ctx, name, admin.Attrs{"displayName": {"Liste " + name}})
	if err != nil {
		h.t.Fatal(err)
	}
	if len(members) > 0 {
		if err := h.demoDir().AddGroupMembers(ctx, g.ID, members); err != nil {
			h.t.Fatal(err)
		}
	}
	return g
}

const listLink = `href="/ngadmin/listes/`

// The lists of a domain: the page of the domain leads there; pages of 50; a search; a role is
// labelled and leads to its own page.
func TestListsOfADomain(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	for i := range 55 {
		h.newList(fmt.Sprintf("equipe-%02d@exemple.test", i))
	}
	if _, body := h.get("/ngadmin/domaines/exemple.test"); !strings.Contains(body, `href="/ngadmin/domaines/exemple.test/listes"`) {
		t.Error("la page du domaine ne mène pas à ses listes")
	}
	res, body := h.get("/ngadmin/domaines/exemple.test/listes")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "· 56") || strings.Count(body, listLink) != 50 ||
		!strings.Contains(body, `listes?page=2"`) || !strings.Contains(body, "Page 1 sur 2") || strings.Contains(body, "support@exemple.test") {
		t.Errorf("première page : %d, %d liens", res.StatusCode, strings.Count(body, listLink))
	}
	_, body = h.get("/ngadmin/domaines/exemple.test/listes?page=2")
	if strings.Count(body, listLink) != 5 || !strings.Contains(body, "equipe-54@exemple.test") || strings.Contains(body, "page=3") ||
		!strings.Contains(body, `<a href="/ngadmin/roles/support@exemple.test">support@exemple.test</a>`) ||
		!strings.Contains(body, `<span class="etiquette admin">rôle</span>`) {
		t.Errorf("seconde page : %d liens", strings.Count(body, listLink))
	}
	if _, body := h.get("/ngadmin/domaines/exemple.test/listes?q=equipe-07"); strings.Count(body, listLink) != 1 ||
		!strings.Contains(body, "equipe-07@exemple.test") || !strings.Contains(body, "· 1") {
		t.Error("la recherche")
	}
	if _, body := h.get("/ngadmin/domaines/exemple.test/listes?q=personne"); !strings.Contains(body, "Aucune liste ne correspond à « personne ».") {
		t.Error("une recherche sans résultat")
	}
	// A role has its own page.
	if res, _ := h.get("/ngadmin/listes/support@exemple.test"); res.StatusCode != http.StatusSeeOther ||
		res.Header.Get("Location") != "/ngadmin/roles/support@exemple.test" {
		t.Errorf("un rôle : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
}

// The page of a list: its members by pages of 100, the last page when the page asked is gone; a
// member that is a list, shown as such; the reading in the audit journal; the roles above it, even
// through another list; in French and in English.
func TestListPage(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	var members []string
	for i := range 105 {
		members = append(members, fmt.Sprintf("m%03d@ailleurs.test", i))
	}
	h.newList("sous@exemple.test")
	h.newList("equipe@exemple.test", append(members, "sous@exemple.test")...)

	res, body := h.get("/ngadmin/listes/equipe@exemple.test")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "· 106") || !strings.Contains(body, "m000@ailleurs.test") ||
		!strings.Contains(body, "m099@ailleurs.test") || strings.Contains(body, "m100@ailleurs.test") || !strings.Contains(body, "Page 1 sur 2") {
		t.Fatalf("page 1 : %d", res.StatusCode)
	}
	if !strings.Contains(body, "Aucun : ses membres ne tiennent d’elle aucun droit d’administration.") {
		t.Error("une liste hors de tout rôle")
	}
	if !strings.Contains(h.auditLines(), `"action":"list.view","cible":{"type":"dl"`) {
		t.Error("la lecture n'est pas au journal")
	}
	// Page 2: the last members, and the list among them, a link with its label.
	_, body = h.get("/ngadmin/listes/equipe@exemple.test?page=2")
	if !strings.Contains(body, "m104@ailleurs.test") || strings.Contains(body, "m099@ailleurs.test") ||
		!strings.Contains(body, `<a href="/ngadmin/listes/sous@exemple.test">sous@exemple.test</a> <span class="etiquette">liste</span>`) ||
		!strings.Contains(body, "la console la montre, et n’imbrique pas de listes.") {
		t.Error("page 2 : la liste parmi les membres")
	}
	if _, body := h.get("/ngadmin/listes/equipe@exemple.test?page=9"); !strings.Contains(body, "Page 2 sur 2") || !strings.Contains(body, "m104@ailleurs.test") {
		t.Error("une page au-delà de la dernière : la dernière")
	}

	// equipe in the role support, sous in equipe: the page of each names the role.
	if err := h.demoDir().AddGroupMembers(h.asAdmin(), h.groupOf("support@exemple.test").ID, []string{"equipe@exemple.test"}); err != nil {
		t.Fatal(err)
	}
	_, body = h.get("/ngadmin/listes/equipe@exemple.test")
	if !strings.Contains(body, `<a href="/ngadmin/roles/support@exemple.test">support@exemple.test</a> <span class="etiquette admin">rôle</span>`) ||
		!strings.Contains(body, "directement") || !strings.Contains(body, "Chaque membre de cette liste détient les droits de ces rôles") {
		t.Error("equipe dans le rôle : le rôle n'est pas nommé")
	}
	if _, body = h.get("/ngadmin/listes/sous@exemple.test"); !strings.Contains(body, `href="/ngadmin/roles/support@exemple.test"`) ||
		!strings.Contains(body, "par equipe@exemple.test") {
		t.Error("sous dans equipe dans le rôle : le rôle n'est pas nommé, par equipe")
	}
	h.accept = "en"
	if _, body = h.get("/ngadmin/listes/sous@exemple.test"); !strings.Contains(body, "Roles it belongs to") ||
		!strings.Contains(body, "through equipe@exemple.test") {
		t.Error("en anglais")
	}
}

// What the server keeps back: a list whose flag the administrator may not read is shown as maybe a
// role, with why; a delegated administrator reaches the lists of its domains only, and a list of
// another domain answers the same whether it exists or not.
func TestListPageWhatTheServerKeeps(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.newList("equipe@exemple.test")
	h.spy.roleKept = "equipe@exemple.test"
	res, body := h.get("/ngadmin/listes/equipe@exemple.test")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "peut-être un rôle") ||
		!strings.Contains(body, "Le serveur ne vous montre pas si ce groupe est un rôle : la console n’y change rien.") {
		t.Errorf("drapeau caché : %d", res.StatusCode)
	}

	d := newHarness(t)
	d.signIn("domaine@filiale.test")
	d.newList("equipe@exemple.test")
	d.newList("ventes@filiale.test")
	if res, _ := d.get("/ngadmin/listes/equipe@exemple.test"); res.StatusCode != http.StatusForbidden {
		t.Errorf("liste d'un autre domaine : %d", res.StatusCode)
	}
	if res, _ := d.get("/ngadmin/listes/absente@exemple.test"); res.StatusCode != http.StatusForbidden {
		t.Errorf("liste absente d'un autre domaine : %d, la même réponse attendue", res.StatusCode)
	}
	// The domain itself is refused to the delegate (GetDomain, PERM_DENIED), as its page is.
	if res, _ := d.get("/ngadmin/domaines/exemple.test/listes"); res.StatusCode != http.StatusForbidden {
		t.Errorf("listes d'un autre domaine : %d", res.StatusCode)
	}
	if res, body := d.get("/ngadmin/domaines/filiale.test/listes"); res.StatusCode != http.StatusOK || !strings.Contains(body, "ventes@filiale.test") ||
		strings.Contains(body, "equipe@exemple.test") {
		t.Errorf("ses listes : %d", res.StatusCode)
	}
	if res, body := d.get("/ngadmin/listes/ventes@filiale.test"); res.StatusCode != http.StatusOK || !strings.Contains(body, "Rôles dont elle est membre") {
		t.Errorf("sa liste : %d", res.StatusCode)
	}
}

func (s *spy) ModifyGroup(ctx context.Context, id string, attrs admin.Attrs) (*admin.Group, error) {
	s.mu.Lock()
	s.listMods = append(s.listMods, attrs.Clone())
	s.mu.Unlock()
	return s.Directory.ModifyGroup(ctx, id, attrs)
}

func (s *spy) AddGroupAlias(ctx context.Context, id, alias string) error {
	s.mu.Lock()
	s.listAliases++
	s.mu.Unlock()
	return s.Directory.AddGroupAlias(ctx, id, alias)
}

func (s *spy) RemoveGroupAlias(ctx context.Context, id, alias string) error {
	s.mu.Lock()
	s.listAliases++
	s.mu.Unlock()
	return s.Directory.RemoveGroupAlias(ctx, id, alias)
}

func (s *spy) RenameGroup(ctx context.Context, id, newName string) (*admin.Group, error) {
	s.mu.Lock()
	s.listGone++
	s.mu.Unlock()
	return s.Directory.RenameGroup(ctx, id, newName)
}

func (s *spy) DeleteGroup(ctx context.Context, id string) error {
	s.mu.Lock()
	s.listGone++
	s.mu.Unlock()
	return s.Directory.DeleteGroup(ctx, id)
}

// listWrites: the calls that change a list which reached the directory.
func (h *harness) listWrites() int {
	h.spy.mu.Lock()
	defer h.spy.mu.Unlock()
	return h.spy.groupCalls + len(h.spy.listMods) + h.spy.listAliases + h.spy.listGone
}

// lastListMod: the attributes of the last ModifyGroup.
func (h *harness) lastListMod() admin.Attrs {
	h.spy.mu.Lock()
	defer h.spy.mu.Unlock()
	if len(h.spy.listMods) == 0 {
		return nil
	}
	return h.spy.listMods[len(h.spy.listMods)-1]
}

// listOf: the list in the demo, all its members.
func (h *harness) listOf(name string) *admin.Group {
	h.t.Helper()
	g, err := h.demoDir().GroupMembers(h.asAdmin(), name, 0, 0)
	if err != nil {
		h.t.Fatal(err)
	}
	return g
}

// listForm: the form of a gesture on a list, with the session's token and the list's id.
func (h *harness) listForm(name string, kv ...string) url.Values {
	h.t.Helper()
	f := url.Values{"csrf": {h.csrf("/ngadmin/domaines")}, "id": {h.listOf(name).ID}}
	for i := 0; i+1 < len(kv); i += 2 {
		f.Add(kv[i], kv[i+1])
	}
	return f
}

// Creating a list: the address and the display name, nothing else; zimbraIsAdminGroup slipped into
// the form is not sent (n4).
func TestListCreate(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	if _, body := h.get("/ngadmin/domaines/exemple.test/listes"); !strings.Contains(body, `id="nouvelle-liste"`) {
		t.Error("pas de formulaire de création")
	}
	tok := h.csrf("/ngadmin/domaines")
	w := h.listWrites()
	res, body := h.post("/ngadmin/domaines/exemple.test/listes", url.Values{"csrf": {tok}, "adresse": {"a b"}})
	if res.StatusCode != http.StatusBadRequest || h.listWrites() != w || !strings.Contains(body, `value="a b"`) {
		t.Errorf("adresse invalide : %d", res.StatusCode)
	}
	res, _ = h.post("/ngadmin/domaines/exemple.test/listes", url.Values{"csrf": {tok}, "adresse": {"Equipe"}, "nomaffiche": {"L’équipe"},
		"zimbraIsAdminGroup": {"TRUE"}, "champs": {"zimbraIsAdminGroup"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ngadmin/listes/equipe@exemple.test" {
		t.Fatalf("création : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	h.spy.mu.Lock()
	created := h.spy.listCreated[len(h.spy.listCreated)-1]
	h.spy.mu.Unlock()
	if len(created) != 1 || created.Get("displayName") != "L’équipe" {
		t.Errorf("attributs envoyés : %v", created)
	}
	if g := h.listOf("equipe@exemple.test"); g.AdminGroup() {
		t.Error("la liste créée est un rôle")
	}
	if !strings.Contains(h.auditLines(), `"action":"list.create","cible":{"type":"dl"`) {
		t.Error("la création n'est pas au journal")
	}
	if res, body := h.post("/ngadmin/domaines/exemple.test/listes", url.Values{"csrf": {tok}, "adresse": {"support"}}); res.StatusCode != http.StatusConflict ||
		!strings.Contains(body, "Ce nom est déjà pris") {
		t.Errorf("adresse prise : %d", res.StatusCode)
	}
}

// The settings: what the form offers and the rights allow, only; zimbraIsAdminGroup is never sent
// (n4); an attribute the delegated administrator may not set is not sent.
func TestListSettings(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.newList("equipe@exemple.test")
	if _, body := h.get("/ngadmin/listes/equipe@exemple.test"); !strings.Contains(body, `name="champs" value="nomaffiche description courrier cacher abonnement desabonnement"`) {
		t.Error("le formulaire des réglages")
	}
	w := h.listWrites()
	form := h.listForm("equipe@exemple.test", "champs", "nomaffiche courrier abonnement zimbraIsAdminGroup", "nomaffiche", "Équipe",
		"courrier", "disabled", "abonnement", "APPROVAL", "zimbraIsAdminGroup", "TRUE")
	if res, _ := h.post("/ngadmin/listes/equipe@exemple.test", form); res.StatusCode != http.StatusSeeOther || h.listWrites() != w+1 {
		t.Fatalf("réglages : %d", res.StatusCode)
	}
	mod := h.lastListMod()
	if len(mod) != 3 || mod.Get("displayName") != "Équipe" || mod.Get("zimbraMailStatus") != "disabled" ||
		mod.Get("zimbraDistributionListSubscriptionPolicy") != "APPROVAL" {
		t.Errorf("attributs envoyés : %v", mod)
	}
	if h.listOf("equipe@exemple.test").AdminGroup() || !strings.Contains(h.auditLines(), `"action":"list.modify","cible":{"type":"dl"`) {
		t.Error("rôle, ou pas au journal")
	}
	if res, _ := h.post("/ngadmin/listes/equipe@exemple.test", form); res.StatusCode != http.StatusSeeOther || h.listWrites() != w+1 {
		t.Errorf("rien à enregistrer : %d", res.StatusCode)
	}
	form.Set("abonnement", "TOUT")
	if res, _ := h.post("/ngadmin/listes/equipe@exemple.test", form); res.StatusCode != http.StatusBadRequest || h.listWrites() != w+1 {
		t.Errorf("valeur hors choix : %d", res.StatusCode)
	}

	d := newHarness(t)
	d.signIn("domaine@filiale.test")
	d.newList("ventes@filiale.test")
	if _, body := d.get("/ngadmin/listes/ventes@filiale.test"); !strings.Contains(body, `name="champs" value="nomaffiche description courrier cacher"`) {
		t.Error("le formulaire des réglages du délégué")
	}
	form = d.listForm("ventes@filiale.test", "champs", "nomaffiche abonnement", "nomaffiche", "Ventes", "abonnement", "REJECT")
	if res, _ := d.post("/ngadmin/listes/ventes@filiale.test", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("réglages du délégué : %d", res.StatusCode)
	}
	if mod := d.lastListMod(); len(mod) != 1 || mod.Get("displayName") != "Ventes" {
		t.Errorf("attributs envoyés par le délégué : %v", mod)
	}
}

// The members: any valid address, inside or outside, but no list; a list nested elsewhere does
// not leave from here; a member already gone stops the removal.
func TestListMembers(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.newList("equipe@exemple.test")
	h.newList("sous@exemple.test")
	w := h.listWrites()
	add := func(v string) (*http.Response, string) {
		return h.post("/ngadmin/listes/equipe@exemple.test/membres", h.listForm("equipe@exemple.test", "membres", v))
	}
	if res, body := add("pas-une-adresse"); res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "Adresse invalide : pas-une-adresse") ||
		h.listWrites() != w {
		t.Errorf("adresse invalide : %d", res.StatusCode)
	}
	if res, body := add("x@ailleurs.test\nsous@exemple.test"); res.StatusCode != http.StatusBadRequest ||
		!strings.Contains(body, "La console n’imbrique pas de listes : sous@exemple.test est une liste.") || h.listWrites() != w {
		t.Errorf("une liste comme membre : %d", res.StatusCode)
	}
	if res, _ := add("Louis.Moreau@exemple.test\nx@ailleurs.test, x@ailleurs.test"); res.StatusCode != http.StatusSeeOther || h.listWrites() != w+1 {
		t.Fatalf("ajout : %d", res.StatusCode)
	}
	if got := h.listOf("equipe@exemple.test").Members; !slices.Equal(got, []string{"louis.moreau@exemple.test", "x@ailleurs.test"}) {
		t.Errorf("membres : %v", got)
	}
	if !strings.Contains(h.auditLines(), `"action":"list.member.add","cible":{"type":"dl"`) {
		t.Error("l'ajout n'est pas au journal")
	}

	// sous nested elsewhere: shown without a box, and not removed from here.
	if err := h.demoDir().AddGroupMembers(h.asAdmin(), h.listOf("equipe@exemple.test").ID, []string{"sous@exemple.test"}); err != nil {
		t.Fatal(err)
	}
	w = h.listWrites()
	_, body := h.get("/ngadmin/listes/equipe@exemple.test")
	if strings.Contains(body, `value="sous@exemple.test" form="retrait"`) || !strings.Contains(body, `value="x@ailleurs.test" form="retrait"`) {
		t.Error("les cases des membres")
	}
	remove := func(members ...string) (*http.Response, string) {
		f := h.listForm("equipe@exemple.test")
		f["membre"] = members
		return h.post("/ngadmin/listes/equipe@exemple.test/membres/retirer", f)
	}
	if res, body := remove("sous@exemple.test"); res.StatusCode != http.StatusBadRequest ||
		!strings.Contains(body, "La console ne change pas l’imbrication des listes : sous@exemple.test est une liste.") || h.listWrites() != w {
		t.Errorf("retirer une liste : %d", res.StatusCode)
	}
	if res, body := remove(); res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "Choisissez les membres à retirer.") {
		t.Errorf("rien de choisi : %d", res.StatusCode)
	}
	if res, body := remove("x@ailleurs.test", "absent@ailleurs.test"); res.StatusCode != http.StatusNotFound ||
		!strings.Contains(body, "Un membre à retirer n’est plus dans la liste : rien n’a été retiré.") ||
		!slices.Contains(h.listOf("equipe@exemple.test").Members, "x@ailleurs.test") {
		t.Errorf("un membre parti : %d", res.StatusCode)
	}
	if res, _ := remove("x@ailleurs.test"); res.StatusCode != http.StatusSeeOther || slices.Contains(h.listOf("equipe@exemple.test").Members, "x@ailleurs.test") {
		t.Errorf("retrait : %d", res.StatusCode)
	}
	if !strings.Contains(h.auditLines(), `"action":"list.member.remove","cible":{"type":"dl"`) {
		t.Error("le retrait n'est pas au journal")
	}
}

// A list in a role (c1): adding a member asks the second confirmation, the role named; a list
// outside any role does not.
func TestListMembersOfARole(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.newList("equipe@exemple.test")
	h.newList("autre@exemple.test")
	if err := h.demoDir().AddGroupMembers(h.asAdmin(), h.groupOf("support@exemple.test").ID, []string{"equipe@exemple.test"}); err != nil {
		t.Fatal(err)
	}
	h.later(confirmWindow + time.Minute)
	w := h.listWrites()
	if res, _ := h.post("/ngadmin/listes/autre@exemple.test/membres", h.listForm("autre@exemple.test", "membres", "x@ailleurs.test")); res.StatusCode != http.StatusSeeOther ||
		h.listWrites() != w+1 {
		t.Fatalf("hors de tout rôle : %d", res.StatusCode)
	}
	form := h.listForm("equipe@exemple.test", "membres", "x@ailleurs.test")
	res, body := h.post("/ngadmin/listes/equipe@exemple.test/membres", form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || h.listWrites() != w+1 ||
		!strings.Contains(body, "Ajouter à equipe@exemple.test : x@ailleurs.test. Cette liste est membre des rôles support@exemple.test") {
		t.Fatalf("seconde confirmation : %d", res.StatusCode)
	}
	if res, _ = h.post("/ngadmin/listes/equipe@exemple.test/membres", confirmWith(form, "x-essai", demo.Code)); res.StatusCode != http.StatusSeeOther ||
		!slices.Contains(h.listOf("equipe@exemple.test").Members, "x@ailleurs.test") {
		t.Errorf("après la confirmation : %d", res.StatusCode)
	}
}

// Every gesture of /listes on a role, or on a group that may be one (r1), is refused before the
// directory; so is a form whose list is no longer the one the page showed.
func TestListPostsRefused(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.newList("equipe@exemple.test")
	w := h.listWrites()
	if res, body := h.post("/ngadmin/listes/support@exemple.test/membres", h.listForm("support@exemple.test", "membres", "x@ailleurs.test")); res.StatusCode != http.StatusForbidden ||
		!strings.Contains(body, "Ce groupe est un rôle, ou peut l’être") {
		t.Errorf("un rôle : %d", res.StatusCode)
	}
	gestures := []string{"", "/membres", "/membres/retirer", "/alias", "/alias/retirer", "/proprietaires", "/proprietaires/retirer",
		"/renommer", "/supprimer"}
	gesture := func(p string) int {
		f := h.listForm("equipe@exemple.test", "membres", "x@ailleurs.test", "membre", "x@ailleurs.test", "alias", "e@exemple.test",
			"champs", "nomaffiche", "nomaffiche", "x", "proprietaire", "louis.moreau@exemple.test", "adresse", "e2@exemple.test")
		res, _ := h.post("/ngadmin/listes/equipe@exemple.test"+p, f)
		return res.StatusCode
	}
	h.spy.roleKept = "equipe@exemple.test"
	for _, p := range gestures {
		if status := gesture(p); status != http.StatusForbidden {
			t.Errorf("drapeau caché, %s : %d", p, status)
		}
	}
	if _, body := h.get("/ngadmin/listes/equipe@exemple.test"); strings.Contains(body, `id="reglages"`) || strings.Contains(body, `name="membres"`) ||
		strings.Contains(body, `id="renommer"`) || strings.Contains(body, `id="supprimer"`) {
		t.Error("des gestes offerts sur un groupe qui peut être un rôle")
	}
	h.spy.roleKept = ""
	// A dynamic group (n3): neither the page nor a form changes it, renaming and deleting included.
	h.spy.dynamic = "equipe@exemple.test"
	for _, p := range gestures {
		if status := gesture(p); status != http.StatusBadRequest {
			t.Errorf("groupe dynamique, %s : %d", p, status)
		}
	}
	if _, body := h.get("/ngadmin/listes/equipe@exemple.test"); strings.Contains(body, `id="renommer"`) || strings.Contains(body, `id="supprimer"`) {
		t.Error("renommer ou supprimer offert sur un groupe dynamique")
	}
	h.spy.dynamic = ""
	for _, p := range []string{"/membres", "/renommer", "/supprimer"} {
		f := h.listForm("equipe@exemple.test", "membres", "x@ailleurs.test", "adresse", "e2@exemple.test")
		f.Set("id", "autre")
		if res, body := h.post("/ngadmin/listes/equipe@exemple.test"+p, f); res.StatusCode != http.StatusConflict ||
			!strings.Contains(body, "Cette liste a changé entre-temps : rien n’a été fait.") {
			t.Errorf("une autre liste, %s : %d", p, res.StatusCode)
		}
	}
	if h.listWrites() != w {
		t.Errorf("%d écritures", h.listWrites()-w)
	}

	d := newHarness(t)
	d.signIn("domaine@filiale.test")
	d.newList("ventes@filiale.test")
	f := d.listForm("ventes@filiale.test", "membres", "x@ailleurs.test")
	d.spy.rights = &admin.Rights{}
	w = d.listWrites()
	if res, _ := d.post("/ngadmin/listes/ventes@filiale.test/membres", f); res.StatusCode != http.StatusForbidden || d.listWrites() != w {
		t.Errorf("droits inconnus : %d", res.StatusCode)
	}
}

// The aliases: added in lower case; an address taken is refused by the directory; an alias gone is
// said.
func TestListAliases(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.newList("equipe@exemple.test")
	alias := func(path, a string) (*http.Response, string) {
		return h.post("/ngadmin/listes/equipe@exemple.test"+path, h.listForm("equipe@exemple.test", "alias", a))
	}
	w := h.listWrites()
	if res, _ := alias("/alias", "pas-une-adresse"); res.StatusCode != http.StatusBadRequest || h.listWrites() != w {
		t.Errorf("alias invalide : %d", res.StatusCode)
	}
	if res, _ := alias("/alias", "Team@exemple.test"); res.StatusCode != http.StatusSeeOther ||
		!slices.Contains(h.listOf("equipe@exemple.test").Aliases(), "team@exemple.test") {
		t.Fatalf("ajout : %d", res.StatusCode)
	}
	if res, body := alias("/alias", "louis.moreau@exemple.test"); res.StatusCode != http.StatusConflict || !strings.Contains(body, "Ce nom est déjà pris") {
		t.Errorf("alias pris : %d", res.StatusCode)
	}
	if res, body := alias("/alias/retirer", "absent@exemple.test"); res.StatusCode != http.StatusNotFound || !strings.Contains(body, "Cet alias n’est plus sur la liste.") {
		t.Errorf("alias absent : %d", res.StatusCode)
	}
	if res, _ := alias("/alias/retirer", "team@exemple.test"); res.StatusCode != http.StatusSeeOther ||
		len(h.listOf("equipe@exemple.test").Aliases()) != 0 {
		t.Errorf("retrait : %d", res.StatusCode)
	}
	if log := h.auditLines(); !strings.Contains(log, `"action":"list.alias.add"`) || !strings.Contains(log, `"action":"list.alias.remove"`) {
		t.Error("les alias ne sont pas au journal")
	}
}

// grantCount: GrantRight and RevokeRight that reached the directory.
func (h *harness) grantCount() int {
	h.spy.mu.Lock()
	defer h.spy.mu.Unlock()
	return h.spy.grantCalls
}

// The owners: ownDistList on the list, to an account (usr) or a list (grp); the second
// confirmation, the role named for a list in a role; the server's refusal said.
func TestListOwners(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.newList("equipe@exemple.test")
	h.newList("sous@exemple.test")
	if err := h.demoDir().AddGroupMembers(h.asAdmin(), h.groupOf("support@exemple.test").ID, []string{"equipe@exemple.test"}); err != nil {
		t.Fatal(err)
	}
	if _, body := h.get("/ngadmin/listes/equipe@exemple.test"); !strings.Contains(body, `name="proprietaire"`) {
		t.Error("pas de formulaire des propriétaires")
	}
	h.later(confirmWindow + time.Minute)
	n := h.grantCount()
	form := h.listForm("equipe@exemple.test", "proprietaire", "Louis.Moreau@exemple.test")
	res, body := h.post("/ngadmin/listes/equipe@exemple.test/proprietaires", form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || h.grantCount() != n ||
		!strings.Contains(body, "Faire de louis.moreau@exemple.test un propriétaire de equipe@exemple.test. Cette liste est membre des rôles support@exemple.test.") {
		t.Fatalf("seconde confirmation : %d", res.StatusCode)
	}
	if res, _ = h.post("/ngadmin/listes/equipe@exemple.test/proprietaires", confirmWith(form, "x-essai", demo.Code)); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("après la confirmation : %d", res.StatusCode)
	}
	if res, _ = h.post("/ngadmin/listes/equipe@exemple.test/proprietaires", h.listForm("equipe@exemple.test", "proprietaire", "sous@exemple.test")); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("une liste propriétaire : %d", res.StatusCode)
	}
	owners := h.listOf("equipe@exemple.test").Owners
	if !slices.Contains(owners, admin.Owner{Type: admin.GranteeAccount, ID: h.accountOf("louis.moreau@exemple.test").ID, Name: "louis.moreau@exemple.test"}) ||
		!slices.ContainsFunc(owners, func(o admin.Owner) bool { return o.Type == admin.GranteeGroup && o.Name == "sous@exemple.test" }) {
		t.Errorf("propriétaires : %+v", owners)
	}
	if log := h.auditLines(); !strings.Contains(log, `"action":"list.owner.add","cible":{"type":"dl"`) || !strings.Contains(log, `"GrantRight"`) {
		t.Error("l'ajout n'est pas au journal")
	}
	n = h.grantCount()
	if res, _ = h.post("/ngadmin/listes/equipe@exemple.test/proprietaires", h.listForm("equipe@exemple.test", "proprietaire", "louis.moreau@exemple.test")); res.StatusCode != http.StatusSeeOther ||
		h.grantCount() != n {
		t.Errorf("déjà propriétaire : %d", res.StatusCode)
	}
	if res, body = h.post("/ngadmin/listes/equipe@exemple.test/proprietaires/retirer", h.listForm("equipe@exemple.test", "proprietaire", "absent@exemple.test")); res.StatusCode != http.StatusNotFound ||
		!strings.Contains(body, "Ce propriétaire n’est plus sur la liste.") || h.grantCount() != n {
		t.Errorf("propriétaire absent : %d", res.StatusCode)
	}
	if res, _ = h.post("/ngadmin/listes/equipe@exemple.test/proprietaires/retirer", h.listForm("equipe@exemple.test", "proprietaire", "louis.moreau@exemple.test")); res.StatusCode != http.StatusSeeOther ||
		len(h.listOf("equipe@exemple.test").Owners) != 1 {
		t.Errorf("retrait : %d", res.StatusCode)
	}
	if !strings.Contains(h.auditLines(), `"action":"list.owner.remove","cible":{"type":"dl"`) {
		t.Error("le retrait n'est pas au journal")
	}

	// A delegated administrator: the server refuses, and the page says so.
	d := newHarness(t)
	d.signIn("domaine@filiale.test")
	d.newList("ventes@filiale.test")
	res, body = d.post("/ngadmin/listes/ventes@filiale.test/proprietaires", d.listForm("ventes@filiale.test", "proprietaire", "domaine@filiale.test"))
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body, "Le serveur a refusé") || len(d.listOf("ventes@filiale.test").Owners) != 0 {
		t.Errorf("le refus du serveur : %d", res.StatusCode)
	}
}

// Renaming a list (r2): the id, the members and the aliases stay; the old address becomes an alias
// unless « garder » is unticked; an address taken is refused by the directory; a list in a role
// asks the second confirmation; the server's refusal is said.
func TestListRename(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	g := h.newList("equipe@exemple.test", "louis.moreau@exemple.test")
	if err := h.demoDir().AddGroupAlias(h.asAdmin(), g.ID, "team@exemple.test"); err != nil {
		t.Fatal(err)
	}
	if _, body := h.get("/ngadmin/listes/equipe@exemple.test"); !strings.Contains(body, `id="renommer"`) || !strings.Contains(body, `id="supprimer"`) {
		t.Error("pas de carte pour renommer ou supprimer")
	}
	rename := func(name string, kv ...string) (*http.Response, string) {
		return h.post("/ngadmin/listes/"+name+"/renommer", h.listForm(name, kv...))
	}
	w := h.listWrites()
	if res, _ := rename("equipe@exemple.test", "adresse", "groupe", "garder", "on"); res.StatusCode != http.StatusBadRequest || h.listWrites() != w {
		t.Errorf("adresse incomplète : %d", res.StatusCode)
	}
	if res, body := rename("equipe@exemple.test", "adresse", "Equipe@exemple.test"); res.StatusCode != http.StatusBadRequest ||
		!strings.Contains(body, "C’est déjà l’adresse de la liste.") || h.listWrites() != w {
		t.Errorf("même adresse : %d", res.StatusCode)
	}
	if res, body := rename("equipe@exemple.test", "adresse", "groupe@nulle-part.test"); res.StatusCode != http.StatusNotFound ||
		!strings.Contains(body, "Le domaine nulle-part.test n") || h.listWrites() != w {
		t.Errorf("domaine absent : %d", res.StatusCode)
	}
	if res, body := rename("equipe@exemple.test", "adresse", "louis.moreau@exemple.test"); res.StatusCode != http.StatusConflict ||
		!strings.Contains(body, "Ce nom est déjà pris") || h.listOf("equipe@exemple.test").ID != g.ID {
		t.Errorf("adresse prise : %d", res.StatusCode)
	}
	res, _ := rename("equipe@exemple.test", "adresse", "Groupe@exemple.test", "garder", "on")
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ngadmin/listes/groupe@exemple.test" {
		t.Fatalf("renommage : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	ng := h.listOf("groupe@exemple.test")
	if ng.ID != g.ID || !slices.Equal(ng.Members, []string{"louis.moreau@exemple.test"}) ||
		!slices.Equal(ng.Aliases(), []string{"team@exemple.test", "equipe@exemple.test"}) {
		t.Errorf("après le renommage : %s %v %v", ng.ID, ng.Members, ng.Aliases())
	}
	if log := h.auditLines(); !strings.Contains(log, `"action":"list.rename","cible":{"type":"dl"`) || !strings.Contains(log, `"RenameDistributionList"`) ||
		!strings.Contains(log, `"action":"list.alias.add"`) {
		t.Error("le renommage et l'alias ne sont pas au journal")
	}
	if res, _ = rename("groupe@exemple.test", "adresse", "liste@exemple.test"); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("renommage sans garder : %d", res.StatusCode)
	}
	if ng = h.listOf("liste@exemple.test"); ng.ID != g.ID || slices.Contains(ng.Aliases(), "groupe@exemple.test") {
		t.Errorf("l'ancienne adresse reste : %v", ng.Aliases())
	}

	// In a role: the second confirmation, the role named.
	if err := h.demoDir().AddGroupMembers(h.asAdmin(), h.groupOf("support@exemple.test").ID, []string{"liste@exemple.test"}); err != nil {
		t.Fatal(err)
	}
	h.later(confirmWindow + time.Minute)
	w = h.listWrites()
	form := h.listForm("liste@exemple.test", "adresse", "liste2@exemple.test", "garder", "on")
	res, body := h.post("/ngadmin/listes/liste@exemple.test/renommer", form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || h.listWrites() != w ||
		!strings.Contains(body, "Renommer la liste liste@exemple.test en liste2@exemple.test. L’ancienne adresse reste un alias de la liste. Cette liste est membre des rôles support@exemple.test.") {
		t.Fatalf("seconde confirmation : %d", res.StatusCode)
	}
	if res, _ = h.post("/ngadmin/listes/liste@exemple.test/renommer", confirmWith(form, "x-essai", demo.Code)); res.StatusCode != http.StatusSeeOther ||
		h.listOf("liste2@exemple.test").ID != g.ID {
		t.Errorf("après la confirmation : %d", res.StatusCode)
	}

	// A delegated administrator, to a domain that is not theirs: the server refuses.
	d := newHarness(t)
	d.signIn("domaine@filiale.test")
	d.newList("ventes@filiale.test")
	res, body = d.post("/ngadmin/listes/ventes@filiale.test/renommer", d.listForm("ventes@filiale.test", "adresse", "ventes@exemple.test"))
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body, "Le serveur a refusé") {
		t.Errorf("le refus du serveur : %d", res.StatusCode)
	}
	d.listOf("ventes@filiale.test")
}

// Deleting a list: the password and a code, even right after signing in; its aliases go with it,
// into the journal; its members stay.
func TestListDelete(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	g := h.newList("equipe@exemple.test", "louis.moreau@exemple.test")
	if err := h.demoDir().AddGroupAlias(h.asAdmin(), g.ID, "team@exemple.test"); err != nil {
		t.Fatal(err)
	}
	w := h.listWrites()
	form := h.listForm("equipe@exemple.test")
	res, body := h.post("/ngadmin/listes/equipe@exemple.test/supprimer", form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || h.listWrites() != w ||
		!strings.Contains(body, "Supprimer la liste equipe@exemple.test, sans retour possible. Ses membres restent. Ses alias partent avec elle : team@exemple.test.") {
		t.Fatalf("réauthentification attendue, même juste après la connexion : %d", res.StatusCode)
	}
	if res, _ = h.post("/ngadmin/listes/equipe@exemple.test/supprimer", confirmWith(form, "x-essai", "000000")); res.StatusCode == http.StatusSeeOther || h.listWrites() != w {
		t.Errorf("mauvais code : %d", res.StatusCode)
	}
	res, _ = h.post("/ngadmin/listes/equipe@exemple.test/supprimer", confirmWith(form, "x-essai", demo.Code))
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ngadmin/domaines/exemple.test/listes" || h.listWrites() != w+1 {
		t.Fatalf("suppression : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if _, err := h.demoDir().GroupMembers(h.asAdmin(), "equipe@exemple.test", 0, 0); !errors.Is(err, admin.ErrNotFound) {
		t.Errorf("la liste est encore là : %v", err)
	}
	h.accountOf("louis.moreau@exemple.test")
	var line string // the intention: the target, the SOAP request and the aliases before
	for _, l := range strings.Split(h.auditLines(), "\n") {
		if strings.Contains(l, `"phase":"intention"`) && strings.Contains(l, `"action":"list.delete"`) {
			line = l
		}
	}
	if !strings.Contains(line, `"cible":{"type":"dl"`) || !strings.Contains(line, `"DeleteDistributionList"`) || !strings.Contains(line, `"team@exemple.test"`) {
		t.Errorf("journal : %s", line)
	}
}

// A real server lists the address of the list itself among its zimbraMailAlias: it is not an alias. The page does
// not offer to remove it, the deletion's summary and the journal do not count it, and a list with no other alias says so.
func TestListOwnAddressIsNotAnAlias(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	g := h.newList("equipe@exemple.test", "louis.moreau@exemple.test")
	if got := h.listOf("equipe@exemple.test").Attrs.All("zimbraMailAlias"); !slices.Equal(got, []string{"equipe@exemple.test"}) {
		t.Fatalf("le faux ne rend pas l'adresse propre comme le serveur : %v", got)
	}
	_, body := h.get("/ngadmin/listes/equipe@exemple.test")
	if !strings.Contains(body, "Aucun alias.") || strings.Contains(body, "alias/retirer") {
		t.Error("l'adresse propre de la liste est présentée comme un alias")
	}
	w := h.listWrites()
	if res, body := h.post("/ngadmin/listes/equipe@exemple.test/alias/retirer", h.listForm("equipe@exemple.test", "alias", "equipe@exemple.test")); res.StatusCode != http.StatusNotFound ||
		!strings.Contains(body, "Cet alias n’est plus sur la liste.") {
		t.Errorf("retrait de l'adresse propre : %d", res.StatusCode)
	}
	// Refused before any call to the directory, and before the journal's intention.
	if h.listWrites() != w || strings.Contains(h.auditLines(), `"action":"list.alias.remove"`) {
		t.Error("le retrait de l'adresse propre a atteint l'annuaire ou le journal")
	}
	form := h.listForm("equipe@exemple.test")
	if _, body = h.post("/ngadmin/listes/equipe@exemple.test/supprimer", form); strings.Contains(body, "Ses alias partent avec elle") {
		t.Error("le résumé de la suppression compte l'adresse propre comme un alias")
	}
	if err := h.demoDir().AddGroupAlias(h.asAdmin(), g.ID, "team@exemple.test"); err != nil {
		t.Fatal(err)
	}
	_, body = h.get("/ngadmin/listes/equipe@exemple.test")
	if strings.Count(body, "alias/retirer") != 1 || !strings.Contains(body, "team@exemple.test") {
		t.Errorf("un alias, un bouton : %d", strings.Count(body, "alias/retirer"))
	}
	if _, body = h.post("/ngadmin/listes/equipe@exemple.test/supprimer", form); !strings.Contains(body, "Ses alias partent avec elle : team@exemple.test.") {
		t.Error("le résumé ne nomme pas le seul alias")
	}
	h.post("/ngadmin/listes/equipe@exemple.test/supprimer", confirmWith(form, "x-essai", demo.Code))
	var line string
	for _, l := range strings.Split(h.auditLines(), "\n") {
		if strings.Contains(l, `"phase":"intention"`) && strings.Contains(l, `"action":"list.delete"`) {
			line = l
		}
	}
	if m := regexp.MustCompile(`"avant":(\{[^}]*\})`).FindStringSubmatch(line); m == nil || m[1] != `{"zimbraMailAlias":"team@exemple.test"}` {
		t.Errorf("l'avant du journal doit nommer le seul alias : %s", line)
	}
}
