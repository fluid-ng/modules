// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"context"
	"io"
	"regexp"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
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

	FirstName, NameFamily, NameFull string
	// The rest of the name, as Classic's record has it: civility, second first name, suffix,
	// maiden name, alias.
	Prefix, Middle, Suffix, Maiden, Nickname string
	Company, Position, Service               string
	Emails                                   []string
	Phones                                   []Phone
	Addresses                                []PostalAddress
	Sites                                    []Site
	Dates                                    []ContactDate
	Others                                   []string // Classic's « Personnalisée » fields
	Notes                                    string
	// Photo is the part of its photo (Classic's image attribute), or PhotoDirectory for a
	// directory entry's; empty without one.
	Photo string

	Members []Member // groupe seulement
	Tags    []Tag    // the account's labels set on the record
}

// Phone is a number of a record. Its kind is one of PhoneKinds, Classic's.
type Phone struct{ Kind, Number string }

// PostalAddress is an address of a record: home, work or other.
type PostalAddress struct{ Kind, Street, PostalCode, City, State, Country string }

// Site is a web address of a record: home, work or other.
type Site struct{ Kind, URL string }

// ContactDate is a date of a record, YYYY-MM-DD, or --MM-DD without the year as Classic writes it.
type ContactDate struct{ Kind, Date string }

// The kinds of a record's lists, in the order Classic offers them (ZmEditContactView). They are
// the names of Zimbra's attributes, which the server's other clients read too.
var (
	PhoneKinds = []string{"mobilePhone", "workPhone", "workFax", "companyPhone", "homePhone", "homeFax", "pager",
		"callbackPhone", "assistantPhone", "carPhone", "otherPhone", "otherFax"}
	AddressKinds = []string{"home", "work", "other"}
	SiteKinds    = []string{"homeURL", "workURL", "otherURL"}
	DateKinds    = []string{"birthday", "anniversary"}
)

// Phone is the record's first number of this kind.
func (c Contact) Phone(kind string) string {
	for _, p := range c.Phones {
		if p.Kind == kind {
			return p.Number
		}
	}
	return ""
}

// SetPhone gives the record's first number of this kind, adding it if there is none; an empty
// number removes it.
func (c *Contact) SetPhone(kind, number string) {
	for i, p := range c.Phones {
		if p.Kind == kind {
			if number == "" {
				c.Phones = append(c.Phones[:i:i], c.Phones[i+1:]...)
			} else {
				c.Phones[i].Number = number
			}
			return
		}
	}
	if number != "" {
		c.Phones = append(c.Phones, Phone{Kind: kind, Number: number})
	}
}

// Member is a member of a group.
type Member struct {
	Name  string
	Email string
	// What it is on the server: I an address, C a record, G the directory, and its reference.
	Type, Value string
}

// NoNameLabel is what a record without any name is called: a key, which the page translates.
var NoNameLabel = i18n.Mark("(no name)")

// LabelIn is Label for a reader: a record without any name reads in l, and a name the account typed
// is never looked up in a language table.
func (c Contact) LabelIn(l *i18n.Lang) string {
	if s := c.Label(); s != NoNameLabel {
		return s
	}
	return l.T(NoNameLabel)
}

// Label is what is displayed for a contact. A directory entry is named by its full name, as
// Classic's getFullName does for one: its last name may be only the account's local part.
func (c Contact) Label() string {
	if c.AddressBookID == AddressBookDirectory && strings.TrimSpace(c.NameFull) != "" {
		return strings.TrimSpace(c.NameFull)
	}
	if n := strings.TrimSpace(c.FirstName + " " + c.NameFamily); n != "" {
		return n
	}
	for _, v := range []string{c.NameFull, c.Company, c.Email()} {
		if v != "" {
			return v
		}
	}
	return NoNameLabel
}

// FullName writes the name with all its parts, as Classic does: civility, first name, second first
// name, name, then the suffix.
func (c Contact) FullName() string {
	var p []string
	for _, v := range []string{c.Prefix, c.FirstName, c.Middle, c.NameFamily} {
		if v != "" {
			p = append(p, v)
		}
	}
	n := strings.Join(p, " ")
	if c.Suffix != "" && n != "" {
		n += ", " + c.Suffix
	}
	return n
}

// MembersWithoutAddress is how many members of a group have no address: a message to the group does not reach them.
func (c Contact) MembersWithoutAddress() int {
	n := 0
	for _, m := range c.Members {
		if m.Email == "" {
			n++
		}
	}
	return n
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
	if c.Label() == NoNameLabel {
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

// OpContact is an action on contacts.
type OpContact string

const (
	ContactTrash   OpContact = "trash"
	ContactDestroy OpContact = "delete"
	ContactMove    OpContact = "move"
	ContactTag     OpContact = "tag"  // target: label name
	ContactUntag   OpContact = "!tag" // target: label name
)

type bookKey struct{}

// WithBook says from which address book of the page the records of an action are taken: a card the core holds in several address books
// leaves that one only, when it is moved or deleted. A source that does not need it does not read it.
func WithBook(ctx context.Context, addressBook string) context.Context {
	return context.WithValue(ctx, bookKey{}, addressBook)
}

// BookFrom is the address book WithBook gave, "" if none.
func BookFrom(ctx context.Context) string {
	b, _ := ctx.Value(bookKey{}).(string)
	return b
}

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
	// ContactByAddress finds whose an address is, as Classic's card over an address does: a record
	// of the account's address books, else the directory. ErrNotFound: neither knows it.
	ContactByAddress(ctx context.Context, address string) (*Contact, error)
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
	// FormatsCSV are the CSV formats the server writes and reads, as it names them.
	FormatsCSV(ctx context.Context) ([]string, error)
	// ExportAddressBookCSV returns an address book in one of those formats, as Classic exports it.
	ExportAddressBookCSV(ctx context.Context, addressBook, format string) (*AttachmentBlob, error)
	// ImportCSV adds the records of a CSV text, the server guessing its format from its first
	// line, as for Classic, and says how many it read. ErrUnreadable: it could read none.
	ImportCSV(ctx context.Context, addressBook, text string) (int, error)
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

// PhotoDirectory is the photo of a directory entry: its thumbnailPhoto, which the entry carries
// itself, as Classic shows it.
const PhotoDirectory = "annuaire"

// ContactPhotos read and set a record's photo, as Classic's « Ajouter une image ».
type ContactPhotos interface {
	// ContactPhoto reads it as the server keeps it; a directory entry's (PhotoDirectory) as the
	// directory holds it.
	ContactPhoto(ctx context.Context, id, part string) (*AttachmentBlob, error)
	// SetContactPhoto makes an upload (Upload) the record's photo, in place of the one it had.
	SetContactPhoto(ctx context.Context, id, upload string) error
	RemoveContactPhoto(ctx context.Context, id string) error
}

// ContactImages is a source that keeps a record's photo in the record itself (the core: a data: address in its card, within the
// card's bound), and so takes the image, not an upload: it reduces it, as it must to fit. An image that cannot be reduced, or that does
// not fit once reduced, is refused with a Said.
type ContactImages interface {
	SetContactImage(ctx context.Context, id string, image io.Reader) error
}

// ImportResult says what became of the cards of a vCard file that a source imports whole: made, already in the account (their uid is
// one of a card there, so that a file read again does not double it), and refused for another cause (too large, not readable).
type ImportResult struct {
	Created, Existing, Refused int
	// Version: cards of a version the server does not read (2.1, for one), counted apart from Refused: they are not sent.
	Version int
	// Untried: cards of a piece the core refused that were not tried one by one, the bound on those tries being spent.
	Untried int
	// Ignored: the columns of a CSV file that were not taken, the ones the format knows and the record has not, and the ones it does not know: how many, and the
	// first names (as the file wrote them, bounded).
	Ignored      int
	IgnoredNames [10]string // empty past the last
}

// VCardFile is a source that imports a whole vCard file at once, not card by card: it says how many cards each became. An error comes
// with what was done before it: the import is not atomic. ErrUnreadable: the file holds no vCard.
type VCardFile interface {
	ImportVCards(ctx context.Context, addressBook, text string) (ImportResult, error)
}

// CSVFile is a source that says what became of the records of a CSV file as it does of a vCard file: made, refused. An error comes with what was
// done before it. ErrUnreadable: the file holds no record of a format it reads.
type CSVFile interface {
	ImportCSVRecords(ctx context.Context, addressBook, text string) (ImportResult, error)
}
