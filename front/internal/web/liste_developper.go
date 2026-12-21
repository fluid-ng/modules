// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// maxExpanded is how many members a list can bring among the recipients; a longer list stays a
// list.
const maxExpanded = 100

// expandList gives the members of a distribution list among the recipients, for the composer to put
// them in its place, as Classic's expanded bubble (GetDistributionListMembers): their addresses, as
// JSON. A list hidden in the directory gives its members to its owners only, as its record does
// (loadLists). To anyone else, such a list, or one the server refuses, answers exactly as an
// address that is no list: its existence is not told either.
// Refused, it says why by the code of what is wrong with the GET itself (RFC 9110): 400 for an address that is not one (15.5.1),
// 404 for what is no list, or hidden (15.5.5), 409 for a list the page cannot expand as it is, empty or too long (15.5.10).
func (s *Server) expandList(w http.ResponseWriter, r *http.Request) {
	address := strings.TrimSpace(r.URL.Query().Get("adresse"))
	if !validAddress(address) {
		s.badRequest(w, r, lang(r).T("Unreadable address."))
		return
	}
	ctx := r.Context()
	notList := func() { s.refuseWith(w, r, http.StatusNotFound, lang(r).Tf("%s is not a distribution list.", address)) }
	l, err := s.store.DistributionList(ctx, address)
	switch {
	case errors.Is(err, mail.ErrNotFound), errors.Is(err, mail.ErrUnknown), errors.Is(err, mail.ErrRefused), err == nil && l.HiddenInGal && !l.Owner:
		notList()
		return
	case err != nil:
		s.failure(w, r, err)
		return
	}
	members, more, err := s.store.ListMembers(ctx, address, 0, maxExpanded)
	switch {
	case errors.Is(err, mail.ErrNotFound), errors.Is(err, mail.ErrUnknown), errors.Is(err, mail.ErrRefused):
		notList()
		return
	case err != nil:
		s.failure(w, r, err)
		return
	case more:
		s.refuseWith(w, r, http.StatusConflict, lang(r).Tf("This list has more than %d members: it stays as it is.", maxExpanded))
		return
	case len(members) == 0:
		s.refuseWith(w, r, http.StatusConflict, lang(r).T("This list has no member: it stays as it is."))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(members)
}
