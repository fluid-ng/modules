// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// ErrNotAdmin: the token is neither a global administrator's nor a delegated administrator's administration token.
var ErrNotAdmin = errors.New("zimbra: the token is not an administrator's administration token")

// ProveAdmin proves, with the token alone, that it is an administration token, and of which kind: a global
// administrator's (ProveGlobalAdmin, unchanged) or a delegated administrator's.
//
// A delegated administrator is proved by two calls that must both succeed. GetInfo, by the administration port: the identity,
// and zimbraIsDelegatedAdminAccount = TRUE. Then GetAllEffectiveRights, which only the administration namespace answers: the
// webmail session of a delegated administrator is refused there, which GetInfo alone cannot tell. GetAccount on the account itself
// proves nothing for a delegate: one who has no right on accounts is refused it, even on its own.
//
// A refusal of either call, or an answer that does not confirm, is ErrNotAdmin; only a failure to reach the server is its own
// error, which the caller does not take for a refusal.
func (s *AdminStore) ProveAdmin(ctx context.Context) (admin.Identity, error) {
	var info struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Attrs struct {
			Attrs map[string]json.RawMessage `json:"_attrs"`
		} `json:"attrs"`
	}
	if err := s.c.Call(ctx, admin.Token(ctx), nsAccount, "GetInfo", map[string]any{"sections": "attrs"}, &info); err != nil {
		if answeredNo(err) {
			return admin.Identity{}, ErrNotAdmin
		}
		return admin.Identity{}, err
	}
	if info.ID == "" || info.Name == "" {
		return admin.Identity{}, errors.New("zimbra: GetInfoResponse without an identity")
	}
	switch {
	case strings.EqualFold(text(info.Attrs.Attrs["zimbraIsAdminAccount"]), "TRUE"):
		who, err := s.ProveGlobalAdmin(ctx)
		if errors.Is(err, ErrNotGlobalAdmin) {
			return admin.Identity{}, ErrNotAdmin
		}
		return who, err
	case strings.EqualFold(text(info.Attrs.Attrs["zimbraIsDelegatedAdminAccount"]), "TRUE"):
		var none json.RawMessage
		err := s.call(ctx, "GetAllEffectiveRights", map[string]any{}, &none)
		switch {
		case err != nil && answeredNo(err):
			return admin.Identity{}, ErrNotAdmin
		case err != nil:
			return admin.Identity{}, err
		}
		return admin.Identity{ID: info.ID, Name: info.Name, Delegated: true}, nil
	}
	return admin.Identity{}, ErrNotAdmin
}

// Perimeter is what the token's administrator may do on one target, as the server says it in GetEffectiveRights, never by the
// status of the answer: a target outside the administrator's reach answers 200 with empty lists. The zero value is « nothing »,
// and is also what a target that does not exist gives: the two are not told apart.
type Perimeter struct {
	See bool // getAttrs is all: the administrator reads every attribute
	Set bool // see DomainPerimeter and AccountPerimeter
}

// rightsOf reads GetEffectiveRights of the signed-in administrator on one target, by name or by identifier. It keeps the
// constraint an entry of setAttrs carries: the server's way to say « this attribute, but only to these values ».
func (s *AdminStore) rightsOf(ctx context.Context, targetType, by, key string) (getAll, setAll bool, set map[string]bool, constrained map[string]bool, err error) {
	var rep struct {
		Target one[struct {
			SetAttrs one[struct {
				All flag `json:"all"`
				A   []struct {
					N          string          `json:"n"`
					Constraint json.RawMessage `json:"constraint"`
				} `json:"a"`
			}] `json:"setAttrs"`
			GetAttrs one[struct {
				All flag `json:"all"`
			}] `json:"getAttrs"`
		}] `json:"target"`
	}
	body := map[string]any{"target": map[string]any{"type": targetType, "by": by, "_content": key}, "expandAllAttrs": "setAttrs"}
	if err = s.call(ctx, "GetEffectiveRights", body, &rep); err != nil {
		if errors.Is(err, admin.ErrNotFound) || isPermDenied(err) {
			return false, false, nil, nil, nil // not told apart from a target outside the reach
		}
		return false, false, nil, nil, err
	}
	t := rep.Target.v
	set, constrained = map[string]bool{}, map[string]bool{}
	for _, a := range t.SetAttrs.v.A {
		set[a.N] = true
		if c := strings.TrimSpace(string(a.Constraint)); c != "" && c != "null" && c != "{}" {
			constrained[a.N] = true
		}
	}
	return bool(t.GetAttrs.v.All), bool(t.SetAttrs.v.All), set, constrained, nil
}

func isPermDenied(err error) bool {
	var refused *admin.Refused
	return errors.As(err, &refused)
}

// DomainPerimeter is what the administrator may do on a domain: See when the server gives getAttrs all (getDomain), Set when it gives
// setAttrs all (modifyDomain). Neither for a domain outside the reach and for one that does not exist.
func (s *AdminStore) DomainPerimeter(ctx context.Context, domain string) (Perimeter, error) {
	getAll, setAll, _, _, err := s.rightsOf(ctx, "domain", "name", domain)
	return Perimeter{See: getAll, Set: setAll}, err
}

// AccountPerimeter is what the administrator may do on an account, read by its identifier: See when the server gives getAttrs all,
// Set when it lets the administrator set attr: all attributes, or this one, and under no constraint (a constraint, which could
// forbid the value the gesture needs, counts as « no »).
func (s *AdminStore) AccountPerimeter(ctx context.Context, id, attr string) (Perimeter, error) {
	getAll, setAll, set, constrained, err := s.rightsOf(ctx, "account", "id", id)
	if err != nil {
		return Perimeter{}, err
	}
	canSet := (setAll || set[attr]) && !constrained[attr]
	return Perimeter{See: getAll, Set: canSet}, nil
}

// DelegateReach is where the token's administrator has rights, as GetAllEffectiveRights says it, in one call: the domains it holds
// rights on, and the accounts it may list. It says nothing of where an account is today: that is the search of a domain.
type DelegateReach struct {
	Domains     map[string]Perimeter // the domains named (entries), by name: getAttrs all and setAttrs all
	AllDomains  bool                 // rights on every domain: each is then read by DomainPerimeter
	ListDomains map[string]bool      // the domains whose accounts it may list (account, inDomains, listAccount)
	ListAll     bool                 // it may list the accounts of every domain
	Entries     []string             // accounts named one by one (account, entries): candidates, listed or not
}

// Lists tells whether the administrator may list the accounts of a domain: a right the server gives, read in the reach, and never
// deduced from a search that happened to succeed.
func (r DelegateReach) Lists(domain string) bool { return r.ListAll || r.ListDomains[domain] }

// DelegateReach reads GetAllEffectiveRights of the signed-in administrator.
func (s *AdminStore) DelegateReach(ctx context.Context) (DelegateReach, error) {
	type info struct {
		Right    []struct{ N string } `json:"right"`
		GetAttrs one[struct {
			All flag `json:"all"`
		}] `json:"getAttrs"`
		SetAttrs one[struct {
			All flag `json:"all"`
		}] `json:"setAttrs"`
	}
	type part struct {
		Domain []struct{ Name string } `json:"domain"`
		Entry  []struct{ Name string } `json:"entry"`
		Rights one[info]               `json:"rights"`
	}
	var rep struct {
		Target []struct {
			Type      string    `json:"type"`
			All       one[info] `json:"all"`
			InDomains []part    `json:"inDomains"`
			Entries   []part    `json:"entries"`
		} `json:"target"`
	}
	if err := s.call(ctx, "GetAllEffectiveRights", map[string]any{}, &rep); err != nil {
		return DelegateReach{}, err
	}
	r := DelegateReach{Domains: map[string]Perimeter{}, ListDomains: map[string]bool{}}
	lists := func(i info) bool {
		for _, x := range i.Right {
			if x.N == "listAccount" {
				return true
			}
		}
		return false
	}
	for _, t := range rep.Target {
		switch t.Type {
		case "domain":
			r.AllDomains = r.AllDomains || bool(t.All.v.GetAttrs.v.All) || len(t.All.v.Right) > 0
			for _, e := range t.Entries {
				for _, n := range e.Entry {
					i := e.Rights.v
					p := r.Domains[n.Name]
					p.See = p.See || bool(i.GetAttrs.v.All)
					p.Set = p.Set || bool(i.SetAttrs.v.All)
					r.Domains[n.Name] = p
				}
			}
		case "account":
			r.ListAll = r.ListAll || lists(t.All.v)
			for _, d := range t.InDomains {
				if lists(d.Rights.v) {
					for _, n := range d.Domain {
						r.ListDomains[n.Name] = true
					}
				}
			}
			for _, e := range t.Entries {
				for _, n := range e.Entry {
					r.Entries = append(r.Entries, n.Name)
				}
			}
		}
	}
	return r, nil
}

// AccountsIn lists the accounts of a domain by the token's own search, to the end: each page is read until the server says there is no
// more. The accounts come by their identifier and the name they have today. Complete is false when max accounts were read and
// more remain, and the caller then takes no decision from the list.
func (s *AdminStore) AccountsIn(ctx context.Context, domain string, max int) (accounts map[string]string, complete bool, err error) {
	return s.entriesIn(ctx, "accounts", domain, max)
}

// AccountsAndResourcesIn is AccountsIn with the calendar resources of the domain: they have a password, and may be signed in to.
func (s *AdminStore) AccountsAndResourcesIn(ctx context.Context, domain string, max int) (map[string]string, bool, error) {
	return s.entriesIn(ctx, "accounts,resources", domain, max)
}

func (s *AdminStore) entriesIn(ctx context.Context, types, domain string, max int) (accounts map[string]string, complete bool, err error) {
	const page = 200
	accounts = map[string]string{}
	for offset := 0; ; offset += page {
		p, err := s.search(ctx, types, domain, "", offset, page)
		var fault *Fault
		if errors.As(err, &fault) && fault.Code == "account.TOO_MANY_SEARCH_RESULTS" {
			// the server's own bound on a search: the list is not complete, which the caller reads as too many, not as a failure
			return accounts, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		for _, a := range p.Accounts {
			accounts[a.ID] = a.Name
		}
		if len(accounts) >= max && p.More {
			return accounts, false, nil
		}
		if !p.More {
			return accounts, true, nil
		}
		if len(p.Accounts) == 0 {
			return accounts, false, nil // a page that says « more » and is empty ends nothing
		}
	}
}
