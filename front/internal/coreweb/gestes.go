// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The keywords of the junk filter (RFC 8621, 10.4): what the user says of a message, for the filter to learn.
const (
	kwJunk    = "$junk"
	kwNotJunk = "$notjunk"
)

var errNoArchive = i18n.New("There is no archive folder: move the mail to a folder of your own.")

// maxSet is how many objects the core takes in one set (RFC 8620, 5.3: maxObjectsInSet): more are sent in several calls.
func (j *jmapSession) maxSet() int {
	if c, ok := j.Capabilities[capCore].(map[string]any); ok {
		if n, ok := c["maxObjectsInSet"].(float64); ok && n >= 1 {
			return int(n)
		}
	}
	return 500
}

// staleFolders makes the next page read the folders again: a gesture changed their counts.
func (j *jmapSession) staleFolders() {
	j.mu.Lock()
	j.folders = nil
	j.mu.Unlock()
}

// roles gives, for the account acct of the call, the role of each of its folders by the core's identifier, and the
// folder of each role.
func (m *folderMap) roles(account string) (byID map[string]string, byRole map[string]coreMailbox) {
	byID, byRole = map[string]string{}, map[string]coreMailbox{}
	for _, list := range [][]coreMailbox{m.boxes, m.shared} {
		for _, b := range list {
			if b.account != account || b.Role == nil {
				continue
			}
			byID[b.ID] = *b.Role
			byRole[*b.Role] = b
		}
	}
	return byID, byRole
}

// conversation is the messages an action reaches: a conversation's (a thread of the core), or the one message the user
// named in the list by message.
func (s *Store) conversation(ctx context.Context, j *jmapSession, acct, raw string) ([]coreMessage, error) {
	ids := []string{raw}
	if !mail.ByMessage(ctx) {
		_, rs, err := s.api(ctx, []string{capCore, capMail},
			call("Thread/get", map[string]any{"accountId": j.coreAccount(acct), "ids": []string{raw}}, "t"))
		if err != nil {
			return nil, err
		}
		var threads struct {
			List []struct {
				EmailIDs []string `json:"emailIds"`
			} `json:"list"`
		}
		if err := decode(rs[0], "Thread/get", &threads); err != nil {
			return nil, setError(err)
		}
		if len(threads.List) == 0 {
			return nil, mail.ErrNotFound
		}
		ids = threads.List[0].EmailIDs
	}
	es, _, err := s.emails(ctx, acct, ids, []string{"threadId", "mailboxIds", "keywords"})
	if err != nil {
		return nil, err
	}
	if len(es) == 0 {
		return nil, mail.ErrNotFound
	}
	return es, nil
}

// Act applies an action to conversations, as Zimbra's ConvAction does: the conversation's own copies in the folder of
// sent mail and its drafts stay where they are when it is moved, trashed or sent to junk; a destruction only reaches
// what is in the trash. In the list by message, the message named goes wherever it is (but for a destruction).
func (s *Store) Act(ctx context.Context, id string, a mail.Action, target string) error {
	if !a.Valid() {
		return mail.ErrNotOffered
	}
	j, m, err := s.mailboxesHaving(ctx, func(m *folderMap) bool {
		switch a {
		case mail.ApplyTag, mail.RemoveTag:
			_, ok := m.tagByName(target)
			return ok
		case mail.Move, mail.Restore:
			_, ok := m.core(target)
			return ok
		}
		return true
	})
	if err != nil {
		return err
	}
	defer j.staleFolders()
	did := false
	for _, one := range strings.Split(id, ",") {
		if one = strings.TrimSpace(one); one == "" {
			continue
		}
		acct, raw, err := j.accountOf(one)
		if err != nil {
			return err
		}
		if acct != "" && (a == mail.ApplyTag || a == mail.RemoveTag) {
			return mail.ErrNotOffered // the labels are the token's own: they would be put on the owner's mail under its name
		}
		es, err := s.conversation(ctx, j, acct, raw)
		if err != nil {
			return err
		}
		if a == mail.Archive && acct == "" { // the account's own mail: its Archive folder is made at the first archiving, if it has none
			if m, err = s.archiveFolder(ctx, j, m); err != nil {
				return err
			}
		}
		update, destroy, err := plan(ctx, m, j.coreAccount(acct), es, a, target)
		if err != nil {
			return err
		}
		if err := s.setEmails(ctx, j, acct, update, destroy); err != nil {
			return err
		}
		did = did || len(destroy) > 0 || a != mail.Destroy
	}
	if !did { // a destruction that found nothing in the trash: the front offers it nowhere else
		return mail.ErrNotOffered
	}
	return nil
}

// plan says what an action changes in each message of a conversation: the patches of the Emails to update, and those to
// destroy.
func plan(ctx context.Context, m *folderMap, account string, es []coreMessage, a mail.Action, target string) (update map[string]map[string]any, destroy []string, err error) {
	roleOf, box := m.roles(account)
	// What a message of the conversation is, by the folders it is in.
	in := func(e coreMessage, role string) bool {
		for id := range e.MailboxIDs {
			if roleOf[id] == role {
				return true
			}
		}
		return false
	}
	draft := func(e coreMessage) bool { return e.Keywords[kwDraft] || in(e, "drafts") }
	byMessage := mail.ByMessage(ctx)
	// stays says whether the conversation's own copy keeps its place: drafts and sent mail, but for the message named.
	stays := func(e coreMessage) bool { return !byMessage && (draft(e) || in(e, "sent")) }
	update = map[string]map[string]any{}
	set := func(e coreMessage, patch map[string]any) {
		update[e.ID] = patch
	}
	moveTo := func(b coreMailbox, skip func(coreMessage) bool, extra map[string]any) {
		for _, e := range es {
			if skip(e) || (len(e.MailboxIDs) == 1 && e.MailboxIDs[b.ID]) {
				continue
			}
			p := map[string]any{"mailboxIds": map[string]bool{b.ID: true}}
			for k, v := range extra {
				p[k] = v
			}
			set(e, p)
		}
	}
	keyword := func(name string, on bool) {
		for _, e := range es {
			if on {
				set(e, map[string]any{"keywords/" + name: true})
			} else {
				set(e, map[string]any{"keywords/" + name: nil})
			}
		}
	}
	switch a {
	case mail.Read:
		keyword(kwSeen, true)
	case mail.Unread:
		keyword(kwSeen, false)
	case mail.Flag:
		keyword(kwFlagged, true)
	case mail.Unflag:
		keyword(kwFlagged, false)
	case mail.ApplyTag, mail.RemoveTag:
		if !m.hasTags {
			return nil, nil, mail.ErrNotOffered
		}
		t, ok := m.tagByName(target)
		if !ok {
			return nil, nil, mail.ErrNotFound
		}
		keyword(t.Keyword, a == mail.ApplyTag)
	case mail.Trash:
		b, ok := box["trash"]
		if !ok {
			return nil, nil, mail.ErrNotOffered
		}
		moveTo(b, stays, nil)
	case mail.Spam:
		b, ok := box["junk"]
		if !ok {
			return nil, nil, mail.ErrNotOffered
		}
		moveTo(b, stays, map[string]any{"keywords/" + kwJunk: true, "keywords/" + kwNotJunk: nil})
	case mail.NotSpam:
		b, ok := box["inbox"]
		if !ok {
			return nil, nil, mail.ErrNotOffered
		}
		moveTo(b, func(e coreMessage) bool { return !in(e, "junk") }, map[string]any{"keywords/" + kwJunk: nil, "keywords/" + kwNotJunk: true})
	case mail.Archive:
		b, ok := box["archive"]
		if !ok {
			return nil, nil, errNoArchive
		}
		moveTo(b, func(e coreMessage) bool { return stays(e) || in(e, "trash") }, nil)
	case mail.Move, mail.Restore:
		b, ok := m.core(target)
		if !ok || b.account != account {
			return nil, nil, mail.ErrNotFound
		}
		if a == mail.Move {
			moveTo(b, func(e coreMessage) bool { return stays(e) || in(e, "trash") }, nil)
		} else {
			// Put back, as Zimbra does (« -ds »): the whole conversation but its drafts and its sent mail, from where the gesture
			// left it (the trash, junk, the archive, another folder), the trash not left out since it is from there that one comes
			// back. What leaves junk loses the mark the gesture put on it.
			for _, e := range es {
				if stays(e) || (len(e.MailboxIDs) == 1 && e.MailboxIDs[b.ID]) {
					continue
				}
				p := map[string]any{"mailboxIds": map[string]bool{b.ID: true}}
				switch {
				case roleOf[b.ID] == "junk" && e.Keywords[kwNotJunk]: // back into junk, as « not junk » took it out: marked again, and no longer marked as not junk
					p["keywords/"+kwJunk], p["keywords/"+kwNotJunk] = true, nil
				case in(e, "junk"):
					p["keywords/"+kwJunk] = nil
				}
				set(e, p)
			}
		}
	case mail.Destroy:
		update = nil
		for _, e := range es {
			if in(e, "trash") {
				destroy = append(destroy, e.ID)
			}
		}
		return nil, destroy, nil
	}
	return update, nil, nil
}

// setEmails sends the patches and the destructions, in as many calls as the core's bound on objects asks for. The first
// refusal of an object is the error, once the others are done.
func (s *Store) setEmails(ctx context.Context, j *jmapSession, acct string, update map[string]map[string]any, destroy []string) error {
	account := j.coreAccount(acct)
	var calls []invocation
	ids := make([]string, 0, len(update))
	for id := range update {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	n := 0
	for piece := range slices.Chunk(ids, j.maxSet()) {
		n++
		part := make(map[string]any, len(piece))
		for _, id := range piece {
			part[id] = update[id]
		}
		calls = append(calls, call("Email/set", map[string]any{"accountId": account, "update": part}, "u"+strconv.Itoa(n)))
	}
	for piece := range slices.Chunk(destroy, j.maxSet()) {
		calls = append(calls, call("Email/set", map[string]any{"accountId": account, "destroy": piece}, "d"+strconv.Itoa(len(calls))))
	}
	if len(calls) == 0 {
		return nil
	}
	rs, err := s.apiAll(ctx, []string{capCore, capMail}, calls...)
	if err != nil {
		return err
	}
	var first error
	for _, r := range rs {
		var got struct {
			NotUpdated   map[string]setRefusal `json:"notUpdated"`
			NotDestroyed map[string]setRefusal `json:"notDestroyed"`
		}
		if err := decode(r, "Email/set", &got); err != nil {
			return setError(err)
		}
		for _, list := range []map[string]setRefusal{got.NotUpdated, got.NotDestroyed} {
			for _, id := range slices.Sorted(maps.Keys(list)) {
				if first == nil {
					first = list[id].err()
				}
			}
		}
	}
	return first
}

// TrashMessage puts one message in the trash, not its conversation.
func (s *Store) TrashMessage(ctx context.Context, id string) error {
	return s.Act(mail.WithMessages(ctx, true), id, mail.Trash, "")
}

// Abandon discards a draft: it goes to the trash, as it does in Zimbra.
func (s *Store) Abandon(ctx context.Context, id string) error {
	return s.TrashMessage(ctx, id)
}

// setRefusal is the refusal of one object in the answer of a set (RFC 8620, 5.3).
type setRefusal struct {
	Type        string   `json:"type"`
	Description string   `json:"description"`
	Properties  []string `json:"properties"`
}

func (r setRefusal) err() error {
	switch r.Type {
	case "notFound":
		return mail.ErrNotFound
	case "forbidden":
		return mail.ErrRefused
	}
	return &MethodError{Type: r.Type, Description: r.Description}
}

// setError is what the front says of a set, or of a get before it, that the core answered with an error of the whole
// call: an account that is not there, or that the token may not write to.
func setError(err error) error {
	if me := new(MethodError); errors.As(err, &me) {
		switch me.Type {
		case "accountNotFound":
			return mail.ErrNotFound
		case "forbidden", "accountReadOnly", "accountNotSupportedByMethod":
			return mail.ErrRefused
		}
	}
	return err
}
