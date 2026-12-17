// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// signedIn opens a session of a demo administrator, second factor given.
func signedIn(t *testing.T, d *Directory, account string) context.Context {
	t.Helper()
	ctx := context.Background()
	_, err := d.Login(ctx, account, "x")
	var second *admin.SecondFactor
	if !errors.As(err, &second) {
		t.Fatalf("connexion de %s : %v, second facteur attendu", account, err)
	}
	token, err := d.LoginCode(ctx, account, second.Token, Code)
	if err != nil {
		t.Fatalf("code de %s : %v", account, err)
	}
	return admin.WithToken(ctx, token)
}

func names(l []admin.RightInfo) []string {
	var out []string
	for _, r := range l {
		out = append(out, r.Name)
	}
	return out
}

// The catalogue of the demo is what GetAllRights gives: the declared rights that can be granted on the
// target type, sorted by name, each with its description; never a right on one attribute. Every
// administrator may read it, a session is needed.
func TestDemoRightCatalog(t *testing.T) {
	d := New(time.Now())
	if _, err := d.RightCatalog(context.Background(), admin.TargetDomain); !errors.Is(err, admin.ErrSession) {
		t.Fatalf("sans session : %v", err)
	}
	ctx := signedIn(t, d, "domaine@filiale.test")
	declared := 0
	for name := range demoRights {
		if !strings.Contains(name, ".") && !userRights[name] {
			declared++
		}
	}
	for _, c := range []struct {
		typ      string
		has, not []string
	}{
		{admin.TargetDomain, []string{"domainAdminRights", "createAccount", "setAccountPassword", "viewGrants"},
			[]string{"assignCos", "getServerStats", "set.account.zimbraAccountStatus"}},
		{admin.TargetCOS, []string{"assignCos", "domainAdminCosRights", "viewGrants"}, []string{"createAccount", "listServer"}},
		{admin.TargetGlobal, []string{"getServerStats", "domainAdminZimletRights", "createAccount", "assignCos"},
			[]string{"set.account.zimbraTwoFactorAuthSecret"}},
	} {
		got, err := d.RightCatalog(ctx, c.typ)
		if err != nil {
			t.Fatalf("%s : %v", c.typ, err)
		}
		n := names(got)
		if !slices.IsSorted(n) {
			t.Errorf("%s : pas dans l'ordre des noms : %v", c.typ, n)
		}
		for _, h := range c.has {
			if !slices.Contains(n, h) {
				t.Errorf("%s : %s manque", c.typ, h)
			}
		}
		for _, x := range c.not {
			if slices.Contains(n, x) {
				t.Errorf("%s : %s ne devrait pas y être", c.typ, x)
			}
		}
		for _, r := range got {
			if strings.Contains(r.Name, ".") || r.Desc == "" || r.Type == "" || r.TargetType == "" {
				t.Errorf("%s : %+v", c.typ, r)
			}
		}
		if c.typ == admin.TargetGlobal && len(got) != declared {
			t.Errorf("global : %d droits, %d déclarés", len(got), declared)
		}
	}
}

// Grants and GranteeGrants come in the order of admin.SortGrants, as from a server, not in the order
// the grants were made.
func TestDemoGrantsSorted(t *testing.T) {
	d := New(time.Now())
	ctx := signedIn(t, d, "admin@exemple.test")
	for _, g := range []admin.Grant{
		{TargetType: admin.TargetDomain, Target: "exemple.test", GranteeType: admin.GranteeAccount, Grantee: "domaine@filiale.test", Right: "listAccount"},
		{TargetType: admin.TargetDomain, Target: "exemple.test", GranteeType: admin.GranteeAccount, Grantee: "assistance@exemple.test", Right: "listAccount"},
		{TargetType: admin.TargetCOS, Target: "default", GranteeType: admin.GranteeAccount, Grantee: "domaine@filiale.test", Right: "assignCos"},
	} {
		if err := d.GrantRight(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	sorted := func(gs []admin.Grant) bool {
		want := slices.Clone(gs)
		admin.SortGrants(want)
		return slices.Equal(gs, want)
	}
	on, err := d.Grants(ctx, admin.TargetDomain, "exemple.test")
	if err != nil || !sorted(on) ||
		slices.IndexFunc(on, func(g admin.Grant) bool { return g.Grantee == "assistance@exemple.test" }) >
			slices.IndexFunc(on, func(g admin.Grant) bool { return g.Grantee == "domaine@filiale.test" }) {
		t.Errorf("Grants = %+v, %v", on, err)
	}
	held, err := d.GranteeGrants(ctx, admin.GranteeAccount, "domaine@filiale.test", false)
	if err != nil || len(held) < 2 || held[0].TargetType != admin.TargetCOS || !sorted(held) {
		t.Errorf("GranteeGrants = %+v, %v", held, err)
	}
}
