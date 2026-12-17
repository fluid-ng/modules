// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"cmp"
	"context"
	"encoding/csv"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func contactsDemo() []mail.Contact {
	return []mail.Contact{
		{ID: "c1", AddressBookID: "7", FirstName: "Claire", NameFamily: "Martin", Company: "Service de remplacement", Position: "Coordinatrice", Emails: []string{"claire.martin@exemple.fr"}, Photo: "1",
			Phones:    []mail.Phone{{Kind: "mobilePhone", Number: "06 12 34 56 78"}, {Kind: "workPhone", Number: "01 23 45 67 89"}},
			Addresses: []mail.PostalAddress{{Kind: "work", Street: "12 rue des Lilas", PostalCode: "75011", City: "Paris", Country: "France"}}},
		{ID: "c2", AddressBookID: "7", FirstName: "Julien", NameFamily: "Roux", Company: "Service de remplacement", Position: "Responsable formation", Emails: []string{"julien.roux@exemple.fr", "j.roux@perso.exemple.fr"},
			Phones: []mail.Phone{{Kind: "mobilePhone", Number: "06 98 76 54 32"}}, Dates: []mail.ContactDate{{Kind: "birthday", Date: "1984-03-12"}}},
		{ID: "c3", AddressBookID: "7", FirstName: "Marc", NameFamily: "Lefèvre", Company: "Lefèvre Conseil", Position: "Juriste", Emails: []string{"marc.lefevre@exemple.fr"}, Sites: []mail.Site{{Kind: "workURL", URL: "https://lefevre.exemple.fr"}}, Notes: "Suit le contrat de prestation.\nDisponible le jeudi."},
		{ID: "c4", AddressBookID: "7", FirstName: "Nadia", NameFamily: "Ferreira", Emails: []string{"nadia.ferreira@exemple.fr"}, Phones: []mail.Phone{{Kind: "homePhone", Number: "01 98 76 54 32"}}},
		{ID: "c5", AddressBookID: "7", FirstName: "Sarah", NameFamily: "Benali", Company: "Service de remplacement", Service: "Ressources humaines", Emails: []string{"sarah.benali@exemple.fr"},
			Tags: []mail.Tag{{Name: "RH", Color: "vert"}}},
		{ID: "c6", AddressBookID: "7", Company: "Comptabilité", Emails: []string{"compta@exemple.fr"}},
		{ID: "g1", AddressBookID: "7", Group: true, NameFull: "Équipe planning", Members: []mail.Member{
			{Name: "Claire Martin", Email: "claire.martin@exemple.fr"}, {Name: "Julien Roux", Email: "julien.roux@exemple.fr"}, {Email: "externe@exemple.fr"}}},
		{ID: "e1", AddressBookID: "13", NameFull: "Fédération régionale", Emails: []string{"lettre@exemple.fr"}},
	}
}

var directoryDemo = []mail.Contact{
	{ID: "direction@exemple.fr", AddressBookID: mail.AddressBookDirectory, NameFull: "Direction", Emails: []string{"direction@exemple.fr"}, Company: "Service de remplacement"},
	{ID: "accueil@exemple.fr", AddressBookID: mail.AddressBookDirectory, NameFull: "Accueil", Emails: []string{"accueil@exemple.fr"}, Phones: []mail.Phone{{Kind: "workPhone", Number: "01 00 00 00 00"}},
		Photo: mail.PhotoDirectory},
	{ID: "rh@exemple.fr", AddressBookID: mail.AddressBookDirectory, NameFull: "Ressources humaines", Emails: []string{"rh@exemple.fr"}},
}

// AddressBooks lists the address books.
func (s *Store) AddressBooks(context.Context) ([]mail.Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []mail.Folder{{ID: mail.AddressBookContacts, Name: "Contacts", Icon: "user", View: "contact"}, {ID: mail.AddressBookEmailed, Name: "Contacts émis", Icon: "sent", View: "contact"}}
	s.colorRoots(out)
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
	// The form carries neither the labels nor the photo: they stay, as ModifyContact leaves them.
	c.Tags, c.Photo = s.contacts[i].Tags, s.contacts[i].Photo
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
		case mail.ContactTag:
			if !slices.ContainsFunc(s.contacts[i].Tags, func(t mail.Tag) bool { return strings.EqualFold(t.Name, target) }) {
				s.contacts[i].Tags = append(slices.Clone(s.contacts[i].Tags), s.tagOf(target))
			}
		case mail.ContactUntag:
			s.contacts[i].Tags = slices.DeleteFunc(slices.Clone(s.contacts[i].Tags), func(t mail.Tag) bool { return t.Name == target })
		default:
			return mail.ErrNotFound
		}
	}
	return nil
}

// ExportAddressBook writes a minimal vCard per record.
func (s *Store) ExportAddressBook(ctx context.Context, addressBook string) (*mail.AttachmentBlob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b strings.Builder
	for _, c := range s.contacts {
		if c.AddressBookID != addressBook || c.Group {
			continue
		}
		b.WriteString("BEGIN:VCARD\r\nVERSION:3.0\r\nN:" + c.NameFamily + ";" + c.FirstName + ";;;\r\nFN:" + c.LabelIn(i18n.From(ctx)) + "\r\n")
		for _, e := range c.Emails {
			b.WriteString("EMAIL:" + e + "\r\n")
		}
		if c.Company != "" {
			b.WriteString("ORG:" + c.Company + "\r\n")
		}
		for _, p := range c.Phones {
			b.WriteString("TEL:" + p.Number + "\r\n")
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
			c.Phones = append(c.Phones, mail.Phone{Kind: "workPhone", Number: m[2]})
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c.ID = s.newID()
	s.contacts = append(s.contacts, c)
	return nil
}

// FormatsCSV are those of a Zimbra 10 server, which gives them in no particular order.
func (s *Store) FormatsCSV(context.Context) ([]string, error) {
	return []string{"outlook-2000-csv", "outlook-2003-csv", "outlook-unknown-csv", "thunderbird-csv", "yahoo-csv", "windows-live-mail-csv", mail.CSVZimbra}, nil
}

// columnsCSV are the demo's columns, Zimbra's names for a record's fields, whatever the format.
var columnsCSV = []struct {
	name string
	get  func(*mail.Contact) string
	set  func(*mail.Contact, string)
}{
	{"firstName", func(c *mail.Contact) string { return c.FirstName }, func(c *mail.Contact, v string) { c.FirstName = v }},
	{"lastName", func(c *mail.Contact) string { return c.NameFamily }, func(c *mail.Contact, v string) { c.NameFamily = v }},
	{"fullName", func(c *mail.Contact) string { return c.NameFull }, func(c *mail.Contact, v string) { c.NameFull = v }},
	{"company", func(c *mail.Contact) string { return c.Company }, func(c *mail.Contact, v string) { c.Company = v }},
	{"jobTitle", func(c *mail.Contact) string { return c.Position }, func(c *mail.Contact, v string) { c.Position = v }},
	{"mobilePhone", func(c *mail.Contact) string { return c.Phone("mobilePhone") }, func(c *mail.Contact, v string) { c.SetPhone("mobilePhone", v) }},
	{"workPhone", func(c *mail.Contact) string { return c.Phone("workPhone") }, func(c *mail.Contact, v string) { c.SetPhone("workPhone", v) }},
	{"homePhone", func(c *mail.Contact) string { return c.Phone("homePhone") }, func(c *mail.Contact, v string) { c.SetPhone("homePhone", v) }},
	{"notes", func(c *mail.Contact) string { return c.Notes }, func(c *mail.Contact, v string) { c.Notes = v }},
}

// ExportAddressBookCSV writes the address book's records with Zimbra's column names.
func (s *Store) ExportAddressBookCSV(_ context.Context, addressBook, _ string) (*mail.AttachmentBlob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b strings.Builder
	w := csv.NewWriter(&b)
	head := []string{"email"}
	for _, c := range columnsCSV {
		head = append(head, c.name)
	}
	_ = w.Write(head)
	for _, c := range s.contacts {
		if c.AddressBookID != addressBook || c.Group {
			continue
		}
		row := []string{c.Email()}
		for _, col := range columnsCSV {
			row = append(row, col.get(&c))
		}
		_ = w.Write(row)
	}
	w.Flush()
	return &mail.AttachmentBlob{Name: "contacts.csv", Type: "text/csv", Body: io.NopCloser(strings.NewReader(b.String()))}, nil
}

// headsCSV are the column names the demo reads: Zimbra's, and those of Outlook and Thunderbird
// for the same fields.
var headsCSV = map[string]string{"e-mail address": "email", "primary email": "email", "e-mail": "email", "first name": "firstName",
	"last name": "lastName", "display name": "fullName", "name": "fullName", "mobile phone": "mobilePhone", "business phone": "workPhone",
	"work phone": "workPhone", "home phone": "homePhone"}

// ImportCSV reads what the demo knows of each line; a line with nothing it knows is left aside,
// as the server leaves blank ones. What the server refuses, the demo refuses.
func (s *Store) ImportCSV(_ context.Context, addressBook, text string) (int, error) {
	r := csv.NewReader(strings.NewReader(text))
	r.FieldsPerRecord, r.LazyQuotes = -1, true
	rows, err := r.ReadAll() // blank lines skipped, as the server skips them
	// As the server (ContactCSV.initFields): no first line, or a column without a name.
	if err != nil || len(rows) == 0 || slices.ContainsFunc(rows[0], func(h string) bool { return strings.TrimSpace(h) == "" }) {
		return 0, mail.ErrUnreadable
	}
	head := make([]string, len(rows[0]))
	for i, h := range rows[0] {
		h = strings.TrimSpace(h)
		head[i] = cmp.Or(headsCSV[strings.ToLower(h)], h)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, row := range rows[1:] {
		c := mail.Contact{AddressBookID: addressBook}
		known := false
		for i, v := range row {
			if v = strings.TrimSpace(v); v == "" || i >= len(head) {
				continue
			}
			if strings.EqualFold(head[i], "email") {
				c.Emails, known = append(c.Emails, v), true
				continue
			}
			for _, col := range columnsCSV {
				if strings.EqualFold(head[i], col.name) {
					col.set(&c, v)
					known = true
				}
			}
		}
		if known {
			c.ID = s.newID()
			s.contacts = append(s.contacts, c)
			n++
		}
	}
	return n, nil
}

// ContactByAddress finds whose an address is: a record of the account's, else the directory's.
func (s *Store) ContactByAddress(_ context.Context, address string) (*mail.Contact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	same := func(e string) bool { return strings.EqualFold(e, address) }
	for _, source := range [][]mail.Contact{s.contacts, directoryDemo} {
		for _, c := range source {
			if !c.Group && c.AddressBookID != mail.AddressBookTrash && slices.ContainsFunc(c.Emails, same) {
				return &c, nil
			}
		}
	}
	return nil, mail.ErrNotFound
}
