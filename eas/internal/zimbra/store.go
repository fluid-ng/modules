package zimbra

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Store is a Zimbra account seen through the SOAP API. It keeps nothing per user: the session token
// arrives with each context (mail.WithToken), and a single Store serves all the accounts.
type Store struct {
	c *Client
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
// and ErrSession that the token no longer serves.
func (s *Store) LoginCode(ctx context.Context, account, provisional, code string, trust bool) (string, mail.Device, error) {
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
}

func (a authAnswer) session() string { return valueOf(a.AuthToken) }

func (a authAnswer) device() mail.Device {
	lifetime, _ := strconv.ParseInt(valueOf(a.TrustLifetime), 10, 64)
	return mail.Device{ID: valueOf(a.DeviceID), Token: valueOf(a.TrustedToken), Lifetime: time.Duration(lifetime) * time.Millisecond}
}

func (s *Store) auth(ctx context.Context, request map[string]any) (authAnswer, error) {
	var answer authAnswer
	if err := authFault(s.c.CallAuth(ctx, "", "Auth", request, &answer)); err != nil {
		return authAnswer{}, err
	}
	if answer.session() == "" {
		return authAnswer{}, errors.New("zimbra : AuthResponse sans jeton")
	}
	// The token that comes with this flag opens no session.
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

// Logout invalidates the token on the server side (EndSessionRequest with logoff). An already
// expired token is not an error.
func (s *Store) Logout(ctx context.Context, token string) error {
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
	Folder []folderZ `json:"folder"`
	Link   []folderZ `json:"link"` // shares mounted here
	F      string    `json:"f"`
	Color  int       `json:"color"`
	RGB    string    `json:"rgb"`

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
	// tr: follows the mounted shares, for their subfolders, counters and rights.
	if err := s.call(ctx, "GetFolder", map[string]any{"_jsns": nsMail, "view": "message", "tr": 1}, &rep); err != nil {
		return nil, err
	}
	if len(rep.Folder) == 0 {
		return nil, errors.New("zimbra : GetFolderResponse sans racine")
	}
	return &rep.Folder[0], nil
}

func (s *Store) tags(ctx context.Context) ([]tagZ, error) {
	var rep struct {
		Tag []tagZ `json:"tag"`
	}
	err := s.call(ctx, "GetTag", map[string]any{"_jsns": nsMail}, &rep)
	return rep.Tag, err
}

// archives looks for the archive folder at the root.
func archives(root *folderZ) *folderZ {
	for i := range root.Folder {
		if d := &root.Folder[i]; strings.EqualFold(d.Name, nameArchives) || strings.EqualFold(d.Name, "Archive") {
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
	out := []mail.Folder{
		{ID: idInbox, Name: "Boîte de réception", Icon: "inbox", Unread: unreadCounts(idInbox)},
		{ID: "flag", Name: "Suivis", Icon: "flag"},
		{ID: idDrafts, Name: "Brouillons", Icon: "draft"},
		{ID: idSent, Name: "Envoyés", Icon: "sent"},
	}
	arch := archives(root)
	if arch != nil {
		out = append(out, mail.Folder{ID: arch.ID, Name: "Archives", Icon: "archive", Unread: arch.Unread})
	} else {
		out = append(out, mail.Folder{ID: "archive", Name: "Archives", Icon: "archive"})
	}
	out = append(out,
		mail.Folder{ID: idSpam, Name: "Indésirables", Icon: "junk", Unread: unreadCounts(idSpam)},
		mail.Folder{ID: idTrash, Name: "Corbeille", Icon: "trash"})

	for i := range out {
		if d := system[out[i].ID]; d != nil {
			out[i].Path = "/" + d.Name
		}
	}

	// Personal folders: those at the root, and those filed under a system folder
	// (« Boîte de réception / Clients »), sorted by name at each level.
	names := map[string]string{idInbox: "Boîte de réception", idSent: "Envoyés", idDrafts: "Brouillons",
		idSpam: "Indésirables", idTrash: "Corbeille"}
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
			out = append(out, mail.Folder{ID: e.ID, Name: prefix + e.Name, Short: e.Name, Path: path + "/" + e.Name, Icon: "folder", Unread: e.Unread, Depth: prof, Trash: trash})
			walk(e, "", path+"/"+e.Name, prof+1, trash)
		}
	}
	walk(root, "", "", 0, false)
	out = sharesMounted(out, root, isMailItem)

	sort.SliceStable(tags, func(i, j int) bool { return mail.Fold(tags[i].Name) < mail.Fold(tags[j].Name) })
	for _, t := range tags {
		out = append(out, mail.Folder{ID: "t-" + t.ID, Name: t.Name, Icon: "tag", Color: color(t.Color, t.RGB), Unread: t.Unread, IsTag: true})
	}
	return out, nil
}

// color reduces a Zimbra color (index 0 to 9, or free rgb) to a name from the front's palette.
func color(index int, rgb string) string {
	if len(rgb) == 7 && rgb[0] == '#' {
		if v, err := strconv.ParseUint(rgb[1:], 16, 32); err == nil {
			r, g, b := float64(v>>16&0xff)/255, float64(v>>8&0xff)/255, float64(v&0xff)/255
			mx, mn := max(r, g, b), min(r, g, b)
			if mx-mn < 0.12 {
				return "bleu"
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
			case h < 20 || h >= 290:
				return "rose"
			case h < 70:
				return "orange"
			case h < 200:
				return "sarcelle"
			case h < 250:
				return "bleu"
			default:
				return "violet"
			}
		}
	}
	// 0 default, 1 blue, 2 cyan, 3 green, 4 purple, 5 red, 6 yellow, 7 pink, 8 gray, 9 orange
	return [...]string{"bleu", "bleu", "sarcelle", "sarcelle", "violet", "rose", "orange", "rose", "bleu", "orange"}[min(max(index, 0), 9)]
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

func (c convZ) toMail(folderID string, colors map[string]string) mail.Conversation {
	if folderID == "" && len(c.M) > 0 {
		folderID = c.M[0].L
	}
	from, email, ini := senders(c.E)
	subject := c.Su
	if subject == "" {
		subject = "(sans objet)"
	}
	return mail.Conversation{
		ID: c.ID, FolderID: folderID, From: from, Email: email, Initials: ini,
		Subject: subject, Snippet: mail.Excerpt(c.Fr), Date: time.UnixMilli(int64(c.D)), Count: int(c.N),
		Unread:  c.U > 0 || strings.Contains(c.F, "u"),
		Flagged: strings.Contains(c.F, "f"),
		HasAtt:  strings.Contains(c.F, "a"),
		Tags:    tagsOf(c.TN, colors),
	}
}

// tagsOf reads the list of label names of a conversation.
func tagsOf(tn string, colors map[string]string) []mail.Tag {
	var out []mail.Tag
	for _, n := range namesTags(tn) {
		out = append(out, mail.Tag{Name: n, Color: colors[n]})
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

func (s *Store) colorsTags(ctx context.Context) (map[string]string, []tagZ, error) {
	tags, err := s.tags(ctx)
	if err != nil {
		return nil, nil, err
	}
	m := map[string]string{}
	for _, t := range tags {
		m[t.Name] = color(t.Color, t.RGB)
	}
	return m, tags, nil
}

// quotationMarks puts a value in quotes for Zimbra's search syntax.
func quotationMarks(v string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v) + `"`
}

func (s *Store) search(ctx context.Context, query, folderID string, offset, limit int, colors map[string]string) ([]mail.Conversation, error) {
	var rep struct {
		C []convZ `json:"c"`
	}
	err := s.call(ctx, "Search", map[string]any{
		"_jsns": nsMail, "types": "conversation", "sortBy": "dateDesc",
		"offset": offset, "limit": limit, "query": query,
	}, &rep)
	var f *Fault
	if errors.As(err, &f) && f.Code == "mail.QUERY_PARSE_ERROR" {
		return nil, nil // query being typed (open quote…): no result, no error
	}
	if err != nil {
		return nil, err
	}
	out := make([]mail.Conversation, 0, len(rep.C))
	for _, c := range rep.C {
		out = append(out, c.toMail(folderID, colors))
	}
	return out, nil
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
		a := archives(root)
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

// operators translates the front's search syntax (in French) into Zimbra's; what is not recognized
// passes unchanged, so Zimbra's syntax remains usable.
var operators = []struct{ from, to string }{
	{"a:pj", "has:attachment"},
	{"est:nonlu", "is:unread"},
	{"est:lu", "is:read"},
	{"est:suivi", "is:flagged"},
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
}

// translate turns a front query into a Zimbra query. Dates go out in milliseconds: it is the only
// form that does not depend on the account's language.
func translate(q string) string {
	words := strings.Fields(q)
	for i, m := range words {
		bottom := strings.ToLower(m)
		for _, o := range operators {
			prefix := strings.HasSuffix(o.from, ":")
			if prefix && strings.HasPrefix(bottom, o.from) && len(m) > len(o.from) {
				value := m[len(o.from):]
				if o.to == "before:" || o.to == "after:" {
					if t, ok := mail.ReadDate(value, time.Now()); ok {
						value = strconv.FormatInt(t.UnixMilli(), 10)
					}
				}
				words[i] = o.to + value
				break
			}
			if !prefix && bottom == o.from {
				words[i] = o.to
				break
			}
		}
	}
	return strings.Join(words, " ")
}

// Search searches the whole account. The trash and junk are excluded, as in Zimbra by default.
func (s *Store) Search(ctx context.Context, query string, limit int) ([]mail.Conversation, error) {
	colors, _, err := s.colorsTags(ctx)
	if err != nil {
		return nil, err
	}
	q := translate(query)
	if strings.TrimSpace(q) == "" {
		return nil, nil
	}
	return s.search(ctx, q, "", 0, limit, colors)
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
		return fmt.Errorf("zimbra : nombre illisible : %s", b)
	}
	*e = whole(n)
	return nil
}

type msgZ struct {
	ID    string          `json:"id"`
	L     string          `json:"l"`
	D     whole           `json:"d"`
	F     string          `json:"f"`
	Su    string          `json:"su"`
	Fr    string          `json:"fr"`
	Mid   string          `json:"mid"`
	Cid   string          `json:"cid"`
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
	return mail.Message{ID: m.ID, FolderID: m.L, Subject: m.Su, MessageID: m.Mid, ConvID: m.Cid, From: from, Email: email, Initials: ini, Snippet: mail.Excerpt(m.Fr),
		Date: time.UnixMilli(int64(m.D)), Unread: strings.Contains(m.F, "u"), Flagged: strings.Contains(m.F, "f"),
		Draft: m.L == idDrafts || strings.Contains(m.F, "d")}
}

// Thread opens a conversation. GetConv gives its structure (messages from oldest to most recent,
// without their body), then GetMsg loads those that open from the start: GetConv does not know «
// neuter », and a long thread costs only what is displayed of it.
func (s *Store) Thread(ctx context.Context, id, folderID string) (*mail.Thread, error) {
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
	var colors map[string]string
	if conv.TN != "" {
		var err error
		if colors, _, err = s.colorsTags(ctx); err != nil {
			return nil, err
		}
	}
	ms := visibles(conv.M, folderID)
	thread := &mail.Thread{Conversation: conv.toMail(folderID, colors), Messages: make([]mail.Message, len(ms))}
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
	out.ListID = listIDOf(msg.Attrs)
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
		case "r":
			out.ReplyTo = a
		case "f":
			if out.ReplyTo.Email == "" {
				out.ReplyTo = a
			}
		}
	}

	type inline struct {
		cid string
		a   mail.Attachment
	}
	var html, htmlParts, text []string
	var images []inline
	var walk func(p []partZ)
	walk = func(p []partZ) {
		for _, x := range p {
			ct := strings.ToLower(x.CT)
			switch {
			// An attached message is one attachment, whatever its disposition, as in Classic. Its own
			// parts carry no body flag, so walking into them would lose it: the mail would look empty.
			case ct == "message/rfc822":
				out.Attachments = append(out.Attachments, attachment(x, ct))
			case len(x.MP) > 0:
				walk(x.MP)
			case bool(x.Body) && ct == "text/html":
				html = append(html, x.Content)
				out.PersonaID = msg.Idnt
				if x.Part != "" {
					htmlParts = append(htmlParts, x.Part)
				}
			case bool(x.Body):
				text = append(text, x.Content)
			case x.CD != "attachment" && x.CI != "":
				images = append(images, inline{strings.Trim(x.CI, "<>"), attachment(x, ct)})
			case x.CD == "attachment" || (x.Filename != "" && x.CD != "inline"):
				out.Attachments = append(out.Attachments, attachment(x, ct))
			}
		}
	}
	walk(msg.MP)
	if len(html) > 0 {
		out.HTML = strings.Join(html, "\n<hr>\n")
		if len(htmlParts) == len(html) {
			out.HTMLParts = htmlParts
		}
	}
	// An image that the body does not call would be lost: it is an attachment like any other.
	for _, i := range images {
		if strings.Contains(out.HTML, "cid:"+i.cid) {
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
	}
	return &out, nil
}

func attachment(x partZ, ct string) mail.Attachment {
	name := x.Filename
	if name == "" {
		name = "piece-jointe"
	}
	if ct == "message/rfc822" {
		name = emlName(name)
	}
	return mail.Attachment{Name: name, Size: size(int64(x.S)), Bytes: int64(x.S), Ext: extension(name, ct), Part: x.Part, Type: ct}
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

// Info reads the space used and the quota. GetInfo is heavy: only these sections are requested.
func (s *Store) Info(ctx context.Context) (mail.Info, error) {
	var rep struct {
		Used  whole `json:"used"`
		Attrs struct {
			Attrs struct {
				Quota   whole  `json:"zimbraMailQuota"`
				Editing string `json:"zimbraFeatureDocumentEditingEnabled"`
			} `json:"_attrs"`
		} `json:"attrs"`
	}
	err := s.call(ctx, "GetInfo", map[string]any{"_jsns": "urn:zimbraAccount", "sections": "mbox,attrs", "rights": ""}, &rep)
	if err != nil {
		return mail.Info{}, err
	}
	return mail.Info{Used: int64(rep.Used), Quota: int64(rep.Attrs.Attrs.Quota),
		EditingDocuments: strings.EqualFold(rep.Attrs.Attrs.Editing, "TRUE")}, nil
}

func size(n int64) string { return mail.Size(n) }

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
		return fmt.Errorf("zimbra : action %q non prise en charge", a)
	}
	return s.call(ctx, "ConvAction", map[string]any{"_jsns": nsMail, "action": action}, nil)
}

// folderArchives returns the identifier of the archive folder, and creates it if missing (« fie »:
// return the folder if it already exists, instead of an error).
func (s *Store) folderArchives(ctx context.Context) (string, error) {
	root, err := s.tree(ctx)
	if err != nil {
		return "", err
	}
	if a := archives(root); a != nil {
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
		return "", errors.New("zimbra : CreateFolderResponse sans dossier")
	}
	return rep.Folder[0].ID, nil
}

var (
	_ mail.Store = (*Store)(nil)
	_ mail.Auth  = (*Store)(nil)
)
