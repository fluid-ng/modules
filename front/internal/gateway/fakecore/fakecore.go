// SPDX-License-Identifier: AGPL-3.0-or-later

// Package fakecore is a core made of synthetic mailboxes in memory: for the gateway's tests, the
// abuse trials, and whoever writes a client without a mail server. It follows the core package's
// contract to the letter, perimeter included, so that what the tools check against it means
// something; Trap turns that off, to prove the tools do not rely on it.
package fakecore

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
)

// System folders keep the identifiers mailboxd gives them, so that a test reads like the real thing.
const (
	InboxID    = "2"
	TrashID    = "3"
	JunkID     = "4"
	SentID     = "5"
	DraftsID   = "6"
	ContactsID = "7"
	CalendarID = "10"
	ArchiveID  = "256"
)

// Core holds the synthetic mailboxes of several accounts.
type Core struct {
	mu        sync.Mutex
	accounts  map[string]*box
	trap      bool
	calls     Calls
	directory []core.Entry // the directory of every account (gosocket's Principal), in the order added
}

// Calls counts what the mailboxes were asked, all accounts together: what mailboxd would have seen.
type Calls struct {
	Folders, Searches, Reads int
}

type box struct {
	account  core.Account
	folders  []*core.Folder // in creation order
	byID     map[string]*core.Folder
	messages []core.Message
	byMsg    map[string]int // message ID → index in messages
	next     int            // next identifier for a user folder, a message or a card
	cards    []card         // the cards of its address book (gosocket's ContactCard), in the order added
}

// New returns a core without accounts.
func New() *Core { return &Core{accounts: map[string]*box{}} }

// SetTrap makes every search ignore the perimeter (In, Exclude, Tag): the trapped core of trial A30.
func (c *Core) SetTrap(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.trap = on
}

// Calls returns the counts so far.
func (c *Core) Calls() Calls {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// AddAccount creates an account with mailboxd's system folders.
func (c *Core) AddAccount(id, address string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := &box{account: core.Account{ID: id, Address: address}, byID: map[string]*core.Folder{}, byMsg: map[string]int{}, next: 257}
	for _, f := range []core.Folder{
		{ID: InboxID, Name: "Inbox", Role: core.RoleInbox, Mail: true},
		{ID: TrashID, Name: "Trash", Role: core.RoleTrash, Mail: true},
		{ID: JunkID, Name: "Junk", Role: core.RoleJunk, Mail: true},
		{ID: SentID, Name: "Sent", Role: core.RoleSent, Mail: true},
		{ID: DraftsID, Name: "Drafts", Role: core.RoleDrafts, Mail: true},
		{ID: ContactsID, Name: "Contacts"},
		{ID: CalendarID, Name: "Calendar"},
		{ID: ArchiveID, Name: "Archive", Role: core.RoleArchive, Mail: true},
	} {
		b.add(f)
	}
	c.accounts[id] = b
}

// FolderOption sets what a new folder is.
type FolderOption func(*core.Folder)

// Mounted makes the folder a share from another account, mounted in this one.
func Mounted(f *core.Folder) { f.Mounted = true }

// NotMail makes the folder hold something other than mail (contacts, appointments, files).
func NotMail(f *core.Folder) { f.Mail = false }

// AddFolder creates a folder under parent ("" for the top) and returns its identifier. Everything
// under a mounted folder is mounted too, as in mailboxd.
func (c *Core) AddFolder(account, parent, name string, opts ...FolderOption) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.box(account)
	f := core.Folder{ID: strconv.Itoa(b.next), Parent: parent, Name: name, Mail: true}
	b.next++
	if parent != "" {
		p, ok := b.byID[parent]
		if !ok {
			panic("fakecore: no folder " + parent)
		}
		f.Mounted = p.Mounted
	}
	for _, o := range opts {
		o(&f)
	}
	b.add(f)
	return f.ID
}

// MoveFolder puts a folder under another parent, as a user would: what was under it follows.
func (c *Core) MoveFolder(account, id, parent string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.box(account)
	f, ok := b.byID[id]
	if !ok {
		panic("fakecore: no folder " + id)
	}
	f.Parent = parent
}

// AddMessage files a message and returns its identifier. Its folder must exist; an empty Thread
// makes a conversation of its own, as mailboxd does with a negative identifier.
func (c *Core) AddMessage(account string, m core.Message) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.box(account)
	if _, ok := b.byID[m.Folder]; !ok {
		panic("fakecore: no folder " + m.Folder)
	}
	for _, f := range m.Folders {
		if _, ok := b.byID[f]; !ok {
			panic("fakecore: no folder " + f)
		}
	}
	if len(m.Folders) > 0 && !slices.Contains(m.Folders, m.Folder) {
		panic("fakecore: Folders without Folder")
	}
	if m.ID == "" {
		m.ID = strconv.Itoa(b.next)
		b.next++
	}
	if m.Thread == "" {
		m.Thread = "-" + m.ID
	}
	m.To, m.Cc, m.Tags, m.TagIDs = slices.Clone(m.To), slices.Clone(m.Cc), slices.Clone(m.Tags), slices.Clone(m.TagIDs)
	m.Folders, m.Sort = slices.Clone(m.Folders), cloneSort(m.Sort)
	b.byMsg[m.ID] = len(b.messages)
	b.messages = append(b.messages, m)
	return m.ID
}

// MoveMessage files a message elsewhere, as a user would between a search and a read.
func (c *Core) MoveMessage(account, id, folder string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.box(account)
	i, ok := b.byMsg[id]
	if !ok {
		panic("fakecore: no message " + id)
	}
	b.messages[i].Folder, b.messages[i].Folders = folder, nil
}

// Open returns the mailbox of an account; an unknown account is core.ErrNotFound.
func (c *Core) Open(_ context.Context, account string) (core.Mailbox, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.accounts[account]; !ok {
		return nil, core.ErrNotFound
	}
	return &mailbox{core: c, id: account}, nil
}

func (c *Core) box(account string) *box {
	b, ok := c.accounts[account]
	if !ok {
		panic("fakecore: no account " + account)
	}
	return b
}

func (b *box) add(f core.Folder) {
	b.folders = append(b.folders, &f)
	b.byID[f.ID] = &f
}

// under says whether folder id is root or lies below it.
func (b *box) under(id, root string) bool {
	for range len(b.folders) + 1 { // bounded: a cycle is a bug of the test, not a hang
		if id == root {
			return true
		}
		f, ok := b.byID[id]
		if !ok || f.Parent == "" {
			return false
		}
		id = f.Parent
	}
	panic("fakecore: folder cycle")
}

// reachesShare returns a mounted folder the query reaches: named in it, or under a folder of In.
// "" when there is none.
func (b *box) reachesShare(q core.Query) string {
	for _, f := range b.folders {
		if !f.Mounted {
			continue
		}
		for _, ids := range [][]string{q.In, q.Alone, q.Exclude} {
			if slices.Contains(ids, f.ID) {
				return f.ID
			}
		}
		for _, root := range q.In {
			if b.under(f.ID, root) {
				return f.ID
			}
		}
	}
	return ""
}

func (b *box) path(f *core.Folder) string {
	names := []string{f.Name}
	for p := f.Parent; p != ""; {
		pf := b.byID[p]
		names = append(names, pf.Name)
		p = pf.Parent
	}
	slices.Reverse(names)
	return strings.Join(names, "/")
}

type mailbox struct {
	core *Core
	id   string
}

func (m *mailbox) Account() core.Account {
	m.core.mu.Lock()
	defer m.core.mu.Unlock()
	return m.core.box(m.id).account
}

func (m *mailbox) Folders(ctx context.Context) ([]core.Folder, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.core.mu.Lock()
	defer m.core.mu.Unlock()
	m.core.calls.Folders++
	b := m.core.box(m.id)
	out := make([]core.Folder, 0, len(b.folders))
	for _, f := range b.folders {
		g := *f
		g.Path = b.path(f)
		g.Count = 0
		for _, msg := range b.messages {
			if slices.Contains(folders(msg), f.ID) {
				g.Count++
			}
		}
		out = append(out, g)
	}
	return out, nil
}

func (m *mailbox) Search(ctx context.Context, q core.Query) (core.Page, error) {
	if err := ctx.Err(); err != nil {
		return core.Page{}, err
	}
	m.core.mu.Lock()
	defer m.core.mu.Unlock()
	m.core.calls.Searches++
	if q.Limit <= 0 {
		return core.Page{}, fmt.Errorf("fakecore: limit %d", q.Limit)
	}
	if len(q.In)+len(q.Alone) == 0 && !m.core.trap {
		// The contract: the tools always say where to search.
		return core.Page{}, fmt.Errorf("fakecore: a search without In or Alone")
	}
	if share := m.core.box(m.id).reachesShare(q); share != "" && !m.core.trap {
		// The contract: no term names a mounted share, nor takes in a folder one lies under.
		return core.Page{}, fmt.Errorf("fakecore: the query reaches the mounted share %s", share)
	}
	offset := 0
	if q.Cursor != "" {
		n, err := strconv.Atoi(q.Cursor)
		if err != nil || n < 0 {
			return core.Page{}, fmt.Errorf("fakecore: bad cursor")
		}
		offset = n
	}
	b := m.core.box(m.id)
	var hits []core.Header
	for _, msg := range b.messages {
		if (m.core.trap || b.inPerimeter(msg, q)) && matches(msg, q) {
			hits = append(hits, msg.Header)
		}
	}
	slices.SortStableFunc(hits, func(x, y core.Header) int {
		if c := y.Date.Compare(x.Date); c != 0 {
			return c
		}
		return strings.Compare(x.ID, y.ID)
	})
	page := core.Page{}
	if offset < len(hits) {
		end := min(offset+q.Limit, len(hits))
		for _, h := range hits[offset:end] {
			h.To, h.Cc, h.Tags, h.TagIDs = slices.Clone(h.To), slices.Clone(h.Cc), slices.Clone(h.Tags), slices.Clone(h.TagIDs)
			h.Folders, h.Sort = slices.Clone(h.Folders), cloneSort(h.Sort)
			page.Items = append(page.Items, h)
		}
		if end < len(hits) {
			page.Next = strconv.Itoa(end)
		}
	}
	return page, nil
}

func (m *mailbox) Message(ctx context.Context, id string) (core.Message, error) {
	if err := ctx.Err(); err != nil {
		return core.Message{}, err
	}
	m.core.mu.Lock()
	defer m.core.mu.Unlock()
	m.core.calls.Reads++
	b := m.core.box(m.id)
	i, ok := b.byMsg[id]
	if !ok {
		return core.Message{}, core.ErrNotFound
	}
	msg := b.messages[i]
	msg.To, msg.Cc, msg.Tags, msg.TagIDs = slices.Clone(msg.To), slices.Clone(msg.Cc), slices.Clone(msg.Tags),
		slices.Clone(msg.TagIDs)
	msg.Folders, msg.Sort = slices.Clone(msg.Folders), cloneSort(msg.Sort)
	return msg, nil
}

// cloneSort copies the values of a message's sort headers: what the core keeps is its own.
func cloneSort(s core.SortHeaders) core.SortHeaders {
	for _, v := range []*[]string{&s.MessageID, &s.InReplyTo, &s.ListID, &s.ListUnsubscribe, &s.AutoSubmitted,
		&s.Precedence, &s.DeliveredTo} {
		*v = slices.Clone(*v)
	}
	return s
}

// folders are the folders a message sits in: Folders, or Folder alone.
func folders(m core.Message) []string {
	if len(m.Folders) > 0 {
		return m.Folders
	}
	return []string{m.Folder}
}

// inPerimeter: one folder of the message is searched, and every one is inside (Inside; nil:
// searched), as the Go core's search keeps out a message with one folder outside.
func (b *box) inPerimeter(msg core.Message, q core.Query) bool {
	some := false
	for _, f := range folders(msg) {
		searched := b.searched(f, q)
		if q.Inside == nil && !searched || q.Inside != nil && !slices.Contains(q.Inside, f) {
			return false
		}
		some = some || searched
	}
	return some && (q.TagID == "" || slices.Contains(msg.TagIDs, q.TagID))
}

// searched: the folder is in Alone, or under a folder of In, and not under one of Exclude.
func (b *box) searched(folder string, q core.Query) bool {
	for _, root := range q.Exclude {
		if b.under(folder, root) {
			return false
		}
	}
	in := slices.Contains(q.Alone, folder)
	for _, root := range q.In {
		in = in || b.under(folder, root)
	}
	return in
}

// matches applies the client's fields. Text, names and subjects match case-insensitively, by
// substring: a fake needs no stemming, and the tools promise none.
func matches(msg core.Message, q core.Query) bool {
	contains := func(hay, needle string) bool {
		return strings.Contains(strings.ToLower(hay), strings.ToLower(needle))
	}
	addr := func(as []core.Address, needle string) bool {
		return slices.ContainsFunc(as, func(a core.Address) bool { return contains(a.Name, needle) || contains(a.Address, needle) })
	}
	switch {
	case q.Text != "" && !contains(msg.Subject, q.Text) && !contains(msg.Text, q.Text) && !contains(msg.HTML, q.Text):
		return false
	case q.From != "" && !addr([]core.Address{msg.From}, q.From):
		return false
	case q.To != "" && !addr(msg.To, q.To) && !addr(msg.Cc, q.To):
		return false
	case q.Subject != "" && !contains(msg.Subject, q.Subject):
		return false
	case !q.After.IsZero() && msg.Date.Before(q.After):
		return false
	case !q.Before.IsZero() && !msg.Date.Before(q.Before):
		return false
	case q.HasAttachment != nil && *q.HasAttachment != msg.HasAttachment:
		return false
	case q.Unread != nil && *q.Unread != msg.Unread:
		return false
	case q.Flagged != nil && *q.Flagged != msg.Flagged:
		return false
	}
	return true
}

// Date is a helper for synthetic messages: a day at noon, in UTC.
func Date(year int, month time.Month, day int) time.Time {
	return time.Date(year, month, day, 12, 0, 0, 0, time.UTC)
}
