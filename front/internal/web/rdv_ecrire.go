// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"html"
	"html/template"
	"net/url"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// eventRecipients says whom a mail about an event goes to, as Classic's reply to an appointment
// (ZmCalViewController._replyDetailsHandler): the organizer, unless the account organizes it;
// with all, the participants too, the optional ones in copy. Never the account, never twice.
func eventRecipients(e mail.Event, me string, all bool) (to, cc []mail.Address) {
	seen := map[string]bool{"": true, strings.ToLower(me): true}
	add := func(l *[]mail.Address, name, email string) {
		if k := strings.ToLower(email); !seen[k] {
			seen[k] = true
			*l = append(*l, mail.Address{Name: name, Email: email})
		}
	}
	if !e.Organizer {
		add(&to, e.OrganizerName, e.OrganizerEmail)
	}
	if all {
		// The rooms and equipment answer by themselves: one does not write to them.
		for _, p := range e.People() {
			if p.Optional {
				add(&cc, p.Name, p.Email)
			} else {
				add(&to, p.Name, p.Email)
			}
		}
	}
	return to, cc
}

// writeLinks are the card's « Écrire à l'organisateur » and « Écrire aux participants », each
// when it has someone to write to: the second only when it reaches more than the first.
func (s *Server) writeLinks(e mail.Event, me string) (organizer, all string) {
	link := func(withAll bool) string {
		q := url.Values{"rdv": {e.ID}}
		if e.Occurrence != "" {
			q.Set("o", e.Occurrence)
		}
		if withAll {
			q.Set("tous", "1")
		}
		return s.prefix + "/nouveau?" + q.Encode()
	}
	one, _ := eventRecipients(e, me, false)
	to, cc := eventRecipients(e, me, true)
	if len(one) > 0 {
		organizer = link(false)
	}
	if len(to)+len(cc) > len(one) {
		all = link(true)
	}
	return organizer, all
}

// aboutEvent fills a new message about an event: its recipients, « Re: » and its title, and,
// below the signature, its description quoted, as Classic quotes it.
func (s *Server) aboutEvent(ctx context.Context, v *ComposeView, id, occurrence string, all bool, me string) error {
	e, err := s.store.Event(ctx, id, occurrence)
	if err != nil {
		return err
	}
	v.To, v.Cc = eventRecipients(*e, me, all)
	v.Subject, v.Title = prefix(e.Title, "Re:"), i18n.From(ctx).T("Write to the organizer")
	if all {
		v.Title = i18n.From(ctx).T("Write to the participants")
	}
	notes := e.Notes()
	if notes == "" {
		return nil
	}
	intro := i18n.From(ctx).Tf("“%s”, %s", e.Title, lowerFirst(i18n.From(ctx), whenEvent(i18n.From(ctx), *e, s.store.Timezone(ctx))))
	if e.Location != "" {
		intro += ", " + e.Location
	}
	if v.Plain {
		v.Text += "\n\n" + i18n.From(ctx).Tf("%s:", intro) + "\n" + quotedText(notes)
	} else {
		v.Body += template.HTML("<p>" + html.EscapeString(i18n.From(ctx).Tf("%s:", intro)) + "</p><blockquote>" + paragraphsHTML(strings.Split(notes, "\n\n")) + "</blockquote>")
	}
	return nil
}
