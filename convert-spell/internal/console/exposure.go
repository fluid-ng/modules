// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"context"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The rule of operation: an account that holds rights beyond its own domain lives in a domain where
// no other administrator has rights. Otherwise another administrator of that domain could take its
// place (a new password, the second factor reset) and its rights with it. The console shows it, on
// the administrator's sheet and when naming one: a warning, not a refusal.

// everyDomainAdmin: the rights every domain administrator receives on the global grant and on the
// classes of service (conception § 3.2); they do not count as beyond the domain.
var everyDomainAdmin = map[string]map[string]bool{
	admin.TargetGlobal: {"domainAdminZimletRights": true},
	admin.TargetCOS:    {"domainAdminCosRights": true, "listCos": true, "getCos": true, "assignCos": true},
}

type exposureView struct {
	l       *i18n.Lang
	Domain  string
	Outside []string // the rights held beyond the domain, in words
	Others  []string // who else holds rights on the domain
}

// outsideGrants: the rights held, directly or by a role, beyond the domain own.
func outsideGrants(l *i18n.Lang, own string, held []admin.Grant) []string {
	var out []string
	for _, g := range held {
		if g.Deny || everyDomainAdmin[g.TargetType][g.Right] {
			continue
		}
		var where string
		switch g.TargetType {
		case admin.TargetGlobal:
			where = l.T("global")
		case admin.TargetDomain:
			if strings.EqualFold(g.Target, own) {
				continue
			}
			where = l.Tf("domain %s", g.Target)
		case admin.TargetCOS:
			where = l.Tf("class %s", g.Target)
		case "zimlet":
			continue
		default:
			// An entry (account, list, resource) of the domain is the domain's; a server, the
			// configuration, or an entry of another domain is beyond it.
			if strings.Contains(g.Target, "@") && strings.EqualFold(domainPart(g.Target), own) {
				continue
			}
			where = strings.TrimSpace(g.TargetType + " " + g.Target)
		}
		w := g.Right + " (" + where + ")"
		if !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

// otherAdmins: who holds a right on the domain, other than the account: another account, a group
// (its members), or any other kind of grantee.
func otherAdmins(l *i18n.Lang, account string, grants []admin.Grant) []string {
	var out []string
	for _, g := range grants {
		if g.Deny || (g.GranteeType == admin.GranteeAccount && strings.EqualFold(g.Grantee, account)) {
			continue
		}
		who := granteeWords(l, g)
		if !slices.Contains(out, who) {
			out = append(out, who)
		}
	}
	return out
}

func granteeWords(l *i18n.Lang, g admin.Grant) string {
	switch {
	case g.GranteeType == admin.GranteeGroup:
		return l.Tf("the group %s", g.Grantee)
	case g.Grantee == "":
		return granteeLabelIn(l, g.GranteeType)
	}
	return g.Grantee
}

// exposure tells whether the account holds rights beyond its domain while others administer it; nil
// when not, or when the console cannot read the rights of the domain.
func (s *Server) exposure(ctx context.Context, account string, held []admin.Grant) *exposureView {
	own := strings.ToLower(domainPart(account))
	if own == "" {
		return nil
	}
	l := i18n.From(ctx)
	outside := outsideGrants(l, own, held)
	if len(outside) == 0 {
		return nil
	}
	grants, err := s.dir.Grants(ctx, admin.TargetDomain, own)
	if err != nil {
		return nil
	}
	others := otherAdmins(l, account, grants)
	if len(others) == 0 {
		return nil
	}
	return &exposureView{l: l, Domain: own, Outside: outside, Others: others}
}

// Text: the warning, in one sentence for the confirmation.
func (e *exposureView) Text() string {
	l := e.l
	if l == nil {
		l = i18n.Choose("fr")
	}
	return l.Tf("This account holds rights outside its domain %s (%s), while others administer this domain (%s): one of them could take its place, and these rights with it. An account that has rights beyond its domain lives in a domain that only the global administrators administer.",
		e.Domain, strings.Join(e.Outside, ", "), strings.Join(e.Others, ", "))
}
