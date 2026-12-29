// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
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
		mail.CardImages: `id="images"`, mail.CardReminder: `name="rappel"`, mail.CardReceipts: `name="envoi" value="never"`,
		mail.CardCalendar: `id="agenda-carte"`}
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

// A source whose delivery decides the copies sent to oneself, and that sends no read receipt by itself, offers neither choice: the sending
// card has its copy in Sent only, and the receipts card « ask » and « never ».
type deliveryDemo struct{ *demo.Store }

func (deliveryDemo) NoDedupe() bool        { return true }
func (deliveryDemo) NoReceiptAlways() bool { return true }

func TestThePageOffersNeitherTheCopiesToOneselfNorAlwaysSendingAReceipt(t *testing.T) {
	for _, c := range []struct {
		name         string
		store        func(*demo.Store) mail.Store
		dedupe, alws bool
	}{
		{"the core", func(d *demo.Store) mail.Store { return deliveryDemo{d} }, false, false},
		{"zimbra", nil, true, true},
	} {
		_, h, _ := tasksAtTime(t, c.store)
		_, body := get(t, h, "/ng/reglages/general", nil)
		if !strings.Contains(body, `id="envoi"`) || !strings.Contains(body, `name="envoyes"`) {
			t.Errorf("%s: the sending card is offered, with its copy in Sent", c.name)
		}
		if got := strings.Contains(body, `name="doublons"`); got != c.dedupe {
			t.Errorf("%s: the copies to oneself offered: %v, want %v", c.name, got, c.dedupe)
		}
		if got := strings.Contains(body, `name="envoi" value="always"`); got != c.alws {
			t.Errorf("%s: « always send a receipt » offered: %v, want %v", c.name, got, c.alws)
		}
	}
}

// The cards say that a setting applies to the account on all its devices, not to the classic version, for a source whose settings are not
// the classic version's.
func (deliveryDemo) NoClassic() bool { return true }

func TestTheCardsSayTheSettingsFollowTheAccountNotTheClassicVersion(t *testing.T) {
	for _, c := range []struct {
		name  string
		store func(*demo.Store) mail.Store
		core  bool
	}{
		{"the core", func(d *demo.Store) mail.Store { return deliveryDemo{d} }, true},
		{"zimbra", nil, false},
	} {
		_, h, _ := tasksAtTime(t, c.store)
		_, body := get(t, h, "/ng/reglages/general", nil)
		for _, s := range []string{"Une conversation quittée avant la fin du délai", "Le préfixe met le mail inclus en retrait", "Sans rien de ce côté, l’autre s’ouvre.",
			"On peut toujours changer de format dans un message."} {
			classic := strings.Contains(body, "Vaut aussi pour la version classique. "+s) || strings.Contains(body, s+" Vaut aussi pour la version classique.")
			account := strings.Contains(body, "Vaut pour le compte, sur tous ses appareils. "+s) || strings.Contains(body, s+" Vaut pour le compte, sur tous ses appareils.")
			if classic == c.core || account != c.core {
				t.Errorf("%s: %q: says classic %v, says the account %v", c.name, s, classic, account)
			}
		}
		if got := strings.Contains(body, "Même avec « Toujours »"); got == c.core {
			t.Errorf("%s: the receipts card speaks of « Toujours »: %v", c.name, got)
		}
	}
}

// A source with no classic version says of none of its cards that it also applies to the classic version, whichever page the card is on.
// The cards the core does not offer yet keep the sentence, each until the batch that offers it; any other card, the demo offering it, is
// held to it. On Zimbra, the cards given as examples keep saying it.
func TestNoCardOfTheCoreSaysItAlsoFitsTheOldWebmail(t *testing.T) {
	// The cards of settings the core does not hold yet (the language, the archiving, the notices, the access of the other clients, the
	// calendar settings, the forwarding, the import and the export): each leaves this list with the batch that offers it.
	later := map[string]bool{"langue": true, "archivage": true, "avis": true, "avis-courriel": true, "acces": true, "agenda-carte": true, "transfert-carte": true, "exporter": true, "importer": true}
	var pages []string // every section the settings have, as the code lists them
	for _, e := range settingsSections {
		pages = append(pages, e.ID)
	}
	cards := regexp.MustCompile(`<form class="carte"[^>]* id="([^"]+)"`)
	examples := []string{"images", "place-signature", "autorisations", "libre-occupe", "fuseau", "carnet-reglages", "absence-carte"}
	for _, c := range []struct {
		name  string
		store func(*demo.Store) mail.Store
		core  bool
	}{
		{"the core", func(d *demo.Store) mail.Store { return deliveryDemo{d} }, true},
		{"zimbra", nil, false},
	} {
		_, h, _ := tasksAtTime(t, c.store)
		seen := map[string]bool{}
		for _, page := range pages {
			resp, body := get(t, h, "/ng/reglages/"+page, nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("%s: the section %s answers %d", c.name, page, resp.StatusCode)
			}
			for _, m := range cards.FindAllStringSubmatchIndex(body, -1) {
				id := body[m[2]:m[3]]
				end := strings.Index(body[m[0]:], "</form>")
				if end < 0 {
					t.Fatalf("%s: the card %s has no end", c.name, id)
				}
				says := strings.Contains(body[m[0]:m[0]+end], "version classique")
				seen[id] = true
				if c.core && says && !later[id] {
					t.Errorf("%s: the card %s says it also applies to the classic version", c.name, id)
				}
				if !c.core && slices.Contains(examples, id) && !says {
					t.Errorf("%s: the card %s no longer says it applies to the classic version", c.name, id)
				}
			}
		}
		for _, id := range examples {
			if !seen[id] && id != "copie-delegue" {
				t.Errorf("%s: the card %s was not found on any page", c.name, id)
			}
		}
		t.Logf("%s: %d cards read", c.name, len(seen))
	}
}
