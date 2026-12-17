// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// « Rechercher mails… » on a record: received from any of its addresses, sent to any of them (To or
// Cc), exchanged; a group or a record without an address has none.
func TestRecordMails(t *testing.T) {
	account, h := serverAccount(t)
	res, body := get(t, h, "/ng/palette?mode=mails-fiche&adresse=/ng/contacts/c/7/f/c2&dossier=7", nil)
	body = html.UnescapeString(body)
	for _, want := range []string{"Rechercher les mails",
		`Mails de Julien Roux`, `/ng/recherche?q=` + url.QueryEscape("from:julien.roux@exemple.fr OR from:j.roux@perso.exemple.fr"),
		`Mails envoyés à Julien Roux`, `/ng/recherche?q=` + url.QueryEscape("tocc:julien.roux@exemple.fr OR tocc:j.roux@perso.exemple.fr"),
		`Mails échangés avec Julien Roux`, `/ng/recherche?q=` + url.QueryEscape("tofrom:julien.roux@exemple.fr OR tofrom:j.roux@perso.exemple.fr")} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	if res.StatusCode != http.StatusOK {
		t.Errorf("%d", res.StatusCode)
	}
	// The typed text narrows them.
	if _, body := get(t, h, "/ng/palette?mode=mails-fiche&adresse=/ng/contacts/c/7/f/c2&q=envoy", nil); strings.Contains(body, url.QueryEscape("from:")) ||
		strings.Contains(body, url.QueryEscape("tofrom:")) || !strings.Contains(body, url.QueryEscape("tocc:")) {
		t.Error("filtrées par le texte tapé")
	}
	// A directory entry too.
	if _, body := get(t, h, "/ng/palette?mode=mails-fiche&adresse=/ng/contacts/c/gal/f/accueil@exemple.fr", nil); !strings.Contains(body, url.QueryEscape("from:accueil@exemple.fr")) {
		t.Error("annuaire")
	}
	for _, bad := range []string{"/ng/contacts/c/7/f/g1", "/ng/contacts/c/7/f/c1,c2", "/ng/contacts/c/7/f/c1/action", "/ng/agenda", "/contacts/c/7/f/c1"} {
		if res, _ := get(t, h, "/ng/palette?mode=mails-fiche&adresse="+url.QueryEscape(bad), nil); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s : %d", bad, res.StatusCode)
		}
	}
	// A group, even one with an address of its own, and a record without one: nothing to look for.
	office, _ := account.CreateContact(t.Context(), mail.Contact{AddressBookID: "7", Group: true, NameFull: "Bureau", Emails: []string{"bureau@exemple.fr"}})
	bare, _ := account.CreateContact(t.Context(), mail.Contact{AddressBookID: "7", FirstName: "Sans", NameFamily: "Adresse"})
	for _, id := range []string{office, bare} {
		if res, _ := get(t, h, "/ng/palette?mode=mails-fiche&adresse="+url.QueryEscape("/ng/contacts/c/7/f/"+id), nil); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s : %d", id, res.StatusCode)
		}
	}
	if _, page := get(t, h, "/ng/contacts/c/7/f/"+office, nil); strings.Contains(page, `data-palette="mails-fiche"`) {
		t.Error("groupe avec une adresse : pas de « Mails »")
	}
	// An address with a space or quotes stays one term.
	odd, _ := account.CreateContact(t.Context(), mail.Contact{AddressBookID: "7", FirstName: "Jean", Emails: []string{`"jean dupont"@exemple.fr`, "jd@exemple.fr"}})
	if _, body := get(t, h, "/ng/palette?mode=mails-fiche&adresse="+url.QueryEscape("/ng/contacts/c/7/f/"+odd), nil); !strings.Contains(html.UnescapeString(body),
		url.QueryEscape(`from:"\"jean dupont\"@exemple.fr" OR from:jd@exemple.fr`)) {
		t.Errorf("guillemets : %s", body)
	}
	if res, _ := get(t, h, "/ng/palette?mode=mails-fiche&adresse="+url.QueryEscape("/ng/contacts/c/7/f/nulle"), nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("fiche inconnue : %d", res.StatusCode)
	}
	// The button: on a record with an address, not on a group.
	if _, page := get(t, h, "/ng/contacts/c/7/f/c2", nil); !strings.Contains(page, `data-palette="mails-fiche" data-id="7" data-adresse="/ng/contacts/c/7/f/c2"`) {
		t.Error("fiche : « Mails »")
	}
	if _, page := get(t, h, "/ng/contacts/c/7/f/g1", nil); strings.Contains(page, `data-palette="mails-fiche"`) {
		t.Error("groupe : pas de « Mails »")
	}
}
