// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The card over an address, as Classic's tooltip on a person: from the account's contacts, else the
// directory, else the address alone; nothing from anywhere else; the address in the body.
func TestPersonCard(t *testing.T) {
	account, h := serverAccount(t)
	card := func(a string) (*http.Response, string) {
		t.Helper()
		return sendForm(t, h, "/ng/contacts/carte", url.Values{"a": {a}})
	}
	res, body := card("claire.martin@exemple.fr")
	for _, want := range []string{"<strong>Claire Martin</strong>", "Coordinatrice", "<dt>Mobile</dt><dd>06 12 34 56 78</dd>", "<dt>Bureau</dt><dd>01 23 45 67 89</dd>",
		"<dt>E-mail</dt><dd>claire.martin@exemple.fr</dd>", `<img class="av av-photo" src="/ng/contacts/c/7/f/c1/photo" alt="">`,
		`href="/ng/contacts/c/7/f/c1">Ouvrir la fiche</a>`} {
		if !strings.Contains(body, want) {
			t.Errorf("contact : manque %q", want)
		}
	}
	if res.StatusCode != http.StatusOK || res.Header.Get("Cache-Control") != "private, no-store" || strings.Contains(body, "12 rue des Lilas") {
		t.Errorf("contact : %d %v", res.StatusCode, res.Header)
	}
	if mobile, work := strings.Index(body, "Mobile"), strings.Index(body, "Bureau"); mobile > work {
		t.Error("l'ordre de Classic : mobile, bureau, domicile")
	}
	_, body = card("accueil@exemple.fr")
	for _, want := range []string{"<strong>Accueil</strong>", `src="/ng/contacts/c/gal/f/accueil@exemple.fr/photo"`, "01 00 00 00 00", "Ouvrir dans l’annuaire"} {
		if !strings.Contains(body, want) {
			t.Errorf("annuaire : manque %q", want)
		}
	}
	_, body = card("inconnu@exemple.invalid")
	if !strings.Contains(body, "<strong>inconnu@exemple.invalid</strong>") || !strings.Contains(body, "Ni dans vos contacts ni dans l’annuaire.") || strings.Contains(body, "<img") {
		t.Errorf("inconnue : %s", body)
	}
	for _, b := range []string{"claire.martin@exemple.fr", "accueil@exemple.fr", "inconnu@exemple.invalid"} {
		if _, body = card(b); strings.Contains(body, "http") || strings.Contains(body, "//") {
			t.Errorf("%s : une adresse hors du front", b)
		}
	}
	// A record: the address hovered, not its others, nor its notes, which are a directory entry's.
	if _, body = card("julien.roux@exemple.fr"); !strings.Contains(body, "julien.roux@exemple.fr") || strings.Contains(body, "j.roux@perso.exemple.fr") {
		t.Error("une fiche : l'adresse survolée seule")
	}
	if _, body = card("marc.lefevre@exemple.fr"); strings.Contains(body, "Suit le contrat") {
		t.Error("une fiche : pas ses notes")
	}
	// Classic's numbers, in its order, and those alone.
	if _, err := account.CreateContact(t.Context(), mail.Contact{AddressBookID: "7", FirstName: "Rang", Emails: []string{"rang@exemple.fr"},
		Phones: []mail.Phone{{Kind: "workFax", Number: "09 09"}, {Kind: "homePhone", Number: "03 03"}, {Kind: "workPhone", Number: "02 02"}, {Kind: "mobilePhone", Number: "01 01"}}}); err != nil {
		t.Fatal(err)
	}
	_, body = card("rang@exemple.fr")
	if m, w, d := strings.Index(body, "01 01"), strings.Index(body, "02 02"), strings.Index(body, "03 03"); m < 0 || m > w || w > d || strings.Contains(body, "09 09") {
		t.Errorf("numéros : %d %d %d", m, w, d)
	}
	// In the trash, no longer whose it is.
	if err := account.ActContact(t.Context(), "c1", mail.ContactTrash, ""); err != nil {
		t.Fatal(err)
	}
	if _, body = card("claire.martin@exemple.fr"); !strings.Contains(body, "Ni dans vos contacts ni dans l’annuaire.") {
		t.Error("à la corbeille : plus sa carte")
	}
	for _, bad := range []string{"", "pas une adresse", "Claire <claire.martin@exemple.fr>", strings.Repeat("a", 250) + "@exemple.fr", "a@b@c"} {
		if res, _ := card(bad); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%q : %d", bad, res.StatusCode)
		}
	}
	if res, _ := submit(t, h, http.MethodPost, "/ng/contacts/carte", nil, url.Values{"a": {"claire.martin@exemple.fr"}}, nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("sans jeton : %d", res.StatusCode)
	}
	if res, _ := get(t, h, "/ng/contacts/carte?a=claire.martin@exemple.fr", nil); res.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("en GET : %d", res.StatusCode)
	}
}

// cardFails is an account whose server does not answer when asked whose an address is.
type cardFails struct{ *demo.Store }

func (cardFails) ContactByAddress(context.Context, string) (*mail.Contact, error) {
	return nil, errors.New("le serveur ne répond pas")
}

// A server that does not answer is not an address nobody knows.
func TestPersonCardFailure(t *testing.T) {
	h := serverWith(t, cardFails{demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))})
	res, body := sendForm(t, h, "/ng/contacts/carte", url.Values{"a": {"claire.martin@exemple.fr"}})
	if res.StatusCode != http.StatusInternalServerError || strings.Contains(body, "Ni dans vos contacts") {
		t.Errorf("serveur muet : %d %q", res.StatusCode, body)
	}
}
