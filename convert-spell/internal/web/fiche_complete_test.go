// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The whole record, as Classic's: several numbers, addresses, sites, dates and custom fields, each
// of its kind, and the rest of the name. Empty rows are left out; a kind the form does not know
// becomes the list's « other ».
func TestContactFullRecord(t *testing.T) {
	account, h := serverAccount(t)
	form := url.Values{
		"prenom": {"Inès"}, "nom": {"Garcia"}, "civilite": {"Mme"}, "deuxiemeprenom": {"Maria"}, "suffixe": {"Jr"}, "nomjeunefille": {"Lopez"}, "alias": {"Iné"},
		"email":    {"ines@exemple.fr", "", "ig@exemple.fr"},
		"tel-type": {"workPhone", "workFax", "inconnu", "mobilePhone"}, "tel-numero": {"01 11", "01 22", "01 33", ""},
		"adr-type": {"home", "work", "work"}, "adr-rue": {"1 rue A\nBâtiment B", "", ""}, "adr-cp": {"75011", "", "69001"},
		"adr-ville": {"Paris", "", "Lyon"}, "adr-region": {"", "", "Rhône"}, "adr-pays": {"France", "", ""},
		"site-type": {"workURL", "homeURL"}, "site-url": {"https://garcia.exemple.fr", "ftp://garcia.exemple.fr"},
		"date-type": {"birthday", "anniversary"}, "date-valeur": {"--03-12", "2010-06-01"},
		"autre": {"Badge 42", ""},
	}
	res, _ := sendScript(t, h, "/ng/contacts/c/7", "/ng/contacts/c/7", form)
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("création : code %d", res.StatusCode)
	}
	id := res.Header.Get("HX-Redirect")[len("/ng/contacts/c/7/f/"):]
	c, err := account.Contact(t.Context(), "7", id)
	if err != nil {
		t.Fatal(err)
	}
	want := mail.Contact{ID: id, AddressBookID: "7", FirstName: "Inès", NameFamily: "Garcia", Prefix: "Mme", Middle: "Maria", Suffix: "Jr", Maiden: "Lopez", Nickname: "Iné",
		Emails:    []string{"ines@exemple.fr", "ig@exemple.fr"},
		Phones:    []mail.Phone{{Kind: "workPhone", Number: "01 11"}, {Kind: "workFax", Number: "01 22"}, {Kind: "otherPhone", Number: "01 33"}},
		Addresses: []mail.PostalAddress{{Kind: "home", Street: "1 rue A\nBâtiment B", PostalCode: "75011", City: "Paris", Country: "France"}, {Kind: "work", PostalCode: "69001", City: "Lyon", State: "Rhône"}},
		Sites:     []mail.Site{{Kind: "workURL", URL: "https://garcia.exemple.fr"}, {Kind: "homeURL", URL: "ftp://garcia.exemple.fr"}},
		Dates:     []mail.ContactDate{{Kind: "birthday", Date: "--03-12"}, {Kind: "anniversary", Date: "2010-06-01"}},
		Others:    []string{"Badge 42"}}
	if !reflect.DeepEqual(*c, want) {
		t.Fatalf("enregistré :\n%+v\nattendu :\n%+v", *c, want)
	}

	// The record shows each with its kind; an http address is a link, another one stays text.
	_, body := get(t, h, "/ng/contacts/c/7/f/"+id, map[string]string{"HX-Request": "true", "HX-Target": "lecture"})
	for _, expected := range []string{"<dt>Nom complet</dt><dd>Mme Inès Maria Garcia, Jr</dd>", "<dt>Alias</dt><dd>Iné</dd>", "<dt>Nom de jeune fille</dt><dd>Lopez</dd>",
		"<dt>Bureau</dt>", "<dt>Fax professionnel</dt>", "<dt>Autre</dt>", `href="tel:01%2011"`,
		"<dt>Adresse du domicile</dt>", "1 rue A\nBâtiment B\n75011 Paris\nFrance", "<dt>Adresse professionnelle</dt>", "69001 Lyon\nRhône\n",
		`<a class="lien" href="https://garcia.exemple.fr" target="_blank" rel="noopener noreferrer">`, "<dd>ftp://garcia.exemple.fr</dd>",
		"<dt>Anniversaire</dt><dd>--03-12</dd>", "<dt>Anniversaire/Fête</dt><dd>01/06/2010</dd>", "<dt>Personnalisé</dt><dd>Badge 42</dd>"} {
		if !strings.Contains(body, expected) {
			t.Errorf("fiche : %q absent", expected)
		}
	}

	// The form gives back each row, its kind chosen, then one empty row per list; a date without
	// its year stays text.
	_, body = get(t, h, "/ng/contacts/c/7/f/"+id+"/modifier", map[string]string{"HX-Request": "true", "HX-Target": "lecture"})
	for _, expected := range []string{`<option value="workFax" selected>Fax professionnel</option>`, `<option value="otherPhone" selected>Autre</option>`,
		`name="tel-numero" type="tel" value="01 33"`, `name="tel-numero" type="tel" value=""`, `<option value="mobilePhone" selected>Mobile</option>`,
		`<textarea name="adr-rue" rows="2" aria-label="Rue">1 rue A`, `name="adr-region" value="Rhône"`,
		`<input name="date-valeur" value="--03-12"`, `<input name="date-valeur" type="date" value="2010-06-01"`, `name="autre" value="Badge 42"`,
		`<details class="form-plus" open>`, `name="civilite" value="Mme"`, `name="email" type="email" value="ig@exemple.fr"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("formulaire : %q absent", expected)
		}
	}
	if strings.Count(body, `name="tel-numero"`) != 4 || strings.Count(body, `name="adr-rue"`) != 3 || strings.Count(body, `name="email"`) != 3 {
		t.Errorf("une ligne vide de plus par liste : %d numéros, %d adresses, %d e-mails",
			strings.Count(body, `name="tel-numero"`), strings.Count(body, `name="adr-rue"`), strings.Count(body, `name="email"`))
	}

	// Claire Martin has a mobile and an address only: her form opens « Plus de champs », and offers
	// an office number next.
	_, body = get(t, h, "/ng/contacts/c/7/f/c1/modifier", map[string]string{"HX-Request": "true", "HX-Target": "lecture"})
	last := body[strings.LastIndex(body, `name="tel-type"`):]
	if !strings.Contains(body, `<details class="form-plus" open>`) || !strings.Contains(last[:strings.Index(last, "</select>")], `<option value="workPhone" selected>`) {
		t.Error("fiche avec un mobile et une adresse : plus de champs ouvert, et Bureau proposé")
	}

	// Edited: one number less, the address moved to « Autre », a site emptied.
	form.Set("tel-type", "workFax")
	form["tel-numero"] = []string{"01 22"}
	form["adr-type"] = []string{"other"}
	form["adr-rue"], form["adr-cp"], form["adr-ville"], form["adr-region"], form["adr-pays"] = []string{"9 quai C"}, []string{""}, []string{"Nantes"}, []string{""}, []string{""}
	form["site-url"] = []string{"", "ftp://garcia.exemple.fr"}
	if res, _ := sendScript(t, h, "/ng/contacts/c/7/f/"+id, "/ng/contacts/c/7", form); res.StatusCode != http.StatusNoContent {
		t.Fatalf("modification : code %d", res.StatusCode)
	}
	c, _ = account.Contact(t.Context(), "7", id)
	if !reflect.DeepEqual(c.Phones, []mail.Phone{{Kind: "workFax", Number: "01 22"}}) || !reflect.DeepEqual(c.Addresses, []mail.PostalAddress{{Kind: "other", Street: "9 quai C", City: "Nantes"}}) ||
		!reflect.DeepEqual(c.Sites, []mail.Site{{Kind: "homeURL", URL: "ftp://garcia.exemple.fr"}}) {
		t.Errorf("modifié : %+v / %+v / %+v", c.Phones, c.Addresses, c.Sites)
	}
}
