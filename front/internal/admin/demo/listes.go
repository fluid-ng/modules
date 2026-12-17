// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

// The distribution lists of the console. A delegated administrator holds, on the groups of
// the domains it administers, what domainAdminDistributionListRights gives in domainAdminRights
// (zimbra-rights-domainadmin.xml of zm-mailbox): reading, listing, members, aliases, renaming,
// deleting, memberships, and the attributes of setDomainAdminDistributionListAttrs. Not
// ownDistList: owners are given by a global administrator.

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/admin"
)

var (
	domainAdminDLPresets = []string{"addDistributionListAlias", "addDistributionListMember", "deleteDistributionList",
		"getDistributionList", "getDistributionListMembership", "listDistributionList", "removeDistributionListAlias",
		"removeDistributionListMember", "renameDistributionList", "viewDistributionListAdminUI"}
	domainAdminDLAttrs = []string{"cn", "description", "displayName", "zimbraHideInGal", "zimbraLocale",
		"zimbraMailCanonicalAddress", "zimbraMailForwardingAddress", "zimbraMailStatus", "zimbraNotes",
		"zimbraPrefAllowAddressForDelegatedSender", "zimbraPrefReplyToAddress", "zimbraPrefReplyToDisplay",
		"zimbraPrefReplyToEnabled"}
)

// groupByAddr finds a group by its address or one of its aliases, as getGroup by name does.
func (d *Directory) groupByAddr(addr string) *admin.Group {
	addr = strings.ToLower(strings.TrimSpace(addr))
	if g := d.groups[addr]; g != nil {
		return g
	}
	for _, g := range d.groups {
		if slices.Contains(g.Attrs.All("zimbraMailAlias"), addr) {
			return g
		}
	}
	return nil
}

// addrTaken: an account, a group, or an alias of either, has the address.
func (d *Directory) addrTaken(addr string) bool {
	return d.accounts[addr] != nil || d.aliasOwner(addr) != nil || d.groupByAddr(addr) != nil
}

// ownersOf: the grants of ownDistList on the group.
func (d *Directory) ownersOf(g *admin.Group) []admin.Owner {
	var out []admin.Owner
	for _, x := range d.grants {
		if x.TargetType == admin.TargetDL && strings.EqualFold(x.Target, g.Name) && x.Right == "ownDistList" && !x.Deny {
			out = append(out, admin.Owner{Type: x.GranteeType, ID: x.GranteeID, Name: x.Grantee})
		}
	}
	return out
}

// listed is a group as a search returns it: attributes, no members.
func listed(g *admin.Group) admin.Group {
	c := *g
	c.Attrs, c.Members, c.Total, c.Owners, c.Denied = g.Attrs.Clone(), nil, 0, nil, nil
	// A real server lists the address of the list itself among its zimbraMailAlias, first: only the others are aliases.
	if c.Attrs == nil {
		c.Attrs = admin.Attrs{}
	}
	c.Attrs["zimbraMailAlias"] = append([]string{g.Name}, c.Attrs["zimbraMailAlias"]...)
	return c
}

// Groups: a delegated administrator lists only the domains it administers; the search skips the
// rest, without refusing.
func (d *Directory) Groups(ctx context.Context, domain, query string, offset, limit int) (admin.GroupPage, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return admin.GroupPage{}, err
	}
	if !d.administers(me, domain) {
		return admin.GroupPage{}, nil
	}
	q := strings.ToLower(strings.TrimSpace(query))
	var all []admin.Group
	for _, g := range d.groups {
		if domainOf(g.Name) != domain {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(g.Name+" "+g.Attrs.Get("displayName")+" "+strings.Join(g.Attrs.All("zimbraMailAlias"), " ")), q) {
			continue
		}
		all = append(all, listed(g))
	}
	slices.SortFunc(all, func(a, b admin.Group) int { return strings.Compare(a.Name, b.Name) })
	p := admin.GroupPage{Total: len(all)}
	if offset < len(all) {
		end := min(len(all), offset+limit)
		p.Groups = all[offset:end]
		p.More = end < len(all)
	}
	return p, nil
}

// group finds a group for a right on it. An absent group, or one in a domain the administrator does
// not administer, gets the same answer from a delegated administrator: the server defends against
// harvesting (AdminDocumentHandler.defendAgainstGroupHarvesting).
func (d *Directory) group(me *admin.Account, addr, right string) (*admin.Group, error) {
	g := d.groupByAddr(addr)
	switch {
	case g == nil && (global(me) || d.administers(me, domainOf(strings.ToLower(addr)))):
		return nil, fmt.Errorf("%w (account.NO_SUCH_DISTRIBUTION_LIST)", admin.ErrNotFound)
	case g == nil:
		return nil, &admin.Refused{Reason: "permission denied: can not access distribution list " + addr}
	case !d.administers(me, domainOf(g.Name)):
		return nil, refused(right, "dl", g.Name)
	}
	return g, nil
}

// GroupMembers: GetDistributionList.encodeMembers sorts, then cuts; an offset beyond the last member
// is refused.
func (d *Directory) GroupMembers(ctx context.Context, name string, offset, limit int) (*admin.Group, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	g, err := d.group(me, name, "getDistributionList")
	if err != nil {
		return nil, err
	}
	members := slices.Clone(g.Members)
	slices.Sort(members)
	if offset > 0 && offset >= len(members) {
		return nil, &admin.Invalid{Code: "service.INVALID_REQUEST",
			Reason: fmt.Sprintf("offset %d greater than size %d", offset, len(members))}
	}
	stop := len(members)
	if limit > 0 {
		stop = min(stop, offset+limit)
	}
	c := listed(g)
	c.Members, c.Total, c.More, c.Owners = members[offset:stop], len(members), stop < len(members), d.ownersOf(g)
	return &c, nil
}

// GroupMemberships: the groups above, as DistributionList.updateGroupMembership finds them, via
// the group of the chain just below. Whether each is a role, from a search: a group the
// administrator may not list is Unsure.
func (d *Directory) GroupMemberships(ctx context.Context, name string) ([]admin.Membership, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	g, err := d.group(me, name, "getDistributionListMembership")
	if err != nil {
		return nil, err
	}
	var out []admin.Membership
	seen := map[string]bool{g.Name: true}
	for next := []string{g.Name}; len(next) > 0; next = next[1:] {
		for _, p := range d.groupsOf(next[0]) {
			if seen[p.Name] {
				continue
			}
			seen[p.Name] = true
			via := ""
			if next[0] != g.Name {
				via = next[0]
			}
			m := admin.Membership{ID: p.ID, Name: p.Name, Via: via}
			if d.administers(me, domainOf(p.Name)) {
				m.AdminGroup = p.AdminGroup()
			} else {
				m.Unsure = true
			}
			out = append(out, m)
			next = append(next, p.Name)
		}
	}
	return out, nil
}

// GroupsAmong: the search skips the groups the administrator may not list.
func (d *Directory) GroupsAmong(ctx context.Context, addrs []string) ([]string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, a := range addrs {
		if g := d.groupByAddr(a); g != nil && d.administers(me, domainOf(g.Name)) {
			out = append(out, a)
		}
	}
	return out, nil
}

// groupValues: the values the server accepts for the settings of a list (zimbra-attrs.xml).
var groupValues = map[string][]string{
	"zimbraMailStatus":                           {"enabled", "disabled"},
	"zimbraHideInGal":                            {"TRUE", "FALSE"},
	"zimbraDistributionListSubscriptionPolicy":   {"ACCEPT", "APPROVAL", "REJECT"},
	"zimbraDistributionListUnsubscriptionPolicy": {"ACCEPT", "APPROVAL", "REJECT"},
}

// ModifyGroup: a delegated administrator sets the attributes of setDomainAdminDistributionListAttrs
// only. An empty value unsets.
func (d *Directory) ModifyGroup(ctx context.Context, id string, attrs admin.Attrs) (*admin.Group, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	g := d.groupByID(id)
	if g == nil {
		return nil, fmt.Errorf("%w (account.NO_SUCH_DISTRIBUTION_LIST)", admin.ErrNotFound)
	}
	if !d.administers(me, domainOf(g.Name)) {
		return nil, refused("modifyDistributionList", "dl", g.Name)
	}
	for n, vs := range attrs {
		if !global(me) && !slices.Contains(domainAdminDLAttrs, n) {
			return nil, &admin.Refused{Reason: "permission denied: cannot set attrs on dl " + g.Name}
		}
		if allowed := groupValues[n]; allowed != nil {
			for _, v := range vs {
				if v != "" && !slices.Contains(allowed, v) {
					return nil, &admin.Invalid{Code: "account.INVALID_ATTR_VALUE", Reason: n + " must be one of: " + strings.Join(allowed, ",")}
				}
			}
		}
	}
	for n, vs := range attrs {
		if len(vs) == 0 || (len(vs) == 1 && vs[0] == "") {
			delete(g.Attrs, n)
		} else {
			g.Attrs[n] = slices.Clone(vs)
		}
	}
	c := listed(g)
	c.Owners = d.ownersOf(g)
	return &c, nil
}

// AddGroupAlias: addDistributionListAlias on the group, createAlias in the alias's domain.
func (d *Directory) AddGroupAlias(ctx context.Context, id, alias string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return err
	}
	g := d.groupByID(id)
	if g == nil {
		return fmt.Errorf("%w (account.NO_SUCH_DISTRIBUTION_LIST)", admin.ErrNotFound)
	}
	alias = strings.ToLower(strings.TrimSpace(alias))
	local, dom, ok := strings.Cut(alias, "@")
	if !ok || local == "" || strings.ContainsAny(local, " ()<>,;:\\\"[]") {
		return &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "invalid alias: " + alias}
	}
	if d.domains[dom] == nil {
		return fmt.Errorf("%w (account.NO_SUCH_DOMAIN)", admin.ErrNotFound)
	}
	if !d.administers(me, domainOf(g.Name)) {
		return refused("addDistributionListAlias", "dl", g.Name)
	}
	if !d.administers(me, dom) {
		return refused("createAlias", "domain", dom)
	}
	if d.addrTaken(alias) {
		return fmt.Errorf("%w (account.ALIAS_EXISTS)", admin.ErrExists)
	}
	g.Attrs["zimbraMailAlias"] = append(g.Attrs["zimbraMailAlias"], alias)
	return nil
}

// RenameGroup renames a group as LdapProvisioning.renameGroup does: the old address is not kept; to
// another domain, the aliases of the old one go along with their local part; the groups it belongs
// to, and the grants it holds or bears, follow. renameDistributionList on the group,
// createDistributionList in the new domain.
func (d *Directory) RenameGroup(ctx context.Context, id, newName string) (*admin.Group, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	g := d.groupByID(id)
	if g == nil {
		return nil, fmt.Errorf("%w (account.NO_SUCH_DISTRIBUTION_LIST)", admin.ErrNotFound)
	}
	newName = strings.ToLower(strings.TrimSpace(newName))
	local, dom, ok := strings.Cut(newName, "@")
	if !ok || local == "" || strings.ContainsAny(local, " ()<>,;:\\\"[]") || strings.Contains(dom, "@") {
		return nil, &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "bad value for newName"}
	}
	if d.domains[dom] == nil {
		return nil, fmt.Errorf("%w (account.NO_SUCH_DOMAIN)", admin.ErrNotFound)
	}
	if !d.administers(me, domainOf(g.Name)) {
		return nil, refused("renameDistributionList", "dl", g.Name)
	}
	if !d.administers(me, dom) {
		return nil, refused("createDistributionList", "domain", dom)
	}
	if d.addrTaken(newName) {
		return nil, fmt.Errorf("%w (account.DISTRIBUTION_LIST_EXISTS)", admin.ErrExists)
	}
	old, oldDom := g.Name, domainOf(g.Name)
	moved := map[string]string{old: newName}
	var aliases []string
	for _, al := range g.Attrs.All("zimbraMailAlias") {
		if l, ad, _ := strings.Cut(al, "@"); ad == oldDom && dom != oldDom {
			moved[al] = l + "@" + dom
			if d.addrTaken(moved[al]) {
				return nil, fmt.Errorf("%w (account.ALIAS_EXISTS)", admin.ErrExists)
			}
			al = moved[al]
		}
		aliases = append(aliases, al)
	}
	delete(d.groups, old)
	g.Name = newName
	if len(aliases) > 0 {
		g.Attrs["zimbraMailAlias"] = aliases
	}
	d.groups[newName] = g
	for _, o := range d.groups {
		for i, m := range o.Members {
			if n, ok := moved[m]; ok {
				o.Members[i] = n
			}
		}
	}
	for i := range d.grants {
		x := &d.grants[i]
		if x.GranteeType == admin.GranteeGroup && x.Grantee == old {
			x.Grantee = newName
		}
		if x.TargetType == admin.TargetDL && x.Target == old {
			x.Target = newName
		}
	}
	c := listed(g)
	c.Owners = d.ownersOf(g)
	return &c, nil
}
