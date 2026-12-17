// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The reading pane makes its names buttons: the sender in the header, the recipients under it.
func TestReadingNamesOpenTheirMenu(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/d/2/m/3", nil)
	for _, want := range []string{
		`<button class="adresse" type="button" data-palette="adresse" data-adresse="sarah.benali@exemple.fr|Sarah Benali"`,
		`À : <button class="adresse" type="button" data-palette="adresse" data-adresse="camille.bernard@exemple.fr|Camille Bernard"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
}

// A known address offers its record; the searches name it exactly.
func TestPaletteKnownAddress(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/palette?mode=adresse&adresse="+url.QueryEscape("sarah.benali@exemple.fr|Sarah Benali"), nil)
	for _, want := range []string{"Écrire à Sarah Benali", "/ng/nouveau?a=sarah.benali%40exemple.fr%7CSarah&#43;Benali",
		"Mails de Sarah Benali", "/ng/recherche?q=de%3Asarah.benali%40exemple.fr",
		"Mails échangés avec Sarah Benali", "/ng/recherche?q=tofrom%3Asarah.benali%40exemple.fr",
		"Voir la fiche de Sarah Benali", `href="/ng/contacts/c/7/f/c5"`} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	if strings.Contains(body, "aux contacts") {
		t.Error("une adresse connue ne s'ajoute pas une seconde fois")
	}
	// The field filters the actions, as everywhere in the palette.
	_, body = get(t, h, "/ng/palette?mode=adresse&q=fiche&adresse="+url.QueryEscape("sarah.benali@exemple.fr|Sarah Benali"), nil)
	if strings.Contains(body, "crire à") || !strings.Contains(body, "Voir la") {
		t.Errorf("filtre : %s", body)
	}
}

// An unknown address is added in one click, with its name split as Classic does, and only once.
func TestQuickContact(t *testing.T) {
	account, h := serverAccount(t)
	who := "jean.dupont@exemple.org|Jean Dupont"
	_, body := get(t, h, "/ng/palette?mode=adresse&adresse="+url.QueryEscape(who), nil)
	if !strings.Contains(body, "Ajouter Jean Dupont aux contacts") || !strings.Contains(body, "/ng/contacts/rapide") {
		t.Fatalf("pas d'ajout proposé : %s", body)
	}
	form := url.Values{"adresse": {"jean.dupont@exemple.org"}, "nom": {"Jean Dupont"}}
	for range 2 {
		if res, _ := sendForm(t, h, "/ng/contacts/rapide", form); res.StatusCode != http.StatusNoContent {
			t.Fatalf("ajout : %d", res.StatusCode)
		}
	}
	found, _ := account.ListContacts(context.Background(), mail.AddressBookContacts, "jean.dupont@exemple.org", 0, 10)
	if len(found) != 1 || found[0].FirstName != "Jean" || found[0].NameFamily != "Dupont" {
		t.Fatalf("fiches : %+v", found)
	}
	if _, body = get(t, h, "/ng/palette?mode=adresse&adresse="+url.QueryEscape(who), nil); !strings.Contains(body, "Voir la fiche de Jean Dupont") {
		t.Error("la fiche créée est proposée ensuite")
	}
}

// What is not an address offers nothing, and is not added; nor without the CSRF token.
func TestAddressRefused(t *testing.T) {
	account, h := serverAccount(t)
	for _, bad := range []string{"", "pas une adresse|", "a b@c.fr|", `x"@y.fr|`, "a@b@c.fr|"} {
		if _, body := get(t, h, "/ng/palette?mode=adresse&adresse="+url.QueryEscape(bad), nil); strings.Contains(body, "crire à") {
			t.Errorf("%q : des actions", bad)
		}
	}
	if res, _ := sendForm(t, h, "/ng/contacts/rapide", url.Values{"adresse": {"a b@c.fr"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("adresse illisible : %d", res.StatusCode)
	}
	if res, _ := postWith(t, h, "/ng/contacts/rapide", "adresse", "x@y.fr", "", nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("sans jeton : %d", res.StatusCode)
	}
	if found, _ := account.ListContacts(context.Background(), mail.AddressBookContacts, "x@y.fr", 0, 10); len(found) != 0 {
		t.Errorf("ajoutée sans jeton : %+v", found)
	}
}

// Classic's « Mails envoyés à », the address copied, and a filter for its mails: the form opens
// filled, From containing the address, named after it.
func TestPaletteAddressMore(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/palette?mode=adresse&adresse="+url.QueryEscape("sarah.benali@exemple.fr|Sarah Benali"), nil)
	for _, want := range []string{"Mails envoyés à Sarah Benali", "/ng/recherche?q=%C3%A0%3Asarah.benali%40exemple.fr",
		`data-action="copier" data-copier="sarah.benali@exemple.fr"`, "Copier l’adresse",
		"Créer un filtre pour les mails de Sarah Benali", `href="/ng/reglages/regles/modifier?de=sarah.benali%40exemple.fr&amp;nomde=Sarah&#43;Benali"`} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	_, body = get(t, h, "/ng/reglages/regles/modifier?de=sarah.benali%40exemple.fr&nomde=Sarah+Benali", nil)
	for _, want := range []string{`value="Messages de Sarah Benali"`, `value="sarah.benali@exemple.fr"`} {
		if !strings.Contains(body, want) {
			t.Errorf("filtre prérempli : manque %s", want)
		}
	}
	// What is not an address fills nothing.
	if _, body = get(t, h, "/ng/reglages/regles/modifier?de=pas+une+adresse", nil); strings.Contains(body, "Messages de") {
		t.Error("une adresse illisible préremplit le filtre")
	}
	// The demo searches what was sent to the address, as Zimbra's to:.
	_, body = get(t, h, "/ng/recherche?q="+url.QueryEscape("à:julien"), nil)
	if !strings.Contains(body, `data-conv="3"`) || strings.Contains(body, `data-conv="2"`) {
		t.Errorf("à: dans la démo : %v", rows(body))
	}
}

// The search field's cross is ours: a link to the inbox, only while a search is shown. The browser's own
// cross belongs to the field, and a click on it gives the field the focus, which opens the palette.
func TestSearchCrossIsALink(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/recherche?q=facture", nil)
	for _, want := range []string{`class="recherche avec-croix"`, `<a class="effacer-recherche" href="/ng/"`, `aria-label="Effacer la recherche"`} {
		if !strings.Contains(body, want) {
			t.Errorf("la recherche affichée : manque %s", want)
		}
	}
	if i := strings.Index(body, `class="effacer-recherche"`); i >= 0 && strings.Contains(body[i:i+300], "data-ouvre-palette") {
		t.Error("la croix ouvrirait la palette")
	}
	if _, body = get(t, h, "/ng/", nil); strings.Contains(body, "effacer-recherche") || strings.Contains(body, "avec-croix") {
		t.Error("une croix sans recherche")
	}
}
