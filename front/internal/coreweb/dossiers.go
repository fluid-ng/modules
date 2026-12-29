// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The front names its system folders with Zimbra's identifiers, which its pages and its links know ("2" is the
// inbox). The core's folders have identifiers of their own: the system ones, by their role, go by these, the
// others by theirs.
var roleIDs = map[string]string{"inbox": "2", "trash": "3", "junk": "4", "sent": "5", "drafts": "6"}

// coreMailbox is a Mailbox of the core (RFC 8621, 2).
type coreMailbox struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	ParentID     *string         `json:"parentId"`
	Role         *string         `json:"role"`
	SortOrder    int             `json:"sortOrder"`
	TotalEmails  int             `json:"totalEmails"`
	UnreadEmails int             `json:"unreadEmails"`
	MyRights     map[string]bool `json:"myRights"`
	IsSubscribed bool            `json:"isSubscribed"`
	account      string          // the account that holds it: the token's, or a shared one
	shared       bool            // held by an account that shares with the token's
	frontID      string
}

// folderMap says which front identifier is which folder of the core, and back.
type folderMap struct {
	boxes   []coreMailbox          // the token's own folders
	shared  []coreMailbox          // those of the accounts that share with it, by account then in the core's order
	toCore  map[string]coreMailbox // by front identifier
	toFront map[string]string      // identifier of the core (with its account, if shared: see joinID) → front identifier
	tags    []coreTag              // the account's labels, when the core has them
	hasTags bool                   // the core has labels (it may have none made)
}

func (m *folderMap) core(frontID string) (coreMailbox, bool) {
	b, ok := m.toCore[frontID]
	return b, ok
}

// front is the front's identifier of a folder of the core, in the account acct ("" for the token's own); the core's own
// (with its account) when the map does not know it.
func (m *folderMap) front(acct, coreID string) string {
	if id, ok := m.toFront[joinID(acct, coreID)]; ok {
		return id
	}
	return joinID(acct, coreID)
}

// mailboxesHaving is mailboxes, read once more when the map kept does not hold what the call needs: a folder or a label another client
// has just made is not in what this connection kept for folderTTL, and a name that is missing from it is not yet one that does not exist.
// The cache is emptied only on that miss: a page that finds what it asks reads nothing more.
func (s *Store) mailboxesHaving(ctx context.Context, has func(*folderMap) bool) (*jmapSession, *folderMap, error) {
	j, m, err := s.mailboxes(ctx)
	if err != nil || has(m) {
		return j, m, err
	}
	j.staleFolders()
	return s.mailboxes(ctx)
}

// mailboxes reads the folders of the token's own account, and keeps their map with the session.
func (s *Store) mailboxes(ctx context.Context) (*jmapSession, *folderMap, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return nil, nil, err
	}
	j.mu.Lock()
	m, at := j.folders, j.foldersAt
	j.mu.Unlock()
	if m != nil && time.Since(at) < folderTTL {
		return j, m, nil
	}
	props := []string{"name", "parentId", "role", "sortOrder", "totalEmails", "unreadEmails", "myRights", "isSubscribed"}
	sharing := j.sharedAccounts()
	calls := []invocation{call("Mailbox/get", map[string]any{"accountId": j.mailAccount(), "properties": props}, "m")}
	for i, a := range sharing {
		calls = append(calls, call("Mailbox/get", map[string]any{"accountId": a, "properties": props}, "s"+strconv.Itoa(i)))
	}
	// The labels come with the folders, when the core has them: the sidebar and the lists need both.
	using, withTags := []string{capCore, capMail}, false
	if j.offers(capTags) {
		using, withTags = append(using, capTags), true
		calls = append(calls, call("Tag/get", map[string]any{"accountId": j.mailAccount()}, "g"))
	}
	rs, err := s.apiAll(ctx, using, calls...)
	if err != nil {
		return nil, nil, err
	}
	var got struct {
		List []coreMailbox `json:"list"`
	}
	if err := decode(rs[0], "Mailbox/get", &got); err != nil {
		return nil, nil, err
	}
	m = &folderMap{toCore: map[string]coreMailbox{}, toFront: map[string]string{}, hasTags: withTags}
	if withTags {
		var labels struct {
			List []coreTag `json:"list"`
		}
		// Labels that cannot be read leave the folders as they are: the mail is there all the same.
		if decode(rs[len(rs)-1], "Tag/get", &labels) == nil {
			m.tags = labels.List
		}
	}
	for i, a := range sharing {
		// A share the owner took back between the session and this call answers accountNotFound: it is left out.
		var theirs struct {
			List []coreMailbox `json:"list"`
		}
		if i+1 >= len(rs) || decode(rs[i+1], "Mailbox/get", &theirs) != nil {
			continue
		}
		for _, b := range theirs.List {
			if !b.IsSubscribed { // the folders it did not subscribe to are for the list of shares received
				continue
			}
			b.account, b.shared, b.frontID = a, true, joinID(a, b.ID)
			m.shared = append(m.shared, b)
			m.toCore[b.frontID] = b
			m.toFront[b.frontID] = b.frontID
		}
	}
	for _, b := range got.List {
		b.account = j.mailAccount()
		b.frontID = b.ID
		if b.Role != nil {
			if id, ok := roleIDs[*b.Role]; ok {
				b.frontID = id
			}
		}
		m.boxes = append(m.boxes, b)
		m.toCore[b.frontID] = b
		m.toFront[b.ID] = b.frontID
	}
	j.mu.Lock()
	j.folders, j.foldersAt = m, time.Now()
	j.mu.Unlock()
	return j, m, nil
}

// Folders gives the sidebar's folders: the system ones, the personal ones in their tree (Depth for the indent).
func (s *Store) Folders(ctx context.Context) ([]mail.Folder, error) {
	if mail.FreshFolders(ctx) {
		if j, _, err := s.jmapSession(ctx); err == nil {
			j.staleFolders()
		}
	}
	j, m, err := s.mailboxes(ctx)
	if err != nil {
		return nil, err
	}
	l := i18n.From(ctx)
	byRole := map[string]coreMailbox{}
	for _, b := range m.boxes {
		if b.Role != nil {
			byRole[*b.Role] = b
		}
	}
	system := func(role, id, name, icon string) mail.Folder {
		f := mail.Folder{ID: id, Name: l.T(name), Icon: icon}
		if b, ok := byRole[role]; ok {
			f.ID, f.Path, f.Unread, f.Count = b.frontID, "/"+b.Name, b.UnreadEmails, b.TotalEmails
			f.Rights = rightsOf(b.MyRights)
		}
		return f
	}
	out := []mail.Folder{
		system("inbox", "2", "Inbox", "inbox"),
		{ID: "flag", Name: l.T("Flagged"), Icon: "flag"},
		system("drafts", "6", "Drafts", "draft"),
		system("sent", "5", "Sent", "sent"),
		system("archive", "archive", "Archives", "archive"),
		system("junk", "4", "Junk", "junk"),
		system("trash", "3", "Trash", "trash"),
	}
	out = append(out, personal(m.boxes)...)
	// The name a sorting rule files into, from the core's tree (Path is the front's own, in which a folder under the inbox is a root).
	rp, _ := rulePaths(m.boxes)
	for i := range out {
		if b, ok := m.core(out[i].ID); ok && !b.shared && b.account == j.mailAccount() {
			out[i].RulePath = rp[b.ID]
		}
	}
	out = append(out, sharedFolders(j, m)...)
	// The labels, by name, after the folders (Classic's order).
	var labels []mail.Folder
	for _, t := range m.tags {
		if t.shown() {
			labels = append(labels, t.folder())
		}
	}
	slices.SortStableFunc(labels, func(a, b mail.Folder) int { return strings.Compare(mail.Fold(a.Name), mail.Fold(b.Name)) })
	// A folder of the account's own is shared when the core has the sharing of folders; the web decides for the rest (a trash, a view).
	if j.sharing() {
		for i := range out {
			if b, ok := m.core(out[i].ID); ok && !b.shared && b.account == j.mailAccount() {
				out[i].CanShare = true
			}
		}
	}
	return append(out, labels...), nil
}

// sharedFolders lists what the accounts that share with the token's show of their folders, one account after another
// (by name): the folders it sees at the top of that account are the roots of the share (Link), their subfolders below
// (Share), owner and rights from the account and the folder. The core says a parent the token does not see is null, so
// such a folder is a root.
func sharedFolders(j *jmapSession, m *folderMap) []mail.Folder {
	var out []mail.Folder
	for _, acct := range j.sharedAccounts() {
		var boxes []coreMailbox
		for _, b := range m.shared {
			if b.account == acct {
				boxes = append(boxes, b)
			}
		}
		owner := j.Accounts[acct].Name
		// The folders it is subscribed to: one whose parent is not among them (it has none, the token does not see it, or
		// it is not subscribed to it) is a root.
		have := map[string]bool{}
		for _, b := range boxes {
			have[b.ID] = true
		}
		children := map[string][]coreMailbox{}
		for _, b := range boxes {
			parent := ""
			if b.ParentID != nil && have[*b.ParentID] {
				parent = *b.ParentID
			}
			children[parent] = append(children[parent], b)
		}
		for k := range children {
			slices.SortStableFunc(children[k], func(a, b coreMailbox) int {
				if a.SortOrder != b.SortOrder {
					return a.SortOrder - b.SortOrder
				}
				return strings.Compare(mail.Fold(a.Name), mail.Fold(b.Name))
			})
		}
		var walk func(parent string, depth int)
		walk = func(parent string, depth int) {
			for _, b := range children[parent] {
				f := mail.Folder{ID: b.frontID, Name: b.Name, Short: b.Name, Icon: "folder", Unread: b.UnreadEmails, Count: b.TotalEmails,
					Depth: depth, Share: true, Owner: owner, Rights: rightsOf(b.MyRights)}
				if depth == 0 {
					f.Icon, f.Link = "user", true
				}
				out = append(out, f)
				walk(b.ID, depth+1)
			}
		}
		walk("", 0)
	}
	return out
}

// personal flattens the tree of the folders that have no system role, each level in the order the core gives
// (sortOrder, then name), a folder before its children.
func personal(boxes []coreMailbox) []mail.Folder {
	children := personalChildren(boxes)
	var out []mail.Folder
	var walk func(parent, path string, depth int)
	walk = func(parent, path string, depth int) {
		for i, b := range children[parent] {
			p := path + "/" + b.Name
			out = append(out, mail.Folder{ID: b.frontID, Name: b.Name, Short: b.Name, Path: p, Icon: "folder",
				Unread: b.UnreadEmails, Count: b.TotalEmails, Depth: depth, Rights: rightsOf(b.MyRights),
				CanMoveUp: i > 0, CanMoveDown: i < len(children[parent])-1})
			walk(b.ID, p, depth+1)
		}
	}
	walk("", "", 0)
	return out
}

// personalChildren groups the personal folders by parent ("" for the roots), each group in the order the front shows them (sortOrder,
// then name): the order a folder is moved in is this one.
func personalChildren(boxes []coreMailbox) map[string][]coreMailbox {
	own := map[string]bool{}
	for _, b := range boxes {
		if b.Role == nil {
			own[b.ID] = true
		}
	}
	// A folder whose parent is not a personal folder (it has none, or it is a system folder: a subfolder of the
	// inbox) is a root of the tree the front shows.
	children := map[string][]coreMailbox{}
	for _, b := range boxes {
		if b.Role != nil {
			continue
		}
		children[parentOf(b, own)] = append(children[parentOf(b, own)], b)
	}
	for k := range children {
		slices.SortStableFunc(children[k], func(a, b coreMailbox) int {
			if a.SortOrder != b.SortOrder {
				return a.SortOrder - b.SortOrder
			}
			return strings.Compare(mail.Fold(a.Name), mail.Fold(b.Name))
		})
	}
	return children
}

// parentOf is the key of a personal folder's group in personalChildren: its parent when that is a personal folder, else "".
func parentOf(b coreMailbox, own map[string]bool) string {
	if b.ParentID != nil && own[*b.ParentID] {
		return *b.ParentID
	}
	return ""
}

// rightsOf writes the rights of a folder in Zimbra's letters, which the front reads: r read, w write (add and
// change), i insert, d delete, x create subfolders, a administer.
func rightsOf(r map[string]bool) string {
	var b strings.Builder
	for _, c := range []struct {
		right  string
		letter byte
	}{{"mayReadItems", 'r'}, {"maySetSeen", 'w'}, {"mayAddItems", 'i'}, {"mayRemoveItems", 'd'}, {"mayCreateChild", 'x'}, {"mayAdmin", 'a'}} {
		if r[c.right] {
			b.WriteByte(c.letter)
		}
	}
	return b.String()
}
