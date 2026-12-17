// SPDX-License-Identifier: AGPL-3.0-or-later

package grant

import (
	"errors"
	"slices"
	"strings"
	"time"
)

// DoorVersion is the door's format. The door is always written with it: the first format had no
// version, and a gateway of that format refuses a door with a field it does not know, so that it
// closes the door for everyone rather than read a door it does not understand.
const DoorVersion = 2

// MaxDaysCeiling bounds the longest grant a domain allows, in days. It is also a domain's
// default.
const MaxDaysCeiling = 365

// Door says for which accounts the gateway serves tokens. Nothing is open at installation: the
// administrator opens a domain, with its policy, and an account of an open domain is open once its
// user has activated MCP in the webmail's preferences. The administrator can close one account; a
// closure always wins, whatever opens its domain, now or later, until the administrator reopens
// that account itself.
//
// An account is kept by its identifier in the core, which a rename keeps, with the address it had
// then. Closed are the accounts closed by their address alone, before identifiers were kept: they
// still count.
//
// The door serves a grant only when it was made during the current activation of its account: each
// activation lists the grants made since it began (Activation). An account deactivated, then
// activated again, starts with none, so that nothing made before serves again, whatever is left in
// the store: a file a closure could not read, a file put back from a backup, a grant of the first
// format. No clock is compared: two events of the same second are told apart all the same.
//
// The door's file holds the domains and the closures; each activation has its own file
// (activationFile), so that the door's stays small whatever the number of accounts active. A Door
// read for one account (Store.DoorFor) holds that account's activation alone: it answers for that
// account, and no other.
type Door struct {
	Version    int       `json:"version"`
	Domains    []Domain  `json:"domains,omitempty"`
	Closed     []string  `json:"closed,omitempty"`
	ClosedByID []Account `json:"closed_by_id,omitempty"`
	// Active are the activations read with the door: every one (Store.Door), or one account's
	// (Store.DoorFor). Each is in its own file.
	Active []Activation `json:"-"`
	// Dropped are the accounts a door of the first format opened one by one, which this door does
	// not open: read from such a door, never written. Account.ID is empty for those it named by
	// their address alone.
	Dropped []Account `json:"-"`
	// Unreadable are the activations' files that could not be read, when every one was: their
	// accounts stay closed until the file is repaired, or removed, which deactivates the account.
	Unreadable  []error `json:"-"`
	firstFormat bool    // read from a door of the first format: written again in this one at the first change
}

// clone copies the door, every list included: a change of the copy leaves the door as it was.
func (d Door) clone() Door {
	c := d
	c.Domains, c.Closed, c.ClosedByID, c.Dropped = slices.Clone(d.Domains), slices.Clone(d.Closed), slices.Clone(d.ClosedByID), slices.Clone(d.Dropped)
	c.Active = make([]Activation, len(d.Active))
	for i, a := range d.Active {
		c.Active[i] = Activation{Account: a.Account, Grants: slices.Clone(a.Grants)}
	}
	return c
}

// Domain is a domain the administrator opened, and its policy.
type Domain struct {
	Name string `json:"name"`
	Policy
}

// Policy is what an open domain allows its accounts.
type Policy struct {
	Shares  bool `json:"shares,omitempty"` // a grant may reach the folders shared with the account
	MaxDays int  `json:"max_days"`         // the longest grant, in days: 1 to MaxDaysCeiling
}

// DefaultPolicy is the policy of a domain opened without one: no shares, the longest grant allowed.
func DefaultPolicy() Policy { return Policy{MaxDays: MaxDaysCeiling} }

// Bound is the instant a grant whose period starts at start, in zone, is refused from under the
// policy: the later of start plus MaxDays days of 24 hours, and the end of the day MaxDays days
// after start's own, in zone (dayEnd). A grant made at the ceiling, by a span or by an end day, is
// never cut short while the ceiling stays.
func (p Policy) Bound(start time.Time, zone *time.Location) time.Time {
	y, m, d := start.In(zone).Date()
	byDay := dayEnd(time.Date(y, m, d+p.MaxDays, 0, 0, 0, 0, time.UTC), zone)
	if byHours := start.Add(time.Duration(p.MaxDays) * 24 * time.Hour); byHours.After(byDay) {
		return byHours.UTC()
	}
	return byDay
}

func (p Policy) valid() error {
	if p.MaxDays < 1 || p.MaxDays > MaxDaysCeiling {
		return invalid("longest grant %d days: 1 to %d", p.MaxDays, MaxDaysCeiling)
	}
	return nil
}

// Account is an account the door names: its identifier in the core, and its address then.
type Account struct {
	ID      string `json:"id"`
	Address string `json:"address"`
}

// Activation is an account active in the door, and the grants made during this activation, by
// their identifiers, sorted. Only Create adds one, for a grant it draws then, so that an identifier
// missing from the list is never added later: such a grant never serves again. A revoked grant may
// stay listed until the account's next grant: its file is gone, and an identifier is never drawn
// twice.
type Activation struct {
	Account
	Grants []string `json:"grants,omitempty"`
}

// ErrDomainOpen says a domain is open already, under another policy: ChangePolicy changes it.
var ErrDomainOpen = errors.New("grant: the domain is open already, under another policy")

// ErrDomainNotOpen says a domain is not open, for a policy to change.
var ErrDomainNotOpen = errors.New("grant: the domain is not open")

func hasID(id string) func(Account) bool { return func(a Account) bool { return a.ID == id } }

func activeID(id string) func(Activation) bool { return func(a Activation) bool { return a.ID == id } }

func sameActivation(x, y Activation) bool {
	return x.Account == y.Account && slices.Equal(x.Grants, y.Grants)
}

func named(name string) func(Domain) bool { return func(d Domain) bool { return d.Name == name } }

// OpensFor says whether the door is open for the account of that identifier, at that address: its
// domain is open, the account is not closed one by one, by its identifier or by that address, and it
// is active, by its identifier. An identifier not known ("") never opens: an account is active by
// its identifier alone.
func (d Door) OpensFor(id, address string) bool {
	return d.Admits(id, address) && slices.ContainsFunc(d.Active, activeID(id))
}

// MadeDuring says whether the current activation of the account of that identifier lists the grant
// of that identifier. When it does not, the grant never serves again: an identifier is listed only
// when its grant is made, and leaves the list when it is revoked.
func (d Door) MadeDuring(account, grant string) bool {
	i := slices.IndexFunc(d.Active, activeID(account))
	return i >= 0 && slices.Contains(d.Active[i].Grants, grant)
}

// Admits says whether the account of that identifier, at that address, may activate MCP: its
// domain is open, and it is not closed one by one.
func (d Door) Admits(id, address string) bool {
	a, err := NormalizeAddress(address)
	if err != nil || id == "" || slices.Contains(d.Closed, a) || slices.ContainsFunc(d.ClosedByID, hasID(id)) {
		return false
	}
	_, open := d.Policy(domainOf(a))
	return open
}

// AdmitsAddress is Admits for an account whose identifier is not known yet: its domain is open, and
// that address is not closed one by one, by itself or as the address an account closed by its
// identifier had then. An account closed under another address is not seen: Admits says it once
// the identifier is known.
func (d Door) AdmitsAddress(address string) bool {
	a, err := NormalizeAddress(address)
	if err != nil || slices.Contains(d.Closed, a) || slices.ContainsFunc(d.ClosedByID, func(c Account) bool { return c.Address == a }) {
		return false
	}
	_, open := d.Policy(domainOf(a))
	return open
}

// Policy returns the policy of a domain, and whether the domain is open.
func (d Door) Policy(domain string) (Policy, bool) {
	if i := slices.IndexFunc(d.Domains, named(domain)); i >= 0 {
		return d.Domains[i].Policy, true
	}
	return Policy{}, false
}

// CeilingFor is the longest grant, in days, the door allows the account of that address: its domain's
// ceiling, or 0 when the door does not open the domain.
func (d Door) CeilingFor(address string) int {
	p, open := d.Policy(domainOf(address))
	if !open {
		return 0
	}
	return p.MaxDays
}

// End is the instant a grant is refused from under the door: its end date, or, sooner, the bound of
// its domain's policy from the start of its period (Policy.Bound), so that a lower ceiling brings
// it nearer. A door that does not open the grant's domain leaves its end date: the door refuses the
// grant anyway.
func (d Door) End(g *Grant) time.Time {
	p, open := d.Policy(domainOf(g.Address))
	if !open {
		return g.Expires
	}
	start, zone := g.period()
	if b := p.Bound(start, zone); b.Before(g.Expires) {
		return b
	}
	return g.Expires
}

// Allows says whether the door's policy lets a grant be written as it stands: the shares, if it
// reaches them, offered by its domain (ErrSharesForbidden), and its end within the bound of the
// domain's ceiling from the start of its period (ErrOverCeiling). The caller checked the door opens
// for the grant's account: its domain is open. Create and Renew check it again as they write.
func (d Door) Allows(g *Grant) error {
	p, _ := d.Policy(domainOf(g.Address))
	start, zone := g.period()
	switch {
	case g.Shares && !p.Shares:
		return ErrSharesForbidden
	case g.Expires.After(p.Bound(start, zone)):
		return ErrOverCeiling
	}
	return nil
}

// SharesWithdrawn says whether the grant reaches the folders shared with its account while its
// domain's policy no longer offers them.
func (d Door) SharesWithdrawn(g *Grant) bool {
	p, open := d.Policy(domainOf(g.Address))
	return open && g.Shares && !p.Shares
}

func domainOf(address string) string { return address[strings.LastIndexByte(address, '@')+1:] }

// openDomain opens a domain under a policy. A domain open already under the same policy is left as
// it is; under another, it is refused: a second opening never changes a policy unseen. Accounts
// closed one by one inside the domain stay closed: they are returned, for the administrator to see.
func (d *Door) openDomain(domain string, p Policy) (stillClosed []string, err error) {
	if i := slices.IndexFunc(d.Domains, named(domain)); i >= 0 {
		if d.Domains[i].Policy != p {
			return nil, ErrDomainOpen
		}
	} else {
		d.Domains = append(d.Domains, Domain{Name: domain, Policy: p})
		slices.SortFunc(d.Domains, func(x, y Domain) int { return strings.Compare(x.Name, y.Name) })
	}
	for _, a := range d.Closed {
		if domainOf(a) == domain {
			stillClosed = append(stillClosed, a)
		}
	}
	for _, a := range d.ClosedByID {
		if domainOf(a.Address) == domain {
			stillClosed = append(stillClosed, a.Address)
		}
	}
	return stillClosed, nil
}

// changePolicy changes the policy of an open domain, and returns the one it had.
func (d *Door) changePolicy(domain string, change func(Policy) Policy) (before Policy, err error) {
	i := slices.IndexFunc(d.Domains, named(domain))
	if i < 0 {
		return Policy{}, ErrDomainNotOpen
	}
	before = d.Domains[i].Policy
	after := change(before)
	if err := after.valid(); err != nil {
		return Policy{}, err
	}
	d.Domains[i].Policy = after
	return before, nil
}

// closeDomain closes a domain, and deactivates its accounts, which are returned: reopening the
// domain opens none of them until its user activates MCP again. The accounts closed one by one stay
// closed.
func (d *Door) closeDomain(domain string) (deactivated []Account) {
	d.Domains = slices.DeleteFunc(d.Domains, named(domain))
	return d.deactivateIf(func(a Account) bool { return domainOf(a.Address) == domain })
}

// reopenAccount lifts the closure of one account, by its identifier and by its address, and says
// whether it had one. It does not activate the account: its user does.
func (d *Door) reopenAccount(a Account) (wasClosed bool) {
	n := len(d.Closed) + len(d.ClosedByID)
	d.Closed = slices.DeleteFunc(d.Closed, func(x string) bool { return x == a.Address })
	d.ClosedByID = slices.DeleteFunc(d.ClosedByID, hasID(a.ID))
	return len(d.Closed)+len(d.ClosedByID) < n
}

// closeAccount closes one account by its identifier, and keeps the closure, so that no domain opens
// it again. Its activation goes too: it is returned, when it had one.
func (d *Door) closeAccount(a Account) (deactivated []Account) {
	d.ClosedByID = sortedAccounts(append(slices.DeleteFunc(d.ClosedByID, hasID(a.ID)), a))
	return d.deactivateIf(hasID(a.ID))
}

// activate activates one account, with the address it has now, when the door admits it. An account
// active already keeps its activation, and its grants: only its address changes.
func (d *Door) activate(a Account) error {
	if !d.Admits(a.ID, a.Address) {
		return ErrDoorClosed
	}
	if i := slices.IndexFunc(d.Active, activeID(a.ID)); i >= 0 {
		d.Active[i].Account = a
	} else {
		d.Active = append(d.Active, Activation{Account: a})
	}
	slices.SortFunc(d.Active, func(x, y Activation) int { return compareAccounts(x.Account, y.Account) })
	return nil
}

// made lists a grant just drawn in the activation of its account, which is active, and forgets the
// grants of that account whose file is gone (exists says).
func (d *Door) made(account, grant string, exists func(id string) bool) {
	i := slices.IndexFunc(d.Active, activeID(account))
	a := &d.Active[i]
	a.Grants = append(slices.DeleteFunc(a.Grants, func(id string) bool { return !exists(id) }), grant)
	slices.Sort(a.Grants)
}

// deactivateIf deactivates the accounts that match, and returns them. Their activations go, with
// their lists: activating them again starts new ones.
func (d *Door) deactivateIf(match func(Account) bool) (deactivated []Account) {
	d.Active = slices.DeleteFunc(d.Active, func(a Activation) bool {
		if match(a.Account) {
			deactivated = append(deactivated, a.Account)
			return true
		}
		return false
	})
	return deactivated
}

func sortedAccounts(as []Account) []Account {
	slices.SortFunc(as, compareAccounts)
	return as
}

func compareAccounts(x, y Account) int {
	return strings.Compare(x.Address+" "+x.ID, y.Address+" "+y.ID)
}

// doorV1 is the door of the first format, which had no version. The gateway reads it strictly, and
// keeps its closures: a closure always wins. It does not keep its accounts opened one by one: an
// account opens only inside an open domain, once its user activated MCP. A grant made under this
// format is in no activation, and never serves again: its user makes a new one, once MCP is
// activated.
type doorV1 struct {
	Domains      []string  `json:"domains,omitempty"`
	Accounts     []string  `json:"accounts,omitempty"`
	Closed       []string  `json:"closed,omitempty"`
	AccountsByID []Account `json:"accounts_by_id,omitempty"`
	ClosedByID   []Account `json:"closed_by_id,omitempty"`
}

// door is the door of the first format in this one: its domains under the default policy, its
// closures, and no account active. The accounts it opened one by one are in Dropped.
func (v doorV1) door() Door {
	d := Door{Version: DoorVersion, Closed: v.Closed, ClosedByID: v.ClosedByID, firstFormat: true}
	for _, name := range v.Domains {
		d.Domains = append(d.Domains, Domain{Name: name, Policy: DefaultPolicy()})
	}
	for _, a := range v.Accounts {
		d.Dropped = append(d.Dropped, Account{Address: a})
	}
	d.Dropped = append(d.Dropped, v.AccountsByID...)
	return d
}

// NormalizeAddress puts an account's address in the one form the store and the door compare:
// lowercase, one @, a local part without spaces, quotes or separators, and a domain as
// NormalizeDomain reads it.
func NormalizeAddress(s string) (string, error) {
	s = strings.ToLower(s)
	// Without an @, the domain is empty; a second @ falls in the domain: both are refused there.
	local, domain, _ := strings.Cut(s, "@")
	if local == "" || len(local) > 64 || strings.ContainsAny(local, " \"(),:;<>[\\]") || !printable(local) {
		return "", invalid("address %q", s)
	}
	d, err := NormalizeDomain(domain)
	if err != nil {
		return "", invalid("address %q", s)
	}
	return local + "@" + d, nil
}

// NormalizeDomain reads a domain name: lowercase ASCII letters, digits and hyphens, in labels of 1
// to 63 characters, 253 in all. An internationalized domain is given in its ASCII form (xn--).
func NormalizeDomain(s string) (string, error) {
	s = strings.ToLower(s)
	if len(s) > 253 { // an empty name is one empty label, refused below
		return "", invalid("domain %q", s)
	}
	for _, label := range strings.Split(s, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", invalid("domain %q", s)
		}
		for i := 0; i < len(label); i++ {
			if c := label[i]; (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return "", invalid("domain %q", s)
			}
		}
	}
	return s, nil
}
