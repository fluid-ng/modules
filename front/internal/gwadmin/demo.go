// SPDX-License-Identifier: AGPL-3.0-or-later

package gwadmin

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/wire"
)

// Demo is a gateway in memory, for the demonstration console and its tests: the same rules as the real one (a domain open once, a
// policy on an open domain only, a closure that removes the grants, a reopening that gives none back), none of its files.
type Demo struct {
	mu      sync.Mutex
	now     func() time.Time
	idOf    func(address string) string
	domains map[string]wire.WireDomain
	closed  map[string]string // address -> id
	active  map[string]string // id -> address
	grants  []wire.WireGrant
	seq     int
	stalled bool // answers nothing: each call waits for its context to end
	secret  bool // the grants made from now on hold an MCP secret: the list says so
}

// NewDemo makes a demonstration gateway with exemple.test open under 90 days and without the shared folders, and two grants of
// the account camille.bernard@exemple.test, which its user has activated. idOf gives the identifier of an account by its address.
func NewDemo(now func() time.Time, idOf func(address string) string) *Demo {
	d := &Demo{now: now, idOf: idOf, closed: map[string]string{}, active: map[string]string{},
		domains: map[string]wire.WireDomain{"exemple.test": {Name: "exemple.test", MaxDays: 90}}}
	const who = "camille.bernard@exemple.test"
	d.active[idOf(who)] = who
	for _, name := range []string{"Assistant de recherche", "Résumé du matin"} {
		d.add(who, name, false)
	}
	return d
}

func (d *Demo) add(address, name string, shares bool) {
	d.seq++
	t := d.now()
	id := strings.Repeat(string(rune('a'+d.seq%6)), 31) + string(rune('0'+d.seq%10))
	d.grants = append(d.grants, wire.WireGrant{ID: id, Account: d.idOf(address), Address: address, Name: name, Scopes: []string{"mail.search", "mail.read"},
		Shares: shares, Created: t.Add(-48 * time.Hour), Expires: t.Add(30 * 24 * time.Hour), End: t.Add(30 * 24 * time.Hour), Live: true,
		Credential: wire.CredentialAppPassword})
}

// UseSecrets makes the demonstration gateway say its new grants hold an MCP secret.
func (d *Demo) UseSecrets() {
	d.mu.Lock()
	d.secret = true
	d.mu.Unlock()
}

// AddSecret gives an account a grant that holds an MCP secret.
func (d *Demo) AddSecret(address, name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.add(address, name, false)
	d.grants[len(d.grants)-1].Credential = wire.CredentialMCP
}

func (d *Demo) Available() bool { return true }

// Stall makes the demonstration gateway answer nothing: each call waits for its context to end, as a socket that is there and
// does not answer does.
func (d *Demo) Stall() {
	d.mu.Lock()
	d.stalled = true
	d.mu.Unlock()
}

func (d *Demo) wait(ctx context.Context) error {
	d.mu.Lock()
	stalled := d.stalled
	d.mu.Unlock()
	if !stalled {
		return nil
	}
	<-ctx.Done()
	return ctx.Err()
}

func (d *Demo) Health(ctx context.Context) error { return d.wait(ctx) }

func (d *Demo) denied(c Caller) error {
	if c.Token == "" {
		return &Error{Status: http.StatusUnauthorized, Code: CodeNoToken}
	}
	return nil
}

func accountsOf(m map[string]string, byID bool) []wire.WireAccount {
	out := []wire.WireAccount{}
	for k, v := range m {
		if byID {
			out = append(out, wire.WireAccount{ID: k, Address: v})
		} else {
			out = append(out, wire.WireAccount{ID: v, Address: k})
		}
	}
	slices.SortFunc(out, func(a, b wire.WireAccount) int { return strings.Compare(a.Address, b.Address) })
	return out
}

func (d *Demo) door() *wire.WireDoor {
	w := &wire.WireDoor{Domains: []wire.WireDomain{}, Closed: []string{}, Active: accountsOf(d.active, true)}
	for _, dom := range d.domains {
		w.Domains = append(w.Domains, dom)
	}
	slices.SortFunc(w.Domains, func(a, b wire.WireDomain) int { return strings.Compare(a.Name, b.Name) })
	w.Closure = accountsOf(d.closed, false)
	return w
}

func (d *Demo) List(ctx context.Context, c Caller) (wire.ListAnswer, error) {
	if err := d.wait(ctx); err != nil {
		return wire.ListAnswer{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.denied(c); err != nil {
		return wire.ListAnswer{}, err
	}
	grants := slices.Clone(d.grants)
	for i := range grants {
		grants[i].Live = d.now().Before(grants[i].End) // alive until its end, the bound its domain's ceiling gives
	}
	kind := wire.CredentialAppPassword
	if d.secret {
		kind = wire.CredentialMCP
	}
	return wire.ListAnswer{Door: d.door(), Grants: grants, Credential: kind}, nil
}

// drop removes the grants that match, and returns them as a closure says them.
func (d *Demo) drop(match func(wire.WireGrant) bool, why string) []wire.WireRevoked {
	out := []wire.WireRevoked{}
	d.grants = slices.DeleteFunc(d.grants, func(g wire.WireGrant) bool {
		if !match(g) {
			return false
		}
		out = append(out, wire.WireRevoked{ID: g.ID, Account: g.Account, Address: g.Address, Name: g.Name, Why: why, Credential: g.Credential})
		return true
	})
	return out
}

func (d *Demo) Door(ctx context.Context, c Caller, verb string, b wire.DoorBody) (wire.DoorAnswer, error) {
	if err := d.wait(ctx); err != nil {
		return wire.DoorAnswer{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.denied(c); err != nil {
		return wire.DoorAnswer{}, err
	}
	ans := wire.DoorAnswer{Early: []wire.WireNote{}, Late: []wire.WireNote{}, Revoked: []wire.WireRevoked{}}
	cur, open := d.domains[b.Domain]
	switch {
	case b.Domain != "" && verb == VerbOpen:
		if open {
			return ans, &Error{Status: http.StatusConflict, Code: CodeAlreadyOpen}
		}
		d.domains[b.Domain] = wire.WireDomain{Name: b.Domain, Shares: b.Shares != nil && *b.Shares, MaxDays: 365}
		if b.MaxDays != nil {
			dom := d.domains[b.Domain]
			dom.MaxDays = *b.MaxDays
			d.domains[b.Domain] = dom
		}
	case b.Domain != "" && verb == VerbPolicy:
		if !open {
			return ans, &Error{Status: http.StatusConflict, Code: CodeNotOpen}
		}
		if b.Shares != nil {
			if cur.Shares && !*b.Shares {
				ans.Revoked = d.drop(func(g wire.WireGrant) bool { return g.Shares && strings.HasSuffix(g.Address, "@"+b.Domain) }, "domain_policy")
			}
			cur.Shares = *b.Shares
		}
		if b.MaxDays != nil {
			cur.MaxDays = *b.MaxDays
		}
		d.domains[b.Domain] = cur
	case b.Domain != "":
		delete(d.domains, b.Domain)
		ans.Revoked = d.drop(func(g wire.WireGrant) bool { return strings.HasSuffix(g.Address, "@"+b.Domain) }, "domain_closed")
		for id, addr := range d.active {
			if strings.HasSuffix(addr, "@"+b.Domain) {
				delete(d.active, id)
			}
		}
	case verb == VerbClose:
		d.closed[b.Account] = d.idOf(b.Account)
		delete(d.active, d.idOf(b.Account))
		ans.Revoked = d.drop(func(g wire.WireGrant) bool { return g.Address == b.Account }, "account_closed")
	default:
		if _, was := d.closed[b.Account]; !was {
			ans.Early = append(ans.Early, wire.WireNote{Kind: "not_closed", Name: b.Account})
		}
		delete(d.closed, b.Account)
		ans.Late = append(ans.Late, wire.WireNote{Kind: "opens_on_activation"})
	}
	ans.Door = d.door()
	return ans, nil
}

func (d *Demo) Revoke(ctx context.Context, c Caller, b wire.RevokeBody) (wire.RevokeAnswer, error) {
	if err := d.wait(ctx); err != nil {
		return wire.RevokeAnswer{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.denied(c); err != nil {
		return wire.RevokeAnswer{}, err
	}
	ans := wire.RevokeAnswer{Revoked: d.drop(func(g wire.WireGrant) bool {
		return (b.ID != "" && g.ID == b.ID) || (b.ID == "" && g.Address == b.Account && (b.Name == "" || g.Name == b.Name) &&
			(b.Credential == "" || b.Credential == g.Credential))
	}, "")}
	if b.ID != "" && len(ans.Revoked) == 0 {
		return ans, &Error{Status: http.StatusNotFound, Code: CodeNoGrant}
	}
	return ans, nil
}

// Hold bounds a grant's end at end, before its own, as a domain's ceiling does: the demonstration of an access the ceiling holds.
func (d *Demo) Hold(id string, end time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := range d.grants {
		if d.grants[i].ID == id {
			d.grants[i].End = end
		}
	}
}

// Count is the number of accesses the demonstration gateway holds, asked without a call: it answers when the gateway is stalled.
func (d *Demo) Count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.grants)
}
