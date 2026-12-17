// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// demoRight is a right of the demo: what GetAllRights says of it (its type, the type of entry it bears
// on, a description), and the target types on which it can be granted, as the rights files of Zimbra
// FOSS say (store-conf/conf/rights): account and domain rights on a domain or the global grant, COS
// rights on a COS or the global grant, server rights on the global grant only. A right on one
// attribute (set.account.…) is not declared: it can be granted, and GetAllRights never lists it.
type demoRight struct {
	typ, target, desc string
	on                []string
}

var (
	onDomain = []string{admin.TargetDomain, admin.TargetGlobal}
	onCOS    = []string{admin.TargetCOS, admin.TargetGlobal}
	onGlobal = []string{admin.TargetGlobal}
	onDL     = []string{admin.TargetDL}
	onDLUp   = []string{admin.TargetDL, admin.TargetDomain, admin.TargetGlobal}
)

// userRights: the rights a server declares userRight="1". Without canDelegate, they go to any
// account or group, not only to administrators (RightCommand.validateGrant): ownDistList, the owners of
// a list, and sendToDistList, who may write to it, which also goes to a domain, to all,
// to anyone, to an outside domain or address.
var userRights = map[string]bool{"ownDistList": true, "sendToDistList": true}

// The fixed ids of the grantees all and pub (GuestAccount.GUID_AUTHUSER, GUID_PUBLIC).
const (
	guidAuthUser = "00000000-0000-0000-0000-000000000000"
	guidPublic   = "99999999-9999-9999-9999-999999999999"
)

// demoRights: the descriptions are the demo's own; a server gives its own, in the language of the
// administrator's session when it has it.
var demoRights = map[string]demoRight{
	"domainAdminRights":                    {"combo", "domain", "Administrer le domaine : comptes, listes, ressources", onDomain},
	"domainAdminDistributionListRights":    {"combo", "dl", "Administrer les listes de distribution", onDomain},
	"createAccount":                        {"preset", "domain", "Créer des comptes dans le domaine", onDomain},
	"createAlias":                          {"preset", "domain", "Créer des alias dans le domaine", onDomain},
	"createDistributionList":               {"preset", "domain", "Créer des listes de distribution", onDomain},
	"createCalendarResource":               {"preset", "domain", "Créer des ressources d'agenda", onDomain},
	"getDomain":                            {"getAttrs", "domain", "Lire tous les attributs du domaine", onDomain},
	"modifyDomain":                         {"setAttrs", "domain", "Modifier tous les attributs du domaine", onDomain},
	"listAccount":                          {"preset", "account", "Lister les comptes", onDomain},
	"getAccountInfo":                       {"preset", "account", "Trouver un compte par son nom, sans ses attributs", onDomain},
	"getAccount":                           {"getAttrs", "account", "Lire tous les attributs d'un compte", onDomain},
	"getAccountMembership":                 {"preset", "account", "Voir les listes dont un compte est membre", onDomain},
	"setAccountPassword":                   {"preset", "account", "Changer le mot de passe d'un compte", onDomain},
	"modifyAccount":                        {"setAttrs", "account", "Modifier tous les attributs d'un compte", onDomain},
	"renameAccount":                        {"preset", "account", "Renommer un compte", onDomain},
	"deleteAccount":                        {"preset", "account", "Supprimer un compte et sa boîte", onDomain},
	"addAccountAlias":                      {"preset", "account", "Ajouter un alias à un compte", onDomain},
	"removeAccountAlias":                   {"preset", "account", "Retirer un alias d'un compte", onDomain},
	"adminLoginAs":                         {"preset", "account", "Ouvrir la boîte d'un compte en son nom", onDomain},
	"set.account.zimbraAccountStatus":      {"setAttrs", "account", "", onDomain},
	"set.account.zimbraPasswordMustChange": {"setAttrs", "account", "", onDomain},
	// The five rights of the second factor's reset, that the model « Admin de domaine » grants.
	"set.account.zimbraTwoFactorAuthEnabled":               {"setAttrs", "account", "", onDomain},
	"set.account.zimbraTwoFactorAuthSecret":                {"setAttrs", "account", "", onDomain},
	"set.account.zimbraTwoFactorAuthScratchCodes":          {"setAttrs", "account", "", onDomain},
	"set.account.zimbraAppSpecificPassword":                {"setAttrs", "account", "", onDomain},
	"set.account.zimbraTwoFactorAuthTrustedDevices":        {"setAttrs", "account", "", onDomain},
	"set.account.zimbraFeatureAppSpecificPasswordsEnabled": {"setAttrs", "account", "", onDomain},
	"viewGrants": {"getAttrs", "account,calresource,cos,dl,domain,global", "Voir les droits accordés sur l'entrée",
		[]string{admin.TargetDomain, admin.TargetCOS, admin.TargetGlobal}},
	"domainAdminCosRights":    {"combo", "cos", "Voir et attribuer la classe (admin de domaine)", onCOS},
	"assignCos":               {"preset", "cos", "Attribuer la classe aux comptes", onCOS},
	"listCos":                 {"preset", "cos", "Lister les classes de service", onCOS},
	"getCos":                  {"getAttrs", "cos", "Lire tous les attributs de la classe", onCOS},
	"getServerStats":          {"preset", "server", "Lire les statistiques des serveurs", onGlobal},
	"getServiceStatus":        {"preset", "server", "Lire l'état des services", onGlobal},
	"listServer":              {"preset", "server", "Lister les serveurs", onGlobal},
	"domainAdminZimletRights": {"combo", "zimlet", "Les zimlets des administrateurs de domaine", onGlobal},
	"ownDistList":             {"preset", "dl", "Être propriétaire de la liste", onDL},
	"sendToDistList":          {"preset", "dl", "Écrire à la liste", onDLUp},
}

// RightCatalog: the declared rights of the demo that can be granted on the target type. Every
// administrator may read it, as on a server.
func (d *Directory) RightCatalog(ctx context.Context, targetType string) ([]admin.RightInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, err := d.me(ctx); err != nil {
		return nil, err
	}
	var out []admin.RightInfo
	for name, r := range demoRights {
		// GetAllRights gives the admin rights unless rightClass asks otherwise (GetAllRightsRequest):
		// ownDistList, a user right, is not among them.
		if strings.Contains(name, ".") || userRights[name] || !slices.Contains(r.on, targetType) {
			continue
		}
		out = append(out, admin.RightInfo{Name: name, Type: r.typ, TargetType: r.target, Desc: r.desc})
	}
	slices.SortFunc(out, func(a, b admin.RightInfo) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// seedGrants: what conception § 3.2 and § 6.2 set up, on the demo's accounts.
func (d *Directory) seedGrants() {
	add := func(targetType, target, grantee, right string) {
		g := admin.Grant{TargetType: targetType, Target: target, GranteeType: admin.GranteeAccount, Grantee: grantee, Right: right}
		if a := d.accounts[grantee]; a != nil {
			g.GranteeID = a.ID
		}
		d.grants = append(d.grants, g)
	}
	add(admin.TargetDomain, "filiale.test", "domaine@filiale.test", "domainAdminRights")
	add(admin.TargetCOS, "default", "domaine@filiale.test", "domainAdminCosRights")
	add(admin.TargetGlobal, "", "domaine@filiale.test", "domainAdminZimletRights")
	for _, r := range []string{"getServerStats", "getServiceStatus", "listServer"} {
		add(admin.TargetGlobal, "", "zcs-ng-exporter@exemple.test", r)
	}
	// The role « Assistance » of conception § 3.2, held by a group.
	for _, r := range []string{"setAccountPassword", "listAccount", "getAccountInfo", "set.account.zimbraAccountStatus"} {
		d.grants = append(d.grants, admin.Grant{TargetType: admin.TargetDomain, Target: "exemple.test", GranteeType: admin.GranteeGroup,
			Grantee: "support@exemple.test", GranteeID: d.groups["support@exemple.test"].ID, Right: r})
	}
}

// target checks that a domain or a COS exists, as TargetType.lookupTarget does.
func (d *Directory) target(targetType, target string) error {
	switch targetType {
	case admin.TargetGlobal:
		return nil
	case admin.TargetDomain:
		if d.domains[strings.ToLower(target)] == nil {
			return admin.ErrNotFound
		}
		return nil
	case admin.TargetCOS:
		if d.cos[strings.ToLower(target)] == nil {
			return admin.ErrNotFound
		}
		return nil
	case admin.TargetDL:
		if d.groupByAddr(strings.ToLower(target)) == nil {
			return fmt.Errorf("%w (account.NO_SUCH_DISTRIBUTION_LIST)", admin.ErrNotFound)
		}
		return nil
	}
	return &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "invalid target type: " + targetType}
}

func sameTarget(g admin.Grant, targetType, target string) bool {
	return g.TargetType == targetType && strings.EqualFold(g.Target, target)
}

// Grants: viewGrants is reading zimbraACE. A delegated administrator of the demo reads every
// attribute of the domains it administers (getDomain, in domainAdminRights) and of their lists
// (getDistributionList, in domainAdminDistributionListRights), and nothing elsewhere.
func (d *Directory) Grants(ctx context.Context, targetType, target string) ([]admin.Grant, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	if err := d.target(targetType, target); err != nil {
		return nil, err
	}
	if !global(me) && !d.readsGrants(me, targetType, target) {
		return nil, refused("viewGrants", targetType, target)
	}
	var out []admin.Grant
	for _, g := range d.grants {
		if sameTarget(g, targetType, target) {
			out = append(out, g)
		}
	}
	admin.SortGrants(out)
	return out, nil
}

// check replays the checks of RightCommand: the right exists and fits the target, the grantee is a
// delegated administrator (never a global one, never a plain account), the granter may grant.
func (d *Directory) check(me *admin.Account, g admin.Grant, revoking bool) error {
	r, ok := demoRights[g.Right]
	where := r.on
	if !ok {
		return &admin.Invalid{Code: "account.NO_SUCH_RIGHT", Reason: "no such right: " + g.Right}
	}
	if err := d.target(g.TargetType, g.Target); err != nil {
		return err
	}
	if !slices.Contains(where, g.TargetType) {
		return &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "right " + g.Right + " cannot be granted on a " +
			g.TargetType + " entry. It can only be granted on target types: " + strings.Join(where, ",")}
	}
	if !revoking {
		adminGrantee := !userRights[g.Right] || g.CanDelegate
		switch g.GranteeType {
		case admin.GranteeAccount:
			a := d.accounts[strings.ToLower(g.Grantee)]
			if a == nil {
				return &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "cannot find grantee by name: " + g.Grantee}
			}
			if adminGrantee && (global(a) || !a.Attrs.Bool("zimbraIsDelegatedAdminAccount")) {
				return &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "grantee for admin right or for user right with " +
					"the canDelegate modifier must be a delegated admin account or admin group, it cannot be a global admin " +
					"account or a regular user account."}
			}
		case admin.GranteeGroup:
			gr := d.groups[strings.ToLower(g.Grantee)]
			if gr == nil {
				return &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "cannot find grantee by name: " + g.Grantee}
			}
			if adminGrantee && !gr.AdminGroup() {
				return &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "grantee for admin right or for user right with " +
					"the canDelegate modifier must be a delegated admin account or admin group, it cannot be a global admin " +
					"account or a regular user account."}
			}
		case admin.GranteeDomain, admin.GranteeAll, admin.GranteePublic, admin.GranteeExtDomain, admin.GranteeEmail:
			if adminGrantee {
				return &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "grantee type " + g.GranteeType + " is not allowed for admin right"}
			}
			switch g.GranteeType {
			case admin.GranteeDomain:
				if d.domains[strings.ToLower(g.Grantee)] == nil {
					return &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "cannot find grantee by name: " + g.Grantee}
				}
			case admin.GranteeExtDomain, admin.GranteeEmail:
				if strings.TrimSpace(g.Grantee) == "" {
					return &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "missing grantee name"}
				}
			}
		default:
			return &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "grantee type " + g.GranteeType + " is not allowed for admin right"}
		}
	}
	if !global(me) {
		verb := "grant"
		if revoking {
			verb = "revoke"
		}
		return &admin.Refused{Reason: "insufficient right to " + verb + " '" + g.Right + "' right"}
	}
	return nil
}

func sameGrant(a, b admin.Grant) bool {
	return sameTarget(a, b.TargetType, b.Target) && a.GranteeType == b.GranteeType && strings.EqualFold(a.Grantee, b.Grantee) &&
		a.Right == b.Right
}

// GrantRight: a grant with the same grantee and right on the same target takes the new modifiers,
// as ACLUtil.grantRight does.
func (d *Directory) GrantRight(ctx context.Context, g admin.Grant) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return err
	}
	if err := d.check(me, g, false); err != nil {
		return err
	}
	g = nameless(g)
	g.Grantee = strings.ToLower(g.Grantee)
	switch g.GranteeType {
	case admin.GranteeGroup:
		g.GranteeID = d.groups[g.Grantee].ID
	case admin.GranteeAccount:
		g.GranteeID = d.accounts[g.Grantee].ID
	case admin.GranteeDomain:
		g.GranteeID = d.domains[g.Grantee].ID
	case admin.GranteeAll:
		g.GranteeID = guidAuthUser
	case admin.GranteePublic:
		g.GranteeID = guidPublic
	default: // edom, email: the name is the id (RightCommand.grantRight)
		g.GranteeID = g.Grantee
	}
	if i := slices.IndexFunc(d.grants, func(x admin.Grant) bool { return sameGrant(x, g) }); i >= 0 {
		d.grants[i] = g
		return nil
	}
	d.grants = append(d.grants, g)
	return nil
}

// RevokeRight needs the same modifiers as the grant: account.NO_SUCH_GRANT otherwise.
func (d *Directory) RevokeRight(ctx context.Context, g admin.Grant) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return err
	}
	if err := d.check(me, g, true); err != nil {
		return err
	}
	g = nameless(g)
	i := slices.IndexFunc(d.grants, func(x admin.Grant) bool {
		return sameGrant(x, g) && x.Deny == g.Deny && x.CanDelegate == g.CanDelegate
	})
	if i < 0 {
		return admin.ErrNotFound
	}
	d.grants = slices.Delete(d.grants, i, i+1)
	return nil
}

// nameless drops the name of all and pub, which the server ignores: a grant to them has none.
func nameless(g admin.Grant) admin.Grant {
	if g.GranteeType == admin.GranteeAll || g.GranteeType == admin.GranteePublic {
		g.Grantee = ""
	}
	return g
}

// readsGrants: a delegated administrator reads the grants of the domains it administers and of their
// lists.
func (d *Directory) readsGrants(me *admin.Account, targetType, target string) bool {
	switch targetType {
	case admin.TargetDomain:
		return d.administers(me, target)
	case admin.TargetDL:
		_, dom, _ := strings.Cut(target, "@")
		return dom != "" && d.administers(me, dom)
	}
	return false
}
