// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The « Groupe » menu: the account's groups for the records, then a new group.
func TestGroupsPalette(t *testing.T) {
	account, h := serverAccount(t)
	if _, err := account.CreateContact(t.Context(), mail.Contact{AddressBookID: "13", Group: true, NameFull: "Anciens", Members: []mail.Member{{Email: "a@exemple.fr"}}}); err != nil {
		t.Fatal(err)
	}
	res, body := get(t, h, "/ng/palette?mode=groupes&adresse=/ng/contacts/c/7/f/c4,c5&dossier=7", nil)
	for _, want := range []string{"Ajouter au groupe", "Équipe planning", `hx-post="/ng/contacts/c/7/f/c4,c5/groupe"`, `&#34;groupe&#34;:&#34;g1&#34;`,
		"Anciens", "Contacts émis", `data-action="groupe-nouveau"`, "Nouveau groupe avec la sélection…"} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	if res.StatusCode != http.StatusOK || strings.Index(body, "Anciens") > strings.Index(body, "Équipe planning") || strings.Contains(body, "Claire Martin") {
		t.Errorf("%d : par ordre de nom", res.StatusCode)
	}
	// The typed text narrows the groups.
	if _, body := get(t, h, "/ng/palette?mode=groupes&adresse=/ng/contacts/c/7/f/c4&dossier=7&q=plan", nil); strings.Contains(body, "Anciens") || !strings.Contains(body, "Équipe planning") {
		t.Error("filtrés par le texte tapé")
	}
	for _, bad := range []string{"/ng/contacts/c/7/f/c4/action", "/ng/agenda", "/contacts/c/7/f/c4", "/ng/contacts/c/7/f/c4/../x"} {
		if res, _ := get(t, h, "/ng/palette?mode=groupes&adresse="+url.QueryEscape(bad), nil); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s : %d", bad, res.StatusCode)
		}
	}
	// The button on a record, not on a group's.
	if _, page := get(t, h, "/ng/contacts/c/7/f/c4", nil); !strings.Contains(page, `data-palette="groupes" data-id="7" data-adresse="/ng/contacts/c/7/f/c4"`) {
		t.Error("fiche : « Ajouter à un groupe »")
	}
	if _, page := get(t, h, "/ng/contacts/c/7/f/g1", nil); strings.Contains(page, `data-palette="groupes"`) {
		t.Error("groupe : pas d'ajout à un groupe")
	}
	if _, page := get(t, h, "/ng/contacts/c/7", nil); !strings.Contains(page, `data-lot-fiches="groupe"`) {
		t.Error("barre de la sélection : « Ajouter à un groupe »")
	}
}

// Records join a group as references to them; a group, an address already there, a record
// without one are skipped; nothing to add is said.
func TestAddToGroup(t *testing.T) {
	account, h := serverAccount(t)
	if _, err := account.CreateContact(t.Context(), mail.Contact{AddressBookID: "7", FirstName: "Sans", NameFamily: "Adresse"}); err != nil {
		t.Fatal(err)
	}
	all, _ := account.ListContacts(t.Context(), "7", "Sans", 0, 10)
	// A group, even one with an address of its own, does not join; nor does Nadia's address twice.
	office, _ := account.CreateContact(t.Context(), mail.Contact{AddressBookID: "7", Group: true, NameFull: "Bureau", Emails: []string{"bureau@exemple.fr"}})
	twin, _ := account.CreateContact(t.Context(), mail.Contact{AddressBookID: "7", FirstName: "Nadia", NameFamily: "F.", Emails: []string{"Nadia.Ferreira@exemple.fr"}})
	res, _ := sendForm(t, h, "/ng/contacts/c/7/f/c4,c5,c1,g1,"+all[0].ID+","+office+","+twin+"/groupe", url.Values{"groupe": {"g1"}, "carnet-groupe": {"7"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("%d", res.StatusCode)
	}
	g, _ := account.Contact(t.Context(), "7", "g1")
	var refs []string
	for _, m := range g.Members {
		if m.Type == "C" {
			refs = append(refs, m.Value+"="+m.Email)
		}
	}
	if !slices.Equal(refs, []string{"c4=nadia.ferreira@exemple.fr", "c5=sarah.benali@exemple.fr"}) || len(g.Members) != 5 {
		t.Errorf("membres : %+v", g.Members)
	}
	res, body := sendForm(t, h, "/ng/contacts/c/7/f/c4,c5/groupe", url.Values{"groupe": {"g1"}, "carnet-groupe": {"7"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "déjà dans le groupe") {
		t.Errorf("une seconde fois : %d %s", res.StatusCode, body)
	}
	if res, _ := sendForm(t, h, "/ng/contacts/c/7/f/c4/groupe", url.Values{"groupe": {"c1"}, "carnet-groupe": {"7"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("pas un groupe : %d", res.StatusCode)
	}
	for _, book := range []string{"gal", "3"} {
		if res, _ := sendForm(t, h, "/ng/contacts/c/7/f/c4/groupe", url.Values{"groupe": {"g1"}, "carnet-groupe": {book}}); res.StatusCode != http.StatusNotFound {
			t.Errorf("groupe de %s : %d", book, res.StatusCode)
		}
	}
	// A record of a share joins as its address: no reference across accounts.
	if err := account.Mount(t.Context(), shareReceived(t, account, "/Contacts")); err != nil {
		t.Fatal(err)
	}
	books, _ := account.AddressBooks(t.Context())
	shared := books[slices.IndexFunc(books, func(f mail.Folder) bool { return f.Link })]
	if res, _ := sendForm(t, h, "/ng/contacts/c/"+shared.ID+"/f/zid-rh:301/groupe", url.Values{"groupe": {"g1"}, "carnet-groupe": {"7"}}); res.StatusCode != http.StatusNoContent {
		t.Errorf("fiche d'un partage : %d", res.StatusCode)
	}
	g, _ = account.Contact(t.Context(), "7", "g1")
	if last := g.Members[len(g.Members)-1]; last.Type != "I" || !strings.Contains(last.Value, "@") || strings.Contains(last.Value, "zid") {
		t.Errorf("fiche d'un partage : %+v", last)
	}
	// A group of a share read only is not changed from here.
	if res, _ := sendForm(t, h, "/ng/contacts/c/7/f/c4/groupe", url.Values{"groupe": {"zid-rh:301"}, "carnet-groupe": {shared.ID}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("groupe d'un partage en lecture : %d", res.StatusCode)
	}
	for _, ids := range []string{"c4,,c5", strings.Repeat("c4,", maxGroupAdd) + "c5"} {
		if res, _ := sendForm(t, h, "/ng/contacts/c/7/f/"+ids+"/groupe", url.Values{"groupe": {"g1"}, "carnet-groupe": {"7"}}); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%.12s… : %d", ids, res.StatusCode)
		}
	}
}

// « Nouveau groupe avec la sélection »: named, made of references to the records, opened.
func TestNewGroupFromSelection(t *testing.T) {
	account, h := serverAccount(t)
	res, _ := sendForm(t, h, "/ng/contacts/c/7/f/c3,c4,g1/nouveau-groupe", url.Values{"nom": {"  Projet  "}})
	loc := res.Header.Get("Location")
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(loc, "/ng/contacts/c/7/f/") {
		t.Fatalf("%d %s", res.StatusCode, loc)
	}
	g, err := account.Contact(t.Context(), "7", strings.TrimPrefix(loc, "/ng/contacts/c/7/f/"))
	if err != nil || !g.Group || g.NameFull != "Projet" || len(g.Members) != 2 || g.Members[0].Type != "C" || g.Members[0].Value != "c3" || g.Members[1].Value != "c4" {
		t.Errorf("%+v %v", g, err)
	}
	if res, body := sendForm(t, h, "/ng/contacts/c/7/f/c3/nouveau-groupe", url.Values{"nom": {" "}}); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Donnez un nom") {
		t.Errorf("sans nom : %d", res.StatusCode)
	}
	if res, _ := sendForm(t, h, "/ng/contacts/c/7/f/g1/nouveau-groupe", url.Values{"nom": {"Vide"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("sans adresse : %d", res.StatusCode)
	}
	if res, _ := sendForm(t, h, "/ng/contacts/c/gal/f/anne@exemple.fr/nouveau-groupe", url.Values{"nom": {"X"}}); res.StatusCode != http.StatusNotFound {
		t.Errorf("dans l'annuaire : %d", res.StatusCode)
	}
	if err := account.Mount(t.Context(), shareReceived(t, account, "/Contacts")); err != nil {
		t.Fatal(err)
	}
	books, _ := account.AddressBooks(t.Context())
	shared := books[slices.IndexFunc(books, func(f mail.Folder) bool { return f.Link })]
	if res, _ := sendForm(t, h, "/ng/contacts/c/"+shared.ID+"/f/zid-rh:301/nouveau-groupe", url.Values{"nom": {"X"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("dans un partage : %d", res.StatusCode)
	}
}

// The books whose groups are offered and changed: the account's own, never the directory, the
// trash, a share, even a writable one.
func TestOwnBook(t *testing.T) {
	for _, c := range []struct {
		book mail.Folder
		want bool
	}{
		{mail.Folder{ID: "7"}, true},
		{mail.Folder{ID: "300"}, true},
		{mail.Folder{ID: mail.AddressBookDirectory}, false},
		{mail.Folder{ID: mail.AddressBookTrash}, false},
		{mail.Folder{ID: "301", Trash: true}, false},
		{mail.Folder{ID: "302", Link: true, Share: true, Rights: "rwidx"}, false},
		{mail.Folder{ID: "303", Share: true, Rights: "r"}, false},
	} {
		if ownBook(c.book) != c.want {
			t.Errorf("%+v : %v", c.book, !c.want)
		}
	}
}

// sharedGroup is an account given a share it may write, holding a group.
type sharedGroup struct{ *demo.Store }

func (s sharedGroup) AddressBooks(ctx context.Context) ([]mail.Folder, error) {
	l, err := s.Store.AddressBooks(ctx)
	return append(l, mail.Folder{ID: "999", Name: "Équipe de Jo", View: "contact", Link: true, Share: true, Rights: "rwidx"}), err
}

func (s sharedGroup) Contact(ctx context.Context, book, id string) (*mail.Contact, error) {
	if book == "999" {
		return &mail.Contact{ID: id, AddressBookID: book, Group: true, NameFull: "Jo"}, nil
	}
	return s.Store.Contact(ctx, book, id)
}

func (s sharedGroup) ListContacts(ctx context.Context, book, q string, offset, limit int) ([]mail.Contact, error) {
	if book == "999" {
		return []mail.Contact{{ID: "g9", AddressBookID: book, Group: true, NameFull: "Groupe de Jo"}}, nil
	}
	return s.Store.ListContacts(ctx, book, q, offset, limit)
}

// A group of a share, even a writable one, is not offered nor changed: a reference to a record of
// this mailbox would mean nothing in another.
func TestGroupOfShareRefused(t *testing.T) {
	h := serverWith(t, sharedGroup{demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))})
	if _, body := get(t, h, "/ng/palette?mode=groupes&adresse=/ng/contacts/c/7/f/c4&dossier=7", nil); strings.Contains(body, "Groupe de Jo") || !strings.Contains(body, "Équipe planning") {
		t.Error("palette : les groupes du compte seulement")
	}
	res, body := sendForm(t, h, "/ng/contacts/c/7/f/c4/groupe", url.Values{"groupe": {"g9"}, "carnet-groupe": {"999"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "ne se modifie pas d’ici") {
		t.Errorf("%d %s", res.StatusCode, body)
	}
}
