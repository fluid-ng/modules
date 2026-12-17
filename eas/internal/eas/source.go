// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"context"
	"errors"
	"io"
	"strconv"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// EAS folder types (MS-ASCMD, FolderSync).
const (
	typeUser   = 12
	typeInbox  = 2
	typeDrafts = 3
	typeTrash  = 4
	typeSent   = 5

	typeCalendar     = 8
	typeUserCalendar = 13
)

// Folder is a mail folder, as a device sees it.
type Folder struct {
	ID     string `json:"ID"`
	Parent string `json:"Parent"` // "0" at the root
	Name   string `json:"Nom"`
	Type   int    `json:"Type"`
}

// Delta is what moved in a folder since a source token.
type Delta struct {
	Token   string
	Present []string // created or changed, still in the folder
	Deleted []string // deleted, or out of the folder
}

// Outgoing is a message composed by the client.
type Outgoing struct {
	Body      io.Reader
	SaveCopy  bool   // copy in the sent folder
	Unique    string // avoids a double send when a client replays its request
	Origin    string // message being replied to or forwarded
	ReplyType string // r: reply, w: forward
}

// Hit is a message returned by a search.
type Hit struct {
	ID     string
	Folder string
}

// Results is a page of search results.
type Results struct {
	Messages []Hit
	More     bool // more results follow
}

// ErrMessage reports a message the server refuses to give: retrying would change nothing.
var ErrMessage = errors.New("unreadable message")

// ErrResync reports a token that is too old: the whole folder must start over.
var ErrResync = errors.New("resynchronisation required")

// ErrQuery reports a search the server does not understand.
var ErrQuery = errors.New("search refused")

// Account is what EAS reads of an account when it opens a session.
type Account struct {
	Name       string   // its own name, whatever name or alias opened the session
	Aliases    []string // its other addresses (zimbraMailAlias)
	MobileSync bool     // it may use a mobile device (zimbraFeatureMobileSyncEnabled)
	Locale     string   // its language (zimbraPrefLocale), "" when none is set
}

// Source is what EAS asks of an account. Each call carries the session token in its context
// (mail.WithToken), as for mail.Store.
type Source interface {
	// Login opens a session. A device cannot type a code: an account that asks for a second factor
	// is refused, with mail.ErrCredentials.
	Login(ctx context.Context, account, password string) (string, error)
	Logout(ctx context.Context, token string) error
	// Access reads the account, in one look.
	Access(ctx context.Context) (Account, error)
	Folders(ctx context.Context) ([]Folder, error)
	// Changes says what moved since the token. Without a token, Present gives the whole folder;
	// since, if the date is not zero, leaves out older messages.
	Changes(ctx context.Context, folder, token string, since time.Time) (*Delta, error)
	Message(ctx context.Context, id string) (*mail.Message, error)
	Original(ctx context.Context, id string) (*mail.AttachmentBlob, error)
	// Appointment reads a calendar item, with its exceptions.
	Appointment(ctx context.Context, id string) (*Appointment, error)
	// CreateAppointment adds an item to a calendar, and gives its identifier. It tells nobody: a
	// device sends the invitations itself, by SendMail.
	CreateAppointment(ctx context.Context, calendar string, a *Appointment) (string, error)
	// ChangeAppointment replaces an item, and applies the exceptions a lists.
	ChangeAppointment(ctx context.Context, id string, a *Appointment) error
	// DeleteAppointment puts an item in the trash.
	DeleteAppointment(ctx context.Context, id string) error
	// MoveAppointment moves an item to another calendar.
	MoveAppointment(ctx context.Context, id, calendar string) error
	// RespondToMeeting records the account's answer, ACCEPT, TENTATIVE or DECLINE, to a calendar
	// item or to the message that carries it, and gives the calendar item. A zero instance means
	// the whole series.
	RespondToMeeting(ctx context.Context, id string, fromCalendar bool, verb string, instance time.Time) (string, error)
	// CreateCalendar adds a calendar, and gives its identifier.
	CreateCalendar(ctx context.Context, name string) (string, error)
	// AccountZone gives the account's time zone.
	AccountZone(ctx context.Context) *time.Location
	Attachment(ctx context.Context, msg, part string) (*mail.AttachmentBlob, error)
	// Mark changes the read state or the flag; nil leaves the state as it is.
	Mark(ctx context.Context, id string, read, flagged *bool) error
	Trash(ctx context.Context, id string) error
	Move(ctx context.Context, id, folder string) error
	SendMIME(ctx context.Context, e Outgoing) error
	Identity(ctx context.Context) (mail.Identity, error)
	// Search runs a search in Zimbra's syntax, newest messages first.
	Search(ctx context.Context, query string, offset, limit int) (*Results, error)
	// Contacts searches the contacts and the directory.
	Contacts(ctx context.Context, prefix string) ([]mail.Address, error)
	OutOfOffice(ctx context.Context) (mail.Absence, error)
	SetOutOfOffice(ctx context.Context, a mail.Absence) error
	// CreateFolder returns the identifier of the new folder; parent "0": at the root.
	CreateFolder(ctx context.Context, name, parent string) (string, error)
	UpdateFolder(ctx context.Context, id, name, parent string) error
	// TrashFolder puts a folder in the trash.
	TrashFolder(ctx context.Context, id string) error
	WaitForChange(ctx context.Context, state *mail.WaitState) (bool, error)
}

// foldersEAS keeps the account's mail folders. The POC leaves aside tags, shares, folders filed in
// the trash, and the sidebar entries that are not folders (Suivis, or Archives as long as the
// folder does not exist).
func foldersEAS(fs []mail.Folder) []Folder {
	var out []Folder
	parents := map[int]string{} // last folder seen at each depth
	for _, f := range fs {
		if f.IsTag || f.Share || f.View != "" || f.Trash {
			continue
		}
		if _, err := strconv.Atoi(f.ID); err != nil {
			continue
		}
		d := Folder{ID: f.ID, Parent: "0", Name: f.Name, Type: typeUser}
		switch f.Icon {
		case "inbox":
			d.Type = typeInbox
		case "draft":
			d.Type = typeDrafts
		case "trash":
			d.Type = typeTrash
		case "sent":
			d.Type = typeSent
		}
		if f.Depth > 0 {
			if p, ok := parents[f.Depth-1]; ok {
				d.Parent = p
			}
			if f.Short != "" {
				d.Name = f.Short
			}
		}
		parents[f.Depth] = f.ID
		out = append(out, d)
	}
	return out
}
