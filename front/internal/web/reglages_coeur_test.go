// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// formatOnlyStore keeps only the card of the format, as a source that has a few settings (mail.SettingsOffered).
type formatOnlyStore struct{ *demo.Store }

func (formatOnlyStore) SettingOffered(_ context.Context, card string) bool {
	return card == mail.CardCompose
}

func newFormatOnly(t *testing.T) (*demo.Store, http.Handler) {
	t.Helper()
	d := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	srv, err := New(formatOnlyStore{d}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return d, srv.Handler()
}

// A card the source does not keep is not on the page, nor accepted; the format card is, without its reminder.
func TestCardsTheSourceDoesNotKeepAreNotShown(t *testing.T) {
	d, h := newFormatOnly(t)
	_, body := get(t, h, "/ng/reglages/general", nil)
	if !strings.Contains(body, `id="redaction-format"`) {
		t.Error("the format card is offered")
	}
	marker := map[string]string{mail.CardList: `id="liste"`, mail.CardReading: `id="lecture"`, mail.CardArchiving: `id="archivage"`,
		mail.CardQuoting: `id="citation"`, mail.CardAfterDel: `id="apres"`, mail.CardOrder: `id="ordre"`, mail.CardSending: `id="envoi"`,
		mail.CardImages: `id="images"`, mail.CardReminder: `name="rappel"`, mail.CardReceipts: `name="envoi" value="never"`}
	for _, c := range mail.Cards {
		if c == mail.CardCompose {
			continue
		}
		if m, ok := marker[c]; !ok {
			t.Errorf("card %q has no marker in this test", c)
		} else if strings.Contains(body, m) {
			t.Errorf("the page shows %s", m)
		}
	}
	card := body[strings.Index(body, `id="redaction-format"`):]
	card = card[:strings.Index(card, "</form>")]
	if strings.Contains(card, "rappel") || strings.Contains(card, "classique") || !strings.Contains(card, "Vous pouvez toujours changer le format dans un message.") {
		t.Errorf("the card says only what holds: no reminder, no classic version: %.900s", card)
	}
	if !strings.Contains(body, `id="accuses"`) || !strings.Contains(body, "on vous le demande toujours") {
		t.Error("the receipts card says that the question is always asked")
	}
	form := url.Values{"csrf": {tokenCSRFTest}, "par": {"message"}}
	res, _ := submit(t, h, http.MethodPost, "/ng/reglages/liste", map[string]string{cookieCSRF: tokenCSRFTest}, form, nil)
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("a card that is not offered is refused: %d", res.StatusCode)
	}
	before, _ := d.Info(t.Context())
	form = url.Values{"csrf": {tokenCSRFTest}, "format": {"texte"}}
	if res, _ = submit(t, h, http.MethodPost, "/ng/reglages/redaction", map[string]string{cookieCSRF: tokenCSRFTest}, form, nil); res.StatusCode != http.StatusSeeOther {
		t.Errorf("the format is saved: %d", res.StatusCode)
	}
	after, _ := d.Info(t.Context())
	if !after.ComposeText || after.AttachmentReminder != before.AttachmentReminder {
		t.Errorf("the format changes and the reminder, which is not offered, does not: %+v → %+v", before, after)
	}
}

// nothingStore keeps none of the cards: not even the format.
type nothingStore struct{ *demo.Store }

func (nothingStore) SettingOffered(context.Context, string) bool { return false }

func TestTheFormatCardFollowsTheOffer(t *testing.T) {
	srv, err := New(nothingStore{demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	_, body := get(t, h, "/ng/reglages/general", nil)
	if strings.Contains(body, `id="redaction-format"`) {
		t.Error("the format card is shown")
	}
	res, _ := submit(t, h, http.MethodPost, "/ng/reglages/redaction", map[string]string{cookieCSRF: tokenCSRFTest}, url.Values{"csrf": {tokenCSRFTest}, "format": {"texte"}}, nil)
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("its form is refused: %d", res.StatusCode)
	}
}

// A source that says nothing keeps them all.
func TestASourceThatSaysNothingKeepsAllTheCards(t *testing.T) {
	_, h := newSieveStore(t)
	_, body := get(t, h, "/ng/reglages/general", nil)
	for _, id := range []string{`id="liste"`, `id="lecture"`, `id="redaction-format"`, `name="rappel"`} {
		if !strings.Contains(body, id) {
			t.Errorf("the page lacks %s", id)
		}
	}
}

// The banner and the page take a domain as an address, and refuse what is not one.
func TestTrustingADomainOrAnAddress(t *testing.T) {
	d, h := newSieveStore(t)
	for form, want := range map[string]int{"x.example": http.StatusNoContent, "a@bücher.example": http.StatusNoContent, "a b@x.example": http.StatusUnprocessableEntity,
		"a@b@x.example": http.StatusUnprocessableEntity, "": http.StatusUnprocessableEntity} {
		res, _ := submit(t, h, http.MethodPost, "/ng/confiance", map[string]string{cookieCSRF: tokenCSRFTest},
			url.Values{"csrf": {tokenCSRFTest}, "adresse": {form}}, nil)
		if res.StatusCode != want {
			t.Errorf("%q: %d, want %d", form, res.StatusCode, want)
		}
	}
	l, _ := d.Store.TrustedSenders(t.Context())
	if !slices.Contains(l, "x.example") || !slices.Contains(l, "a@bücher.example") {
		t.Errorf("%v", l)
	}
}
