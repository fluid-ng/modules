// SPDX-License-Identifier: AGPL-3.0-or-later

package tools

import (
	"strings"
	"time"
	"unicode"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/perimeter"
	"github.com/fluid-ng/modules/front/internal/modeltext"
)

// What one header may weigh: a message can carry a subject or a list of recipients of any size.
// The subject and the names are cut at 120 characters, as for the assistant's model.
const (
	maxSubject    = 120
	maxName       = 120
	maxPath       = 300
	maxAddress    = 254
	maxRecipients = 20
	maxTags       = 20
)

// LinkPrefix is where the webmail opens a message from its opaque identifier: it asks the gateway,
// on front.sock, to open the identifier for the account of the user's session, then shows the
// message. A link opens nothing for another account, nor without the user's session.
const LinkPrefix = "/ng/l/"

type folderItem struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Path     string `json:"path"`
	Role     string `json:"role,omitempty"`
	Messages int    `json:"messages"`
}

type folderRef struct {
	ID   string `json:"id"`
	Path string `json:"path"`
	Role string `json:"role,omitempty"`
}

type addressItem struct {
	Name    string `json:"name,omitempty"`
	Address string `json:"address"`
}

type headerItem struct {
	ID         string        `json:"id"`
	Thread     string        `json:"thread,omitempty"`
	Folder     folderRef     `json:"folder"`
	From       addressItem   `json:"from"`
	To         []addressItem `json:"to"`
	Cc         []addressItem `json:"cc,omitempty"`
	More       int           `json:"more_recipients,omitempty"` // recipients left out past the bound
	Subject    string        `json:"subject"`
	Date       string        `json:"date"`
	Unread     bool          `json:"unread"`
	Flagged    bool          `json:"flagged"`
	Tags       []string      `json:"tags,omitempty"`
	Attachment bool          `json:"has_attachment"`

	// The headers that sort mail, in their strict forms (setSorts), each omitted when it has none.
	MessageID          string   `json:"message_id,omitempty"`
	InReplyTo          []string `json:"in_reply_to,omitempty"`
	ListID             string   `json:"list_id,omitempty"`
	ListUnsubscribe    bool     `json:"list_unsubscribe,omitempty"`
	AutoSubmitted      string   `json:"auto_submitted,omitempty"`
	Precedence         string   `json:"precedence,omitempty"`
	DeliveredTo        []string `json:"delivered_to,omitempty"`
	HeadersUnavailable bool     `json:"headers_unavailable,omitempty"` // not read: their absence says nothing

	Link string `json:"link"` // the message in the webmail, behind the user's session
}

type messageItem struct {
	headerItem
	Text      string   `json:"text"`
	Truncated bool     `json:"truncated"`
	Marks     []string `json:"marks"`
}

// header shapes a core header for a client. Its folder is inside the perimeter: the caller checked.
func (env *Env) header(h core.Header, view perimeter.Resolved) headerItem {
	account := env.Mailbox.Account().ID
	f, _ := view.Get(h.Folder)
	id := env.IDs.Seal(opaque.Message, account, h.ID)
	out := headerItem{
		ID:         id,
		Folder:     folderRef{ID: env.IDs.Seal(opaque.Folder, account, h.Folder), Path: clean(f.Path, maxPath), Role: string(f.Role)},
		From:       address(h.From),
		To:         []addressItem{},
		Subject:    clean(h.Subject, maxSubject),
		Date:       h.Date.In(env.loc()).Format(time.RFC3339),
		Unread:     h.Unread,
		Flagged:    h.Flagged,
		Attachment: h.HasAttachment,
		Link:       LinkPrefix + id,
	}
	if sealable(h.Thread) {
		out.Thread = env.IDs.Seal(opaque.Thread, account, h.Thread)
	}
	room := maxRecipients
	for _, list := range []struct {
		in  []core.Address
		out *[]addressItem
	}{{h.To, &out.To}, {h.Cc, &out.Cc}} {
		for _, a := range list.in {
			if room == 0 {
				out.More++
				continue
			}
			*list.out = append(*list.out, address(a))
			room--
		}
	}
	for _, t := range h.Tags {
		if len(out.Tags) == maxTags {
			break
		}
		out.Tags = append(out.Tags, clean(t, maxName))
	}
	out.setSorts(h.Sort)
	return out
}

func address(a core.Address) addressItem {
	return addressItem{Name: clean(a.Name, maxName), Address: clean(a.Address, maxAddress)}
}

// clean makes a header value safe to show and to hand to a model: line breaks and tabs become
// spaces, control and invisible formatting characters go (zero-width characters, bidirectional
// overrides), invalid UTF-8 is replaced, and the value is cut to max characters.
func clean(s string, max int) string {
	// A passage an override draws backwards is not what the reader reads: it is named, not given.
	s, _ = modeltext.WithoutReversed(s)
	var b strings.Builder
	n := 0
	space := false
	for _, r := range strings.ToValidUTF8(s, "�") {
		switch {
		case r == '\n' || r == '\r' || r == '\t' || unicode.IsSpace(r):
			space = b.Len() > 0
			continue
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			continue
		}
		if space {
			if n+1 >= max {
				b.WriteRune('…')
				break
			}
			b.WriteByte(' ')
			n++
			space = false
		}
		if n == max {
			b.WriteRune('…')
			break
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}
