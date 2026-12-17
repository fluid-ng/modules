// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
)

func domainNames(t *testing.T, d *Directory, ctx context.Context) []string {
	t.Helper()
	l, err := d.Domains(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, x := range l {
		out = append(out, x.Name)
	}
	return out
}

func cosNames(t *testing.T, d *Directory, ctx context.Context) []string {
	t.Helper()
	l, err := d.AllCOS(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, c := range l {
		out = append(out, c.Name)
	}
	return out
}

func refusal(err error) bool {
	var r *admin.Refused
	return errors.As(err, &r)
}

// A delegated administrator of the demo holds a domain as on a server: domainAdminRights there, its own
// or a role's, the role held directly or through another group; a refusal of it there takes it away,
// and so does leaving the role. assistance@exemple.test, whose role « Assistance » holds a few rights
// on exemple.test but not domainAdminRights, administers no domain at first.
func TestDemoDomainsFromGrants(t *testing.T) {
	d := New(time.Now())
	g := signedIn(t, d, "admin@exemple.test")
	me := signedIn(t, d, "assistance@exemple.test")
	if got := domainNames(t, d, me); len(got) != 0 {
		t.Fatalf("sans domainAdminRights : %v", got)
	}
	if _, err := d.Account(me, "camille.bernard@exemple.test"); !refusal(err) {
		t.Fatalf("compte d'exemple.test : %v", err)
	}

	role, err := d.CreateGroup(g, "chefs@exemple.test", admin.Attrs{"zimbraIsAdminGroup": {"TRUE"}})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := d.CreateGroup(g, "tous@exemple.test", admin.Attrs{"zimbraIsAdminGroup": {"TRUE"}})
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(d.AddGroupMembers(g, parent.ID, []string{"chefs@exemple.test"}))
	must(d.AddGroupMembers(g, role.ID, []string{"assistance@exemple.test"}))
	held := admin.Grant{TargetType: admin.TargetDomain, Target: "exemple.test", GranteeType: admin.GranteeGroup,
		Grantee: "tous@exemple.test", Right: "domainAdminRights"}
	must(d.GrantRight(g, held))
	if got := domainNames(t, d, me); !slices.Equal(got, []string{"exemple.test"}) {
		t.Fatalf("par le groupe parent de son rôle : %v", got)
	}
	if _, err := d.Account(me, "camille.bernard@exemple.test"); err != nil {
		t.Errorf("compte d'exemple.test : %v", err)
	}
	if _, err := d.Account(me, "hugo.lambert@filiale.test"); !refusal(err) {
		t.Errorf("compte de filiale.test : %v", err)
	}

	// all=1, asked of the role: the grants of the group it belongs to come with its own.
	for _, all := range []bool{false, true} {
		gs, err := d.GranteeGrants(g, admin.GranteeGroup, "chefs@exemple.test", all)
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.ContainsFunc(gs, func(x admin.Grant) bool { return sameGrant(x, held) }); got != all {
			t.Errorf("GranteeGrants du rôle, all=%v : le droit du groupe parent %v", all, got)
		}
	}

	denied := admin.Grant{TargetType: admin.TargetDomain, Target: "exemple.test", GranteeType: admin.GranteeAccount,
		Grantee: "assistance@exemple.test", Right: "domainAdminRights", Deny: true}
	must(d.GrantRight(g, denied))
	if got := domainNames(t, d, me); len(got) != 0 {
		t.Errorf("refusé à son compte : %v", got)
	}
	must(d.RevokeRight(g, denied))
	if got := domainNames(t, d, me); len(got) != 1 {
		t.Errorf("le refus retiré : %v", got)
	}
	// A group unmarked after its grants keeps them, suspended, as on a server: the demo has no gesture
	// for it, the test unmarks it in place.
	delete(d.groups["tous@exemple.test"].Attrs, "zimbraIsAdminGroup")
	if got := domainNames(t, d, me); len(got) != 0 {
		t.Errorf("groupe parent démarqué : %v", got)
	}
	d.groups["tous@exemple.test"].Attrs.Set("zimbraIsAdminGroup", "TRUE")
	if got := domainNames(t, d, me); len(got) != 1 {
		t.Errorf("groupe parent marqué de nouveau : %v", got)
	}
	must(d.RemoveGroupMembers(g, role.ID, []string{"assistance@exemple.test"}))
	if got := domainNames(t, d, me); len(got) != 0 {
		t.Errorf("hors du rôle : %v", got)
	}
}

// The classes a delegated administrator sees and gives are those it holds domainAdminCosRights on; the
// quota it gives follows its zimbraDomainAdminMaxMailQuota: unset, none; 0, any; otherwise up to it,
// never unlimited.
func TestDemoClassesAndCeilingFromGrants(t *testing.T) {
	d := New(time.Now())
	g := signedIn(t, d, "admin@exemple.test")
	me := signedIn(t, d, "assistance@exemple.test")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(d.GrantRight(g, admin.Grant{TargetType: admin.TargetDomain, Target: "exemple.test", GranteeType: admin.GranteeAccount,
		Grantee: "assistance@exemple.test", Right: "domainAdminRights"}))
	if got := cosNames(t, d, me); len(got) != 0 {
		t.Fatalf("sans domainAdminCosRights : %v", got)
	}
	must(d.GrantRight(g, admin.Grant{TargetType: admin.TargetCOS, Target: "direction", GranteeType: admin.GranteeAccount,
		Grantee: "assistance@exemple.test", Right: "domainAdminCosRights"}))
	if got := cosNames(t, d, me); !slices.Equal(got, []string{"direction"}) {
		t.Fatalf("avec direction : %v", got)
	}
	a, err := d.Account(me, "camille.bernard@exemple.test")
	if err != nil {
		t.Fatal(err)
	}
	def, err := d.COS(g, "default")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := d.COS(g, "direction")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.ModifyAccount(me, a.ID, admin.Attrs{"zimbraCOSId": {def.ID}}); !refusal(err) {
		t.Errorf("classe default, non tenue : %v", err)
	}
	if _, err := d.ModifyAccount(me, a.ID, admin.Attrs{"zimbraCOSId": {dir.ID}}); err != nil {
		t.Errorf("classe direction, tenue : %v", err)
	}
	// assignCos alone lets it give the class, without seeing it.
	assign := admin.Grant{TargetType: admin.TargetCOS, Target: "default", GranteeType: admin.GranteeAccount,
		Grantee: "assistance@exemple.test", Right: "assignCos"}
	must(d.GrantRight(g, assign))
	if _, err := d.ModifyAccount(me, a.ID, admin.Attrs{"zimbraCOSId": {def.ID}}); err != nil {
		t.Errorf("classe default, assignCos seul : %v", err)
	}
	if got := cosNames(t, d, me); !slices.Equal(got, []string{"direction"}) {
		t.Errorf("assignCos seul ne fait pas voir la classe : %v", got)
	}
	must(d.RevokeRight(g, assign))
	x, err := d.Domain(me, "exemple.test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.ModifyDomain(me, x.ID, admin.Attrs{"zimbraDomainDefaultCOSId": {def.ID}}); !refusal(err) {
		t.Errorf("classe par défaut du domaine, default non tenue : %v", err)
	}
	if _, err := d.ModifyDomain(me, x.ID, admin.Attrs{"zimbraDomainDefaultCOSId": {dir.ID}}); err != nil {
		t.Errorf("classe par défaut du domaine, direction tenue : %v", err)
	}

	quota := func(mb int64) error {
		_, err := d.ModifyAccount(me, a.ID, admin.Attrs{"zimbraMailQuota": {strconv.FormatInt(mb<<20, 10)}})
		return err
	}
	if err := quota(100); !refusal(err) {
		t.Errorf("sans plafond, 100 Mo : %v", err)
	}
	ceiling := func(v string) {
		t.Helper()
		must(func() error {
			_, err := d.ModifyAccount(g, d.accounts["assistance@exemple.test"].ID, admin.Attrs{"zimbraDomainAdminMaxMailQuota": {v}})
			return err
		}())
	}
	ceiling("0")
	for _, mb := range []int64{0, 100, 1 << 20} {
		if err := quota(mb); err != nil {
			t.Errorf("plafond 0, %d Mo : %v", mb, err)
		}
	}
	ceiling(strconv.Itoa(1024 << 20))
	for mb, ok := range map[int64]bool{500: true, 1024: true, 1025: false, 0: false} {
		if err := quota(mb); (err == nil) != ok || (err != nil && !refusal(err)) {
			t.Errorf("plafond 1024 Mo, %d Mo : %v", mb, err)
		}
	}
}

// What the gesture gives a role reaches its members: the five rights of the second factor, on the
// domain, through the role.
func TestDemoTwoFactorRightsThroughRole(t *testing.T) {
	d := New(time.Now())
	g := signedIn(t, d, "admin@exemple.test")
	me := signedIn(t, d, "assistance@exemple.test")
	role, err := d.CreateGroup(g, "chefs@exemple.test", admin.Attrs{"zimbraIsAdminGroup": {"TRUE"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.AddGroupMembers(g, role.ID, []string{"assistance@exemple.test"}); err != nil {
		t.Fatal(err)
	}
	for _, r := range append([]string{"domainAdminRights"}, prefixed("set.account.", twoFactorAttrs)...) {
		if err := d.GrantRight(g, admin.Grant{TargetType: admin.TargetDomain, Target: "exemple.test", GranteeType: admin.GranteeGroup,
			Grantee: "chefs@exemple.test", Right: r}); err != nil {
			t.Fatal(err)
		}
	}
	r, err := d.Rights(me, admin.TargetAccount, "camille.bernard@exemple.test")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range twoFactorAttrs {
		if !r.Set[a] {
			t.Errorf("%s, par le rôle", a)
		}
	}
	a, err := d.Account(me, "camille.bernard@exemple.test")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.ClearTwoFactorAuth(me, a.ID); err != nil {
		t.Errorf("second facteur remis à zéro par le rôle : %v", err)
	}
	if _, err := d.Rights(context.Background(), admin.TargetAccount, a.Name); !errors.Is(err, admin.ErrSession) {
		t.Errorf("sans session : %v", err)
	}
}

func prefixed(p string, l []string) []string {
	out := make([]string, len(l))
	for i, s := range l {
		out[i] = p + s
	}
	return out
}

// A class renamed stays seen by the delegated administrator who holds a right on it: the grant is on the
// entry, which keeps its identity, and follows the new name.
func TestDemoRenamedClassStaysSeenByItsGrantee(t *testing.T) {
	d := New(time.Now())
	g := signedIn(t, d, "admin@exemple.test")
	me := signedIn(t, d, "assistance@exemple.test")
	if err := d.GrantRight(g, admin.Grant{TargetType: admin.TargetCOS, Target: "direction", GranteeType: admin.GranteeAccount,
		Grantee: "assistance@exemple.test", Right: "domainAdminCosRights"}); err != nil {
		t.Fatal(err)
	}
	dir, err := d.COS(g, "direction")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.RenameCOS(g, dir.ID, "pilotage"); err != nil {
		t.Fatal(err)
	}
	if got := cosNames(t, d, me); !slices.Equal(got, []string{"pilotage"}) {
		t.Fatalf("après le renommage : %v", got)
	}
}
