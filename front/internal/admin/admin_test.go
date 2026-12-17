// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"slices"
	"testing"
)

// SortGrants: one order, whatever the order read, by target, grantee type and grantee, right, then
// the modifiers; a name in capitals sorts with its lower case, two names alike by their id, and two
// grants that differ only by a modifier by the modifier, not by the reading.
func TestSortGrants(t *testing.T) {
	want := []Grant{
		{TargetType: TargetCOS, Target: "default", GranteeType: GranteeAccount, Grantee: "b@f.test", Right: "assignCos"},
		{TargetType: TargetDomain, Target: "a.test", GranteeType: GranteeAccount, Grantee: "z@a.test", Right: "domainAdminRights"},
		{TargetType: TargetDomain, Target: "f.test", GranteeType: GranteeGroup, Grantee: "a@f.test", Right: "createAccount"},
		{TargetType: TargetDomain, Target: "F.test", GranteeType: GranteeAccount, Grantee: "a@f.test", Right: "createAccount"},
		{TargetType: TargetDomain, Target: "f.test", GranteeType: GranteeAccount, Grantee: "B@f.test", GranteeID: "u1", Right: "createAccount"},
		{TargetType: TargetDomain, Target: "f.test", GranteeType: GranteeAccount, Grantee: "b@f.test", GranteeID: "u2", Right: "createAccount"},
		{TargetType: TargetDomain, Target: "f.test", GranteeType: GranteeAccount, Grantee: "b@f.test", GranteeID: "u2", Right: "deleteAccount"},
		{TargetType: TargetDomain, Target: "f.test", GranteeType: GranteeAccount, Grantee: "b@f.test", GranteeID: "u2", Right: "deleteAccount", Deny: true},
		{TargetType: TargetDomain, Target: "f.test", GranteeType: GranteeAccount, Grantee: "b@f.test", GranteeID: "u2", Right: "deleteAccount", Deny: true, CanDelegate: true},
		{TargetType: TargetDomain, Target: "f.test", GranteeType: GranteeAccount, Grantee: "b@f.test", GranteeID: "u2", Right: "deleteAccount", Deny: true, CanDelegate: true, SubDomain: true},
	}
	got := slices.Clone(want)
	slices.Reverse(got)
	SortGrants(got)
	if !slices.Equal(got, want) {
		t.Errorf("à rebours :\n%+v\nattendu\n%+v", got, want)
	}
	got = slices.Clone(want)
	for i := range got {
		j := (i*7 + 3) % len(got)
		got[i], got[j] = got[j], got[i]
	}
	SortGrants(got)
	if !slices.Equal(got, want) {
		t.Errorf("mêlé :\n%+v\nattendu\n%+v", got, want)
	}
	SortGrants(nil)
}
