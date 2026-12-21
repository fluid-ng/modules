// SPDX-License-Identifier: AGPL-3.0-or-later

package adminapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/fluid-ng/modules/front/internal/gateway/admin"
	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/wire"
)

// A delegated administrator acts on the door for its own domains and their accounts, and on nothing else. What it may do is
// judged object by object, by the server, with the administrator's own token: for each domain, each account, each grant the page
// would show or the gesture would touch, never by a list of domains it is said to hold. A global administrator is not judged: it
// holds every right.
//
// What is outside the reach does not exist for a delegate: the same status, the same code and the same text as an object that
// is not there, and nothing of it in any answer.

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
}

// What one request of a delegate may ask of the server. Variables for the tests only.
var (
	maxScopeReads   = 300  // readings of one account or one domain, and searches
	maxDomainSearch = 5000 // accounts listed in one domain, by pages of 200: a search of a large domain is up to 25 calls
)

func unknown() *Failure { return fail(http.StatusNotFound, "unknown", "unknown object") }
func forbidden() *Failure {
	return fail(http.StatusForbidden, "forbidden", "your rights do not allow this gesture")
}

func tooMany() *Failure {
	return fail(http.StatusRequestEntityTooLarge, "too_large", "too many objects to judge for this administrator: reduce its reach")
}

func scopeDown() *Failure {
	return fail(http.StatusServiceUnavailable, "scope_unavailable", "the rights of the administrator could not be read")
}

// down is a failure to read the rights: the administrator is told it could not be read, and the service's log says which reading, and
// what the server answered, never the token.
func (r *reach) down(what string, err error) *Failure {
	r.h.Log.Warn("admin: the rights of a delegated administrator could not be read", "reading", what, "error", err.Error())
	return scopeDown()
}

// reach reads and remembers the rights of one request, so that an object is asked once. What it reads follows the administrator's
// reach, never the store's size: the domains it holds rights on, the accounts those domains have today (its own search), and for
// each of those, one reading.
type reach struct {
	h        *handler
	q        *request
	cover    *Cover
	scoped   bool
	searched map[string]bool   // the domains whose accounts were listed, to the end
	names    map[string]string // the accounts in its reach, by identifier: their name today
	byName   map[string]string // the same, by the name today: what the reach itself resolves, with no reading
	domains  map[string]Perim
	accounts map[string]Perim
	lookups  map[string]string // an address, read by the administrator's token: its identifier, "" when it is not read
	reads    int
	err      *Failure // the first failure: every later answer is « nothing », and the gesture stops
}

// reach is the reach of the request: one, so that what it read for the gesture serves its answer, and the bound is the request's.
func (h *handler) reach(q *request) *reach {
	if q.rc == nil {
		q.rc = &reach{h: h, q: q, domains: map[string]Perim{}, accounts: map[string]Perim{}, lookups: map[string]string{}, names: map[string]string{},
			byName: map[string]string{}, searched: map[string]bool{}}
	}
	return q.rc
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
	c, err := r.h.Scope.Reach(r.q.ctx, r.q.token)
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
		if p, err = r.h.Scope.Domain(r.q.ctx, r.q.token, name); err != nil {
			r.err = r.down("domain", err)
			return Perim{}
		}
	}
	r.domains[name] = p
	return p
}

// lists tells whether the administrator may list the accounts of a domain.
func (r *reach) lists(domain string) bool { return r.loadCover().Lists(domain) }

// scope lists the accounts of the reach, once: those of each open domain the administrator may list, by its own search, to the end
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
	d, err := r.h.Store.Door()
	if err != nil {
		r.err = scopeDown() // a door that cannot be read says nothing of the accounts: no decision is taken on it
		return
	}
	{
		for _, dom := range d.Domains {
			if !c.Lists(dom.Name) {
				continue
			}
			if !r.spend() {
				return
			}
			got, complete, err := r.h.Scope.Accounts(r.q.ctx, r.q.token, dom.Name, maxDomainSearch)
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
	}
	if r.h.Lookup == nil {
		return
	}
	for _, name := range c.Entries {
		if !r.spend() {
			return
		}
		if a, err := r.h.Lookup(r.q.ctx, r.q.token, name); err == nil {
			r.names[a.ID], r.byName[a.Name] = a.Name, a.ID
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
	p, err := r.h.Scope.Account(r.q.ctx, r.q.token, id)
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
func (r *reach) address(addr string) (admin.Account, Perim) {
	if r.h.Lookup == nil || r.err != nil {
		return admin.Account{}, Perim{}
	}
	c := r.loadCover()
	if r.err != nil {
		return admin.Account{}, Perim{}
	}
	if !c.Lists(admin.DomainOf(addr)) {
		if r.scope(); r.err != nil {
			return admin.Account{}, Perim{}
		}
		id := r.byName[addr]
		if id == "" {
			return admin.Account{}, Perim{}
		}
		return admin.Account{ID: id, Name: addr}, r.account(id)
	}
	id, seen := r.lookups[addr]
	if !seen {
		if !r.spend() {
			return admin.Account{}, Perim{}
		}
		a, err := r.h.Lookup(r.q.ctx, r.q.token, addr)
		if err != nil {
			r.lookups[addr] = ""
			return admin.Account{}, Perim{}
		}
		r.lookups[addr] = a.ID
		return a, r.account(a.ID)
	}
	if id == "" {
		return admin.Account{}, Perim{}
	}
	return admin.Account{ID: id, Name: addr}, r.account(id)
}

// mine tells whether the gesture may touch the account: the administrator may set what the gestures stand for on it.
func (r *reach) mine(id string) bool { return r.account(id).Set }

// finder is the Finder of a domain's closure for a delegate: the accounts of the domain come from the search it made (complete,
// or the gesture was refused), and an account that is not in it is in another domain: its name is nothing. An address is read, as
// for any gesture of the administrator.
func (r *reach) finder(real admin.Finder) admin.Finder {
	return func(key string) (admin.Account, error) {
		if strings.Contains(key, "@") {
			return real(key)
		}
		return admin.Account{ID: key, Name: r.names[key]}, nil
	}
}

// authorizeDoor judges a door gesture of a delegate, before any line is written or any file touched. A domain gesture asks for
// the right to change the domain; an account gesture asks for the right on the account.
//
// Closing a domain revokes the grants of the accounts that are in it today, whatever address they were given under: it asks the
// right to list the domain's accounts, read in the reach and never deduced from a search that happened to succeed, and the
// search is read to the end. The Finder it returns is the one the closure then uses, which answers from that search.
func (h *handler) authorizeDoor(q *request, verb, domain, account string) (*Failure, admin.Finder) {
	r := h.reach(q)
	var p Perim
	if domain != "" {
		p = r.domain(domain)
	} else {
		_, p = r.address(account)
	}
	switch {
	case r.err != nil:
		return r.err, nil
	case p.Set && domain != "" && verb == admin.VerbClose:
		if !r.lists(domain) {
			return forbidden(), nil
		}
		if r.scope(); r.err != nil {
			return r.err, nil
		}
		if !r.searched[domain] {
			// a domain that is not open has no accounts to search, and nothing to close: the door says so
			return fail(http.StatusConflict, "not_open", domain+" is not open"), nil
		}
		return nil, r.finder(h.finder(q))
	case p.Set:
		return nil, nil
	case p.See && domain != "":
		return forbidden(), nil
	}
	return unknown(), nil
}

// authorizeRevoke judges a revocation of a delegate. By identifier, the account judged is the one of the grant's file, read before
// anything is removed, by its identifier on the server: the account the body names, if any, counts for nothing. A file that cannot
// be read is refused. By account, the account is read by the administrator's token.
func (h *handler) authorizeRevoke(q *request, b RevokeBody) *Failure {
	r := h.reach(q)
	var ok bool
	if b.ID != "" {
		for _, g := range admin.List(h.Store).Grants {
			if g.ID == b.ID {
				ok = r.mine(g.Account)
				break
			}
		}
	} else {
		a, p := r.address(b.Account)
		ok = a.ID != "" && p.Set
	}
	switch {
	case r.err != nil:
		return r.err
	case ok:
		return nil
	}
	return unknown()
}

// refused writes the refusal of a delegate's gesture to the audit log, as any gesture is written: who asked, what, and no more.
func (h *handler) refused(q *request, action string, target *audit.Target, b *RevokeBody, f *Failure) {
	e := audit.Event{Action: action, Target: target, Result: audit.ResultRefused, Detail: "refused to a delegated administrator: " + f.Code}
	if b != nil && b.ID != "" {
		e.Grant = &audit.Grant{ID: b.ID}
	}
	if err := q.trail.record(e); err != nil {
		h.Log.Error("admin: audit log", "error", err.Error())
	}
}

// narrow keeps of an answer what a delegate may see: the domains it sees, the accounts and the grants it may act on. The
// reasons of what is left out (unreadable files, counts) are not given.
func (h *handler) narrow(q *request, l *ListAnswer) *Failure {
	r := h.reach(q)
	if l.Door != nil {
		h.narrowDoor(r, l.Door)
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

func (h *handler) narrowDoor(r *reach, d *WireDoor) {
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
	keep := func(as []WireAccount) []WireAccount {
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
func narrowNotes(r *reach, ns []WireNote) []WireNote {
	out := []WireNote{}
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

func narrowRevoked(r *reach, rs []WireRevoked) []WireRevoked {
	out := []WireRevoked{}
	for _, g := range rs {
		if r.mine(g.Account) {
			out = append(out, g)
		}
	}
	return out
}

// narrowDoorAnswer narrows the answer of a door gesture, which holds the door, notes and the grants revoked.
func (h *handler) narrowDoorAnswer(q *request, out *DoorAnswer) *Failure {
	r := h.reach(q)
	if out.Door != nil {
		h.narrowDoor(r, out.Door)
	}
	out.Early, out.Late, out.Revoked, out.Unread = narrowNotes(r, out.Early), narrowNotes(r, out.Late), narrowRevoked(r, out.Revoked), ""
	return r.err
}

// narrowFailure keeps of a failure of a door gesture what says nothing of the others: its code and text stay, what it carries
// of other accounts goes, and an account that was not read is an unknown one.
func narrowFailure(f *Failure) *Failure {
	if f.Code == "account_not_read" {
		return unknown()
	}
	f.Fields = nil
	return f
}
