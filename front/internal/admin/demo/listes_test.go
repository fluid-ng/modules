// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// The lists of the demo: a global administrator and the delegated administrator of
// filiale.test, as domainAdminDistributionListRights gives it.
func TestDemoLists(t *testing.T) {
	d := New(time.Now())
	g := signedIn(t, d, "admin@exemple.test")
	del := signedIn(t, d, "domaine@filiale.test")

	l, err := d.CreateGroup(g, "equipe@exemple.test", admin.Attrs{"displayName": {"Équipe"}})
	if err != nil {
		t.Fatal(err)
	}
	f, err := d.CreateGroup(del, "ventes@filiale.test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.AddGroupMembers(g, l.ID, []string{"louis.moreau@exemple.test", "camille.bernard@exemple.test", "x@ailleurs.test"}); err != nil {
		t.Fatal(err)
	}

	// The search: by name, display name or alias; a delegated administrator lists its domain only.
	if p, err := d.Groups(g, "exemple.test", "équipe", 0, 50); err != nil || p.Total != 1 || p.Groups[0].Name != l.Name || p.Groups[0].Members != nil {
		t.Errorf("recherche : %+v, %v", p, err)
	}
	if p, err := d.Groups(del, "exemple.test", "", 0, 50); err != nil || p.Total != 0 {
		t.Errorf("délégué, domaine d'un autre : %+v, %v", p, err)
	}
	if p, err := d.Groups(del, "filiale.test", "", 0, 50); err != nil || p.Total != 1 || p.Groups[0].ID != f.ID {
		t.Errorf("délégué, son domaine : %+v, %v", p, err)
	}

	// One page of members, sorted; an offset beyond the last is refused, offset 0 never.
	m, err := d.GroupMembers(g, "equipe@exemple.test", 1, 1)
	if err != nil || !slices.Equal(m.Members, []string{"louis.moreau@exemple.test"}) || m.Total != 3 || !m.More {
		t.Errorf("page 2 : %+v, %v", m, err)
	}
	var invalid *admin.Invalid
	if _, err := d.GroupMembers(g, "equipe@exemple.test", 3, 1); !errors.As(err, &invalid) {
		t.Errorf("au-delà : %v", err)
	}
	if m, err := d.GroupMembers(del, "ventes@filiale.test", 0, 100); err != nil || m.Total != 0 || m.More {
		t.Errorf("liste vide : %+v, %v", m, err)
	}
	// The harvest defence: for a delegated administrator, a list elsewhere and an absent one get the
	// same refusal; in its own domain, absent is absent.
	_, e1 := d.GroupMembers(del, "equipe@exemple.test", 0, 1)
	_, e2 := d.GroupMembers(del, "absente@exemple.test", 0, 1)
	_, e3 := d.GroupMembers(del, "absente@filiale.test", 0, 1)
	if !refusal(e1) || !refusal(e2) || !errors.Is(e3, admin.ErrNotFound) {
		t.Errorf("moisson : %v, %v, %v", e1, e2, e3)
	}

	// L in a role R, L2 in L: the role reaches both, via L for L2. A delegated administrator of
	// filiale.test cannot read the role: Unsure.
	if err := d.AddGroupMembers(g, d.groups["support@exemple.test"].ID, []string{"equipe@exemple.test", "ventes@filiale.test"}); err != nil {
		t.Fatal(err)
	}
	l2, err := d.CreateGroup(g, "sous@exemple.test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.AddGroupMembers(g, l.ID, []string{"sous@exemple.test"}); err != nil {
		t.Fatal(err)
	}
	ms, err := d.GroupMemberships(g, "equipe@exemple.test")
	if r := d.groups["support@exemple.test"]; err != nil || !slices.Equal(ms, []admin.Membership{{ID: r.ID, Name: r.Name, AdminGroup: true}}) {
		t.Errorf("L dans R : %+v, %v", ms, err)
	}
	ms, err = d.GroupMemberships(g, l2.Name)
	if err != nil || len(ms) != 2 || ms[0].Name != l.Name || ms[0].Via != "" || ms[1].Name != "support@exemple.test" ||
		ms[1].Via != l.Name || !ms[1].AdminGroup {
		t.Errorf("L2 dans L dans R : %+v, %v", ms, err)
	}
	ms, err = d.GroupMemberships(del, "ventes@filiale.test")
	if err != nil || len(ms) != 1 || ms[0].AdminGroup || !ms[0].Unsure {
		t.Errorf("rôle illisible du délégué : %+v, %v", ms, err)
	}

	// Which addresses are lists: by address or alias; what the administrator may not list is not.
	if err := d.AddGroupAlias(g, l.ID, "team@exemple.test"); err != nil {
		t.Fatal(err)
	}
	if got, _ := d.GroupsAmong(g, []string{"Team@exemple.test", "louis.moreau@exemple.test", "ventes@filiale.test"}); !slices.Equal(got, []string{"Team@exemple.test", "ventes@filiale.test"}) {
		t.Errorf("listes parmi les adresses : %v", got)
	}
	if got, _ := d.GroupsAmong(del, []string{"team@exemple.test", "ventes@filiale.test"}); !slices.Equal(got, []string{"ventes@filiale.test"}) {
		t.Errorf("listes parmi les adresses, délégué : %v", got)
	}

	// Settings: the delegated administrator sets setDomainAdminDistributionListAttrs only.
	if x, err := d.ModifyGroup(del, f.ID, admin.Attrs{"displayName": {"Ventes"}, "zimbraMailStatus": {"disabled"}}); err != nil ||
		x.Attrs.Get("displayName") != "Ventes" || x.Attrs.Get("zimbraMailStatus") != "disabled" {
		t.Errorf("réglages du délégué : %+v, %v", x, err)
	}
	for _, a := range []string{"zimbraIsAdminGroup", "zimbraDistributionListSubscriptionPolicy"} {
		if _, err := d.ModifyGroup(del, f.ID, admin.Attrs{a: {"TRUE"}}); !refusal(err) {
			t.Errorf("%s par le délégué : %v", a, err)
		}
	}
	if _, err := d.ModifyGroup(g, l.ID, admin.Attrs{"zimbraDistributionListSubscriptionPolicy": {"MAYBE"}}); !errors.As(err, &invalid) {
		t.Errorf("valeur refusée : %v", err)
	}
	if x, err := d.ModifyGroup(g, l.ID, admin.Attrs{"displayName": {""}}); err != nil || x.Attrs["displayName"] != nil {
		t.Errorf("valeur vide : %+v, %v", x, err)
	}
	if _, err := d.ModifyGroup(del, l.ID, admin.Attrs{"displayName": {"x"}}); !refusal(err) {
		t.Errorf("liste d'un autre domaine : %v", err)
	}

	// An alias taken, by an account or a list, is refused.
	for _, a := range []string{"louis.moreau@exemple.test", "team@exemple.test", "sous@exemple.test"} {
		if err := d.AddGroupAlias(g, l2.ID, a); !errors.Is(err, admin.ErrExists) {
			t.Errorf("alias %s pris : %v", a, err)
		}
	}

	// Rename: the id, the members and the aliases stay; the role's members follow; to another domain,
	// the aliases go along; an address taken is refused; the delegated administrator stays in its domain.
	if _, err := d.RenameGroup(g, l.ID, "louis.moreau@exemple.test"); !errors.Is(err, admin.ErrExists) {
		t.Errorf("adresse prise : %v", err)
	}
	if _, err := d.RenameGroup(del, f.ID, "ventes@exemple.test"); !refusal(err) {
		t.Errorf("délégué vers un autre domaine : %v", err)
	}
	r, err := d.RenameGroup(g, l.ID, "equipe@filiale.test")
	if err != nil || r.ID != l.ID || r.Name != "equipe@filiale.test" || !slices.Equal(r.Aliases(), []string{"team@filiale.test"}) {
		t.Fatalf("renommer : %+v, %v", r, err)
	}
	if x, err := d.GroupMembers(g, "equipe@filiale.test", 0, 0); err != nil || x.Total != 4 {
		t.Errorf("membres après renommage : %+v, %v", x, err)
	}
	if _, err := d.GroupMembers(g, "equipe@exemple.test", 0, 0); !errors.Is(err, admin.ErrNotFound) {
		t.Errorf("l'ancienne adresse n'est pas gardée : %v", err)
	}
	if s := d.groups["support@exemple.test"]; !slices.Contains(s.Members, "equipe@filiale.test") || slices.Contains(s.Members, "equipe@exemple.test") {
		t.Errorf("membres du rôle : %v", s.Members)
	}
	if ms, _ := d.GroupMemberships(g, l2.Name); len(ms) != 2 || ms[1].Via != "equipe@filiale.test" {
		t.Errorf("via après renommage : %+v", ms)
	}

	// Rights on a list: the delegated administrator's in its domain, nothing elsewhere.
	if rg, err := d.Rights(del, admin.TargetDL, "ventes@filiale.test"); err != nil || !rg.Known || !rg.Can("renameDistributionList") ||
		!rg.CanSet("zimbraMailStatus") || rg.CanSet("zimbraIsAdminGroup") || rg.Can("ownDistList") {
		t.Errorf("droits du délégué : %+v, %v", rg, err)
	}
	if rg, err := d.Rights(del, admin.TargetDL, "sous@exemple.test"); err != nil || rg.Can("getDistributionList") {
		t.Errorf("droits ailleurs : %+v, %v", rg, err)
	}
}

// The owners: ownDistList, a user right, goes to an ordinary account or a list, on the list as
// target; canDelegate keeps it to administrators; a delegated administrator may not grant it.
func TestDemoListOwners(t *testing.T) {
	d := New(time.Now())
	g := signedIn(t, d, "admin@exemple.test")
	del := signedIn(t, d, "domaine@filiale.test")
	for _, n := range []string{"equipe@exemple.test", "sous@exemple.test"} {
		if _, err := d.CreateGroup(g, n, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.CreateGroup(del, "ventes@filiale.test", nil); err != nil {
		t.Fatal(err)
	}
	own := func(typ, who string) admin.Grant {
		return admin.Grant{TargetType: admin.TargetDL, Target: "equipe@exemple.test", GranteeType: typ, Grantee: who, Right: "ownDistList"}
	}
	for _, gr := range []admin.Grant{own(admin.GranteeAccount, "louis.moreau@exemple.test"), own(admin.GranteeGroup, "sous@exemple.test")} {
		if err := d.GrantRight(g, gr); err != nil {
			t.Fatalf("%s : %v", gr.Grantee, err)
		}
	}
	if x, err := d.GroupMembers(g, "equipe@exemple.test", 0, 0); err != nil || len(x.Owners) != 2 {
		t.Fatalf("propriétaires : %+v, %v", x, err)
	}
	gr := own(admin.GranteeAccount, "louis.moreau@exemple.test")
	gr.CanDelegate = true
	if err := d.GrantRight(g, gr); err == nil {
		t.Error("canDelegate à un compte ordinaire")
	}
	if err := d.GrantRight(g, own(admin.GranteeAccount, "absent@exemple.test")); err == nil {
		t.Error("un compte absent")
	}
	gr = own(admin.GranteeAccount, "louis.moreau@exemple.test")
	gr.Target = "absente@exemple.test"
	if err := d.GrantRight(g, gr); !errors.Is(err, admin.ErrNotFound) {
		t.Errorf("une liste absente : %v", err)
	}
	gr = own(admin.GranteeAccount, "domaine@filiale.test")
	gr.Target = "ventes@filiale.test"
	if err := d.GrantRight(del, gr); !refusal(err) {
		t.Errorf("le délégué : %v", err)
	}
	if err := d.RevokeRight(g, own(admin.GranteeAccount, "louis.moreau@exemple.test")); err != nil {
		t.Fatal(err)
	}
	if x, _ := d.GroupMembers(g, "equipe@exemple.test", 0, 0); len(x.Owners) != 1 || x.Owners[0].Type != admin.GranteeGroup {
		t.Errorf("après le retrait : %+v", x.Owners)
	}
}

// Who may write to a list: sendToDistList is a user right, granted on a list, a domain or the
// global configuration, to any grantee type; all and pub carry no name, and the server's fixed ids. A
// delegated administrator reads the grants of the lists of its domains, not the global ones, and may
// not grant; a revocation needs the same deny.
func TestDemoListSenders(t *testing.T) {
	d := New(time.Now())
	g := signedIn(t, d, "admin@exemple.test")
	del := signedIn(t, d, "domaine@filiale.test")
	for _, n := range []string{"equipe@exemple.test", "ventes@filiale.test"} {
		if _, err := d.CreateGroup(g, n, nil); err != nil {
			t.Fatal(err)
		}
	}
	send := func(targetType, target, typ, who string, deny bool) admin.Grant {
		return admin.Grant{TargetType: targetType, Target: target, GranteeType: typ, Grantee: who, Right: "sendToDistList", Deny: deny}
	}
	const list = "equipe@exemple.test"
	for _, gr := range []admin.Grant{
		send(admin.TargetDL, list, admin.GranteeAccount, "louis.moreau@exemple.test", false),
		send(admin.TargetDL, list, admin.GranteeGroup, list, false),
		send(admin.TargetDL, list, admin.GranteeDomain, "filiale.test", false),
		send(admin.TargetDL, list, admin.GranteeAll, "", false),
		send(admin.TargetDL, list, admin.GranteePublic, "", true),
		send(admin.TargetDL, list, admin.GranteeExtDomain, "partenaire.example", false),
		send(admin.TargetDL, list, admin.GranteeEmail, "ami@partenaire.example", true),
		send(admin.TargetDomain, "exemple.test", admin.GranteeDomain, "exemple.test", false),
		send(admin.TargetGlobal, "", admin.GranteeAll, "", false),
	} {
		if err := d.GrantRight(g, gr); err != nil {
			t.Fatalf("%s %s %q : %v", gr.TargetType, gr.GranteeType, gr.Grantee, err)
		}
	}
	got, err := d.Grants(g, admin.TargetDL, list)
	if err != nil || len(got) != 7 {
		t.Fatalf("Grants de la liste : %+v, %v", got, err)
	}
	ids := map[string]string{}
	for _, x := range got {
		ids[x.GranteeType] = x.GranteeID
		if x.Deny != (x.GranteeType == admin.GranteePublic || x.GranteeType == admin.GranteeEmail) {
			t.Errorf("deny de %s : %v", x.GranteeType, x.Deny)
		}
		if (x.GranteeType == admin.GranteeAll || x.GranteeType == admin.GranteePublic) != (x.Grantee == "") {
			t.Errorf("nom de %s : %q", x.GranteeType, x.Grantee)
		}
	}
	if ids[admin.GranteeAll] != "00000000-0000-0000-0000-000000000000" || ids[admin.GranteePublic] != "99999999-9999-9999-9999-999999999999" ||
		ids[admin.GranteeDomain] == "" || ids[admin.GranteeDomain] == "filiale.test" || ids[admin.GranteeEmail] != "ami@partenaire.example" {
		t.Errorf("identifiants : %v", ids)
	}
	if x, err := d.Grants(g, admin.TargetDomain, "exemple.test"); err != nil ||
		!slices.ContainsFunc(x, func(y admin.Grant) bool { return y.Right == "sendToDistList" && y.GranteeType == admin.GranteeDomain }) {
		t.Errorf("Grants du domaine : %+v, %v", x, err)
	}
	if x, err := d.Grants(g, admin.TargetGlobal, ""); err != nil ||
		!slices.ContainsFunc(x, func(y admin.Grant) bool { return y.Right == "sendToDistList" && y.GranteeType == admin.GranteeAll }) {
		t.Errorf("Grants du global : %+v, %v", x, err)
	}
	for _, gr := range []admin.Grant{
		send(admin.TargetDL, list, admin.GranteeDomain, "absent.test", false),
		send(admin.TargetDL, list, admin.GranteeExtDomain, "", false),
		send(admin.TargetDL, list, admin.GranteeEmail, "", false),
		send(admin.TargetDL, list, admin.GranteeAccount, "absent@exemple.test", false),
	} {
		if err := d.GrantRight(g, gr); err == nil {
			t.Errorf("accordé à %s %q", gr.GranteeType, gr.Grantee)
		}
	}
	gr := send(admin.TargetDL, list, admin.GranteeAll, "", false)
	gr.CanDelegate = true
	if err := d.GrantRight(g, gr); err == nil {
		t.Error("canDelegate à tous")
	}
	if x, err := d.Grants(del, admin.TargetDL, "ventes@filiale.test"); err != nil || len(x) != 0 {
		t.Errorf("le délégué, sa liste : %+v, %v", x, err)
	}
	if _, err := d.Grants(del, admin.TargetDL, list); !refusal(err) {
		t.Errorf("le délégué, une liste d'un autre domaine : %v", err)
	}
	if _, err := d.Grants(del, admin.TargetGlobal, ""); !refusal(err) {
		t.Errorf("le délégué, le global : %v", err)
	}
	if err := d.GrantRight(del, send(admin.TargetDL, "ventes@filiale.test", admin.GranteeAll, "", false)); !refusal(err) {
		t.Errorf("le délégué accorde : %v", err)
	}
	if err := d.RevokeRight(g, send(admin.TargetDL, list, admin.GranteePublic, "", false)); !errors.Is(err, admin.ErrNotFound) {
		t.Errorf("retrait sans le refus : %v", err)
	}
	if err := d.RevokeRight(g, send(admin.TargetDL, list, admin.GranteePublic, "", true)); err != nil {
		t.Errorf("retrait du refus : %v", err)
	}
	if x, _ := d.Grants(g, admin.TargetDL, list); len(x) != 6 {
		t.Errorf("après le retrait : %+v", x)
	}
}
