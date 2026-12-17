// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"errors"
	"net/http"
	netmail "net/mail"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// PersonCardView is the card over an address, as Classic's tooltip on a person
// (abook.Contacts#Tooltip): the name and its role, the mobile, work and home numbers, the address,
// for a directory entry its addresses and notes; or the address alone.
type PersonCardView struct {
	Address string
	Contact *mail.Contact // nil: neither the account's contacts nor the directory know it
}

// Phones are the numbers Classic's card shows, in its order.
func (v PersonCardView) Phones() []mail.Phone {
	var out []mail.Phone
	for _, kind := range []string{"mobilePhone", "workPhone", "homePhone"} {
		for _, p := range v.Contact.Phones {
			if p.Kind == kind {
				out = append(out, p)
			}
		}
	}
	return out
}

// Emails are the addresses it shows: a directory entry's, three at most, as Classic; a record's, the
// one hovered.
func (v PersonCardView) Emails() []string {
	if v.Contact.AddressBookID == mail.AddressBookDirectory && len(v.Contact.Emails) <= 3 {
		return v.Contact.Emails
	}
	return []string{v.Address}
}

// Notes are a directory entry's, cut at 500 characters as Classic cuts them.
func (v PersonCardView) Notes() string {
	if v.Contact.AddressBookID != mail.AddressBookDirectory {
		return ""
	}
	if r := []rune(v.Contact.Notes); len(r) > 500 {
		return string(r[:500]) + "…"
	}
	return v.Contact.Notes
}

// maxCardAddress bounds the address asked about (RFC 5321).
const maxCardAddress = 254

// personCard answers the card shown over an address in a message. Who it is comes from the
// account's contacts or the directory, never from anywhere else: no remote avatar. The address
// comes in the body, so that no access log keeps it.
func (s *Server) personCard(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	address := strings.TrimSpace(r.PostFormValue("a"))
	if p, err := netmail.ParseAddress(address); err != nil || p.Address != address || len(address) > maxCardAddress {
		http.Error(w, lang(r).T("unreadable address"), http.StatusBadRequest)
		return
	}
	v := PersonCardView{Address: address}
	c, err := s.store.ContactByAddress(r.Context(), address)
	switch {
	case err == nil:
		v.Contact = c
	case !errors.Is(err, mail.ErrNotFound):
		s.failure(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	s.render(w, r, "carte-personne", v)
}
