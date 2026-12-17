// Package mail describes what the front displays, independently of the source (Zimbra or demo).
package mail

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"
)

// ErrNotFound signals an unknown folder or message.
var ErrNotFound = errors.New("introuvable")

// ErrSession signals a session that is absent, expired or refused by the server: one must
// (re)connect.
var ErrSession = errors.New("session absente ou expirée")

// ErrCredentials signals an account or password refused at login.
var ErrCredentials = errors.New("compte ou mot de passe refusé")

// ErrPasswordExpired: the password is right, but the account must change it before signing in.
var ErrPasswordExpired = errors.New("mot de passe à changer")

// ErrTwoFactorSetup: the account must have a second factor, and has not set one up yet.
var ErrTwoFactorSetup = errors.New("double authentification à activer")

// SecondFactor is the answer to a right password on an account that asks for a code. Token proves
// the password was right: it opens no session, and only LoginCode takes it.
type SecondFactor struct {
	Token    string
	CanTrust bool // the account may skip the code on a device it trusts
}

func (*SecondFactor) Error() string { return "code de double authentification demandé" }

// ErrTooLarge signals a file refused for its size.
var ErrTooLarge = errors.New("fichier trop volumineux")

// ErrExistsAlready: a folder already has this name at this place.
var ErrExistsAlready = errors.New("ce nom existe déjà")

// ErrNameRefused: the server does not accept this name.
var ErrNameRefused = errors.New("nom refusé")

// Auth opens and closes sessions, for a source that requires them (Zimbra; the demo has none).
type Auth interface {
	// Login returns a session token, to be presented afterwards in the context (WithToken).
	// A device known to the server skips the second factor; the zero Device is none.
	Login(ctx context.Context, account, password string, device Device) (string, error)
	// LoginCode finishes a login that answered SecondFactor, and gives the session token. With
	// trust, it also gives the device that will skip the code next time.
	LoginCode(ctx context.Context, account, provisional, code string, trust bool) (string, Device, error)
	// BeginTwoFactor starts the activation of the second factor: it gives the secret to load in
	// the application, and the token FinishTwoFactor takes. Each call gives a new secret. It runs
	// in the open session (WithToken), which the server requires, except for an account that must
	// activate the second factor: that one cannot have a session yet.
	BeginTwoFactor(ctx context.Context, account, password string) (secret, provisional string, err error)
	// FinishTwoFactor checks a first code, in the same conditions. A wrong code leaves the token
	// usable. The right one ends every session of the account: the token it gives replaces them,
	// and the one-time codes appear only here.
	FinishTwoFactor(ctx context.Context, account, provisional, code string) (token string, scratch []string, err error)
	// Logout invalidates the token on the server side.
	Logout(ctx context.Context, token string) error
}

type tokenKey struct{}

// WithToken attaches the session token to calls made with this context.
func WithToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, tokenKey{}, token)
}

type clientIPKey struct{}

// WithClientIP attaches the browser's address to the calls made with this context.
func WithClientIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, clientIPKey{}, ip)
}

// ClientIP returns the browser's address attached to the context, or "".
func ClientIP(ctx context.Context) string {
	ip, _ := ctx.Value(clientIPKey{}).(string)
	return ip
}

// Token returns the session token attached to the context, or "".
func Token(ctx context.Context) string {
	j, _ := ctx.Value(tokenKey{}).(string)
	return j
}

// Folder is a folder or a label of the sidebar.
type Folder struct {
	ID     string
	Name   string
	Icon   string // inbox, flag, draft, sent, archive, junk, trash, folder, tag
	Color  string // labels only: palette name (bleu, orange, sarcelle...), never a CSS value
	Unread int
	IsTag  bool
	Depth  int // personal folders: 0 at the root, 1 for a subfolder...

	Short string // personal folders: the name alone, without the displayed path
	Path  string // path as the server knows it, for a sorting rule
	Trash bool   // personal folder stored in the trash

	Share  bool   // comes from another account
	Link   bool   // root of a share: what the account added to its list
	Owner  string // address of its owner
	Rights string // what the account is allowed to do there

	View   string // « » for mail, otherwise contact or appointment
	Ticked bool   // displayed calendar

	Remote string // shared calendar: its identifier at the owner, as a search returns it
}

// Writable says whether the account can put items into this folder.
func (f Folder) Writable() bool { return !f.Share || strings.Contains(f.Rights, "i") }

// Tag is a label placed on a conversation.
type Tag struct {
	Name  string
	Color string // palette name, never a CSS value
}

// OpFolder is an action on a whole folder.
type OpFolder string

const (
	FolderTrash   OpFolder = "trash"     // to the trash, with its content
	FolderRestore OpFolder = "restaurer" // out of the trash
	// RestoreToFiles takes a folder out of the trash and back under the Files root.
	RestoreToFiles OpFolder = "restaurer-fichiers"
	FolderDestroy  OpFolder = "delete"  // permanently
	FolderEmpty    OpFolder = "empty"   // its content, permanently
	FolderRemove   OpFolder = "retirer" // a share leaves the list, intact at its owner
)

// Attachment is an attachment of a message.
type Attachment struct {
	Name  string
	Size  string
	Bytes int64  // exact size, for a client that asks for it
	Ext   string // PDF, XLS, DOC…
	Part  string // MIME part number, to retrieve it
	Type  string // type MIME
}

// Image says whether the attachment is displayed in the interface.
func (a Attachment) Image() bool {
	switch a.Type {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

// Preview says whether the attachment opens without being downloaded.
func (a Attachment) Preview() bool { return a.Image() || a.Type == "application/pdf" }

// AttachmentBlob is the content of an attachment, to be closed after reading.
type AttachmentBlob struct {
	Name string
	Type string
	Body io.ReadCloser
}

// Info describes the account. Quota at 0: no limit.
type Info struct {
	Used             int64
	Quota            int64
	EditingDocuments bool // the server announces document editing in the browser
}

// Filter restricts a folder's list.
type Filter string

const (
	WithoutFilter  Filter = ""
	UnreadOnly     Filter = "nonlu"
	WithAttachment Filter = "pj"
)

// ReadFilter recognizes a filter; what it does not know filters nothing.
func ReadFilter(v string) Filter {
	if f := Filter(v); f == UnreadOnly || f == WithAttachment {
		return f
	}
	return WithoutFilter
}

// Conversation is a line of the list.
type Conversation struct {
	ID       string
	FolderID string
	From     string
	Email    string
	Initials string
	Subject  string
	Snippet  string
	Date     time.Time
	Count    int
	Unread   bool
	Flagged  bool
	HasAtt   bool
	Tags     []Tag // those placed on the conversation
}

// Message is a message of a thread. Collapsed, it has only enough to display its line (sender,
// date, snippet); Charge says that its body, recipients and attachments are there.
type Message struct {
	ID          string
	FolderID    string
	Subject     string
	MessageID   string // Message-ID header, to attach a reply to the thread
	ConvID      string // conversation on the server
	ListID      string // what List-Id names, for a filter that follows a mailing list
	From        string
	Email       string
	Initials    string
	Snippet     string
	Date        time.Time
	Unread      bool
	Flagged     bool
	Draft       bool
	Charge      bool
	To          string
	Cc          string
	ReplyTo     Address   // Reply-To, failing that the sender
	ListTo      []Address // destinataires, tels quels
	ListCc      []Address
	Paragraphs  []string          // plain-text body, one element per paragraph
	Quoted      []string          // plain text: the quoted part, collapsed on display
	HTML        string            // raw HTML body as the source gives it; never displayed without sanitization
	HTMLParts   []string          // part numbers of the HTML bodies, to read them as they were sent
	PersonaID   string            // the persona a draft was written under
	Inline      map[string]string // body images: Content-ID → part number
	Trusted     bool              // the sender is trusted: its images are displayed right away
	Invitation  *Event            // this message is an invitation
	Share       *ShareReceived    // this message announces a share that the server confirms
	Attachments []Attachment
}

// Thread is an open conversation: its header, then its messages from oldest to most recent.
type Thread struct {
	Conversation
	Messages []Message
}

// Replies counts the messages still collapsed.
func (f Thread) Replies() int {
	n := 0
	for i := range f.Messages {
		if !f.Messages[i].Charge {
			n++
		}
	}
	return n
}

// Last returns the message to reply to: the most recent excluding drafts, failing that the most
// recent.
func (f Thread) Last() *Message {
	for i := len(f.Messages) - 1; i >= 0; i-- {
		if !f.Messages[i].Draft {
			return &f.Messages[i]
		}
	}
	if len(f.Messages) > 0 {
		return &f.Messages[len(f.Messages)-1]
	}
	return nil
}

// ToUnfold returns the positions of the messages that open right away: those not
// yet read, and the last excluding drafts (failing that, the very last).
func ToUnfold(ms []Message) []int {
	last := len(ms) - 1
	for i := len(ms) - 1; i >= 0; i-- {
		if !ms[i].Draft {
			last = i
			break
		}
	}
	var out []int
	for i := range ms {
		if ms[i].Unread || i == last {
			out = append(out, i)
		}
	}
	return out
}

// Address is a recipient, or a suggestion of the completion.
type Address struct {
	Name  string
	Email string
	Group bool // liste de distribution
}

// Recipients says who a reply goes to: to the author, or, when the author is the account
// itself, to those it was writing to.
func (m Message) Recipients(me string) []Address {
	if strings.EqualFold(m.ReplyTo.Email, me) && len(m.ListTo) > 0 {
		return m.ListTo
	}
	return []Address{m.ReplyTo}
}

// Label is what is displayed: the name, failing that the address.
func (a Address) Label() string {
	if a.Name != "" {
		return a.Name
	}
	return a.Email
}

// Initials of this address.
func (a Address) Initials() string { return Initials(a.Name, a.Email) }

// Initials: first letter of the first and last word of the name (« Julien Roux » → JR), or the
// first two letters of a one-word name; failing a name, the local part of the address.
func Initials(name, email string) string {
	words := strings.FieldsFunc(name, func(r rune) bool { return r == ' ' || r == '-' })
	if len(words) == 0 {
		local, _, _ := strings.Cut(email, "@")
		words = strings.FieldsFunc(local, func(r rune) bool { return r == '.' || r == '-' || r == '_' })
	}
	var r []rune
	switch {
	case len(words) >= 2:
		r = []rune{[]rune(words[0])[0], []rune(words[len(words)-1])[0]}
	case len(words) == 1:
		r = []rune(words[0])
		r = r[:min(2, len(r))]
	}
	return strings.ToUpper(string(r))
}

// Reuse designates an attachment of an existing message, to be attached again (forward,
// reopened draft).
type Reuse struct {
	Msg  string
	Part string
}

// Compose is a message being written.
type Compose struct {
	ID          string // brouillon existant
	Token       string // unique per draft: a replayed send does not make two
	To, Cc, Bcc []Address
	Subject     string
	HTML        string
	Text        string
	Origin      string // message being replied to, or forwarded
	ReplyType   string // r: reply, w: forward
	InReplyTo   string // its Message-ID
	Attachments []string
	Reuses      []Reuse
	Documents   []string  // files of the Files module to attach
	Send        time.Time // scheduled send
	From        *Sender   // address other than the account's
	Me          string    // the account's address, named when it writes on behalf of another
}

// Recipients says whether the message has at least one recipient.
func (r *Compose) Recipients() bool { return len(r.To)+len(r.Cc)+len(r.Bcc) > 0 }

// Identity is what the account puts in a new message.
type Identity struct {
	Name      string
	Email     string // what the account sends from, a preference it can change
	Account   string // the account itself, as the server knows it
	Signature string // HTML
}

// FolderSpam is the junk folder of each account.
const FolderSpam = "4"

// FolderSent is the folder of sent mail.
const FolderSent = "5"

// FolderTrashed is the trash folder.
const FolderTrashed = "3"

// Action is an operation on a conversation, in the vocabulary of Zimbra's ConvAction.
type Action string

const (
	Read      Action = "read"
	Unread    Action = "!read"
	Flag      Action = "flag"
	Unflag    Action = "!flag"
	Archive   Action = "archive"
	Trash     Action = "trash"
	Spam      Action = "spam"
	NotSpam   Action = "!spam" // puts back in the inbox, and corrects the filter
	Move      Action = "move"  // target: folder identifier
	ApplyTag  Action = "tag"   // target: label name
	RemoveTag Action = "!tag"
	Restore   Action = "restaurer" // undoes a move; target: the original folder
	Destroy   Action = "delete"    // permanently, and only what is in the trash
)

// Valid says whether the action is one of those the front can do.
func (a Action) Valid() bool {
	switch a {
	case Read, Unread, Flag, Unflag, Archive, Trash, Spam, NotSpam, Move, ApplyTag, RemoveTag, Restore, Destroy:
		return true
	}
	return false
}

// Leaves says whether the action takes the conversation out of the displayed folder.
func (a Action) Leaves() bool {
	return a == Archive || a == Trash || a == Spam || a == NotSpam || a == Move || a == Destroy
}

// NameFile removes from a name what must not end up in a path.
func NameFile(n string) string {
	n = strings.NewReplacer("/", "_", "\\", "_", "\r", "", "\n", "").Replace(strings.TrimSpace(n))
	if n == "" {
		return "piece-jointe"
	}
	return n
}

// WaitState is where a WaitForChange loop stands.
type WaitState struct {
	Session  string // server session that collects the changes
	Sequence int    // last change acknowledged
}

// Store is the source of an account's data.
type Store interface {
	Security
	Shares
	Personas
	Directory
	Calendar
	Tasks
	Files
	// WaitForChange blocks until the mailbox changes or a pause is due, and says which it was.
	// state keeps its place between calls.
	WaitForChange(ctx context.Context, state *WaitState) (bool, error)
	Folders(ctx context.Context) ([]Folder, error)
	List(ctx context.Context, folderID string, f Filter, offset, limit int) ([]Conversation, error)
	// Thread opens a conversation, seen from a folder: the messages to open right away
	// (ToUnfold) are loaded, the others stay collapsed.
	Thread(ctx context.Context, id, folderID string) (*Thread, error)
	// Message loads a message.
	Message(ctx context.Context, id string) (*Message, error)
	// Search searches the whole account, with Zimbra's search syntax.
	Search(ctx context.Context, query string, limit int) ([]Conversation, error)
	// Act applies an action to a conversation, or to several (identifiers separated by
	// commas); target specifies Move, ApplyTag and Restore.
	Act(ctx context.Context, id string, a Action, target string) error
	// AttachmentBlob opens an attachment.
	AttachmentBlob(ctx context.Context, msg, part string) (*AttachmentBlob, error)
	// Info describes the account.
	Info(ctx context.Context) (Info, error)
	// FolderRights gives what the account may do in a folder, as the server sees it. It takes an
	// owner's identifiers, so it also answers for a folder under a share.
	FolderRights(ctx context.Context, id string) (string, error)

	// Save writes a draft and returns its identifier; with r.Send, the server
	// will send it at that date.
	Save(ctx context.Context, r *Compose) (string, error)
	// Send sends the message, and removes its draft.
	Send(ctx context.Context, r *Compose) error
	// Abandon discards a draft.
	Abandon(ctx context.Context, id string) error
	// TrashMessage moves a single message to the trash, not its conversation.
	TrashMessage(ctx context.Context, id string) error
	// Contacts completes the start of a name or address.
	Contacts(ctx context.Context, start string) ([]Address, error)
	// Upload sends a file to the server and returns the identifier to attach to the message.
	Upload(ctx context.Context, name, typeMIME string, body io.Reader) (string, error)
	// Identity describes the default sender and its signature.
	Identity(ctx context.Context) (Identity, error)
	// CreateRule now labels the messages of a sender, keeping the existing rules.
	CreateRule(ctx context.Context, name, sender, tag string) error
	// Rules lists the sorting rules, in the order in which they apply.
	Rules(ctx context.Context, set FilterSet) ([]Rule, error)
	// SaveRule creates a rule, or replaces in its place the one that was called old.
	// ErrExistsAlready if the name is taken.
	SaveRule(ctx context.Context, set FilterSet, old string, r Rule) error
	ActivateRule(ctx context.Context, set FilterSet, name string, active bool) error
	// MoveRule moves a rule up (negative direction) or down by one rank.
	MoveRule(ctx context.Context, set FilterSet, name string, direction int) error
	DeleteRule(ctx context.Context, set FilterSet, name string) error
	// ApplyRule runs a rule on the messages of a folder, and says how many it changed.
	ApplyRule(ctx context.Context, set FilterSet, name, folderID string) (int, error)
	// TrustedSenders lists the addresses and domains whose images are displayed right away.
	TrustedSenders(ctx context.Context) ([]string, error)
	AddTrustedSender(ctx context.Context, address string) error
	RemoveTrustedSender(ctx context.Context, address string) error
	// Absence reads the automatic reply, and WriteAbsence modifies it.
	Absence(ctx context.Context) (Absence, error)
	WriteAbsence(ctx context.Context, a Absence) error
	// CreateFolder adds a folder under parent, of this view (empty for mail); MarkRead marks a
	// whole folder as read.
	CreateFolder(ctx context.Context, name, parent, view string) error
	MarkRead(ctx context.Context, folder string) error
	// RenameFolder changes a name; ActFolder applies an action to the whole folder.
	RenameFolder(ctx context.Context, id, name string) error
	ActFolder(ctx context.Context, id string, op OpFolder) error
	// CreateTag adds a label to the account. The next two take its identifier
	// in the sidebar; deleting it removes it from all its messages, which remain.
	CreateTag(ctx context.Context, name string) error
	RenameTag(ctx context.Context, id, name string) error
	DeleteTag(ctx context.Context, id string) error
	// Original opens the message as it was received, headers included.
	Original(ctx context.Context, msg string) (*AttachmentBlob, error)
}

// Absence is the automatic reply. Null dates: no limit.
type Absence struct {
	Active   bool
	Message  string
	From, To time.Time
}

// IsTrusted says whether an address appears in a trusted list, directly or through its domain.
func IsTrusted(list []string, email string) bool {
	_, domain, _ := strings.Cut(email, "@")
	for _, e := range list {
		e = strings.TrimPrefix(e, "@")
		if strings.EqualFold(e, email) || (domain != "" && strings.EqualFold(e, domain)) {
			return true
		}
	}
	return false
}
