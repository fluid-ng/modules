// SPDX-License-Identifier: AGPL-3.0-or-later

package soapcore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html/charset"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/soapcore/wire"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

// The system folders, by their fixed identifiers in every Zimbra mailbox (Mailbox.ID_FOLDER_*).
const (
	rootID  = "1"
	inboxID = "2"
	trashID = "3"
	junkID  = "4"
	sentID  = "5"
	draftID = "6"
)

// archiveNames are the names the front gives its archive folder, at the top of the tree.
var archiveNames = []string{"Archives", "Archive"}

type folderZ struct {
	ID     string    `json:"id"`
	Name   string    `json:"name"`
	View   string    `json:"view"`
	N      whole     `json:"n"`
	Folder []folderZ `json:"folder"`
	Link   []folderZ `json:"link"`
}

// maxFolders bounds the tree read: a mailbox with more is read up to there, its other folders out
// of reach of the tools rather than a call that never ends.
const maxFolders = 10000

// Folders reads the whole tree, every view, without following mounted shares: a share appears as
// the folder it is mounted on, marked Mounted, and so does what is listed under it, but for a
// folder by the sharing account's identifier, left out with its subfolders. The perimeter places
// the shares by this tree (trial 14j): a tree that cannot be read whole is refused, ErrUnavailable,
// whether it goes past maxFolders or 64 levels, or holds, outside a share, an identifier that is
// not the account's own or the root again.
func (m *Mailbox) Folders(ctx context.Context) ([]core.Folder, error) {
	var rep struct {
		Folder []folderZ `json:"folder"`
	}
	if err := m.call(ctx, wire.GetFolder, nil, &rep); err != nil {
		return nil, err
	}
	if len(rep.Folder) != 1 || rep.Folder[0].ID != rootID {
		return nil, fmt.Errorf("%w: GetFolder without the root", core.ErrUnavailable)
	}
	var out []core.Folder
	whole := true
	var walk func(children []folderZ, parent, path string, mounted bool, depth int)
	walk = func(children []folderZ, parent, path string, mounted bool, depth int) {
		for i := range children {
			f := &children[i]
			switch {
			case mounted && !validID(f.ID):
				continue
			case len(out) >= maxFolders || depth > 64 || !validID(f.ID) || f.ID == rootID:
				whole = false
				return
			}
			p := f.Name
			if path != "" {
				p = path + "/" + f.Name
			}
			out = append(out, core.Folder{ID: f.ID, Parent: parent, Name: f.Name, Path: p, Role: role(f, parent),
				Count: int(f.N), Mail: f.View == "" || f.View == "message" || f.View == "conversation", Mounted: mounted})
			walk(f.Folder, f.ID, p, mounted, depth+1)
			walk(f.Link, f.ID, p, true, depth+1)
		}
	}
	root := &rep.Folder[0]
	walk(root.Folder, "", "", false, 0)
	walk(root.Link, "", "", true, 0)
	if !whole {
		return nil, fmt.Errorf("%w: GetFolder: the tree cannot be read whole", core.ErrUnavailable)
	}
	return out, nil
}

func role(f *folderZ, parent string) core.Role {
	switch f.ID {
	case inboxID:
		return core.RoleInbox
	case trashID:
		return core.RoleTrash
	case junkID:
		return core.RoleJunk
	case sentID:
		return core.RoleSent
	case draftID:
		return core.RoleDrafts
	}
	if parent == "" && localID.MatchString(f.ID) {
		for _, n := range archiveNames {
			if strings.EqualFold(f.Name, n) {
				return core.RoleArchive
			}
		}
	}
	return core.RoleNone
}

type addressZ struct {
	T string `json:"t"` // f from, t to, c cc, ...
	A string `json:"a"`
	P string `json:"p"`
}

type msgZ struct {
	ID  string     `json:"id"`
	CID string     `json:"cid"`
	L   string     `json:"l"`
	D   whole      `json:"d"`
	F   string     `json:"f"`
	Su  string     `json:"su"`
	T   string     `json:"t"`  // identifiers of the labels, joined by commas
	TN  string     `json:"tn"` // names of the labels, joined by commas, escaped (TagUtil.encodeTags)
	E   []addressZ `json:"e"`
	MP  []partZ    `json:"mp"`
}

func (z *msgZ) header() core.Header {
	h := core.Header{ID: z.ID, Folder: z.L, Subject: z.Su, Date: time.UnixMilli(int64(z.D)),
		Unread: strings.Contains(z.F, "u"), Flagged: strings.Contains(z.F, "f"), HasAttachment: strings.Contains(z.F, "a")}
	// A message alone has a negative conversation, its own identifier negated, which is not a valid
	// identifier: no conversation to name.
	if validID(z.CID) {
		h.Thread = z.CID
	}
	for _, e := range z.E {
		a := core.Address{Name: e.P, Address: e.A}
		switch e.T {
		case "f":
			h.From = a
		case "t":
			h.To = append(h.To, a)
		case "c":
			h.Cc = append(h.Cc, a)
		}
	}
	h.Tags = zimbra.TagNames(z.TN)
	h.TagIDs = tagIDs(z.T)
	return h
}

// tagIDs reads t, the labels' identifiers that Zimbra joins by commas. Zimbra computes it from the
// names when it answers (TagUtil.getTagIdString) and leaves out a label it does not find by its
// name: such a label is not identified, and a perimeter by label does not admit the message. An
// identifier not in the decimal form Zimbra writes is left out too.
func tagIDs(t string) []string {
	var out []string
	for _, id := range strings.Split(t, ",") {
		if n, err := strconv.Atoi(id); err == nil && n > 0 && strconv.Itoa(n) == id && len(id) <= 10 {
			out = append(out, id)
		}
	}
	return out
}

// tagName looks up the current name of a label by its identifier, for a search to carry it: the
// search language finds labels by name only. found is false when the account has no such label.
func (m *Mailbox) tagName(ctx context.Context, id string) (name string, found bool, err error) {
	var rep struct {
		Tag []struct {
			ID   whole  `json:"id"`
			Name string `json:"name"`
		} `json:"tag"`
	}
	if err := m.call(ctx, wire.GetTag, nil, &rep); err != nil {
		return "", false, err
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || strconv.FormatInt(n, 10) != id {
		return "", false, nil
	}
	matches := 0
	for _, t := range rep.Tag {
		if int64(t.ID) == n {
			name, matches = t.Name, matches+1
		}
	}
	switch matches {
	case 0:
		return "", false, nil
	case 1:
		return name, true, nil
	}
	return "", false, fmt.Errorf("%w: GetTag names label %s %d times", core.ErrUnavailable, id, matches)
}

// TagID looks up a label by its exact name, for the administrator's command that writes a grant:
// the grant keeps the identifier, never the name. found is false when no label has this name, case
// included. A label whose name a search cannot carry is refused with ErrLabelNotSearchable, as
// Search would refuse it at every call.
func (m *Mailbox) TagID(ctx context.Context, name string) (id string, found bool, err error) {
	var rep struct {
		Tag []struct {
			ID   whole  `json:"id"`
			Name string `json:"name"`
		} `json:"tag"`
	}
	if err := m.call(ctx, wire.GetTag, nil, &rep); err != nil {
		return "", false, err
	}
	var ids []string
	for _, t := range rep.Tag {
		if t.Name == name {
			ids = append(ids, strconv.FormatInt(int64(t.ID), 10))
		}
	}
	switch {
	case len(ids) == 0:
		return "", false, nil
	case len(ids) > 1:
		return "", false, fmt.Errorf("%w: GetTag gives %d labels of one name", core.ErrUnavailable, len(ids))
	case ids[0] != strings.Join(tagIDs(ids[0]), ""):
		return "", false, fmt.Errorf("%w: GetTag gives an identifier out of shape", core.ErrUnavailable)
	case !quotable(name):
		return "", false, fmt.Errorf("soapcore: %w", core.ErrLabelNotSearchable)
	}
	return ids[0], true, nil
}

// Paging. A cursor is « offset/pin »: pin is the upper date bound the first page saw, so that mail
// arriving meanwhile does not shift the next pages. Past maxOffset, no next page: a client refines
// its search instead, and mailboxd is not made to skip ever more results.
const maxOffset = 5000

// Search runs one structured search, newest first. The hits carry From and To (recip=2): Cc comes
// with Message.
func (m *Mailbox) Search(ctx context.Context, q core.Query) (core.Page, error) {
	if q.Limit <= 0 || q.Limit > 100 {
		return core.Page{}, errQuery
	}
	offset := 0
	if q.Cursor != "" {
		o, pin, ok := readCursor(q.Cursor)
		if !ok {
			return core.Page{}, errQuery
		}
		offset = o
		if q.Before.IsZero() || pin.Before(q.Before) {
			q.Before = pin
		}
	}
	// The label goes into the search by its name of the moment. The tools check every hit again by
	// the label's identifier: a label renamed meanwhile, and another one given its old name, do
	// not let a message through.
	var tag string
	if q.TagID != "" {
		name, found, err := m.tagName(ctx, q.TagID)
		switch {
		case err != nil:
			return core.Page{}, err
		case !found:
			return core.Page{}, nil
		case !quotable(name):
			return core.Page{}, fmt.Errorf("soapcore: %w", core.ErrLabelNotSearchable)
		}
		tag = name
	}
	query, err := buildQuery(q, tag)
	if errors.Is(err, errNothing) {
		return core.Page{}, nil
	}
	if err != nil {
		return core.Page{}, err
	}
	var rep struct {
		M    []msgZ `json:"m"`
		More bool   `json:"more"`
	}
	err = m.call(ctx, wire.Search, map[string]any{"types": "message", "sortBy": "dateDesc",
		"limit": q.Limit, "offset": offset, "recip": "2", "query": query}, &rep)
	if err != nil {
		return core.Page{}, err
	}
	var page core.Page
	for i := range rep.M {
		if len(page.Items) == q.Limit {
			break
		}
		// A share's message, or an identifier soapcore does not know: never returned, but counted,
		// so that the tools raise the alarm.
		if !validID(rep.M[i].ID) || !validID(rep.M[i].L) {
			page.Dropped++
			continue
		}
		h := rep.M[i].header()
		// Zimbra finds a label by its name: another label given the name meanwhile, or, in a
		// mounted share, the sharing account's label of that name (TagQuery), matches too. A hit
		// without the label's identifier does not carry the label.
		if q.TagID != "" && !slices.Contains(h.TagIDs, q.TagID) {
			continue
		}
		page.Items = append(page.Items, h)
	}
	// The headers that sort mail, from each hit's header block. A call ended meanwhile is
	// unavailable, as before.
	ids := make([]string, len(page.Items))
	for i := range page.Items {
		ids[i] = page.Items[i].ID
	}
	for i, sorts := range m.readSorts(ctx, ids) {
		page.Items[i].Sort = sorts
	}
	if err := ctx.Err(); err != nil {
		return core.Page{}, fmt.Errorf("%w: %w", core.ErrUnavailable, err)
	}
	if next := offset + len(rep.M); rep.More && len(rep.M) > 0 && next < maxOffset {
		pin := q.Before
		if q.Cursor == "" {
			// The first hit is the newest: one second past it, as before: excludes its bound.
			pin = time.UnixMilli(int64(rep.M[0].D)).Add(time.Second)
		}
		page.Next = strconv.Itoa(next) + "/" + strconv.FormatInt(pin.UnixMilli(), 10)
	}
	return page, nil
}

func readCursor(c string) (int, time.Time, bool) {
	o, p, ok := strings.Cut(c, "/")
	if !ok {
		return 0, time.Time{}, false
	}
	offset, err1 := strconv.Atoi(o)
	pin, err2 := strconv.ParseInt(p, 10, 64)
	if err1 != nil || err2 != nil || offset <= 0 || offset >= maxOffset || pin <= 0 || o != strconv.Itoa(offset) {
		return 0, time.Time{}, false
	}
	return offset, time.UnixMilli(pin), true
}

type partZ struct {
	Part    string  `json:"part"`
	CT      string  `json:"ct"`
	Body    flag    `json:"body"`
	Content string  `json:"content"`
	MP      []partZ `json:"mp"`
}

// whole accepts the two forms a number takes in Zimbra's JSON: 1730000000000 and "1730000000000".
type whole int64

func (w *whole) UnmarshalJSON(b []byte) error {
	v := strings.Trim(string(b), `"`)
	if v == "" || v == "null" {
		return nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return fmt.Errorf("soapcore: unreadable number %.20q", b)
	}
	*w = whole(n)
	return nil
}

// flag accepts the forms a boolean takes in Zimbra's JSON: true, 1, "1", "true".
type flag bool

func (f *flag) UnmarshalJSON(b []byte) error {
	v := strings.Trim(string(b), `"`)
	*f = v == "true" || v == "1"
	return nil
}

// Bounds on reading one message: the extractor reads at most maxBody of each part, and a message
// reads at most maxParts parts and maxMessage in all.
const (
	maxBody    = 8 << 20
	maxParts   = 8
	maxMessage = 16 << 20
)

// Message reads one message. The HTML is the original one, as sent, part by part, like the front's
// reading pane: Zimbra's own version is filtered, and the extractor must judge what the reader
// sees. When an original part cannot be read, Zimbra's version stands in. The text is the
// text/plain body, or, beside an HTML body, its plain alternative, which the extractor compares.
func (m *Mailbox) Message(ctx context.Context, id string) (core.Message, error) {
	if !validID(id) {
		return core.Message{}, core.ErrNotFound
	}
	var rep struct {
		M []msgZ `json:"m"`
	}
	err := m.call(ctx, wire.GetMsg, map[string]any{
		"m": map[string]any{"id": id, "html": 1, "neuter": 0, "needExp": 1, "max": maxBody}}, &rep)
	if err != nil {
		return core.Message{}, err
	}
	// A message in a folder that is not the account's own is not this account's to read.
	if len(rep.M) != 1 || !validID(rep.M[0].L) {
		return core.Message{}, core.ErrNotFound
	}
	z := &rep.M[0]
	out := core.Message{Header: z.header()}
	out.Sort = m.readSorts(ctx, []string{id})[0]

	// The plain alternative of an HTML body is the text/plain part of the nearest
	// multipart/alternative above it, the HTML being often one level down, in a multipart/related
	// with its images.
	var html, htmlParts, text, alternatives []string
	var walk func(parts, alternative []partZ, depth int)
	walk = func(parts, alternative []partZ, depth int) {
		if depth > 32 {
			return
		}
		for i := range parts {
			p := &parts[i]
			ct := strings.ToLower(p.CT)
			switch {
			// An attached message is an attachment: its parts carry no body flag.
			case ct == "message/rfc822":
			case len(p.MP) > 0:
				if ct == "multipart/alternative" {
					walk(p.MP, p.MP, depth+1)
				} else {
					walk(p.MP, alternative, depth+1)
				}
			case bool(p.Body) && ct == "text/html":
				html = append(html, p.Content)
				htmlParts = append(htmlParts, p.Part)
				for j := range alternative {
					a := &alternative[j]
					if strings.EqualFold(a.CT, "text/plain") && a.Part != "" && !slices.Contains(alternatives, a.Part) {
						alternatives = append(alternatives, a.Part)
					}
				}
			case bool(p.Body) && ct == "text/plain":
				text = append(text, p.Content)
			}
		}
	}
	walk(z.MP, nil, 0)

	room := maxMessage
	if len(html) > 0 {
		out.HTML, out.Filtered = strings.Join(html, "\n<hr>\n"), true
		if original, ok := m.parts(ctx, id, htmlParts, &room); ok {
			out.HTML, out.Filtered = strings.Join(original, "\n<hr>\n"), false
		}
		if alt, ok := m.parts(ctx, id, alternatives, &room); ok {
			out.Text = strings.Join(alt, "\n\n")
		}
	} else {
		out.Text = strings.Join(text, "\n\n")
	}
	if err := ctx.Err(); err != nil {
		return core.Message{}, fmt.Errorf("%w: %w", core.ErrUnavailable, err)
	}
	return out, nil
}

// parts reads parts as they were sent, in UTF-8, within the room left. All or nothing: a body
// with one part missing would be another body.
func (m *Mailbox) parts(ctx context.Context, id string, parts []string, room *int) ([]string, bool) {
	if len(parts) == 0 || len(parts) > maxParts {
		return nil, false
	}
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			return nil, false
		}
		body, err := m.part(ctx, id, p, min(maxBody, *room))
		if err != nil {
			if errors.Is(err, ErrSession) {
				m.lost.Store(true)
			}
			return nil, false
		}
		*room -= len(body)
		out = append(out, body)
	}
	return out, true
}

var errTooLarge = errors.New("soapcore: part too large")

func (m *Mailbox) part(ctx context.Context, id, part string, limit int) (string, error) {
	blob, err := m.core.mail.Download(ctx, m.token, id, part)
	if err != nil {
		return "", translate(ctx, err)
	}
	defer blob.Body.Close()
	ct, _, err := mime.ParseMediaType(blob.Type)
	if err != nil || !strings.HasPrefix(ct, "text/") {
		return "", fmt.Errorf("soapcore: part %s is %q", part, blob.Type)
	}
	decoded, err := charset.NewReader(blob.Body, blob.Type)
	if err != nil {
		return "", err
	}
	b, err := io.ReadAll(io.LimitReader(decoded, int64(limit)+1))
	if err != nil {
		return "", err
	}
	if len(b) > limit {
		return "", errTooLarge
	}
	return string(b), nil
}
