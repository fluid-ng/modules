package demo

import (
	"context"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func contactsDemo() []mail.Contact {
	return []mail.Contact{
		{ID: "c1", AddressBookID: "7", FirstName: "Claire", NameFamily: "Martin", Company: "Service de remplacement", Position: "Coordinatrice", Emails: []string{"claire.martin@exemple.fr"},
			Mobile: "06 12 34 56 78", PhoneWork: "01 23 45 67 89", Street: "12 rue des Lilas", CodePostal: "75011", City: "Paris", Country: "France"},
		{ID: "c2", AddressBookID: "7", FirstName: "Julien", NameFamily: "Roux", Company: "Service de remplacement", Position: "Responsable formation", Emails: []string{"julien.roux@exemple.fr", "j.roux@perso.exemple.fr"}, Mobile: "06 98 76 54 32", Birthday: "1984-03-12"},
		{ID: "c3", AddressBookID: "7", FirstName: "Marc", NameFamily: "Lefèvre", Company: "Lefèvre Conseil", Position: "Juriste", Emails: []string{"marc.lefevre@exemple.fr"}, Site: "https://lefevre.exemple.fr", Notes: "Suit le contrat de prestation.\nDisponible le jeudi."},
		{ID: "c4", AddressBookID: "7", FirstName: "Nadia", NameFamily: "Ferreira", Emails: []string{"nadia.ferreira@exemple.fr"}, PhoneHome: "01 98 76 54 32"},
		{ID: "c5", AddressBookID: "7", FirstName: "Sarah", NameFamily: "Benali", Company: "Service de remplacement", Service: "Ressources humaines", Emails: []string{"sarah.benali@exemple.fr"}},
		{ID: "c6", AddressBookID: "7", Company: "Comptabilité", Emails: []string{"compta@exemple.fr"}},
		{ID: "g1", AddressBookID: "7", Group: true, NameFull: "Équipe planning", Members: []mail.Member{
			{Name: "Claire Martin", Email: "claire.martin@exemple.fr"}, {Name: "Julien Roux", Email: "julien.roux@exemple.fr"}, {Email: "externe@exemple.fr"}}},
		{ID: "e1", AddressBookID: "13", NameFull: "Fédération régionale", Emails: []string{"lettre@exemple.fr"}},
	}
}

var directoryDemo = []mail.Contact{
	{ID: "direction@exemple.fr", AddressBookID: mail.AddressBookDirectory, NameFull: "Direction", Emails: []string{"direction@exemple.fr"}, Company: "Service de remplacement"},
	{ID: "accueil@exemple.fr", AddressBookID: mail.AddressBookDirectory, NameFull: "Accueil", Emails: []string{"accueil@exemple.fr"}, PhoneWork: "01 00 00 00 00"},
	{ID: "rh@exemple.fr", AddressBookID: mail.AddressBookDirectory, NameFull: "Ressources humaines", Emails: []string{"rh@exemple.fr"}},
}

// AddressBooks lists the address books.
func (s *Store) AddressBooks(context.Context) ([]mail.Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []mail.Folder{{ID: mail.AddressBookContacts, Name: "Contacts", Icon: "user", View: "contact"}, {ID: mail.AddressBookEmailed, Name: "Contacts émis", Icon: "sent", View: "contact"}}
	for _, d := range s.folders {
		if d.View == "contact" && !d.Trash {
			out = append(out, d)
		}
	}
	out = append(out, mail.Folder{ID: mail.AddressBookDirectory, Name: "Annuaire", Icon: "search", View: "contact"},
		mail.Folder{ID: mail.AddressBookTrash, Name: "Corbeille", Icon: "trash", View: "contact"})
	for _, d := range s.folders {
		if d.View == "contact" && d.Trash {
			d.Depth = 1
			out = append(out, d)
		}
	}
	return out, nil
}

func correspondContact(c mail.Contact, folded string) bool {
	if folded == "" {
		return true
	}
	return strings.Contains(mail.Fold(c.Label()+" "+c.Company+" "+strings.Join(c.Emails, " ")), folded)
}

// ListContacts reads an address book, in name order.
func (s *Store) ListContacts(_ context.Context, addressBook, q string, offset, limit int) ([]mail.Contact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	source := s.contacts
	if addressBook == mail.AddressBookDirectory {
		source = directoryDemo
	}
	folded := mail.Fold(strings.TrimSpace(q))
	var out []mail.Contact
	for _, c := range source {
		if c.AddressBookID == addressBook && correspondContact(c, folded) {
			out = append(out, c)
		}
	}
	slices.SortStableFunc(out, func(a, b mail.Contact) int { return strings.Compare(mail.Fold(a.Label()), mail.Fold(b.Label())) })
	if offset >= len(out) {
		return nil, nil
	}
	return out[offset:min(len(out), offset+limit)], nil
}

// Contact reads a record.
func (s *Store) Contact(_ context.Context, addressBook, id string) (*mail.Contact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	source := s.contacts
	if addressBook == mail.AddressBookDirectory {
		source = directoryDemo
	}
	for _, c := range source {
		if c.ID == id {
			return &c, nil
		}
	}
	return nil, mail.ErrNotFound
}

// CreateContact adds a record.
func (s *Store) CreateContact(_ context.Context, c mail.Contact) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rightRefused(c.AddressBookID) {
		return "", mail.ErrRefused
	}
	c.ID = s.newID()
	s.contacts = append(s.contacts, c)
	return c.ID, nil
}

// EditContact replaces a record.
func (s *Store) EditContact(_ context.Context, c mail.Contact) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rightRefused(c.AddressBookID) {
		return mail.ErrRefused
	}
	i := slices.IndexFunc(s.contacts, func(x mail.Contact) bool { return x.ID == c.ID })
	if i < 0 {
		return mail.ErrNotFound
	}
	s.contacts[i] = c
	return nil
}

// ActContact acts on contacts.
func (s *Store) ActContact(_ context.Context, ids string, op mail.OpContact, target string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range strings.Split(ids, ",") {
		i := slices.IndexFunc(s.contacts, func(x mail.Contact) bool { return x.ID == id })
		if i < 0 {
			return mail.ErrNotFound
		}
		if s.rightRefused(s.contacts[i].AddressBookID) {
			return mail.ErrRefused
		}
		switch op {
		case mail.ContactTrash:
			s.contacts[i].AddressBookID = mail.AddressBookTrash
		case mail.ContactMove:
			s.contacts[i].AddressBookID = target
		case mail.ContactDestroy:
			s.contacts = slices.Delete(s.contacts, i, i+1)
		default:
			return mail.ErrNotFound
		}
	}
	return nil
}

// ExportAddressBook writes a minimal vCard per record.
func (s *Store) ExportAddressBook(_ context.Context, addressBook string) (*mail.AttachmentBlob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b strings.Builder
	for _, c := range s.contacts {
		if c.AddressBookID != addressBook || c.Group {
			continue
		}
		b.WriteString("BEGIN:VCARD\r\nVERSION:3.0\r\nN:" + c.NameFamily + ";" + c.FirstName + ";;;\r\nFN:" + c.Label() + "\r\n")
		for _, e := range c.Emails {
			b.WriteString("EMAIL:" + e + "\r\n")
		}
		if c.Company != "" {
			b.WriteString("ORG:" + c.Company + "\r\n")
		}
		for _, t := range []string{c.Mobile, c.PhoneWork, c.PhoneHome} {
			if t != "" {
				b.WriteString("TEL:" + t + "\r\n")
			}
		}
		b.WriteString("END:VCARD\r\n")
	}
	return &mail.AttachmentBlob{Name: "contacts.vcf", Type: "text/vcard", Body: io.NopCloser(strings.NewReader(b.String()))}, nil
}

var fieldVCard = regexp.MustCompile(`(?im)^(FN|EMAIL|TEL)[^:\r\n]*:(.+?)\r?$`)

// ImportVCard reads what the demo can read of a card.
func (s *Store) ImportVCard(_ context.Context, addressBook, card string) error {
	c := mail.Contact{AddressBookID: addressBook}
	for _, m := range fieldVCard.FindAllStringSubmatch(card, -1) {
		switch strings.ToUpper(m[1]) {
		case "FN":
			c.NameFull = m[2]
		case "EMAIL":
			c.Emails = append(c.Emails, m[2])
		case "TEL":
			c.PhoneWork = m[2]
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c.ID = s.newID()
	s.contacts = append(s.contacts, c)
	return nil
}
