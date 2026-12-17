// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The menu of an address, as Classic's on a participant: write to it, find its mails, add it to the
// contacts or open its record. It is a mode of the palette, opened from a name in the reading pane.

// addressSafe is what an address may be to end up in a search and a link: no space, no quote.
var addressSafe = regexp.MustCompile(`^[^\s@"<>()\\,;]+@[^\s@"<>()\\,;]+$`)

// addressOfPalette reads « email|name », as the reading pane writes it.
func addressOfPalette(v string) (email, name string, ok bool) {
	email, name, _ = strings.Cut(v, "|")
	email, name = strings.TrimSpace(email), strings.TrimSpace(name)
	return email, name, addressSafe.MatchString(email)
}

// findContact finds the record that bears an address, in the account's own address books.
func (s *Server) findContact(ctx context.Context, email string) *mail.Contact {
	for _, book := range []string{mail.AddressBookContacts, mail.AddressBookEmailed} {
		found, err := s.store.ListContacts(ctx, book, email, 0, 10)
		if err != nil {
			continue
		}
		for _, c := range found {
			if slices.ContainsFunc(c.Emails, func(e string) bool { return strings.EqualFold(e, email) }) {
				if c.AddressBookID == "" {
					c.AddressBookID = book
				}
				return &c
			}
		}
	}
	return nil
}

// paletteAddress offers the actions on an address.
func (s *Server) paletteAddress(w http.ResponseWriter, r *http.Request, q string) {
	l := lang(r)
	v := PaletteView{Query: q, TitleSection: l.T("Address")}
	email, name, ok := addressOfPalette(r.URL.Query().Get("adresse"))
	if !ok {
		s.render(w, r, "palette", v)
		return
	}
	label := name
	if label == "" {
		label = email
	}
	v.TitleSection = label
	if name != "" {
		v.TitleSection += " · " + email
	}
	actions := []Result{
		{Title: []Segment{{Text: l.Tf("Write to %s", label)}}, Icon: "pen", Panel: true,
			Link: s.prefix + "/nouveau?a=" + url.QueryEscape(email+"|"+name)},
		{Title: []Segment{{Text: l.Tf("Mails from %s", label)}}, Icon: "search", Link: s.prefix + "/recherche?q=" + url.QueryEscape("de:"+email)},
		{Title: []Segment{{Text: l.Tf("Mails sent to %s", label)}}, Icon: "search", Link: s.prefix + "/recherche?q=" + url.QueryEscape("à:"+email)},
		{Title: []Segment{{Text: l.Tf("Mails exchanged with %s", label)}}, Icon: "search", Link: s.prefix + "/recherche?q=" + url.QueryEscape("tofrom:"+email)},
		{Title: []Segment{{Text: l.T("Copy the address")}}, Detail: email, Icon: "copier", Action: "copier", Copy: email},
		{Title: []Segment{{Text: l.Tf("Create a filter for the mails from %s", label)}}, Icon: "entonnoir",
			Link: s.prefix + "/reglages/regles/modifier?" + url.Values{"de": {email}, "nomde": {name}}.Encode()},
	}
	if c := s.findContact(r.Context(), email); c != nil {
		actions = append(actions, Result{Title: []Segment{{Text: l.Tf("See the card of %s", label)}}, Icon: "user",
			Link: s.prefix + "/contacts/c/" + url.PathEscape(c.AddressBookID) + "/f/" + url.PathEscape(c.ID)})
	} else {
		vals, _ := json.Marshal(map[string]string{"adresse": email, "nom": name})
		actions = append(actions, Result{Title: []Segment{{Text: l.Tf("Add %s to the contacts", label)}}, Icon: "user",
			Post: s.prefix + "/contacts/rapide", Vals: string(vals), WithoutTarget: true, Announcement: l.Tf("Card of %s created in the contacts.", label)})
	}
	for _, a := range actions {
		if q == "" || strings.Contains(mail.Fold(a.Title[0].Text), mail.Fold(q)) {
			a.Title = highlight(a.Title[0].Text, q)
			v.Choice = append(v.Choice, a)
		}
	}
	s.render(w, r, "palette", v)
}

// quickContact adds an address to the account's contacts, with its name, from the menu of an
// address. An address already there is not added twice.
func (s *Server) quickContact(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	email, name, ok := addressOfPalette(r.PostFormValue("adresse") + "|" + r.PostFormValue("nom"))
	if !ok {
		s.refuse(w, r, lang(r).T("Unreadable address."))
		return
	}
	if s.findContact(r.Context(), email) != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	c := mail.Contact{AddressBookID: mail.AddressBookContacts, Emails: []string{email}}
	// A name of two words or more splits like Classic's: first name, then family name.
	if first, family, two := strings.Cut(name, " "); two {
		c.FirstName, c.NameFamily = first, strings.TrimSpace(family)
	} else {
		c.FirstName = name
	}
	if _, err := s.store.CreateContact(r.Context(), c); err != nil {
		s.failure(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
