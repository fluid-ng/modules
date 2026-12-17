// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// Store is a Zimbra account seen through the SOAP API. It keeps nothing per user: the session token
// arrives with each context (mail.WithToken), and a single Store serves all the accounts.
type Store struct {
	c       *Client
	zones   zoneCache                // each session's time zone, for a little while (agenda.go)
	locales localeCache              // each session's language, for a little while (langue.go)
	reading perSession[readingPrefs] // what the reading pane asks at each conversation (redaction.go)
	shared  perSession[string]       // the shared folders a search of the account adds (reglages_recherche.go)
}

// New returns a Store that queries Zimbra through this client.
func New(c *Client) *Store { return &Store{c: c} }

const nsMail = "urn:zimbraMail"

// Zimbra system folders (fixed identifiers, internal names in English).
const (
	idRoot          = "1"
	idInbox         = "2"
	idTrash         = "3"
	idSpam          = "4"
	idSent          = "5"
	idDrafts        = "6"
	firstIDPersonal = 256 // below: system folders
)

// nameArchives is the folder where « Archiver » files conversations; Zimbra has none, it is created
// at the root on first use.
const nameArchives = "Archives"

func (s *Store) call(ctx context.Context, name string, body, out any) error {
	return s.c.Call(ctx, mail.Token(ctx), name, body, out)
}

// Login opens a session (AuthRequest) and returns the token.
func (s *Store) Login(ctx context.Context, account, password string, device mail.Device) (string, error) {
	request := map[string]any{
		"_jsns":    "urn:zimbraAccount",
		"account":  map[string]any{"by": "name", "_content": account},
		"password": content{password},
	}
	if device.Token != "" {
		request["deviceId"] = content{device.ID}
		request["trustedToken"] = content{device.Token}
	}
	answer, err := s.auth(ctx, request)
	if errors.Is(err, mail.ErrSession) {
		return "", mail.ErrCredentials
	}
	return answer.session(), err
}

// LoginCode is the second step: the token of the first one, and the code. verifyAccount has the
// server check that the token belongs to this account. ErrCredentials means the code was wrong,
// and ErrSession that the token no longer serves, or was not given for this step.
func (s *Store) LoginCode(ctx context.Context, account, provisional, code string, trust bool) (string, mail.Device, error) {
	if err := stepToken(provisional, usageSecondFactor); err != nil {
		return "", mail.Device{}, err
	}
	request := map[string]any{
		"_jsns":         "urn:zimbraAccount",
		"account":       map[string]any{"by": "name", "_content": account},
		"authToken":     map[string]any{"_content": provisional, "verifyAccount": true},
		"twoFactorCode": content{code},
	}
	if trust {
		request["deviceTrusted"] = true
		request["generateDeviceId"] = true
	}
	answer, err := s.auth(ctx, request)
	if err != nil {
		return "", mail.Device{}, err
	}
	return answer.session(), answer.device(), nil
}

type authAnswer struct {
	AuthToken     json.RawMessage `json:"authToken"`
	TwoFactor     json.RawMessage `json:"twoFactorAuthRequired"`
	CanTrust      json.RawMessage `json:"trustedDevicesEnabled"`
	TrustedToken  json.RawMessage `json:"trustedToken"`
	DeviceID      json.RawMessage `json:"deviceId"`
	TrustLifetime json.RawMessage `json:"trustLifetime"`
	Reset         json.RawMessage `json:"resetPassword"`
	Lifetime      json.RawMessage `json:"lifetime"`
}

func (a authAnswer) session() string { return valueOf(a.AuthToken) }

func (a authAnswer) device() mail.Device {
	lifetime, _ := strconv.ParseInt(valueOf(a.TrustLifetime), 10, 64)
	return mail.Device{ID: valueOf(a.DeviceID), Token: valueOf(a.TrustedToken), Lifetime: time.Duration(lifetime) * time.Millisecond}
}

func (s *Store) auth(ctx context.Context, request map[string]any) (authAnswer, error) {
	var answer authAnswer
	if err := authFault(s.c.Call(ctx, "", "Auth", request, &answer)); err != nil {
		return authAnswer{}, err
	}
	if answer.session() == "" {
		return authAnswer{}, errors.New("zimbra: AuthResponse without a token")
	}
	// Zimbra 10 answers a password to change with a token that only changes it (Auth.needResetPassword):
	// it opens no session, and every other request refuses it (account.RESET_PASSWORD).
	if valueOf(answer.Reset) == "true" {
		lifetime, _ := strconv.ParseInt(valueOf(answer.Lifetime), 10, 64)
		return authAnswer{}, &mail.PasswordReset{Token: answer.session(), Lifetime: time.Duration(lifetime) * time.Millisecond}
	}
	// The token that comes with this flag opens no session either.
	if valueOf(answer.TwoFactor) == "true" {
		return authAnswer{}, &mail.SecondFactor{Token: answer.session(), CanTrust: valueOf(answer.CanTrust) == "true"}
	}
	return answer, nil
}

// authFault names what the login pages tell apart. The rest of ErrSession stays as it is: for a
// code, it means the token of the first step no longer serves.
func authFault(err error) error {
	var fault *Fault
	if errors.As(err, &fault) {
		switch fault.Code {
		case "account.AUTH_FAILED", "account.TWO_FACTOR_AUTH_FAILED":
			return mail.ErrCredentials
		case "account.CHANGE_PASSWORD":
			return mail.ErrPasswordExpired
		case "account.TWO_FACTOR_SETUP_REQUIRED":
			return mail.ErrTwoFactorSetup
		}
	}
	return err
}

// TokenExpiry reads the term Zimbra wrote in a token it gave, in milliseconds (exp). The front
// cannot check the HMAC, and need not: it reads only the token it has just been given, to seal it
// until then.
func (s *Store) TokenExpiry(token string) (time.Time, bool) {
	exp, ok := tokenField(token, "exp")
	if !ok {
		return time.Time{}, false
	}
	ms, err := strconv.ParseInt(exp, 10, 64)
	return time.UnixMilli(ms), err == nil && ms > 0
}

// TokenAccount reads the account Zimbra wrote in a token it gave (id, its zimbraId). The front
// reads it only from a token it sealed itself.
func (s *Store) TokenAccount(token string) (string, bool) {
	id, ok := tokenField(token, "id")
	return id, ok && id != ""
}

// The usage Zimbra writes in the token of a step not yet finished (field u). The browser keeps
// this token in a cookie from one page to the next. The front hands it back only to the step it
// was given for: a token of any other usage, a session included, ends the request.
const (
	usageSecondFactor  = "tfa"  // the code after the password (Usage.TWO_FACTOR_AUTH)
	usageEnrolment     = "etfa" // the first code of an activation (Usage.ENABLE_TWO_FACTOR_AUTH)
	usagePasswordReset = "rp"   // the password to change at login (Usage.RESET_PASSWORD)
)

// stepToken checks that a token the browser hands back was given for this step. The field is
// under the server's signature: a token altered to pass here is refused there.
func stepToken(token, usage string) error {
	// A token without the field, or unreadable, reads as no usage: no step has that one.
	if u, _ := tokenField(token, "u"); u != usage {
		return i18n.Errorf("%w (token that is not this step's)", mail.ErrSession)
	}
	return nil
}

// tokenField reads one field of a token: <key>_<hmac>_<data in hexadecimal>, the data being
// name=length:value; pairs (BlobMetaData).
func tokenField(token, field string) (string, bool) {
	parts := strings.Split(token, "_")
	if len(parts) != 3 || len(parts[2]) > 4096 {
		return "", false
	}
	data, err := hex.DecodeString(parts[2])
	if err != nil {
		return "", false
	}
	for rest := string(data); rest != ""; {
		name, after, ok := strings.Cut(rest, "=")
		size, value, ok2 := strings.Cut(after, ":")
		n, err := strconv.Atoi(size)
		if !ok || !ok2 || err != nil || n < 0 || n > len(value) {
			return "", false
		}
		if name == field {
			return value[:n], true
		}
		rest = strings.TrimPrefix(value[n:], ";")
	}
	return "", false
}

// Logout invalidates the token on the server side (EndSessionRequest with logoff). An already
// expired token is not an error.
func (s *Store) Logout(ctx context.Context, token string) error {
	// What was kept for this token goes with it: a seal still holds it until its term.
	s.zones.forget(token)
	s.locales.forget(token)
	s.reading.forget(token)
	err := s.c.Call(ctx, token, "EndSession", map[string]any{"_jsns": "urn:zimbraAccount", "logoff": true}, nil)
	if errors.Is(err, mail.ErrSession) {
		return nil
	}
	return err
}

// --- Folders and labels ---

type folderZ struct {
	ID     string    `json:"id"`
	Name   string    `json:"name"`
	View   string    `json:"view"`
	Unread int       `json:"u"`
	N      whole     `json:"n"` // messages, subfolders apart
	Folder []folderZ `json:"folder"`
	Link   []folderZ `json:"link"` // shares mounted here
	F      string    `json:"f"`
	Color  int       `json:"color"`
	RGB    string    `json:"rgb"`
	URL    string    `json:"url"` // a subscribed folder's address

	// On a mounted share.
	Owner  string `json:"owner"`
	ZID    string `json:"zid"`
	RID    whole  `json:"rid"`
	Perm   string `json:"perm"`   // account's rights, with tr=1
	Broken flag   `json:"broken"` // JSON boolean: an integer would make the whole read fail
}

type tagZ struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Color  int    `json:"color"`
	RGB    string `json:"rgb"`
	Unread int    `json:"u"`
}

func (s *Store) tree(ctx context.Context) (*folderZ, error) {
	var rep struct {
		Folder []folderZ `json:"folder"`
	}
	// Every view, and no mounted share followed: a mail folder made without a view (zmmailbox cf
	// without -V) is in no GetFolder by view, and Classic shows it in the mail, as the front does.
	if err := s.call(ctx, "GetFolder", map[string]any{"_jsns": nsMail}, &rep); err != nil {
		return nil, err
	}
	if len(rep.Folder) == 0 {
		return nil, errors.New("zimbra: GetFolderResponse without a root")
	}
	return &rep.Folder[0], nil
}

// mailMounted gives the mail tree with its mounted shares followed (tr), for their subfolders,
// counters and rights, read from their owner: a second request, only when root holds a mounted mail
// share.
func (s *Store) mailMounted(ctx context.Context, root *folderZ) (*folderZ, error) {
	if !hasMailLink(root) {
		return root, nil
	}
	var rep struct {
		Folder []folderZ `json:"folder"`
	}
	if err := s.call(ctx, "GetFolder", map[string]any{"_jsns": nsMail, "view": "message", "tr": 1}, &rep); err != nil {
		return nil, err
	}
	if len(rep.Folder) == 0 {
		return nil, errors.New("zimbra: GetFolderResponse without a root")
	}
	return &rep.Folder[0], nil
}

func hasMailLink(d *folderZ) bool {
	return slices.ContainsFunc(d.Link, func(l folderZ) bool { return isMailItem(&l) }) ||
		slices.ContainsFunc(d.Folder, func(f folderZ) bool { return hasMailLink(&f) })
}

func (s *Store) tags(ctx context.Context) ([]tagZ, error) {
	var rep struct {
		Tag []tagZ `json:"tag"`
	}
	err := s.call(ctx, "GetTag", map[string]any{"_jsns": nsMail}, &rep)
	return rep.Tag, err
}

// chosenArchive is the folder the account chose to archive into (mail.ArchiveFolderChosen), while it
// is a personal mail folder outside the trash and Indésirables; else nil, and « Archives » serves.
func chosenArchive(ctx context.Context, root *folderZ) *folderZ {
	id := mail.ArchiveFolderChosen(ctx)
	if id == "" {
		return nil
	}
	var find func(d *folderZ) *folderZ
	find = func(d *folderZ) *folderZ {
		for i := range d.Folder {
			c := &d.Folder[i]
			if c.ID == idTrash || c.ID == idSpam {
				continue
			}
			if c.ID == id && isPersonal(c) {
				return c
			}
			if f := find(c); f != nil {
				return f
			}
		}
		return nil
	}
	return find(root)
}

// archives looks for the archive folder at the root.
func archives(root *folderZ) *folderZ {
	for i := range root.Folder {
		if d := &root.Folder[i]; isMailItem(d) && (strings.EqualFold(d.Name, nameArchives) || strings.EqualFold(d.Name, "Archive")) {
			return d
		}
	}
	return nil
}

func isPersonal(d *folderZ) bool {
	n, err := strconv.Atoi(d.ID)
	return err == nil && n >= firstIDPersonal && isMailItem(d)
}

// idRemote: a folder in another account, « account identifier:folder identifier ».
var idRemote = regexp.MustCompile(`^[0-9a-fA-F-]{36}:\d+$`)

// isMailItem tells whether a folder or a share is read as mail.
func isMailItem(d *folderZ) bool {
	return d.View == "" || d.View == "message" || d.View == "conversation"
}

// sharesMounted adds the shares filed under a folder, and what they contain. A whole shared
// mailbox thus arrives with all its folders.
func sharesMounted(out []mail.Folder, d *folderZ, mailItem func(*folderZ) bool) []mail.Folder {
	var below func(e *folderZ, owner, rights string, prof int)
	below = func(e *folderZ, owner, rights string, prof int) {
		children := append([]folderZ(nil), e.Folder...)
		sort.SliceStable(children, func(i, j int) bool { return mail.Fold(children[i].Name) < mail.Fold(children[j].Name) })
		for i := range children {
			f := &children[i]
			if !mailItem(f) {
				continue
			}
			out = append(out, mail.Folder{ID: f.ID, Name: f.Name, Short: f.Name, Icon: "folder", Unread: f.Unread, Depth: prof,
				Share: true, Owner: owner, Rights: rights})
			below(f, owner, rights, prof+1)
		}
	}
	links := append([]folderZ(nil), d.Link...)
	sort.SliceStable(links, func(i, j int) bool { return mail.Fold(links[i].Name) < mail.Fold(links[j].Name) })
	for i := range links {
		l := &links[i]
		if bool(l.Broken) || !mailItem(l) {
			continue // the owner took back their share, or it is not mail
		}
		out = append(out, mail.Folder{ID: l.ID, Name: l.Name, Short: l.Name, Icon: "user", Unread: l.Unread,
			Share: true, Link: true, Owner: l.Owner, Rights: l.Perm, Remote: l.ZID + ":" + strconv.Itoa(int(l.RID))})
		below(l, l.Owner, l.Perm, 1)
	}
	for i := range d.Folder {
		out = sharesMounted(out, &d.Folder[i], mailItem)
	}
	return out
}

// Folders returns, in the sidebar's order: the system folders, the personal folders
// (flattened tree, Depth for the indent), then the labels.
func (s *Store) Folders(ctx context.Context) ([]mail.Folder, error) {
	root, err := s.tree(ctx)
	if err != nil {
		return nil, err
	}
	tags, err := s.tags(ctx)
	if err != nil {
		return nil, err
	}
	system := map[string]*folderZ{}
	for i := range root.Folder {
		system[root.Folder[i].ID] = &root.Folder[i]
	}
	unreadCounts := func(id string) int {
		if d := system[id]; d != nil {
			return d.Unread
		}
		return 0
	}
	l := i18n.From(ctx)
	out := []mail.Folder{
		{ID: idInbox, Name: l.T("Inbox"), Icon: "inbox", Unread: unreadCounts(idInbox)},
		{ID: "flag", Name: l.T("Flagged"), Icon: "flag"},
		{ID: idDrafts, Name: l.T("Drafts"), Icon: "draft"},
		{ID: idSent, Name: l.T("Sent"), Icon: "sent"},
	}
	// The archive folder takes the place of Archives among the system's; a folder chosen instead
	// stays where it is among the personal ones, with its subfolders, and takes its icon.
	arch, chosen := archives(root), chosenArchive(ctx, root)
	switch {
	case chosen != nil && (arch == nil || chosen.ID != arch.ID):
		arch = nil
	case arch != nil:
		out = append(out, mail.Folder{ID: arch.ID, Name: l.T("Archives"), Icon: "archive", Unread: arch.Unread})
	default:
		out = append(out, mail.Folder{ID: "archive", Name: l.T("Archives"), Icon: "archive"})
	}
	out = append(out,
		mail.Folder{ID: idSpam, Name: l.T("Junk"), Icon: "junk", Unread: unreadCounts(idSpam)},
		mail.Folder{ID: idTrash, Name: l.T("Trash"), Icon: "trash"})

	for i := range out {
		if d := system[out[i].ID]; d != nil {
			out[i].Path = "/" + d.Name
			out[i].Count = int(d.N)
		}
	}

	// Personal folders: those at the root, and those filed under a system folder
	// (« Boîte de réception / Clients »), sorted by name at each level.
	names := map[string]string{idInbox: l.T("Inbox"), idSent: l.T("Sent"), idDrafts: l.T("Drafts"),
		idSpam: l.T("Junk"), idTrash: l.T("Trash")}
	var walk func(d *folderZ, prefix, path string, prof int, trash bool)
	walk = func(d *folderZ, prefix, path string, prof int, trash bool) {
		children := append([]folderZ(nil), d.Folder...)
		sort.SliceStable(children, func(i, j int) bool { return mail.Fold(children[i].Name) < mail.Fold(children[j].Name) })
		for i := range children {
			e := &children[i]
			if !isPersonal(e) || (arch != nil && e.ID == arch.ID) {
				if p, ok := names[e.ID]; ok && prof == 0 {
					walk(e, p+" / ", path+"/"+e.Name, 0, e.ID == idTrash)
				}
				continue
			}
			icon := "folder"
			if chosen != nil && e.ID == chosen.ID {
				icon = "archive"
			}
			out = append(out, mail.Folder{ID: e.ID, Name: prefix + e.Name, Short: e.Name, Path: path + "/" + e.Name, Icon: icon, Unread: e.Unread, Count: int(e.N), Depth: prof, Trash: trash})
			walk(e, "", path+"/"+e.Name, prof+1, trash)
		}
	}
	walk(root, "", "", 0, false)
	mounted, err := s.mailMounted(ctx, root)
	if err != nil {
		return nil, err
	}
	out = sharesMounted(out, mounted, isMailItem)
	colorFolders(out, root, mounted)

	sort.SliceStable(tags, func(i, j int) bool { return mail.Fold(tags[i].Name) < mail.Fold(tags[j].Name) })
	for _, t := range tags {
		c, rgb := tint(t.Color, t.RGB, tagColorDefault)
		out = append(out, mail.Folder{ID: "t-" + t.ID, Name: t.Name, Icon: "tag", Color: c, RGB: rgb, Unread: t.Unread, IsTag: true})
	}
	return out, nil
}

// colorFolders gives each folder of l the color the server keeps for it, found by its identifier in
// these trees: system folders and shares included. A folder without one has none.
func colorFolders(l []mail.Folder, trees ...*folderZ) {
	byID := map[string]*folderZ{}
	var walk func(d *folderZ)
	walk = func(d *folderZ) {
		byID[d.ID] = d
		for i := range d.Folder {
			walk(&d.Folder[i])
		}
		for i := range d.Link {
			walk(&d.Link[i])
		}
	}
	for _, t := range trees {
		if t != nil {
			walk(t)
		}
	}
	for i := range l {
		if d := byID[l[i].ID]; d != nil {
			l[i].Color, l[i].RGB = tint(d.Color, d.RGB, "")
		}
	}
}

// colorsClassic are Classic's colors, by its numbers and in its order (ZmOrganizer.C_BLUE = 1 to
// C_ORANGE = 9); 0 is « none ».
var colorsClassic = [...]string{"", "bleu", "cyan", "vert", "violet", "rouge", "jaune", "rose", "gris", "orange"}

// What 0 means, as Classic registers each kind (ZmZimbraMail, ZmCalendarApp): a label is orange, a
// calendar blue; a folder has none.
const (
	tagColorDefault      = "orange"
	calendarColorDefault = "bleu"
)

// colorOf names a color by its number: 0 or out of range, the kind's default.
func colorOf(index int, byDefault string) string {
	if index < 1 || index >= len(colorsClassic) {
		return byDefault
	}
	return colorsClassic[index]
}

var rgbValid = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// tint reads a color as the server gives it: its palette name, and its rgb when it is a free one,
// in the form #rrggbb only. A free color also takes the closest palette color, for what can only
// show a palette color: an event's block in the grid.
func tint(index int, rgb, byDefault string) (name, free string) {
	if !rgbValid.MatchString(rgb) {
		return colorOf(index, byDefault), ""
	}
	return nearest(rgb), strings.ToLower(rgb)
}

// nearest gives the palette color closest to an rgb one, by its hue; a grey without hue is « gris ».
func nearest(rgb string) string {
	v, _ := strconv.ParseUint(rgb[1:], 16, 32)
	r, g, b := float64(v>>16&0xff)/255, float64(v>>8&0xff)/255, float64(v&0xff)/255
	mx, mn := max(r, g, b), min(r, g, b)
	if mx-mn < 0.12 {
		return "gris"
	}
	var h float64
	switch mx {
	case r:
		h = 60 * (g - b) / (mx - mn)
	case g:
		h = 60*(b-r)/(mx-mn) + 120
	default:
		h = 60*(r-g)/(mx-mn) + 240
	}
	if h < 0 {
		h += 360
	}
	switch {
	case h < 15 || h >= 345:
		return "rouge"
	case h < 40:
		return "orange"
	case h < 70:
		return "jaune"
	case h < 165:
		return "vert"
	case h < 200:
		return "cyan"
	case h < 255:
		return "bleu"
	case h < 290:
		return "violet"
	}
	return "rose"
}

// --- Conversations ---

type addressZ struct {
	A string `json:"a"` // adresse
	P string `json:"p"` // nom complet
	D string `json:"d"` // nom court
	T string `json:"t"` // f sender, t recipient, c copy…
}

type convZ struct {
	ID string     `json:"id"`
	N  whole      `json:"n"`
	U  whole      `json:"u"`
	F  string     `json:"f"`
	TN string     `json:"tn"`
	D  whole      `json:"d"`
	Su string     `json:"su"`
	Fr string     `json:"fr"`
	E  []addressZ `json:"e"`
	M  []msgZ     `json:"m"`
}

func name(a addressZ) string {
	switch {
	case a.P != "":
		return a.P
	case a.D != "":
		return a.D
	}
	return a.A
}

func initials(a addressZ) string { return mail.Initials(a.P, a.A) }

// senders summarizes the authors of a conversation, like an inbox: the names of the first three,
// without duplicates.
func senders(e []addressZ) (names, email, ini string) {
	var l []string
	seen := map[string]bool{}
	for _, a := range e {
		if a.T != "f" || seen[a.A] {
			continue
		}
		seen[a.A] = true
		if email == "" {
			email, ini = a.A, initials(a)
		}
		if len(l) < 3 {
			l = append(l, name(a))
		}
	}
	return strings.Join(l, ", "), email, ini
}

func (c convZ) toMail(l *i18n.Lang, folderID string, colors map[string]mail.Tag) mail.Conversation {
	if folderID == "" && len(c.M) > 0 {
		folderID = c.M[0].L
	}
	from, email, ini := senders(c.E)
	subject := c.Su
	if subject == "" {
		subject = l.T("(no subject)")
	}
	return mail.Conversation{
		ID: c.ID, FolderID: folderID, From: from, Email: email, Initials: ini,
		Subject: subject, Snippet: mail.Excerpt(c.Fr), Date: time.UnixMilli(int64(c.D)), Count: int(c.N),
		Unread:     c.U > 0 || strings.Contains(c.F, "u"),
		Flagged:    strings.Contains(c.F, "f"),
		HasAtt:     strings.Contains(c.F, "a"),
		Importance: mail.ImportanceOfFlags(c.F),
		Tags:       tagsOf(c.TN, colors),
	}
}

// tagsOf reads the list of label names of a conversation.
func tagsOf(tn string, colors map[string]mail.Tag) []mail.Tag {
	var out []mail.Tag
	for _, n := range namesTags(tn) {
		t, ok := colors[n]
		if !ok {
			t.Color = tagColorDefault // a label the account does not list, as an owner's in a share
		}
		t.Name = n
		out = append(out, t)
	}
	return out
}

// namesTags splits tn on its commas. A comma in a name arrives escaped, « \\, ».
func namesTags(tn string) []string {
	var out []string
	var n strings.Builder
	for i := 0; i < len(tn); i++ {
		switch {
		case tn[i] == '\\' && i+1 < len(tn):
			i++
			n.WriteByte(tn[i])
		case tn[i] == ',':
			if n.Len() > 0 {
				out = append(out, n.String())
			}
			n.Reset()
		default:
			n.WriteByte(tn[i])
		}
	}
	if n.Len() > 0 {
		out = append(out, n.String())
	}
	return out
}

// tagReader reads labels from tn, asking GetTag at most once, and only for a tn that has some.
type tagReader struct {
	s      *Store
	colors map[string]mail.Tag
}

func (r *tagReader) read(ctx context.Context, tn string) ([]mail.Tag, error) {
	if tn == "" {
		return nil, nil
	}
	if r.colors == nil {
		colors, _, err := r.s.colorsTags(ctx)
		if err != nil {
			return nil, err
		}
		r.colors = colors
	}
	return tagsOf(tn, r.colors), nil
}

func (s *Store) colorsTags(ctx context.Context) (map[string]mail.Tag, []tagZ, error) {
	tags, err := s.tags(ctx)
	if err != nil {
		return nil, nil, err
	}
	m := map[string]mail.Tag{}
	for _, t := range tags {
		c, rgb := tint(t.Color, t.RGB, tagColorDefault)
		m[t.Name] = mail.Tag{Name: t.Name, Color: c, RGB: rgb}
	}
	return m, tags, nil
}

// quotationMarks puts a value in quotes for Zimbra's search syntax, as its grammar reads them
// (index/query/parser Parser.jj, QUOTED_TERM, and QueryParser.toString): « \" » is a quote, the only
// escape there is; any other backslash is itself, and no backslash escapes another. So only the
// quotes are escaped: a backslash goes as it is. A value that ends with one reads as such only if no
// quote follows it in the query (the lexer takes the longest term): the front puts such a value
// last, a contact's words, or nowhere, a label's name never holding one (Tag.validateItemName).
func quotationMarks(v string) string {
	return `"` + strings.ReplaceAll(v, `"`, `\"`) + `"`
}

func (s *Store) search(ctx context.Context, query, folderID string, offset, limit int, colors map[string]mail.Tag) ([]mail.Conversation, error) {
	var rep struct {
		C []convZ `json:"c"`
		M []msgZ  `json:"m"`
	}
	types := "conversation"
	if mail.ByMessage(ctx) {
		types = "message"
	}
	order := mail.OrderOf(ctx)
	ask := func(order mail.Order) error {
		return s.call(ctx, "Search", map[string]any{
			"_jsns": nsMail, "types": types, "sortBy": string(order),
			"offset": offset, "limit": limit, "query": query,
		}, &rep)
	}
	err := ask(order)
	var f *Fault
	// An order the server refuses for this list leaves the usual one: the list stays readable.
	if errors.As(err, &f) && f.Code != "mail.QUERY_PARSE_ERROR" && !order.Usual() && !errors.Is(err, mail.ErrSession) {
		slog.Warn("order refused", "order", order, "code", f.Code)
		err = ask(mail.OrderUsual)
	}
	if errors.As(err, &f) && f.Code == "mail.QUERY_PARSE_ERROR" {
		return nil, nil // query being typed (open quote…): no result, no error
	}
	if err != nil {
		return nil, err
	}
	out := make([]mail.Conversation, 0, len(rep.C)+len(rep.M))
	for _, c := range rep.C {
		out = append(out, c.toMail(i18n.From(ctx), folderID, colors))
	}
	for _, m := range rep.M {
		out = append(out, rowOf(i18n.From(ctx), m, folderID, colors))
	}
	return out, nil
}

// rowOf is a message's row in the list by message: a conversation of one, under the message's
// identifier. Found by a search, its folder is the server's own word, as for a conversation's row:
// in a share, its owner's folder after its owner's account. Cut to its number, it would name one of
// the account's folders (its inbox, for the owner's), which an undo would then put it in.
func rowOf(l *i18n.Lang, m msgZ, folderID string, colors map[string]mail.Tag) mail.Conversation {
	if folderID == "" {
		folderID = m.L
	}
	from, email, ini := senders(m.E)
	subject := m.Su
	if subject == "" {
		subject = l.T("(no subject)")
	}
	return mail.Conversation{ID: m.ID, FolderID: folderID, From: from, Email: email, Initials: ini,
		Subject: subject, Snippet: mail.Excerpt(m.Fr), Date: time.UnixMilli(int64(m.D)), Count: 1,
		Unread: strings.Contains(m.F, "u"), Flagged: strings.Contains(m.F, "f"), HasAtt: strings.Contains(m.F, "a"),
		Importance: mail.ImportanceOfFlags(m.F), Tags: tagsOf(m.TN, colors)}
}

// List returns the conversations of a folder (or of a label, or of follow-ups), the most recent
// first.
func (s *Store) List(ctx context.Context, folderID string, f mail.Filter, offset, limit int) ([]mail.Conversation, error) {
	colors, tags, err := s.colorsTags(ctx)
	if err != nil {
		return nil, err
	}
	var query string
	switch {
	case folderID == "flag":
		query = "is:flagged"
	case folderID == "archive":
		root, err := s.tree(ctx)
		if err != nil {
			return nil, err
		}
		a := cmp.Or(chosenArchive(ctx, root), archives(root))
		if a == nil {
			return nil, nil // no archive folder yet: nothing archived
		}
		query = "inid:" + a.ID
	case strings.HasPrefix(folderID, "t-"):
		for _, t := range tags {
			if "t-"+t.ID == folderID {
				query = "tag:" + quotationMarks(t.Name)
			}
		}
		if query == "" {
			return nil, mail.ErrNotFound
		}
	default:
		// The identifier ends up in a query: nothing but an identifier gets in.
		if _, err := strconv.Atoi(folderID); err == nil {
			query = "inid:" + folderID
		} else if idRemote.MatchString(folderID) {
			query = "inid:" + quotationMarks(folderID)
		} else {
			return nil, mail.ErrNotFound
		}
	}
	switch f {
	case mail.UnreadOnly:
		query += " is:unread"
	case mail.WithAttachment:
		query += " has:attachment"
	}
	return s.search(ctx, query, folderID, offset, limit, colors)
}

// operators translates the front's search syntax (in French, or in English: Zimbra's own words, which
// the dates and sizes still go through) into Zimbra's; what is not recognized
// passes unchanged, so Zimbra's syntax remains usable. A whole word (a:pj, est:…) is recognized
// without its accents: est:répondu is est:repondu. The states are those of Classic's search filter
// (ZmParsedQuery.IS_VALUES).
var operators = []struct{ from, to string }{
	{"a:pj", "has:attachment"},
	{"est:nonlu", "is:unread"},
	{"est:lu", "is:read"},
	{"est:suivi", "is:flagged"},
	{"est:nonsuivi", "is:unflagged"},
	{"est:repondu", "is:replied"},
	{"est:nonrepondu", "is:unreplied"},
	{"est:transfere", "is:forwarded"},
	{"est:nontransfere", "is:unforwarded"},
	{"est:envoye", "is:sent"},
	{"est:recu", "is:received"},
	{"est:brouillon", "is:draft"},
	{"est:invitation", "is:invite"},
	{"de:", "from:"},
	{"à:", "to:"},
	{"a:", "to:"},
	{"objet:", "subject:"},
	{"dans:", "in:"},
	{"etiquette:", "tag:"},
	{"étiquette:", "tag:"},
	{"avant:", "before:"},
	{"après:", "after:"},
	{"apres:", "after:"},
	{"taille:", "size:"},
	{"size:", "size:"},
	{"before:", "before:"},
	{"after:", "after:"},
	{"pj:", "attachment:"},
}

// attachmentKinds are the kinds of attachment the front names, in the server's words
// (AttachmentQuery: word, excel and ppt take the Office Open XML types too). Another value is
// taken as a MIME type. An archive has two types, as Classic searches it (ZmAttachmentSearchFilter).
var attachmentKinds = map[string]string{
	"pdf": "attachment:pdf", "word": "attachment:word", "excel": "attachment:excel",
	"powerpoint": "attachment:ppt", "ppt": "attachment:ppt",
	"image": "attachment:image", "images": "attachment:image", "texte": "attachment:text",
	"zip":     "(attachment:application/zip OR attachment:application/x-zip-compressed)",
	"archive": "(attachment:application/zip OR attachment:application/x-zip-compressed)",
	"mail":    "attachment:message/rfc822", "invitation": "attachment:text/calendar",
	"audio": "attachment:audio", "video": "attachment:video",
}

// sizeTerm turns taille:>2Mo into larger:2097152, taille:<500Ko into smaller:512000: in bytes,
// since the server takes no decimal.
func sizeTerm(v string) (string, bool) {
	n, smaller, ok := mail.ReadSize(v)
	if !ok {
		return "", false
	}
	if smaller {
		return "smaller:" + strconv.FormatInt(n, 10), true
	}
	return "larger:" + strconv.FormatInt(n, 10), true
}

// translate turns a front query into a Zimbra query. Dates go out in milliseconds: it is the only
// form that does not depend on the account's language.
// A quoted value stays one word (mail.QueryWords): what it holds is text, never an operator.
func translate(q string) string {
	words := mail.QueryWords(q)
	negated := false // the word after NOT, or after a minus standing alone, is excluded as one after a minus
	for i, m := range words {
		if low := strings.ToLower(m); low == "not" || low == "-" {
			negated = true
			continue
		}
		words[i], negated = translateWord(m, negated), false
	}
	return strings.Join(words, " ")
}

// translateWord translates one word; the minuses before it, which exclude, stay before it. They are
// counted, not peeled one call at a time: a word of a million minuses would exhaust the stack.
// negated tells that the word is excluded by what came before it (NOT).
func translateWord(m string, negated bool) string {
	minus := 0
	for len(m) > 1 && m[0] == '-' {
		m, minus = m[1:], minus+1
	}
	t := translateTerm(m)
	// A plain word gets a star, so that "agricol" finds "agricole" (the server finds whole words of its index).
	// A word excluded keeps its meaning, and the parentheses around a word stay around it.
	if minus == 0 && !negated && t == m {
		core := strings.TrimRight(strings.TrimLeft(m, "("), ")")
		if mail.Prefixable(core) {
			i := strings.Index(m, core)
			t = m[:i+len(core)] + "*" + m[i+len(core):]
		}
	}
	return strings.Repeat("-", minus) + t
}

// translateTerm translates a word without its minuses.
func translateTerm(m string) string {
	bottom, folded := strings.ToLower(m), mail.Fold(m)
	for _, o := range operators {
		if !strings.HasSuffix(o.from, ":") {
			if folded == o.from {
				return o.to
			}
			continue
		}
		if !strings.HasPrefix(bottom, o.from) || len(m) == len(o.from) {
			continue
		}
		value := m[len(o.from):]
		switch o.to {
		case "before:", "after:":
			if t, ok := mail.ReadDate(value, time.Now()); ok {
				value = strconv.FormatInt(t.UnixMilli(), 10)
			}
		case "size:":
			if term, ok := sizeTerm(value); ok {
				return term
			}
		case "attachment:":
			if term, ok := attachmentKinds[mail.Fold(value)]; ok {
				return term
			}
		}
		return o.to + value
	}
	return m
}

// Search searches the whole account. The server leaves out the trash and Indésirables unless the
// account asks for them (mail.SearchPrefs); the front adds the shared folders when it asks for
// them, as Classic does.
func (s *Store) Search(ctx context.Context, query string, limit int) ([]mail.Conversation, error) {
	colors, _, err := s.colorsTags(ctx)
	if err != nil {
		return nil, err
	}
	q := translate(query)
	if strings.TrimSpace(q) == "" {
		return nil, nil
	}
	for again := true; ; again = false {
		hint, err := s.sharedHint(ctx)
		if err != nil {
			return nil, err
		}
		if hint == "" {
			return s.search(ctx, q, "", 0, limit, colors)
		}
		out, err := s.search(ctx, "("+q+") ("+hint+")", "", 0, limit, colors)
		var f *Fault
		refused := errors.Is(err, mail.ErrNotFound) || errors.Is(err, mail.ErrRefused) || errors.As(err, &f) && !errors.Is(err, mail.ErrSession)
		if !again || !refused {
			return out, err
		}
		// A share removed or taken back within the minute the folders are kept: once more, as they
		// are now.
		s.shared.forget(mail.Token(ctx))
	}
}

// --- Lecture ---

type partZ struct {
	Part     string  `json:"part"`
	CT       string  `json:"ct"`
	S        whole   `json:"s"`
	CD       string  `json:"cd"`
	Filename string  `json:"filename"`
	CI       string  `json:"ci"`
	Body     flag    `json:"body"`
	Content  string  `json:"content"`
	MP       []partZ `json:"mp"`
}

// flag accepts the three forms a boolean takes in Zimbra's JSON: true, 1, "1".
type flag bool

func (d *flag) UnmarshalJSON(b []byte) error {
	v := strings.Trim(string(b), `"`)
	*d = v == "true" || v == "1"
	return nil
}

// whole accepts the two forms a number takes in Zimbra's JSON: 1730000000000 and
// "1730000000000". On a real server, GetConv thus sends the date of its messages as a string.
type whole int64

func (e *whole) UnmarshalJSON(b []byte) error {
	v := strings.Trim(string(b), `"`)
	if v == "" || v == "null" {
		return nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return fmt.Errorf("zimbra: unreadable number: %s", b)
	}
	*e = whole(n)
	return nil
}

type msgZ struct {
	ID    string          `json:"id"`
	CID   string          `json:"cid"` // its conversation; negative for a mail alone in one
	TN    string          `json:"tn"`
	L     string          `json:"l"`
	D     whole           `json:"d"`
	SD    whole           `json:"sd"`           // its Date header; the only date of an attached message
	Auto  whole           `json:"autoSendTime"` // when the server sends a scheduled draft, in milliseconds
	F     string          `json:"f"`
	Su    string          `json:"su"`
	Fr    string          `json:"fr"`
	Mid   string          `json:"mid"`
	Idnt  string          `json:"idnt"`
	E     []addressZ      `json:"e"`
	MP    []partZ         `json:"mp"`
	Inv   []invZ          `json:"inv"`
	Attrs map[string]any  `json:"_attrs"` // the headers asked for by name
	Shr   json.RawMessage `json:"shr"`    // share notice: read separately, it must never get in the way of reading
}

func folderLocal(id string) string {
	return id[strings.LastIndexByte(id, ':')+1:]
}

// visibles removes from a thread what is in the trash or in junk. Seen from one of those two
// folders, it is the opposite: only what it contains is displayed. A thread never stays empty.
func visibles(ms []msgZ, folderID string) []msgZ {
	var out []msgZ
	for _, m := range ms {
		l := folderLocal(m.L) // in a share, « zid:3 »
		discarded := l == idTrash || l == idSpam
		if folderID == idTrash || folderID == idSpam {
			discarded = l != folderID
		}
		if !discarded {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return ms
	}
	return out
}

// summary gives what GetConv says about each message: enough to display its collapsed row.
func summary(m msgZ) mail.Message {
	from, email, ini := senders(m.E)
	return mail.Message{ID: m.ID, FolderID: m.L, Subject: m.Su, MessageID: m.Mid, From: from, Email: email, Initials: ini, Snippet: mail.Excerpt(m.Fr),
		Date: time.UnixMilli(int64(m.D)), Unread: strings.Contains(m.F, "u"), Flagged: strings.Contains(m.F, "f"),
		Draft: m.L == idDrafts || strings.Contains(m.F, "d"), FromMe: strings.Contains(m.F, "s"), ReceiptDone: strings.Contains(m.F, "n"),
		Importance: mail.ImportanceOfFlags(m.F)}
}

// messageAlone opens a message as a thread of one, for the list by message: its labels and its
// flag are its own.
func (s *Store) messageAlone(ctx context.Context, id, folderID string) (*mail.Thread, error) {
	m, err := s.Message(ctx, id)
	if err != nil {
		return nil, err
	}
	if folderID == "" {
		folderID = folderLocal(m.FolderID)
	}
	subject := m.Subject
	if subject == "" {
		subject = i18n.From(ctx).T("(no subject)")
	}
	c := mail.Conversation{ID: m.ID, FolderID: folderID, From: m.From, Email: m.Email, Initials: m.Initials,
		Subject: subject, Snippet: m.Snippet, Date: m.Date, Count: 1, Unread: m.Unread, Flagged: m.Flagged,
		HasAtt: len(m.Attachments) > 0, Tags: m.Tags}
	return &mail.Thread{Conversation: c, Messages: []mail.Message{*m}}, nil
}

// Thread opens a conversation. GetConv gives its structure (messages from oldest to most recent,
// without their body), then GetMsg loads those that open from the start: GetConv does not know «
// neuter », and a long thread costs only what is displayed of it. In the list by message, it opens
// the message alone. Its open messages show their body (mail.WithBody).
func (s *Store) Thread(ctx context.Context, id, folderID string) (*mail.Thread, error) {
	ctx = mail.WithBody(ctx)
	if mail.ByMessage(ctx) {
		return s.messageAlone(ctx, id, folderID)
	}
	var rc struct {
		C []convZ `json:"c"`
	}
	if err := s.call(ctx, "GetConv", map[string]any{"_jsns": nsMail, "c": map[string]any{"id": id}}, &rc); err != nil {
		return nil, err
	}
	if len(rc.C) == 0 || len(rc.C[0].M) == 0 {
		return nil, mail.ErrNotFound
	}
	conv := rc.C[0]
	var colors map[string]mail.Tag
	if conv.TN != "" {
		var err error
		if colors, _, err = s.colorsTags(ctx); err != nil {
			return nil, err
		}
	}
	ms := visibles(conv.M, folderID)
	thread := &mail.Thread{Conversation: conv.toMail(i18n.From(ctx), folderID, colors), Messages: make([]mail.Message, len(ms))}
	for i, m := range ms {
		thread.Messages[i] = summary(m)
	}
	if err := s.load(ctx, thread.Messages, mail.ToUnfold(thread.Messages)); err != nil {
		return nil, err
	}
	return thread, nil
}

// parallel limits the GetMsg launched together for one thread.
const parallel = 4

// load replaces with the full message those at the given positions.
func (s *Store) load(ctx context.Context, ms []mail.Message, positions []int) error {
	failures := make([]error, len(positions))
	places := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	for n, i := range positions {
		wg.Go(func() {
			places <- struct{}{}
			defer func() { <-places }()
			m, err := s.Message(ctx, ms[i].ID)
			if err != nil {
				failures[n] = err
				return
			}
			ms[i] = *m
		})
	}
	wg.Wait()
	return errors.Join(failures...)
}

// addresses lists the names of a type of recipients (t, c…).
func addresses(e []addressZ, t string) string {
	var l []string
	for _, a := range e {
		if a.T == t {
			l = append(l, name(a))
		}
	}
	return strings.Join(l, ", ")
}

const headerListID = "List-Id"

// listIDOf reads what a List-Id header names: « Lettre <lettre.exemple.fr> » gives what is between
// the brackets. Without brackets the header names nothing a filter could rely on.
func listIDOf(attrs map[string]any) string {
	v := attrs[headerListID]
	if l, ok := v.([]any); ok && len(l) > 0 {
		v = l[0] // a repeated header comes back as a list
	}
	s, _ := v.(string)
	_, after, ok := strings.Cut(s, "<")
	id, _, closed := strings.Cut(after, ">")
	if !ok || !closed {
		return ""
	}
	return strings.TrimSpace(id)
}

// Message loads a message. The HTML body is requested without « neuter »: remote images arrive
// intact and it is the front's cleaning that removes them as long as the user has not asked for
// them (otherwise the « afficher les images » button could render nothing).
func (s *Store) Message(ctx context.Context, id string) (*mail.Message, error) {
	var rm struct {
		M []msgZ `json:"m"`
	}
	err := s.call(ctx, "GetMsg", map[string]any{"_jsns": nsMail,
		"m": map[string]any{"id": id, "html": 1, "neuter": 0, "needExp": 1, "header": []map[string]string{{"n": headerListID}}}}, &rm)
	if err != nil {
		return nil, err
	}
	if len(rm.M) == 0 {
		return nil, mail.ErrNotFound
	}
	msg := rm.M[0]
	out := summary(msg)
	out.Charge = true
	if out.Draft && msg.Auto > 0 {
		out.Scheduled = time.UnixMilli(int64(msg.Auto))
	}
	if msg.TN != "" {
		colors, _, err := s.colorsTags(ctx)
		if err != nil {
			return nil, err
		}
		out.Tags = tagsOf(msg.TN, colors)
	}
	out.ListID = listIDOf(msg.Attrs)
	out.ConvID = msg.CID
	if len(msg.Inv) > 0 && len(msg.Inv[0].Comp) > 0 {
		c := &msg.Inv[0].Comp[0]
		inv := c.toEvent(id, s.Timezone(ctx))
		inv.Response = s.accountResponse(ctx, c.Item, inv)
		out.Invitation = &inv
	}
	out.Share = s.shareAnnouncement(ctx, msg)
	out.To, out.Cc = addresses(msg.E, "t"), addresses(msg.E, "c")
	for _, e := range msg.E {
		a := mail.Address{Name: e.P, Email: e.A}
		switch e.T {
		case "t":
			out.ListTo = append(out.ListTo, a)
		case "c":
			out.ListCc = append(out.ListCc, a)
		case "n": // Disposition-Notification-To; absent when the server reads it for someone else
			out.ReceiptTo = append(out.ReceiptTo, a)
		case "r":
			out.ReplyTo = a
		case "f":
			if out.ReplyTo.Email == "" {
				out.ReplyTo = a
			}
		}
	}
	if err := s.readParts(ctx, id, msg, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// readParts reads the parts of msg into out: its attachments, its images shown in the body, its HTML
// or text body. carrier is the message they are read from: msg itself, or the one that carries msg
// attached, where its parts keep their numbers.
func (s *Store) readParts(ctx context.Context, carrier string, msg msgZ, out *mail.Message) error {
	type inline struct {
		cid string
		a   mail.Attachment
	}
	// An HTML body without content while its part has a size, to read as it was sent: its place in html.
	type unread struct {
		at   int
		part string
	}
	var html, htmlParts, text []string
	var images []inline
	var unreads []unread
	var walk func(p []partZ)
	walk = func(p []partZ) {
		for _, x := range p {
			ct := strings.ToLower(x.CT)
			switch {
			// An attached message is one attachment, whatever its disposition, as in Classic. Its own
			// parts carry no body flag, so walking into them would lose it: the mail would look empty.
			case ct == "message/rfc822":
				out.Attachments = append(out.Attachments, attachment(i18n.From(ctx), x, ct))
			case len(x.MP) > 0:
				walk(x.MP)
			case bool(x.Body) && ct == "text/html":
				if x.Content == "" && x.S > 0 && x.Part != "" {
					unreads = append(unreads, unread{len(html), x.Part})
				}
				html = append(html, x.Content)
				out.PersonaID = msg.Idnt
				if x.Part != "" {
					htmlParts = append(htmlParts, x.Part)
				}
			case bool(x.Body):
				text = append(text, x.Content)
			// Only an image can be shown in the body; a PDF that the HTML calls by cid stays a file.
			case x.CD != "attachment" && x.CI != "" && strings.HasPrefix(ct, "image/"):
				images = append(images, inline{strings.Trim(x.CI, "<>"), attachment(i18n.From(ctx), x, ct)})
			// Everything else that is neither body nor text is a file, whatever its disposition: Apple
			// Mail sends a PDF dropped into the text as « inline; filename=… », without Content-ID, and
			// Zimbra counts it (the paper clip of the list). An unnamed text part is the other
			// alternative of the body, or an invitation, read elsewhere.
			case x.CD == "attachment" || x.Filename != "" || x.CI != "" || !strings.HasPrefix(ct, "text/"):
				out.Attachments = append(out.Attachments, attachment(i18n.From(ctx), x, ct))
			}
		}
	}
	walk(msg.MP)
	// A body that comes without its content while its part has a size is read as it was sent, when the
	// body is shown or quoted: otherwise the message would have neither HTML nor text. It stays raw, as
	// HTML always does here. A read that fails leaves the body missing, and said missing: the
	// conversation still opens. An ended session or a request given up are told as such.
	if mail.ReadsBody(ctx) {
		for _, u := range unreads {
			body, cut, err := s.sentHTML(ctx, carrier, u.part)
			switch {
			case err == nil:
				html[u.at] = body
				out.HTMLCut = out.HTMLCut || cut
			case errors.Is(err, mail.ErrSession) || ctx.Err() != nil:
				return err
			default:
				out.HTMLUnread = true
			}
		}
	}
	if len(html) > 0 {
		out.HTML = strings.Join(html, "\n<hr>\n")
		if len(htmlParts) == len(html) {
			out.HTMLParts = htmlParts
		}
	}
	// An image that the body does not call would be lost: it is an attachment like any other. The
	// body writes the @ of a Content-ID as &#64;: the references are compared decoded.
	called := mail.CalledCIDs(out.HTML)
	for _, i := range images {
		if called[i.cid] {
			if out.Inline == nil {
				out.Inline = map[string]string{}
			}
			out.Inline[i.cid] = i.a.Part
		} else {
			out.Attachments = append(out.Attachments, i.a)
		}
	}
	if len(html) == 0 {
		out.Paragraphs, out.Quoted = mail.Split(strings.Join(text, "\n\n"))
		out.Blocks = mail.TextBlocks(strings.Join(text, "\n\n"))
	}
	return nil
}

// AttachedMessage loads the message attached to msg as its message/rfc822 part part. GetMsg reads it
// in place: its parts keep their numbers in msg, and its date is that of its Date header. A part that
// is no message, or an attached message Zimbra cannot read, comes back as a message without any
// header: none is found. An attached message is only shown: what the message read does, an
// invitation to answer, a share to accept, labels, a list, it does not. Its excerpt is the carrier's,
// so it has none.
func (s *Store) AttachedMessage(ctx context.Context, msg, part string) (*mail.Message, error) {
	if !mail.ValidPart(part) {
		return nil, mail.ErrNotFound
	}
	var rm struct {
		M []msgZ `json:"m"`
	}
	err := s.call(ctx, "GetMsg", map[string]any{"_jsns": nsMail,
		"m": map[string]any{"id": msg, "part": part, "html": 1, "neuter": 0, "needExp": 1}}, &rm)
	if err != nil {
		return nil, err
	}
	if len(rm.M) == 0 {
		return nil, mail.ErrNotFound
	}
	m := rm.M[0]
	if len(m.E) == 0 && m.Su == "" && m.Mid == "" && m.SD == 0 {
		return nil, mail.ErrNotFound
	}
	from, email, ini := senders(m.E)
	out := mail.Message{ID: msg, Subject: m.Su, MessageID: m.Mid, From: from, Email: email, Initials: ini, Charge: true,
		To: addresses(m.E, "t"), Cc: addresses(m.E, "c")}
	if m.SD != 0 {
		out.Date = time.UnixMilli(int64(m.SD))
	}
	if err := s.readParts(ctx, msg, m, &out); err != nil {
		return nil, err
	}
	out.PersonaID = ""
	return &out, nil
}

func attachment(l *i18n.Lang, x partZ, ct string) mail.Attachment {
	name := x.Filename
	if name == "" {
		name = "piece-jointe"
	}
	if ct == "message/rfc822" {
		name = emlName(name)
	}
	return mail.Attachment{Name: name, Size: mail.SizeIn(l, int64(x.S)), Ext: extension(name, ct), Part: x.Part, Type: ct}
}

// emlName ends an attached message's name in .eml, so that a mail client opens it. GetMsg names a
// message that has no file name after its subject, which may hold a dot: "Facture 2026.pdf" is no
// PDF. The download of the same part is called "unknown".
func emlName(name string) string {
	if strings.HasSuffix(strings.ToLower(name), ".eml") {
		return name
	}
	return name + ".eml"
}

// AttachmentBlob opens an attachment.
func (s *Store) AttachmentBlob(ctx context.Context, msg, part string) (*mail.AttachmentBlob, error) {
	p, err := s.c.Download(ctx, mail.Token(ctx), msg, part)
	if err != nil {
		return nil, err
	}
	if ct, _, _ := mime.ParseMediaType(p.Type); ct == "message/rfc822" {
		p.Name = s.attachedMessageName(ctx, msg, part, p.Name)
	}
	return p, nil
}

// attachedMessageName names a download as the list does. Zimbra calls "unknown" a part whose headers
// name nothing, while the list shows the subject GetMsg gave it. The name is read again from the
// server and never taken from the URL, where a link in a mail could choose it.
func (s *Store) attachedMessageName(ctx context.Context, msg, part, name string) string {
	if name == "unknown" {
		if m, err := s.Message(ctx, msg); err == nil {
			for _, a := range m.Attachments {
				if a.Part == part {
					return a.Name
				}
			}
		}
	}
	return emlName(name)
}

// WaitForChange blocks until the mailbox changes or Zimbra releases the wait.
func (s *Store) WaitForChange(ctx context.Context, state *mail.WaitState) (bool, error) {
	return s.c.WaitForChange(ctx, mail.Token(ctx), state)
}

// FolderRights asks the server, which answers for the authenticated account. The request is not
// proxied: for an owner on another server it fails, and so does anything the server refuses. Both
// mean the rights are unknown, which callers read as no right to write.
func (s *Store) FolderRights(ctx context.Context, id string) (string, error) {
	var rep struct {
		Folder []struct {
			Perm string `json:"perm"`
		} `json:"folder"`
	}
	err := s.call(ctx, "GetEffectiveFolderPerms", map[string]any{"_jsns": nsMail, "folder": map[string]any{"l": id}}, &rep)
	var fault *Fault
	if errors.As(err, &fault) {
		return "", mail.ErrRefused
	}
	if err != nil {
		return "", err
	}
	if len(rep.Folder) == 0 {
		return "", mail.ErrNotFound
	}
	return rep.Folder[0].Perm, nil
}

// Info reads the space used, the quota and the composing preferences. GetInfo is heavy: only
// these sections are requested.
func (s *Store) Info(ctx context.Context) (mail.Info, error) {
	var rep struct {
		Used  whole `json:"used"`
		Attrs struct {
			Attrs struct {
				Quota    whole  `json:"zimbraMailQuota"`
				Editing  string `json:"zimbraFeatureDocumentEditingEnabled"`
				Priority string `json:"zimbraFeatureMailPriorityEnabled"`
				Group    string `json:"zimbraFeatureGroupCalendarEnabled"`
				Away     string `json:"zimbraFeatureOutOfOfficeReplyEnabled"`
				Public   string `json:"zimbraPublicSharingEnabled"`
				External string `json:"zimbraExternalSharingEnabled"`
			} `json:"_attrs"`
		} `json:"attrs"`
		Prefs struct {
			Attrs struct {
				Format   string     `json:"zimbraPrefComposeFormat"`
				Original string     `json:"zimbraPrefForwardReplyInOriginalFormat"`
				GroupBy  string     `json:"zimbraPrefGroupMailBy"`
				After    string     `json:"zimbraPrefMailSelectAfterDelete"`
				ToSent   string     `json:"zimbraPrefSaveToSent"`
				Dedupe   string     `json:"zimbraPrefDedupeMessagesSentToSelf"`
				Order    string     `json:"zimbraPrefConversationOrder"`
				Delegate string     `json:"zimbraPrefDelegatedSendSaveTarget"`
				SigStyle string     `json:"zimbraPrefMailSignatureStyle"`
				Reply    string     `json:"zimbraPrefReplyIncludeOriginalText"`
				Forward  string     `json:"zimbraPrefForwardIncludeOriginalText"`
				Prefix   string     `json:"zimbraPrefForwardReplyPrefixChar"`
				Away     string     `json:"zimbraPrefOutOfOfficeReplyEnabled"`
				AwayFrom string     `json:"zimbraPrefOutOfOfficeFromDate"`
				AwayTo   string     `json:"zimbraPrefOutOfOfficeUntilDate"`
				Remind   string     `json:"zimbraPrefOutOfOfficeStatusAlertOnLogin"`
				Dir      string     `json:"zimbraPrefShowComposeDirection"`
				Family   string     `json:"zimbraPrefHtmlEditorDefaultFontFamily"`
				Size     string     `json:"zimbraPrefHtmlEditorDefaultFontSize"`
				Color    string     `json:"zimbraPrefHtmlEditorDefaultFontColor"`
				Writing  string     `json:"zimbraPrefComposeDirection"`
				Disabled valuesPref `json:"zimbraPrefDisabledZimlets"`
			} `json:"_attrs"`
		} `json:"prefs"`
		Props zimletProps `json:"props"`
	}
	err := s.call(ctx, "GetInfo", map[string]any{"_jsns": "urn:zimbraAccount", "sections": "mbox,attrs,prefs,props", "rights": ""}, &rep)
	if err != nil {
		return mail.Info{}, err
	}
	awayFrom, _ := time.Parse(dateLDAP, rep.Prefs.Attrs.AwayFrom)
	awayTo, _ := time.Parse(dateLDAP, rep.Prefs.Attrs.AwayTo)
	return mail.Info{Used: int64(rep.Used), Quota: int64(rep.Attrs.Attrs.Quota),
		AbsenceOn: strings.EqualFold(rep.Prefs.Attrs.Away, "TRUE"), AbsenceRemind: !strings.EqualFold(rep.Prefs.Attrs.Remind, "FALSE"),
		AbsenceOffered: strings.EqualFold(rep.Attrs.Attrs.Away, "TRUE"),
		AbsenceFrom:    awayFrom, AbsenceUntil: awayTo,
		EditingDocuments:      strings.EqualFold(rep.Attrs.Attrs.Editing, "TRUE"),
		ComposeText:           strings.EqualFold(rep.Prefs.Attrs.Format, "text"),
		ReplyInOriginalFormat: strings.EqualFold(rep.Prefs.Attrs.Original, "TRUE"),
		ByMessage:             strings.EqualFold(rep.Prefs.Attrs.GroupBy, "message"),
		AfterDelete:           mail.ReadAfterDelete(rep.Prefs.Attrs.After),
		SaveToSent:            !strings.EqualFold(rep.Prefs.Attrs.ToSent, "FALSE"),
		DedupeSentToSelf:      mail.ReadDedupe(rep.Prefs.Attrs.Dedupe),
		NewestFirst:           !strings.EqualFold(rep.Prefs.Attrs.Order, "dateAsc"),
		DelegatedSave:         mail.ReadDelegatedSave(rep.Prefs.Attrs.Delegate),
		SignatureBelow:        strings.EqualFold(rep.Prefs.Attrs.SigStyle, "internet"),
		ReplyQuoting:          mail.ReadQuoting(rep.Prefs.Attrs.Reply),
		ForwardQuoting:        mail.ReadForwardQuoting(rep.Prefs.Attrs.Forward),
		QuotePrefix:           mail.ReadQuotePrefix(rep.Prefs.Attrs.Prefix),
		DirectionButtons:      strings.EqualFold(rep.Prefs.Attrs.Dir, "TRUE"),
		FontFamily:            rep.Prefs.Attrs.Family,
		FontSize:              rep.Prefs.Attrs.Size,
		FontColor:             rep.Prefs.Attrs.Color,
		ComposeRTL:            strings.EqualFold(rep.Prefs.Attrs.Writing, "RTL"),
		AttachmentReminder:    attachmentReminder(rep.Props, rep.Prefs.Attrs.Disabled),
		Priority:              strings.EqualFold(rep.Attrs.Attrs.Priority, "TRUE"),
		GroupCalendar:         strings.EqualFold(rep.Attrs.Attrs.Group, "TRUE"),
		PublicSharing:         strings.EqualFold(rep.Attrs.Attrs.Public, "TRUE"),
		ExternalSharing:       strings.EqualFold(rep.Attrs.Attrs.External, "TRUE")}, nil
}

// WriteByMessage sets how mail is grouped in the list, for Classic too (zimbraPrefGroupMailBy).
func (s *Store) WriteByMessage(ctx context.Context, byMessage bool) error {
	by := "conversation"
	if byMessage {
		by = "message"
	}
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": map[string]string{
		"zimbraPrefGroupMailBy": by}}, nil)
}

// WriteAfterDelete sets what opens after a deletion or a move, for Classic too
// (zimbraPrefMailSelectAfterDelete).
func (s *Store) WriteAfterDelete(ctx context.Context, rule string) error {
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": map[string]string{
		"zimbraPrefMailSelectAfterDelete": mail.ReadAfterDelete(rule)}}, nil)
}

// WriteSending sets the copy in Envoyés and the copies sent to oneself, for Classic too.
func (s *Store) WriteSending(ctx context.Context, saveToSent bool, dedupe string) error {
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": map[string]string{
		"zimbraPrefSaveToSent": map[bool]string{true: "TRUE", false: "FALSE"}[saveToSent], "zimbraPrefDedupeMessagesSentToSelf": mail.ReadDedupe(dedupe)}}, nil)
}

// WriteNewestFirst sets the order of a conversation's messages, for Classic too
// (zimbraPrefConversationOrder).
func (s *Store) WriteNewestFirst(ctx context.Context, newest bool) error {
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": map[string]string{
		"zimbraPrefConversationOrder": map[bool]string{true: "dateDesc", false: "dateAsc"}[newest]}}, nil)
}

// WriteDelegatedSave sets where the copy goes of what is sent for another, for Classic too.
func (s *Store) WriteDelegatedSave(ctx context.Context, target string) error {
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": map[string]string{
		"zimbraPrefDelegatedSendSaveTarget": mail.ReadDelegatedSave(target)}}, nil)
}

// WriteQuoting sets how a reply and a forward include the message they answer, and the prefix of
// a quoted row in plain text, for Classic too, in one ModifyPrefs.
func (s *Store) WriteQuoting(ctx context.Context, reply, forward mail.Quoting, prefix string) error {
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": map[string]string{
		"zimbraPrefReplyIncludeOriginalText": reply.Value(), "zimbraPrefForwardIncludeOriginalText": forward.Value(),
		"zimbraPrefForwardReplyPrefixChar": prefix}}, nil)
}

// WriteSignatureBelow sets where the signature goes in a reply or a forward, for Classic too
// (zimbraPrefMailSignatureStyle).
func (s *Store) WriteSignatureBelow(ctx context.Context, below bool) error {
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": map[string]string{
		"zimbraPrefMailSignatureStyle": map[bool]string{true: "internet", false: "outlook"}[below]}}, nil)
}

func extension(name, ct string) string {
	i := strings.LastIndexByte(name, '.')
	e := ""
	if i >= 0 {
		e = strings.ToLower(name[i+1:])
	}
	switch e {
	case "doc", "docx", "odt", "rtf":
		return "DOC"
	case "xls", "xlsx", "ods", "csv":
		return "XLS"
	case "ppt", "pptx", "odp":
		return "PPT"
	case "jpg", "jpeg", "png", "gif", "webp", "heic":
		return "IMG"
	case "":
		if strings.HasPrefix(ct, "image/") {
			return "IMG"
		}
		return "FIC"
	}
	if len(e) > 4 {
		e = e[:4]
	}
	return strings.ToUpper(e)
}

// --- Actions ---

// Act applies an action to a conversation (ConvActionRequest). The messages of a conversation can
// be in several folders: « tcon » limits the move, so as not to carry off the sent messages or the
// drafts, nor take out of the trash what is in it.
func (s *Store) Act(ctx context.Context, id string, a mail.Action, target string) error {
	action := map[string]any{"id": id}
	switch a {
	case mail.Read, mail.Unread, mail.Flag, mail.Unflag:
		action["op"] = string(a)
	case mail.Trash:
		action["op"], action["tcon"] = "trash", "-ds"
	case mail.Destroy:
		// « t » is what keeps this safe: without it, the server destroys the whole conversation,
		// including the messages it still has in the inbox or in sent items.
		action["op"], action["tcon"] = "delete", "t"
	case mail.Archive:
		folder, err := s.folderArchives(ctx)
		if err != nil {
			return err
		}
		action["op"], action["l"], action["tcon"] = "move", folder, "-dts"
	case mail.Move:
		action["op"], action["l"], action["tcon"] = "move", target, "-dts"
	case mail.Restore:
		// Without excluding the trash: it is precisely from there that one must be able to come
		// back.
		action["op"], action["l"], action["tcon"] = "move", target, "-ds"
	case mail.Spam:
		action["op"], action["tcon"] = "spam", "-ds"
	case mail.NotSpam:
		// Without « l », the server puts it back in the inbox. « j »: only the messages in junk
		// move, not those the conversation already has elsewhere.
		action["op"], action["tcon"] = "!spam", "j"
	case mail.ApplyTag, mail.RemoveTag:
		action["op"], action["tn"] = string(a), target
	default:
		return fmt.Errorf("zimbra: unsupported action %q", a)
	}
	if mail.ByMessage(ctx) {
		// The message the user named, wherever it is: the constraint that keeps a conversation's
		// sent copies in place would also keep a sent message from leaving. Not for a final delete:
		// « t » has the server delete only what is in the trash, whatever folder the browser said
		// (a selection gone stale, a request forged).
		if a != mail.Destroy {
			delete(action, "tcon")
		}
		return s.call(ctx, "MsgAction", map[string]any{"_jsns": nsMail, "action": action}, nil)
	}
	return s.call(ctx, "ConvAction", map[string]any{"_jsns": nsMail, "action": action}, nil)
}

// folderArchives returns the identifier of the archive folder: the one the account chose, else
// « Archives », created if missing (« fie »: return the folder if it already exists, instead of an
// error).
func (s *Store) folderArchives(ctx context.Context) (string, error) {
	root, err := s.tree(ctx)
	if err != nil {
		return "", err
	}
	if a := cmp.Or(chosenArchive(ctx, root), archives(root)); a != nil {
		return a.ID, nil
	}
	var rep struct {
		Folder []folderZ `json:"folder"`
	}
	err = s.call(ctx, "CreateFolder", map[string]any{"_jsns": nsMail,
		"folder": map[string]any{"name": nameArchives, "l": idRoot, "view": "message", "fie": 1}}, &rep)
	if err != nil {
		return "", err
	}
	if len(rep.Folder) == 0 {
		return "", errors.New("zimbra: CreateFolderResponse without a folder")
	}
	return rep.Folder[0].ID, nil
}

var (
	_ mail.Store = (*Store)(nil)
	_ mail.Auth  = (*Store)(nil)
)
