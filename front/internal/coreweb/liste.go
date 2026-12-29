// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"crypto/sha256"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The keywords of a message (RFC 8621, 4.1.1).
const (
	kwSeen      = "$seen"
	kwDraft     = "$draft"
	kwFlagged   = "$flagged"
	kwMDNSent   = "$mdnsent"
	kwAnswered  = "$answered"
	kwForwarded = "$forwarded"
)

// coreAddress is an address of a header (RFC 8621, 4.1.2.3).
type coreAddress struct {
	Name  *string `json:"name"`
	Email string  `json:"email"`
}

func (a coreAddress) name() string {
	if a.Name != nil && *a.Name != "" {
		return *a.Name
	}
	return a.Email
}

// coreEmail is an Email of the core, with the properties the list reads.
type coreEmail struct {
	ID            string          `json:"id"`
	ThreadID      string          `json:"threadId"`
	MailboxIDs    map[string]bool `json:"mailboxIds"`
	Keywords      map[string]bool `json:"keywords"`
	From          []coreAddress   `json:"from"`
	Subject       string          `json:"subject"`
	ReceivedAt    string          `json:"receivedAt"`
	HasAttachment bool            `json:"hasAttachment"`
	Preview       string          `json:"preview"`
	// What a list reads of the importance (RFC 8621, 4.1.3): the raw fields, as the core keeps them from the arrival (importance.go).
	XPriority        string `json:"header:X-Priority:asText"`
	ImportanceHeader string `json:"header:Importance:asText"`

	acct string // the shared account it was read in; "" for the token's own
}

func (e coreEmail) unread() bool { return !e.Keywords[kwSeen] && !e.Keywords[kwDraft] }

func (e coreEmail) date() time.Time {
	t, _ := time.Parse(time.RFC3339, e.ReceivedAt)
	return t
}

// sendersOf summarizes the authors the way an inbox does: the names of the first three, without duplicates; the
// address and the initials are the first author's.
func sendersOf(from []coreAddress) (names, email, initials string) {
	var l []string
	seen := map[string]bool{}
	for _, a := range from {
		if seen[a.Email] {
			continue
		}
		seen[a.Email] = true
		if email == "" {
			n := ""
			if a.Name != nil {
				n = *a.Name
			}
			email, initials = a.Email, mail.Initials(n, a.Email)
		}
		if len(l) < 3 {
			l = append(l, a.name())
		}
	}
	return strings.Join(l, ", "), email, initials
}

// ref points a method call at the answer of an earlier one in the same request (RFC 8620, 3.7).
func ref(call, name, path string) map[string]string {
	return map[string]string{"resultOf": call, "name": name, "path": path}
}

// listFilter is the condition of a list: a folder (or the flagged mail of all), and the filter of the page.
func (s *Store) listFilter(m *folderMap, folderID string, f mail.Filter) (filter map[string]any, acct string, ok bool) {
	var conds []map[string]any
	switch folderID {
	case "flag":
		conds = append(conds, map[string]any{"hasKeyword": kwFlagged})
	default:
		if t, isTag := m.tagByFolder(folderID); isTag { // a label: the mail of all the folders that wears it
			conds = append(conds, map[string]any{"hasKeyword": t.Keyword})
			break
		}
		b, found := m.core(folderID)
		if !found {
			return nil, "", false
		}
		acct = b.account
		if !b.shared {
			acct = ""
		}
		conds = append(conds, map[string]any{"inMailbox": b.ID})
	}
	switch f {
	case mail.UnreadOnly:
		conds = append(conds, map[string]any{"notKeyword": kwSeen})
	case mail.WithAttachment:
		conds = append(conds, map[string]any{"hasAttachment": true})
	}
	if len(conds) == 1 {
		return conds[0], acct, true
	}
	all := make([]any, len(conds))
	for i, c := range conds {
		all[i] = c
	}
	return map[string]any{"operator": "AND", "conditions": all}, acct, true
}

// List reads a page of a folder: conversations (a thread of the core, shown by its newest message of the folder),
// or the messages one by one when the account lists so. One request gives the page and the threads of its messages;
// the messages of those threads are read next, in pieces of what the core gives in one get, for the count and the
// unread of each conversation, as a conversation is seen from this folder (see visibles).
func (s *Store) List(ctx context.Context, folderID string, f mail.Filter, offset, limit int) ([]mail.Conversation, error) {
	j, m, err := s.mailboxes(ctx)
	if err != nil {
		return nil, err
	}
	filter, acct, ok := s.listFilter(m, folderID, f)
	if !ok {
		// A folder that is not there (the archive nobody made yet): an empty list, not a failure.
		return nil, nil
	}
	return s.page(ctx, j, m, acct, filter, folderID, offset, limit)
}

// page reads the conversations (or the messages) that a filter selects, newest first. folderID is the folder they are
// seen from: "" for a search, where each is shown in its own folder.
func (s *Store) page(ctx context.Context, j *jmapSession, m *folderMap, acct string, filter map[string]any, folderID string, offset, limit int) ([]mail.Conversation, error) {
	out, err := s.pageMarked(ctx, j, m, acct, filter, folderID, offset, limit, true)
	if err != nil && keptFieldsFailed(err) {
		refused := isInvalidArguments(err)
		// The core could not give the importance (it reads a file to say it, and one is lost or the room is taken): the page is read again
		// without it, whole, with no mark.
		again, err2 := s.pageMarked(ctx, j, m, acct, filter, folderID, offset, limit, false)
		if err2 == nil && refused {
			s.marksRefused.say(sha256.Sum256([]byte(mail.Token(ctx)))) // the core refused the fields and not the list: said once for the connection (its cookie)
		}
		return again, err2
	}
	return out, err
}

// pageMarked is page, with the importance of the messages read in the same requests (marks), or without it.
func (s *Store) pageMarked(ctx context.Context, j *jmapSession, m *folderMap, acct string, filter map[string]any, folderID string, offset, limit int, marks bool) ([]mail.Conversation, error) {
	account := j.coreAccount(acct)
	byMessage := mail.ByMessage(ctx)
	limit = min(limit, j.maxGet())
	calls := []invocation{
		call("Email/query", map[string]any{"accountId": account, "filter": filter, "position": offset, "limit": limit,
			"sort": []map[string]any{{"property": "receivedAt", "isAscending": false}}, "collapseThreads": !byMessage}, "q"),
		call("Email/get", map[string]any{"accountId": account, "#ids": ref("q", "Email/query", "/ids"),
			"properties": withMarks([]string{"threadId", "mailboxIds", "keywords", "from", "subject", "receivedAt", "hasAttachment", "preview"}, marks)}, "e"),
	}
	if !byMessage {
		calls = append(calls, call("Thread/get", map[string]any{"accountId": account, "#ids": ref("e", "Email/get", "/list/*/threadId")}, "t"))
	}
	_, rs, err := s.api(ctx, []string{capCore, capMail}, calls...)
	if err != nil {
		return nil, err
	}
	// The query first: a line the core refuses fails it, and what follows by back reference only says it too.
	var queried struct{}
	if err := decode(rs[0], "Email/query", &queried); err != nil {
		return nil, searchError(err)
	}
	var heads struct {
		List []coreEmail `json:"list"`
	}
	if err := decode(rs[1], "Email/get", &heads); err != nil {
		return nil, err
	}
	whole := map[string][]coreMessage{}
	if !byMessage && len(heads.List) > 0 {
		var threads struct {
			List []struct {
				EmailIDs []string `json:"emailIds"`
			} `json:"list"`
		}
		if err := decode(rs[2], "Thread/get", &threads); err != nil {
			return nil, err
		}
		var ids []string
		for _, t := range threads.List {
			ids = append(ids, t.EmailIDs...)
		}
		all, _, err := s.emails(ctx, acct, ids, withMarks([]string{"threadId", "mailboxIds", "keywords", "hasAttachment"}, marks))
		if err != nil {
			return nil, err
		}
		for _, e := range all {
			whole[e.ThreadID] = append(whole[e.ThreadID], e)
		}
	}
	out := make([]mail.Conversation, 0, len(heads.List))
	for _, e := range heads.List {
		e.acct = acct
		names, email, ini := sendersOf(e.From)
		c := mail.Conversation{ID: joinID(acct, e.ThreadID), FolderID: cmpFolder(m, e, folderID), From: names, Email: email, Initials: ini, Subject: e.Subject,
			Snippet: e.Preview, Date: e.date(), Count: 1, Unread: e.unread(), Flagged: e.Keywords[kwFlagged], HasAtt: e.HasAttachment, Importance: e.importance()}
		kws := []map[string]bool{e.Keywords} // the labels of the conversation: those its messages wear
		if byMessage {
			c.ID = joinID(acct, e.ID)
		} else if all := whole[e.ThreadID]; len(all) > 0 {
			kws = kws[:0]
			var imps []mail.Importance // those of the messages the conversation shows
			c.Count = 0
			c.Unread, c.Flagged, c.HasAtt = false, false, false
			for _, x := range all {
				if discarded(firstFolder(m, acct, x.MailboxIDs, folderID), folderID) {
					continue
				}
				c.Count++
				imps = append(imps, x.importance())
				kws = append(kws, x.Keywords)
				c.Unread = c.Unread || x.unread()
				c.Flagged = c.Flagged || x.Keywords[kwFlagged]
				c.HasAtt = c.HasAtt || x.HasAttachment
			}
			if c.Count == 0 { // a thread never stays empty: all of it is shown, as visibles does
				c.Count = len(all)
				for _, x := range all {
					imps = append(imps, x.importance())
					kws = append(kws, x.Keywords)
					c.Unread = c.Unread || x.unread()
					c.Flagged = c.Flagged || x.Keywords[kwFlagged]
					c.HasAtt = c.HasAtt || x.HasAttachment
				}
			}
			c.Importance = worstOf(imps)
		}
		c.Tags = tagsOf(m, acct, kws...)
		out = append(out, c)
	}
	return out, nil
}

// cmpFolder is the folder a conversation is shown in: the one it is listed from, or, in the flagged mail of all
// folders and in a search, that of its newest message.
func cmpFolder(m *folderMap, e coreEmail, from string) string {
	_, label := m.tagByFolder(from)
	if from == "" || from == "flag" || label {
		return firstFolder(m, e.acct, e.MailboxIDs, "")
	}
	return from
}
