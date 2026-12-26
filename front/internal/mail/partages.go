// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"context"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// ErrRefused: the account does not have this right, most often on a shared folder.
var ErrRefused = i18n.New("right refused")

// ErrUnknown: this address does not exist on the server.
var ErrUnknown = i18n.New("unknown address")

// ErrGuestLeft: the address does not exist on the server, and the access opened for it could not
// be taken back. It is listed among the shares given, where it can be removed.
var ErrGuestLeft = i18n.New("unknown address, guest access left")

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

// PrivateRight lets the grantee see the items marked private (Classic's « p »). The front offers
// none, and keeps it where it is.
const PrivateRight = "p"

// TagRight lets the grantee label the events of a calendar it may not write: the core's own right to write one's own values
// (JMAP Calendars, mayUpdatePrivate). Classic has no such letter; the front reads it only from the core.
const TagRight = "t"

// FreeBusyRight lets the grantee read a calendar's free and busy times, whoever the account lets
// read its own. Neither Classic nor the front offers it; the front keeps it where it is.
const FreeBusyRight = "f"

// RightsTextIn states rights for reading: their label, then the private items and the free and busy
// times when they reach them, the words said by say: the keys are their English texts.
func RightsTextIn(say func(string) string, d string) string {
	label := say(RightsKey(d))
	text := label
	if strings.Contains(d, PrivateRight) {
		text += say(i18n.Mark(", private items included"))
	}
	if strings.Contains(d, FreeBusyRight) && RightsKey(d) != "Free/busy only" {
		text += say(i18n.Mark(", free/busy included"))
	}
	return text
}

// RightsKey is the English text of what the rights allow, as RightsLabel looks at them.
func RightsKey(d string) string {
	switch {
	case strings.Contains(d, "a"):
		return i18n.Mark("Management")
	case strings.Contains(d, "w"), strings.Contains(d, "i"), strings.Contains(d, "d"):
		return i18n.Mark("Read and write")
	case strings.Contains(d, FreeBusyRight) && !strings.Contains(d, ReadRight):
		return i18n.Mark("Free/busy only")
	}
	return i18n.Mark("Read|right")
}

// Grantee types, the server's (ACL.GRANTEE_*).
const (
	GranteeUser   = "usr"
	GranteeGroup  = "grp"
	GranteeGuest  = "guest"
	GranteePublic = "pub"
	GranteeAll    = "all"
	GranteeDomain = "dom"
)

// Access says who can see a folder of the account.
type Access struct {
	Name     string // address, or group name
	ID       string // grantee's identifier on the server
	Rights   string
	External bool   // outside the server: guest, read-only
	Type     string // usr, grp, guest, pub, all, dom…; empty when unknown
	Gone     bool   // an account or a list removed since: only its identifier remains
	// Expires is when the access ends, when the class of service gives shares a lifetime
	// (zimbraPublicShareLifetime…); zero, it does not end.
	Expires time.Time
}

// PublicView says whether a folder of that view can be opened to the public: a calendar or a folder
// of files, not mail, contacts nor tasks.
func PublicView(view string) bool { return view == "appointment" || view == "document" }

// What a share's message says (SendShareNotification's action): the share, new or sent again; its
// rights changed; its end.
const (
	ShareNew    = ""
	ShareEdit   = "edit"
	ShareRevoke = "revoke"
)

// Label names the grantee as Classic does (ZmSharingListView, ZmRevokeShareDialog).
func (a Access) Label(l *i18n.Lang) string {
	switch {
	case a.Type == GranteePublic:
		return l.T("Public")
	case a.Type == GranteeAll:
		return l.T("Everyone who is signed in")
	case a.Gone:
		return l.T("Account or list no longer in the directory")
	case a.Type == GranteeDomain:
		return l.Tf("The domain %s", a.Name)
	}
	return a.Name
}

// Notifiable says whether a message can reach the grantee: a person or a list, inside or outside
// the server. Classic sends none to the public, to all, nor to a removed grantee.
func (a Access) Notifiable() bool {
	return !a.Gone && (a.Type == GranteeUser || a.Type == GranteeGroup || a.Type == GranteeGuest)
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

// ShareDecline is the message that declines a received share, as Classic writes it (ZmShare
// DECLINE): its words for the owner, and the share's description (urn:zimbraShare, action
// decline) for the clients that read it. It goes from the account itself.
type ShareDecline struct {
	Share      ShareReceived
	To         []Address // the owner, then whoever sent the notice for them
	Subject    string
	Text, HTML string
	Note       string // the account's note, in the description too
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
	// Share grants access, without a message: NotifyShare sends it, unless the account asks for
	// none. ErrUnknown: the address is not an account of the server, and nothing was opened.
	Share(ctx context.Context, folder, address, rights string) error
	// ShareExternal invites an address outside the server, read-only. It receives by mail
	// a link to create its access, and the note, when there is one.
	ShareExternal(ctx context.Context, folder, address, note string) error
	// SharePublic opens a folder to the public, read-only: anyone with its address reads it.
	SharePublic(ctx context.Context, folder string) error
	// PublicLink is a folder's address on the server, the one a public access opens.
	PublicLink(ctx context.Context, folder string) (string, error)
	// RemoveAccess takes back a grantee's access.
	RemoveAccess(ctx context.Context, folder, id string) error
	// SharesGiven lists, folder by folder, who sees the account's folders.
	SharesGiven(ctx context.Context) (map[string][]Access, error)
	// ChangeRights gives a grantee of a folder other rights, without a message.
	ChangeRights(ctx context.Context, folder string, a Access, rights string) error
	// NotifyShare sends the grantee the server's message about a share: ShareNew, ShareEdit or
	// ShareRevoke. note, when there is one, is added to it.
	NotifyShare(ctx context.Context, folder, address, action, note string) error
	// SharesReceived lists what the other accounts share with this one.
	SharesReceived(ctx context.Context) ([]ShareReceived, error)
	// SharesOf lists what a specific account shares with this one.
	SharesOf(ctx context.Context, owner string) ([]ShareReceived, error)
	// Mount adds a received share to the account's list.
	Mount(ctx context.Context, p ShareReceived) error
	// DeclineShare tells the owner of a received share that the account declines it. The share
	// stays granted: only its owner can take it back.
	DeclineShare(ctx context.Context, d ShareDecline) error
	// Senders lists the addresses to write from, the account's first.
	Senders(ctx context.Context) ([]Sender, error)
}

// ShareTerms is what a source that gives shares says of them, beyond the Shares interface: the rights it gives, and whether it tells
// the grantee itself (the core writes the notice in the grantee's account), in which case no message, word or « Send again » is offered.
// A source without it gives the three rights and sends a message.
type ShareTerms interface {
	ShareRights(ctx context.Context) []string
	ShareNotifies() bool
}
