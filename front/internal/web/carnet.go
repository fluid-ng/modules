// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"net/http"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The composer's address book: Classic's « Sélectionner des adresses » (ZmContactPicker). A search
// in one address book, or in the directory; each address joins À, Cc or Cci. A contact with
// several addresses gives a row for each, as in Classic. The groups are left out: a search does not
// give their members' addresses (they would have to be read one by one); the completion of the
// fields still finds the directory's lists.

// bookStep is the number of contacts a page of results reads.
const bookStep = 50

// BookView is a page of results.
type BookView struct {
	Rows  []mail.Address
	Book  string
	Query string
	Next  int // rank of the rest, 0 when there is none
}

// bookSources lists the address books the search may look in: the account's, those shared with
// it, the directory. Not the trash.
func (s *Server) bookSources(w http.ResponseWriter, r *http.Request) {
	books, err := s.store.AddressBooks(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	var out []mail.Folder
	for _, b := range books {
		if b.ID != mail.AddressBookTrash {
			out = append(out, b)
		}
	}
	s.render(w, r, "carnet-sources", out)
}

// bookSearch answers a search in an address book: Contacts when none is named.
func (s *Server) bookSearch(w http.ResponseWriter, r *http.Request) {
	v := BookView{Book: cmp.Or(r.URL.Query().Get("carnet"), mail.AddressBookContacts),
		Query: strings.TrimSpace(r.URL.Query().Get("q"))}
	if s.queryTooLong(w, r, v.Query) {
		return
	}
	start := max(0, wholeOf(r.URL.Query().Get("debut")))
	if v.Book == mail.AddressBookTrash {
		s.failure(w, r, mail.ErrNotFound)
		return
	}
	contacts, err := s.store.ListContacts(r.Context(), v.Book, v.Query, start, bookStep+1)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if len(contacts) > bookStep {
		contacts, v.Next = contacts[:bookStep], start+bookStep
	}
	for _, c := range contacts {
		if c.Group {
			continue
		}
		for _, e := range c.Emails {
			if e = strings.TrimSpace(e); e == "" {
				continue
			}
			name := c.Label()
			if name == e || name == mail.NoNameLabel {
				name = ""
			}
			v.Rows = append(v.Rows, mail.Address{Name: name, Email: e})
		}
	}
	s.render(w, r, "carnet-resultats", v)
}
