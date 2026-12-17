// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"html"
	"io"
	netmail "net/mail"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// messageZ builds the <m> element common to SaveDraft and SendMsg. Text and HTML go together, for
// the clients that do not display HTML; a plain-text message goes out as text/plain alone.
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
	if a := receiptAddress(r); r.Receipt && a.Email != "" {
		add("n", []mail.Address{a}) // ParseMimeMessage: Disposition-Notification-To
	}
	var htmlPart any = map[string]any{"ct": "text/html", "content": content{r.HTML}}
	// Body images of an existing message: a multipart/related around the HTML, one part per image,
	// copied by the server (ParseMimeMessage: an <mp ci> holding <attach><mp mid part>, inline).
	// An image pasted or inserted is an upload, copied the same way (<mp ci><attach aid>, inline).
	if len(r.Inline)+len(r.Images) > 0 {
		related := []any{htmlPart}
		for _, i := range r.Inline {
			related = append(related, map[string]any{"ci": i.CID, "attach": map[string]any{"mp": []any{map[string]any{"mid": i.Msg, "part": i.Part}}}})
		}
		for _, i := range r.Images {
			related = append(related, map[string]any{"ci": i.CID, "attach": map[string]any{"aid": i.Upload}})
		}
		htmlPart = map[string]any{"ct": "multipart/related", "mp": related}
	}
	body := map[string]any{"ct": "multipart/alternative", "mp": []any{
		map[string]any{"ct": "text/plain", "content": content{r.Text}},
		htmlPart,
	}}
	if r.Plain {
		body = map[string]any{"ct": "text/plain", "content": content{r.Text}}
	}
	m := map[string]any{"e": e, "su": content{r.Subject}, "mp": []any{body}}
	if f := r.Importance.Flag(); f != "" {
		m["f"] = f // Classic's ZmMailMsg: the server writes X-Priority and Importance from it
	}
	if r.From != nil && r.From.Persona != nil {
		m["idnt"] = r.From.Persona.ID // a draft remembers it, and the server files by it
	}
	if r.Origin != "" {
		m["origid"], m["rt"] = r.Origin, r.ReplyType
	}
	if r.InReplyTo != "" {
		m["irt"] = content{r.InReplyTo}
	}
	if len(r.Attachments) > 0 || len(r.Reuses) > 0 || len(r.Documents) > 0 || len(r.Messages) > 0 || len(r.Contacts) > 0 {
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
		if len(r.Messages) > 0 {
			msgs := make([]map[string]any, len(r.Messages))
			for i, id := range r.Messages {
				msgs[i] = map[string]any{"id": id}
			}
			attached["m"] = msgs
		}
		if len(r.Contacts) > 0 { // the server writes each as a vCard (ParseMimeMessage: attach.cn)
			cards := make([]map[string]any, len(r.Contacts))
			for i, id := range r.Contacts {
				cards[i] = map[string]any{"id": id}
			}
			attached["cn"] = cards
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

// WriteComposeFormat sets zimbraPrefComposeFormat, the format Classic writes in too.
func (s *Store) WriteComposeFormat(ctx context.Context, text bool) error {
	format := "html"
	if text {
		format = "text"
	}
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": map[string]string{
		"zimbraPrefComposeFormat": format}}, nil)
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

// ImagePolicy says which remote images show: the reading pane asks at each conversation.
func (s *Store) ImagePolicy(ctx context.Context) (mail.ImagePolicy, error) {
	p, err := s.readingPrefs(ctx)
	p.images.Trusted = slices.Clone(p.images.Trusted)
	return p.images, err
}

// readingPrefs are what the reading pane asks at each conversation: which remote images show, and
// when an opened conversation becomes read. One GetPrefs gives them, kept a minute per session:
// going from one conversation to the next asks nothing. The front's own changes forget them at
// once; a change in Classic counts within the minute.
type readingPrefs struct {
	images   mail.ImagePolicy
	markRead int
}

func (s *Store) readingPrefs(ctx context.Context) (readingPrefs, error) {
	token, now := mail.Token(ctx), time.Now()
	if p, ok := s.reading.get(token, now); ok {
		return p, nil
	}
	var rep struct {
		Attrs struct {
			TrustedSenders valuesPref `json:"zimbraPrefMailTrustedSenderList"`
			Always         string     `json:"zimbraPrefDisplayExternalImages"`
			Delay          string     `json:"zimbraPrefMarkMsgRead"`
		} `json:"_attrs"`
	}
	if err := s.call(ctx, "GetPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "pref": []any{map[string]any{"name": prefTrustedSenders},
		map[string]any{"name": "zimbraPrefDisplayExternalImages"}, map[string]any{"name": prefMarkRead}}}, &rep); err != nil {
		return readingPrefs{}, err
	}
	p := readingPrefs{images: mail.ImagePolicy{Always: strings.EqualFold(rep.Attrs.Always, "TRUE"), Trusted: rep.Attrs.TrustedSenders},
		markRead: markReadOf(rep.Attrs.Delay)}
	s.reading.put(token, p, now)
	return p, nil
}

// WriteDisplayImages sets whether remote images always show, for Classic too.
func (s *Store) WriteDisplayImages(ctx context.Context, always bool) error {
	defer s.reading.forget(mail.Token(ctx))
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": map[string]string{
		"zimbraPrefDisplayExternalImages": map[bool]string{true: "TRUE", false: "FALSE"}[always]}}, nil)
}

// AddTrustedSender adds a value: the + prefix avoids rewriting the whole list.
func (s *Store) AddTrustedSender(ctx context.Context, address string) error {
	defer s.reading.forget(mail.Token(ctx))
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": map[string]string{"+" + prefTrustedSenders: address}}, nil)
}

// RemoveTrustedSender removes one.
func (s *Store) RemoveTrustedSender(ctx context.Context, address string) error {
	defer s.reading.forget(mail.Token(ctx))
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

// ColorFolder writes a color by its number, as Classic's menu (ZmOrganizer.setColor): FolderAction
// for a folder, TagAction for a label. The server then forgets a free color.
func (s *Store) ColorFolder(ctx context.Context, id, color string) error {
	if tag, ok := strings.CutPrefix(id, "t-"); ok {
		return errorFolder(s.call(ctx, "TagAction", map[string]any{"_jsns": nsMail, "action": map[string]any{"id": tag, "op": "color", "color": indexColor(color)}}, nil))
	}
	return errorFolder(s.call(ctx, "FolderAction", map[string]any{"_jsns": nsMail, "action": map[string]any{"id": id, "op": "color", "color": indexColor(color)}}, nil))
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
		// Folders filed in the trash leave with it; another folder keeps its subfolders, as Classic
		// empties it (ZmOrganizer.empty).
		action["recursive"] = id == idTrash
	}
	return errorFolder(s.call(ctx, "FolderAction", map[string]any{"_jsns": nsMail, "action": action}, nil))
}

// MoveFolder files a folder under another, or at the root. The server refuses a folder of its own, a
// place inside itself or one that holds no folder (CANNOT_CONTAIN), and a right it does not have.
func (s *Store) MoveFolder(ctx context.Context, id, parent string) error {
	if parent == "" {
		parent = idRoot
	}
	err := errorFolder(s.call(ctx, "FolderAction", map[string]any{"_jsns": nsMail, "action": map[string]any{"id": id, "op": "move", "l": parent}}, nil))
	var f *Fault
	if errors.As(err, &f) && (f.Code == "mail.CANNOT_CONTAIN" || f.Code == "mail.IMMUTABLE_OBJECT" || f.Code == "service.PERM_DENIED") {
		return fmt.Errorf("%w: %w", mail.ErrRefused, err)
	}
	return err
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
	// A label: every mail it is on, as Classic's « Marquer tous les mails lus » on a tag
	// (ZmOrganizer.markAllRead, TagAction read).
	if tag, ok := strings.CutPrefix(folder, "t-"); ok {
		if !ownItem.MatchString(tag) {
			return mail.ErrNotFound
		}
		return s.call(ctx, "TagAction", map[string]any{"_jsns": nsMail, "action": map[string]any{"id": tag, "op": "read"}}, nil)
	}
	return s.call(ctx, "FolderAction", map[string]any{"_jsns": nsMail, "action": map[string]any{"id": folder, "op": "read"}}, nil)
}

// Original opens a message raw, and only a message: an item's identifier, never an invitation's
// (apptId-invId), and an item the server says is a message (GetItem). An event's or a task's
// original is its record's, judged there (EventOriginal, TaskOriginal).
func (s *Store) Original(ctx context.Context, msg string) (*mail.AttachmentBlob, error) {
	if err := s.message(ctx, msg); err != nil {
		return nil, err
	}
	return s.rawSource(ctx, msg)
}

// message says whether an identifier names a message, and nothing else: an item's identifier,
// never an invitation's (apptId-invId), and an item the server says is a message (GetItem).
// Otherwise ErrNotFound, before anything is read or sent of it.
func (s *Store) message(ctx context.Context, id string) error {
	if !itemID.MatchString(id) {
		return mail.ErrNotFound
	}
	var rep struct {
		M []struct {
			ID string `json:"id"`
		} `json:"m"`
	}
	if err := s.call(ctx, "GetItem", map[string]any{"_jsns": nsMail, "item": map[string]any{"id": id}}, &rep); err != nil {
		return err
	}
	if len(rep.M) != 1 || rep.M[0].ID == "" {
		return mail.ErrNotFound
	}
	return nil
}

// rawSource reads an item raw (ContentServlet): a message, or an invitation by apptId-invId. Its
// callers say first whether it may be shown.
func (s *Store) rawSource(ctx context.Context, id string) (*mail.AttachmentBlob, error) {
	return s.c.RawSource(ctx, mail.Token(ctx), id)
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

// receiptAddress is where the receipts of a message come back: the address it goes out from, as
// Classic does (ZmMailMsg._addReadReceipt), or the account's own when it writes for someone else.
func receiptAddress(r *mail.Compose) mail.Address {
	if r.From != nil && !r.From.Delegate {
		return mail.Address{Name: r.From.Name, Email: r.From.Email}
	}
	return mail.Address{Email: r.Me}
}

// Redirect sends the message again as it is (BounceMsg): its sender stays, the account does not
// appear in it.
func (s *Store) Redirect(ctx context.Context, msgID string, to []mail.Address) error {
	// A message, and only a message, as its original: an invitation does not leave whole this way.
	if err := s.message(ctx, msgID); err != nil {
		return err
	}
	e := make([]map[string]any, len(to))
	for i, a := range to {
		e[i] = map[string]any{"t": "t", "a": a.Email}
		if a.Name != "" {
			e[i]["p"] = a.Name
		}
	}
	return s.call(ctx, "BounceMsg", map[string]any{"_jsns": nsMail, "m": map[string]any{"id": msgID, "e": e}}, nil)
}

// RemoveAttachments takes parts out of a message (RemoveAttachments, as Classic's « Supprimer » on
// an attachment). The server writes the message anew without them, in place of the old one, and
// gives the new one back.
func (s *Store) RemoveAttachments(ctx context.Context, msgID string, parts []string) (string, string, error) {
	var rep struct {
		M []struct {
			ID  string `json:"id"`
			CID string `json:"cid"`
		} `json:"m"`
	}
	if err := s.call(ctx, "RemoveAttachments", map[string]any{"_jsns": nsMail, "m": map[string]any{"id": msgID, "part": strings.Join(parts, ",")}}, &rep); err != nil {
		return "", "", err
	}
	if len(rep.M) == 0 || rep.M[0].ID == "" {
		return "", "", errors.New("zimbra: RemoveAttachmentsResponse without a message")
	}
	return rep.M[0].ID, rep.M[0].CID, nil
}
