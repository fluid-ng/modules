// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// Admins: a delegated administrator sees the administrators of the domains it administers only, as a
// SearchDirectory of its own would return.
func (d *Directory) Admins(ctx context.Context) ([]admin.Account, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	var out []admin.Account
	for _, a := range d.accounts {
		if !global(a) && !a.Attrs.Bool("zimbraIsDelegatedAdminAccount") {
			continue
		}
		if !d.administers(me, domainOf(a.Name)) {
			continue
		}
		out = append(out, admin.Account{ID: a.ID, Name: a.Name, Attrs: a.Attrs.Clone()})
	}
	slices.SortFunc(out, func(a, b admin.Account) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func (d *Directory) AdminGroups(ctx context.Context) ([]admin.Group, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	var out []admin.Group
	if !global(me) {
		return out, nil
	}
	for _, g := range d.groups {
		if g.AdminGroup() {
			c := *g
			c.Attrs, c.Members = g.Attrs.Clone(), nil
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b admin.Group) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func (d *Directory) Group(ctx context.Context, name string) (*admin.Group, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	g := d.groups[strings.ToLower(name)]
	if g == nil {
		return nil, admin.ErrNotFound
	}
	if !global(me) {
		return nil, refused("getDistributionList", "dl", g.Name)
	}
	c := *g
	c.Attrs, c.Members = g.Attrs.Clone(), slices.Clone(g.Members)
	return &c, nil
}

// groupsOf: the groups an entry belongs to directly.
func (d *Directory) groupsOf(account string) []*admin.Group {
	var out []*admin.Group
	for _, g := range d.groups {
		if slices.Contains(g.Members, account) {
			out = append(out, g)
		}
	}
	slices.SortFunc(out, func(a, b *admin.Group) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// within: the groups an entry belongs to, directly or through another group, as a server's group
// membership is; a cycle stops it.
func (d *Directory) within(name string) []*admin.Group {
	var out []*admin.Group
	seen := map[string]bool{}
	for next := []string{strings.ToLower(name)}; len(next) > 0; next = next[1:] {
		for _, g := range d.groupsOf(next[0]) {
			if !seen[g.Name] {
				seen[g.Name] = true
				out = append(out, g)
				next = append(next, g.Name)
			}
		}
	}
	return out
}

// holders: the grantees whose grants count for an entry: itself, and the groups it belongs to,
// directly or not. As grantee name → grantee type.
func (d *Directory) holders(name, granteeType string) map[string]string {
	out := map[string]string{strings.ToLower(name): granteeType}
	for _, g := range d.within(name) {
		out[g.Name] = admin.GranteeGroup
	}
	return out
}

func (d *Directory) Memberships(ctx context.Context, account string) ([]admin.Membership, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	a := d.accounts[strings.ToLower(account)]
	if a == nil {
		return nil, admin.ErrNotFound
	}
	if !d.administers(me, domainOf(a.Name)) {
		return nil, refused("getAccountMembership", "account", a.Name)
	}
	var out []admin.Membership
	for _, g := range d.groupsOf(a.Name) {
		out = append(out, admin.Membership{ID: g.ID, Name: g.Name, AdminGroup: g.AdminGroup()})
	}
	return out, nil
}

// GranteeGrants: viewGrants on every target, which only the global administrator has here.
func (d *Directory) GranteeGrants(ctx context.Context, granteeType, grantee string, groups bool) ([]admin.Grant, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	if !global(me) {
		return nil, refused("viewGrants", granteeType, grantee)
	}
	holders := map[string]string{strings.ToLower(grantee): granteeType}
	if groups {
		// all=1: the grants of the groups it belongs to as well, directly or not, a group's as an account's.
		holders = d.holders(grantee, granteeType)
	}
	var out []admin.Grant
	for _, g := range d.grants {
		if t, ok := holders[strings.ToLower(g.Grantee)]; ok && t == g.GranteeType {
			out = append(out, g)
		}
	}
	admin.SortGrants(out)
	return out, nil
}

// expand is what a right gives, in short: the presets and attributes the screens look at.
func expand(right string, r *admin.Rights) {
	switch {
	case right == "domainAdminRights":
		for _, p := range append(slices.Clone(domainAdminDomainPresets), domainAdminAccountPreset...) {
			r.Presets[p] = true
		}
		for _, a := range append(slices.Clone(domainAdminDomainAttrs), domainAdminAccountAttrs...) {
			r.Set[a] = true
		}
	case right == "domainAdminCosRights":
		r.Presets["getCos"], r.Presets["listCos"], r.Presets["assignCos"] = true, true, true
	case strings.HasPrefix(right, "set.account."):
		r.Set[strings.TrimPrefix(right, "set.account.")] = true
	default:
		r.Presets[right] = true
	}
}

// EffectiveRightsOf: checkRightUsr is the global administrator's only. The rights come from the
// grants of the demo on the target and on the global grant, the account's own and its groups',
// an explicit refusal taking the right away.
func (d *Directory) EffectiveRightsOf(ctx context.Context, account, targetType, target string) (admin.Rights, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return admin.Rights{}, err
	}
	a := d.accounts[strings.ToLower(account)]
	if a == nil {
		return admin.Rights{}, admin.ErrNotFound
	}
	if !global(me) {
		return admin.Rights{}, refused("checkRightUsr", "account", a.Name)
	}
	if err := d.target(targetType, target); err != nil {
		return admin.Rights{}, err
	}
	if global(a) {
		return admin.AllRights, nil
	}
	holders := d.holders(a.Name, admin.GranteeAccount)
	r := admin.Rights{Known: true, Presets: map[string]bool{}, Set: map[string]bool{}}
	denied := admin.Rights{Presets: map[string]bool{}, Set: map[string]bool{}}
	for _, g := range d.grants {
		if t, ok := holders[strings.ToLower(g.Grantee)]; !ok || t != g.GranteeType ||
			!(sameTarget(g, targetType, target) || g.TargetType == admin.TargetGlobal) {
			continue
		}
		if g.Deny {
			expand(g.Right, &denied)
		} else {
			expand(g.Right, &r)
		}
	}
	for p := range denied.Presets {
		delete(r.Presets, p)
	}
	for s := range denied.Set {
		delete(r.Set, s)
	}
	return r, nil
}

// CreateGroup: createDistributionList on the domain, and the right to set each attribute; a delegated
// administrator of the demo may create a list in a domain it administers, never a role
// (zimbraIsAdminGroup is not among the attributes domainAdminRights lets it set).
func (d *Directory) CreateGroup(ctx context.Context, name string, attrs admin.Attrs) (*admin.Group, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	name = strings.ToLower(strings.TrimSpace(name))
	local, dom, ok := strings.Cut(name, "@")
	if !ok || local == "" || strings.ContainsAny(local, " ()<>,;:\\\"[]") {
		return nil, &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "invalid email address: " + name}
	}
	if d.domains[dom] == nil {
		return nil, fmt.Errorf("%w (account.NO_SUCH_DOMAIN)", admin.ErrNotFound)
	}
	if !global(me) {
		if !d.administers(me, dom) {
			return nil, refused("createDistributionList", "domain", dom)
		}
		if _, ok := attrs["zimbraIsAdminGroup"]; ok {
			return nil, &admin.Refused{Reason: "permission denied: cannot set attrs on dl " + name}
		}
	}
	if d.accounts[name] != nil || d.aliasOwner(name) != nil {
		return nil, fmt.Errorf("%w (account.ACCOUNT_EXISTS)", admin.ErrExists)
	}
	if d.groups[name] != nil {
		return nil, fmt.Errorf("%w (account.DISTRIBUTION_LIST_EXISTS)", admin.ErrExists)
	}
	g := &admin.Group{ID: d.id(), Name: name, Attrs: attrs.Clone()}
	d.groups[name] = g
	c := *g
	c.Attrs = g.Attrs.Clone()
	return &c, nil
}

func (d *Directory) groupByID(id string) *admin.Group {
	for _, g := range d.groups {
		if g.ID == id {
			return g
		}
	}
	return nil
}

// changeMembers: addDistributionListMember or removeDistributionListMember on the group, which a
// delegated administrator holds on the groups of the domains it administers only.
func (d *Directory) changeMembers(ctx context.Context, groupID string, members []string, add bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return err
	}
	g := d.groupByID(groupID)
	if g == nil {
		return fmt.Errorf("%w (account.NO_SUCH_DISTRIBUTION_LIST)", admin.ErrNotFound)
	}
	right := "addDistributionListMember"
	if !add {
		right = "removeDistributionListMember"
	}
	if !d.administers(me, domainOf(g.Name)) {
		return refused(right, "dl", g.Name)
	}
	if len(members) == 0 {
		return &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "members to add not specified"}
	}
	next := slices.Clone(g.Members)
	for _, m := range members {
		m = strings.ToLower(m)
		i := slices.Index(next, m)
		switch {
		case add && i < 0:
			next = append(next, m)
		case !add && i < 0:
			return fmt.Errorf("%w (account.NO_SUCH_MEMBER)", admin.ErrNotFound)
		case !add:
			next = slices.Delete(next, i, i+1)
		}
	}
	g.Members, g.Total = next, len(next)
	return nil
}

func (d *Directory) AddGroupMembers(ctx context.Context, groupID string, members []string) error {
	return d.changeMembers(ctx, groupID, members, true)
}

func (d *Directory) RemoveGroupMembers(ctx context.Context, groupID string, members []string) error {
	return d.changeMembers(ctx, groupID, members, false)
}
