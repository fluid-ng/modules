// SPDX-License-Identifier: AGPL-3.0-or-later

package gwadmin

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/gateway/wire"
)

// The console judges the administrator, and the gateway executes what the console orders. A delegated administrator acts on the
// door for its own domains and their accounts, and on nothing else. What it may do is judged object by object, by the server, with
// the administrator's own token: for each domain, each account, each grant the page would show or the gesture would touch, never by
// a list of domains it is said to hold. A global administrator is not judged: it holds every right.
//
// What is outside the reach does not exist for a delegate: the same status, the same code and the same text as an object that is
// not there, and nothing of it in any answer.

// Perim is what the administrator may do on one object, as the server says it.
type Perim struct {
	See bool // the administrator reads the object (a domain: getDomain)
	Set bool // a domain: it may change it (modifyDomain); an account: it may set the attribute the gestures stand for
}

// Cover is where the administrator has rights, as the server says it in one reading: the domains it holds rights on, the domains
// whose accounts it may list, and the accounts named one by one. It says nothing of where an account is today: that is the search
// of a domain, by the administrator's own token.
type Cover struct {
	Domains     map[string]Perim // the domains named: getAttrs all and setAttrs all
	AllDomains  bool             // rights on every domain: each one is then read by Scope.Domain
	ListDomains map[string]bool  // the domains whose accounts it may list: the right listAccount, read, never deduced from a search
	ListAll     bool             // it may list the accounts of every domain
	Entries     []string         // accounts named one by one: candidates, whether or not it may list their domain
}

// Lists tells whether the administrator may list the accounts of a domain.
func (c Cover) Lists(domain string) bool { return c.ListAll || c.ListDomains[domain] }

// Scope reads what the server says of the administrator whose token it is given. An error is a failure to read, never a refusal:
// an object outside the reach is the zero Perim, as is one that does not exist.
type Scope interface {
	// Reach reads where the administrator has rights (GetAllEffectiveRights).
	Reach(ctx context.Context, token string) (Cover, error)
	// Domain reads its rights on a domain it holds rights on every domain of (Cover.AllDomains).
	Domain(ctx context.Context, token, domain string) (Perim, error)
	// Account reads its rights on one account, by its identifier.
	Account(ctx context.Context, token, id string) (Perim, error)
	// Accounts lists, by the administrator's own search, the accounts a domain has today, by identifier and name: to the end, or
	// not complete when max accounts were read and more remain.
	Accounts(ctx context.Context, token, domain string, max int) (accounts map[string]string, complete bool, err error)
	// Everyone is Accounts with the calendar resources of the domain: a global administrator's closure takes them again too.
	Everyone(ctx context.Context, token, domain string, max int) (accounts map[string]string, complete bool, err error)
	// Lookup reads an account by one of its addresses or by its identifier, with the administrator's token.
	Lookup(ctx context.Context, token, key string) (id, name string, err error)
}

// UseScope gives the client the way to read the rights of administrators and the accounts the gestures name. Without it, a gesture
// that needs them is refused as the scope being down.
func (c *Client) UseScope(s Scope) { c.scope = s }

// What one request of a delegate may ask of the server. Variables for the tests only.
var (
	maxScopeReads   = 300  // readings of one account or one domain, and searches
	maxDomainSearch = 5000 // accounts listed in one domain, by pages of 200: a search of a large domain is up to 25 calls
)

func unknown() *Error { return &Error{Status: http.StatusNotFound, Code: CodeUnknown} }
func forbidden() *Error {
	return &Error{Status: http.StatusForbidden, Code: CodeForbidden}
}
func tooMany() *Error { return &Error{Status: http.StatusRequestEntityTooLarge, Code: CodeTooMany} }
func scopeDown() *Error {
	return &Error{Status: http.StatusServiceUnavailable, Code: CodeScopeDown}
}

func domainOf(address string) string { return address[strings.LastIndexByte(address, '@')+1:] }

// reach reads and remembers the rights of one request, so that an object is asked once. What it reads follows the administrator's
// reach, never the store's size: the domains it holds rights on, the accounts those domains have today (its own search), and for
// each of those, one reading. l is the gateway's list of the door and the grants, read for the request.
type reach struct {
	c        *Client
	ctx      context.Context
	token    string
	l        *wire.ListAnswer
	cover    *Cover
	scoped   bool
	searched map[string]bool   // the domains whose accounts were listed, to the end
	names    map[string]string // the accounts in its reach, by identifier: their name today
	byName   map[string]string // the same, by the name today: what the reach itself resolves, with no reading
	domains  map[string]Perim
	accounts map[string]Perim
	lookups  map[string]string // an address, read by the administrator's token: its identifier, "" when it is not read
	reads    int
	err      *Error // the first failure: every later answer is « nothing », and the gesture stops
}

func (c *Client) reach(ctx context.Context, token string, l *wire.ListAnswer) *reach {
	return &reach{c: c, ctx: ctx, token: token, l: l, domains: map[string]Perim{}, accounts: map[string]Perim{}, lookups: map[string]string{},
		names: map[string]string{}, byName: map[string]string{}, searched: map[string]bool{}}
}

// down is a failure to read the rights: the administrator is told it could not be read, and the console's log says which reading,
// and what the server answered, never the token.
func (r *reach) down(what string, err error) *Error {
	slog.Warn("admin: the rights of a delegated administrator could not be read", "reading", what, "error", err.Error())
	return scopeDown()
}

func (r *reach) spend() bool {
	if r.err != nil {
		return false
	}
	if r.reads++; r.reads > maxScopeReads {
		r.err = tooMany()
		return false
	}
	return true
}

func (r *reach) loadCover() *Cover {
	if r.cover != nil {
		return r.cover
	}
	if !r.spend() {
		return &Cover{}
	}
	c, err := r.c.scope.Reach(r.ctx, r.token)
	if err != nil {
		r.err = r.down("reach", err)
		return &Cover{}
	}
	r.cover = &c
	return r.cover
}

func (r *reach) domain(name string) Perim {
	if p, ok := r.domains[name]; ok {
		return p
	}
	c := r.loadCover()
	if r.err != nil {
		return Perim{}
	}
	p, named := c.Domains[name]
	if !named && c.AllDomains {
		if !r.spend() {
			return Perim{}
		}
		var err error
		if p, err = r.c.scope.Domain(r.ctx, r.token, name); err != nil {
			r.err = r.down("domain", err)
			return Perim{}
		}
	}
	r.domains[name] = p
	return p
}

// lists tells whether the administrator may list the accounts of a domain.
func (r *reach) lists(domain string) bool { return r.loadCover().Lists(domain) }

// scoped lists the accounts of the reach, once: those of each open domain the administrator may list, by its own search, to the end
// (a search that is cut, or fails, is a failure: no decision is taken from a short list), and the accounts it holds one by one.
func (r *reach) scope() {
	if r.scoped || r.err != nil {
		return
	}
	r.scoped = true
	c := r.loadCover()
	if r.err != nil {
		return
	}
	if r.l.Door == nil {
		r.err = scopeDown() // a door that cannot be read says nothing of the accounts: no decision is taken on it
		return
	}
	for _, dom := range r.l.Door.Domains {
		if !c.Lists(dom.Name) {
			continue
		}
		if !r.spend() {
			return
		}
		got, complete, err := r.c.scope.Accounts(r.ctx, r.token, dom.Name, maxDomainSearch)
		switch {
		case err != nil:
			r.err = r.down("accounts of a domain", err)
			return
		case !complete:
			r.err = tooMany()
			return
		}
		r.searched[dom.Name] = true
		for id, name := range got {
			r.names[id], r.byName[name] = name, id
		}
	}
	for _, name := range c.Entries {
		if !r.spend() {
			return
		}
		if id, n, err := r.c.scope.Lookup(r.ctx, r.token, name); err == nil {
			r.names[id], r.byName[n] = n, id
		}
	}
}

// account is the Perim of an account by its identifier. An account that is not in the reach is nothing, and is not read.
func (r *reach) account(id string) Perim {
	if id == "" {
		return Perim{}
	}
	if p, ok := r.accounts[id]; ok {
		return p
	}
	if r.scope(); r.err != nil {
		return Perim{}
	}
	if _, in := r.names[id]; !in {
		return Perim{}
	}
	if !r.spend() {
		return Perim{}
	}
	p, err := r.c.scope.Account(r.ctx, r.token, id)
	if err != nil {
		r.err = r.down("account", err)
		return Perim{}
	}
	r.accounts[id] = p
	return p
}

// address reads the account an address names, and judges it by its identifier: the address written in a grant's file is the one it
// was made for, not the account's today. In a domain the administrator lists, the address is read by its token (an alias names its
// account too); elsewhere only the accounts it holds one by one are known, by the name the reach gave them, with no reading: an
// address that is not there is « nothing ».
func (r *reach) address(addr string) (wire.DirEntry, Perim) {
	if r.err != nil {
		return wire.DirEntry{}, Perim{}
	}
	c := r.loadCover()
	if r.err != nil {
		return wire.DirEntry{}, Perim{}
	}
	if !c.Lists(domainOf(addr)) {
		if r.scope(); r.err != nil {
			return wire.DirEntry{}, Perim{}
		}
		id := r.byName[addr]
		if id == "" {
			return wire.DirEntry{}, Perim{}
		}
		return wire.DirEntry{ID: id, Name: addr}, r.account(id)
	}
	id, seen := r.lookups[addr]
	if !seen {
		if !r.spend() {
			return wire.DirEntry{}, Perim{}
		}
		aid, name, err := r.c.scope.Lookup(r.ctx, r.token, addr)
		if err != nil {
			r.lookups[addr] = ""
			return wire.DirEntry{}, Perim{}
		}
		r.lookups[addr] = aid
		return wire.DirEntry{ID: aid, Name: name}, r.account(aid)
	}
	if id == "" {
		return wire.DirEntry{}, Perim{}
	}
	return wire.DirEntry{ID: id, Name: addr}, r.account(id)
}

// mine tells whether the gesture may touch the account: the administrator may set what the gestures stand for on it.
func (r *reach) mine(id string) bool { return r.account(id).Set }

// authorizeDoor judges a door gesture of a delegate, before anything is ordered. A domain gesture asks for the right to change
// the domain; an account gesture asks for the right on the account. It returns the directory the gesture reads.
//
// Closing a domain revokes the grants of the accounts that are in it today, whatever address they were given under: it asks the
// right to list the domain's accounts, read in the reach and never deduced from a search that happened to succeed, and the
// search is read to the end. The accounts the closure then takes again are named from that search (closeDomain): an account that
// is not in it is in another domain, and its name is nothing.
func (r *reach) authorizeDoor(verb, domain, account string) (*Error, map[string]wire.DirEntry) {
	var p Perim
	var self wire.DirEntry
	if domain != "" {
		p = r.domain(domain)
	} else {
		self, p = r.address(account)
	}
	switch {
	case r.err != nil:
		return r.err, nil
	case p.Set && domain != "" && verb == VerbClose:
		if !r.lists(domain) {
			return forbidden(), nil
		}
		if r.scope(); r.err != nil {
			return r.err, nil
		}
		if !r.searched[domain] {
			// a domain that is not open has no accounts to search, and nothing to close: the door says so
			return &Error{Status: http.StatusConflict, Code: CodeNotOpen}, nil
		}
		return nil, nil
	case p.Set && domain != "":
		return nil, nil
	case p.Set:
		return nil, map[string]wire.DirEntry{account: self}
	case p.See && domain != "":
		return forbidden(), nil
	}
	return unknown(), nil
}

// authorizeRevoke judges a revocation of a delegate. By identifier, the account judged is the one of the grant's file, which the
// list says, by its identifier on the server: the account the body names, if any, counts for nothing. A grant that is not in the
// list is nothing. By account, the account is read by the administrator's token. It returns the directory the gesture reads.
func (r *reach) authorizeRevoke(b wire.RevokeBody) (*Error, map[string]wire.DirEntry) {
	var ok bool
	var dir map[string]wire.DirEntry
	if b.ID != "" {
		for _, g := range r.l.Grants {
			if g.ID == b.ID {
				ok = r.mine(g.Account)
				break
			}
		}
	} else {
		a, p := r.address(b.Account)
		ok = a.ID != "" && p.Set
		dir = map[string]wire.DirEntry{b.Account: a}
	}
	switch {
	case r.err != nil:
		return r.err, nil
	case ok:
		return nil, dir
	}
	return unknown(), nil
}

// movedIDs are the accounts the closure of a domain reads by their identifier: those of the live grants and those activated that
// the door judged by an address of another domain (admin.CloseMoved), which the list says.
func movedIDs(l *wire.ListAnswer, domain string) []string {
	written := map[string][]string{}
	for _, g := range l.Grants {
		if g.Live {
			written[g.Account] = append(written[g.Account], g.Address)
		}
	}
	if l.Door != nil {
		for _, a := range l.Door.Active {
			written[a.ID] = append(written[a.ID], a.Address)
		}
	}
	var ids []string
	for id, addrs := range written {
		if slices.ContainsFunc(addrs, func(a string) bool { return domainOf(a) != domain }) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// narrowList keeps of the list what a delegate may see: the domains it sees, the accounts and the grants it may act on. The
// reasons of what is left out (unreadable files, counts) are not given.
func (r *reach) narrowList(l *wire.ListAnswer) *Error {
	if l.Door != nil {
		r.narrowDoor(l.Door)
	}
	if l.DoorErr != "" {
		l.DoorErr = "the door is not readable"
	}
	grants := l.Grants[:0:0]
	for _, g := range l.Grants {
		if r.mine(g.Account) {
			grants = append(grants, g)
		}
	}
	l.Grants, l.Problems, l.Partial = grants, nil, ""
	return r.err
}

func (r *reach) narrowDoor(d *wire.WireDoor) {
	domains := d.Domains[:0:0]
	for _, dom := range d.Domains {
		if p := r.domain(dom.Name); p.See {
			dom.Can = &wire.WireCan{Set: p.Set, List: r.lists(dom.Name)}
			domains = append(domains, dom)
		}
	}
	d.Domains = domains
	closed := d.Closed[:0:0]
	for _, addr := range d.Closed {
		if a, p := r.address(addr); a.ID != "" && p.Set {
			closed = append(closed, addr)
		}
	}
	d.Closed = closed
	keep := func(as []wire.WireAccount) []wire.WireAccount {
		out := as[:0:0]
		for _, a := range as {
			if r.mine(a.ID) {
				out = append(out, a)
			}
		}
		return out
	}
	d.Active, d.Dropped, d.Closure, d.Bad = keep(d.Active), keep(d.Dropped), keep(d.Closure), nil
}

// narrowNotes keeps the notes a delegate may read: a policy change of a domain it sees, and a note about one account it may act on
// (moved into a domain, an address given for another). The notes that carry lists of addresses (stay_closed, deactivated, not_read)
// or no object (not_closed, opens_on_activation) are not kept: they say what the delegate cannot judge, address by address.
func (r *reach) narrowNotes(ns []wire.WireNote) []wire.WireNote {
	out := []wire.WireNote{}
	for _, n := range ns {
		keep := false
		switch n.Kind {
		case "policy":
			keep = r.domain(n.Domain).See
		case "moved":
			keep = r.domain(n.Domain).See && r.mine(n.ID)
		case "other_address":
			keep = r.mine(n.ID)
		}
		if keep {
			n.Error = ""
			out = append(out, n)
		}
	}
	return out
}

func (r *reach) narrowRevoked(rs []wire.WireRevoked) []wire.WireRevoked {
	out := []wire.WireRevoked{}
	for _, g := range rs {
		if r.mine(g.Account) {
			out = append(out, g)
		}
	}
	return out
}

// narrowDoorAnswer narrows the answer of a door gesture, which holds the door, notes and the grants revoked.
func (r *reach) narrowDoorAnswer(out *wire.DoorAnswer) *Error {
	if out.Door != nil {
		r.narrowDoor(out.Door)
	}
	out.Early, out.Late, out.Revoked, out.Unread = r.narrowNotes(out.Early), r.narrowNotes(out.Late), r.narrowRevoked(out.Revoked), ""
	return r.err
}

// narrowError keeps of a failure of a gesture what says nothing of the others: its code and text stay, what it carries of other
// accounts goes, and an account that was not read is an unknown one.
func narrowError(err error) error {
	e, ok := err.(*Error)
	if !ok {
		return err
	}
	if e.Code == CodeNotRead {
		return unknown()
	}
	n := *e
	n.Fields = nil
	return &n
}
