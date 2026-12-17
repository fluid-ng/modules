// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"net/url"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// A message attached to another, a message/rfc822 part (a mail forwarded as an attachment), is shown
// under the body of the message read: its headers, its body, its attachments, and the messages attached
// to it in turn. Its .eml stays among the attachments, to download as it came. Its body goes through the
// same filter, the same CSP and the same frame as the body of the message read (serveBody); its remote
// images only show when asked, whatever its sender.

const (
	// maxAttachedDepth bounds how deep attached messages are shown: one attached to one attached to one
	// attached to the message read. A deeper one keeps a line.
	maxAttachedDepth = 3
	// maxAttached bounds how many attached messages one message read loads, all depths counted: as many
	// calls to the server. The others keep a line.
	maxAttached = 8
)

// Why an attached message is not shown, in the line that stands in its place.
var (
	attachedTooDeep    = i18n.Mark("too many messages attached inside one another")
	attachedTooMany    = i18n.Mark("this message holds too many attached messages")
	attachedUnreadable = i18n.Mark("it could not be read")
)

// loadAttached loads, for the reading, the messages attached to the open messages of l, and theirs, within the
// bounds. One that cannot be read keeps a line, and the reading goes on; an ended session or a request
// given up stop it, as they stop the reading of the message itself.
func (s *Server) loadAttached(ctx context.Context, l []mail.Message) error {
	for i := range l {
		if !l[i].Charge {
			continue
		}
		left := maxAttached
		var err error
		if l[i].Attached, err = s.attached(mail.WithBody(ctx), l[i].ID, l[i].Attachments, 1, &left); err != nil {
			return err
		}
	}
	return nil
}

// attached loads the messages among l, the attachments of a message attached at depth-1 to msg (msg
// itself at depth 1), and theirs: left are those the bound still allows.
func (s *Server) attached(ctx context.Context, msg string, l []mail.Attachment, depth int, left *int) ([]mail.Attached, error) {
	var out []mail.Attached
	for _, a := range l {
		if a.Type != "message/rfc822" {
			continue
		}
		at := mail.Attached{Part: a.Part, Name: a.Name}
		switch {
		case depth > maxAttachedDepth:
			at.Reason = attachedTooDeep
		case *left <= 0:
			at.Reason = attachedTooMany
		default:
			*left--
			m, err := s.store.AttachedMessage(ctx, msg, a.Part)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if errors.Is(err, mail.ErrSession) {
				return nil, err
			}
			if err != nil {
				s.log.Info("attached message unreadable", "err", err)
				at.Reason = attachedUnreadable
				break
			}
			if m.Attached, err = s.attached(ctx, msg, m.Attachments, depth+1, left); err != nil {
				return nil, err
			}
			at.Message = m
		}
		out = append(out, at)
	}
	return out, nil
}

// AttachedView is a message attached to the one read, as its block shows it. The message read lends its
// address, from which the parts are served, the search it was opened from, and its bounds on the numbers
// and dates made links.
type AttachedView struct {
	mail.Attached
	read MessageView
}

// AttachedViews are the messages attached to this one.
func (v MessageView) AttachedViews() []AttachedView { return attachedViews(v, v.Attached) }

func attachedViews(read MessageView, l []mail.Attached) []AttachedView {
	out := make([]AttachedView, len(l))
	for i := range l {
		out[i] = AttachedView{Attached: l[i], read: read}
	}
	return out
}

// Inner are the messages attached to this one.
func (v AttachedView) Inner() []AttachedView {
	if v.Message == nil {
		return nil
	}
	return attachedViews(v.read, v.Message.Attached)
}

// Link is the address of the message read: its parts are served from there, those of an attached
// message too.
func (v AttachedView) Link() string { return v.read.Link }

// Search is the query the message read was opened from.
func (v AttachedView) Search() string { return v.read.Search }

// Body is the address of its HTML body, for its frame.
func (v AttachedView) Body() string {
	return v.read.Link + "/joint/" + url.PathEscape(v.Part) + "/corps"
}

// Frame names its frame, which « Afficher les images » loads again.
func (v AttachedView) Frame() string { return "joint-" + v.read.ID + "-" + v.Part }

// Mark is a plain text paragraph, as in the message read.
func (v AttachedView) Mark(text string) template.HTML { return v.read.Mark(text) }

// FoundIn says whether one of the paragraphs holds a word of the search.
func (v AttachedView) FoundIn(paragraphs []string) bool { return v.read.FoundIn(paragraphs) }

// AttachmentRow is an attachment in a list: from the message read (Link), removable or not.
type AttachmentRow struct {
	mail.Attachment
	Link      string
	Removable bool
}

// attachedBody serves the HTML body of a message attached to the one read, for its block's frame, as
// body serves the body of the one read. Its remote images only show when asked: its headers are written
// by whoever sent the message read, so neither its sender nor a folder says anything of it.
func (s *Server) attachedBody(w http.ResponseWriter, r *http.Request) {
	m, err := s.store.AttachedMessage(mail.WithBody(r.Context()), r.PathValue("msg"), r.PathValue("part"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.serveBody(w, r, m, r.URL.Query().Get("images") == "1")
}
