// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

var proofDeleteList = i18n.Mark("To delete this list, give your password and a code again.")

// The screens of the distribution lists (contract 1.1): a domain's lists, a list with its addresses and its members, and
// the page that says what deleting it takes away. Only the deletion asks a fresh proof; where each gesture goes back to is
// built here from the route, as in the first tranche.

const maxMembersAtOnce = 100 // what the contract takes in one gesture

// The names of the sections and of the templates of these screens, identifiers that are never shown.
const (
	secDomains    = "domaines"
	tplLists      = "listes"
	tplList       = "liste"
	tplListDelete = "liste-supprimer"
)

func (s *Server) routesLists(mux *http.ServeMux) {
	p := s.prefix
	mux.HandleFunc("GET "+p+"/domaines/{id}/listes", s.require(s.listsPage))
	mux.HandleFunc("POST "+p+"/domaines/{id}/listes", s.require(s.listCreate))
	mux.HandleFunc("GET "+p+"/listes/{id}", s.require(s.listPage))
	mux.HandleFunc("POST "+p+"/listes/{id}/modifier", s.require(s.listChange))
	mux.HandleFunc("POST "+p+"/listes/{id}/alias", s.require(s.listAliasAdd))
	mux.HandleFunc("POST "+p+"/listes/{id}/alias/retirer", s.require(s.listAliasRemove))
	mux.HandleFunc("POST "+p+"/listes/{id}/membres", s.require(s.listMembersAdd))
	mux.HandleFunc("POST "+p+"/listes/{id}/membres/retirer", s.require(s.listMemberRemove))
	mux.HandleFunc("GET "+p+"/listes/{id}/supprimer", s.require(s.listDeletePage))
	mux.HandleFunc("POST "+p+"/listes/{id}/supprimer", s.require(s.listDelete))
}

func (s *Server) listBack(id string) string { return s.prefix + "/listes/" + url.PathEscape(id) }

func (s *Server) listsBack(domain string) string {
	return s.prefix + "/domaines/" + url.PathEscape(domain) + "/listes"
}

var (
	msgListCreated  = i18n.Mark("The list %s is created.")
	msgListChanged  = i18n.Mark("The list %s is changed.")
	msgListGone     = i18n.Mark("The list %s is deleted: %d members and %d shares went with it.")
	msgMembersAdded = i18n.Mark("Members added: %d. Already members: %d.")
	msgMemberOut    = i18n.Mark("%s is no longer a member.")
	msgAddressAdded = i18n.Mark("The address %s is added.")
	msgAddressOut   = i18n.Mark("The address %s is removed.")
	msgNoAddresses  = i18n.Mark("Give one address, or up to 100.")
)

// --- a domain's lists ---

type listsView struct {
	Domain DomainDocument
	Lists  []ListLine
	Next   string
	After  string
	Draft  map[string]string // a refused creation of a list
}

func (s *Server) listsPage(w http.ResponseWriter, r *http.Request, se *session) {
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
	after := r.URL.Query().Get("after")
	lists, err := s.admin.Lists(r.Context(), who, id, after, 0)
	v := listsView{Domain: d, After: after}
	s.mu.Lock()
	if se.draftOf == id && se.draft != nil && se.draft["kind"] == "list" { // given back to the domain it was typed for, once
		v.Draft, se.draft = se.draft, nil
	}
	s.mu.Unlock()
	title := lang(r).Tf("Lists of %s", d.Domain)
	if err != nil {
		if isToken(err) {
			s.expired(w, r, se)
			return
		}
		// The domain is shown, its lists say why they are not.
		s.render(w, r, se, http.StatusOK, tplLists, view{Title: title, Section: secDomains, Error: sentence(lang(r), err), Data: v})
		return
	}
	v.Lists = lists.Lists
	if lists.Next != nil {
		v.Next = *lists.Next
	}
	s.render(w, r, se, http.StatusOK, tplLists, view{Title: title, Section: secDomains, Data: v})
}

func (s *Server) listCreate(w http.ResponseWriter, r *http.Request, se *session) {
	id := idOf(r, "id")
	if id == "" {
		s.notFound(w, r, se)
		return
	}
	typed, name, desc := strings.TrimSpace(r.PostFormValue("adresse")), strings.TrimSpace(r.PostFormValue("nom")), strings.TrimSpace(r.PostFormValue("description"))
	hidden := r.PostFormValue("masquee") == "1"
	who := s.caller(r, se)
	address, err := s.addressIn(r.Context(), who, id, typed)
	var l ListDocument
	if err == nil {
		l, err = s.admin.CreateList(r.Context(), who, address, name, desc, hidden)
	}
	if err != nil {
		if isToken(err) {
			s.expired(w, r, se)
			return
		}
		draft := map[string]string{"kind": "list", "address": typed, "name": name, "description": desc}
		if hidden {
			draft["hidden"] = "1"
		}
		s.mu.Lock()
		se.draft, se.draftOf = draft, id
		s.mu.Unlock()
		s.setFlash(se, "!"+sentence(lang(r), err))
		http.Redirect(w, r, s.listsBack(id), http.StatusSeeOther)
		return
	}
	s.setFlash(se, lang(r).Tf(msgListCreated, l.Address))
	http.Redirect(w, r, s.listBack(l.ID), http.StatusSeeOther)
}

// --- a list ---

type listView struct {
	L       ListDocument
	Members []string
	Next    string
	After   string
	Asked   bool // the members were asked and did not come: the page says so
}

func (s *Server) listPage(w http.ResponseWriter, r *http.Request, se *session) {
	id := idOf(r, "id")
	if id == "" {
		s.notFound(w, r, se)
		return
	}
	who := s.caller(r, se)
	l, err := s.admin.List(r.Context(), who, id)
	if err != nil {
		s.failed(w, r, se, secDomains, err)
		return
	}
	after := r.URL.Query().Get("after")
	members, err := s.admin.ListMembers(r.Context(), who, id, after, 0)
	v := listView{L: l, After: after}
	title := l.Address
	if title == "" {
		title = l.ID
	}
	if err != nil {
		if isToken(err) {
			s.expired(w, r, se)
			return
		}
		s.render(w, r, se, http.StatusOK, tplList, view{Title: title, Section: secDomains, Error: sentence(lang(r), err), Data: v})
		return
	}
	v.Members = members.Members
	if members.Next != nil {
		v.Next = *members.Next
	}
	s.render(w, r, se, http.StatusOK, tplList, view{Title: title, Section: secDomains, Data: v})
}

// listGesture runs a gesture of a list that answers with the list: its message names the list's address, or the one the
// gesture is about, and says so when nothing changed (the state was there already).
func (s *Server) listGesture(w http.ResponseWriter, r *http.Request, se *session, done string, named string,
	do func(ctx context.Context, who Caller, id string) (ListDocument, error)) {
	id := idOf(r, "id")
	if id == "" {
		s.notFound(w, r, se)
		return
	}
	l := lang(r)
	s.gesture(w, r, se, s.listBack(id), "", func(ctx context.Context, who Caller) (string, error) {
		d, err := do(ctx, who, id)
		if err != nil {
			return "", err
		}
		name := d.Address
		if named != "" {
			name = named
		}
		if !d.Changed {
			return l.Tf(msgNothingChanged, name), nil
		}
		return l.Tf(done, name), nil
	})
}

func (s *Server) listChange(w http.ResponseWriter, r *http.Request, se *session) {
	name, desc := strings.TrimSpace(r.PostFormValue("nom")), strings.TrimSpace(r.PostFormValue("description"))
	hidden := r.PostFormValue("masquee") == "1"
	s.listGesture(w, r, se, msgListChanged, "", func(ctx context.Context, who Caller, id string) (ListDocument, error) {
		return s.admin.ChangeList(ctx, who, id, ListChange{DisplayName: &name, Description: &desc, Hidden: &hidden})
	})
}

func (s *Server) listAliasAdd(w http.ResponseWriter, r *http.Request, se *session) {
	typed := r.PostFormValue("adresse")
	s.listGesture(w, r, se, msgAddressAdded, "", func(ctx context.Context, who Caller, id string) (ListDocument, error) {
		own, err := s.admin.List(ctx, who, id)
		if err != nil {
			return ListDocument{}, err
		}
		address, err := s.addressIn(ctx, who, own.Domain, typed)
		if err != nil {
			return ListDocument{}, err
		}
		d, err := s.admin.AddListAlias(ctx, who, id, address)
		d.Address = address // the message names the address added
		return d, err
	})
}

func (s *Server) listAliasRemove(w http.ResponseWriter, r *http.Request, se *session) {
	address := strings.TrimSpace(r.PostFormValue("adresse"))
	s.listGesture(w, r, se, msgAddressOut, address, func(ctx context.Context, who Caller, id string) (ListDocument, error) {
		return s.admin.RemoveListAlias(ctx, who, id, address)
	})
}

func (s *Server) listMemberRemove(w http.ResponseWriter, r *http.Request, se *session) {
	address := strings.TrimSpace(r.PostFormValue("adresse"))
	s.listGesture(w, r, se, msgMemberOut, address, func(ctx context.Context, who Caller, id string) (ListDocument, error) {
		return s.admin.RemoveMember(ctx, who, id, address)
	})
}

// addressesOf reads the addresses typed in a field: separated by spaces, commas, semicolons or lines, each once.
func addressesOf(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, a := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r' }) {
		if !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	return out
}

func (s *Server) listMembersAdd(w http.ResponseWriter, r *http.Request, se *session) {
	id := idOf(r, "id")
	if id == "" {
		s.notFound(w, r, se)
		return
	}
	l := lang(r)
	addresses := addressesOf(r.PostFormValue("adresses"))
	if len(addresses) == 0 || len(addresses) > maxMembersAtOnce {
		s.setFlash(se, "!"+l.T(msgNoAddresses))
		http.Redirect(w, r, s.listBack(id), http.StatusSeeOther)
		return
	}
	s.gesture(w, r, se, s.listBack(id), "", func(ctx context.Context, who Caller) (string, error) {
		a, err := s.admin.AddMembers(ctx, who, id, addresses)
		if err != nil {
			return "", err
		}
		return l.Tf(msgMembersAdded, len(a.Added), len(a.Unchanged)), nil
	})
}

// --- deleting a list ---

type listDeleteView struct{ L ListDocument }

// listDeletePage says what deleting the list takes away, before the gesture: its members, the shares given to it, and
// that its addresses leave the other lists that hold them as members. The gesture itself asks a fresh proof.
func (s *Server) listDeletePage(w http.ResponseWriter, r *http.Request, se *session) {
	id := idOf(r, "id")
	if id == "" {
		s.notFound(w, r, se)
		return
	}
	l, err := s.admin.List(r.Context(), s.caller(r, se), id)
	if err != nil {
		s.failed(w, r, se, secDomains, err)
		return
	}
	title := l.Address
	if title == "" {
		title = l.ID
	}
	s.render(w, r, se, http.StatusOK, tplListDelete, view{Title: title, Section: secDomains, Data: listDeleteView{L: l}})
}

func (s *Server) listDelete(w http.ResponseWriter, r *http.Request, se *session) {
	id := idOf(r, "id")
	if id == "" {
		s.notFound(w, r, se)
		return
	}
	// Where it goes back to is the list's domain, read from the service: never from the form.
	cur, err := s.admin.List(r.Context(), s.caller(r, se), id)
	if err != nil {
		s.failed(w, r, se, secDomains, err)
		return
	}
	l := lang(r)
	address := cur.Address
	if address == "" {
		address = cur.ID
	}
	s.gesture(w, r, se, s.listsBack(cur.Domain), proofDeleteList, func(ctx context.Context, who Caller) (string, error) {
		g, err := s.admin.DeleteList(ctx, who, id)
		if err != nil {
			return "", err
		}
		if !g.Changed {
			return l.Tf(msgNothingChanged, address), nil
		}
		return l.Tf(msgListGone, address, g.Members, g.Shares), nil
	})
}
