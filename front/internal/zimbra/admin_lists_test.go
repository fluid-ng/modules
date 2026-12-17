// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// The requests of the lists, as the handlers of zm-mailbox read them (service/admin:
// SearchDirectory, GetDistributionList, GetDistributionListMembership, ModifyDistributionList,
// AddDistributionListAlias, RenameDistributionList), and their answers read back.
func TestAdminListsShape(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"SearchDirectory": `{"dl":[{"name":"equipe@c.test","id":"g1","dynamic":false,"a":[{"n":"displayName","_content":"Équipe"}]},` +
			`{"name":"tous@c.test","id":"g2","dynamic":true,"a":[{"n":"zimbraIsAdminGroup","pd":true}]}],"more":true,"searchTotal":7}`,
	})
	ctx := admin.WithToken(context.Background(), "jeton")
	p, err := s.Groups(ctx, "c.test", "équ*", 50, 50)
	if err != nil {
		t.Fatal(err)
	}
	b := f.got["SearchDirectory"]
	if b["domain"] != "c.test" || b["types"] != "distributionlists,dynamicgroups" || b["offset"] != float64(50) ||
		b["limit"] != float64(50) || b["sortBy"] != "name" || b["sortAscending"] != true {
		t.Errorf("SearchDirectory, corps %v", b)
	}
	if q, _ := b["query"].(string); !strings.Contains(q, `(uid=*équ\2a*)`) {
		t.Errorf("filtre non échappé : %q", q)
	}
	if !strings.Contains(b["attrs"].(string), "zimbraIsAdminGroup") {
		t.Errorf("attrs sans zimbraIsAdminGroup : %v", b["attrs"])
	}
	if p.Total != 7 || !p.More || len(p.Groups) != 2 || p.Groups[0].Attrs.Get("displayName") != "Équipe" ||
		!p.Groups[1].Dynamic || !slices.Contains(p.Groups[1].Denied, "zimbraIsAdminGroup") {
		t.Errorf("page %+v", p)
	}
	if _, err := s.Groups(ctx, "c.test", " ", 0, 50); err != nil || f.got["SearchDirectory"]["query"] != nil {
		t.Errorf("sans recherche : %v, corps %v", err, f.got["SearchDirectory"])
	}

	// One page of members, the total and more beside, the owners in the list.
	f.answers["GetDistributionList"] = `{"dl":[{"name":"equipe@c.test","id":"g1","dynamic":false,` +
		`"a":[{"n":"zimbraMailAlias","_content":"team@c.test"}],"dlm":[{"_content":"b@c.test"},{"_content":"c@c.test"}],` +
		`"owners":[{"owner":[{"type":"usr","id":"u1","name":"chef@c.test"},{"type":"grp","id":"g9","name":"chefs@c.test"}]}]}],` +
		`"more":true,"total":102}`
	g, err := s.GroupMembers(ctx, "equipe@c.test", 100, 100)
	if err != nil {
		t.Fatal(err)
	}
	b = f.got["GetDistributionList"]
	if dl, _ := b["dl"].(map[string]any); dl["by"] != "name" || dl["_content"] != "equipe@c.test" ||
		b["offset"] != float64(100) || b["limit"] != float64(100) || b["sortAscending"] != true {
		t.Errorf("GetDistributionList, corps %v", b)
	}
	want := []admin.Owner{{Type: "usr", ID: "u1", Name: "chef@c.test"}, {Type: "grp", ID: "g9", Name: "chefs@c.test"}}
	if g.ID != "g1" || g.Total != 102 || !g.More || g.Hidden || !slices.Equal(g.Members, []string{"b@c.test", "c@c.test"}) ||
		!slices.Equal(g.Owners, want) {
		t.Errorf("liste %+v", g)
	}
	// Without the right to read the members, no total: hidden.
	f.answers["GetDistributionList"] = `{"dl":[{"name":"equipe@c.test","id":"g1"}]}`
	if g, err := s.GroupMembers(ctx, "equipe@c.test", 0, 100); err != nil || !g.Hidden || g.More {
		t.Errorf("membres cachés : %+v, %v", g, err)
	}
	f.answers["GetDistributionList"] = "FAULT service.INVALID_REQUEST invalid request: offset 200 greater than size 102"
	var invalid *admin.Invalid
	if _, err := s.GroupMembers(ctx, "equipe@c.test", 200, 100); !errors.As(err, &invalid) {
		t.Errorf("offset trop loin : %v", err)
	}
	f.answers["GetDistributionList"] = "FAULT service.PERM_DENIED permission denied: can not access distribution list x@autre.test"
	var refused *admin.Refused
	if _, err := s.GroupMembers(ctx, "x@autre.test", 0, 1); !errors.As(err, &refused) {
		t.Errorf("moisson : %v", err)
	}

	// The groups above a list: the membership, then one search by id for zimbraIsAdminGroup.
	f.answers["GetDistributionListMembership"] = `{"dl":[{"name":"role@c.test","id":"r1"},{"name":"haut@c.test","id":"r2","via":"role@c.test"},` +
		`{"name":"cache@c.test","id":"r3"},{"name":"autre@c.test","id":"r4"}]}`
	f.answers["SearchDirectory"] = `{"dl":[{"name":"role@c.test","id":"r1","a":[{"n":"zimbraIsAdminGroup","_content":"TRUE"}]},` +
		`{"name":"haut@c.test","id":"r2"},{"name":"cache@c.test","id":"r3","a":[{"n":"zimbraIsAdminGroup","pd":true}]}]}`
	ms, err := s.GroupMemberships(ctx, "equipe@c.test")
	if err != nil {
		t.Fatal(err)
	}
	if dl, _ := f.got["GetDistributionListMembership"]["dl"].(map[string]any); dl["by"] != "name" || dl["_content"] != "equipe@c.test" {
		t.Errorf("GetDistributionListMembership, corps %v", f.got["GetDistributionListMembership"])
	}
	b = f.got["SearchDirectory"]
	if b["query"] != "(|(zimbraId=r1)(zimbraId=r2)(zimbraId=r3)(zimbraId=r4))" || b["types"] != "distributionlists,dynamicgroups" ||
		b["attrs"] != "zimbraIsAdminGroup" || b["limit"] != float64(4) {
		t.Errorf("recherche des rôles, corps %v", b)
	}
	wantM := []admin.Membership{{ID: "r1", Name: "role@c.test", AdminGroup: true}, {ID: "r2", Name: "haut@c.test", Via: "role@c.test"},
		{ID: "r3", Name: "cache@c.test", Unsure: true}, {ID: "r4", Name: "autre@c.test", Unsure: true}}
	if !slices.Equal(ms, wantM) {
		t.Errorf("appartenances %+v", ms)
	}
	// In no group: no search.
	f.answers["GetDistributionListMembership"] = `{}`
	n := len(f.calls["SearchDirectory"])
	if ms, err := s.GroupMemberships(ctx, "equipe@c.test"); err != nil || len(ms) != 0 || len(f.calls["SearchDirectory"]) != n {
		t.Errorf("sans groupe : %v, %v", ms, err)
	}

	// Which addresses are groups, by address or alias, in one search; the addresses escaped.
	f.answers["SearchDirectory"] = `{"dl":[{"name":"equipe@c.test","id":"g1","a":[{"n":"mail","_content":"equipe@c.test"},` +
		`{"n":"zimbraMailAlias","_content":"team@c.test"}]}]}`
	got, err := s.GroupsAmong(ctx, []string{"a@c.test", "Team@c.test", "x*(y)@c.test"})
	if err != nil || !slices.Equal(got, []string{"Team@c.test"}) {
		t.Errorf("GroupsAmong : %v, %v", got, err)
	}
	b = f.got["SearchDirectory"]
	if b["query"] != `(|(mail=a@c.test)(zimbraMailAlias=a@c.test)(mail=team@c.test)(zimbraMailAlias=team@c.test)`+
		`(mail=x\2a\28y\29@c.test)(zimbraMailAlias=x\2a\28y\29@c.test))` || b["types"] != "distributionlists,dynamicgroups" || b["domain"] != nil {
		t.Errorf("GroupsAmong, corps %v", b)
	}
	n = len(f.calls["SearchDirectory"])
	if got, err := s.GroupsAmong(ctx, nil); err != nil || got != nil || len(f.calls["SearchDirectory"]) != n {
		t.Errorf("sans adresse : %v, %v", got, err)
	}

	// Settings, alias, rename: by id; the group read again in the answer.
	f.answers["ModifyDistributionList"] = `{"dl":[{"name":"equipe@c.test","id":"g1","a":[{"n":"zimbraMailStatus","_content":"disabled"}]}]}`
	f.answers["AddDistributionListAlias"] = `{}`
	f.answers["RenameDistributionList"] = `{"dl":[{"name":"neuf@c.test","id":"g1"}]}`
	g, err = s.ModifyGroup(ctx, "g1", admin.Attrs{"zimbraMailStatus": {"disabled"}})
	if err != nil || g.Attrs.Get("zimbraMailStatus") != "disabled" {
		t.Errorf("ModifyGroup : %+v, %v", g, err)
	}
	if b := f.got["ModifyDistributionList"]; b["id"] != "g1" || len(b["a"].([]any)) != 1 {
		t.Errorf("ModifyDistributionList, corps %v", b)
	}
	if err := s.AddGroupAlias(ctx, "g1", "team@c.test"); err != nil {
		t.Error(err)
	}
	if b := f.got["AddDistributionListAlias"]; b["id"] != "g1" || b["alias"] != "team@c.test" {
		t.Errorf("AddDistributionListAlias, corps %v", b)
	}
	g, err = s.RenameGroup(ctx, "g1", "neuf@c.test")
	if err != nil || g.ID != "g1" || g.Name != "neuf@c.test" {
		t.Errorf("RenameGroup : %+v, %v", g, err)
	}
	if b := f.got["RenameDistributionList"]; b["id"] != "g1" || b["newName"] != "neuf@c.test" {
		t.Errorf("RenameDistributionList, corps %v", b)
	}
	f.answers["AddDistributionListAlias"] = "FAULT account.ALIAS_EXISTS email address already exists: team@c.test"
	f.answers["RenameDistributionList"] = "FAULT account.DISTRIBUTION_LIST_EXISTS email address already exists: neuf@c.test"
	if err := s.AddGroupAlias(ctx, "g1", "team@c.test"); !errors.Is(err, admin.ErrExists) {
		t.Errorf("alias pris : %v", err)
	}
	if _, err := s.RenameGroup(ctx, "g1", "neuf@c.test"); !errors.Is(err, admin.ErrExists) {
		t.Errorf("adresse prise : %v", err)
	}
}

// An owner: GrantRight on the list, ownDistList, to an account, without modifier.
func TestAdminListOwnerGrant(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{"GrantRight": `{}`})
	ctx := admin.WithToken(context.Background(), "jeton")
	err := s.GrantRight(ctx, admin.Grant{TargetType: admin.TargetDL, Target: "equipe@c.test", GranteeType: admin.GranteeAccount,
		Grantee: "louis@c.test", Right: "ownDistList"})
	if err != nil {
		t.Fatal(err)
	}
	b := f.got["GrantRight"]
	tg, _ := b["target"].(map[string]any)
	ge, _ := b["grantee"].(map[string]any)
	rt, _ := b["right"].(map[string]any)
	if tg["type"] != "dl" || tg["by"] != "name" || tg["_content"] != "equipe@c.test" || ge["type"] != "usr" ||
		ge["_content"] != "louis@c.test" || rt["_content"] != "ownDistList" || len(rt) != 1 {
		t.Errorf("GrantRight, corps %v", b)
	}
}

// Who may write to a list: sendToDistList, granted on the list to any grantee type. all and pub
// go without a name, which the server ignores (RightCommand.grantRight), even when one is given; the
// others go by name. A refusal is deny, sent to revoke as to grant.
func TestAdminListSenderGrantShape(t *testing.T) {
	ctx := admin.WithToken(context.Background(), "jeton")
	for _, c := range []struct {
		typ, who, want string
		deny           bool
	}{
		{admin.GranteeAccount, "louis@c.test", `{"_content":"louis@c.test","by":"name","type":"usr"}`, false},
		{admin.GranteeGroup, "equipe@c.test", `{"_content":"equipe@c.test","by":"name","type":"grp"}`, false},
		{admin.GranteeDomain, "c.test", `{"_content":"c.test","by":"name","type":"dom"}`, false},
		{admin.GranteeAll, "", `{"type":"all"}`, false},
		{admin.GranteeAll, "tous", `{"type":"all"}`, false},
		{admin.GranteePublic, "", `{"type":"pub"}`, true},
		{admin.GranteeExtDomain, "partenaire.example", `{"_content":"partenaire.example","by":"name","type":"edom"}`, false},
		{admin.GranteeEmail, "ami@partenaire.example", `{"_content":"ami@partenaire.example","by":"name","type":"email"}`, true},
	} {
		f, s := newFakeAdmin(t, map[string]string{"GrantRight": `{}`, "RevokeRight": `{}`})
		g := admin.Grant{TargetType: admin.TargetDL, Target: "equipe@c.test", GranteeType: c.typ, Grantee: c.who,
			Right: "sendToDistList", Deny: c.deny}
		if err := s.GrantRight(ctx, g); err != nil {
			t.Fatal(err)
		}
		if err := s.RevokeRight(ctx, g); err != nil {
			t.Fatal(err)
		}
		for _, op := range []string{"GrantRight", "RevokeRight"} {
			ge, _ := json.Marshal(f.got[op]["grantee"])
			rt, _ := f.got[op]["right"].(map[string]any)
			if string(ge) != c.want || rt["_content"] != "sendToDistList" || (rt["deny"] == "1") != c.deny {
				t.Errorf("%s, %s %q : grantee %s, right %v", op, c.typ, c.who, ge, rt)
			}
		}
	}
}

// The grants of sendToDistList as GetGrants gives them: the type as the server writes it, a domain by
// its name, all and pub without one (ZimbraACE.getGranteeDisplayName), deny kept.
func TestAdminListSenderGrantsRead(t *testing.T) {
	_, s := newFakeAdmin(t, map[string]string{"GetGrants": `{"grant":[
		{"target":[{"type":"dl","id":"g1","name":"equipe@c.test"}],"grantee":[{"type":"all","id":"00000000-0000-0000-0000-000000000000"}],
		 "right":[{"deny":false,"canDelegate":false,"_content":"sendToDistList"}]},
		{"target":[{"type":"dl","id":"g1","name":"equipe@c.test"}],"grantee":[{"type":"dom","id":"d1","name":"c.test"}],
		 "right":[{"deny":false,"canDelegate":false,"_content":"sendToDistList"}]},
		{"target":[{"type":"dl","id":"g1","name":"equipe@c.test"}],"grantee":[{"type":"email","id":"ami@p.example","name":"ami@p.example"}],
		 "right":[{"deny":true,"canDelegate":false,"_content":"sendToDistList"}]},
		{"target":[{"type":"dl","id":"g1","name":"equipe@c.test"}],"grantee":[{"type":"email","id":"autre@p.example"}],
		 "right":[{"deny":false,"canDelegate":false,"_content":"sendToDistList"}]}]}`})
	got, err := s.Grants(admin.WithToken(context.Background(), "j"), admin.TargetDL, "equipe@c.test")
	if err != nil {
		t.Fatal(err)
	}
	want := []admin.Grant{
		{TargetType: "dl", Target: "equipe@c.test", GranteeType: "all", GranteeID: "00000000-0000-0000-0000-000000000000", Right: "sendToDistList"},
		{TargetType: "dl", Target: "equipe@c.test", GranteeType: "dom", Grantee: "c.test", GranteeID: "d1", Right: "sendToDistList"},
		{TargetType: "dl", Target: "equipe@c.test", GranteeType: "email", Grantee: "ami@p.example", GranteeID: "ami@p.example",
			Right: "sendToDistList", Deny: true},
		// A real server gives an address no name: it is in the identifier.
		{TargetType: "dl", Target: "equipe@c.test", GranteeType: "email", Grantee: "autre@p.example", GranteeID: "autre@p.example",
			Right: "sendToDistList"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("Grants = %+v", got)
	}
}
