// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The contacts' list offers its selection as the mail's does: a tick on each record, the bar that
// acts on them, except in the directory and the trash.
func TestContactsSelectionOffered(t *testing.T) {
	account, h := serverAccount(t)
	_, page := get(t, h, "/ng/contacts/c/7", nil)
	for _, want := range []string{`data-fiches="/ng/contacts/c/7" data-carnet="7"`, `<div id="lot" class="lot" data-genre="m" hidden>`,
		`<input class="coche" type="checkbox" value="c1" aria-label="Sélectionner : Claire Martin" data-coche data-a="claire.martin@exemple.fr|Claire Martin">`,
		// A group writes to its members.
		`value="g1" aria-label="Sélectionner : Équipe planning" data-coche data-a="claire.martin@exemple.fr|Claire Martin` + "\n" + `julien.roux@exemple.fr|Julien Roux` + "\n" + `externe@exemple.fr|">`,
		`data-lot-fiches="ecrire"`, `data-lot-fiches="imprimer"`, `data-lot-fiches="etiqueter"`, `data-lot-fiches="deplacer"`, `data-lot-fiches="trash"`} {
		if !strings.Contains(page, want) {
			t.Errorf("carnet : manque %s", want)
		}
	}
	// A record without an address writes to nobody.
	if !strings.Contains(page, `value="c6" aria-label="Sélectionner : Comptabilité" data-coche data-a="compta@exemple.fr|Comptabilité"`) {
		t.Error("une fiche d'organisation : son adresse")
	}
	// A group writes to its members who have an address, never to an address of its own.
	if _, err := account.CreateContact(t.Context(), mail.Contact{AddressBookID: "7", Group: true, NameFull: "Bureau", Emails: []string{"bureau@exemple.fr"},
		Members: []mail.Member{{Name: "Sans adresse", Type: "C", Value: "c9"}, {Email: "nadia.ferreira@exemple.fr"}}}); err != nil {
		t.Fatal(err)
	}
	if _, page := get(t, h, "/ng/contacts/c/7", nil); !strings.Contains(page, `aria-label="Sélectionner : Bureau" data-coche data-a="nadia.ferreira@exemple.fr|">`) {
		t.Error("un groupe : ses membres qui ont une adresse")
	}
	// A book shared for reading: writing and printing, nothing that changes it.
	if err := account.Mount(t.Context(), shareReceived(t, account, "/Contacts")); err != nil {
		t.Fatal(err)
	}
	books, _ := account.AddressBooks(t.Context())
	i := slices.IndexFunc(books, func(f mail.Folder) bool { return f.Link })
	if _, page := get(t, h, "/ng/contacts/c/"+books[i].ID, nil); !strings.Contains(page, `data-lot-fiches="ecrire"`) || !strings.Contains(page, `data-lot-fiches="imprimer"`) ||
		strings.Contains(page, `data-lot-fiches="etiqueter"`) || strings.Contains(page, `data-lot-fiches="deplacer"`) || strings.Contains(page, `data-lot-fiches="trash"`) {
		t.Error("en lecture seule : écrire et imprimer seulement")
	}
	for _, book := range []string{"gal", "3"} {
		if _, page := get(t, h, "/ng/contacts/c/"+book, nil); strings.Contains(page, "data-coche") || strings.Contains(page, `id="lot"`) {
			t.Errorf("%s : pas de sélection", book)
		}
	}
}

// Several records at once, through the record's action address: in the trash, tagged, moved; the
// list comes back.
func TestContactsSelectionActs(t *testing.T) {
	account, h := serverAccount(t)
	in := func(book string) []string {
		t.Helper()
		l, err := account.ListContacts(t.Context(), book, "", 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, c := range l {
			ids = append(ids, c.ID)
		}
		return ids
	}
	res, _ := sendForm(t, h, "/ng/contacts/c/7/f/c3,c4/action", url.Values{"op": {"tag"}, "cible": {"RH"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/contacts/c/7" {
		t.Errorf("étiqueter : %d %v", res.StatusCode, res.Header)
	}
	for _, id := range []string{"c3", "c4"} {
		c, err := account.Contact(t.Context(), "7", id)
		if err != nil || !slices.ContainsFunc(c.Tags, func(g mail.Tag) bool { return g.Name == "RH" }) {
			t.Errorf("%s étiquetée : %v %v", id, c, err)
		}
	}
	res, _ = sendForm(t, h, "/ng/contacts/c/7/f/c1,c2/action", url.Values{"op": {"trash"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/contacts/c/7" {
		t.Errorf("corbeille : %d %v", res.StatusCode, res.Header)
	}
	if trash := in("3"); !slices.Contains(trash, "c1") || !slices.Contains(trash, "c2") {
		t.Errorf("corbeille : %v", trash)
	}
	// One record tagged comes back to its record, as before.
	res, _ = sendForm(t, h, "/ng/contacts/c/7/f/c5/action", url.Values{"op": {"tag"}, "cible": {"Planning"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/contacts/c/7/f/c5" {
		t.Errorf("une fiche : %d %v", res.StatusCode, res.Header)
	}
	// Unreadable or too large, refused before the server is asked.
	for _, ids := range []string{"c3,,c4", ",c3", strings.Repeat("c3,", maxSelectedContacts) + "c4"} {
		if res, _ := sendForm(t, h, "/ng/contacts/c/7/f/"+ids+"/action", url.Values{"op": {"trash"}}); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%.20s… : %d", ids, res.StatusCode)
		}
	}
	if in := in("7"); !slices.Contains(in, "c3") || !slices.Contains(in, "c4") {
		t.Errorf("refusées : rien n'a bougé, %v", in)
	}
}

// Printing the selection: those records alone, said in the title.
func TestContactsSelectionPrinted(t *testing.T) {
	_, h := serverAccount(t)
	res, page := get(t, h, "/ng/contacts/c/7/imprimer?f=c5,c1", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(page, "Claire Martin") || !strings.Contains(page, "Sarah Benali") ||
		strings.Contains(page, "Julien Roux") || !strings.Contains(page, "Contacts · 2 fiches") {
		t.Errorf("sélection : %d %s", res.StatusCode, page)
	}
	if _, page := get(t, h, "/ng/contacts/c/7/imprimer?f=c5", nil); !strings.Contains(page, "Contacts · 1 fiche<") {
		t.Error("une fiche : au singulier")
	}
	if res, _ := get(t, h, "/ng/contacts/c/7/imprimer?f="+strings.Repeat("c1,", maxSelectedContacts)+"c2", nil); res.StatusCode != http.StatusBadRequest {
		t.Errorf("trop grande : %d", res.StatusCode)
	}
	if _, page := get(t, h, "/ng/contacts/c/7/imprimer", nil); !strings.Contains(page, "Julien Roux") {
		t.Error("sans sélection : tout le carnet, comme avant")
	}
}

// Writing to the selection: the recipients come in the body, under the CSRF token; the composer
// opens with all of them.
func TestContactsSelectionWrites(t *testing.T) {
	_, h := serverAccount(t)
	res, body := sendForm(t, h, "/ng/nouveau", url.Values{"a": {"claire.martin@exemple.fr|Claire Martin", "julien.roux@exemple.fr|Julien Roux", "externe@exemple.fr|"}})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	for _, want := range []string{"claire.martin@exemple.fr", "julien.roux@exemple.fr", "externe@exemple.fr"} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/ng/nouveau", strings.NewReader("a=claire.martin%40exemple.fr%7C"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-Front", "1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Errorf("sans jeton : %d", w.Code)
	}
}
