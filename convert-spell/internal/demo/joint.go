// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// A message forwarded as an attachment stays, as in Zimbra, inside the one that carries it: its parts
// are numbered there, the part of the attachment, a dot, then their own number. Store.attached holds
// them by carrier and part (attachedKey), numbered so, those attached to them as well.

func attachedKey(msg, part string) string { return msg + "/" + part }

// within gives m as attached to carrier as its part part: its parts numbered in carrier, and nothing of
// what a message of the account has, a folder, flags, labels, an invitation or a share.
func within(m mail.Message, carrier, part string) mail.Message {
	out := mail.Message{ID: carrier, Subject: m.Subject, MessageID: m.MessageID, From: m.From, Email: m.Email,
		Initials: m.Initials, To: m.To, Cc: m.Cc, Date: m.Date, HTML: m.HTML,
		Paragraphs: slices.Clone(m.Paragraphs), Quoted: slices.Clone(m.Quoted), Blocks: slices.Clone(m.Blocks)}
	for _, a := range m.Attachments {
		a.Part = part + "." + a.Part
		out.Attachments = append(out.Attachments, a)
	}
	for cid, p := range m.Inline {
		if out.Inline == nil {
			out.Inline = map[string]string{}
		}
		out.Inline[cid] = part + "." + p
	}
	return out
}

// AttachedMessage gives the message attached to msg as its part part, as GetMsg does with a part.
func (s *Store) AttachedMessage(_ context.Context, msg, part string) (*mail.Message, error) {
	if !mail.ValidPart(part) {
		return nil, mail.ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.findMessage(msg); !ok {
		return nil, mail.ErrNotFound
	}
	m, ok := s.attached[attachedKey(msg, part)]
	if !ok {
		return nil, mail.ErrNotFound
	}
	m.Charge = true
	return &m, nil
}

// carryAttached keeps the messages m attaches, by their part in m, and those attached to them, as
// Zimbra keeps them in the message it writes. A draft written again forgets those it had.
func (s *Store) carryAttached(m *mail.Message, forwarded map[string]mail.Message) {
	if s.attached == nil {
		s.attached = map[string]mail.Message{}
	}
	for k := range s.attached {
		if strings.HasPrefix(k, m.ID+"/") {
			delete(s.attached, k)
		}
	}
	type entry struct {
		key string
		m   mail.Message
	}
	var add []entry
	for part, o := range forwarded {
		add = append(add, entry{attachedKey(m.ID, part), within(o, m.ID, part)})
		for k, x := range s.attached {
			if inner, ok := strings.CutPrefix(k, o.ID+"/"); ok {
				add = append(add, entry{attachedKey(m.ID, part+"."+inner), within(x, m.ID, part)})
			}
		}
	}
	for _, e := range add {
		s.attached[e.key] = e.m
	}
}

// attachedTo lists the messages attached to msg, at every depth.
func (s *Store) attachedTo(msg string) []mail.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []mail.Message
	for k, m := range s.attached {
		if strings.HasPrefix(k, msg+"/") {
			out = append(out, m)
		}
	}
	return out
}

// forwardedDemo is a mail that forwards another as an attachment: an HTML body with an image of its
// own, a remote one, a PDF, and the request it answers attached in turn. It returns the mail, then
// the messages it carries.
func forwardedDemo(at func(d, h, m int) time.Time) (mail.Message, map[string]mail.Message) {
	carrier := mail.Message{To: "moi",
		Paragraphs: []string{"Bonjour Camille,",
			"Je te transfère la confirmation de la salle pour le comité de lundi, avec le plan d’accès pour les invités.",
			"Sarah"},
		Attachments: []mail.Attachment{{Name: "Réservation confirmée — salle du conseil.eml", Size: "96 Ko", Ext: "EML",
			Part: "2", Type: "message/rfc822"}}}
	confirmation := mail.Message{ID: "9", From: "Services généraux", Email: "services.generaux@exemple.fr", Initials: "SG",
		To: "Sarah Benali", Date: at(5, 9, 30), Subject: "Réservation confirmée — salle du conseil",
		MessageID: "<reservation-4471@services.exemple.fr>",
		HTML: zimbraHTML(`<html><body><p><img src="cid:logo-sg@exemple" alt="Services généraux" width="160" height="48"></p>` +
			`<p>Bonjour,</p><p>Votre réservation de la <b>salle du conseil</b> est confirmée pour lundi, de 10 h à 12 h.</p>` +
			`<p><img src="https://services.exemple.fr/salles/conseil.jpg" alt="La salle du conseil" width="320" height="180"></p>` +
			`<p>Le plan d’accès est joint, ainsi que votre demande.</p><p>Les services généraux</p></body></html>`),
		Inline: map[string]string{"logo-sg@exemple": "2.2"},
		Attachments: []mail.Attachment{{Name: "plan-acces.pdf", Size: "84 Ko", Ext: "PDF", Part: "2.3", Type: "application/pdf"},
			{Name: "Demande de réservation.eml", Size: "2 Ko", Ext: "EML", Part: "2.4", Type: "message/rfc822"}}}
	request := mail.Message{ID: "9", From: "Sarah Benali", Email: "sarah.benali@exemple.fr", Initials: "SB",
		To: "Services généraux", Date: at(6, 16, 10), Subject: "Demande de réservation",
		MessageID: "<demande-4471@exemple.fr>",
		Paragraphs: []string{"Bonjour,",
			"Je voudrais réserver la salle du conseil lundi de 10 h à 12 h, pour le comité de direction.",
			"Merci,\nSarah Benali"}}
	return carrier, map[string]mail.Message{attachedKey("9", "2"): confirmation, attachedKey("9", "2.4"): request}
}
