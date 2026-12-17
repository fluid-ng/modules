// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The delegates of a domain (contract 1.2): the accounts that administer the domain and what it holds, and nothing of the
// server. Only an administrator of the server names or removes one, and both want a fresh proof. An account is named by its
// primary address, which the service's search resolves, and a page says whose account it is before the gesture is made.

const tplDelegates = "delegues"

func (s *Server) routesDelegates(mux *http.ServeMux) {
	p := s.prefix
	mux.HandleFunc("GET "+p+"/domaines/{id}/delegues", s.require(s.serverOnly(s.delegatesPage)))
	mux.HandleFunc("POST "+p+"/domaines/{id}/delegues", s.require(s.serverOnly(s.delegateFind)))
	mux.HandleFunc("POST "+p+"/domaines/{id}/delegues/nommer", s.require(s.serverOnly(s.delegateAdd)))
	mux.HandleFunc("GET "+p+"/domaines/{id}/delegues/{account}/retirer", s.require(s.serverOnly(s.delegateRemovePage)))
	mux.HandleFunc("POST "+p+"/domaines/{id}/delegues/{account}/retirer", s.require(s.serverOnly(s.delegateRemove)))
}

var (
	msgNoAccountOfAddress = i18n.Mark("No account has this address as its primary address.")
	msgDelegateAdding     = i18n.Mark("Making %s a delegate of %s: it will administer this domain and what it holds (accounts, lists, search, its own lines of the journal), and sign in to this console.")
	msgDelegateRemoving   = i18n.Mark("Taking away the delegation of %s over %s. When it is its last, its sessions of the console end.")
	msgDelegateAdded      = i18n.Mark("%s is now a delegate of %s.")
	msgDelegateRemoved    = i18n.Mark("%s is no longer a delegate of %s.")
	proofDelegate         = i18n.Mark("To name or remove a delegate, give your password and a code again.")
)

func (s *Server) delegatesBack(id string) string {
	return s.prefix + "/domaines/" + url.PathEscape(id) + "/delegues"
}

// delegateRow is a delegate as the table shows it: when it was named, to the minute, and the address of who named it.
type delegateRow struct {
	AdminLine
	When, By string
}

type delegatesView struct {
	Domain    DomainDocument
	Delegates []delegateRow
	Draft     map[string]string // the address typed for an account that was not found
}

func (s *Server) delegatesPage(w http.ResponseWriter, r *http.Request, se *session) {
	id := idOf(r, "id")
	if id == "" {
		s.notFound(w, r, se)
		return
	}
	who := s.caller(r, se)
	d, err := s.admin.Domain(r.Context(), who, id)
	if err != nil {
		s.failed(w, r, se, secDomains, err)
		return
	}
	list, err := s.admin.Delegates(r.Context(), who, id)
	if err != nil {
		s.failed(w, r, se, secDomains, err)
		return
	}
	v := delegatesView{Domain: d}
	byAddress := map[string]string{} // who named them, read once each
	for _, l := range list.Delegates {
		by, ok := byAddress[l.AddedBy]
		if !ok && strings.HasPrefix(l.AddedBy, "unix:") {
			// A command of root on the server (unix:<user>), which is no account: said as it comes.
			by, ok = l.AddedBy, true
			byAddress[l.AddedBy] = by
		}
		if !ok {
			if a, err := s.admin.Account(r.Context(), who, l.AddedBy); err == nil {
				by = a.Address
			}
			byAddress[l.AddedBy] = by
		}
		v.Delegates = append(v.Delegates, delegateRow{AdminLine: l, When: minuteOf(l.AddedAt), By: by})
	}
	s.mu.Lock()
	if se.draftOf == id && se.draft != nil && se.draft["kind"] == "delegate" { // given back once, to the domain it was typed for
		v.Draft, se.draft = se.draft, nil
	}
	s.mu.Unlock()
	s.render(w, r, se, http.StatusOK, tplDelegates, view{Title: lang(r).Tf("Delegates of %s", d.Domain), Section: secDomains, Data: v})
}

// delegateFind resolves the address typed: an account has it as its primary address, or the form comes back saying none
// does. It makes no gesture; the page it shows makes it, once the administrator has seen whose account it is.
func (s *Server) delegateFind(w http.ResponseWriter, r *http.Request, se *session) {
	id := idOf(r, "id")
	if id == "" {
		s.notFound(w, r, se)
		return
	}
	typed := strings.TrimSpace(r.PostFormValue("adresse"))
	who := s.caller(r, se)
	d, err := s.admin.Domain(r.Context(), who, id)
	if err != nil {
		s.failed(w, r, se, secDomains, err)
		return
	}
	var found *SearchLine
	if typed != "" {
		list, err := s.admin.Search(r.Context(), who, typed, 0)
		if err != nil {
			s.failed(w, r, se, secDomains, err)
			return
		}
		for i, line := range list.Addresses {
			if line.Primary && strings.EqualFold(line.Address, typed) {
				found = &list.Addresses[i]
				break
			}
		}
	}
	if found == nil {
		s.mu.Lock()
		se.draft, se.draftOf = map[string]string{"kind": "delegate", "address": typed}, id
		s.mu.Unlock()
		s.setFlash(se, "!"+lang(r).T(msgNoAccountOfAddress))
		http.Redirect(w, r, s.delegatesBack(id), http.StatusSeeOther)
		return
	}
	l := lang(r)
	s.render(w, r, se, http.StatusOK, tplConfirm, view{Title: l.Tf("Make %s a delegate", found.Address), Section: secDomains, Data: confirmView{
		Intro: l.Tf(msgDelegateAdding, found.Address, d.Domain), Action: s.delegatesBack(id) + "/nommer",
		Label: l.T("Make a delegate"), Back: s.delegatesBack(id), Keep: l.T("Cancel"), Plain: true,
		Fields: []kv{{"compte", found.Account}}}})
}

func (s *Server) delegateAdd(w http.ResponseWriter, r *http.Request, se *session) {
	id, account := idOf(r, "id"), strings.TrimSpace(r.PostFormValue("compte"))
	if id == "" || !coreID.MatchString(account) {
		s.notFound(w, r, se)
		return
	}
	l := lang(r)
	s.gesture(w, r, se, s.delegatesBack(id), proofDelegate, func(ctx context.Context, who Caller) (string, error) {
		d, err := s.admin.Domain(ctx, who, id)
		if err != nil {
			return "", err
		}
		a, err := s.admin.AddDelegate(ctx, who, id, account)
		if err != nil {
			return "", err
		}
		if !a.Changed {
			return l.Tf(msgNothingChanged, a.Address), nil
		}
		return l.Tf(msgDelegateAdded, a.Address, d.Domain), nil
	})
}

func (s *Server) delegateRemovePage(w http.ResponseWriter, r *http.Request, se *session) {
	id, account := idOf(r, "id"), idOf(r, "account")
	if id == "" || account == "" {
		s.notFound(w, r, se)
		return
	}
	who := s.caller(r, se)
	d, err := s.admin.Domain(r.Context(), who, id)
	if err != nil {
		s.failed(w, r, se, secDomains, err)
		return
	}
	a, err := s.admin.Account(r.Context(), who, account)
	if err != nil {
		s.failed(w, r, se, secDomains, err)
		return
	}
	name := a.Address
	if name == "" {
		name = a.ID
	}
	l := lang(r)
	s.render(w, r, se, http.StatusOK, tplConfirm, view{Title: l.Tf("Take away the delegation of %s", name), Section: secDomains, Data: confirmView{
		Intro: l.Tf(msgDelegateRemoving, name, d.Domain), Action: s.delegatesBack(id) + "/" + url.PathEscape(account) + "/retirer",
		Label: l.T("Take away the delegation"), Back: s.delegatesBack(id)}})
}

func (s *Server) delegateRemove(w http.ResponseWriter, r *http.Request, se *session) {
	id, account := idOf(r, "id"), idOf(r, "account")
	if id == "" || account == "" {
		s.notFound(w, r, se)
		return
	}
	l := lang(r)
	s.gesture(w, r, se, s.delegatesBack(id), proofDelegate, func(ctx context.Context, who Caller) (string, error) {
		d, err := s.admin.Domain(ctx, who, id)
		if err != nil {
			return "", err
		}
		a, err := s.admin.RemoveDelegate(ctx, who, id, account)
		if err != nil {
			return "", err
		}
		if !a.Changed {
			return l.Tf(msgNothingChanged, a.Address), nil
		}
		return l.Tf(msgDelegateRemoved, a.Address, d.Domain), nil
	})
}

// delegation is a domain an account is a delegate of, as its page shows it.
type delegation struct{ ID, Name string }

// delegationsOf reads the names of the domains an account is a delegate of. A delegate who looks at an account sees the
// domains that are its own, by name; the others it counts, and does not name (they are no business of its).
func (s *Server) delegationsOf(r *http.Request, who Caller, ids []string) (named []delegation, others int) {
	own := meOf(r)
	for _, id := range ids {
		if own.Role == RoleDelegate && !contains(own.Domains, id) {
			others++
			continue
		}
		d := delegation{ID: id, Name: id}
		if doc, err := s.admin.Domain(r.Context(), who, id); err == nil && doc.Domain != "" {
			d.Name = doc.Domain
		}
		named = append(named, d)
	}
	return named, others
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// minuteOf writes a date of the contract (RFC 3339) to the minute: "2026-12-17 01:55". A text that is not a date is kept.
func minuteOf(v string) string {
	if len(v) >= 16 && v[10] == 'T' {
		return v[:10] + " " + v[11:16]
	}
	return v
}
