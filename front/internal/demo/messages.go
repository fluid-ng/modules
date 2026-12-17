// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"cmp"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The list by message (zimbraPrefGroupMailBy=message). In Zimbra a conversation is only the sum of
// its messages: each has its folder, its flag and its labels. The demo keeps them on the messages
// too, and the conversation follows (settle).

// keptInPlace: sent and drafts stay where they are when their conversation moves, as Zimbra's
// target constraint « -ds » wants.
func keptInPlace(folder string) bool { return folder == "5" || folder == "6" }

// normalize puts on each message what its conversation says of it, once, at the start: the
// received ones are where their conversation is, and the flag and the labels are the last one's.
func normalize(convs []mail.Thread) {
	for i := range convs {
		c := &convs[i]
		for j := range c.Messages {
			if m := &c.Messages[j]; m.FolderID == "" || !keptInPlace(m.FolderID) {
				m.FolderID = c.FolderID
			}
		}
		if n := len(c.Messages); n > 0 {
			last := &c.Messages[n-1]
			last.Flagged = last.Flagged || c.Flagged
			if len(last.Tags) == 0 {
				last.Tags = slices.Clone(c.Tags)
			}
		}
	}
}

// settle gives a conversation what its messages say: count, date, unread, flag, labels.
func settle(c *mail.Thread) {
	c.Count = len(c.Messages)
	c.Unread, c.Flagged, c.Tags = false, false, nil
	for _, m := range c.Messages {
		c.Unread = c.Unread || m.Unread
		c.Flagged = c.Flagged || m.Flagged
		for _, t := range m.Tags {
			if !slices.ContainsFunc(c.Tags, func(x mail.Tag) bool { return x.Name == t.Name }) {
				c.Tags = append(c.Tags, t)
			}
		}
	}
	if n := len(c.Messages); n > 0 {
		c.Date = c.Messages[n-1].Date
		c.Snippet = cmp.Or(c.Messages[n-1].Snippet, c.Snippet)
	}
}

// rowOf is a message's row in the list by message.
func rowOf(c mail.Thread, m mail.Message) mail.Conversation {
	return mail.Conversation{ID: m.ID, FolderID: m.FolderID, From: m.From, Email: m.Email, Initials: m.Initials,
		Subject: cmp.Or(m.Subject, c.Subject), Snippet: cmp.Or(m.Snippet, c.Snippet), Date: m.Date, Count: 1,
		Unread: m.Unread, Flagged: m.Flagged, HasAtt: len(m.Attachments) > 0, Tags: m.Tags, Importance: m.Importance}
}

// messageRows gives the rows of the messages kept, the most recent first.
func (s *Store) messageRows(keep func(mail.Message) bool) []mail.Conversation {
	var out []mail.Conversation
	for _, c := range s.convs {
		for _, m := range c.Messages {
			if keep(m) {
				out = append(out, rowOf(c, m))
			}
		}
	}
	slices.SortStableFunc(out, func(a, b mail.Conversation) int { return b.Date.Compare(a.Date) })
	return out
}

// inFolder says whether a message is in a folder, a label or the follow-ups.
func inFolder(m mail.Message, folderID string) bool {
	switch {
	case strings.HasPrefix(folderID, "t-"):
		label := strings.TrimPrefix(folderID, "t-")
		return slices.ContainsFunc(m.Tags, func(t mail.Tag) bool { return mail.Fold(t.Name) == label })
	case folderID == "flag":
		return m.Flagged && m.FolderID != "3"
	}
	return m.FolderID == folderID
}

func (s *Store) messageIndex(id string) (int, int) {
	for i := range s.convs {
		for j := range s.convs[i].Messages {
			if s.convs[i].Messages[j].ID == id {
				return i, j
			}
		}
	}
	return -1, -1
}

// messageAlone opens a message as a thread of one.
func (s *Store) messageAlone(id string) (*mail.Thread, error) {
	i, j := s.messageIndex(id)
	if i < 0 {
		return nil, mail.ErrNotFound
	}
	c := s.convs[i]
	m := c.Messages[j]
	m.Charge = true
	return &mail.Thread{Conversation: rowOf(c, m), Messages: []mail.Message{m}}, nil
}

// actMessage applies an action to one message, as MsgAction does. A message that changes folder
// leaves its conversation when it has others: the demo files conversations by folder.
func (s *Store) actMessage(id string, a mail.Action, target string) error {
	i, j := s.messageIndex(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	m := &s.convs[i].Messages[j]
	if s.rightRefused(m.FolderID) {
		return mail.ErrRefused
	}
	switch a {
	case mail.Read:
		m.Unread = false
	case mail.Unread:
		m.Unread = true
	case mail.Flag:
		m.Flagged = true
	case mail.Unflag:
		m.Flagged = false
	case mail.ApplyTag:
		if !slices.ContainsFunc(m.Tags, func(t mail.Tag) bool { return mail.Fold(t.Name) == mail.Fold(target) }) {
			m.Tags = append(slices.Clone(m.Tags), s.tagOf(target))
		}
	case mail.RemoveTag:
		m.Tags = slices.DeleteFunc(slices.Clone(m.Tags), func(t mail.Tag) bool { return t.Name == target })
	case mail.Archive:
		s.moveMessage(i, j, target)
		return nil
	case mail.Trash:
		s.moveMessage(i, j, "3")
		return nil
	case mail.Spam:
		s.moveMessage(i, j, "4")
		return nil
	case mail.NotSpam:
		s.moveMessage(i, j, "2")
		return nil
	case mail.Move, mail.Restore:
		s.moveMessage(i, j, target)
		return nil
	case mail.Destroy:
		if m.FolderID == "3" {
			s.convs[i].Messages = slices.Delete(s.convs[i].Messages, j, j+1)
			s.dropIfEmpty(i)
		}
		return nil
	default:
		return mail.ErrNotFound
	}
	settle(&s.convs[i])
	return nil
}

// moveMessage files a message elsewhere. Alone in its conversation, it takes it along; otherwise
// it leaves it for a conversation of its own, as a message filed apart shows in Classic.
func (s *Store) moveMessage(i, j int, folder string) {
	c := &s.convs[i]
	if len(c.Messages) == 1 {
		c.Messages[0].FolderID, c.FolderID = folder, folder
		settle(c)
		return
	}
	m := c.Messages[j]
	m.FolderID = folder
	c.Messages = slices.Delete(c.Messages, j, j+1)
	settle(c)
	alone := mail.Thread{Conversation: mail.Conversation{ID: s.newID(), FolderID: folder, From: m.From, Email: m.Email,
		Initials: m.Initials, Subject: cmp.Or(m.Subject, c.Subject), Snippet: m.Snippet, HasAtt: len(m.Attachments) > 0},
		Messages: []mail.Message{m}}
	settle(&alone)
	at := slices.IndexFunc(s.convs, func(t mail.Thread) bool { return t.Date.Before(m.Date) })
	if at < 0 {
		at = len(s.convs)
	}
	s.convs = slices.Insert(s.convs, at, alone)
}

func (s *Store) dropIfEmpty(i int) {
	if len(s.convs[i].Messages) == 0 {
		s.convs = slices.Delete(s.convs, i, i+1)
		return
	}
	settle(&s.convs[i])
}

// tagOf is a label as an item carries it: its name, its color and its free color.
func (s *Store) tagOf(name string) mail.Tag {
	if t := s.indexTag("t-" + mail.Fold(name)); t >= 0 {
		return mail.Tag{Name: name, Color: s.tags[t].Color, RGB: s.tags[t].RGB}
	}
	return mail.Tag{Name: name, Color: "orange"} // Classic's default for a label
}
