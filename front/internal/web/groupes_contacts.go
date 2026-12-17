// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Records added to a group, from the list's selection or a record, as Classic's « Groupe » menu
// (ZmContactGroupMenu): an existing group of the account's address books, or a new one. A record
// joins as a reference to it (a member of type C), as Classic adds it: the group follows the
// record's later changes. A record of a share joins as its address.

// maxGroupAdd bounds the records added at once: each is read, to skip a group, a record without
// an address and an address already there.
const maxGroupAdd = 200

// maxGroupsScanned bounds what the palette reads of each address book to find its groups.
const maxGroupsScanned = 1000

var recordsAddress = regexp.MustCompile(`^/contacts/c/[^/]+/f/[^/]+$`)

// ownBook says whether a group of this address book is offered and changed from here: one of the
// account's, neither the directory nor the trash, not a share, where a reference to a record of
// this mailbox would mean nothing.
func ownBook(b mail.Folder) bool {
	return b.ID != mail.AddressBookDirectory && b.ID != mail.AddressBookTrash && !b.Trash && !b.Link && b.Writable()
}

// paletteGroups offers the account's groups for the records the address names, then a new group.
func (s *Server) paletteGroups(w http.ResponseWriter, r *http.Request, q string) {
	ctx := r.Context()
	address := r.URL.Query().Get("adresse")
	if !strings.HasPrefix(address, s.prefix) || !recordsAddress.MatchString(address[len(s.prefix):]) {
		http.Error(w, lang(r).T("records missing"), http.StatusBadRequest)
		return
	}
	books, err := s.store.AddressBooks(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	l := lang(r)
	v := PaletteView{Query: q, TitleSection: l.T("Add to group")}
	var own []mail.Folder
	for _, b := range books {
		if ownBook(b) {
			own = append(own, b)
		}
	}
	var groups []mail.Contact
	for _, b := range own {
		for offset := 0; offset < maxGroupsScanned; offset += printPageContacts {
			page, err := s.store.ListContacts(ctx, b.ID, q, offset, printPageContacts)
			if err != nil {
				s.failure(w, r, err)
				return
			}
			for _, c := range page {
				if c.Group {
					groups = append(groups, c)
				}
			}
			if len(page) < printPageContacts {
				break
			}
		}
	}
	slices.SortStableFunc(groups, func(a, b mail.Contact) int { return cmp.Compare(mail.Fold(a.Label()), mail.Fold(b.Label())) })
	names := map[string]string{}
	for _, b := range own {
		names[b.ID] = b.Name
	}
	for _, g := range groups {
		vals, _ := json.Marshal(map[string]string{"groupe": g.ID, "carnet-groupe": g.AddressBookID})
		res := Result{Title: highlight(g.LabelIn(l), q), Icon: "user", Post: address + "/groupe", Vals: string(vals), WithoutTarget: true,
			Announcement: l.Tf("Added to group \"%s\".", g.LabelIn(l))}
		if len(own) > 1 {
			res.Detail = names[g.AddressBookID]
		}
		v.Choice = append(v.Choice, res)
	}
	v.Choice = append(v.Choice, Result{Title: []Segment{{Text: l.T("New group with the selection…")}}, Icon: "plusdossier", Action: "groupe-nouveau"})
	s.render(w, r, "palette", v)
}

// selectedRecords reads the identifiers of the path: a few, none empty.
func selectedRecords(r *http.Request) ([]string, bool) {
	ids := strings.Split(r.PathValue("id"), ",")
	return ids, len(ids) <= maxGroupAdd && !slices.Contains(ids, "")
}

// recordsAsMembers makes members of records: a reference to an own record, the address of a
// shared one; a group, a record without an address and an address already there are skipped.
func (s *Server) recordsAsMembers(ctx context.Context, book string, ids []string, have []mail.Member) ([]mail.Member, error) {
	// A reference reads as its record's current address: the address alone tells who is there.
	seen := map[string]bool{}
	for _, m := range have {
		seen[strings.ToLower(m.Email)] = true
	}
	var out []mail.Member
	for _, id := range ids {
		c, err := s.store.Contact(ctx, book, id)
		if err != nil {
			return nil, err
		}
		email := strings.ToLower(c.Email())
		if c.Group || email == "" || seen[email] {
			continue
		}
		seen[email] = true
		m := mail.Member{Name: c.LabelIn(i18n.From(ctx)), Email: c.Email(), Type: "C", Value: id}
		if strings.Contains(id, ":") { // a record of a share: its address, not a reference across accounts
			m.Type, m.Value = "I", mail.WriteAddress(c.LabelIn(i18n.From(ctx)), c.Email())
		}
		out = append(out, m)
	}
	return out, nil
}

// addToGroup adds the records of the path to an existing group of the account.
func (s *Server) addToGroup(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ids, ok := selectedRecords(r)
	if !ok {
		http.Error(w, lang(r).T("unreadable selection"), http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	gbook, gid := r.PostFormValue("carnet-groupe"), r.PostFormValue("groupe")
	book, err := s.addressBookOf(ctx, gbook) // neither the directory nor the trash
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if !ownBook(book) {
		s.refuse(w, r, lang(r).T("This group cannot be edited from here."))
		return
	}
	group, err := s.store.Contact(ctx, gbook, gid)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if !group.Group {
		s.refuse(w, r, lang(r).T("This is not a group."))
		return
	}
	added, err := s.recordsAsMembers(ctx, r.PathValue("carnet"), ids, group.Members)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if len(added) == 0 {
		s.refuse(w, r, lang(r).T("Nothing to add: already in the group, or without an address."))
		return
	}
	group.Members = append(group.Members, added...)
	if err := s.store.EditContact(ctx, *group); err != nil {
		s.failure(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// newGroupFrom makes a group of the records of the path, in their address book.
func (s *Server) newGroupFrom(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ids, ok := selectedRecords(r)
	if !ok {
		http.Error(w, lang(r).T("unreadable selection"), http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	name := strings.TrimSpace(r.PostFormValue("nom"))
	if name == "" {
		s.refuse(w, r, lang(r).T("Give the group a name."))
		return
	}
	id := r.PathValue("carnet")
	book, err := s.addressBookOf(ctx, id)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if !ownBook(book) {
		s.refuse(w, r, lang(r).T("A group is created in one of your address books."))
		return
	}
	members, err := s.recordsAsMembers(ctx, id, ids, nil)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if len(members) == 0 {
		s.refuse(w, r, lang(r).T("No record of the selection has an address."))
		return
	}
	made, err := s.store.CreateContact(ctx, mail.Contact{AddressBookID: id, Group: true, NameFull: name, Members: members})
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.goTo(w, r, s.prefix+"/contacts/c/"+url.PathEscape(id)+"/f/"+url.PathEscape(made))
}
