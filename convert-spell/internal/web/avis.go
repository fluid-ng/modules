// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The news of new mail (docs: CHANGELOG, « Avis de nouveau mail »). The change stream carries it
// in an event of its own, « courrier »: the inbox's unread count, for the tab's title, at the start
// and whenever it moves; and the mail that came in, with what the account asked to be told of it.
// The page decides which tab tells (one only), and when.

// maxNews is how many arrivals an event names; it counts them all.
const maxNews = 3

// newsOf follows one stream: the unread count last sent, and the account's preferences, read at
// the first arrival.
type newsOf struct {
	s      *Server
	unread int
	prefs  *mail.NoticePrefs
}

// arrivalView is what a notice shows of a message: who, and what about. Never its text.
type arrivalView struct {
	From    string `json:"de"`
	Subject string `json:"objet"`
}

type newsView struct {
	Unread   *int          `json:"nonlus,omitempty"`
	Total    int           `json:"total,omitempty"`
	Arrivals []arrivalView `json:"arrivees,omitempty"`
	Desktop  bool          `json:"bureau,omitempty"`
	Title    bool          `json:"titre,omitempty"`
	Sound    bool          `json:"son,omitempty"`
}

// of is the event a wait gives, or nothing.
func (n *newsOf) of(ctx context.Context, state *mail.WaitState) string {
	var told []mail.Arrival
	if len(state.Arrived) > 0 {
		if n.prefs == nil {
			p, err := n.s.store.NoticePrefs(ctx)
			if err != nil {
				n.s.log.Info("new mail notice preferences", "err", err)
			}
			n.prefs = &p // unreadable: nothing is told, the title still counts
		}
		for _, a := range state.Arrived {
			if a.Folder == mail.FolderInbox || n.prefs.AllFolders {
				told = append(told, a)
			}
		}
	}
	moved := state.InboxKnown && state.InboxUnread != n.unread
	if !moved && len(told) == 0 {
		return ""
	}
	if state.InboxKnown {
		n.unread = state.InboxUnread
	}
	return n.event(told)
}

// event writes the news: the unread count, and the arrivals if any.
func (n *newsOf) event(told []mail.Arrival) string {
	unread := n.unread
	v := newsView{Unread: &unread}
	if len(told) > 0 && n.prefs != nil {
		v.Total, v.Desktop, v.Title, v.Sound = len(told), n.prefs.Desktop, n.prefs.Title, n.prefs.Sound
		for _, a := range told[:min(len(told), maxNews)] {
			v.Arrivals = append(v.Arrivals, arrivalView{From: shortLine(a.From, 60), Subject: shortLine(a.Subject, 100)})
		}
	}
	b, _ := json.Marshal(v)
	return "event: courrier\ndata: " + string(b) + "\n\n"
}

// shortLine keeps a line of a notice short, on one line.
func shortLine(s string, size int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > size {
		return string(r[:size-1]) + "…"
	}
	return s
}
