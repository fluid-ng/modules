// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

// Administrators and roles (docs/admin/conception.md, § 3.2 and § 4, slice 2), read through the
// administration API: SearchDirectory, GetDistributionList and GetAccountMembership of zm-mailbox
// (service/admin). The server shows each administrator what their rights let them see.

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// adminListAttrs: what the list of administrators shows, second factor included. The search applies
// the classes of service: the second factor is often required by the class rather than the account.
const adminListAttrs = "displayName,zimbraAccountStatus,zimbraIsAdminAccount,zimbraIsDelegatedAdminAccount," +
	"zimbraIsSystemAccount,zimbraTwoFactorAuthEnabled,zimbraFeatureTwoFactorAuthRequired,zimbraLastLogonTimestamp"

// maxListed bounds the lists of administrators and roles: there are a few dozen on a server.
const maxListed = 500

// Admins lists the accounts flagged global or delegated administrator.
func (s *AdminStore) Admins(ctx context.Context) ([]admin.Account, error) {
	var rep struct {
		Account []adminObject `json:"account"`
	}
	err := s.call(ctx, "SearchDirectory", map[string]any{
		"query": "(|(zimbraIsAdminAccount=TRUE)(zimbraIsDelegatedAdminAccount=TRUE))", "types": "accounts",
		"limit": maxListed, "sortBy": "name", "sortAscending": true, "applyCos": true, "attrs": adminListAttrs}, &rep)
	if err != nil {
		return nil, err
	}
	out := make([]admin.Account, 0, len(rep.Account))
	for _, a := range rep.Account {
		out = append(out, admin.Account{ID: a.ID, Name: a.Name, Attrs: a.attrs()})
	}
	return out, nil
}

// groupObject is a group as the administration API returns it: name, id, dynamic, attributes, and
// its members when asked for (dlm, one element per member).
type groupObject struct {
	adminObject
	Dynamic flag              `json:"dynamic"`
	DLM     []json.RawMessage `json:"dlm"`
}

func (g groupObject) group() admin.Group {
	out := admin.Group{ID: g.ID, Name: g.Name, Dynamic: bool(g.Dynamic), Attrs: g.attrs()}
	for _, m := range g.DLM {
		out.Members = append(out.Members, text(m))
	}
	out.Total = len(out.Members)
	return out
}

// AdminGroups lists the groups marked zimbraIsAdminGroup: the roles.
func (s *AdminStore) AdminGroups(ctx context.Context) ([]admin.Group, error) {
	var rep struct {
		DL []groupObject `json:"dl"`
	}
	err := s.call(ctx, "SearchDirectory", map[string]any{
		"query": "(zimbraIsAdminGroup=TRUE)", "types": "distributionlists,dynamicgroups",
		"limit": maxListed, "sortBy": "name", "sortAscending": true, "attrs": "zimbraIsAdminGroup,displayName,description"}, &rep)
	if err != nil {
		return nil, err
	}
	out := make([]admin.Group, 0, len(rep.DL))
	for _, g := range rep.DL {
		out = append(out, g.group())
	}
	return out, nil
}

// Group returns a group and its members (GetDistributionListRequest, limit 0: all of them). The
// server sends the members, with their total, only to whom may read zimbraMailForwardingAddress (member,
// for a dynamic group): no total means hidden members.
func (s *AdminStore) Group(ctx context.Context, name string) (*admin.Group, error) {
	var rep struct {
		DL    one[groupObject] `json:"dl"`
		Total json.RawMessage  `json:"total"`
	}
	if err := s.call(ctx, "GetDistributionList", map[string]any{"dl": map[string]any{"by": "name", "_content": name}}, &rep); err != nil {
		return nil, err
	}
	g := rep.DL.v.group()
	if n, err := strconv.Atoi(text(rep.Total)); err == nil {
		g.Total = n
	} else {
		g.Hidden = true
	}
	return &g, nil
}

// Memberships lists the groups of an account (GetAccountMembershipRequest). The server adds
// zimbraIsAdminGroup to each group that has it.
func (s *AdminStore) Memberships(ctx context.Context, account string) ([]admin.Membership, error) {
	var rep struct {
		DL []struct {
			groupObject
			Via string `json:"via"`
		} `json:"dl"`
	}
	if err := s.call(ctx, "GetAccountMembership", map[string]any{"account": map[string]any{"by": "name", "_content": account}}, &rep); err != nil {
		return nil, err
	}
	out := make([]admin.Membership, 0, len(rep.DL))
	for _, g := range rep.DL {
		out = append(out, admin.Membership{ID: g.ID, Name: g.Name, Via: g.Via, AdminGroup: g.attrs().Bool("zimbraIsAdminGroup")})
	}
	return out, nil
}

// CreateGroup creates a static distribution list (CreateDistributionListRequest). The server checks
// createDistributionList on the domain, and the right to set each attribute (checkSetAttrsOnCreate):
// zimbraIsAdminGroup among them.
func (s *AdminStore) CreateGroup(ctx context.Context, name string, attrs admin.Attrs) (*admin.Group, error) {
	var rep struct {
		DL one[groupObject] `json:"dl"`
	}
	if err := s.call(ctx, "CreateDistributionList", map[string]any{"name": name, "a": attrList(attrs)}, &rep); err != nil {
		return nil, err
	}
	g := rep.DL.v.group()
	return &g, nil
}

func memberList(members []string) []map[string]string {
	out := make([]map[string]string, 0, len(members))
	for _, m := range members {
		out = append(out, map[string]string{"_content": m})
	}
	return out
}

// AddGroupMembers: the server checks addDistributionListMember (addGroupMember for a dynamic group).
// A member already there is left as it is.
func (s *AdminStore) AddGroupMembers(ctx context.Context, groupID string, members []string) error {
	return s.call(ctx, "AddDistributionListMember", map[string]any{"id": groupID, "dlm": memberList(members)}, nil)
}

// RemoveGroupMembers: account.NO_SUCH_MEMBER when one is not a member.
func (s *AdminStore) RemoveGroupMembers(ctx context.Context, groupID string, members []string) error {
	return s.call(ctx, "RemoveDistributionListMember", map[string]any{"id": groupID, "dlm": memberList(members)}, nil)
}
