// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

var bookRow = regexp.MustCompile(`data-carnet="a" data-email="([^"]+)" data-nom="([^"]*)" aria-label="Ajouter ([^"]+) en À"`)

// bookRows gives the address and the name of each row.
func bookRows(body string) []string {
	var out []string
	for _, m := range bookRow.FindAllStringSubmatch(body, -1) {
		out = append(out, m[1]+"|"+m[2])
	}
	return out
}

// The composer opens the address book from the À row; the dialog is outside the folded part.
func TestBookInComposer(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/nouveau", map[string]string{"HX-Request": "true"})
	for _, want := range []string{`data-action="carnet-destinataires" aria-haspopup="dialog" aria-label="Choisir dans le carnet d’adresses"`,
		`<dialog id="r-carnet" class="petit-dialogue r-carnet" aria-labelledby="r-carnet-titre">`,
		`<input type="search" id="r-carnet-q"`, `<select id="r-carnet-source" aria-label="Carnet"></select>`} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	// « carnet » is front.js's action that creates an address book: it would open behind.
	if strings.Contains(body, `data-action="carnet"`) {
		t.Error("la rédaction ouvrirait aussi la création d'un carnet")
	}
	// Its search has no name: nothing of it leaves with the message.
	dialog := body[strings.Index(body, `<dialog id="r-carnet"`):]
	dialog = dialog[:strings.Index(dialog, "</dialog>")]
	if strings.Contains(dialog, " name=") {
		t.Error("un champ du carnet partirait avec le message")
	}
}

// The sources are the address books and the directory, not the trash. A search gives a row per
// address, groups left out; the directory answers too.
func TestBookSearch(t *testing.T) {
	account, h := serverAccount(t)
	for _, c := range []mail.Contact{{AddressBookID: "7", Group: true, NameFull: "Liste interne", Emails: []string{"liste@exemple.fr"}},
		{AddressBookID: "7", Emails: []string{"solo@exemple.fr"}}} {
		if _, err := account.CreateContact(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}
	_, body := get(t, h, "/ng/redaction/carnets", nil)
	if !strings.HasPrefix(body, `<option value="7">Contacts</option>`) || !strings.Contains(body, `<option value="gal">Annuaire</option>`) ||
		strings.Contains(body, `value="3"`) {
		t.Errorf("sources : %s", body)
	}
	_, body = get(t, h, "/ng/redaction/carnet", nil)
	rows := bookRows(body)
	if !slices.Contains(rows, "julien.roux@exemple.fr|Julien Roux") || !slices.Contains(rows, "j.roux@perso.exemple.fr|Julien Roux") ||
		!slices.Contains(rows, "compta@exemple.fr|Comptabilité") || !slices.Contains(rows, "solo@exemple.fr|") ||
		strings.Contains(body, "Équipe planning") || strings.Contains(body, "liste@exemple.fr") || strings.Contains(body, "lettre@exemple.fr") {
		t.Errorf("Contacts : %v", rows)
	}
	for _, want := range []string{`aria-label="Ajouter Julien Roux en Cc">Cc</button>`, `aria-label="Ajouter Julien Roux en Cci">Cci</button>`} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	if _, body = get(t, h, "/ng/redaction/carnet?carnet=7&q=roux", nil); !slices.Equal(bookRows(body), []string{"julien.roux@exemple.fr|Julien Roux", "j.roux@perso.exemple.fr|Julien Roux"}) {
		t.Errorf("roux : %v", bookRows(body))
	}
	if _, body = get(t, h, "/ng/redaction/carnet?carnet=7&q=personne", nil); !strings.Contains(body, "Aucun contact pour « personne ».") {
		t.Errorf("sans résultat : %s", body)
	}
	if _, body = get(t, h, "/ng/redaction/carnet?carnet=gal&q=rh", nil); !slices.Equal(bookRows(body), []string{"rh@exemple.fr|Ressources humaines"}) {
		t.Errorf("annuaire : %v", bookRows(body))
	}
	if res, _ := get(t, h, "/ng/redaction/carnet?carnet=3", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("corbeille : %d", res.StatusCode)
	}
}

// A long address book comes by pages; the rest follows the first.
func TestBookPages(t *testing.T) {
	account, h := serverAccount(t)
	for i := range bookStep + 5 {
		if _, err := account.CreateContact(t.Context(), mail.Contact{AddressBookID: "7", FirstName: "Zoé", NameFamily: fmt.Sprintf("Essai %03d", i),
			Emails: []string{fmt.Sprintf("zoe%03d@exemple.fr", i)}}); err != nil {
			t.Fatal(err)
		}
	}
	_, first := get(t, h, "/ng/redaction/carnet?q=zo%C3%A9", nil)
	if n := len(bookRows(first)); n != bookStep || !strings.Contains(first, `data-carnet="suite" data-debut="50">Afficher la suite</button>`) {
		t.Fatalf("première page : %d", n)
	}
	_, rest := get(t, h, "/ng/redaction/carnet?q=zo%C3%A9&debut=50", nil)
	if rows := bookRows(rest); len(rows) != 5 || strings.Contains(rest, "Afficher la suite") || slices.Contains(bookRows(first), rows[0]) {
		t.Errorf("suite : %v", rows)
	}
}
