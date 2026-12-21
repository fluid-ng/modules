// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	netmail "net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// maxImport limits an imported .vcf or .csv file.
const maxImport = 8 << 20

// ContactsView is the Contacts module.
type ContactsView struct {
	View
	AddressBooks []mail.Folder
	AddressBook  mail.Folder
	Contacts     []mail.Contact
	Filter       string
	Card         *mail.Contact
	Form         *ContactFormView
	Done         string
}

// ContactFormView is the form of a record or a group.
type ContactFormView struct {
	Contact mail.Contact
	New     bool
	Action  string
	Back    string
	Members string // group: one address per line
	Error   string
}

// cardLabels name the kinds of a record's lists, in Classic's words (ZmMsg_fr: phoneLabel*, home,
// work, other, AB_FIELD_*URL, AB_FIELD_birthday, AB_FIELD_anniversary).
var cardLabels = map[string]string{
	"mobilePhone": i18n.Mark("Mobile"), "workPhone": i18n.Mark("Office"), "workFax": i18n.Mark("Work fax"), "companyPhone": i18n.Mark("Company"),
	"homePhone": i18n.Mark("Home|contact"), "homeFax": i18n.Mark("Home fax"), "pager": i18n.Mark("Pager"), "callbackPhone": i18n.Mark("Callback"),
	"assistantPhone": i18n.Mark("Assistant"), "carPhone": i18n.Mark("Car"), "otherPhone": i18n.Mark("Other"), "otherFax": i18n.Mark("Other fax"),
	"home": i18n.Mark("Home|contact"), "work": i18n.Mark("Work"), "other": i18n.Mark("Other"),
	"homeURL": i18n.Mark("Home page"), "workURL": i18n.Mark("Work site"), "otherURL": i18n.Mark("Other site"),
	"birthday": i18n.Mark("Birthday"), "anniversary": i18n.Mark("Anniversary/Name day"),
}

// addressLabels title an address on the record (AB_ADDR_HOME, AB_ADDR_WORK, AB_ADDR_OTHER).
var addressLabels = map[string]string{"home": i18n.Mark("Home address"), "work": i18n.Mark("Work address"), "other": i18n.Mark("Other address")}

// choicesOf offers kinds in a select, the row's own selected.
func choicesOf(l *i18n.Lang, kinds []string, selected string) []Choice {
	out := make([]Choice, len(kinds))
	for i, k := range kinds {
		out[i] = Choice{Value: k, Label: l.T(cardLabels[k]), Selected: k == selected}
	}
	return out
}

// DateRow is a date of the form. A date without its year (--MM-DD) has no calendar field: it stays
// text, as written.
type DateRow struct {
	Kind, Date string
	Text       bool
}

// The form's lists: what the record has, then an empty row to add one, of the kind most likely
// missing. The browser adds more rows; without it, one more at each saving.
func (f ContactFormView) EmailRows() []string { return append(slices.Clone(f.Contact.Emails), "") }

func (f ContactFormView) PhoneRows() []mail.Phone {
	kind := "mobilePhone"
	if f.Contact.Phone(kind) != "" {
		kind = "workPhone"
	}
	return append(slices.Clone(f.Contact.Phones), mail.Phone{Kind: kind})
}

func (f ContactFormView) AddressRows() []mail.PostalAddress {
	return append(slices.Clone(f.Contact.Addresses), mail.PostalAddress{Kind: "work"})
}

func (f ContactFormView) SiteRows() []mail.Site {
	return append(slices.Clone(f.Contact.Sites), mail.Site{Kind: "workURL"})
}

func (f ContactFormView) DateRows() []DateRow {
	var out []DateRow
	kind := "birthday"
	for _, d := range f.Contact.Dates {
		out = append(out, DateRow{Kind: d.Kind, Date: d.Date, Text: !dateISO.MatchString(d.Date)})
		if d.Kind == "birthday" {
			kind = "anniversary"
		}
	}
	return append(out, DateRow{Kind: kind})
}

func (f ContactFormView) OtherRows() []string { return append(slices.Clone(f.Contact.Others), "") }

// More says whether « Plus de champs » opens: the record has something there.
func (f ContactFormView) More() bool {
	c := f.Contact
	return c.Prefix+c.Middle+c.Suffix+c.Maiden+c.Nickname+c.Service+c.Notes != "" || len(c.Addresses)+len(c.Sites)+len(c.Dates)+len(c.Others) > 0
}

// Editable says whether the open address book accepts changes.
func (v ContactsView) Editable() bool {
	return v.AddressBook.ID != mail.AddressBookDirectory && v.AddressBook.ID != mail.AddressBookTrash && !v.AddressBook.Trash && (!v.AddressBook.Share || strings.Contains(v.AddressBook.Rights, "w"))
}

// Exportable says whether the address book can be downloaded: reading suffices, except for the
// directory.
func (v ContactsView) Exportable() bool { return exportable(v.AddressBook.ID) }

// InLists says whether the module shows the distribution lists (listes.go).
func (ContactsView) InLists() bool { return false }

// Selectable says whether the list offers its selection (ticks, ⌘-click, Maj-click): everywhere but
// the directory and the trash. Writing and printing need only reading; the bar offers the rest
// where the book is Editable.
func (v ContactsView) Selectable() bool {
	return v.AddressBook.ID != mail.AddressBookDirectory && !v.InTrash() && !v.AddressBook.Trash
}

// Trashless says whether the source has no trash of contacts: a record is destroyed there, after a question, and not moved to it.
func (v ContactsView) Trashless() bool { return !hasContactTrash(v.AddressBooks) }

// hasContactTrash says whether the address books are those of a source that has a trash of contacts.
func hasContactTrash(books []mail.Folder) bool {
	return slices.ContainsFunc(books, func(b mail.Folder) bool { return b.ID == mail.AddressBookTrash })
}

// InTrash says whether the open address book is the trash.
func (v ContactsView) InTrash() bool { return v.AddressBook.ID == mail.AddressBookTrash }

// Link leads to a record of the open address book.
func (v ContactsView) Link(id string) string {
	return "/contacts/c/" + url.PathEscape(v.AddressBook.ID) + "/f/" + url.PathEscape(id)
}

// AddressBookNavView is a line of the address books column.
type AddressBookNavView struct {
	mail.Folder
	Current  bool
	AActions bool
}

func viewNavAddressBook(f mail.Folder, current string) AddressBookNavView {
	return AddressBookNavView{Folder: f, Current: f.ID == current, AActions: f.ID != mail.AddressBookDirectory && f.ID != mail.AddressBookTrash && len(actionsFolder(f)) > 0}
}

// loadContacts prepares the module for an address book.
func (s *Server) loadContacts(w http.ResponseWriter, r *http.Request, id string) (*ContactsView, bool) {
	v := &ContactsView{View: s.view(w, r), Filter: strings.TrimSpace(r.URL.Query().Get("q"))}
	if s.queryTooLong(w, r, v.Filter) {
		return nil, false
	}
	v.Module, v.Folder = "contacts", mail.Folder{ID: "contacts", Name: "Contacts"}
	var err error
	if v.AddressBooks, err = s.store.AddressBooks(r.Context()); err != nil {
		s.failure(w, r, err)
		return nil, false
	}
	for _, c := range v.AddressBooks {
		if c.ID == id {
			v.AddressBook = c
		}
	}
	if v.AddressBook.ID == "" {
		s.failure(w, r, mail.ErrNotFound)
		return nil, false
	}
	v.Folder.Name = v.AddressBook.Name
	v.Start = max(0, wholeOf(r.URL.Query().Get("debut")))
	if v.Contacts, err = s.store.ListContacts(r.Context(), id, v.Filter, v.Start, s.step+1); err != nil {
		s.failure(w, r, err)
		return nil, false
	}
	if len(v.Contacts) > s.step {
		v.Contacts, v.Plus = v.Contacts[:s.step], v.Start+s.step
	}
	return v, true
}

// renderContacts renders the page, or only the record for an htmx request.
func (s *Server) renderContacts(w http.ResponseWriter, r *http.Request, v *ContactsView) {
	switch {
	case r.Header.Get("HX-Request") != "true":
		s.render(w, r, "contacts", v)
	case r.Header.Get("HX-Target") == "lignes":
		s.render(w, r, "lignes-contacts", v)
	default:
		s.render(w, r, "fiche-zone", v)
	}
}

// contactsContinued adds the rest of an address book when one reaches the bottom of the column.
func (s *Server) contactsContinued(w http.ResponseWriter, r *http.Request) {
	if v, ok := s.loadContacts(w, r, r.PathValue("carnet")); ok {
		s.render(w, r, "lignes-contacts", v)
	}
}

func (s *Server) contactsHome(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, s.prefix+"/contacts/c/"+mail.AddressBookContacts, http.StatusSeeOther)
}

// addressBook displays an address book.
func (s *Server) addressBook(w http.ResponseWriter, r *http.Request) {
	if v, ok := s.loadContacts(w, r, r.PathValue("carnet")); ok {
		if r.URL.Query().Get("ok") == "cree" {
			v.Done = lang(r).T("Address book created.")
		}
		q := r.URL.Query()
		n, there, refused, old, untried := wholeOf(q.Get("importes")), wholeOf(q.Get("existants")), wholeOf(q.Get("refuses")), wholeOf(q.Get("version")), wholeOf(q.Get("sans-essai"))
		l := lang(r)
		var done []string
		switch {
		case n > 0:
			done = append(done, l.Nf(n, "%d contact imported.", "%d contacts imported."))
		case q.Get("importes") == "0" && there+refused+old+untried == 0:
			done = append(done, l.T("This file holds no contact."))
		}
		if there > 0 {
			done = append(done, l.Nf(there, "%d card is already in the account.", "%d cards are already in the account."))
		}
		if refused > 0 {
			done = append(done, l.Nf(refused, "%d card could not be imported.", "%d cards could not be imported."))
		}
		if old > 0 {
			done = append(done, l.Nf(old, "%d card in a vCard version that is not read: export the file in 3.0 or 4.0.", "%d cards in a vCard version that is not read: export the file in 3.0 or 4.0."))
		}
		if untried > 0 {
			done = append(done, l.Nf(untried, "%d card was not tried: too many were refused one by one.", "%d cards were not tried: too many were refused one by one."))
		}
		if ig := wholeOf(q.Get("ignored")); ig > 0 {
			// The columns of a CSV file that were not taken, by their names as the file wrote them: text, ten at most, each bounded (a link can carry
			// any text: it is only drawn, never taken for more).
			var names []string
			for _, n := range s.asides.take(s.accountKey(mail.Token(r.Context())), q.Get("ignoredref"), s.now()) {
				if rs := []rune(n); len(names) < 10 && len(rs) > 0 && len(rs) <= 60 && !strings.ContainsAny(n, "\r\n\x00") {
					names = append(names, n)
				}
			}
			msg := l.Nf(ig, "%d column of the file is not imported.", "%d columns of the file are not imported.")
			if len(names) > 0 {
				msg += " " + strings.Join(names, ", ") + "."
			}
			done = append(done, msg)
		}
		if q.Get("interrompu") != "" {
			done = append(done, l.T("The import stopped on an error."))
		}
		if len(done) > 0 {
			v.Done = strings.Join(done, " ")
		}
		s.renderContacts(w, r, v)
	}
}

// card displays a contact.
func (s *Server) card(w http.ResponseWriter, r *http.Request) {
	v, ok := s.loadContacts(w, r, r.PathValue("carnet"))
	if !ok {
		return
	}
	c, err := s.store.Contact(r.Context(), v.AddressBook.ID, r.PathValue("id"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	v.Card = c
	s.renderContacts(w, r, v)
}

// formContact displays the form of a new record or an existing one.
func (s *Server) formContact(w http.ResponseWriter, r *http.Request) {
	v, ok := s.loadContacts(w, r, r.PathValue("carnet"))
	if !ok {
		return
	}
	if !v.Editable() {
		s.failure(w, r, mail.ErrRefused)
		return
	}
	base := s.prefix + "/contacts/c/" + url.PathEscape(v.AddressBook.ID)
	id := r.PathValue("id")
	if id == "" {
		// Nothing about a person in the address: a proxy's access log keeps it. « Ajouter aux
		// contacts » posts the name and the address (/contacts/rapide).
		c := mail.Contact{AddressBookID: v.AddressBook.ID, Group: r.URL.Query().Get("groupe") == "1"}
		v.Form = &ContactFormView{Contact: c, New: true, Action: base, Back: base}
		s.renderContacts(w, r, v)
		return
	}
	c, err := s.store.Contact(r.Context(), v.AddressBook.ID, id)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	link := base + "/f/" + url.PathEscape(id)
	v.Form = &ContactFormView{Contact: *c, Action: link, Back: link, Members: textMembers(c.Members)}
	s.renderContacts(w, r, v)
}

func textMembers(l []mail.Member) string {
	var b strings.Builder
	for _, m := range l {
		// A member with no address is not a line of this text (it would not be an address): it is not shown, and stays.
		if m.Email != "" {
			b.WriteString(mail.WriteAddress(m.Name, m.Email) + "\n")
		}
	}
	return b.String()
}

var dateISO = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// validDate accepts a date as Classic writes it: YYYY-MM-DD, or --MM-DD without the year.
func validDate(d string) bool {
	if strings.HasPrefix(d, "--") {
		_, err := time.Parse("2006-01-02", "2000"+d[1:]) // a leap year: --02-29 is a date
		return err == nil
	}
	_, err := time.Parse("2006-01-02", d)
	return err == nil && dateISO.MatchString(d)
}

// kindOr keeps a kind the form sent if it is one of the list's, else the list's « other ».
func kindOr(kinds []string, kind, other string) string {
	if slices.Contains(kinds, kind) {
		return kind
	}
	return other
}

// contactOfForm reads a record and says what is wrong.
func contactOfForm(r *http.Request) (mail.Contact, string, string) {
	lg := lang(r)
	field := func(n string) string { return strings.TrimSpace(r.PostFormValue(n)) }
	// The rows of a list come as parallel values, in the page's order.
	at := func(n string, i int) string {
		if l := r.PostForm[n]; i < len(l) {
			return strings.TrimSpace(l[i])
		}
		return ""
	}
	members := r.PostFormValue("membres")
	c := mail.Contact{Group: r.PostFormValue("groupe") == "1", FirstName: field("prenom"), NameFamily: field("nom"), Company: field("societe"), Position: field("poste"), Service: field("service"),
		Prefix: field("civilite"), Middle: field("deuxiemeprenom"), Suffix: field("suffixe"), Maiden: field("nomjeunefille"), Nickname: field("alias"), Notes: field("notes")}
	for i := range r.PostForm["tel-numero"] {
		if n := at("tel-numero", i); n != "" {
			c.Phones = append(c.Phones, mail.Phone{Kind: kindOr(mail.PhoneKinds, at("tel-type", i), "otherPhone"), Number: n})
		}
	}
	for i := range r.PostForm["adr-rue"] {
		a := mail.PostalAddress{Kind: kindOr(mail.AddressKinds, at("adr-type", i), "other"), Street: at("adr-rue", i), PostalCode: at("adr-cp", i),
			City: at("adr-ville", i), State: at("adr-region", i), Country: at("adr-pays", i)}
		if a.Street+a.PostalCode+a.City+a.State+a.Country != "" {
			c.Addresses = append(c.Addresses, a)
		}
	}
	for i := range r.PostForm["site-url"] {
		if u := at("site-url", i); u != "" {
			c.Sites = append(c.Sites, mail.Site{Kind: kindOr(mail.SiteKinds, at("site-type", i), "otherURL"), URL: u})
		}
	}
	for i := range r.PostForm["date-valeur"] {
		if d := at("date-valeur", i); d != "" {
			c.Dates = append(c.Dates, mail.ContactDate{Kind: kindOr(mail.DateKinds, at("date-type", i), "birthday"), Date: d})
		}
	}
	for i := range r.PostForm["autre"] {
		if o := at("autre", i); o != "" {
			c.Others = append(c.Others, o)
		}
	}
	if c.Group {
		c.NameFull = field("nomgroupe")
		if c.NameFull == "" {
			return c, members, lg.T("Give the group a name.")
		}
		seen := map[string]bool{} // each address once: a list of thousands stays cheap
		for _, l := range strings.Split(members, "\n") {
			if l = strings.TrimSpace(l); l == "" {
				continue
			}
			a, err := netmail.ParseAddress(l)
			if err != nil {
				return c, members, lg.Tf("This line is not an address: %s", l)
			}
			if key := strings.ToLower(a.Address); !seen[key] {
				seen[key] = true
				c.Members = append(c.Members, mail.Member{Name: a.Name, Email: a.Address})
			}
		}
		return c, members, ""
	}
	pattern := ""
	var addresses []string
	for i := range r.PostForm["email"] {
		addresses = append(addresses, at("email", i))
	}
	for _, e := range append(addresses, field("email2"), field("email3")) { // email2 and email3: forms from before
		if e == "" {
			continue
		}
		a, err := netmail.ParseAddress(e)
		if err != nil {
			if pattern == "" {
				pattern = lg.Tf("This address is not valid: %s", e)
			}
			c.Emails = append(c.Emails, e) // it stays in the field, to be corrected
			continue
		}
		c.Emails = append(c.Emails, a.Address)
	}
	if pattern != "" {
		return c, members, pattern
	}
	for _, d := range c.Dates {
		if !validDate(d.Date) {
			return c, members, lg.Tf("This date is not valid: %s", d.Date)
		}
	}
	if c.FirstName+c.NameFamily+c.Company+c.Email() == "" {
		return c, members, lg.T("Give at least a name, a company or an address.")
	}
	return c, members, ""
}

// saveContact creates or modifies a record. A refusal comes back in the form.
func (s *Server) saveContact(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	v, ok := s.loadContacts(w, r, r.PathValue("carnet"))
	if !ok {
		return
	}
	if !v.Editable() {
		s.failure(w, r, mail.ErrRefused)
		return
	}
	id := r.PathValue("id")
	c, members, pattern := contactOfForm(r)
	c.ID, c.AddressBookID = id, v.AddressBook.ID
	base := s.prefix + "/contacts/c/" + url.PathEscape(v.AddressBook.ID)
	link := base
	if id != "" {
		link = base + "/f/" + url.PathEscape(id)
	}
	if pattern != "" {
		v.Form = &ContactFormView{Contact: c, New: id == "", Action: link, Back: link, Members: members, Error: pattern}
		s.renderContacts(w, r, v)
		return
	}
	// The members of a group that have no address are not in the form's text: they stay as they are.
	if id != "" && c.Group {
		was, err := s.store.Contact(r.Context(), v.AddressBook.ID, id)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		for _, m := range was.Members {
			if m.Email == "" {
				c.Members = append(c.Members, m)
			}
		}
	}
	var err error
	if id == "" {
		id, err = s.store.CreateContact(r.Context(), c)
	} else {
		err = s.store.EditContact(r.Context(), c)
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.goTo(w, r, base+"/f/"+url.PathEscape(id))
}

// actContact trashes, restores, deletes, moves or labels a record.
func (s *Server) actContact(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	addressBook, id := r.PathValue("carnet"), r.PathValue("id")
	op, target := mail.OpContact(r.PostFormValue("op")), r.PostFormValue("cible")
	labels := op == mail.ContactTag || op == mail.ContactUntag
	ids := strings.Split(id, ",")
	switch {
	case len(ids) > maxSelectedContacts || slices.Contains(ids, ""):
		http.Error(w, lang(r).T("unreadable selection"), http.StatusBadRequest)
		return
	case addressBook == mail.AddressBookDirectory:
		s.refuse(w, r, lang(r).T("The directory cannot be edited from here."))
		return
	case op == mail.ContactMove && target == "":
		s.refuse(w, r, lang(r).T("Choose an address book."))
		return
	case op == mail.ContactDestroy && addressBook != mail.AddressBookTrash && s.contactTrash(r):
		s.refuse(w, r, lang(r).T("A record goes through the trash first."))
		return
	case op != mail.ContactTrash && op != mail.ContactMove && op != mail.ContactDestroy && !labels:
		http.Error(w, lang(r).T("Unknown action."), http.StatusBadRequest)
		return
	case labels && target == "":
		http.Error(w, lang(r).T("target missing"), http.StatusBadRequest)
		return
	}
	if op == mail.ContactTag {
		var ok bool
		if target, ok = s.tagTyped(w, r, target); !ok {
			return
		}
	}
	if err := s.store.ActContact(mail.WithBook(r.Context(), addressBook), id, op, target); err != nil {
		s.failure(w, r, err)
		return
	}
	// Several records, from the list's selection: the list comes back, with their dots.
	if labels && len(ids) == 1 {
		s.cardTagged(w, r, addressBook, id)
		return
	}
	s.goTo(w, r, s.prefix+"/contacts/c/"+url.PathEscape(addressBook))
}

// contactTrash says whether the source has a trash of contacts: where it has one a record goes through it before it is destroyed.
// If the address books cannot be read, it has one: nothing is destroyed on a doubt.
func (s *Server) contactTrash(r *http.Request) bool {
	books, err := s.store.AddressBooks(r.Context())
	return err != nil || hasContactTrash(books)
}

// maxSelectedContacts bounds the records a selection acts on at once, as Classic's list acts on
// what it holds: the identifiers come in the address.
const maxSelectedContacts = 1000

// cardTagged shows the record again once a label is set or removed, and its dots in the list.
func (s *Server) cardTagged(w http.ResponseWriter, r *http.Request, addressBook, id string) {
	v := &ContactsView{View: s.view(w, r), AddressBook: mail.Folder{ID: addressBook}}
	if r.Header.Get("HX-Request") != "true" {
		s.goTo(w, r, s.prefix+v.Link(id))
		return
	}
	ctx := r.Context()
	books, err := s.store.AddressBooks(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	i := slices.IndexFunc(books, func(c mail.Folder) bool { return c.ID == addressBook })
	if i < 0 {
		s.failure(w, r, mail.ErrNotFound)
		return
	}
	v.AddressBook = books[i]
	if v.Card, err = s.store.Contact(ctx, addressBook, id); err != nil {
		s.failure(w, r, err)
		return
	}
	s.render(w, r, "fiche-etiquetee", v)
}

// alreadyTaken: for Zimbra, address books, calendars and mail folders share the same names.
var alreadyTaken = i18n.Mark("A folder, an address book or a calendar already has this name.")

// newAddressBook creates an address book.
func (s *Server) newAddressBook(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	name, pattern := nameFolder(lang(r), r.PostFormValue("nom"))
	if pattern != "" {
		s.refuse(w, r, pattern)
		return
	}
	if err := s.store.CreateFolder(r.Context(), name, "", "contact"); err != nil {
		s.errorName(w, r, err, lang(r).T(alreadyTaken))
		return
	}
	s.goTo(w, r, s.back(r))
}

// exportAddressBook downloads an address book in vCard format.
func (s *Server) exportAddressBook(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("carnet") == mail.AddressBookDirectory {
		s.failure(w, r, mail.ErrNotFound) // the directory is not exported
		return
	}
	p, err := s.store.ExportAddressBook(r.Context(), r.PathValue("carnet"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	defer p.Body.Close()
	w.Header().Set("Content-Type", "text/vcard; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="contacts.vcf"`)
	_, _ = io.Copy(w, p.Body)
}

// importAddressBook adds the records of a .vcf file, or of a .csv one, as Classic imports them.
func (s *Server) importAddressBook(w http.ResponseWriter, r *http.Request) {
	addressBook := r.PathValue("carnet")
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		s.refuse(w, r, lang(r).T("Choose a .vcf or .csv file."))
		return
	}
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	f, head, err := r.FormFile("fichier")
	if err != nil {
		s.refuse(w, r, lang(r).T("Choose a .vcf or .csv file."))
		return
	}
	defer f.Close()
	rawSource, err := io.ReadAll(io.LimitReader(f, maxImport+1))
	if err != nil || len(rawSource) > maxImport {
		s.refuse(w, r, lang(r).T("This file is too large."))
		return
	}
	text := mail.TextOfFile(rawSource)
	cards := mail.SplitVCard(text)
	if len(cards) == 0 && isCSV(head.Filename, head.Header.Get("Content-Type")) {
		if s.csvFile != nil {
			res, err := s.csvFile.ImportCSVRecords(r.Context(), addressBook, text)
			if errors.Is(err, mail.ErrUnreadable) {
				s.log.Info("import CSV", "err", err)
				s.refuse(w, r, lang(r).T("This CSV file holds no contact in a format that is read: its first line must name the columns."))
				return
			}
			s.importDone(w, r, addressBook, res, err, "CSV")
			return
		}
		n, err := s.store.ImportCSV(r.Context(), addressBook, text)
		switch {
		case errors.Is(err, mail.ErrUnreadable):
			s.log.Info("import CSV", "err", err)
			s.refuse(w, r, lang(r).T("The server could not read any contact in this CSV file: its first line must name the columns."))
		case err != nil:
			s.failure(w, r, err)
		default:
			http.Redirect(w, r, fmt.Sprintf("%s/contacts/c/%s?importes=%d", s.prefix, url.PathEscape(addressBook), n), http.StatusSeeOther)
		}
		return
	}
	if len(cards) == 0 {
		s.refuse(w, r, lang(r).T("This file holds neither a vCard nor contacts in CSV format."))
		return
	}
	if s.vcardFile != nil {
		// A source that imports the file whole says what became of its cards: made, already there, refused. If it fails on the way, what
		// was done is said, as the import is not atomic.
		res, err := s.vcardFile.ImportVCards(r.Context(), addressBook, text)
		s.importDone(w, r, addressBook, res, err, "vCard")
		return
	}
	for _, c := range cards {
		if err := s.store.ImportVCard(r.Context(), addressBook, c); err != nil {
			if errors.Is(err, mail.ErrSession) || errors.Is(err, mail.ErrRefused) {
				s.failure(w, r, err)
				return
			}
			s.log.Warn("import vCard", "err", err) // an unreadable card does not stop the others
		}
	}
	http.Redirect(w, r, fmt.Sprintf("%s/contacts/c/%s?importes=%d", s.prefix, url.PathEscape(addressBook), len(cards)), http.StatusSeeOther)
}

// importDone says what became of a file a source imported whole: the page of the address book with the counts. If it failed on the way, what was
// done is said, as the import is not atomic.
func (s *Server) importDone(w http.ResponseWriter, r *http.Request, addressBook string, res mail.ImportResult, err error, what string) {
	to := fmt.Sprintf("%s/contacts/c/%s?importes=%d&existants=%d&refuses=%d&version=%d&sans-essai=%d", s.prefix, url.PathEscape(addressBook), res.Created, res.Existing, res.Refused, res.Version, res.Untried)
	if res.Ignored > 0 {
		to += fmt.Sprintf("&ignored=%d", res.Ignored)
		var names []string
		for _, n := range res.IgnoredNames {
			if n != "" {
				names = append(names, n)
			}
		}
		// The names are text from a file: the address carries a number and an id that reads them once, for this account (a link made by somebody else
		// would otherwise say what its author wrote).
		if id := s.asides.put(s.accountKey(mail.Token(r.Context())), names, s.now()); id != "" {
			to += "&ignoredref=" + id
		}
	}
	switch {
	case err != nil && (res.Created+res.Existing+res.Refused+res.Version+res.Untried == 0 || errors.Is(err, mail.ErrSession)):
		s.failure(w, r, err)
	case err != nil:
		s.log.Warn("import "+what, "err", err)
		http.Redirect(w, r, to+"&interrompu=1", http.StatusSeeOther)
	default:
		http.Redirect(w, r, to, http.StatusSeeOther)
	}
}
