// SPDX-License-Identifier: AGPL-3.0-or-later

package gocore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/modeltext"
)

// errQuery is a query gocore refuses to send: a defect of the caller, never of the client, since
// the tools hand over only checked identifiers and the cursors gocore gave.
var errQuery = errors.New("gocore: query not written")

// validID is the only identifier gocore takes or gives: the core's, a uuid in lower case.
func validID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
				return false
			}
		}
	}
	return true
}

// roles are the JMAP roles the gateway knows (RFC 8621, 2): the same words as core's.
var roles = map[string]core.Role{
	"inbox": core.RoleInbox, "sent": core.RoleSent, "drafts": core.RoleDrafts, "junk": core.RoleJunk,
	"trash": core.RoleTrash, "archive": core.RoleArchive,
}

// maxDepth bounds a folder's path: a parent chain longer than this, or a loop, leaves the folder
// out.
const maxDepth = 64

// Folders reads the whole tree (Mailbox/get). Every JMAP mailbox holds mail, and none is mounted:
// a share is another account, which the socket does not show. A folder whose identifier is not the
// core's, or whose parents do not lead to the top, is left out, and so is what lies under it.
func (m *Mailbox) Folders(ctx context.Context) ([]core.Folder, error) {
	call, err := method("Mailbox/get", "f", map[string]any{"accountId": m.account.ID, "ids": nil,
		"properties": []string{"id", "name", "parentId", "role", "totalEmails"}})
	if err != nil {
		return nil, err
	}
	ans, err := m.call(ctx, call)
	if err != nil {
		return nil, err
	}
	var rep struct {
		List []struct {
			ID          string  `json:"id"`
			Name        string  `json:"name"`
			ParentID    *string `json:"parentId"`
			Role        *string `json:"role"`
			TotalEmails int     `json:"totalEmails"`
		} `json:"list"`
	}
	if err := json.Unmarshal(ans["f"], &rep); err != nil {
		return nil, fmt.Errorf("%w: Mailbox/get: unreadable answer", core.ErrUnavailable)
	}
	type node struct {
		f      core.Folder
		parent string
	}
	byID := make(map[string]*node, len(rep.List))
	for _, b := range rep.List {
		if !validID(b.ID) || byID[b.ID] != nil {
			continue
		}
		n := &node{f: core.Folder{ID: b.ID, Name: b.Name, Count: b.TotalEmails, Mail: true}}
		if b.ParentID != nil {
			n.parent = *b.ParentID
		}
		if b.Role != nil {
			n.f.Role = roles[*b.Role]
		}
		byID[b.ID] = n
	}
	out := make([]core.Folder, 0, len(byID))
	given := make(map[string]bool, len(byID)) // a second entry of the same identifier is not given twice
	for _, b := range rep.List {
		n := byID[b.ID]
		if n == nil || given[b.ID] {
			continue
		}
		given[b.ID] = true
		names := []string{n.f.Name}
		up, ok := n.parent, true
		for depth := 0; up != ""; depth++ {
			p := byID[up]
			if p == nil || depth >= maxDepth {
				ok = false
				break
			}
			names = append(names, p.f.Name)
			up = p.parent
		}
		if !ok {
			continue
		}
		slices.Reverse(names)
		f := n.f
		f.Parent, f.Path = n.parent, strings.Join(names, "/")
		out = append(out, f)
	}
	return out, nil
}

// The bounds of a search: the page, and how deep a cursor goes, as soapcore's.
const (
	maxLimit  = 100
	maxOffset = 5000
	// maxInMailbox bounds the folders a search names one by one; past it, it names the others
	// (inMailboxOtherThan), and gocore checks each hit's folders itself.
	maxInMailbox = 256
)

// Search runs one structured search, newest first (Email/query, then Email/get of its ids).
//
// The perimeter becomes the folders where a hit may be, read from the tree of the moment: In with
// everything under them, and Alone, less Exclude with everything under them. A message sits in one
// folder or more: it is a hit when one of them is among those and none lies outside the perimeter
// (Inside; nil: outside those). One folder outside keeps it out, whatever the others, as the
// perimeter's Admits does. A hit the core gives against that is dropped and counted, as a hit of a
// share on Zimbra: the tools raise the alarm.
//
// The label is a keyword (TagID): hasKeyword finds it exactly, by the identifier the grant holds.
// A TagID that cannot be a keyword is ErrLabelNotSearchable.
//
// The cursor is « offset/date »: the date of the first page's newest hit, one second past it, pins
// the following pages before it, so that mail arriving meanwhile does not shift them.
func (m *Mailbox) Search(ctx context.Context, q core.Query) (core.Page, error) {
	if q.Limit <= 0 || q.Limit > maxLimit {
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
	if q.TagID != "" && !keyword(q.TagID) {
		return core.Page{}, fmt.Errorf("gocore: %w", core.ErrLabelNotSearchable)
	}
	tree, err := m.Folders(ctx)
	if err != nil {
		return core.Page{}, err
	}
	allowed := perimeter(tree, q)
	if len(allowed) == 0 {
		return core.Page{}, nil
	}
	inside := allowed
	if q.Inside != nil {
		inside = map[string]bool{}
		for _, id := range q.Inside {
			if validID(id) {
				inside[id] = true
			}
		}
	}
	conds := clientConditions(q)
	if len(allowed) <= maxInMailbox {
		in := make([]any, 0, len(allowed))
		for _, id := range sortedKeys(allowed) {
			in = append(in, map[string]any{"inMailbox": id})
		}
		conds = append(conds, map[string]any{"operator": "OR", "conditions": in})
	} else {
		others := []string{}
		for _, f := range tree {
			if !allowed[f.ID] {
				others = append(others, f.ID)
			}
		}
		conds = append(conds, map[string]any{"inMailboxOtherThan": others})
	}
	conds = append(conds, map[string]any{"operator": "NOT",
		"conditions": []any{map[string]any{"inMailboxOtherThan": sortedKeys(inside)}}})
	if q.TagID != "" {
		conds = append(conds, map[string]any{"hasKeyword": q.TagID})
	}
	query, err := method("Email/query", "q", map[string]any{"accountId": m.account.ID,
		"filter":   map[string]any{"operator": "AND", "conditions": conds},
		"sort":     []any{map[string]any{"property": "receivedAt", "isAscending": false}},
		"position": offset, "limit": q.Limit + 1})
	if err != nil {
		return core.Page{}, err
	}
	get, err := method("Email/get", "g", map[string]any{"accountId": m.account.ID,
		"#ids":       map[string]any{"resultOf": "q", "name": "Email/query", "path": "/ids"},
		"properties": headerProperties})
	if err != nil {
		return core.Page{}, err
	}
	ans, err := m.call(ctx, query, get)
	if err != nil {
		return core.Page{}, err
	}
	var found struct {
		IDs []string `json:"ids"`
	}
	var got emails
	if json.Unmarshal(ans["q"], &found) != nil || json.Unmarshal(ans["g"], &got) != nil {
		return core.Page{}, fmt.Errorf("%w: Email/query: unreadable answer", core.ErrUnavailable)
	}
	byID := make(map[string]*emailJ, len(got.List))
	for i := range got.List {
		byID[got.List[i].ID] = &got.List[i]
	}
	more := len(found.IDs) > q.Limit
	if more {
		found.IDs = found.IDs[:q.Limit]
	}
	var page core.Page
	var newest time.Time
	for _, id := range found.IDs {
		e := byID[id]
		if e == nil {
			// Gone between the query and the reading: not a hit any more.
			continue
		}
		if newest.IsZero() {
			newest = e.ReceivedAt
		}
		h, ok := e.header(allowed, inside)
		if !ok {
			page.Dropped++
			continue
		}
		// The keyword the grant names, checked again on the hit itself.
		if q.TagID != "" && !slices.Contains(h.TagIDs, q.TagID) {
			continue
		}
		page.Items = append(page.Items, h)
	}
	if err := ctx.Err(); err != nil {
		return core.Page{}, fmt.Errorf("%w: %w", core.ErrUnavailable, err)
	}
	if next := offset + len(found.IDs); more && next < maxOffset {
		pin := q.Before
		if q.Cursor == "" && !newest.IsZero() {
			pin = newest.Truncate(time.Second).Add(time.Second)
		}
		if !pin.IsZero() {
			page.Next = strconv.Itoa(next) + "/" + strconv.FormatInt(pin.UnixMilli(), 10)
		}
	}
	return page, nil
}

func readCursor(c string) (int, time.Time, bool) {
	o, p, ok := strings.Cut(c, "/")
	if !ok || len(c) > 32 {
		return 0, time.Time{}, false
	}
	offset, err := strconv.Atoi(o)
	if err != nil || offset <= 0 || offset >= maxOffset {
		return 0, time.Time{}, false
	}
	ms, err := strconv.ParseInt(p, 10, 64)
	if err != nil || ms <= 0 {
		return 0, time.Time{}, false
	}
	return offset, time.UnixMilli(ms).UTC(), true
}

// keyword says whether s is a keyword the core takes as it is: printable ASCII without the
// characters IMAP forbids in an atom, in lower case, the core's form (RFC 8621, 4.1.1).
func keyword(s string) bool {
	return s != "" && len(s) <= 255 && printable(s) && !strings.ContainsAny(s, `(){]%*"\ `) && strings.ToLower(s) == s
}

// perimeter is the set of folders a search may find a hit in: In with what lies under them, and
// Alone, less Exclude with what lies under them. A folder the tree does not have is none.
func perimeter(tree []core.Folder, q core.Query) map[string]bool {
	children := map[string][]string{}
	known := map[string]bool{}
	for _, f := range tree {
		children[f.Parent] = append(children[f.Parent], f.ID)
		known[f.ID] = true
	}
	under := func(roots []string) map[string]bool {
		out := map[string]bool{}
		stack := slices.Clone(roots)
		for len(stack) > 0 {
			id := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if !known[id] || out[id] {
				continue
			}
			out[id] = true
			stack = append(stack, children[id]...)
		}
		return out
	}
	allowed := under(q.In)
	for _, id := range q.Alone {
		if known[id] {
			allowed[id] = true
		}
	}
	for id := range under(q.Exclude) {
		delete(allowed, id)
	}
	return allowed
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// clientConditions are the fields the client filled, as Email/query's conditions. To is To or Cc.
// The dates go out to the millisecond, in UTC: After is included and Before is not, as in the
// core.
func clientConditions(q core.Query) []any {
	var c []any
	text := func(k, v string) {
		if v != "" {
			c = append(c, map[string]any{k: v})
		}
	}
	text("text", q.Text)
	text("from", q.From)
	text("subject", q.Subject)
	if q.To != "" {
		c = append(c, map[string]any{"operator": "OR", "conditions": []any{
			map[string]any{"to": q.To}, map[string]any{"cc": q.To}}})
	}
	date := func(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.999Z") }
	if !q.After.IsZero() {
		c = append(c, map[string]any{"after": date(q.After)})
	}
	if !q.Before.IsZero() {
		c = append(c, map[string]any{"before": date(q.Before)})
	}
	if q.HasAttachment != nil {
		c = append(c, map[string]any{"hasAttachment": *q.HasAttachment})
	}
	flag := func(b *bool, kw string, when bool) {
		if b == nil {
			return
		}
		if *b == when {
			c = append(c, map[string]any{"hasKeyword": kw})
		} else {
			c = append(c, map[string]any{"notKeyword": kw})
		}
	}
	flag(q.Unread, "$seen", false)
	flag(q.Flagged, "$flagged", true)
	return c
}

// headerProperties are what a search reads of each hit.
var headerProperties = []string{"id", "threadId", "mailboxIds", "from", "to", "cc", "subject", "receivedAt",
	"keywords", "hasAttachment"}

type addressJ struct {
	Name  *string `json:"name"`
	Email string  `json:"email"`
}

// emailJ is an Email as gocore reads it.
type emailJ struct {
	ID            string          `json:"id"`
	ThreadID      string          `json:"threadId"`
	MailboxIDs    map[string]bool `json:"mailboxIds"`
	From          []addressJ      `json:"from"`
	To            []addressJ      `json:"to"`
	Cc            []addressJ      `json:"cc"`
	Subject       *string         `json:"subject"`
	ReceivedAt    time.Time       `json:"receivedAt"`
	Keywords      map[string]bool `json:"keywords"`
	HasAttachment bool            `json:"hasAttachment"`

	TextBody   []partJ           `json:"textBody"`
	HTMLBody   []partJ           `json:"htmlBody"`
	BodyValues map[string]valueJ `json:"bodyValues"`
}

type partJ struct {
	PartID *string `json:"partId"`
	Type   string  `json:"type"`
}

type valueJ struct {
	Value       string `json:"value"`
	IsTruncated bool   `json:"isTruncated"`
}

type emails struct {
	List     []emailJ `json:"list"`
	NotFound []string `json:"notFound"`
}

func addresses(l []addressJ) []core.Address {
	if len(l) == 0 {
		return nil
	}
	out := make([]core.Address, 0, len(l))
	for _, a := range l {
		var name string
		if a.Name != nil {
			name = *a.Name
		}
		out = append(out, core.Address{Name: name, Address: a.Email})
	}
	return out
}

// header is the hit as the tools take it. Its folder is the first in order of those searched
// (allowed; nil: any), and Folders names every folder it sits in, when they are several. false
// when an identifier is not the core's, when no folder is searched, or when one is not inside
// (inside; nil: any), whatever the others. The headers that sort mail are not read: Unavailable.
func (e *emailJ) header(allowed, inside map[string]bool) (core.Header, bool) {
	if !validID(e.ID) || !validID(e.ThreadID) {
		return core.Header{}, false
	}
	var folder string
	var all []string
	for _, id := range sortedKeys(e.MailboxIDs) {
		if !e.MailboxIDs[id] {
			continue
		}
		if !validID(id) || inside != nil && !inside[id] {
			return core.Header{}, false
		}
		all = append(all, id)
		if folder == "" && (allowed == nil || allowed[id]) {
			folder = id
		}
	}
	if folder == "" {
		return core.Header{}, false
	}
	h := core.Header{ID: e.ID, Thread: e.ThreadID, Folder: folder, To: addresses(e.To), Cc: addresses(e.Cc),
		Date: e.ReceivedAt, Unread: !e.Keywords["$seen"], Flagged: e.Keywords["$flagged"],
		HasAttachment: e.HasAttachment, Sort: core.SortHeaders{Unavailable: true}}
	if from := addresses(e.From); len(from) > 0 {
		h.From = from[0]
	}
	if len(all) > 1 {
		h.Folders = all
	}
	if e.Subject != nil {
		h.Subject = *e.Subject
	}
	for _, k := range sortedKeys(e.Keywords) {
		if e.Keywords[k] && !strings.HasPrefix(k, "$") && keyword(k) {
			h.Tags = append(h.Tags, k)
			h.TagIDs = append(h.TagIDs, k)
		}
	}
	return h, true
}

// TagID is the label of that name: a keyword, the same word in lower case, as the core writes
// keywords. found is false when no message of the account carries it. A name that cannot be a
// keyword is ErrLabelNotSearchable.
func (m *Mailbox) TagID(ctx context.Context, name string) (id string, found bool, err error) {
	name = strings.ToLower(name)
	if !keyword(name) {
		return "", false, fmt.Errorf("gocore: %w", core.ErrLabelNotSearchable)
	}
	call, err := method("Email/query", "t", map[string]any{"accountId": m.account.ID,
		"filter": map[string]any{"hasKeyword": name}, "limit": 1})
	if err != nil {
		return "", false, err
	}
	ans, err := m.call(ctx, call)
	if err != nil {
		return "", false, err
	}
	var found1 struct {
		IDs []string `json:"ids"`
	}
	if err := json.Unmarshal(ans["t"], &found1); err != nil {
		return "", false, fmt.Errorf("%w: Email/query: unreadable answer", core.ErrUnavailable)
	}
	return name, len(found1.IDs) > 0, nil
}

// Message reads one message (Email/get) with its text and HTML bodies, each value cut by the core
// at modeltext.MaxInput. A value cut there (isTruncated) is not the part as sent, though no longer
// than the extractor reads: the message says so (HTMLCut, TextCut), and the extractor reads a cut
// HTML as a filtered one, since a sheet past the cut may hide what comes before it.
//
// The answer has the bound of any other (maxAnswer), soapcore's on a message: two values of
// MaxInput fit in it unless JSON's escapes swell them (the core writes < > & in six bytes), and past
// it the message is unavailable, never read in part. At the door's 16 calls under way (inAll), the
// answers alone hold 256 MiB at most: half the service's MemoryMax.
//
// The text is the text/plain parts of textBody, the HTML the text/html parts of htmlBody: beside an
// HTML body, the text is its plain alternative, which the extractor compares. A message the core
// does not give is ErrNotFound; one in several folders names them all (Folders), for the perimeter
// to judge each.
func (m *Mailbox) Message(ctx context.Context, id string) (core.Message, error) {
	if !validID(id) {
		return core.Message{}, core.ErrNotFound
	}
	props := append(slices.Clone(headerProperties), "textBody", "htmlBody", "bodyValues")
	call, err := method("Email/get", "m", map[string]any{"accountId": m.account.ID, "ids": []string{id},
		"properties": props, "fetchTextBodyValues": true, "fetchHTMLBodyValues": true,
		"maxBodyValueBytes": modeltext.MaxInput})
	if err != nil {
		return core.Message{}, err
	}
	raw, err := m.call(ctx, call)
	if err != nil {
		return core.Message{}, err
	}
	var got emails
	if err := json.Unmarshal(raw["m"], &got); err != nil {
		return core.Message{}, fmt.Errorf("%w: Email/get: unreadable answer", core.ErrUnavailable)
	}
	if len(got.List) != 1 || got.List[0].ID != id {
		return core.Message{}, core.ErrNotFound
	}
	e := &got.List[0]
	h, ok := e.header(nil, nil)
	if !ok {
		return core.Message{}, core.ErrNotFound
	}
	out := core.Message{Header: h}
	html, htmlCut := e.values(e.HTMLBody, "text/html")
	text, textCut := e.values(e.TextBody, "text/plain")
	out.HTML, out.HTMLCut = strings.Join(html, "\n<hr>\n"), htmlCut
	out.Text, out.TextCut = strings.Join(text, "\n\n"), textCut
	if err := ctx.Err(); err != nil {
		return core.Message{}, fmt.Errorf("%w: %w", core.ErrUnavailable, err)
	}
	return out, nil
}

// values are the values of the parts of that type, in order; cut says one was cut by the core.
func (e *emailJ) values(parts []partJ, typ string) (out []string, cut bool) {
	for _, p := range parts {
		if p.PartID == nil || !strings.EqualFold(p.Type, typ) {
			continue
		}
		if v, ok := e.BodyValues[*p.PartID]; ok {
			out = append(out, v.Value)
			cut = cut || v.IsTruncated
		}
	}
	return out, cut
}
