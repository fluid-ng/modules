// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"testing"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// ModifyAccount and CreateAccount answer with the account as ToXML.encodeAccount writes it, its
// class of service applied; ModifyDomain with the domain as GetDomain.encodeDomain writes it, the
// global configuration applied (zm-mailbox, service/admin). A value given back to the class or to
// the configuration would read there as still set. The store reads the object again, by its id,
// with its own values only, as ModifyServer does. The reading answers only once the change has
// reached the server (afterChange): made before, it would give the state before the change.

func TestAdminModifyAccountReadsOwnValues(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"ModifyAccount": `{"account":[{"name":"a@f.test","id":"u1","a":[{"n":"zimbraFeatureMobileSyncEnabled","_content":"TRUE"},
			{"n":"zimbraMailQuota","_content":"0"}]}]}`,
	})
	afterChange(f, "GetAccount", "ModifyAccount", `{"account":[{"name":"a@f.test","id":"u1","a":[{"n":"zimbraMailQuota","_content":"0"}]}]}`)
	a, err := s.ModifyAccount(admin.WithToken(context.Background(), "j"), "u1", admin.Attrs{"zimbraFeatureMobileSyncEnabled": nil})
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != "u1" || a.Name != "a@f.test" || a.Attrs.Get("zimbraFeatureMobileSyncEnabled") != "" || a.Attrs.Get("zimbraMailQuota") != "0" {
		t.Errorf("compte rendu : %+v", a)
	}
	readAgain(t, f, "GetAccount", "account", "u1", "applyCos")
}

func TestAdminCreateAccountReadsOwnValues(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"CreateAccount": `{"account":[{"name":"n@f.test","id":"u2","a":[{"n":"zimbraFeatureTwoFactorAuthRequired","_content":"FALSE"},
			{"n":"displayName","_content":"N"}]}]}`,
	})
	afterChange(f, "GetAccount", "CreateAccount", `{"account":[{"name":"n@f.test","id":"u2","a":[{"n":"displayName","_content":"N"}]}]}`)
	a, err := s.CreateAccount(admin.WithToken(context.Background(), "j"), "n@f.test", "", admin.Attrs{"displayName": {"N"}})
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != "u2" || a.Name != "n@f.test" || a.Attrs.Get("zimbraFeatureTwoFactorAuthRequired") != "" || a.Attrs.Get("displayName") != "N" {
		t.Errorf("compte rendu : %+v", a)
	}
	readAgain(t, f, "GetAccount", "account", "u2", "applyCos")
}

func TestAdminModifyDomainReadsOwnValues(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"ModifyDomain": `{"domain":[{"name":"f.test","id":"d1","a":[{"n":"zimbraPublicServiceHostname","_content":"mail.f.test"},
			{"n":"description","_content":"essai"}]}]}`,
	})
	afterChange(f, "GetDomain", "ModifyDomain", `{"domain":[{"name":"f.test","id":"d1","a":[{"n":"description","_content":"essai"}]}]}`)
	d, err := s.ModifyDomain(admin.WithToken(context.Background(), "j"), "d1", admin.Attrs{"zimbraPublicServiceHostname": nil})
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != "d1" || d.Name != "f.test" || d.Attrs.Get("zimbraPublicServiceHostname") != "" || d.Attrs.Get("description") != "essai" {
		t.Errorf("domaine rendu : %+v", d)
	}
	readAgain(t, f, "GetDomain", "domain", "d1", "applyConfig")
}

// The change went through and the reading again failed: the object comes back with its id and
// name, without attributes, and without error. The console must not say that a change made has
// failed, nor write values it has not read: its audit then says nothing of them. A creation said
// failed would be made again on an account that exists.
func TestAdminReadAgainFails(t *testing.T) {
	_, s := newFakeAdmin(t, map[string]string{
		"ModifyAccount": `{"account":[{"name":"a@f.test","id":"u1","a":[{"n":"zimbraFeatureMobileSyncEnabled","_content":"TRUE"}]}]}`,
		"CreateAccount": `{"account":[{"name":"n@f.test","id":"u2","a":[{"n":"zimbraFeatureTwoFactorAuthRequired","_content":"FALSE"}]}]}`,
		"GetAccount":    "FAULT service.FAILURE system failure: lecture impossible",
		"ModifyDomain":  `{"domain":[{"name":"f.test","id":"d1","a":[{"n":"zimbraPublicServiceHostname","_content":"mail.f.test"}]}]}`,
		"GetDomain":     "FAULT service.FAILURE system failure: lecture impossible",
	})
	ctx := admin.WithToken(context.Background(), "j")
	a, err := s.ModifyAccount(ctx, "u1", admin.Attrs{"zimbraFeatureMobileSyncEnabled": nil})
	if err != nil || a == nil || a.ID != "u1" || a.Name != "a@f.test" || a.Attrs != nil {
		t.Errorf("compte : %+v, %v", a, err)
	}
	a, err = s.CreateAccount(ctx, "n@f.test", "", nil)
	if err != nil || a == nil || a.ID != "u2" || a.Name != "n@f.test" || a.Attrs != nil {
		t.Errorf("compte créé : %+v, %v", a, err)
	}
	d, err := s.ModifyDomain(ctx, "d1", admin.Attrs{"zimbraPublicServiceHostname": nil})
	if err != nil || d == nil || d.ID != "d1" || d.Name != "f.test" || d.Attrs != nil {
		t.Errorf("domaine : %+v, %v", d, err)
	}
}

// An answer without an id stays an error, and nothing is read again.
func TestAdminChangeAnswerWithoutID(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"ModifyAccount": `{"account":[{"name":"a@f.test"}]}`,
		"CreateAccount": `{"account":[{"name":"n@f.test"}]}`,
		"ModifyDomain":  `{"domain":[{"name":"f.test"}]}`,
	})
	ctx := admin.WithToken(context.Background(), "j")
	if a, err := s.ModifyAccount(ctx, "u1", admin.Attrs{"description": {"x"}}); err == nil || a != nil {
		t.Errorf("ModifyAccount : %+v, %v", a, err)
	}
	if a, err := s.CreateAccount(ctx, "n@f.test", "", nil); err == nil || a != nil {
		t.Errorf("CreateAccount : %+v, %v", a, err)
	}
	if d, err := s.ModifyDomain(ctx, "d1", admin.Attrs{"description": {"x"}}); err == nil || d != nil {
		t.Errorf("ModifyDomain : %+v, %v", d, err)
	}
	if n := len(f.calls["GetAccount"]) + len(f.calls["GetDomain"]); n != 0 {
		t.Errorf("%d seconde(s) lecture(s), attendu aucune", n)
	}
}

// afterChange: the reading answers only once the change has reached the server; before, it fails,
// and the store falls back to an object without attributes, which the tests see.
func afterChange(f *fakeAdmin, read, change, answer string) {
	if f.by == nil {
		f.by = map[string]func(map[string]any) string{}
	}
	f.by[read] = func(map[string]any) string {
		if len(f.calls[change]) == 0 {
			return "FAULT service.FAILURE lu avant le changement"
		}
		return answer
	}
}

// readAgain: one reading of the object, by its id, with flag false.
func readAgain(t *testing.T, f *fakeAdmin, request, elem, id, flag string) {
	t.Helper()
	calls := f.calls[request]
	if len(calls) != 1 {
		t.Fatalf("%s : %d appel(s), attendu une seconde lecture", request, len(calls))
	}
	if by, _ := calls[0][elem].(map[string]any); by["by"] != "id" || by["_content"] != id {
		t.Errorf("%s par %v, attendu par l'identifiant %s", request, calls[0][elem], id)
	}
	if calls[0][flag] != false {
		t.Errorf("%s : %s = %v, attendu false", request, flag, calls[0][flag])
	}
}

// A server and the global configuration are read again after their change too (their answers
// apply the configuration). When that reading fails, the change has gone through all the same:
// the server comes back with its id and the name of the answer, the configuration without
// attributes, and neither with an error.
func TestAdminServerConfigReadAgainFails(t *testing.T) {
	_, s := newFakeAdmin(t, map[string]string{
		"ModifyServer": `{"server":[{"name":"mail.f.test","id":"s1"}]}`,
		"GetServer":    "FAULT service.FAILURE system failure: lecture impossible",
		"ModifyConfig": `{}`,
		"GetAllConfig": "FAULT service.FAILURE system failure: lecture impossible",
	})
	ctx := admin.WithToken(context.Background(), "j")
	sv, err := s.ModifyServer(ctx, "s1", admin.Attrs{"zimbraMtaRelayHost": nil})
	if err != nil || sv == nil || sv.ID != "s1" || sv.Name != "mail.f.test" || sv.Attrs != nil || sv.Effective != nil {
		t.Errorf("serveur : %+v, %v", sv, err)
	}
	cfg, err := s.ModifyConfig(ctx, admin.Attrs{"zimbraSpamTagPercent": {"25"}})
	if err != nil || cfg == nil || cfg.Attrs != nil {
		t.Errorf("configuration : %+v, %v", cfg, err)
	}
}

// The readings of the server and of the configuration follow their change, never come before it.
func TestAdminServerConfigReadAfterChange(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"ModifyServer": `{"server":[{"name":"mail.f.test","id":"s1"}]}`,
		"ModifyConfig": `{}`,
	})
	afterChange(f, "GetServer", "ModifyServer", `{"server":[{"name":"mail.f.test","id":"s1","a":[{"n":"description","_content":"x"}]}]}`)
	afterChange(f, "GetAllConfig", "ModifyConfig", `{"a":[{"n":"zimbraSpamTagPercent","_content":"25"}]}`)
	ctx := admin.WithToken(context.Background(), "j")
	sv, err := s.ModifyServer(ctx, "s1", admin.Attrs{"zimbraMtaRelayHost": nil})
	if err != nil || sv.Attrs.Get("description") != "x" || sv.Effective.Get("description") != "x" {
		t.Errorf("serveur : %+v, %v", sv, err)
	}
	cfg, err := s.ModifyConfig(ctx, admin.Attrs{"zimbraSpamTagPercent": {"25"}})
	if err != nil || cfg.Attrs.Get("zimbraSpamTagPercent") != "25" {
		t.Errorf("configuration : %+v, %v", cfg, err)
	}
}
