package zimbra

import (
	"context"
	"encoding/json"
	"errors"
	"hash/fnv"
	"html"
	"io"
	netmail "net/mail"
	"regexp"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// messageZ builds the <m> element common to SaveDraft and SendMsg. Text and HTML go together, for
// the clients that do not display HTML.
func messageZ(r *mail.Compose) map[string]any {
	var e []map[string]any
	add := func(t string, l []mail.Address) {
		for _, a := range l {
			x := map[string]any{"t": t, "a": a.Email}
			if a.Name != "" {
				x["p"] = a.Name
			}
			e = append(e, x)
		}
	}
	if r.From != nil {
		add("f", []mail.Address{{Name: r.From.Name, Email: r.From.Email}})
		if r.From.Delegate {
			add("s", []mail.Address{{Email: r.Me}}) // the real sender remains named
		}
		if p := r.From.Persona; p != nil && p.ReplyToAddress != "" {
			add("r", []mail.Address{{Name: p.ReplyToName, Email: p.ReplyToAddress}})
		}
	}
	add("t", r.To)
	add("c", r.Cc)
	add("b", r.Bcc)
	m := map[string]any{"e": e, "su": content{r.Subject}, "mp": []any{map[string]any{"ct": "multipart/alternative", "mp": []any{
		map[string]any{"ct": "text/plain", "content": content{r.Text}},
		map[string]any{"ct": "text/html", "content": content{r.HTML}},
	}}}}
	if r.From != nil && r.From.Persona != nil {
		m["idnt"] = r.From.Persona.ID // a draft remembers it, and the server files by it
	}
	if r.Origin != "" {
		m["origid"], m["rt"] = r.Origin, r.ReplyType
	}
	if r.InReplyTo != "" {
		m["irt"] = content{r.InReplyTo}
	}
	if len(r.Attachments) > 0 || len(r.Reuses) > 0 || len(r.Documents) > 0 {
		attached := map[string]any{}
		if len(r.Attachments) > 0 {
			attached["aid"] = strings.Join(r.Attachments, ",")
		}
		var parts []map[string]any
		for _, p := range r.Reuses {
			parts = append(parts, map[string]any{"mid": p.Msg, "part": p.Part})
		}
		if parts != nil {
			attached["mp"] = parts
		}
		if len(r.Documents) > 0 {
			docs := make([]map[string]any, len(r.Documents))
			for i, id := range r.Documents {
				docs[i] = map[string]any{"id": id}
			}
			attached["doc"] = docs
		}
		m["attach"] = attached
	}
	return m
}

// Save writes a draft (SaveDraft). autoSendTime asks the server to send it at that date.
func (s *Store) Save(ctx context.Context, r *mail.Compose) (string, error) {
	m := messageZ(r)
	if r.ID != "" {
		m["id"] = r.ID
	}
	if !r.Send.IsZero() {
		m["autoSendTime"] = r.Send.UnixMilli()
	}
	var rep struct {
		M []msgZ `json:"m"`
	}
	if err := s.call(ctx, "SaveDraft", map[string]any{"_jsns": nsMail, "m": m}, &rep); err != nil {
		return "", err
	}
	if len(rep.M) == 0 {
		return r.ID, nil
	}
	return rep.M[0].ID, nil
}

// Send sends the message (SendMsg). « did » removes the draft, and « suid » avoids a second send if
// the request is replayed.
func (s *Store) Send(ctx context.Context, r *mail.Compose) error {
	m := messageZ(r)
	if r.ID != "" {
		m["did"] = r.ID
	}
	body := map[string]any{"_jsns": nsMail, "m": m}
	if r.Token != "" {
		body["suid"] = r.Token
	}
	return s.call(ctx, "SendMsg", body, nil)
}

// Abandon puts a draft in the trash.
func (s *Store) Abandon(ctx context.Context, id string) error {
	return s.TrashMessage(ctx, id)
}

// TrashMessage puts a single message in the trash, not its conversation.
func (s *Store) TrashMessage(ctx context.Context, id string) error {
	return s.call(ctx, "MsgAction", map[string]any{"_jsns": nsMail, "action": map[string]any{"id": id, "op": "trash"}}, nil)
}

// Contacts completes the beginning of a name or address (AutoComplete: contacts and directory).
func (s *Store) Contacts(ctx context.Context, start string) ([]mail.Address, error) {
	var rep struct {
		Match []struct {
			Email   string `json:"email"`
			Display string `json:"display"`
			Full    string `json:"full"`
			IsGroup flag   `json:"isGroup"`
		} `json:"match"`
	}
	if err := s.call(ctx, "AutoComplete", map[string]any{"_jsns": nsMail, "name": start}, &rep); err != nil {
		return nil, err
	}
	var out []mail.Address
	for _, m := range rep.Match {
		a := mail.Address{Group: bool(m.IsGroup)}
		if p, err := netmail.ParseAddress(m.Email); err == nil {
			a.Name, a.Email = p.Name, p.Address
		} else if strings.Contains(m.Email, "@") {
			a.Email = strings.TrimSpace(m.Email)
		} else {
			continue // contact group without an address: it would have to be expanded
		}
		if a.Name == "" {
			a.Name = m.Full
		}
		if a.Name == "" {
			a.Name = m.Display
		}
		out = append(out, a)
	}
	return out, nil
}

// Upload sends a file to the server.
func (s *Store) Upload(ctx context.Context, name, typeMIME string, body io.Reader) (string, error) {
	return s.c.Upload(ctx, mail.Token(ctx), name, typeMIME, body)
}

// dateLDAP is the format of preference dates.
const dateLDAP = "20060102150405Z"

// Absence reads the automatic reply (GetPrefs).
func (s *Store) Absence(ctx context.Context) (mail.Absence, error) {
	var rep struct {
		Attrs struct {
			Active  string `json:"zimbraPrefOutOfOfficeReplyEnabled"`
			Message string `json:"zimbraPrefOutOfOfficeReply"`
			From    string `json:"zimbraPrefOutOfOfficeFromDate"`
			To      string `json:"zimbraPrefOutOfOfficeUntilDate"`
		} `json:"_attrs"`
	}
	err := s.call(ctx, "GetPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "pref": []any{
		map[string]any{"name": "zimbraPrefOutOfOfficeReplyEnabled"}, map[string]any{"name": "zimbraPrefOutOfOfficeReply"},
		map[string]any{"name": "zimbraPrefOutOfOfficeFromDate"}, map[string]any{"name": "zimbraPrefOutOfOfficeUntilDate"},
	}}, &rep)
	if err != nil {
		return mail.Absence{}, err
	}
	a := mail.Absence{Active: strings.EqualFold(rep.Attrs.Active, "TRUE"), Message: rep.Attrs.Message}
	a.From, _ = time.Parse(dateLDAP, rep.Attrs.From)
	a.To, _ = time.Parse(dateLDAP, rep.Attrs.To)
	return a, nil
}

func inLDAP(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(dateLDAP)
}

// WriteAbsence modifies the automatic reply (ModifyPrefs). An empty value erases the preference.
func (s *Store) WriteAbsence(ctx context.Context, a mail.Absence) error {
	active := "FALSE"
	if a.Active {
		active = "TRUE"
	}
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": map[string]string{
		"zimbraPrefOutOfOfficeReplyEnabled": active, "zimbraPrefOutOfOfficeReply": a.Message,
		"zimbraPrefOutOfOfficeFromDate": inLDAP(a.From), "zimbraPrefOutOfOfficeUntilDate": inLDAP(a.To),
	}}, nil)
}

const prefTrustedSenders = "zimbraPrefMailTrustedSenderList"

// valuesPref reads a multi-valued preference: a single value arrives as text.
type valuesPref []string

func (v *valuesPref) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var t string
		if err := json.Unmarshal(b, &t); err != nil {
			return err
		}
		*v = []string{t}
		return nil
	}
	return json.Unmarshal(b, (*[]string)(v))
}

// TrustedSenders reads the trust list. The Classic client reads the same one.
func (s *Store) TrustedSenders(ctx context.Context) ([]string, error) {
	var rep struct {
		Attrs struct {
			TrustedSenders valuesPref `json:"zimbraPrefMailTrustedSenderList"`
		} `json:"_attrs"`
	}
	err := s.call(ctx, "GetPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "pref": []any{map[string]any{"name": prefTrustedSenders}}}, &rep)
	return rep.Attrs.TrustedSenders, err
}

// AddTrustedSender adds a value: the + prefix avoids rewriting the whole list.
func (s *Store) AddTrustedSender(ctx context.Context, address string) error {
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": map[string]string{"+" + prefTrustedSenders: address}}, nil)
}

// RemoveTrustedSender removes one.
func (s *Store) RemoveTrustedSender(ctx context.Context, address string) error {
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": map[string]string{"-" + prefTrustedSenders: address}}, nil)
}

var (
	coupuresHTML   = regexp.MustCompile(`(?i)<br\s*/?>|</p>\s*<p[^>]*>`)
	markupTagsHTML = regexp.MustCompile(`<[^>]+>`)
)

func textOfHTML(h string) string {
	return strings.TrimSpace(html.UnescapeString(markupTagsHTML.ReplaceAllString(coupuresHTML.ReplaceAllString(h, "\n"), "")))
}

// CreateFolder adds a message folder.
func (s *Store) CreateFolder(ctx context.Context, name, parent, view string) error {
	if parent == "" {
		parent = idRoot
	}
	// Without a view, Zimbra creates an « inconnu » folder that no GetFolder by view returns.
	if view == "" {
		view = "message"
	}
	folder := map[string]any{"name": name, "l": parent, "view": view}
	return errorFolder(s.call(ctx, "CreateFolder", map[string]any{"_jsns": nsMail, "folder": folder}, nil))
}

// RenameFolder changes a folder's name.
func (s *Store) RenameFolder(ctx context.Context, id, name string) error {
	return errorFolder(s.call(ctx, "FolderAction", map[string]any{"_jsns": nsMail, "action": map[string]any{"id": id, "op": "rename", "name": name}}, nil))
}

// ActFolder applies an action to the whole folder.
func (s *Store) ActFolder(ctx context.Context, id string, op mail.OpFolder) error {
	action := map[string]any{"id": id, "op": string(op)}
	switch op {
	case mail.FolderRemove:
		action["op"] = "delete" // on a mounted share, only the link disappears
	case mail.FolderRestore:
		action["op"], action["l"] = "move", idRoot
	case mail.RestoreToFiles:
		action["op"], action["l"] = "move", mail.FolderFiles
	case mail.FolderEmpty:
		action["recursive"] = true // folders filed in the trash leave with it
	}
	return errorFolder(s.call(ctx, "FolderAction", map[string]any{"_jsns": nsMail, "action": action}, nil))
}

// CreateTag adds a label, in a color derived from its name: in practice, nobody picks one, and they
// would all end up the same.
func (s *Store) CreateTag(ctx context.Context, name string) error {
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	tint := colorsNew[h.Sum32()%uint32(len(colorsNew))]
	return errorFolder(s.call(ctx, "CreateTag", map[string]any{"_jsns": nsMail, "tag": map[string]any{"name": name, "color": tint}}, nil))
}

// colorsNew: the Zimbra indexes that are clearly distinct on screen.
var colorsNew = []int{1, 3, 4, 7, 9}

// RenameTag changes a label's name; id is the sidebar's.
func (s *Store) RenameTag(ctx context.Context, id, name string) error {
	return errorFolder(s.call(ctx, "TagAction", map[string]any{"_jsns": nsMail, "action": map[string]any{"id": strings.TrimPrefix(id, "t-"), "op": "rename", "name": name}}, nil))
}

// DeleteTag removes a label from the account and from all its messages.
func (s *Store) DeleteTag(ctx context.Context, id string) error {
	return s.call(ctx, "TagAction", map[string]any{"_jsns": nsMail, "action": map[string]any{"id": strings.TrimPrefix(id, "t-"), "op": "delete"}}, nil)
}

// errorFolder translates the Zimbra refusals that come from the chosen name.
func errorFolder(err error) error {
	var f *Fault
	if errors.As(err, &f) {
		switch f.Code {
		case "mail.ALREADY_EXISTS":
			return mail.ErrExistsAlready
		case "mail.INVALID_NAME":
			return mail.ErrNameRefused
		}
	}
	return err
}

// MarkRead marks a whole folder as read.
func (s *Store) MarkRead(ctx context.Context, folder string) error {
	return s.call(ctx, "FolderAction", map[string]any{"_jsns": nsMail, "action": map[string]any{"id": folder, "op": "read"}}, nil)
}

// Original opens the raw message.
func (s *Store) Original(ctx context.Context, msg string) (*mail.AttachmentBlob, error) {
	return s.c.RawSource(ctx, mail.Token(ctx), msg)
}

// Identity reads the default sender and its signature (GetInfo, limited sections).
func (s *Store) Identity(ctx context.Context) (mail.Identity, error) {
	var rep struct {
		Name       string `json:"name"`
		Identities struct {
			Identity []struct {
				Attrs struct {
					Name      string `json:"zimbraPrefFromDisplay"`
					Email     string `json:"zimbraPrefFromAddress"`
					Signature string `json:"zimbraPrefDefaultSignatureId"`
				} `json:"_attrs"`
			} `json:"identity"`
		} `json:"identities"`
		Signatures struct {
			Signature []struct {
				ID      string `json:"id"`
				Content []struct {
					Type    string `json:"type"`
					Content string `json:"_content"`
				} `json:"content"`
			} `json:"signature"`
		} `json:"signatures"`
	}
	if err := s.call(ctx, "GetInfo", map[string]any{"_jsns": "urn:zimbraAccount", "sections": "idents,sigs", "rights": ""}, &rep); err != nil {
		return mail.Identity{}, err
	}
	out := mail.Identity{Email: rep.Name, Account: rep.Name}
	if len(rep.Identities.Identity) == 0 {
		return out, nil
	}
	id := rep.Identities.Identity[0].Attrs
	out.Name = id.Name
	if id.Email != "" {
		out.Email = id.Email
	}
	for _, sig := range rep.Signatures.Signature {
		if sig.ID != id.Signature {
			continue
		}
		for _, c := range sig.Content {
			switch c.Type {
			case "text/html":
				out.Signature = c.Content
			case "text/plain":
				if out.Signature == "" {
					out.Signature = "<p>" + strings.ReplaceAll(escape(c.Content), "\n", "<br>") + "</p>"
				}
			}
		}
	}
	return out, nil
}

func escape(t string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(t)
}
