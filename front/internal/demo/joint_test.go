// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The forwarded mail of the demo carries its message as Zimbra does: parts numbered in the carrier,
// the message attached to it in turn found by its own part, what is none not found.
func TestAttachedMessage(t *testing.T) {
	s := New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	m, err := s.AttachedMessage(ctx, "9", "2")
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "9" || m.Subject != "Réservation confirmée — salle du conseil" || !m.Charge || m.FolderID != "" ||
		!maps.Equal(m.Inline, map[string]string{"logo-sg@exemple": "2.2"}) || len(m.Attachments) != 2 ||
		m.Attachments[0].Part != "2.3" || m.Attachments[1].Part != "2.4" {
		t.Errorf("%+v", m)
	}
	if inner, err := s.AttachedMessage(ctx, "9", "2.4"); err != nil || inner.Subject != "Demande de réservation" {
		t.Errorf("imbriqué : %v %v", inner, err)
	}
	for _, x := range [][2]string{{"9", "3"}, {"9", "2.3"}, {"9", "x"}, {"1", "2"}, {"404", "2"}} {
		if _, err := s.AttachedMessage(ctx, x[0], x[1]); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("%v : %v", x, err)
		}
	}
	if b, err := s.AttachmentBlob(ctx, "9", "2.3"); err != nil || b.Type != "application/pdf" {
		t.Errorf("pièce du joint : %v %v", b, err)
	}
}

// Forwarded as an attachment, a mail carries its own attached messages along, numbered anew; a draft
// written again without it forgets them.
func TestForwardAttachedCarriesItsOwn(t *testing.T) {
	s := New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	id, err := s.Save(ctx, &mail.Compose{Subject: "Pour info", Messages: []string{"9"}})
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.AttachedMessage(ctx, id, "2")
	if err != nil || m.ID != id || m.Subject != "Fwd: Réservation confirmée — salle du conseil" || len(m.Attachments) != 1 || m.Attachments[0].Part != "2.2" {
		t.Fatalf("transféré : %+v %v", m, err)
	}
	m, err = s.AttachedMessage(ctx, id, "2.2")
	if err != nil || m.Subject != "Réservation confirmée — salle du conseil" || m.Inline["logo-sg@exemple"] != "2.2.2" ||
		len(m.Attachments) != 2 || m.Attachments[1].Part != "2.2.4" {
		t.Fatalf("son joint : %+v %v", m, err)
	}
	if m, err = s.AttachedMessage(ctx, id, "2.2.4"); err != nil || m.Subject != "Demande de réservation" {
		t.Errorf("le joint du joint : %v %v", m, err)
	}
	if b, err := s.AttachmentBlob(ctx, id, "2.2.3"); err != nil || b.Type != "application/pdf" {
		t.Errorf("pièce : %v %v", b, err)
	}
	if _, err := s.Save(ctx, &mail.Compose{ID: id, Subject: "Pour info"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AttachedMessage(ctx, id, "2"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("brouillon réécrit : %v", err)
	}
	// The original keeps its own.
	if _, err := s.AttachedMessage(ctx, "9", "2.4"); err != nil {
		t.Error(err)
	}
}
