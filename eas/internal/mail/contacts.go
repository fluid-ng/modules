package mail

import (
	"context"
	"regexp"
	"strings"
)

// Carnets particuliers.
const (
	AddressBookContacts  = "7"  // the account's address book
	AddressBookEmailed   = "13" // addresses it has written to
	AddressBookTrash     = "3"
	AddressBookDirectory = "gal" // organization directory: can be consulted, not modified
)

// Contact is a record of the address book, or a group. The identifier of a directory record is its
// address: the directory has no identifier that can be requested again.
type Contact struct {
	ID            string
	AddressBookID string
	Group         bool

	FirstName, NameFamily, NameFull   string
	Company, Position, Service        string
	Emails                            []string
	Mobile, PhoneWork, PhoneHome      string
	Street, CodePostal, City, Country string
	Site, Birthday, Notes             string

	Members []Member // groupe seulement
}

// Member is a member of a group.
type Member struct {
	Name  string
	Email string
	// What it is on the server: I an address, C a record, G the directory, and its reference.
	Type, Value string
}

// Label is what is displayed for a contact.
func (c Contact) Label() string {
	if n := strings.TrimSpace(c.FirstName + " " + c.NameFamily); n != "" {
		return n
	}
	for _, v := range []string{c.NameFull, c.Company, c.Email()} {
		if v != "" {
			return v
		}
	}
	return "(sans nom)"
}

// Email is the contact's first address.
func (c Contact) Email() string {
	if len(c.Emails) > 0 {
		return c.Emails[0]
	}
	return ""
}

// Initials of the contact.
func (c Contact) Initials() string {
	if c.Label() == "(sans nom)" {
		return "?"
	}
	return Initials(c.Label(), c.Email())
}

// Role combines the position and the company, what is read under a name.
func (c Contact) Role() string {
	var p []string
	for _, v := range []string{c.Position, c.Service, c.Company} {
		if v != "" {
			p = append(p, v)
		}
	}
	return strings.Join(p, " · ")
}

// HasPostalAddress says whether the record carries an address.
func (c Contact) HasPostalAddress() bool { return c.Street+c.CodePostal+c.City+c.Country != "" }

// OpContact is an action on contacts.
type OpContact string

const (
	ContactTrash   OpContact = "trash"
	ContactDestroy OpContact = "delete"
	ContactMove    OpContact = "move"
)

// Directory is what, in a Store, manages contacts. Address books are folders (View
// « contact »): they are renamed, deleted and shared like the others.
type Directory interface {
	// AddressBooks lists the address books: the account's, those shared with it, the directory, the
	// trash.
	AddressBooks(ctx context.Context) ([]Folder, error)
	// ListContacts reads an address book, in name order; q filters it.
	ListContacts(ctx context.Context, addressBook, q string, offset, limit int) ([]Contact, error)
	// Contact reads a full record. addressBook serves to recognize the directory.
	Contact(ctx context.Context, addressBook, id string) (*Contact, error)
	// CreateContact adds a record and returns its identifier.
	CreateContact(ctx context.Context, c Contact) (string, error)
	// EditContact replaces what the front knows of a record. The rest is not touched.
	EditContact(ctx context.Context, c Contact) error
	// ActContact acts on contacts (identifiers separated by commas).
	ActContact(ctx context.Context, ids string, op OpContact, target string) error
	// ExportAddressBook returns an address book in vCard format.
	ExportAddressBook(ctx context.Context, addressBook string) (*AttachmentBlob, error)
	// ImportVCard adds a record from its vCard card.
	ImportVCard(ctx context.Context, addressBook, card string) error
}

var cardVCard = regexp.MustCompile(`(?is)BEGIN:VCARD.*?END:VCARD`)

// SplitVCard splits the cards of a .vcf file.
func SplitVCard(text string) []string { return cardVCard.FindAllString(text, -1) }

// WriteAddress writes an address as it is read and read again: « Nom <adresse> », with
// quotes if the name requires them. Without encoding: net/mail's Address.String() would write an
// « Éric » as =?utf-8?..., which must be neither shown nor entrusted to Zimbra.
func WriteAddress(name, email string) string {
	if name == "" {
		return email
	}
	if strings.ContainsAny(name, `,;:<>()[]@\".`) {
		name = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(name) + `"`
	}
	return name + " <" + email + ">"
}
