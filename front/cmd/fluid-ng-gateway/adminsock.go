// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	gateadmin "github.com/fluid-ng/modules/front/internal/gateway/admin"
	"github.com/fluid-ng/modules/front/internal/gateway/adminapi"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

// adminAccess is what the administration socket asks of Zimbra's administration port, and all it asks: it proves the token the
// console passes (a global administrator's administration token, in two calls: zimbra.AdminStore.ProveGlobalAdmin), and reads
// the accounts the gestures name (GetAccountRequest, with the same token, for the time of the request). The service runs no
// program: zmprov, which the command line runs as the Zimbra user, is out of reach of its unit. Nothing of the token is kept.
type adminAccess struct{ store *zimbra.AdminStore }

func (c *config) adminAccess() (*adminAccess, error) {
	client, err := zimbra.NewAdminClient(c.AdminSOAP, c.ServerName, c.CAFile)
	if err != nil {
		return nil, err
	}
	return &adminAccess{zimbra.NewAdminStore(client)}, nil
}

// Verify is adminapi.Verifier: the token of a global administrator, or of a delegated one (judged object by object, Scope).
func (a *adminAccess) Verify(ctx context.Context, token string) (adminapi.Identity, error) {
	who, err := a.store.ProveAdmin(admin.WithToken(ctx, token))
	if errors.Is(err, zimbra.ErrNotAdmin) || errors.Is(err, admin.ErrSession) {
		err = adminapi.ErrNotAdmin // the token is the one at fault, not the port
	}
	return adminapi.Identity{ID: who.ID, Name: who.Name, Delegated: who.Delegated}, err
}

// appPasswordAttr is the attribute the gestures of an account stand for: closing an account closes its application passwords, and
// revokes its grants.
const appPasswordAttr = "zimbraFeatureAppSpecificPasswordsEnabled"

// Domain is adminapi.Scope: what the server says the administrator may do on a domain (getDomain, modifyDomain).
func (a *adminAccess) Domain(ctx context.Context, token, domain string) (adminapi.Perim, error) {
	p, err := a.store.DomainPerimeter(admin.WithToken(ctx, token), domain)
	return adminapi.Perim{See: p.See, Set: p.Set}, err
}

// Account is adminapi.Scope: the same, on an account read by its identifier, for the attribute above.
func (a *adminAccess) Account(ctx context.Context, token, id string) (adminapi.Perim, error) {
	p, err := a.store.AccountPerimeter(admin.WithToken(ctx, token), id, appPasswordAttr)
	return adminapi.Perim{See: p.See, Set: p.Set}, err
}

// Lookup reads an account by one of its addresses or by its identifier, as the command line's lookup does (the same refusals of a
// key that is neither, the same error for an account it cannot read, never a fall back to the address given), through the
// administration port instead of zmprov.
func (a *adminAccess) Lookup(ctx context.Context, token, key string) (gateadmin.Account, error) {
	if err := lookupKey(key); err != nil {
		return gateadmin.Account{}, err
	}
	ctx, cancel := context.WithTimeout(admin.WithToken(ctx, token), adminLookupTime)
	defer cancel()
	id, name, err := a.store.AccountByKey(ctx, key)
	switch {
	case errors.Is(err, zimbra.ErrNoSuchAccount):
		return gateadmin.Account{}, i18n.Errorf("the administration port does not read the account %s: there is no such account", key)
	case errors.Is(err, admin.ErrSession), isRefused(err):
		return gateadmin.Account{}, i18n.Errorf("the administration port does not read the account %s: it refuses the administrator", key)
	case err != nil:
		return gateadmin.Account{}, i18n.Errorf("the administration port does not read the account %s: it does not answer as expected", key)
	}
	return gateadmin.Account{ID: id, Name: name}, nil
}

// adminLookupTime bounds one lookup through the administration port.
const adminLookupTime = 20 * time.Second

func isRefused(err error) bool {
	var refused *admin.Refused
	return errors.As(err, &refused)
}

// Reach is adminapi.Scope: where the administrator has rights, in the one reading GetAllEffectiveRights gives.
func (a *adminAccess) Reach(ctx context.Context, token string) (adminapi.Cover, error) {
	r, err := a.store.DelegateReach(admin.WithToken(ctx, token))
	c := adminapi.Cover{Domains: map[string]adminapi.Perim{}, AllDomains: r.AllDomains, ListDomains: r.ListDomains, ListAll: r.ListAll, Entries: r.Entries}
	for name, p := range r.Domains {
		c.Domains[name] = adminapi.Perim{See: p.See, Set: p.Set}
	}
	return c, err
}

// Accounts is adminapi.Scope: the accounts a domain has today, by the administrator's own search, to the end.
func (a *adminAccess) Accounts(ctx context.Context, token, domain string, max int) (map[string]string, bool, error) {
	return a.store.AccountsIn(admin.WithToken(ctx, token), domain, max)
}
