// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

const fb = RightFreeBusy

func ace(spec string) ACE {
	a := ACE{Right: fb}
	if strings.HasPrefix(spec, "-") {
		a.Deny, spec = true, spec[1:]
	}
	a.Type, a.Grantee, _ = strings.Cut(spec, ":")
	return a
}

func aceList(specs ...string) []ACE {
	var out []ACE
	for _, s := range specs {
		out = append(out, ace(s))
	}
	return out
}

func written(l []ACE) string {
	var out []string
	for _, a := range l {
		s := a.Type
		if a.Grantee != "" {
			s += ":" + a.Grantee
		}
		if a.Deny {
			s = "-" + s
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

// As Classic's getGranteeType: everyone, then every account, then people named, then the domain,
// then a denial; nothing is the server's default, everyone. The other right and unmanaged grantees
// do not count.
func TestPermissionOf(t *testing.T) {
	for want, l := range map[string][]ACE{
		"pub":                           nil,
		"pub ":                          aceList("pub", "-all"),
		"all":                           aceList("all", "-pub"),
		"usr a@exemple.fr,b@exemple.fr": aceList("usr:B@exemple.fr", "grp:a@exemple.fr", "-pub", "usr:b@exemple.fr"),
		"dom":                           aceList("dom:exemple.fr", "-pub"),
		"none":                          aceList("-all"),
		"none ":                         aceList("-all", "-pub"),
		"none  ":                        aceList("-pub"),
		"pub  ":                         aceList("gst:x@ailleurs.invalid", "key:k"),
		"usr c@exemple.fr":              aceList("-all", "usr:c@exemple.fr"),
		"usr d@exemple.fr":              aceList("usr:d@exemple.fr", "-usr:e@exemple.fr", "-pub"),
		"usr d@exemple.fr ":             aceList("-usr:e@exemple.fr", "usr:d@exemple.fr"),
		"pub   ":                        aceList("-pub", "pub"),
	} {
		got := PermissionOf(fb, l)
		if s := strings.TrimSpace(got.Who + " " + strings.Join(got.Users, ",")); s != strings.TrimSpace(want) {
			t.Errorf("%s : %q", written(l), s)
		}
	}
	other := []ACE{{Right: RightInvite, Type: GranteeAll, Deny: true}}
	if PermissionOf(fb, other).Who != GranteePublic {
		t.Error("l'autre droit compte")
	}
}

// Each transition grants first what is new, then revokes what was managed and is no more; a key
// granted is never revoked; every choice but everyone denies the anonymous explicitly; nothing is
// written when the permission is the same; unmanaged grantees stay.
func TestChanges(t *testing.T) {
	for _, c := range []struct {
		current      []ACE
		want         Permission
		grant, revok string
	}{
		{nil, Permission{Who: GranteeDomain}, "dom:exemple.fr -pub", ""},
		{nil, Permission{Who: GranteePublic}, "", ""},
		{aceList("pub"), Permission{Who: GranteeDomain}, "dom:exemple.fr -pub", ""},
		{aceList("dom:exemple.fr", "-pub"), Permission{Who: GranteeUser, Users: []string{"a@exemple.fr"}}, "usr:a@exemple.fr", "dom:exemple.fr"},
		{aceList("usr:a@exemple.fr", "usr:b@exemple.fr", "-pub"), Permission{Who: GranteeUser, Users: []string{"b@exemple.fr", "c@exemple.fr"}}, "usr:c@exemple.fr", "usr:a@exemple.fr"},
		{aceList("all", "-pub"), Permission{Who: GranteeNone}, "-all", ""},
		{aceList("-all", "-pub"), Permission{Who: GranteePublic}, "pub", "-all"},
		{aceList("-all"), Permission{Who: GranteeNone}, "", ""},
		{aceList("grp:liste@exemple.fr", "-pub"), Permission{Who: GranteeUser, Users: []string{"a@exemple.fr", "liste@exemple.fr"}}, "usr:a@exemple.fr", ""},
		{aceList("all", "gst:x@ailleurs.invalid"), Permission{Who: GranteeNone}, "-all -pub", ""},
		{aceList("pub", "key:k"), Permission{Who: GranteeAll}, "all -pub", ""},
	} {
		grant, revoke := Changes(fb, c.current, c.want, "exemple.fr")
		if written(grant) != c.grant || written(revoke) != c.revok {
			t.Errorf("%s → %+v : accordés %q, retirés %q", written(c.current), c.want, written(grant), written(revoke))
		}
		for _, r := range revoke {
			if slices.ContainsFunc(grant, func(g ACE) bool { return g.key() == r.key() }) {
				t.Errorf("%s : clé accordée puis retirée", written(c.current))
			}
		}
	}
	// The other right is never touched.
	current := append(aceList("pub"), ACE{Right: RightInvite, Type: GranteeAll})
	grant, revoke := Changes(fb, current, Permission{Who: GranteeNone}, "exemple.fr")
	for _, a := range slices.Concat(grant, revoke) {
		if a.Right != fb {
			t.Errorf("autre droit : %+v", a)
		}
	}
}

// Who an administrator set elsewhere is said.
func TestUnmanaged(t *testing.T) {
	if Unmanaged(aceList("pub", "-all", "usr:a@exemple.fr", "grp:l@exemple.fr", "dom:exemple.fr")) {
		t.Error("tous gérés")
	}
	if !Unmanaged(aceList("gst:x@ailleurs.invalid")) || Unmanaged([]ACE{{Right: "sendAs", Type: "gst"}}) {
		t.Error("gst")
	}
}

// One a line, or separated by commas; the account and repeats left out; bounded.
func TestReadGrantees(t *testing.T) {
	got, problem := ReadGrantees(i18n.Choose("fr"), " Bob <B@exemple.fr>\nmoi@exemple.fr, a@exemple.fr; b@exemple.fr\n\n", "Moi@exemple.fr")
	if problem != "" || !slices.Equal(got, []string{"a@exemple.fr", "b@exemple.fr"}) {
		t.Errorf("%v %q", got, problem)
	}
	if _, problem = ReadGrantees(i18n.Choose("fr"), "a@exemple.fr\npas une adresse", "moi@exemple.fr"); problem != "Cette adresse n’est pas valide : pas une adresse" {
		t.Errorf("%q", problem)
	}
	var many []string
	for i := range MaxGrantees + 1 {
		many = append(many, fmt.Sprintf("p%d@exemple.fr", i))
	}
	if _, problem = ReadGrantees(i18n.Choose("fr"), strings.Join(many, "\n"), "moi@exemple.fr"); problem == "" {
		t.Error("borne")
	}
	if l, problem := ReadGrantees(i18n.Choose("fr"), strings.Join(many[:MaxGrantees], "\n"), "moi@exemple.fr"); problem != "" || len(l) != MaxGrantees {
		t.Errorf("à la borne : %d %q", len(l), problem)
	}
}
