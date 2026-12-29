// SPDX-License-Identifier: AGPL-3.0-or-later

// Package mail describes what the front displays, independently of the source (Zimbra or demo).
package mail

import (
	"context"
	"io"
	"mime"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// ErrNotFound signals an unknown folder or message.
var ErrNotFound = i18n.New("not found")

// ErrNotOffered signals what the source does not offer: the core serves the reading of mail first, the rest
// comes with it.
var ErrNotOffered = i18n.New("not offered to this account")

// ErrTooManyStreams: the source holds as many streams of live news as it gives to an account. That page goes without them; it
// is not a failure.
var ErrTooManyStreams = i18n.New("too many streams of live news are open")

// ErrBadSearch is a line of search the source would not take: too many words for its bounds, or a condition it does not
// understand. The page says it to the person who typed it; it is not a failure of the server.
var ErrBadSearch = i18n.New("the search is too long or not understood")

// ErrTooManyCodes: the server stopped taking codes for this account for a while: the second factor is blocked.
var ErrTooManyCodes = i18n.New("too many wrong codes: try again later")

// ErrReauth: the server wants the password and the code again before this gesture (a recent proof): an
// application password created, the second factor removed, the recovery codes made anew.
var ErrReauth = i18n.New("confirm your password and your code first")

// ErrHasSecondFactor and ErrNoSecondFactor: the account has its second factor already (setting it up), or has none
// (taking it away).
var (
	ErrHasSecondFactor = i18n.New("the second factor is already on")
	ErrNoSecondFactor  = i18n.New("there is no second factor to turn off")
)

// ErrEnrolRefused: the server does not let this account set its second factor up from here, before any session.
var ErrEnrolRefused = i18n.New("the server does not start the second factor from here")

// ErrCode: the code of the second factor is missing or wrong, where it is asked with a password that changes.
var ErrCode = i18n.New("code of the second factor missing or wrong")

type codeKey struct{}

// WithCode attaches the code of the second factor to the calls made with this context, for a gesture the
// server asks it for (a new password).
func WithCode(ctx context.Context, code string) context.Context {
	return context.WithValue(ctx, codeKey{}, code)
}

// Code returns the code attached to the context, or "".
func Code(ctx context.Context) string {
	c, _ := ctx.Value(codeKey{}).(string)
	return c
}

// ErrSession signals a session that is absent, expired or refused by the server: one must
// (re)connect.
var ErrSession = i18n.New("session missing or expired")

// ErrUnreached signals a call that never reached the mail server: its name did not resolve, the
// connection or the TLS handshake failed, or the gateway in front of it answered in its place.
var ErrUnreached = i18n.New("mail server unreachable")

// ErrAddressSuspended signals the answer of Zimbra's filter of failed sign-ins (ZimbraInvalidLoginFilter): past a number of
// failures from an address, every request from it gets a 503 for a while, before any handler. It is no wrong password and no
// server down: the person is told how many minutes to wait. It is also a call that was refused unread, so it is ErrUnreached
// to whoever asks.
var ErrAddressSuspended error = suspended{i18n.New("sign-ins from this address are suspended by the mail server")}

type suspended struct{ error }

func (suspended) Is(target error) bool { return target == ErrUnreached }

// In says it in a language, as the error it carries does.
func (s suspended) In(l *i18n.Lang) string { return i18n.In(l, s.error) }

// ErrCredentials signals an account or password refused at login.
var ErrCredentials = i18n.New("account or password refused")

// ErrPasswordExpired: the password is right, but the account must change it before signing in,
// and the server gave nothing to do it with (servers before Zimbra 10: see PasswordReset).
var ErrPasswordExpired = i18n.New("password to change")

// PasswordReset is the answer to a right password the account must change before signing in.
// Token proves the password was right: it opens no session, and only ResetPassword takes it.
type PasswordReset struct {
	Token    string
	Lifetime time.Duration // as the server gives it; zero if it does not say
}

func (*PasswordReset) Error() string { return "password to change" }

// In is the answer in l.
func (*PasswordReset) In(l *i18n.Lang) string { return l.T("password to change") }

// PasswordRefused: the server refuses a new password, for the rule it names. Its own words are
// not kept: one of them quotes a character of the password.
type PasswordRefused struct {
	Rule string // a Password… constant
	N    int    // the number the rule asks for, when it has one
}

func (e *PasswordRefused) Error() string { return "new password refused: " + e.Rule }

// In is the refusal in l.
func (e *PasswordRefused) In(l *i18n.Lang) string { return l.Tf("new password refused: %s", e.Rule) }

// The rules a new password may break.
const (
	PasswordTooShort      = "trop-court"
	PasswordTooLong       = "trop-long"
	PasswordCommon        = "courant"
	PasswordUpper         = "majuscules"
	PasswordLower         = "minuscules"
	PasswordDigits        = "chiffres"
	PasswordPunctuation   = "ponctuation"
	PasswordLetters       = "lettres"
	PasswordDigitsOrPunct = "chiffres-ou-ponctuation"
	PasswordCharacter     = "caractere"
	PasswordHasUsername   = "identifiant"
	PasswordRecentlyUsed  = "deja-utilise"
	PasswordTooSoon       = "trop-tot"
	PasswordLocked        = "verrouille"
	PasswordOtherRefusal  = "autre"
)

// ErrTwoFactorSetup: the account must have a second factor, and has not set one up yet.
var ErrTwoFactorSetup = i18n.New("two-factor authentication to turn on")

// SecondFactor is the answer to a right password on an account that asks for a code. Token proves
// the password was right: it opens no session, and only LoginCode takes it.
type SecondFactor struct {
	Token    string
	CanTrust bool // the account may skip the code on a device it trusts
}

func (*SecondFactor) Error() string { return "two-factor authentication code asked" }

// In is the answer in l.
func (*SecondFactor) In(l *i18n.Lang) string { return l.T("two-factor authentication code asked") }

// ErrTooLarge signals a file refused for its size.
var ErrTooLarge = i18n.New("file too big")

// ErrExistsAlready: a folder already has this name at this place.
var ErrExistsAlready = i18n.New("this name already exists")

// ErrNameRefused: the server does not accept this name.
var ErrNameRefused = i18n.New("name refused")

type attachmentKey struct{}

// WithMessageFile marks a context: the upload it carries is a file of a message being written. The others are not offered yet.
func WithMessageFile(ctx context.Context) context.Context {
	return context.WithValue(ctx, attachmentKey{}, true)
}

// IsMessageFile says whether an upload is a file of a message.
func IsMessageFile(ctx context.Context) bool { v, _ := ctx.Value(attachmentKey{}).(bool); return v }

// Said is an error whose words are the front's own, shown as they are, in the reader's language: what was asked is refused, and
// why, which is not a failure of the server. It is the error it wraps for errors.Is.
type Said struct{ Err error }

// Say makes an error of the front's own words a Said.
func Say(err error) error { return &Said{err} }

func (e *Said) Error() string { return e.Err.Error() }
func (e *Said) Unwrap() error { return e.Err }

// UndoSender is a source that holds a message it sends for a delay, so that the writer takes it back: the sending is then the
// source's, not the browser's. UndoWindow is the delay it gives, zero for none (the browser holds the message then).
// SendHeld sends the message held for that long and gives what takes it back; CancelSend takes it back while it is held, and gives
// the draft it returns to, or says that it has left.
type UndoSender interface {
	UndoWindow(ctx context.Context) time.Duration
	SendHeld(ctx context.Context, r *Compose, hold time.Duration) (string, error)
	CancelSend(ctx context.Context, token string) (string, error)
}

// SendRefused is a message the server did not take to send, the text of which is kept: Draft is the draft that holds it, in
// the account's drafts (empty when none was written). Err is what the person is told; Said, that it is a sentence of the
// front's own, to show as it is, and not a failure of the server.
type SendRefused struct {
	Err   error
	Draft string
	Said  bool
}

func (e *SendRefused) Error() string { return e.Err.Error() }
func (e *SendRefused) Unwrap() error { return e.Err }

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
	// usable. The right one gives a token, which replaces the session's, and the one-time codes,
	// which appear only here.
	FinishTwoFactor(ctx context.Context, account, provisional, code string) (token string, scratch []string, err error)
	// ChangePassword replaces the password of the account of the open session (WithToken). The
	// current one is asked again: ErrCredentials if it is wrong, *PasswordRefused if the new one
	// breaks a rule. The token it gives replaces this one, and may be empty: one must then log in
	// again.
	ChangePassword(ctx context.Context, account, current, password string) (token string, err error)
	// ResetPassword changes the password of an account Login answered with *PasswordReset, with its
	// token. It opens no session: one logs in with the new password, and its second factor if any.
	ResetPassword(ctx context.Context, account, provisional, current, password string) error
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

type byMessageKey struct{}

// WithMessages lists messages one by one instead of conversations, for the calls made with this
// context (zimbraPrefGroupMailBy). List and Search then give one row per message, Thread opens
// the message alone, and Act acts on messages: every identifier is a message's.
func WithMessages(ctx context.Context, byMessage bool) context.Context {
	return context.WithValue(ctx, byMessageKey{}, byMessage)
}

// ByMessage says whether the calls made with this context list messages one by one.
func ByMessage(ctx context.Context) bool {
	b, _ := ctx.Value(byMessageKey{}).(bool)
	return b
}

type bodyKey struct{}

// WithBody says that the calls made with this context show or quote a message's body: Message then
// reads as it was sent an HTML body that comes without its content while its part has a size. Without
// it, a message is read for what the list, a preview or an action needs: no part is read.
func WithBody(ctx context.Context) context.Context {
	return context.WithValue(ctx, bodyKey{}, true)
}

// ReadsBody says whether the calls made with this context show or quote a message's body.
func ReadsBody(ctx context.Context) bool {
	b, _ := ctx.Value(bodyKey{}).(bool)
	return b
}

type newestFirstKey struct{}

// WithNewestFirst says in what order a conversation's messages are shown: the most recent first
// (zimbraPrefConversationOrder=dateDesc), or the oldest.
func WithNewestFirst(ctx context.Context, newest bool) context.Context {
	return context.WithValue(ctx, newestFirstKey{}, newest)
}

// NewestFirst says whether a conversation's messages are shown the most recent first; unsaid, as
// the server's default.
func NewestFirst(ctx context.Context) bool {
	b, ok := ctx.Value(newestFirstKey{}).(bool)
	return b || !ok
}

// Folder is a folder or a label of the sidebar.
type Folder struct {
	ID string
	// CanShare: the source can share it, whatever its identifier is (the core's are not numbers). The front shares folders with a
	// number as an identifier otherwise.
	CanShare bool
	// CanMoveUp and CanMoveDown: the source keeps an order of its own for the folders (FolderReorderer), and this one has a neighbour
	// before it, or after it, under the same parent.
	CanMoveUp, CanMoveDown bool
	Name                   string
	Icon                   string // inbox, flag, draft, sent, archive, junk, trash, folder, tag
	Color                  string // palette name (ColorsClassic), never a CSS value; for a free color, the closest one
	RGB                    string // a free color, #rrggbb, read from the server: shown as is, never set by the front
	Unread                 int
	Count                  int // mail: the messages it holds, subfolders apart
	IsTag                  bool
	Depth                  int // personal folders: 0 at the root, 1 for a subfolder...

	Short string // personal folders: the name alone, without the displayed path
	Path  string // path as the server knows it, for a sorting rule
	// RulePath is the name a sorting rule files into when the rules are a Sieve script (the core's): the folder's name under its parents, the
	// inbox INBOX. Empty for a folder a rule does not file into: the trash and the junk folder, and what is under them.
	RulePath string
	Trash    bool // personal folder stored in the trash

	Share  bool   // comes from another account
	Link   bool   // root of a share: what the account added to its list
	Owner  string // address of its owner
	Rights string // what the account is allowed to do there

	View   string // « » for mail, otherwise contact or appointment
	Ticked bool   // displayed calendar
	// NoFreeBusy: a calendar left out of the free and busy times (Classic's « Exclure du
	// libre/occupé », the folder's flag b): its events count for nobody.
	NoFreeBusy bool

	Remote string // shared calendar: its identifier at the owner, as a search returns it
	Feed   string // subscribed calendar: the iCalendar address the server reads it from
}

// Writable says whether the account can put items into this folder.
func (f Folder) Writable() bool { return !f.Share || strings.Contains(f.Rights, "i") }

// Tag is a label placed on a conversation.
type Tag struct {
	Name  string
	Color string // palette name (ColorsClassic), never a CSS value
	RGB   string // a free color, #rrggbb, shown as is
}

// SavedSearch is a search kept under a name: Classic's search folders. Its query is in Zimbra's
// syntax, which Classic reads too, and which the front accepts as is.
type SavedSearch struct {
	ID, Name, Query string
	Parent          string // the search it is filed under; "" at the top of the searches
	Depth           int    // its depth among the searches, for the column
	Types, Sort     string // as the server keeps them: a new query keeps them
}

// TreeSearches orders searches as Classic's tree of searches: each one after the search that holds
// it, by name at each level, with its depth. A search whose parent is not a search sits at the top.
func TreeSearches(l []SavedSearch) []SavedSearch {
	known := map[string]bool{}
	for _, x := range l {
		known[x.ID] = true
	}
	children := map[string][]SavedSearch{}
	for _, x := range l {
		parent := x.Parent
		if !known[parent] {
			parent = ""
		}
		children[parent] = append(children[parent], x)
	}
	var out []SavedSearch
	seen := map[string]bool{}
	var walk func(parent string, depth int)
	walk = func(parent string, depth int) {
		level := children[parent]
		slices.SortFunc(level, func(a, b SavedSearch) int { return strings.Compare(Fold(a.Name), Fold(b.Name)) })
		for _, x := range level {
			if seen[x.ID] {
				continue
			}
			seen[x.ID] = true
			x.Depth = depth
			out = append(out, x)
			walk(x.ID, depth+1)
		}
	}
	walk("", 0)
	// Parents that hold each other: the server does not make them, but none of them is lost.
	for _, x := range l {
		if !seen[x.ID] {
			seen[x.ID] = true
			x.Depth = 0
			out = append(out, x)
			walk(x.ID, 1)
		}
	}
	return out
}

// Within says whether the search id is s or lies under it, among the searches given.
func (s SavedSearch) Within(l []SavedSearch, id string) bool {
	for range len(l) + 1 {
		if id == s.ID {
			return true
		}
		i := slices.IndexFunc(l, func(x SavedSearch) bool { return x.ID == id })
		if i < 0 {
			return false
		}
		id = l[i].Parent
	}
	return false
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
	Name string
	Size string
	Ext  string // PDF, XLS, DOC…
	Part string // MIME part number, to retrieve it
	Type string // type MIME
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

// PlainText says whether the attachment is text, shown as it is: by its extension, or by its type
// when its name has none.
func (a Attachment) PlainText() bool {
	switch strings.ToLower(strings.TrimPrefix(path.Ext(a.Name), ".")) {
	case "txt", "text", "csv", "tsv", "log", "md", "markdown":
		return true
	case "":
		ct, _, _ := mime.ParseMediaType(a.Type)
		switch strings.ToLower(ct) {
		case "text/plain", "text/csv", "text/tab-separated-values", "text/markdown":
			return true
		}
	}
	return false
}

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

	// ComposeText: new messages are written in plain text (zimbraPrefComposeFormat), and
	// ReplyInOriginalFormat: a reply or forward takes the format of the message it answers
	// (zimbraPrefForwardReplyInOriginalFormat).
	ComposeText           bool
	ReplyInOriginalFormat bool
	// ByMessage: the list shows messages one by one, not conversations (zimbraPrefGroupMailBy).
	ByMessage bool
	// AfterDelete: what opens once what was read leaves the list (zimbraPrefMailSelectAfterDelete):
	// SelectNext, SelectPrevious or SelectAdaptive.
	AfterDelete string
	// SaveToSent: a copy of what is sent goes to Envoyés (zimbraPrefSaveToSent, on unless set off).
	// DedupeSentToSelf: what becomes of the copy that comes back when one writes to oneself
	// (zimbraPrefDedupeMessagesSentToSelf): DedupeNone, DedupeOnToOrCc or DedupeAll.
	SaveToSent       bool
	DedupeSentToSelf string
	// NewestFirst: a conversation's messages are shown the most recent first
	// (zimbraPrefConversationOrder=dateDesc, the server's default), not the oldest.
	NewestFirst bool
	// DelegatedSave: where the copy goes of what the account sends for another, as a delegate
	// (zimbraPrefDelegatedSendSaveTarget): DelegatedSaveOwner…
	DelegatedSave string
	// SignatureBelow: in a reply or a forward, the signature goes below the text answered, not
	// above it (zimbraPrefMailSignatureStyle=internet; outlook, the server's default, above).
	SignatureBelow bool
	// How a reply and a forward include the message they answer (zimbraPrefReplyIncludeOriginalText,
	// zimbraPrefForwardIncludeOriginalText), as Classic reads them: see ReadQuoting. The account's
	// values only: an identity's own, deprecated since Zimbra 5, Classic does not read either.
	ReplyQuoting, ForwardQuoting Quoting
	// The automatic reply, for the reminder at login (ZmMailApp._checkVacationReplyEnabled): on
	// (zimbraPrefOutOfOfficeReplyEnabled), its period, whether the account wants the reminder
	// (zimbraPrefOutOfOfficeStatusAlertOnLogin, on unless set to FALSE), and whether the class of
	// service still offers the reply (zimbraFeatureOutOfOfficeReplyEnabled).
	AbsenceOn, AbsenceRemind, AbsenceOffered bool
	AbsenceFrom, AbsenceUntil                time.Time
	// QuotePrefix is what goes before each quoted row in plain text (zimbraPrefForwardReplyPrefixChar):
	// « > », or « | », the other choice Classic offers.
	QuotePrefix string
	// DirectionButtons: the composer offers the writing direction, left to right or right to left
	// (zimbraPrefShowComposeDirection), as Classic's does.
	DirectionButtons bool
	// The font HTML messages are written and sent in (zimbraPrefHtmlEditorDefaultFontFamily,
	// …FontSize, …FontColor), as the server gives it: empty when unset. ComposeRTL: they are
	// written right to left (zimbraPrefComposeDirection).
	FontFamily, FontSize, FontColor string
	ComposeRTL                      bool
	// AttachmentReminder: before a message leaves, the composer asks about a file its text
	// mentions but that it does not carry. Classic's « Alerte de pièce jointe » zimlet keeps it in
	// a user property, on unless set to false; disabling the zimlet in Classic's preferences
	// turns it off too.
	AttachmentReminder bool
	// Priority: the composer offers a high or low priority (zimbraFeatureMailPriorityEnabled), and
	// the list shows it, as in Classic.
	Priority bool
	// GroupCalendar: events invite participants (zimbraFeatureGroupCalendarEnabled); only then
	// does Classic offer a mail's sender and recipients to an event made from it.
	GroupCalendar bool
	// PublicSharing: a folder can be opened to the public (zimbraPublicSharingEnabled), and
	// ExternalSharing: to an address outside the server (zimbraExternalSharingEnabled). The front
	// offers and accepts either only when it is true.
	PublicSharing, ExternalSharing bool
}

// What opens once what was read leaves the list, by a deletion or a move, as Classic offers it
// (ZmSetting.DELETE_SELECT_*): the one below, the one above, or the one in the direction the
// reading went. Without one there, the other side.
const (
	SelectNext     = "next"
	SelectPrevious = "previous"
	SelectAdaptive = "adaptive"
)

// What becomes of the copy that comes back when one writes to oneself, as Classic offers it
// (zimbraPrefDedupeMessagesSentToSelf): both kept, the one received dropped when the account is in
// À or Cc, or always dropped.
const (
	DedupeNone     = "dedupeNone"
	DedupeOnToOrCc = "secondCopyifOnToOrCC"
	DedupeAll      = "dedupeAll"
)

// AbsenceReminderDue says whether the reminder is due at now, as Classic decides it: the reply
// on, the account wanting it, and now within its period, or no period at all. A reply the class
// of service no longer offers is recalled all the same: only its stop is left to the account.
func (i Info) AbsenceReminderDue(now time.Time) bool {
	switch {
	case !i.AbsenceOn || !i.AbsenceRemind && i.AbsenceOffered:
		return false
	case i.AbsenceFrom.IsZero():
		return true
	}
	return i.AbsenceFrom.Before(now) && now.Before(i.AbsenceUntil)
}

// Quoting is how a reply or a forward includes the message it answers, as Classic reads the
// preference (ZmMailApp.INC_MAP): what of it, quoted or not (Prefix: a <blockquote>, or a prefix
// before each row in plain text), under its headers or under a « … a écrit : » line.
type Quoting struct {
	What    string // QuoteNone, QuoteBody, QuoteSmart or QuoteAttach
	Prefix  bool
	Headers bool
}

// What a reply or a forward includes of the message it answers.
const (
	QuoteNone   = "none"   // nothing
	QuoteBody   = "body"   // its text
	QuoteSmart  = "smart"  // its text without what it quotes itself, Classic's « Inclure uniquement le dernier mail »
	QuoteAttach = "attach" // the message itself, attached
)

// quotingValues are the preference's values, as ZmMailApp.INC_MAP reads them. includeBody,
// deprecated since Zimbra 6, is read as includeBodyAndHeaders, as Classic does.
var quotingValues = map[string]Quoting{
	"includeNone":                      {What: QuoteNone},
	"includeAsAttachment":              {What: QuoteAttach},
	"includeBody":                      {What: QuoteBody, Headers: true},
	"includeBodyOnly":                  {What: QuoteBody},
	"includeBodyWithPrefix":            {What: QuoteBody, Prefix: true},
	"includeBodyAndHeaders":            {What: QuoteBody, Headers: true},
	"includeBodyAndHeadersWithPrefix":  {What: QuoteBody, Prefix: true, Headers: true},
	"includeSmart":                     {What: QuoteSmart},
	"includeSmartWithPrefix":           {What: QuoteSmart, Prefix: true},
	"includeSmartAndHeaders":           {What: QuoteSmart, Headers: true},
	"includeSmartAndHeadersWithPrefix": {What: QuoteSmart, Prefix: true, Headers: true},
}

// ReadQuoting reads a reply's preference. An unknown value, or none, is the server's default,
// includeBody: the text, under its headers.
func ReadQuoting(v string) Quoting {
	if q, ok := quotingValues[v]; ok {
		return q
	}
	return quotingValues["includeBodyAndHeaders"]
}

// ReadForwardQuoting reads a forward's preference: as an attachment, or else the text, as in
// Classic, which forwards inline whatever else the value says, its prefix and headers kept.
func ReadForwardQuoting(v string) Quoting {
	q := ReadQuoting(v)
	if q.What != QuoteAttach {
		q.What = QuoteBody
	}
	return q
}

// Value writes the preference back, as Classic does (ZmMailApp.INC_MAP_REV): the text under its
// headers, unquoted, is includeBodyAndHeaders; nothing and the attachment carry no option.
func (q Quoting) Value() string {
	switch q.What {
	case QuoteNone:
		return "includeNone"
	case QuoteAttach:
		return "includeAsAttachment"
	}
	name := "includeBody"
	if q.What == QuoteSmart {
		name = "includeSmart"
	}
	switch {
	case q.Headers && q.Prefix:
		return name + "AndHeadersWithPrefix"
	case q.Headers:
		return name + "AndHeaders"
	case q.Prefix:
		return name + "WithPrefix"
	case q.What == QuoteBody:
		return name + "Only"
	}
	return name
}

// ReadQuotePrefix reads zimbraPrefForwardReplyPrefixChar: « | », or the default « > ».
func ReadQuotePrefix(v string) string {
	if v == "|" {
		return "|"
	}
	return ">"
}

// Where the copy goes of what the account sends for another, as Classic offers it
// (zimbraPrefDelegatedSendSaveTarget): in the other's Envoyés, in its own, in both, or nowhere.
const (
	DelegatedSaveOwner  = "owner"
	DelegatedSaveSender = "sender"
	DelegatedSaveBoth   = "both"
	DelegatedSaveNone   = "none"
)

// ReadDelegatedSave reads the preference: an unknown value is the server's default, the other's.
func ReadDelegatedSave(v string) string {
	switch v {
	case DelegatedSaveSender, DelegatedSaveBoth, DelegatedSaveNone:
		return v
	}
	return DelegatedSaveOwner
}

// ReadDedupe reads the preference: an unknown value is the server's default, both kept.
func ReadDedupe(v string) string {
	switch v {
	case DedupeOnToOrCc, DedupeAll:
		return v
	}
	return DedupeNone
}

// ReadAfterDelete reads the preference: an unknown value is the server's default, the next one.
func ReadAfterDelete(v string) string {
	switch v {
	case SelectPrevious, SelectAdaptive:
		return v
	}
	return SelectNext
}

// ImagePolicy is how a message's remote images are shown: always, as the account may say
// (zimbraPrefDisplayExternalImages, off unless set), or for its trusted senders only
// (zimbraPrefMailTrustedSenderList).
type ImagePolicy struct {
	Always  bool
	Trusted []string
}

// Shows says whether a message's remote images show at once. In the junk folder, never: as in
// Classic, they wait for a click there, whoever sent them.
func (p ImagePolicy) Shows(m Message) bool {
	return m.FolderID != FolderSpam && (p.Always || IsTrusted(p.Trusted, m.Email))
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
	ID         string
	FolderID   string
	From       string
	Email      string
	Initials   string
	Subject    string
	Snippet    string
	Date       time.Time
	Count      int
	Unread     bool
	Flagged    bool
	HasAtt     bool
	Importance Importance // flags « ! » or « ? » (priorite.go)
	Tags       []Tag      // those placed on the conversation
}

// Message is a message of a thread. Collapsed, it has only enough to display its line (sender,
// date, snippet); Charge says that its body, recipients and attachments are there.
type Message struct {
	ID         string
	ConvID     string // its conversation, read with the whole message; Zimbra's is negative for a mail alone
	FolderID   string
	Subject    string
	MessageID  string // Message-ID header, to attach a reply to the thread
	ListID     string // what List-Id names, for a filter that follows a mailing list
	From       string
	Email      string
	Initials   string
	Snippet    string
	Date       time.Time
	Unread     bool
	Flagged    bool       // this message's own follow-up flag
	Importance Importance // flags « ! » or « ? » (priorite.go)
	Tags       []Tag      // this message's own labels, shown in the list by message
	Draft      bool
	Scheduled  time.Time // a draft the server sends at that time (autoSendTime); zero: it is not scheduled
	Charge     bool
	To         string
	Cc         string
	ReplyTo    Address   // Reply-To, failing that the sender
	ListTo     []Address // destinataires, tels quels
	ListCc     []Address
	ListBcc    []Address         // the blind copies the source gives, of a message of the account's own or of one that kept some
	Paragraphs []string          // plain-text body, one element per paragraph
	Quoted     []string          // plain text: the quoted part, collapsed on display
	Blocks     []Block           // plain text, in order: text, quotes (a reply stays under its quote), foot; empty: Paragraphs and Quoted
	HTML       string            // raw HTML body as the source gives it; never displayed without sanitization
	HTMLParts  []string          // part numbers of the HTML bodies, to read them as they were sent
	HTMLCut    bool              // HTML was read longer than the front keeps: it stops before its end
	HTMLUnread bool              // an HTML body to read as it was sent could not be: it is missing
	PersonaID  string            // the persona a draft was written under
	Inline     map[string]string // body images: Content-ID → part number
	Trusted    bool              // its images are displayed right away: trusted sender, or always (ImagePolicy)
	FromMe     bool              // the account sent it (flag s)
	// A draft's: what it answers (OriginType r) or forwards (w), by the message's identifier, and the Message-ID it answers. The
	// store gives them when it opens a draft alone, not in a list.
	Origin, OriginType, InReplyTo string
	ReceiptTo                     []Address      // where the sender asks a read receipt to go (Disposition-Notification-To)
	ReceiptDone                   bool           // the receipt went, or was declined: the server will not be asked again (\Notified)
	Receipt                       string         // what the reading pane does about it: see the web package
	Invitation                    *Event         // this message is an invitation
	CalendarFile                  bool           // it carries a calendar file the source could not read as an invitation: the file stays, and it says so
	Share                         *ShareReceived // this message announces a share that the server confirms
	Attachments                   []Attachment
	// UnofferedFiles counts the files of a message that is itself attached (Attached), which the core does not name by a number of
	// the carrying message: they are neither listed nor downloaded here. Only the core sets it; a message of Zimbra never has it.
	UnofferedFiles int
	// Attached are the messages attached to this one, as the reading shows them: the reading loads them
	// (AttachedMessage), never Message.
	Attached []Attached
}

// Thread is an open conversation: its header, then its messages from oldest to most recent.
type Thread struct {
	Conversation
	Messages []Message
}

// UnreadIn counts the thread's unread messages filed in a folder: what its counter loses once the
// conversation is read there.
func (f Thread) UnreadIn(folder string) int {
	n := 0
	for i := range f.Messages {
		if f.Messages[i].Unread && f.Messages[i].FolderID == folder {
			n++
		}
	}
	return n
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
	// What the part was shown as. A draft's parts are numbered anew at each write: its own
	// attachments are found again by these, the Content-ID being kept for body images only.
	Name, Size string
}

// InlineReuse is a body image of an existing message, carried along in the body: the HTML calls
// it by its Content-ID, which it keeps.
type InlineReuse struct {
	Reuse
	CID string
}

// InlineUpload is an image put in the body from the computer: an upload, which the message
// carries as a part of its own with this Content-ID. Like any upload, it is good only once.
type InlineUpload struct {
	Upload, CID string
}

// Compose is a message being written.
type Compose struct {
	ID          string // brouillon existant
	Token       string // unique per draft: a replayed send does not make two
	To, Cc, Bcc []Address
	Subject     string
	HTML        string
	Text        string
	Plain       bool   // plain text only: the message goes out without an HTML part
	Origin      string // message being replied to, or forwarded
	ReplyType   string // r: reply, w: forward
	InReplyTo   string // its Message-ID
	Attachments []string
	Reuses      []Reuse
	Inline      []InlineReuse  // body images of the forwarded message, called by cid: in HTML
	Images      []InlineUpload // images pasted or inserted in the body, called by cid: in HTML
	Documents   []string       // files of the Files module to attach
	Messages    []string       // whole messages to attach (message/rfc822): a forward as attachment
	Contacts    []string       // contacts of the account to attach, each as a vCard
	Send        time.Time      // scheduled send
	From        *Sender        // address other than the account's
	Me          string         // the account's address, named when it writes on behalf of another
	Receipt     bool           // ask the recipients for a read receipt
	Importance  Importance     // goes out as a flag (priorite.go)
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

// MarkReadNever: an opened conversation stays unread until marked (zimbraPrefMarkMsgRead -1).
const MarkReadNever = -1

// MarkReadMax is the longest delay before an opened conversation becomes read, in seconds.
const MarkReadMax = 3600

// FolderInbox is the inbox.
const FolderInbox = "2"

// InSent says whether the message stands in the Sent folder.
func (m Message) InSent() bool { return m.FolderID == FolderSent }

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

// maxItemName is the longest name the server takes for an item, in UTF-16 units, as Java counts
// (MailItem.MAX_NAME_LENGTH).
const maxItemName = 255

// itemNameReplacer makes a name from a mail or a computer one the server takes for a file: no « : »,
// « / », « " », tab or line break there. « Objet : texte » and « Objet: texte » read « Objet -
// texte »; « / » and « \ » become « _ », as NameFile has them; « " » becomes « ' ».
var itemNameReplacer = strings.NewReplacer(" : ", " - ", ": ", " - ", ":", "-", "/", "_", "\\", "_", "\"", "'", "\t", " ", "\r\n", " ", "\r", " ", "\n", " ")

// NameItem is a name the server takes for a file it stores (MailItem.validateItemName): the
// characters it refuses replaced (itemNameReplacer), control characters left out, no space at
// either end, neither « . » nor « .. », and 255 UTF-16 units at most: a longer one is cut before
// its extension, which it keeps. An attachment's name, a file's from a computer, are thus kept
// without the server refusing them.
func NameItem(n string) string {
	n = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\t' && r != '\r' && r != '\n' || r == '\uFFFE' || r == '\uFFFF' {
			return -1
		}
		return r
	}, strings.ToValidUTF8(n, ""))
	n = strings.TrimSpace(itemNameReplacer.Replace(n))
	if n == "" || n == "." || n == ".." {
		return "piece-jointe"
	}
	if utf16Len(n) <= maxItemName {
		return n
	}
	ext := path.Ext(n)
	if ext == n || utf16Len(ext) > 16 {
		ext = ""
	}
	// The base, rune by rune, as long as it fits beside the extension: once over the whole name.
	room, cut := maxItemName-utf16Len(ext), 0
	for i, r := range strings.TrimSuffix(n, ext) {
		if room -= utf16.RuneLen(r); room < 0 {
			break
		}
		cut = i + utf8.RuneLen(r)
	}
	// The first rune always fits (the extension takes 16 at most): the base is never empty.
	return strings.TrimSpace(n[:cut]) + ext
}

// utf16Len is a string's length as Java counts it.
func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// WaitState is where a WaitForChange loop stands.
type WaitState struct {
	Session  string // server session that collects the changes
	Agenda   bool   // the page shows the calendar: a source that can says when events change too (its own types, besides the mail's)
	Sequence int    // last change acknowledged
	// What the last wait brought besides the change itself: the unread messages that came in
	// (outside the junk, the trash, the sent and the drafts), and the inbox's unread count when it
	// moved (InboxKnown).
	Arrived     []Arrival
	InboxUnread int
	InboxKnown  bool
}

// Store is the source of an account's data.
type Store interface {
	Security
	McpSecrets
	FrontSettings
	ReadReceipts
	Notices
	ContactSettings
	SearchSettings
	ContactPhotos
	OtherClients
	Reminders
	Shares
	DistributionLists
	Personas
	Directory
	Calendar
	Tasks
	Files
	Archives
	Resources
	ExternalAccounts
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
	// AttachedMessage loads a message attached to msg, its message/rfc822 part, as Message loads a
	// message. Its parts keep their numbers in msg: they are read and downloaded from msg. A part
	// that is not a part number (ValidPart) is refused before any call; one that is absent, or not a
	// message, is ErrNotFound.
	AttachedMessage(ctx context.Context, msg, part string) (*Message, error)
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
	// ApplyRule runs a rule on messages of the account, given by identifier, and says how many it
	// changed.
	ApplyRule(ctx context.Context, set FilterSet, name string, ids []string) (int, error)
	// FolderMessages lists the messages of a folder by identifier, the most recent first, from a
	// position (empty: the start); it returns the position after the last one listed, empty when no
	// message follows. A position holds even when the messages listed have left the folder.
	FolderMessages(ctx context.Context, folderID, after string, limit int) ([]string, string, error)
	// FilterBatch is the most messages a rule is applied to at once (zimbraFilterBatchSize).
	FilterBatch(ctx context.Context) (int, error)
	// TrustedSenders lists the addresses and domains whose images are displayed right away.
	TrustedSenders(ctx context.Context) ([]string, error)
	// ImagePolicy reads, at once, whether remote images always show and the trusted senders.
	ImagePolicy(ctx context.Context) (ImagePolicy, error)
	// WriteDisplayImages sets ImagePolicy.Always.
	WriteDisplayImages(ctx context.Context, always bool) error
	AddTrustedSender(ctx context.Context, address string) error
	RemoveTrustedSender(ctx context.Context, address string) error
	// Absence reads the automatic reply, and WriteAbsence modifies it. StopAbsence only turns it
	// off, inside and outside the domain, what is left when the class of service no longer
	// offers it (Absence.Offered).
	Absence(ctx context.Context) (Absence, error)
	WriteAbsence(ctx context.Context, a Absence) error
	StopAbsence(ctx context.Context) error
	// WriteAbsenceReminder sets Absence.Remind.
	WriteAbsenceReminder(ctx context.Context, remind bool) error
	// WriteComposeFormat sets the format new messages are written in (Info.ComposeText).
	WriteComposeFormat(ctx context.Context, text bool) error
	// WriteAttachmentReminder turns the reminder of a forgotten attachment on or off
	// (Info.AttachmentReminder), for Classic too.
	WriteAttachmentReminder(ctx context.Context, on bool) error
	// Redirect sends a message again as it is, its sender kept, to other recipients (Classic's
	// « Rediriger », BounceMsg).
	Redirect(ctx context.Context, msgID string, to []Address) error
	// RemoveAttachments takes attachments out of a message, for good (Classic's « Supprimer » on
	// an attachment). The server may write the message anew: its identifier and its
	// conversation's are given back.
	RemoveAttachments(ctx context.Context, msgID string, parts []string) (msg, conv string, err error)
	// MarkReadDelay says when an opened conversation becomes read (zimbraPrefMarkMsgRead): 0 at
	// once, n seconds later if it is still open, MarkReadNever never. WriteMarkReadDelay sets it,
	// for Classic too.
	MarkReadDelay(ctx context.Context) (int, error)
	WriteMarkReadDelay(ctx context.Context, seconds int) error
	// CalendarPrefs reads Classic's calendar preferences: the view the calendar opens on, the
	// first day of the week, the working hours. WriteCalendarPrefs sets them, for Classic too.
	CalendarPrefs(ctx context.Context) (CalendarPrefs, error)
	WriteCalendarPrefs(ctx context.Context, p CalendarPrefs) error
	// SenderLists reads the senders blocked and allowed, with the server's limits
	// (GetWhiteBlackList). WriteSenderLists replaces both lists, for Classic too.
	SenderLists(ctx context.Context) (SenderLists, error)
	WriteSenderLists(ctx context.Context, blocked, allowed []string) error
	// Forwarding reads the automatic forwarding, whether the class of service offers it, its
	// bounds and the account's addresses. WriteForwarding sets it, for Classic too.
	Forwarding(ctx context.Context) (Forwarding, error)
	WriteForwarding(ctx context.Context, addresses []string, noLocalCopy bool) error
	// KeepLocalCopy keeps the messages here again, the forwarding address left as it is: what
	// the account may still write when its class of service no longer offers forwarding.
	KeepLocalCopy(ctx context.Context) error
	// Delegates lists who may send for the account (GetRights). GrantSend gives the rights a
	// Delegate names, RevokeSend takes them back (GrantRights, RevokeRights), for Classic too;
	// ErrNoSuchAccount when the server knows no one at the address.
	Delegates(ctx context.Context) ([]Delegate, error)
	GrantSend(ctx context.Context, d Delegate) error
	RevokeSend(ctx context.Context, d Delegate) error
	// CalendarRights reads the ACEs of RightsCalendar: who may see the account's free and busy
	// times, and invite it. WriteRights grants, then revokes, ACEs of those rights only;
	// ErrNoSuchAccount when one names no account nor list of the server.
	CalendarRights(ctx context.Context) ([]ACE, error)
	WriteRights(ctx context.Context, grant, revoke []ACE) error
	// ClientChoice reads which webmail the account opens after login, as last chosen on the login
	// page or by its link: ClientNew, ClientClassic, or "" when never chosen. WriteClientChoice
	// keeps it, for every device of the account.
	ClientChoice(ctx context.Context) (string, error)
	WriteClientChoice(ctx context.Context, choice string) error
	// Invitations reads the invitation preferences, with the mail's forwarding; WriteInvitations
	// writes AutoAdd, DeniedReply and ForwardTo, nothing else.
	Invitations(ctx context.Context) (Invitations, error)
	WriteInvitations(ctx context.Context, i Invitations) error
	// FolderOrder reads the order kept for a folder's list (Order, KeepsOrder): the usual one when
	// none is. WriteFolderOrder keeps one, for Classic too.
	FolderOrder(ctx context.Context, folderID string) (Order, error)
	WriteFolderOrder(ctx context.Context, folderID string, o Order) error
	// WriteByMessage sets how the list groups mail (Info.ByMessage).
	WriteByMessage(ctx context.Context, byMessage bool) error
	// WriteAfterDelete sets what opens after a deletion or a move (Info.AfterDelete).
	WriteAfterDelete(ctx context.Context, rule string) error
	// WriteSending sets Info.SaveToSent and Info.DedupeSentToSelf.
	WriteSending(ctx context.Context, saveToSent bool, dedupe string) error
	// WriteNewestFirst sets Info.NewestFirst.
	WriteNewestFirst(ctx context.Context, newest bool) error
	// WriteDelegatedSave sets Info.DelegatedSave.
	WriteDelegatedSave(ctx context.Context, target string) error
	// WriteSignatureBelow sets Info.SignatureBelow.
	WriteSignatureBelow(ctx context.Context, below bool) error
	// WriteQuoting sets Info.ReplyQuoting, ForwardQuoting and QuotePrefix together.
	WriteQuoting(ctx context.Context, reply, forward Quoting, prefix string) error
	// CreateFolder adds a folder under parent, of this view (empty for mail); MarkRead marks a
	// whole folder as read.
	CreateFolder(ctx context.Context, name, parent, view string) error
	MarkRead(ctx context.Context, folder string) error
	// SavedSearches lists the searches kept under a name, outside the trash, by name.
	SavedSearches(ctx context.Context) ([]SavedSearch, error)
	// SaveSearch keeps a search under a name, and gives its identifier. ErrExistsAlready if the name
	// is taken. RenameFolder renames it, ActFolder (FolderTrash) removes it, as a folder.
	SaveSearch(ctx context.Context, name, query string) (string, error)
	// ModifySearch gives a saved search a new query, its types and its order kept, as Classic's
	// properties of a search (ModifySearchFolder).
	ModifySearch(ctx context.Context, s SavedSearch, query string) error
	// RenameFolder changes a name; ActFolder applies an action to the whole folder.
	RenameFolder(ctx context.Context, id, name string) error
	ActFolder(ctx context.Context, id string, op OpFolder) error
	// MoveFolder files a folder, with all it contains, under parent: the root when empty. ErrExistsAlready
	// if a folder of that name is already there, ErrRefused if the server will not have it there.
	MoveFolder(ctx context.Context, id, parent string) error
	// CreateTag adds a label to the account. The next two take its identifier
	// in the sidebar; deleting it removes it from all its messages, which remain.
	CreateTag(ctx context.Context, name string) error
	RenameTag(ctx context.Context, id, name string) error
	DeleteTag(ctx context.Context, id string) error
	// ColorFolder gives a folder, of any module, or a label (its sidebar identifier) one of
	// ColorsClassic, or none (""): a free color it had is gone, as with Classic's menu.
	ColorFolder(ctx context.Context, id, color string) error
	// Original opens the message as it was received, headers included.
	Original(ctx context.Context, msg string) (*AttachmentBlob, error)
}

// PlainAbsence is what a source whose automatic reply is a message and its dates says of itself (the core's VacationResponse): no
// other message for the outside, no appointment in the calendar, no reminder to keep. The pages offer only what it has.
type PlainAbsence interface {
	PlainAbsence() bool
}

// Absence is the automatic reply. Null dates: no limit.
type Absence struct {
	Active   bool
	Message  string
	From, To time.Time // To is the last day: the server answers until its end
	// Hours: From and To are the very moments the reply starts and stops, Classic's absence that
	// is not « Toute la journée »; otherwise they are days.
	Hours bool
	// Outside is what senders outside the account's domain receive, Classic's four choices:
	// OutsideSame the same message, OutsideAll or OutsideUnknown OutsideMessage (to all of them, or
	// to those not in the address book), OutsideNone nothing.
	Outside        string
	OutsideMessage string
	// Calendar: the absence blocks the calendar with an all-day appointment « Absent du bureau »,
	// shown as away, or as busy when Busy.
	Calendar, Busy bool
	// Offered: the class of service offers the automatic reply (zimbraFeatureOutOfOfficeReplyEnabled);
	// false when it says no, or cannot be read.
	Offered bool
	// HTML: the formatted body the source has, when it has one besides the text (the core's htmlBody, written by another client). Saving
	// writes the text alone.
	HTML string
	// Remind: the reminder at login (zimbraPrefOutOfOfficeStatusAlertOnLogin), on unless set to FALSE.
	Remind bool
}

// Set says whether a reply is set to go: to the domain (Active), or to the outside with its own
// message (zimbraPrefOutOfOfficeExternalReplyEnabled).
func (a Absence) Set() bool {
	return a.Active || a.Outside == OutsideAll || a.Outside == OutsideUnknown
}

// What senders outside the domain receive during an absence (Absence.Outside).
const (
	OutsideSame    = ""
	OutsideAll     = "tous"
	OutsideUnknown = "inconnus"
	OutsideNone    = "aucun"
)

// AbsenceTitle is the title of the appointment that blocks the calendar, Classic's
// (ZmMsg.outOfOffice).
var AbsenceTitle = i18n.Mark("Out of office")

// AbsenceEvent is that appointment: all day, from the first day to the last.
func (a Absence) AbsenceEvent(l *i18n.Lang) Event {
	fb := "O"
	if a.Busy {
		fb = "B"
	}
	if a.Hours {
		return Event{Title: l.T(AbsenceTitle), Start: a.From, End: a.To, Availability: fb, Description: a.Message}
	}
	end := time.Date(a.To.Year(), a.To.Month(), a.To.Day()+1, 0, 0, 0, 0, a.To.Location())
	return Event{Title: l.T(AbsenceTitle), Start: a.From, End: end, WholeDay: true, Availability: fb, Description: a.Message}
}

// Ends is the moment the reply stops: To itself with Hours, otherwise the end of its day where To
// is given, as Classic writes it (23:59:59). Zero when there is no end.
func (a Absence) Ends() time.Time {
	if a.To.IsZero() || a.Hours {
		return a.To
	}
	return time.Date(a.To.Year(), a.To.Month(), a.To.Day(), 23, 59, 59, 0, a.To.Location())
}

// BlocksCalendar: the absence has its appointment, which needs both dates.
func (a Absence) BlocksCalendar() bool {
	return a.Active && a.Calendar && !a.From.IsZero() && !a.To.IsZero()
}

type freshFoldersKey struct{}

// WithFreshFolders asks the source to read its folders again for the first call of this context that lists them, whatever it kept of an earlier
// read: a page that is rare, and that people open just after making a folder elsewhere (the form of a rule), has them whole. A source that keeps
// no such cache ignores it. Only the first listing reads again: the others of the request take what it read.
func WithFreshFolders(ctx context.Context) context.Context {
	on := new(atomic.Bool)
	on.Store(true)
	return context.WithValue(ctx, freshFoldersKey{}, on)
}

// FreshFolders says, once, whether the context asked for a fresh read of the folders.
func FreshFolders(ctx context.Context) bool {
	on, _ := ctx.Value(freshFoldersKey{}).(*atomic.Bool)
	return on != nil && on.Swap(false)
}
