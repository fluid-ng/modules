// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The signature's card: chosen among the contacts in its editor, kept, refused when the contact is
// gone or not in Contacts; in the composer, it goes along as a vCard with the signature that has it, and follows it.
func TestSignatureCard(t *testing.T) {
	account, h := serverAccount(t)
	_, page := get(t, h, "/ng/reglages/signatures/modifier?id=sig-principale", nil)
	if !strings.Contains(page, `<select id="s-carte" name="carte"><option value="">Aucune</option>`) || !strings.Contains(page, `<option value="c5">Sarah Benali &lt;sarah.benali@exemple.fr&gt;</option>`) ||
		strings.Contains(page, `value="g1"`) {
		t.Fatal("choix des cartes absent, ou avec un groupe")
	}
	save := func(card string) (*http.Response, string) {
		return submit(t, h, http.MethodPost, "/ng/reglages/signatures", map[string]string{cookieCSRF: tokenTest},
			url.Values{"csrf": {tokenTest}, "id": {"sig-principale"}, "nom": {"Principale"}, "html": {"<p>Camille</p>"}, "carte": {card}}, nil)
	}
	if res, _ := save("c5"); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("enregistrement : %d", res.StatusCode)
	}
	if l, _ := account.Signatures(t.Context()); l[0].ID != "sig-principale" || l[0].ContactID != "c5" {
		t.Errorf("carte non gardée : %+v", l)
	}
	if _, page = get(t, h, "/ng/reglages/signatures/modifier?id=sig-principale", nil); !strings.Contains(page, `<option value="c5" selected>`) {
		t.Error("carte non relue")
	}
	// Gone, or in another address book than Contacts: refused.
	for _, card := range []string{"c999", "e1"} {
		if res, body := save(card); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Ce contact n’est plus dans vos Contacts") {
			t.Errorf("%s : %d", card, res.StatusCode)
		}
	}
	if l, _ := account.Signatures(t.Context()); l[0].ContactID != "c5" {
		t.Error("un refus a écrit")
	}

	// The composer: the card of the signature opened with, marked to follow it.
	_, body := get(t, h, "/ng/nouveau", map[string]string{"HX-Request": "true"})
	if !strings.Contains(body, `<template data-signature="sig-principale"`) || !strings.Contains(body, `data-carte="c5"`) ||
		!strings.Contains(body, `<div class="pj piece" data-carte>`) || !strings.Contains(body, `<input type="hidden" name="contact" value="c5">`) {
		t.Error("rédaction sans la carte de la signature")
	}
	// A reply takes the card of its signature too.
	if _, body = get(t, h, "/ng/nouveau?type=r&m="+invoiceMessage(t, account), map[string]string{"HX-Request": "true"}); !strings.Contains(body, `<input type="hidden" name="contact" value="c5">`) {
		t.Error("réponse sans la carte de la signature")
	}
	if _, body = get(t, h, "/ng/nouveau?type=fconv&m=3&d=2", map[string]string{"HX-Request": "true"}); !strings.Contains(body, `<input type="hidden" name="contact" value="c5">`) {
		t.Error("transfert de conversation sans la carte de la signature")
	}
	// A draft carries what it carries: no second card.
	if _, body = get(t, h, "/ng/nouveau?type=brouillon&m=31", map[string]string{"HX-Request": "true"}); strings.Contains(body, `name="contact" value="c5"`) {
		t.Error("un brouillon reçoit la carte")
	}
	// Taken off, the card goes too.
	if res, _ := save(""); res.StatusCode != http.StatusSeeOther {
		t.Fatal("retrait de la carte")
	}
	if _, body = get(t, h, "/ng/nouveau", map[string]string{"HX-Request": "true"}); strings.Contains(body, `name="contact"`) || strings.Contains(body, "data-carte") {
		t.Error("la carte retirée reste")
	}
}

// unlistedContacts cannot list the address book.
type unlistedContacts struct{ *demo.Store }

func (unlistedContacts) ListContacts(context.Context, string, string, int, int) ([]mail.Contact, error) {
	return nil, errors.New("Search")
}

// The address book unreadable, the card already chosen is still offered, by its name: saving keeps it.
func TestSignatureCardUnlisted(t *testing.T) {
	account := unlistedContacts{demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}
	if err := account.SaveSignature(t.Context(), mail.Signature{ID: "sig-principale", Name: "Principale", ContactID: "c5"}); err != nil {
		t.Fatal(err)
	}
	s, err := New(account, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if _, page := get(t, s.Handler(), "/ng/reglages/signatures/modifier?id=sig-principale", nil); !strings.Contains(page, `<option value="c5" selected>Sarah Benali</option>`) {
		t.Error("carte choisie absente")
	}
}
