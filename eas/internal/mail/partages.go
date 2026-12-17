package mail

import (
	"context"
	"errors"
	"strings"
)

// ErrRefused: the account does not have this right, most often on a shared folder.
var ErrRefused = errors.New("droit refusé")

// ErrUnknown: this address does not exist on the server.
var ErrUnknown = errors.New("adresse inconnue")

// Rights of a share, in Zimbra's vocabulary.
const (
	ReadRight   = "r"
	WriteRight  = "rwidx"
	ManageRight = "rwidxa"
)

// ValidRight says whether these rights are among those offered.
func ValidRight(d string) bool {
	return d == ReadRight || d == WriteRight || d == ManageRight
}

// RightsLabel states rights in French. The server may return other combinations:
// we look at what they allow, not their exact spelling.
func RightsLabel(d string) string {
	switch {
	case strings.Contains(d, "a"):
		return "Gestion"
	case strings.Contains(d, "w"), strings.Contains(d, "i"), strings.Contains(d, "d"):
		return "Lecture et écriture"
	}
	return "Lecture"
}

// Access says who can see a folder of the account.
type Access struct {
	Name     string // address, or group name
	ID       string // grantee's identifier on the server
	Rights   string
	External bool // outside the server: guest, read-only
}

// ShareReceived is a folder that another account makes available to this one.
type ShareReceived struct {
	Owner     string // adresse
	NameOwner string
	IDOwner   string
	IDFolder  string
	Path      string // path at the owner: /Inbox, /Contacts...
	View      string // message, contact or appointment
	Rights    string
	Mounted   bool // already in the account's list
}

// Sender is an address under which the account can write.
type Sender struct {
	Name     string
	Email    string
	Delegate bool     // "on behalf of": the account remains named as the actual sender
	Persona  *Persona // nil for an address that only comes from a delegation
}

// Shares is what, in a Store, manages shared folders. Mail, contacts and calendar
// go through the same methods: for Zimbra, they are all folders.
type Shares interface {
	// Access lists those who see a folder of the account.
	Access(ctx context.Context, folder string) ([]Access, error)
	// Share grants access and notifies the grantee. ErrUnknown: the address is not an
	// account of the server, and nothing was opened.
	Share(ctx context.Context, folder, address, rights string) error
	// ShareExternal invites an address outside the server, read-only. It receives by mail
	// a link to create its access.
	ShareExternal(ctx context.Context, folder, address string) error
	// RemoveAccess takes back a grantee's access.
	RemoveAccess(ctx context.Context, folder, id string) error
	// SharesReceived lists what the other accounts share with this one.
	SharesReceived(ctx context.Context) ([]ShareReceived, error)
	// SharesOf lists what a specific account shares with this one.
	SharesOf(ctx context.Context, owner string) ([]ShareReceived, error)
	// Mount adds a received share to the account's list.
	Mount(ctx context.Context, p ShareReceived) error
	// Senders lists the addresses to write from, the account's first.
	Senders(ctx context.Context) ([]Sender, error)
}
