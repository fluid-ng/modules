// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/gwadmin"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

// gwScope is what the console reads of Zimbra's administration port to judge a gesture of the MCP door and to name the accounts
// it reads (gwadmin.Scope): with the acting administrator's own token, for the time of the gesture, and nothing else.
type gwScope struct{ store *zimbra.AdminStore }

// appPasswordAttr is the attribute the gestures of an account stand for: closing an account closes its application passwords, and
// revokes its grants.
const appPasswordAttr = "zimbraFeatureAppSpecificPasswordsEnabled"

func (a gwScope) Domain(ctx context.Context, token, domain string) (gwadmin.Perim, error) {
	p, err := a.store.DomainPerimeter(admin.WithToken(ctx, token), domain)
	return gwadmin.Perim{See: p.See, Set: p.Set}, err
}

func (a gwScope) Account(ctx context.Context, token, id string) (gwadmin.Perim, error) {
	p, err := a.store.AccountPerimeter(admin.WithToken(ctx, token), id, appPasswordAttr)
	return gwadmin.Perim{See: p.See, Set: p.Set}, err
}

// Lookup reads one account: an address or an identifier, bounded as one reading is. The key goes in a SOAP request, not on the
// command line of a program: it needs no filtering for what zmprov would read as an option.
func (a gwScope) Lookup(ctx context.Context, token, key string) (string, string, error) {
	ctx, cancel := context.WithTimeout(admin.WithToken(ctx, token), lookupTime)
	defer cancel()
	return a.store.AccountByKey(ctx, key)
}

// lookupTime bounds one reading of an account.
const lookupTime = 20 * time.Second

func (a gwScope) Reach(ctx context.Context, token string) (gwadmin.Cover, error) {
	r, err := a.store.DelegateReach(admin.WithToken(ctx, token))
	c := gwadmin.Cover{Domains: map[string]gwadmin.Perim{}, AllDomains: r.AllDomains, ListDomains: r.ListDomains, ListAll: r.ListAll, Entries: r.Entries}
	for name, p := range r.Domains {
		c.Domains[name] = gwadmin.Perim{See: p.See, Set: p.Set}
	}
	return c, err
}

// Everyone is Accounts with the calendar resources of the domain.
func (a gwScope) Everyone(ctx context.Context, token, domain string, max int) (map[string]string, bool, error) {
	return a.store.AccountsAndResourcesIn(admin.WithToken(ctx, token), domain, max)
}

func (a gwScope) Accounts(ctx context.Context, token, domain string, max int) (map[string]string, bool, error) {
	return a.store.AccountsIn(admin.WithToken(ctx, token), domain, max)
}
