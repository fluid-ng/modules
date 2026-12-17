// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
)

// fakeRole is who a token is. A delegate is the delegate of Domains, by id; those of them that are active are the ones it
// administers (the service's /me says them, and refuses everything to a delegate that has none, as 401 "token").
type fakeRole struct {
	Account  string
	Delegate bool
	Domains  []string
}

// fakeWorld is what the fake holds to answer from, so that a delegate is bounded as the service bounds it: not by what the
// fake is told to say, but by what the world has in it.
type fakeWorld struct {
	Domains  []DomainLine
	Accounts []AccountDocument
	Lists    []ListDocument
	Found    []SearchLine // what the search can find: each line's Domain is the id of its domain
	Journal  []JournalLine
	// Delegations are the accounts that administer a domain: [domain id, account id], in the order they were made.
	Delegations [][2]string
	NamedBy     string // the id of the account that named them; "root" when empty
}

// serverOnly says the gestures that the service keeps to the administrators of the server: they are in the contract
// as the operations that may answer 403 "forbidden", so that a gesture the contract adds to them is refused here too.
func (f *fakeAdmin) serverOnly(o op) bool {
	return slices.Contains(o.Codes, "403:forbidden")
}

// active are the ids of the domains a role administers: its own, that are active.
func (f *fakeAdmin) active(r fakeRole) []string {
	var out []string
	if f.World == nil {
		return append(out, r.Domains...)
	}
	for _, d := range f.World.Domains {
		if slices.Contains(r.Domains, d.ID) && d.Status == StatusActive {
			out = append(out, d.ID)
		}
	}
	slices.Sort(out) // the contract: by their ids' order
	return out
}

func (f *fakeAdmin) domainOfAccount(id string) (string, bool) {
	for _, a := range f.World.Accounts {
		if a.ID == id {
			return a.Domain, true
		}
	}
	return "", false
}

func (f *fakeAdmin) domainOfList(id string) (string, bool) {
	for _, l := range f.World.Lists {
		if l.ID == id {
			return l.Domain, true
		}
	}
	return "", false
}

// scoped answers the operations that the world answers, for the role of the token; it says whether it did. The
// service's order: a delegate with no active domain has no token left; a gesture of the server alone is forbidden; what
// is out of the delegate's domains is not there.
func (f *fakeAdmin) scoped(w http.ResponseWriter, r *http.Request, o op, raw []byte) bool {
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	role, known := f.Roles[tok]
	if !known && f.TokenAccount != nil {
		role, known = f.ByAccount[f.TokenAccount(tok)]
	}
	if !known || !role.Delegate {
		if f.World == nil || !known {
			return o.ID == "me" && f.answerMe(w, role, known)
		}
		return f.worldAnswer(w, r, o, raw, role, nil)
	}
	refuse := func(status int, code string) bool {
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]string{"error": code, "message": "in English"})
		return true
	}
	act := f.active(role)
	if len(act) == 0 {
		return refuse(http.StatusUnauthorized, "token")
	}
	if f.serverOnly(o) {
		return refuse(http.StatusForbidden, "forbidden")
	}
	if o.ID == "me" {
		return f.answerMe(w, role, true)
	}
	if f.World == nil {
		return false
	}
	if slices.Contains(f.Leak, o.ID) {
		return f.worldAnswer(w, r, o, raw, role, nil)
	}
	return f.worldAnswer(w, r, o, raw, role, act)
}

func (f *fakeAdmin) answerMe(w http.ResponseWriter, role fakeRole, known bool) bool {
	me := Me{Account: role.Account, Role: RoleGlobal, Domains: []string{}}
	if known && role.Delegate {
		me = Me{Account: role.Account, Role: RoleDelegate, Domains: f.active(role)}
	}
	if !known {
		return false // an administrator of the server that nobody described: the answer the test set, or {}
	}
	json.NewEncoder(w).Encode(me)
	return true
}

// worldAnswer answers from the world; scope nil is an administrator of the server, which sees it all. An operation the
// world does not answer is left to the answers a test set.
func (f *fakeAdmin) worldAnswer(w http.ResponseWriter, r *http.Request, o op, raw []byte, role fakeRole, scope []string) bool {
	in := func(domain string) bool { return scope == nil || slices.Contains(scope, domain) }
	notFound := func() bool {
		w.WriteHeader(http.StatusNotFound)
		json.NewEncoder(w).Encode(map[string]string{"error": "not_found", "message": "in English"})
		return true
	}
	seg := strings.Split(strings.Trim(r.URL.EscapedPath(), "/"), "/") // admin v1 domains {id} …
	id := ""
	if len(seg) > 3 {
		id = seg[3]
	}
	switch o.ID {
	case "me":
		if scope == nil {
			json.NewEncoder(w).Encode(Me{Account: role.Account, Role: RoleGlobal, Domains: []string{}})
		} else {
			json.NewEncoder(w).Encode(Me{Account: role.Account, Role: RoleDelegate, Domains: scope})
		}
	case "delegates", "delegate-add", "delegate-remove":
		return f.delegations(w, o, id, r, raw)
	case "domains":
		out := DomainList{Domains: []DomainLine{}}
		for _, d := range f.World.Domains {
			if in(d.ID) {
				out.Domains = append(out.Domains, d)
			}
		}
		json.NewEncoder(w).Encode(out)
	case "domain":
		if !in(id) {
			return notFound()
		}
		for _, d := range f.World.Domains {
			if d.ID == id {
				json.NewEncoder(w).Encode(DomainDocument{ID: d.ID, Domain: d.Name, Status: d.Status, Client: []string{}})
				return true
			}
		}
		return notFound()
	case "accounts":
		d := id // /admin/v1/domains/{id}/accounts
		if !in(d) {
			return notFound()
		}
		out := AccountList{Accounts: []AccountLine{}}
		for _, a := range f.World.Accounts {
			if a.Domain == d {
				out.Accounts = append(out.Accounts, AccountLine{ID: a.ID, Address: a.Address, DisplayName: a.DisplayName, Status: a.Status})
			}
		}
		json.NewEncoder(w).Encode(out)
	case "account":
		d, ok := f.domainOfAccount(id)
		if !ok || !in(d) {
			return notFound()
		}
		for _, a := range f.World.Accounts {
			if a.ID == id {
				json.NewEncoder(w).Encode(f.withDelegations(a))
			}
		}
	case "lists":
		d := id // /admin/v1/domains/{id}/lists
		if !in(d) {
			return notFound()
		}
		out := ListList{Lists: []ListLine{}}
		for _, l := range f.World.Lists {
			if l.Domain == d {
				out.Lists = append(out.Lists, ListLine{ID: l.ID, Address: l.Address, DisplayName: l.DisplayName, Members: l.Members, Hidden: l.Hidden})
			}
		}
		json.NewEncoder(w).Encode(out)
	case "list":
		d, ok := f.domainOfList(id)
		if !ok || !in(d) {
			return notFound()
		}
		for _, l := range f.World.Lists {
			if l.ID == id {
				json.NewEncoder(w).Encode(l)
			}
		}
	case "list-create":
		var b struct {
			Address string `json:"address"`
		}
		_ = json.Unmarshal(raw, &b)
		name := b.Address[strings.LastIndex(b.Address, "@")+1:]
		for _, d := range f.World.Domains {
			if d.Name == name && in(d.ID) {
				return false // in the delegate's domain: the answer the test set
			}
		}
		return notFound()
	case "search":
		out := SearchList{Addresses: []SearchLine{}}
		q := strings.ToLower(r.URL.Query().Get("q"))
		for _, s := range f.World.Found {
			if in(s.Domain) && strings.Contains(strings.ToLower(s.Address), q) {
				out.Addresses = append(out.Addresses, s)
			}
		}
		json.NewEncoder(w).Encode(out)
	case "journal":
		// A delegate reads its own lines of the journal, an administrator of the server all of them.
		out := JournalList{Lines: []JournalLine{}}
		for _, l := range f.World.Journal {
			if scope == nil || l.Actor == role.Account {
				out.Lines = append(out.Lines, l)
			}
		}
		json.NewEncoder(w).Encode(out)
	default:
		return false
	}
	return true
}

// withDelegations gives an account the domains it is a delegate of, by id's order, as the service says them.
func (f *fakeAdmin) withDelegations(a AccountDocument) AccountDocument {
	a.DelegateOf = []string{}
	for _, d := range f.World.Delegations {
		if d[1] == a.ID {
			a.DelegateOf = append(a.DelegateOf, d[0])
		}
	}
	slices.Sort(a.DelegateOf)
	return a
}

// delegations plays the three gestures of the delegates of a domain, on the world's delegations.
func (f *fakeAdmin) delegations(w http.ResponseWriter, o op, domain string, r *http.Request, raw []byte) bool {
	refuse := func(status int, code string) bool {
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]string{"error": code, "message": "in English"})
		return true
	}
	var dom *DomainLine
	for i := range f.World.Domains {
		if f.World.Domains[i].ID == domain {
			dom = &f.World.Domains[i]
		}
	}
	if dom == nil {
		return refuse(http.StatusNotFound, "not_found")
	}
	account := func(id string) (AccountDocument, bool) {
		for _, a := range f.World.Accounts {
			if a.ID == id {
				return a, true
			}
		}
		return AccountDocument{}, false
	}
	has := func(acc string) int {
		for i, d := range f.World.Delegations {
			if d == [2]string{domain, acc} {
				return i
			}
		}
		return -1
	}
	switch o.ID {
	case "delegates":
		out := DelegateList{Delegates: []AdminLine{}}
		for _, d := range f.World.Delegations {
			if d[0] != domain {
				continue
			}
			a, _ := account(d[1])
			out.Delegates = append(out.Delegates, AdminLine{Account: a.ID, Domain: a.Domain, Address: a.Address, Status: a.Status,
				DomainStatus: StatusActive, AddedAt: "2026-12-16T10:00:00.899069Z", AddedBy: cmpOr(f.World.NamedBy, "root")})
		}
		json.NewEncoder(w).Encode(out)
	case "delegate-add":
		var b struct {
			Account string `json:"account"`
		}
		_ = json.Unmarshal(raw, &b)
		a, ok := account(b.Account)
		if !ok {
			return refuse(http.StatusNotFound, "not_found")
		}
		if dom.Status != StatusActive {
			return refuse(http.StatusConflict, "state")
		}
		a.Changed = has(a.ID) < 0
		if a.Changed {
			f.World.Delegations = append(f.World.Delegations, [2]string{domain, a.ID})
		}
		json.NewEncoder(w).Encode(f.withDelegations(a))
	case "delegate-remove":
		segs := strings.Split(strings.Trim(r.URL.EscapedPath(), "/"), "/") // admin v1 domains {id} delegates {account}
		a, ok := account(segs[len(segs)-1])
		if !ok {
			return refuse(http.StatusNotFound, "not_found")
		}
		if i := has(a.ID); i >= 0 {
			f.World.Delegations = slices.Delete(f.World.Delegations, i, i+1)
			a.Changed = true
		}
		json.NewEncoder(w).Encode(f.withDelegations(a))
	}
	return true
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
