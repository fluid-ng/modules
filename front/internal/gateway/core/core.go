// SPDX-License-Identifier: AGPL-3.0-or-later

// Package core is what the gateway asks of a mail core: the interface the tools call, and the
// shapes it answers with. Nothing here is Zimbra's: soapcore translates mailboxd's SOAP into these
// shapes, fakecore builds them from a synthetic mailbox, and the Go core will answer them itself.
//
// Identifiers in this package are the core's own. They never reach a client: the tools seal them
// into opaque identifiers first (package opaque).
package core

import (
	"context"
	"errors"
	"time"
)

// ErrNotFound says the item does not exist for this account. The tools answer it exactly as an item
// outside the perimeter, so that a client cannot tell the two apart.
var ErrNotFound = errors.New("core: not found")

// ErrUnavailable says the core could not answer now (mailboxd down, a timeout). It is never a
// verdict on the item.
var ErrUnavailable = errors.New("core: unavailable")

// ErrLabelNotSearchable says the core cannot search by the label a query requires: the label's
// current name holds characters its search language cannot carry. Nothing is searched. Reading a
// message by its identifier still works, the label being checked there by identifier.
var ErrLabelNotSearchable = errors.New("core: the label cannot be searched by its name")

// ErrSession says the core refused a session's token. The door forgets the token and logs in
// again, once; refused as the mailbox opens, the grant ends.
var ErrSession = errors.New("core: session refused")

// ErrLoginRefused says the core refused the grant's credential or its account: the credential
// revoked, the account's second factor turned off, an account that cannot be used. An account that
// cannot be used ends the grant, whatever step refuses it; the user then creates new tokens.
var ErrLoginRefused = errors.New("core: login refused")

// ErrWrongAccount says a token opened another account than the grant's: never expected, so the
// door raises an alarm.
var ErrWrongAccount = errors.New("core: token of another account")

// Retirement is what a core found of a credential it removed from the account, by its name.
type Retirement struct {
	// Listed says the account had the name before the removal.
	Listed bool
	// Created is its creation date as the core gave it: zero when the account did not have the
	// name, the core gave no date, or the list could not be read.
	Created time.Time
	// Unverified says the removal was accepted, and that reading the list again was refused for
	// the session: that refusal is what was seen, and nothing is said of the state of any token.
	// The credential is removed; only the reading afterwards could not be made.
	Unverified bool
}

// Account is the account a call acts for. It always comes from the grant, never from a request.
type Account struct {
	ID      string // the core's stable identifier (zimbraId for soapcore)
	Address string // primary address, used to tell an outside sender
}

// Role is what a system folder is for. Personal folders have none.
type Role string

const (
	RoleNone    Role = ""
	RoleInbox   Role = "inbox"
	RoleSent    Role = "sent"
	RoleDrafts  Role = "drafts"
	RoleJunk    Role = "junk"
	RoleTrash   Role = "trash"
	RoleArchive Role = "archive"
)

// Folder is one node of the account's folder tree, whatever it holds.
type Folder struct {
	ID     string
	Parent string // "" for a top-level folder
	Name   string
	Path   string // names from the top, joined by "/", as the account sees them
	Role   Role
	Count  int  // messages in this folder alone
	Mail   bool // it holds mail, not contacts, appointments, tasks or files
	// Mounted marks a share from another account mounted in this one, and everything under it:
	// that is someone else's mail.
	Mounted bool
}

// Address is a sender or a recipient.
type Address struct {
	Name    string
	Address string
}

// Header is what a search returns for one message.
type Header struct {
	ID     string
	Thread string
	Folder string
	// Folders is nil, or every folder the message sits in, Folder among them, when it sits in more
	// than one. The perimeter admits it only if it admits each of them.
	Folders []string
	From    Address
	To      []Address
	Cc      []Address
	Subject string
	Date    time.Time
	Unread  bool
	Flagged bool
	// Tags are the names of the labels on this message, for display only: a name never admits a
	// message.
	Tags []string
	// TagIDs are the core's identifiers of the labels on this message. The perimeter admits by
	// these: a label renamed keeps its identifier, and a label made later under an old name is
	// another one. A label the core does not identify is missing here, and the message is not
	// admitted by it.
	TagIDs []string
	// HasAttachment says whether the message carries attachments. A search tells no more: Zimbra's
	// hits carry a flag, not a count.
	HasAttachment bool
	// Sort holds the headers that sort mail, as the message carries them.
	Sort SortHeaders
}

// SortHeaders are the raw values of the headers that sort mail, as the message carries them: the
// first occurrence of a single-valued header, the first ones of Delivered-To from the top,
// unfolded, not decoded. The tools give their strict forms. They come from the sender, like the
// subject.
type SortHeaders struct {
	MessageID, InReplyTo, ListID, ListUnsubscribe, AutoSubmitted, Precedence, DeliveredTo []string
	// Unavailable says the core could not read them for this message: their absence says nothing.
	Unavailable bool
}

// Message is a message with its body as the sender wrote it. The tools never hand Text or HTML out
// as is: the extractor turns them into plain text first.
type Message struct {
	Header
	Text string // the text/plain body, if any
	HTML string // the text/html body, if any
	// Filtered: HTML is a version filtered on the way, which stands in for an original part that
	// could not be read: not the mail as sent.
	Filtered bool
	// HTMLCut and TextCut: that body was cut on the way, at the bound on what is read, and its end
	// is missing. A sheet past the cut may hide what comes before it.
	HTMLCut, TextCut bool
}

// Query is a structured search. The client fills the fields; the tools add the perimeter, already
// resolved against the folder tree. A core builds its own query language from it, quoting every
// value, and must keep within In and Alone and outside Exclude: the tools check every result again
// anyway.
type Query struct {
	Text    string // words anywhere in the message
	From    string
	To      string // To or Cc
	Subject string
	After   time.Time // zero: no bound
	Before  time.Time // zero: no bound

	HasAttachment *bool // nil: either
	Unread        *bool
	Flagged       *bool

	// The perimeter. In lists the folders to search, each with its subfolders; Alone lists folders
	// to search without their subfolders. Together they are never empty. Exclude lists folders
	// left out with their subfolders, and wins over In. None of them is a mounted share, and no
	// folder of In has one under it: a share's messages are never searched (perimeter.Query).
	In      []string
	Alone   []string
	Exclude []string
	// Inside is every folder inside the perimeter, whatever In and Alone narrow the search to. A
	// core whose message may sit in several folders returns it only if each of them is inside, or,
	// for a nil Inside, searched; a core whose message sits in one folder has no use for it.
	Inside []string
	// TagID is the core identifier of a label the messages must carry; "": none required. A
	// core that searches by name looks up the label's current name for each search: a label it
	// does not find matches nothing, and one whose name its search cannot carry is
	// ErrLabelNotSearchable. Either way, it returns only messages whose TagIDs hold TagID.
	TagID string

	Limit  int    // at most this many headers
	Cursor string // the core's own cursor from a previous page, "" for the first
}

// Page is one page of a search, newest first.
type Page struct {
	Items []Header
	Next  string // the core's cursor for the next page, "" at the end
	// Dropped counts the hits the core would not return: a mounted share's messages, which no
	// query reaches, or an identifier not in the core's own form. The tools raise the
	// out-of-perimeter alarm: a hit dropped here shows a query that reached too far.
	Dropped int
}

// Mailbox is one account's mailbox, as a core opens it for a call. The door opens it with the
// grant's credentials; the tools only read through it.
type Mailbox interface {
	Account() Account
	// Folders returns the whole tree, mounted shares and non-mail folders included: the tools
	// decide what the perimeter keeps.
	Folders(ctx context.Context) ([]Folder, error)
	Search(ctx context.Context, q Query) (Page, error)
	// Message reads one message. A missing one is ErrNotFound.
	Message(ctx context.Context, id string) (Message, error)
}

// Reader is what a module's tools read beyond the Mailbox: a thread, the account's contacts and
// the domain's directory. The Go core has it; soapcore does not, and a tool that needs it answers
// that the capability is missing there. Its identifiers are the core's, as the Mailbox's.
type Reader interface {
	// Thread reads one thread. A missing one is ErrNotFound.
	Thread(ctx context.Context, id string) (Thread, error)
	// AddressBooks lists the account's own address books: those of its contacts.
	AddressBooks(ctx context.Context) ([]AddressBook, error)
	Contacts(ctx context.Context, q ContactQuery) (ContactPage, error)
	// Contact reads one card. A missing one is ErrNotFound.
	Contact(ctx context.Context, id string) (Contact, error)
	Directory(ctx context.Context, q DirectoryQuery) (DirectoryPage, error)
}

// MaxThread is the most messages of a thread a core reads: the newest ones.
const MaxThread = 100

// Thread is a thread's messages, oldest first: the newest MaxThread of them at most, all the
// folders they sit in named. The core does not judge the perimeter. The tools keep each message
// the perimeter admits, by all its folders, and never say how many they leave out.
type Thread struct {
	ID       string
	Messages []Header
}

// AddressBook is one of the account's address books.
type AddressBook struct {
	ID   string
	Name string
}

// ContactQuery is a search of the account's contacts. Each word of Text must be within one name,
// one address, one phone or one organization of a card, all its words within the same kind of
// these, the case and the accents aside: never in a property the tools do not give, its notes or
// its postal addresses.
type ContactQuery struct {
	Text   string // "": every card
	Limit  int    // at most this many cards
	Cursor string // the core's own cursor from a previous page, "" for the first
}

// Contact is a card of the account's address books, in bounded properties of JSContact (RFC 9553):
// its name, its addresses, its phones, its organizations. Every text is cut at MaxContactText bytes
// and every list at MaxContactValues; Cut says something was.
type Contact struct {
	ID            string
	Books         []string // the address books it is in
	Name          string
	Emails        []Labelled
	Phones        []Labelled
	Organizations []string
	Cut           bool
}

// The bounds on a contact: the bytes of one text, the values of one list.
const (
	MaxContactText   = 512
	MaxContactValues = 16
)

// Labelled is a value of a card with what it says of it: its label, or else its contexts and
// features ("work", "mobile"), as the card gives them.
type Labelled struct {
	Value string
	Label string
}

// ContactPage is one page of a search of the contacts, in the order of their names.
type ContactPage struct {
	Items []Contact
	Next  string // the core's cursor for the next page, "" at the end
}

// DirectoryQuery is a search of the domain's directory (the GAL): Text is within an entry's name,
// its address or its description, as the core searches them.
type DirectoryQuery struct {
	Text   string // "": every entry
	Limit  int
	Cursor string
}

// The kinds of a directory's entry (RFC 9670, 2).
const (
	EntryIndividual = "individual"
	EntryGroup      = "group"
	EntryLocation   = "location"
	EntryResource   = "resource"
)

// Entry is one entry of the directory: an account, a list, a room or a resource. The core gives
// no title of an account.
type Entry struct {
	ID          string
	Kind        string
	Name        string
	Address     string
	Description string // a list's
}

// DirectoryPage is one page of a search of the directory, in the order of the names.
type DirectoryPage struct {
	Items []Entry
	Next  string
}
