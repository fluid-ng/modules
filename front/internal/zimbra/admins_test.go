// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// The response bodies below follow the handlers of zm-mailbox 10.1.19 (service/admin):
// SearchDirectory and GetDistributionList encode a group as a dl element, GetDistributionList adds its
// members (dlm) with more and total, GetAccountMembership adds via and zimbraIsAdminGroup.

func TestAdminAdminsShape(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"SearchDirectory": `{"more":false,"searchTotal":2,"account":[
			{"name":"admin@f.test","id":"u1","a":[{"n":"zimbraIsAdminAccount","_content":"TRUE"}]},
			{"name":"d@f.test","id":"u2","a":[{"n":"zimbraIsDelegatedAdminAccount","_content":"TRUE"},
				{"n":"zimbraFeatureTwoFactorAuthRequired","_content":"TRUE"}]}]}`,
	})
	got, err := s.Admins(admin.WithToken(context.Background(), "j"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].Name != "d@f.test" || got[1].ID != "u2" || !got[1].Attrs.Bool("zimbraFeatureTwoFactorAuthRequired") {
		t.Errorf("admins = %+v", got)
	}
	req := f.got["SearchDirectory"]
	if req["query"] != "(|(zimbraIsAdminAccount=TRUE)(zimbraIsDelegatedAdminAccount=TRUE))" || req["types"] != "accounts" {
		t.Errorf("requête = %v", req)
	}
	// The second factor is often required by the class of service: the search applies it.
	if req["applyCos"] != true {
		t.Errorf("applyCos = %v", req["applyCos"])
	}
}

func TestAdminGroupsShape(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"SearchDirectory": `{"dl":[
			{"name":"support@f.test","id":"g1","dynamic":false,"a":[{"n":"zimbraIsAdminGroup","_content":"TRUE"},{"n":"displayName","_content":"Assistance"}]},
			{"name":"supervision@f.test","id":"g2","dynamic":true,"a":[{"n":"zimbraIsAdminGroup","_content":"TRUE"}]}]}`,
	})
	got, err := s.AdminGroups(admin.WithToken(context.Background(), "j"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !got[0].AdminGroup() || got[0].Dynamic || got[0].Attrs.Get("displayName") != "Assistance" || !got[1].Dynamic {
		t.Errorf("rôles = %+v", got)
	}
	req := f.got["SearchDirectory"]
	if req["query"] != "(zimbraIsAdminGroup=TRUE)" || req["types"] != "distributionlists,dynamicgroups" {
		t.Errorf("requête = %v", req)
	}
}

func TestAdminGroupMembers(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"GetDistributionList": `{"more":false,"total":2,"dl":[{"name":"support@f.test","id":"g1","dynamic":false,
			"dlm":[{"_content":"a@f.test"},{"_content":"b@f.test"}],"a":[{"n":"zimbraIsAdminGroup","_content":"TRUE"}]}]}`,
	})
	ctx := admin.WithToken(context.Background(), "j")
	g, err := s.Group(ctx, "support@f.test")
	if err != nil {
		t.Fatal(err)
	}
	if g.Name != "support@f.test" || g.ID != "g1" || !slices.Equal(g.Members, []string{"a@f.test", "b@f.test"}) || g.Total != 2 || g.Hidden {
		t.Errorf("groupe = %+v", g)
	}
	dl, _ := f.got["GetDistributionList"]["dl"].(map[string]any)
	if dl["by"] != "name" || dl["_content"] != "support@f.test" {
		t.Errorf("dl = %v", dl)
	}
	// Without the right to read the members, the server sends neither them nor their total.
	f.answers["GetDistributionList"] = `{"dl":[{"name":"support@f.test","id":"g1","a":[{"n":"zimbraIsAdminGroup","_content":"TRUE"}]}]}`
	if g, err = s.Group(ctx, "support@f.test"); err != nil || !g.Hidden || len(g.Members) != 0 {
		t.Errorf("membres cachés = %+v, %v", g, err)
	}
	f.answers["GetDistributionList"] = "FAULT account.NO_SUCH_DISTRIBUTION_LIST no such distribution list: x@f.test"
	if _, err := s.Group(ctx, "x@f.test"); !errors.Is(err, admin.ErrNotFound) {
		t.Errorf("groupe absent = %v", err)
	}
}

func TestAdminMemberships(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"GetAccountMembership": `{"dl":[
			{"name":"support@f.test","id":"g1","dynamic":false,"a":[{"n":"zimbraIsAdminGroup","_content":"TRUE"}]},
			{"name":"tous@f.test","id":"g2","dynamic":false},
			{"name":"chefs@f.test","id":"g3","dynamic":false,"via":"tous@f.test","a":[{"n":"zimbraIsAdminGroup","_content":"FALSE"}]}]}`,
	})
	got, err := s.Memberships(admin.WithToken(context.Background(), "j"), "a@f.test")
	if err != nil {
		t.Fatal(err)
	}
	want := []admin.Membership{{ID: "g1", Name: "support@f.test", AdminGroup: true}, {ID: "g2", Name: "tous@f.test"},
		{ID: "g3", Name: "chefs@f.test", Via: "tous@f.test"}}
	if !slices.Equal(got, want) {
		t.Errorf("appartenances = %+v", got)
	}
	acct, _ := f.got["GetAccountMembership"]["account"].(map[string]any)
	if acct["by"] != "name" || acct["_content"] != "a@f.test" {
		t.Errorf("account = %v", acct)
	}
}

// GetGrants by grantee: all is read as a required boolean by the handler (getAttributeBool without a
// default), and each grant names its own target; the global grant's is globalacltarget.
func TestAdminGranteeGrants(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"GetGrants": `{"grant":[
			{"target":[{"type":"global","id":"x","name":"globalacltarget"}],"grantee":[{"type":"usr","id":"u2","name":"d@f.test"}],
			 "right":[{"deny":false,"canDelegate":false,"_content":"domainAdminZimletRights"}]},
			{"target":[{"type":"domain","id":"d1","name":"f.test"}],"grantee":[{"type":"grp","id":"g1","name":"support@f.test"}],
			 "right":[{"deny":false,"canDelegate":false,"_content":"setAccountPassword"}]}]}`,
	})
	ctx := admin.WithToken(context.Background(), "j")
	got, err := s.GranteeGrants(ctx, admin.GranteeAccount, "d@f.test", true)
	if err != nil {
		t.Fatal(err)
	}
	// Sorted, as Grants: the domain before global.
	want := []admin.Grant{
		{TargetType: "domain", Target: "f.test", GranteeType: "grp", Grantee: "support@f.test", GranteeID: "g1", Right: "setAccountPassword"},
		{TargetType: "global", GranteeType: "usr", Grantee: "d@f.test", GranteeID: "u2", Right: "domainAdminZimletRights"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("grants = %+v", got)
	}
	delete(f.got["GetGrants"], "_jsns")
	b, _ := json.Marshal(f.got["GetGrants"])
	if got := string(b); got != `{"grantee":{"_content":"d@f.test","all":"1","by":"name","type":"usr"}}` {
		t.Errorf("GetGrants = %s", got)
	}
	if _, err := s.GranteeGrants(ctx, admin.GranteeGroup, "support@f.test", false); err != nil {
		t.Fatal(err)
	}
	if g, _ := f.got["GetGrants"]["grantee"].(map[string]any); g["all"] != "0" || g["type"] != "grp" {
		t.Errorf("grantee = %v", g)
	}
}

// GetAllRights: the response of RightCommand.rightToXML in its JSON form, the description an element
// of its own. Sorted by name, the description on one line, an element without a name left out. The
// request asks the administration rights of one target type.
func TestAdminRightCatalog(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"GetAllRights": `{"right":[
			{"name":"setAccountPassword","type":"preset","targetType":"account","rightClass":"ADMIN",
			 "desc":[{"_content":"set account password"}]},
			{"name":"domainAdminRights","type":"combo","targetType":"account,calresource,dl,domain","rightClass":"ADMIN",
			 "desc":[{"_content":"  domain admin\n   rights "}]},
			{"type":"preset","desc":[{"_content":"sans nom"}]},
			{"name":"createAccount","type":"preset","targetType":"domain","rightClass":"ADMIN","desc":"create account"}]}`,
	})
	got, err := s.RightCatalog(admin.WithToken(context.Background(), "j"), admin.TargetDomain)
	if err != nil {
		t.Fatal(err)
	}
	want := []admin.RightInfo{
		{Name: "createAccount", Type: "preset", TargetType: "domain", Desc: "create account"},
		{Name: "domainAdminRights", Type: "combo", TargetType: "account,calresource,dl,domain", Desc: "domain admin rights"},
		{Name: "setAccountPassword", Type: "preset", TargetType: "account", Desc: "set account password"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("catalogue = %+v", got)
	}
	delete(f.got["GetAllRights"], "_jsns")
	b, _ := json.Marshal(f.got["GetAllRights"])
	if got := string(b); got != `{"rightClass":"ADMIN","targetType":"domain"}` {
		t.Errorf("GetAllRights = %s", got)
	}
}

func TestAdminEffectiveRightsOf(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"GetEffectiveRights": `{"grantee":{"id":"u2","name":"d@f.test"},"target":{"type":"domain","id":"d1","name":"f.test",
			"right":[{"n":"createAccount"}],"setAttrs":[{"a":[{"n":"description"}]}],"getAttrs":[{"all":true}]}}`,
	})
	rg, err := s.EffectiveRightsOf(admin.WithToken(context.Background(), "j"), "d@f.test", admin.TargetDomain, "f.test")
	if err != nil {
		t.Fatal(err)
	}
	if !rg.Known || !rg.Can("createAccount") || rg.Can("deleteAccount") || !rg.CanSet("description") || rg.CanSet("zimbraDomainStatus") {
		t.Errorf("droits = %+v", rg)
	}
	delete(f.got["GetEffectiveRights"], "_jsns")
	b, _ := json.Marshal(f.got["GetEffectiveRights"])
	if got := string(b); got != `{"expandAllAttrs":"setAttrs","grantee":{"_content":"d@f.test","by":"name","type":"usr"},"target":{"_content":"f.test","by":"name","type":"domain"}}` {
		t.Errorf("GetEffectiveRights = %s", got)
	}
}

// CreateDistributionList: name and attributes as CreateDistributionListRequest binds them; the
// response is the group, encoded as GetDistributionList does.
func TestAdminCreateGroupShape(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"CreateDistributionList": `{"dl":[{"name":"assistance@f.test","id":"g9","dynamic":false,"a":[{"n":"zimbraIsAdminGroup","_content":"TRUE"}]}]}`,
	})
	ctx := admin.WithToken(context.Background(), "j")
	g, err := s.CreateGroup(ctx, "assistance@f.test", admin.Attrs{"zimbraIsAdminGroup": {"TRUE"}})
	if err != nil {
		t.Fatal(err)
	}
	if g.ID != "g9" || g.Name != "assistance@f.test" || !g.AdminGroup() {
		t.Errorf("groupe = %+v", g)
	}
	delete(f.got["CreateDistributionList"], "_jsns")
	b, _ := json.Marshal(f.got["CreateDistributionList"])
	if got := string(b); got != `{"a":[{"_content":"TRUE","n":"zimbraIsAdminGroup"}],"name":"assistance@f.test"}` {
		t.Errorf("CreateDistributionList = %s", got)
	}
	f.answers["CreateDistributionList"] = "FAULT account.DISTRIBUTION_LIST_EXISTS email address already exists: assistance@f.test"
	if _, err := s.CreateGroup(ctx, "assistance@f.test", nil); !errors.Is(err, admin.ErrExists) {
		t.Errorf("liste existante = %v", err)
	}
}

// AddDistributionListMember and RemoveDistributionListMember: the group by its id attribute, one
// dlm element per member.
func TestAdminGroupMembersShape(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{"AddDistributionListMember": `{}`, "RemoveDistributionListMember": `{}`})
	ctx := admin.WithToken(context.Background(), "j")
	if err := s.AddGroupMembers(ctx, "g1", []string{"a@f.test", "b@f.test"}); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveGroupMembers(ctx, "g1", []string{"a@f.test"}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"AddDistributionListMember":    `{"dlm":[{"_content":"a@f.test"},{"_content":"b@f.test"}],"id":"g1"}`,
		"RemoveDistributionListMember": `{"dlm":[{"_content":"a@f.test"}],"id":"g1"}`,
	} {
		delete(f.got[name], "_jsns")
		if b, _ := json.Marshal(f.got[name]); string(b) != want {
			t.Errorf("%s = %s", name, b)
		}
	}
	f.answers["RemoveDistributionListMember"] = "FAULT account.NO_SUCH_MEMBER non-existent members: a@f.test in distribution list: support@f.test"
	if err := s.RemoveGroupMembers(ctx, "g1", []string{"a@f.test"}); !errors.Is(err, admin.ErrNotFound) {
		t.Errorf("membre absent = %v", err)
	}
}
