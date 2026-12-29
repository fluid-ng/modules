// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// A folder of the core is written by Mailbox/set (RFC 8621, 2.5). The core says, for a name it refuses, which of the two
// it is by its text: a name that is not one, or one a folder has already in the same place.
const nameTaken = "there already"

// folder is what the front says of the refusal of a folder's write.
func (r setRefusal) folder() error {
	switch r.Type {
	case "notFound":
		return mail.ErrNotFound
	case "forbidden", "mailboxHasChild", "mailboxHasEmail":
		return mail.ErrRefused
	case "invalidProperties":
		switch {
		case slices.Contains(r.Properties, "name") && strings.Contains(r.Description, nameTaken):
			return mail.ErrExistsAlready
		case slices.Contains(r.Properties, "name"):
			return mail.ErrNameRefused
		case slices.Contains(r.Properties, "parentId"):
			return mail.ErrRefused
		}
	}
	return &MethodError{Type: r.Type, Description: r.Description}
}

// taken says whether a folder of the account already has this name under that parent (nil: at the top), the folder
// except itself. The folders are read before the set, so that a name taken is said without asking the core; its own
// refusal, which tells the two cases by its text (zcs-ng-core, internal/mail/write.go, ErrNameTaken: « a folder of that
// name is there already »), stays as the fallback for a folder made in the meantime.
//
// The name is compared as it is written, as the core does (name = $3 in mail/write.go, the index folders_name on name): « work »
// is made beside « Work ». The inbox at the top is the one name without case (inboxName in the same file).
func (m *folderMap) taken(account string, parent any, name, except string) bool {
	if parent == nil && strings.EqualFold(name, "INBOX") {
		return true
	}
	for _, list := range [][]coreMailbox{m.boxes, m.shared} {
		for _, c := range list {
			var up any
			if c.ParentID != nil {
				up = *c.ParentID
			}
			if c.account == account && c.ID != except && up == parent && c.Name == name {
				return true
			}
		}
	}
	return false
}

// writeFolders sends one Mailbox/set to the account, and gives the first refusal of an object, once the others are done.
func (s *Store) writeFolders(ctx context.Context, j *jmapSession, account string, create, update map[string]any, destroy []string) error {
	// Folders removed with the ones under them go deepest first, and in pieces of what the core takes in one set: a
	// piece after the one before it, never together, as a folder is removed after its subfolders.
	if n := j.maxSet(); len(destroy) > n {
		for piece := range slices.Chunk(destroy, n) {
			if err := s.writeFolders(ctx, j, account, nil, nil, piece); err != nil {
				return err
			}
		}
		return nil
	}
	args := map[string]any{"accountId": account}
	if len(create) > 0 {
		args["create"] = create
	}
	if len(update) > 0 {
		args["update"] = update
	}
	if len(destroy) > 0 {
		// A folder goes with the messages only it holds (RFC 8621, 2.5), as Zimbra's deletion does.
		args["destroy"], args["onDestroyRemoveEmails"] = destroy, true
	}
	defer j.staleFolders()
	_, rs, err := s.api(ctx, []string{capCore, capMail}, call("Mailbox/set", args, "m"))
	if err != nil {
		return err
	}
	var got struct {
		NotCreated, NotUpdated, NotDestroyed map[string]setRefusal
	}
	if err := decode(rs[0], "Mailbox/set", &got); err != nil {
		return setError(err)
	}
	for _, list := range []map[string]setRefusal{got.NotCreated, got.NotUpdated, got.NotDestroyed} {
		for _, id := range slices.Sorted(maps.Keys(list)) {
			return list[id].folder()
		}
	}
	return nil
}

// folderOf finds a folder by the front's identifier.
func (s *Store) folderOf(ctx context.Context, id string) (*jmapSession, *folderMap, coreMailbox, error) {
	j, m, err := s.mailboxesHaving(ctx, func(m *folderMap) bool { _, ok := m.core(id); return ok })
	if err != nil {
		return nil, nil, coreMailbox{}, err
	}
	b, ok := m.core(id)
	if !ok {
		return nil, nil, coreMailbox{}, mail.ErrNotFound
	}
	return j, m, b, nil
}

// parentOf is the core's parentId for the front's identifier of a folder to file under: the top for "", or a folder of
// the same account as the one that moves.
func (m *folderMap) parentOf(parent string, account string) (any, error) {
	if parent == "" {
		return nil, nil
	}
	p, ok := m.core(parent)
	if !ok {
		return nil, mail.ErrNotFound
	}
	if p.account != account {
		return nil, mail.ErrRefused
	}
	return p.ID, nil
}

// CreateFolder makes a folder, under another or at the top. The core's folders hold mail: view is Zimbra's.
func (s *Store) CreateFolder(ctx context.Context, name, parent, _ string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return mail.ErrNameRefused
	}
	j, m, err := s.mailboxes(ctx)
	if err != nil {
		return err
	}
	account := j.mailAccount()
	if parent != "" {
		p, ok := m.core(parent)
		if !ok {
			return mail.ErrNotFound
		}
		account = p.account
	}
	up, err := m.parentOf(parent, account)
	if err != nil {
		return err
	}
	if m.taken(account, up, name, "") {
		return mail.ErrExistsAlready
	}
	obj := map[string]any{"name": name, "parentId": up}
	if account == j.mailAccount() {
		// Where its neighbours have been put in an order, the new folder comes last, not at the default number they have gone beyond.
		key := ""
		if p, ok := m.core(parent); ok && p.Role == nil {
			key = p.ID
		}
		if n := orderAfter(m.boxes, key); n > 0 {
			obj["sortOrder"] = n
		}
	}
	return s.writeFolders(ctx, j, account, map[string]any{"new": obj}, nil, nil)
}

// RenameFolder changes the name of a folder.
func (s *Store) RenameFolder(ctx context.Context, id, name string) error {
	return s.withRules(ctx, func() error { return s.renameFolder(ctx, id, name) })
}

func (s *Store) renameFolder(ctx context.Context, id, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return mail.ErrNameRefused
	}
	j, m, b, err := s.folderOf(ctx, id)
	if err != nil {
		return err
	}
	var up any
	if b.ParentID != nil {
		up = *b.ParentID
	}
	if m.taken(b.account, up, name, b.ID) {
		return mail.ErrExistsAlready
	}
	return s.writeFolders(ctx, j, b.account, nil, map[string]any{b.ID: map[string]any{"name": name}}, nil)
}

// MoveFolder files a folder, with all it contains, under another, or at the top when parent is empty.
func (s *Store) MoveFolder(ctx context.Context, id, parent string) error {
	return s.withRules(ctx, func() error { return s.moveFolder(ctx, id, parent) })
}

func (s *Store) moveFolder(ctx context.Context, id, parent string) error {
	j, m, b, err := s.folderOf(ctx, id)
	if err != nil {
		return err
	}
	up, err := m.parentOf(parent, b.account)
	if err != nil {
		return err
	}
	if m.taken(b.account, up, b.Name, b.ID) {
		return mail.ErrExistsAlready
	}
	return s.writeFolders(ctx, j, b.account, nil, map[string]any{b.ID: map[string]any{"parentId": up}}, nil)
}

// below lists the folders under a folder, the deepest first: what a folder removed with its subfolders is removed after.
func (m *folderMap) below(b coreMailbox) []string {
	var out []string
	var walk func(id string)
	walk = func(id string) {
		for _, list := range [][]coreMailbox{m.boxes, m.shared} {
			for _, c := range list {
				if c.account == b.account && c.ParentID != nil && *c.ParentID == id {
					walk(c.ID)
					out = append(out, c.ID)
				}
			}
		}
	}
	walk(b.ID)
	return out
}

// ActFolder applies an action to a whole folder: to the trash or out of it, for good, emptied, or a share taken off the
// list. A folder with a role (the inbox, the trash…) stays where it is.
func (s *Store) ActFolder(ctx context.Context, id string, op mail.OpFolder) error {
	return s.withRules(ctx, func() error { return s.actFolder(ctx, id, op) })
}

func (s *Store) actFolder(ctx context.Context, id string, op mail.OpFolder) error {
	if op == mail.FolderRemove {
		// A calendar of a share leaves the list as a folder does: it is unsubscribed from, intact at its owner.
		if j, c, err := s.calendarOf(ctx, id); err == nil {
			if c.acct == j.calendarsAccount() {
				return mail.ErrRefused // one's own calendar is not a share
			}
			if err := s.setCalendar(ctx, c, map[string]any{"isSubscribed": false}); err != nil {
				return err
			}
			if t, err := token(ctx); err == nil {
				s.forget(t) // the session no longer lists the account when nothing of it is subscribed to
			}
			return nil
		}
	}
	j, m, b, err := s.folderOf(ctx, id)
	if err != nil {
		return err
	}
	switch op {
	case mail.FolderTrash, mail.FolderRestore, mail.FolderDestroy, mail.FolderRemove:
		if b.Role != nil {
			return mail.ErrRefused
		}
	case mail.FolderEmpty:
	default:
		return mail.ErrNotOffered
	}
	patch := func(p map[string]any) error {
		return s.writeFolders(ctx, j, b.account, nil, map[string]any{b.ID: p}, nil)
	}
	switch op {
	case mail.FolderTrash:
		_, box := m.roles(b.account)
		trash, ok := box["trash"]
		if !ok {
			return mail.ErrNotOffered
		}
		return patch(map[string]any{"parentId": trash.ID})
	case mail.FolderRestore:
		return patch(map[string]any{"parentId": nil})
	case mail.FolderRemove:
		if !b.shared { // a share leaves the list, intact at its owner: one's own folder is not a share
			return mail.ErrRefused
		}
		return patch(map[string]any{"isSubscribed": false})
	case mail.FolderDestroy:
		return s.writeFolders(ctx, j, b.account, nil, nil, append(m.below(b), b.ID))
	}
	// Emptied: its messages, and with the trash the folders filed in it. Another folder keeps its subfolders.
	if b.Role != nil && *b.Role == "trash" {
		if below := m.below(b); len(below) > 0 {
			if err := s.writeFolders(ctx, j, b.account, nil, nil, below); err != nil {
				return err
			}
		}
	}
	return s.emptyFolder(ctx, j, b)
}

// emptyFolder takes the messages out of a folder: those it alone holds are destroyed, the others only leave it. It
// goes by pages until there is nothing left, and stops at the first refusal.
func (s *Store) emptyFolder(ctx context.Context, j *jmapSession, b coreMailbox) error {
	account := b.account
	page := min(j.maxGet(), j.maxSet())
	last := ""
	for {
		_, rs, err := s.api(ctx, []string{capCore, capMail},
			call("Email/query", map[string]any{"accountId": account, "filter": map[string]any{"inMailbox": b.ID}, "limit": page}, "q"),
			call("Email/get", map[string]any{"accountId": account, "#ids": ref("q", "Email/query", "/ids"), "properties": []string{"mailboxIds"}}, "g"))
		if err != nil {
			return err
		}
		var queried struct{}
		if err := decode(rs[0], "Email/query", &queried); err != nil {
			return setError(err)
		}
		var got struct {
			List []struct {
				ID         string          `json:"id"`
				MailboxIDs map[string]bool `json:"mailboxIds"`
			} `json:"list"`
		}
		if err := decode(rs[1], "Email/get", &got); err != nil {
			return setError(err)
		}
		if len(got.List) == 0 {
			j.staleFolders()
			return nil
		}
		if got.List[0].ID == last { // the same first message again: nothing leaves, whatever the core said
			return mail.ErrRefused
		}
		last = got.List[0].ID
		update, destroy := map[string]map[string]any{}, []string{}
		for _, e := range got.List {
			if len(e.MailboxIDs) > 1 {
				update[e.ID] = map[string]any{"mailboxIds/" + b.ID: nil}
			} else {
				destroy = append(destroy, e.ID)
			}
		}
		if err := s.setEmails(ctx, j, account2front(j, account), update, destroy); err != nil {
			return err
		}
	}
}

// account2front is the account a call names, as setEmails takes it: "" for the token's own.
func account2front(j *jmapSession, account string) string {
	if account == j.mailAccount() {
		return ""
	}
	return account
}

// MarkRead marks a whole folder as read. What is not a folder of the core (the flagged mail of every folder, a label) is
// not offered.
func (s *Store) MarkRead(ctx context.Context, folder string) error {
	j, _, b, err := s.folderOf(ctx, folder)
	if err != nil {
		return err
	}
	defer j.staleFolders()
	page := min(j.maxGet(), j.maxSet())
	last := ""
	for {
		_, rs, err := s.api(ctx, []string{capCore, capMail},
			call("Email/query", map[string]any{"accountId": b.account, "filter": map[string]any{"inMailbox": b.ID, "notKeyword": kwSeen}, "limit": page}, "q"))
		if err != nil {
			return err
		}
		var got struct {
			IDs []string `json:"ids"`
		}
		if err := decode(rs[0], "Email/query", &got); err != nil {
			return setError(err)
		}
		if len(got.IDs) == 0 {
			return nil
		}
		if got.IDs[0] == last { // the same first message again: nothing was marked, whatever the core said
			return mail.ErrRefused
		}
		last = got.IDs[0]
		update := map[string]map[string]any{}
		for _, id := range got.IDs {
			update[id] = map[string]any{"keywords/" + kwSeen: true}
		}
		if err := s.setEmails(ctx, j, account2front(j, b.account), update, nil); err != nil {
			return err
		}
	}
}
