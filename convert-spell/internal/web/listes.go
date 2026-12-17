// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"errors"
	"net/http"
	netmail "net/mail"
	"net/url"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Distribution lists, as Classic's « Listes de distribution » folder of the contacts shows them
// (ZmAddrBookTreeController.dlFolderClicked): the lists the account owns or belongs to; for one,
// its members, unless it hides them from the directory (zimbraHideInGal) to whoever does not own
// it; joining and leaving as its policies allow (ZmContact.toggleSubscription, isLocked); and,
// for an owner, adding and removing members (DistributionListAction).

// maxMembers is how many members a list's record shows.
const maxMembers = 200

// ListView is a list's record.
type ListView struct {
	List    mail.DistributionList
	Members []string
	More    bool // more members than shown
	Hidden  bool // the server shows the members to the owners only
}

// CanJoin and CanLeave follow Classic's lock (ZmContact.isLocked): a policy that rejects closes
// the way; an unset one leaves it to the server.
func (v ListView) CanJoin() bool  { return !v.List.Member && v.List.Subscribe != mail.PolicyReject }
func (v ListView) CanLeave() bool { return v.List.Member && v.List.Unsubscribe != mail.PolicyReject }

// JoinLabel and LeaveLabel say when an owner must accept.
func (v ListView) JoinLabel() string {
	if v.List.Subscribe == mail.PolicyApproval {
		return i18n.Mark("Ask to subscribe")
	}
	return i18n.Mark("Subscribe")
}

func (v ListView) LeaveLabel() string {
	if v.List.Unsubscribe == mail.PolicyApproval {
		return i18n.Mark("Ask to unsubscribe")
	}
	return i18n.Mark("Unsubscribe")
}

// Policy says what the account cannot do itself.
func (v ListView) Policy() string {
	switch {
	case v.List.Owner:
		return ""
	case v.List.Member && v.List.Unsubscribe == mail.PolicyReject:
		return i18n.Mark("Only its owners can remove you from it.")
	case !v.List.Member && v.List.Subscribe == mail.PolicyReject:
		return i18n.Mark("Only its owners can add you to it.")
	}
	return ""
}

// ListsView is the contacts module on its lists.
type ListsView struct {
	ContactsView
	Lists []mail.DistributionList
	List  *ListView
	Error string
}

// Editable: no record is made here; InLists lights the column's line.
func (ListsView) Editable() bool { return false }
func (ListsView) InLists() bool  { return true }

var messagesLists = map[string]string{"abonne": i18n.Mark("You are subscribed to the list."), "desabonne": i18n.Mark("You are no longer subscribed to the list."),
	"demande": i18n.Mark("Request sent: an owner of the list must accept it."), "ajoutes": i18n.Mark("Members added."), "retire": i18n.Mark("Member removed.")}

// loadLists prepares the module on its lists, and on one when address is not empty.
func (s *Server) loadLists(w http.ResponseWriter, r *http.Request, address string) (*ListsView, bool) {
	ctx := r.Context()
	v := &ListsView{ContactsView: ContactsView{View: s.view(w, r)}}
	v.Module, v.Folder = "contacts", mail.Folder{ID: "contacts", Name: lang(r).T("Distribution lists")}
	v.Done = lang(r).T(messagesLists[r.URL.Query().Get("ok")])
	var err error
	if v.AddressBooks, err = s.store.AddressBooks(ctx); err != nil {
		s.failure(w, r, err)
		return nil, false
	}
	if v.Lists, err = s.store.DistributionLists(ctx); err != nil {
		s.failure(w, r, err)
		return nil, false
	}
	slices.SortStableFunc(v.Lists, func(a, b mail.DistributionList) int { return strings.Compare(mail.Fold(a.Name), mail.Fold(b.Name)) })
	if address == "" {
		return v, true
	}
	l, err := s.store.DistributionList(ctx, address)
	if err != nil {
		s.failure(w, r, err)
		return nil, false
	}
	lv := &ListView{List: *l}
	if l.HiddenInGal && !l.Owner {
		lv.Hidden = true
	} else {
		switch members, more, err := s.store.ListMembers(ctx, address, 0, maxMembers); {
		case errors.Is(err, mail.ErrRefused):
			lv.Hidden = true
		case err != nil:
			s.failure(w, r, err)
			return nil, false
		default:
			lv.Members, lv.More = members, more
		}
	}
	v.List, v.Folder.Name = lv, l.Name
	return v, true
}

// lists shows the lists, and the one asked for: the whole page, or its record for htmx.
func (s *Server) lists(w http.ResponseWriter, r *http.Request) {
	v, ok := s.loadLists(w, r, r.PathValue("adresse"))
	if !ok {
		return
	}
	if r.Header.Get("HX-Request") == "true" {
		s.render(w, r, "fiche-liste", v)
		return
	}
	s.render(w, r, "listes", v)
}

func (s *Server) backToList(w http.ResponseWriter, r *http.Request, address, ok string) {
	http.Redirect(w, r, s.prefix+"/contacts/listes/"+url.PathEscape(address)+"?ok="+ok, http.StatusSeeOther)
}

// subscribeList joins or leaves a list, as its policy allows.
func (s *Server) subscribeList(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	address := r.PathValue("adresse")
	op := r.PostFormValue("op")
	if op != "rejoindre" && op != "quitter" {
		http.Error(w, lang(r).T("Unknown action."), http.StatusBadRequest)
		return
	}
	status, err := s.store.Subscribe(r.Context(), address, op == "rejoindre")
	switch {
	case errors.Is(err, mail.ErrRefused):
		s.refuse(w, r, lang(r).T("The list does not accept this request: only its owners can change its members."))
		return
	case err != nil:
		s.failure(w, r, err)
		return
	}
	ok := map[string]string{mail.Subscribed: "abonne", mail.Unsubscribed: "desabonne", mail.AwaitingApproval: "demande"}[status]
	s.backToList(w, r, address, ok)
}

// changeMembers adds members, or removes one, for an owner of the list: the server refuses others.
func (s *Server) changeMembers(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	address := r.PathValue("adresse")
	var add, remove []string // the server says whether the account owns the list
	ok := ""
	switch r.PostFormValue("op") {
	case "ajouter":
		for _, a := range strings.FieldsFunc(r.PostFormValue("adresses"), func(c rune) bool { return c == '\n' || c == '\r' || c == ',' || c == ';' }) {
			if a = strings.TrimSpace(a); a == "" {
				continue
			}
			p, err := netmail.ParseAddress(a)
			if err != nil {
				s.refuse(w, r, lang(r).Tf("This address is not valid: %s", a))
				return
			}
			add = append(add, p.Address)
		}
		if len(add) == 0 {
			s.refuse(w, r, lang(r).T("Give at least one address."))
			return
		}
		ok = "ajoutes"
	case "retirer":
		if m := strings.TrimSpace(r.PostFormValue("membre")); m != "" {
			remove = []string{m}
		} else {
			s.refuse(w, r, lang(r).T("Choose the member to remove."))
			return
		}
		ok = "retire"
	default:
		http.Error(w, lang(r).T("Unknown action."), http.StatusBadRequest)
		return
	}
	switch err := s.store.ChangeMembers(ctx, address, add, remove); {
	case errors.Is(err, mail.ErrRefused):
		s.refuse(w, r, lang(r).T("Only the owners of the list can change its members."))
		return
	case errors.Is(err, mail.ErrUnknown):
		s.refuse(w, r, lang(r).T("The server does not know one of these addresses."))
		return
	case err != nil:
		s.failure(w, r, err)
		return
	}
	s.backToList(w, r, address, ok)
}
