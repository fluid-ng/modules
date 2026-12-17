// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// paletteRecordMails offers the mails of a record, as Classic's « Rechercher mails… » on a contact
// (ZmSearchController.fromSearch, toSearch): received from any of its addresses, sent to any of
// them (To or Cc), or both.
func (s *Server) paletteRecordMails(w http.ResponseWriter, r *http.Request, q string) {
	address := r.URL.Query().Get("adresse")
	if !strings.HasPrefix(address, s.prefix) || !recordsAddress.MatchString(address[len(s.prefix):]) {
		http.Error(w, lang(r).T("Missing record."), http.StatusBadRequest)
		return
	}
	parts := strings.Split(address[len(s.prefix+"/contacts/c/"):], "/f/")
	book, errBook := url.PathUnescape(parts[0])
	id, errID := url.PathUnescape(parts[1])
	if errBook != nil || errID != nil || strings.Contains(id, ",") { // one record
		http.Error(w, lang(r).T("Unreadable record."), http.StatusBadRequest)
		return
	}
	c, err := s.store.Contact(r.Context(), book, id)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if c.Group || len(c.Emails) == 0 {
		http.Error(w, lang(r).T("Record without an address."), http.StatusBadRequest)
		return
	}
	either := func(op string) string { // each address as a single term, as the search filters write it
		terms := make([]string, len(c.Emails))
		for i, e := range c.Emails {
			terms[i] = op + quoteTerm(e)
		}
		return strings.Join(terms, " OR ")
	}
	l := lang(r)
	label := c.LabelIn(l)
	v := PaletteView{Query: q, TitleSection: l.T("Search the mails")}
	for _, x := range []struct{ title, query string }{
		{l.Tf("Mails from %s", label), either("from:")},
		{l.Tf("Mails sent to %s", label), either("tocc:")},
		{l.Tf("Mails exchanged with %s", label), either("tofrom:")},
	} {
		if q == "" || strings.Contains(mail.Fold(x.title), mail.Fold(q)) {
			v.Choice = append(v.Choice, Result{Title: highlight(x.title, q), Icon: "search", Link: s.prefix + "/recherche?q=" + url.QueryEscape(x.query)})
		}
	}
	s.render(w, r, "palette", v)
}
