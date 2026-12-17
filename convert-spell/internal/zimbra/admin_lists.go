// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

// The distribution lists of the console, through the administration API of zm-mailbox
// (service/admin): SearchDirectory, GetDistributionList, GetDistributionListMembership,
// ModifyDistributionList, AddDistributionListAlias and RenameDistributionList. The server checks
// each right; the console only shows what it answers.

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// groupListAttrs: what the list of a domain's groups shows, and what tells a role apart.
const groupListAttrs = "displayName,description,zimbraIsAdminGroup,zimbraMailStatus,zimbraHideInGal"

// listObject is a group as GetDistributionList returns it, its owners with it
// (GetDistributionList.encodeOwners: owners, then one owner per grant of ownDistList).
type listObject struct {
	groupObject
	Owners one[struct {
		Owner []struct {
			Type string `json:"type"`
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"owner"`
	}] `json:"owners"`
}

func (o listObject) group() admin.Group {
	g := o.groupObject.group()
	g.Denied = o.denied()
	for _, w := range o.Owners.v.Owner {
		g.Owners = append(g.Owners, admin.Owner{Type: w.Type, ID: w.ID, Name: w.Name})
	}
	return g
}

// Groups searches a domain for its groups, static and dynamic. The query is escaped as Accounts
// escapes it.
func (s *AdminStore) Groups(ctx context.Context, domain, query string, offset, limit int) (admin.GroupPage, error) {
	body := map[string]any{"domain": domain, "types": "distributionlists,dynamicgroups", "offset": offset,
		"limit": limit, "sortBy": "name", "sortAscending": true, "attrs": groupListAttrs}
	if q := strings.TrimSpace(query); q != "" {
		body["query"] = nameFilter(q)
	}
	var rep struct {
		DL          []listObject    `json:"dl"`
		More        flag            `json:"more"`
		SearchTotal json.RawMessage `json:"searchTotal"`
	}
	if err := s.call(ctx, "SearchDirectory", body, &rep); err != nil {
		return admin.GroupPage{}, err
	}
	p := admin.GroupPage{More: bool(rep.More)}
	p.Total, _ = strconv.Atoi(text(rep.SearchTotal))
	for _, g := range rep.DL {
		p.Groups = append(p.Groups, g.group())
	}
	return p, nil
}

// GroupMembers reads one page of members (GetDistributionList.encodeMembers: sorted, then cut at
// offset and limit; more and total beside). The server sends members, their total and more only to
// whom may read zimbraMailForwardingAddress (member, for a dynamic group): no total means hidden.
func (s *AdminStore) GroupMembers(ctx context.Context, name string, offset, limit int) (*admin.Group, error) {
	var rep struct {
		DL    one[listObject] `json:"dl"`
		Total json.RawMessage `json:"total"`
		More  flag            `json:"more"`
	}
	body := map[string]any{"dl": map[string]any{"by": "name", "_content": name}, "offset": offset, "limit": limit,
		"sortAscending": true}
	if err := s.call(ctx, "GetDistributionList", body, &rep); err != nil {
		return nil, err
	}
	g := rep.DL.v.group()
	if n, err := strconv.Atoi(text(rep.Total)); err == nil {
		g.Total, g.More = n, bool(rep.More)
	} else {
		g.Hidden = true
	}
	return &g, nil
}

// GroupMemberships reads GetDistributionListMembershipResponse: name, id and via of each group,
// nothing more. Whether each is a role comes from one search by id: zimbraIsAdminGroup when the
// server shows it, Unsure when it keeps it back (pd) or does not show the group at all.
func (s *AdminStore) GroupMemberships(ctx context.Context, name string) ([]admin.Membership, error) {
	var rep struct {
		DL []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Via  string `json:"via"`
		} `json:"dl"`
	}
	if err := s.call(ctx, "GetDistributionListMembership", map[string]any{"dl": map[string]any{"by": "name", "_content": name}}, &rep); err != nil {
		return nil, err
	}
	out := make([]admin.Membership, 0, len(rep.DL))
	if len(rep.DL) == 0 {
		return out, nil
	}
	var q strings.Builder
	q.WriteString("(|")
	for _, g := range rep.DL {
		q.WriteString("(zimbraId=" + ldapEscape(g.ID) + ")")
	}
	q.WriteString(")")
	var found struct {
		DL []listObject `json:"dl"`
	}
	err := s.call(ctx, "SearchDirectory", map[string]any{"query": q.String(), "types": "distributionlists,dynamicgroups",
		"limit": len(rep.DL), "attrs": "zimbraIsAdminGroup"}, &found)
	if err != nil {
		return nil, err
	}
	seen := map[string]admin.Group{}
	for _, g := range found.DL {
		seen[g.ID] = g.group()
	}
	for _, g := range rep.DL {
		m := admin.Membership{ID: g.ID, Name: g.Name, Via: g.Via}
		if x, ok := seen[g.ID]; !ok || slices.Contains(x.Denied, "zimbraIsAdminGroup") {
			m.Unsure = true
		} else {
			m.AdminGroup = x.AdminGroup()
		}
		out = append(out, m)
	}
	return out, nil
}

// GroupsAmong searches the groups whose address or alias is one of addrs, in one request, and
// returns the addresses it matched, as given.
func (s *AdminStore) GroupsAmong(ctx context.Context, addrs []string) ([]string, error) {
	if len(addrs) == 0 {
		return nil, nil
	}
	var q strings.Builder
	q.WriteString("(|")
	for _, a := range addrs {
		e := ldapEscape(strings.ToLower(strings.TrimSpace(a)))
		q.WriteString("(mail=" + e + ")(zimbraMailAlias=" + e + ")")
	}
	q.WriteString(")")
	var rep struct {
		DL []listObject `json:"dl"`
	}
	err := s.call(ctx, "SearchDirectory", map[string]any{"query": q.String(), "types": "distributionlists,dynamicgroups",
		"limit": len(addrs), "attrs": "mail,zimbraMailAlias"}, &rep)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, g := range rep.DL {
		names[strings.ToLower(g.Name)] = true
		a := g.attrs()
		for _, v := range append(a["mail"], a["zimbraMailAlias"]...) {
			names[strings.ToLower(v)] = true
		}
	}
	var out []string
	for _, a := range addrs {
		if names[strings.ToLower(strings.TrimSpace(a))] {
			out = append(out, a)
		}
	}
	return out, nil
}

// ModifyGroup: the response is the group without its members (encodeDistributionList, hideMembers).
func (s *AdminStore) ModifyGroup(ctx context.Context, id string, attrs admin.Attrs) (*admin.Group, error) {
	var rep struct {
		DL one[listObject] `json:"dl"`
	}
	if err := s.call(ctx, "ModifyDistributionList", map[string]any{"id": id, "a": attrList(attrs)}, &rep); err != nil {
		return nil, err
	}
	g := rep.DL.v.group()
	return &g, nil
}

// AddGroupAlias: account.ALIAS_EXISTS, or ACCOUNT_EXISTS, when the address is taken.
func (s *AdminStore) AddGroupAlias(ctx context.Context, id, alias string) error {
	return s.call(ctx, "AddDistributionListAlias", map[string]any{"id": id, "alias": alias}, nil)
}

// RenameGroup: the response is the group read again, without its members.
func (s *AdminStore) RenameGroup(ctx context.Context, id, newName string) (*admin.Group, error) {
	var rep struct {
		DL one[listObject] `json:"dl"`
	}
	if err := s.call(ctx, "RenameDistributionList", map[string]any{"id": id, "newName": newName}, &rep); err != nil {
		return nil, err
	}
	g := rep.DL.v.group()
	return &g, nil
}
