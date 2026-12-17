// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	netmail "net/mail"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// Who may see the account's free and busy times, and who may invite it, as Classic's
// « Autorisations » (ZmCalendarPrefsPage): two account rights, read and written as ACEs (GetRights,
// GrantRights, RevokeRights), as the delegates are.
const (
	RightFreeBusy = "viewFreeBusy"
	RightInvite   = "invite"
)

// RightsCalendar are the only rights the calendar's permissions write.
var RightsCalendar = []string{RightFreeBusy, RightInvite}

// Who may, in Classic's words (ZmSetting.ACL_*): GranteePublic, everyone, without an account too,
// which is also the server's answer without any ACE; GranteeAll, every account of the server;
// GranteeDomain, those of the account's domain; GranteeUser, the accounts and lists named; and
// GranteeNone, nobody, a denial to every account (-all).
const GranteeNone = "none"

// granteesManaged are the grantees these permissions read and write. Another one (an external
// guest, a key, a class of service…), set elsewhere, is left as it is.
var granteesManaged = []string{GranteePublic, GranteeAll, GranteeDomain, GranteeUser, GranteeGroup}

// MaxGrantees bounds the accounts and lists named for one right.
const MaxGrantees = 100

// ACE is a right the account gave: to whom (Type, and Grantee for usr, grp and dom), allowed or
// denied. The server keeps one per right and grantee: a new one on the same key replaces the old.
type ACE struct {
	Right, Type, Grantee string
	Deny                 bool
}

func (a ACE) key() string { return a.Right + "\x00" + a.Type + "\x00" + strings.ToLower(a.Grantee) }

// Permission is who may, for one right.
type Permission struct {
	Who   string   // one of the Grantee constants
	Users []string // for GranteeUser: the accounts and lists named
}

// PermissionOf reads who may from the ACEs of one right, as Classic's getGranteeType: an allowance
// to everyone wins, then to every account, then to people named, then to the domain; a denial to
// everyone with no one named is nobody; and nothing at all is the server's default, everyone. The
// order of the ACEs does not count, nor do the grantees not managed here.
func PermissionOf(right string, aces []ACE) Permission {
	allowed, denied := map[string]bool{}, map[string]bool{}
	var users []string
	for _, a := range aces {
		if a.Right != right {
			continue
		}
		t := a.Type
		if t == GranteeGroup {
			t = GranteeUser
		}
		if a.Deny {
			denied[t] = true
			continue
		}
		allowed[t] = true
		if t == GranteeUser {
			users = append(users, strings.ToLower(a.Grantee))
		}
	}
	switch {
	case allowed[GranteePublic]:
		return Permission{Who: GranteePublic}
	case allowed[GranteeAll]:
		return Permission{Who: GranteeAll}
	case allowed[GranteeUser]:
		slices.Sort(users)
		return Permission{Who: GranteeUser, Users: slices.Compact(users)}
	case allowed[GranteeDomain]:
		return Permission{Who: GranteeDomain}
	case denied[GranteePublic] || denied[GranteeAll]:
		return Permission{Who: GranteeNone}
	}
	return Permission{Who: GranteePublic}
}

// same says whether two permissions let the same people.
func (p Permission) same(o Permission) bool {
	return p.Who == o.Who && (p.Who != GranteeUser || slices.Equal(p.Users, o.Users))
}

// aces are the ACEs that write a permission; domain is the account's. Every choice but everyone
// carries an explicit denial for anyone without an account (-pub), whatever the default resolves
// to; it reads the same in Classic, and choosing everyone replaces it (same right and grantee).
func (p Permission) aces(right, domain string) []ACE {
	anonymous := ACE{Right: right, Type: GranteePublic, Deny: true}
	switch p.Who {
	case GranteePublic:
		return []ACE{{Right: right, Type: GranteePublic}}
	case GranteeAll:
		return []ACE{{Right: right, Type: GranteeAll}, anonymous}
	case GranteeDomain:
		return []ACE{{Right: right, Type: GranteeDomain, Grantee: domain}, anonymous}
	case GranteeNone:
		return []ACE{{Right: right, Type: GranteeAll, Deny: true}, anonymous}
	}
	var out []ACE
	for _, u := range p.Users {
		out = append(out, ACE{Right: right, Type: GranteeUser, Grantee: u})
	}
	return append(out, anonymous)
}

// Changes are the writes that take one right from what the server has to what is wanted: grant
// first what is new, then revoke what was and is not any more. A key just granted is never revoked:
// the server replaced its old ACE. When the permission is the same, nothing is written, not even the
// ACEs an administrator set beside it.
func Changes(right string, current []ACE, want Permission, domain string) (grant, revoke []ACE) {
	if PermissionOf(right, current).same(want) {
		return nil, nil
	}
	have := map[string]ACE{}
	for _, a := range current {
		if a.Right == right {
			have[a.key()] = a
		}
	}
	kept := map[string]bool{}
	for _, a := range want.aces(right, domain) {
		k := a.key()
		if a.Type == GranteeUser {
			// A list the server keeps as such stays as it is.
			if g, ok := have[right+"\x00"+GranteeGroup+"\x00"+strings.ToLower(a.Grantee)]; ok && !g.Deny {
				kept[g.key()] = true
				continue
			}
		}
		kept[k] = true
		if old, ok := have[k]; !ok || old.Deny != a.Deny {
			grant = append(grant, a)
		}
	}
	for _, a := range current {
		if a.Right == right && slices.Contains(granteesManaged, a.Type) && !kept[a.key()] {
			revoke = append(revoke, a)
		}
	}
	return grant, revoke
}

// Unmanaged says whether some ACE of these rights names a grantee the permissions leave as they
// are: set elsewhere, it still counts.
func Unmanaged(aces []ACE) bool {
	return slices.ContainsFunc(aces, func(a ACE) bool {
		return slices.Contains(RightsCalendar, a.Right) && !slices.Contains(granteesManaged, a.Type)
	})
}

// ReadGrantees reads the accounts and lists named, one a line or separated by commas: me, the
// account itself, is left out, as are repeats.
func ReadGrantees(l *i18n.Lang, typed, me string) ([]string, string) {
	var out []string
	seen := map[string]bool{strings.ToLower(me): true}
	for _, line := range strings.FieldsFunc(typed, func(r rune) bool { return r == '\n' || r == ',' || r == ';' }) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		a, err := netmail.ParseAddress(line)
		if err != nil {
			return nil, l.Tf("This address is not valid: %s", line)
		}
		address := strings.ToLower(a.Address)
		if seen[address] {
			continue
		}
		seen[address] = true
		out = append(out, address)
	}
	if len(out) > MaxGrantees {
		return nil, l.Tf("Name at most %d people or lists.", MaxGrantees)
	}
	slices.Sort(out)
	return out, ""
}
