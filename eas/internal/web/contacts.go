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

	"github.com/fluid-ng/modules/front/internal/mail"
)

// maxImport limits an imported .vcf file.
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

// Editable says whether the open address book accepts changes.
func (v ContactsView) Editable() bool {
	return v.AddressBook.ID != mail.AddressBookDirectory && v.AddressBook.ID != mail.AddressBookTrash && !v.AddressBook.Trash && (!v.AddressBook.Share || strings.Contains(v.AddressBook.Rights, "w"))
}

// Exportable says whether the address book can be downloaded: reading suffices, except for the
// directory.
func (v ContactsView) Exportable() bool {
	return v.AddressBook.ID != mail.AddressBookDirectory && v.AddressBook.ID != mail.AddressBookTrash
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
		s.render(w, "contacts", v)
	case r.Header.Get("HX-Target") == "lignes":
		s.render(w, "lignes-contacts", v)
	default:
		s.render(w, "fiche-zone", v)
	}
}

// contactsContinued adds the rest of an address book when one reaches the bottom of the column.
func (s *Server) contactsContinued(w http.ResponseWriter, r *http.Request) {
	if v, ok := s.loadContacts(w, r, r.PathValue("carnet")); ok {
		s.render(w, "lignes-contacts", v)
	}
}

func (s *Server) contactsHome(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, s.prefix+"/contacts/c/"+mail.AddressBookContacts, http.StatusSeeOther)
}

// addressBook displays an address book.
func (s *Server) addressBook(w http.ResponseWriter, r *http.Request) {
	if v, ok := s.loadContacts(w, r, r.PathValue("carnet")); ok {
		v.Done = map[string]string{"cree": "Carnet créé."}[r.URL.Query().Get("ok")]
		if n := r.URL.Query().Get("importes"); n != "" && wholeOf(n) >= 0 {
			v.Done = fmt.Sprintf("%d contact(s) importé(s).", wholeOf(n))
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
		c := mail.Contact{AddressBookID: v.AddressBook.ID, Group: r.URL.Query().Get("groupe") == "1", Emails: readAddressesFree(r.URL.Query().Get("email"))}
		if name := strings.TrimSpace(r.URL.Query().Get("nom")); name != "" {
			c.FirstName, c.NameFamily, _ = strings.Cut(name, " ")
		}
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

func readAddressesFree(v string) []string {
	if v = strings.TrimSpace(v); v != "" {
		return []string{v}
	}
	return nil
}

func textMembers(l []mail.Member) string {
	var b strings.Builder
	for _, m := range l {
		switch {
		case m.Email != "":
			b.WriteString(mail.WriteAddress(m.Name, m.Email) + "\n")
		default:
			b.WriteString(m.Name + "\n")
		}
	}
	return b.String()
}

var dateISO = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// contactOfForm reads a record and says what is wrong.
func contactOfForm(r *http.Request) (mail.Contact, string, string) {
	field := func(n string) string { return strings.TrimSpace(r.PostFormValue(n)) }
	members := r.PostFormValue("membres")
	c := mail.Contact{Group: r.PostFormValue("groupe") == "1", FirstName: field("prenom"), NameFamily: field("nom"), Company: field("societe"), Position: field("poste"), Service: field("service"),
		Mobile: field("mobile"), PhoneWork: field("teltravail"), PhoneHome: field("teldomicile"), Street: field("rue"), CodePostal: field("cp"), City: field("ville"), Country: field("pays"),
		Site: field("site"), Birthday: field("anniversaire"), Notes: field("notes")}
	if c.Group {
		c.NameFull = field("nomgroupe")
		if c.NameFull == "" {
			return c, members, "Donnez un nom au groupe."
		}
		for _, l := range strings.Split(members, "\n") {
			if l = strings.TrimSpace(l); l == "" {
				continue
			}
			a, err := netmail.ParseAddress(l)
			if err != nil {
				return c, members, "Cette ligne n’est pas une adresse : " + l
			}
			if !slices.ContainsFunc(c.Members, func(m mail.Member) bool { return strings.EqualFold(m.Email, a.Address) }) {
				c.Members = append(c.Members, mail.Member{Name: a.Name, Email: a.Address})
			}
		}
		return c, members, ""
	}
	pattern := ""
	for _, n := range []string{"email", "email2", "email3"} {
		e := field(n)
		if e == "" {
			continue
		}
		a, err := netmail.ParseAddress(e)
		if err != nil {
			if pattern == "" {
				pattern = "Cette adresse n’est pas valide : " + e
			}
			c.Emails = append(c.Emails, e) // it stays in the field, to be corrected
			continue
		}
		c.Emails = append(c.Emails, a.Address)
	}
	if pattern != "" {
		return c, members, pattern
	}
	if c.Birthday != "" {
		if _, err := time.Parse("2006-01-02", c.Birthday); err != nil || !dateISO.MatchString(c.Birthday) {
			return c, members, "Cette date n’est pas valide."
		}
	}
	if c.FirstName+c.NameFamily+c.Company+c.Email() == "" {
		return c, members, "Donnez au moins un nom, une société ou une adresse."
	}
	return c, members, ""
}

// saveContact creates or modifies a record. A refusal comes back in the form.
func (s *Server) saveContact(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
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

// actContact trashes, restores, deletes or moves a record.
func (s *Server) actContact(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	addressBook, id := r.PathValue("carnet"), r.PathValue("id")
	op, target := mail.OpContact(r.PostFormValue("op")), r.PostFormValue("cible")
	switch {
	case addressBook == mail.AddressBookDirectory:
		s.refuse(w, r, "L’annuaire ne se modifie pas d’ici.")
		return
	case op == mail.ContactMove && target == "":
		s.refuse(w, r, "Choisissez un carnet.")
		return
	case op == mail.ContactDestroy && addressBook != mail.AddressBookTrash:
		s.refuse(w, r, "Une fiche passe d’abord par la corbeille.")
		return
	case op != mail.ContactTrash && op != mail.ContactMove && op != mail.ContactDestroy:
		http.Error(w, "action inconnue", http.StatusBadRequest)
		return
	}
	if err := s.store.ActContact(r.Context(), id, op, target); err != nil {
		s.failure(w, r, err)
		return
	}
	s.goTo(w, r, s.prefix+"/contacts/c/"+url.PathEscape(addressBook))
}

// alreadyTaken: for Zimbra, address books, calendars and mail folders share the same names.
const alreadyTaken = "Un dossier, un carnet ou un agenda porte déjà ce nom."

// newAddressBook creates an address book.
func (s *Server) newAddressBook(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	name, pattern := nameFolder(r.PostFormValue("nom"))
	if pattern != "" {
		s.refuse(w, r, pattern)
		return
	}
	if err := s.store.CreateFolder(r.Context(), name, "", "contact"); err != nil {
		s.errorName(w, r, err, alreadyTaken)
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

// importAddressBook adds the records of a .vcf file.
func (s *Server) importAddressBook(w http.ResponseWriter, r *http.Request) {
	addressBook := r.PathValue("carnet")
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		s.refuse(w, r, "Choisissez un fichier .vcf.")
		return
	}
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	f, _, err := r.FormFile("fichier")
	if err != nil {
		s.refuse(w, r, "Choisissez un fichier .vcf.")
		return
	}
	defer f.Close()
	rawSource, err := io.ReadAll(io.LimitReader(f, maxImport+1))
	if err != nil || len(rawSource) > maxImport {
		s.refuse(w, r, "Ce fichier est trop volumineux.")
		return
	}
	cards := mail.SplitVCard(string(rawSource))
	if len(cards) == 0 {
		s.refuse(w, r, "Ce fichier ne contient aucune carte vCard.")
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
