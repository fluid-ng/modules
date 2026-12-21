// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// card is a Card of JSContact as the core keeps it (RFC 9553), in the address books given.
func newCard(id, uid string, books []string, body map[string]any) map[string]any {
	c := map[string]any{"id": id, "uid": uid, "@type": "Card", "version": "1.0"}
	bs := map[string]any{}
	for _, b := range books {
		bs[b] = true
	}
	c["addressBookIds"] = bs
	for k, v := range body {
		c[k] = v
	}
	return c
}

func cardName(given, surname string) map[string]any {
	var comps []any
	if surname != "" {
		comps = append(comps, map[string]any{"kind": "surname", "value": surname})
	}
	if given != "" {
		comps = append(comps, map[string]any{"kind": "given", "value": given})
	}
	return map[string]any{"components": comps, "full": strings.TrimSpace(given + " " + surname)}
}

func cardEmail(address string, extra ...any) map[string]any {
	e := map[string]any{"address": address}
	for i := 0; i+1 < len(extra); i += 2 {
		e[extra[i].(string)] = extra[i+1]
	}
	return e
}

func newBook(id, name string, isDefault bool) map[string]any {
	return map[string]any{"id": id, "name": name, "isDefault": isDefault, "isSubscribed": true, "sortOrder": 0,
		"myRights": map[string]any{"mayRead": true, "mayWrite": true, "mayShare": true, "mayDelete": !isDefault}}
}

// withContacts gives the fake core the contacts of the account: a default address book « bk-main » (« 7 » for the front),
// another, and cards in them.
func withContacts(f *fakeCore) {
	f.Books = []map[string]any{newBook("bk-main", "Contacts", true), newBook("bk-team", "Équipe", false)}
	f.Cards = []map[string]any{
		newCard("c1", "u1", []string{"bk-main"}, map[string]any{"name": cardName("Ada", "Lovelace"), "emails": map[string]any{"e1": cardEmail("ada@example.com")}}),
		newCard("c2", "u2", []string{"bk-main"}, map[string]any{"name": cardName("Zoé", "Zola"), "emails": map[string]any{"e1": cardEmail("zoe@example.com")}}),
		newCard("c3", "u3", []string{"bk-main"}, map[string]any{"name": cardName("Bob", "")}),
		newCard("c4", "u4", []string{"bk-main"}, map[string]any{"organizations": map[string]any{"o1": map[string]any{"name": "Société Anonyme"}}}),
		newCard("c5", "u5", []string{"bk-main", "bk-team"}, map[string]any{"name": cardName("Claire", "Martin"), "emails": map[string]any{"e1": cardEmail("claire@example.com")}}),
		newCard("c6", "u6", []string{"bk-team"}, map[string]any{"name": cardName("Dan", "Durand")}),
	}
}

// forgetSession has the next call read the session again, the fake's capabilities having changed.
func forgetSession(s *Store, ctx context.Context) {
	if t, err := token(ctx); err == nil {
		s.forget(t)
	}
}

func names(l []mail.Contact) []string {
	var out []string
	for _, c := range l {
		out = append(out, c.Label())
	}
	return out
}

func TestAddressBooksOfTheCore(t *testing.T) {
	s, f, ctx := loggedIn(t)
	if _, err := s.AddressBooks(ctx); !errors.Is(err, mail.ErrNotOffered) {
		t.Fatalf("a core without contacts : %v", err)
	}
	withContacts(f)
	forgetSession(s, ctx) // the session is read again: the core gives contacts now
	f.Shared = map[string]*fakeShare{"S1": {Name: "claire@example.org", Books: []map[string]any{{"id": "sb", "name": "Clients", "isDefault": true,
		"myRights": map[string]any{"mayRead": true, "mayWrite": false}}}}}
	books, err := s.AddressBooks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, b := range books {
		got = append(got, b.ID+"|"+b.Name+"|"+b.Rights+"|"+b.Owner)
	}
	// The account's own default is « 7 » whatever the core numbers it; the other book keeps the core's identifier; a share is
	// « account:book », read-only here; the directory is « gal ».
	want := []string{"7|Contacts||", "bk-team|Équipe||", "S1:sb|Clients|r|claire@example.org", "gal|Directory||"}
	if !slices.Equal(got, want) {
		t.Errorf("carnets : %q, attendu %q", got, want)
	}
	for _, b := range books {
		if b.View != "contact" {
			t.Errorf("%s : vue %q", b.ID, b.View)
		}
		if b.ID == "S1:sb" && (!b.Share || b.Writable()) {
			t.Errorf("le partage en lecture seule : %+v", b)
		}
	}
}

func TestListContactsInTheOrderOfNames(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	l, err := s.ListContacts(ctx, mail.AddressBookContacts, "", 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	// By surname then given name; a card without a surname (Bob) or without a name (the company's) comes after the others.
	if got := names(l); !slices.Equal(got, []string{"Ada Lovelace", "Claire Martin", "Zoé Zola", "Bob", "Société Anonyme"}) {
		t.Fatalf("ordre : %q", got)
	}
	for _, c := range l {
		if c.AddressBookID != mail.AddressBookContacts {
			t.Errorf("%s dans le carnet %q", c.Label(), c.AddressBookID)
		}
	}
	// A page.
	if l, _ = s.ListContacts(ctx, mail.AddressBookContacts, "", 1, 2); !slices.Equal(names(l), []string{"Claire Martin", "Zoé Zola"}) {
		t.Errorf("page : %q", names(l))
	}
	// The core folds case and marks: « zoe » finds « Zoé ».
	if l, _ = s.ListContacts(ctx, mail.AddressBookContacts, "zoe", 0, 50); !slices.Equal(names(l), []string{"Zoé Zola"}) {
		t.Errorf("recherche : %q", names(l))
	}
	if l, _ = s.ListContacts(ctx, "bk-team", "", 0, 50); !slices.Equal(names(l), []string{"Dan Durand", "Claire Martin"}) {
		t.Errorf("l'autre carnet : %q", names(l))
	}
	// A text beyond what the core takes is cut, not refused; a book the core does not hold is not found (the trash and the
	// emitted contacts of Classic are not there).
	if _, err = s.ListContacts(ctx, mail.AddressBookContacts, strings.Repeat("é", 800), 0, 50); err != nil {
		t.Errorf("texte long : %v", err)
	}
	for _, id := range []string{mail.AddressBookTrash, mail.AddressBookEmailed, "nope"} {
		if _, err = s.ListContacts(ctx, id, "", 0, 50); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("carnet %q : %v", id, err)
		}
	}
	// What the core gives in one get bounds a page: a longer one is cut, not refused.
	f.MaxGet = 3
	forgetSession(s, ctx)
	if l, err = s.ListContacts(ctx, mail.AddressBookContacts, "", 0, 100); err != nil || len(l) != 3 {
		t.Errorf("page bornée : %d, %v", len(l), err)
	}
}

func TestContactReadsTheCard(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	f.Cards = append(f.Cards, newCard("full", "uf", []string{"bk-main"}, map[string]any{
		"kind": "individual",
		"name": map[string]any{"full": "Dr Ada Augusta Lovelace, Jr", "components": []any{
			map[string]any{"kind": "title", "value": "Dr"}, map[string]any{"kind": "given", "value": "Ada"}, map[string]any{"kind": "given2", "value": "Augusta"},
			map[string]any{"kind": "surname", "value": "Lovelace"}, map[string]any{"kind": "surname2", "value": "King"}, map[string]any{"kind": "generation", "value": "Jr"}}},
		"nicknames":     map[string]any{"n1": map[string]any{"name": "Countess"}},
		"organizations": map[string]any{"o1": map[string]any{"name": "Analytical Society", "units": []any{map[string]any{"name": "Engine"}}}},
		"titles":        map[string]any{"t1": map[string]any{"kind": "role", "name": "Hors sujet"}, "t2": map[string]any{"kind": "title", "name": "Mathematician"}},
		"emails": map[string]any{"b": cardEmail("ada@example.org"), "a": cardEmail("ada@example.com", "pref", 1.0),
			"c": cardEmail("ada@work.example", "contexts", map[string]any{"work": true}, "pref", 2.0)},
		"phones": map[string]any{
			"p1": map[string]any{"number": "+1 111", "features": map[string]any{"mobile": true}},
			"p2": map[string]any{"number": "+1 222", "features": map[string]any{"fax": true}, "contexts": map[string]any{"work": true}},
			"p3": map[string]any{"number": "+1 333", "features": map[string]any{"voice": true}, "contexts": map[string]any{"private": true}},
			"p4": map[string]any{"number": "+1 444", "features": map[string]any{"voice": true}, "vCardParams": map[string]any{"type": "car,voice"}},
		},
		"addresses": map[string]any{"a1": map[string]any{"contexts": map[string]any{"private": true}, "components": []any{
			map[string]any{"kind": "number", "value": "1"}, map[string]any{"kind": "name", "value": "rue de l'Exemple"},
			map[string]any{"kind": "locality", "value": "Paris"}, map[string]any{"kind": "postcode", "value": "75000"},
			map[string]any{"kind": "region", "value": "IdF"}, map[string]any{"kind": "country", "value": "France"}}}},
		"links": map[string]any{"l1": map[string]any{"uri": "https://example.com/", "contexts": map[string]any{"work": true}},
			"l2": map[string]any{"uri": "https://home.example/", "contexts": map[string]any{"private": true}}, "l3": map[string]any{"uri": "https://x.example/"}},
		"anniversaries": map[string]any{"a1": map[string]any{"kind": "birth", "date": map[string]any{"year": 1815.0, "month": 12.0, "day": 10.0}},
			"a2": map[string]any{"kind": "wedding", "date": map[string]any{"month": 7.0, "day": 8.0}}},
		"notes":    map[string]any{"n1": map[string]any{"note": "Première"}, "n2": map[string]any{"note": "Seconde"}},
		"media":    map[string]any{"m1": map[string]any{"kind": "photo", "uri": "data:image/png;base64,AAAA"}},
		"keywords": map[string]any{"maths": true, "histoire": true},
	}))
	c, err := s.Contact(ctx, mail.AddressBookContacts, "full")
	if err != nil {
		t.Fatal(err)
	}
	want := mail.Contact{ID: "full", AddressBookID: "7", FirstName: "Ada", NameFamily: "Lovelace", NameFull: "Dr Ada Augusta Lovelace, Jr",
		Prefix: "Dr", Middle: "Augusta", Suffix: "Jr", Maiden: "King", Nickname: "Countess", Company: "Analytical Society", Service: "Engine",
		Position: "Mathematician", Notes: "Première\n\nSeconde", Photo: "photo"}
	c0 := *c
	c0.Emails, c0.Phones, c0.Addresses, c0.Sites, c0.Dates, c0.Tags = nil, nil, nil, nil, nil, nil
	if c0.Group != want.Group || c0.ID != want.ID || c0.AddressBookID != want.AddressBookID || c0.FirstName != want.FirstName || c0.NameFamily != want.NameFamily ||
		c0.NameFull != want.NameFull || c0.Prefix != want.Prefix || c0.Middle != want.Middle || c0.Suffix != want.Suffix || c0.Maiden != want.Maiden ||
		c0.Nickname != want.Nickname || c0.Company != want.Company || c0.Service != want.Service || c0.Position != want.Position || c0.Notes != want.Notes ||
		c0.Photo != want.Photo {
		t.Errorf("fiche : %+v", c0)
	}
	// The preferred address first, then by the core's order of keys.
	if !slices.Equal(c.Emails, []string{"ada@example.com", "ada@work.example", "ada@example.org"}) {
		t.Errorf("adresses : %q", c.Emails)
	}
	var phones []string
	for _, p := range c.Phones {
		phones = append(phones, p.Kind+"="+p.Number)
	}
	if !slices.Equal(phones, []string{"mobilePhone=+1 111", "workFax=+1 222", "homePhone=+1 333", "carPhone=+1 444"}) {
		t.Errorf("téléphones : %q", phones)
	}
	if len(c.Addresses) != 1 || c.Addresses[0] != (mail.PostalAddress{Kind: "home", Street: "1 rue de l'Exemple", PostalCode: "75000", City: "Paris", State: "IdF", Country: "France"}) {
		t.Errorf("adresse : %+v", c.Addresses)
	}
	if !slices.Equal(c.Sites, []mail.Site{{Kind: "workURL", URL: "https://example.com/"}, {Kind: "homeURL", URL: "https://home.example/"}, {Kind: "otherURL", URL: "https://x.example/"}}) {
		t.Errorf("sites : %+v", c.Sites)
	}
	if !slices.Equal(c.Dates, []mail.ContactDate{{Kind: "birthday", Date: "1815-12-10"}, {Kind: "anniversary", Date: "--07-08"}}) {
		t.Errorf("dates : %+v", c.Dates)
	}
	var tags []string
	for _, tg := range c.Tags {
		tags = append(tags, tg.Name)
	}
	if !slices.Equal(tags, []string{"histoire", "maths"}) {
		t.Errorf("étiquettes : %q", tags)
	}
	if _, err = s.Contact(ctx, mail.AddressBookContacts, "absent"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("fiche absente : %v", err)
	}
}

// A photo is the one a card carries as a data: address, an image in base64: an address elsewhere is never the front's to fetch.
func TestContactPhotoOnlyFromData(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	for media, want := range map[string]string{"data:image/jpeg;base64,/9j/": "photo", "https://example.com/ada.png": "", "http://169.254.169.254/x": "", "cid:x": "",
		"data:text/html;base64,PHA+": "", "data:image/png;base64,@@@": "", "data:image/png,abc": ""} {
		f.Cards = []map[string]any{newCard("p", "up", []string{"bk-main"}, map[string]any{"media": map[string]any{"m": map[string]any{"kind": "photo", "uri": media}}})}
		c, err := s.Contact(ctx, mail.AddressBookContacts, "p")
		if err != nil || c.Photo != want {
			t.Errorf("%q : photo %q, %v", media, c.Photo, err)
		}
		blob, err := s.ContactPhoto(ctx, "p", "photo")
		switch {
		case want == "" && !errors.Is(err, mail.ErrNotFound):
			t.Errorf("%q : lue : %v", media, err)
		case want != "" && err != nil:
			t.Errorf("%q : %v", media, err)
		case want != "":
			raw, _ := io.ReadAll(blob.Body)
			if blob.Type != "image/jpeg" || !bytes.Equal(raw, []byte{0xff, 0xd8, 0xff}) {
				t.Errorf("%q : %s %x", media, blob.Type, raw)
			}
		}
	}
	// The directory has no photo; a card that is not there has none.
	if _, err := s.ContactPhoto(ctx, "x", mail.PhotoDirectory); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("annuaire : %v", err)
	}
	if _, err := s.ContactPhoto(ctx, "absent", "photo"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("fiche absente : %v", err)
	}
}

func TestPhoneKinds(t *testing.T) {
	for _, c := range []struct {
		p    map[string]any
		want string
	}{
		{map[string]any{"features": map[string]any{"mobile": true}}, "mobilePhone"},
		{map[string]any{"features": map[string]any{"mobile": true}, "contexts": map[string]any{"work": true}}, "mobilePhone"},
		{map[string]any{"features": map[string]any{"fax": true}, "contexts": map[string]any{"work": true}}, "workFax"},
		{map[string]any{"features": map[string]any{"fax": true}, "contexts": map[string]any{"private": true}}, "homeFax"},
		{map[string]any{"features": map[string]any{"fax": true}}, "otherFax"},
		{map[string]any{"features": map[string]any{"pager": true}}, "pager"},
		{map[string]any{"features": map[string]any{"main-number": true}}, "companyPhone"},
		{map[string]any{"features": map[string]any{"voice": true}, "contexts": map[string]any{"work": true}}, "workPhone"},
		{map[string]any{"features": map[string]any{"voice": true}, "contexts": map[string]any{"private": true}}, "homePhone"},
		{map[string]any{"features": map[string]any{"voice": true}}, "otherPhone"},
		{map[string]any{}, "otherPhone"},
		// What the norm has no word for was written by the migration in the vCard's TYPE (TYPE=car,voice).
		{map[string]any{"features": map[string]any{"voice": true}, "vCardParams": map[string]any{"type": "car,voice"}}, "carPhone"},
		{map[string]any{"vCardParams": map[string]any{"type": "x-callback"}}, "callbackPhone"},
		{map[string]any{"label": "Assistant"}, "assistantPhone"},
		{map[string]any{"label": "Carlos"}, "otherPhone"}, // a word within a label is no kind: the label is read as a whole
		{map[string]any{"label": "car"}, "carPhone"},
		{map[string]any{"vCardParams": map[string]any{"type": "scar,voice"}}, "otherPhone"},
		{map[string]any{"vCardParams": map[string]any{"type": "voice, X-Assistant"}}, "assistantPhone"},
	} {
		if got := phoneKind(c.p); got != c.want {
			t.Errorf("%v : %s, attendu %s", c.p, got, c.want)
		}
	}
}

// The search by address of the core is a text one over the labels, and finds longer addresses: only the exact one is a record.
func TestContactByAddress(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	f.Cards = append(f.Cards,
		newCard("longer", "ul", []string{"bk-main"}, map[string]any{"name": cardName("Aa", "Aaron"), "emails": map[string]any{"e": cardEmail("aaa@example.com")}}),
		newCard("label", "ub", []string{"bk-main"}, map[string]any{"name": cardName("Lia", "Label"), "emails": map[string]any{"e": cardEmail("other@example.com", "label", "ada@example.com")}}))
	c, err := s.ContactByAddress(ctx, "ADA@example.com")
	if err != nil || c.ID != "c1" || c.AddressBookID != "7" {
		t.Fatalf("par adresse : %+v, %v", c, err)
	}
	if _, err = s.ContactByAddress(ctx, "aa@example.com"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("sous-chaîne d'une autre adresse : %v", err)
	}
	if _, err = s.ContactByAddress(ctx, "nobody@example.com"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("inconnue : %v", err)
	}
	// The directory knows it when no address book does.
	f.Principals = []map[string]any{{"id": "P-x", "name": "Direction", "email": "direction@example.org", "description": "Le bureau", "type": "individual"}}
	d, err := s.ContactByAddress(ctx, "direction@example.org")
	if err != nil || d.AddressBookID != mail.AddressBookDirectory || d.NameFull != "Direction" || d.ID != "direction@example.org" || d.Notes != "Le bureau" {
		t.Errorf("annuaire : %+v, %v", d, err)
	}
}

func TestTheDirectory(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	f.Principals = []map[string]any{
		{"id": "P-1", "name": "Accueil", "email": "accueil@example.org", "type": "individual"},
		{"id": "P-2", "name": "Équipe réseau", "email": "reseau@example.org", "type": "group"},
		{"id": "P-3", "name": "Zélie", "email": "zelie@example.org", "type": "individual"},
		{"id": "P-4", "name": "Sans adresse", "type": "individual"},
	}
	l, err := s.ListContacts(ctx, mail.AddressBookDirectory, "", 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	// Individuals with an address, by name; the account's own principal is in it, as the core lists it.
	if got := names(l); !slices.Equal(got, []string{"Accueil", "Alice A", "Zélie"}) {
		t.Errorf("annuaire : %q", got)
	}
	if l, _ = s.ListContacts(ctx, mail.AddressBookDirectory, "zél", 0, 50); !slices.Equal(names(l), []string{"Zélie"}) {
		t.Errorf("recherche : %q", names(l))
	}
	c, err := s.Contact(ctx, mail.AddressBookDirectory, "accueil@example.org")
	if err != nil || c.NameFull != "Accueil" || c.Email() != "accueil@example.org" || c.Company != "" || len(c.Phones) != 0 {
		t.Errorf("fiche : %+v, %v", c, err)
	}
	if _, err = s.Contact(ctx, mail.AddressBookDirectory, "nobody@example.org"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("fiche absente : %v", err)
	}
}

func TestGroupMembers(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	f.Cards = append(f.Cards, newCard("g1", "ug", []string{"bk-main"}, map[string]any{"kind": "group", "name": map[string]any{"full": "Équipe"},
		"members": map[string]any{"mailto:ext@example.net": true, "u1": true, "u5": true, "u-gone": true}}))
	g, err := s.Contact(ctx, mail.AddressBookContacts, "g1")
	if err != nil || !g.Group {
		t.Fatalf("groupe : %+v, %v", g, err)
	}
	var got []string
	for _, m := range g.Members {
		got = append(got, m.Type+"|"+m.Value+"|"+m.Name+"|"+m.Email)
	}
	want := []string{"I|ext@example.net|ext@example.net|ext@example.net", "C|u-gone|u-gone|", "C|c1|Ada Lovelace|ada@example.com", "C|c5|Claire Martin|claire@example.com"}
	if !slices.Equal(got, want) {
		t.Errorf("membres : %q, attendu %q", got, want)
	}
	// In the list, a group is a record that says it is one.
	l, _ := s.ListContacts(ctx, mail.AddressBookContacts, "", 0, 50)
	if i := slices.IndexFunc(l, func(c mail.Contact) bool { return c.ID == "g1" }); i < 0 || !l[i].Group {
		t.Errorf("groupe dans la liste : %+v", l)
	}
}

func TestSharedAddressBook(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	f.Shared = map[string]*fakeShare{"S1": {Name: "claire@example.org",
		Books: []map[string]any{newBook("sb", "Clients", false)},
		Cards: []map[string]any{newCard("sc1", "us1", []string{"sb"}, map[string]any{"name": cardName("Hugo", "Client"), "emails": map[string]any{"e": cardEmail("hugo@client.example")}})}}}
	l, err := s.ListContacts(ctx, "S1:sb", "", 0, 50)
	if err != nil || len(l) != 1 || l[0].ID != "S1:sc1" || l[0].AddressBookID != "S1:sb" {
		t.Fatalf("carnet partagé : %+v, %v", l, err)
	}
	c, err := s.Contact(ctx, "S1:sb", "S1:sc1")
	if err != nil || c.Label() != "Hugo Client" || c.ID != "S1:sc1" {
		t.Errorf("fiche partagée : %+v, %v", c, err)
	}
	// A card of the account is not found under a share, nor a share the session does not list.
	if _, err = s.Contact(ctx, "S1:sb", "S2:sc1"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("partage inconnu : %v", err)
	}
	if _, err = s.ListContacts(ctx, "S2:sb", "", 0, 50); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("carnet d'un partage inconnu : %v", err)
	}
}

// The core gives a hundred entries of its directory at most in one call, and says it in « limit »: a longer page is read in pieces,
// without a hole nor a repeat, up to what was asked or the end.
func TestTheDirectoryBeyondOneHundred(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	for i := range 250 {
		n := fmt.Sprintf("%03d", i)
		f.Principals = append(f.Principals, map[string]any{"id": "P" + n, "name": "Nom " + n, "email": "n" + n + "@example.org", "type": "individual"})
	}
	// The account's own principal, « Alice A », is the first by name.
	one, err := s.ListContacts(ctx, mail.AddressBookDirectory, "", 0, 101)
	if err != nil || len(one) != 101 {
		t.Fatalf("une page de 101 : %d, %v", len(one), err)
	}
	all, err := s.ListContacts(ctx, mail.AddressBookDirectory, "", 0, 400)
	if err != nil || len(all) != 251 {
		t.Fatalf("tout l'annuaire : %d, %v", len(all), err)
	}
	if !slices.Equal(names(one), names(all[:101])) {
		t.Error("la page de 101 n'est pas le début de la liste")
	}
	seen := map[string]bool{}
	for _, c := range all {
		if seen[c.ID] {
			t.Fatalf("%s deux fois", c.ID)
		}
		seen[c.ID] = true
	}
	// A page from the middle, past the first hundred.
	mid, err := s.ListContacts(ctx, mail.AddressBookDirectory, "", 50, 120)
	if err != nil || !slices.Equal(names(mid), names(all[50:170])) {
		t.Errorf("page du milieu : %d, %v", len(mid), err)
	}
	if end, _ := s.ListContacts(ctx, mail.AddressBookDirectory, "", 240, 50); len(end) != 11 {
		t.Errorf("fin de l'annuaire : %d", len(end))
	}
}

// All the members of a group are read: the uids are resolved piece by piece, and what is not resolved is kept, shown and without an
// address, so that the sending to the group is not taken for reaching it.
func TestGroupMembersBeyondOneHundred(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	members := map[string]any{}
	for i := range 2100 {
		uid := fmt.Sprintf("m%04d", i)
		members[uid] = true
		if i%10 != 3 { // one in ten has no card: a member that is gone
			f.Cards = append(f.Cards, newCard(fmt.Sprintf("mc%04d", i), uid, []string{"bk-team"},
				map[string]any{"name": cardName("Membre", uid), "emails": map[string]any{"e": cardEmail(uid + "@example.org")}}))
		}
	}
	members["MAILTO:Ext@Example.net"] = true
	f.Cards = append(f.Cards, newCard("g1", "ug", []string{"bk-main"}, map[string]any{"kind": "group", "name": map[string]any{"full": "Gros groupe"}, "members": members}))
	g, err := s.Contact(ctx, mail.AddressBookContacts, "g1")
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Members) != 2101 {
		t.Fatalf("membres rendus : %d, 2101 attendus", len(g.Members))
	}
	withAddress, without := 0, 0
	for _, m := range g.Members {
		if m.Email != "" {
			withAddress++
		} else {
			without++
		}
	}
	// 2000 are resolved (the bound): of those, nine in ten have a card; the address given as mailto: counts too; the others stay.
	if withAddress != 1+1800 || without != 2100-1800 {
		t.Errorf("avec adresse %d, sans %d", withAddress, without)
	}
	if g.Members[0].Type != "I" || g.Members[0].Email != "Ext@Example.net" {
		t.Errorf("mailto: en majuscules : %+v", g.Members[0])
	}
}

func TestTheOtherNotesOfTheReview(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	// n2: the shares come after the account's own books, in the order of their accounts, whatever their books' ranks.
	f.Shared = map[string]*fakeShare{
		"S2": {Name: "zed@example.org", Books: []map[string]any{newBook("zb", "Z", true)}},
		"S1": {Name: "abe@example.org", Books: []map[string]any{newBook("ab", "A", true), newBook("ab2", "A2", false)}},
	}
	books, err := s.AddressBooks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, b := range books {
		ids = append(ids, b.ID)
	}
	if !slices.Equal(ids, []string{"7", "bk-team", "S1:ab", "S1:ab2", "S2:zb", "gal"}) {
		t.Errorf("ordre des carnets : %q", ids)
	}
	// n4: a date given as a timestamp is a day; a death is no anniversary.
	f.Cards = []map[string]any{newCard("d", "ud", []string{"bk-main"}, map[string]any{"anniversaries": map[string]any{
		"a": map[string]any{"kind": "birth", "date": map[string]any{"@type": "Timestamp", "utc": "1815-12-10T00:00:00Z"}},
		"b": map[string]any{"kind": "death", "date": map[string]any{"year": 1852.0, "month": 11.0, "day": 27.0}},
		"c": map[string]any{"kind": "wedding", "date": map[string]any{"year": 1835.0, "month": 7.0, "day": 8.0}}}})}
	c, err := s.Contact(ctx, mail.AddressBookContacts, "d")
	if err != nil || !slices.Equal(c.Dates, []mail.ContactDate{{Kind: "birthday", Date: "1815-12-10"}, {Kind: "anniversary", Date: "1835-07-08"}}) {
		t.Errorf("dates : %+v, %v", c, err)
	}
	// n3: the search by address reads the cards it finds for their addresses alone, then the one that is exact, whole.
	withContacts(f)
	f.Called = nil
	f.Seen = nil
	if _, err = s.ContactByAddress(ctx, "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	var restricted, whole int
	for _, sn := range f.Seen {
		calls, _ := sn.Body["methodCalls"].([]any)
		for _, x := range calls {
			call := x.([]any)
			if call[0] != "ContactCard/get" {
				continue
			}
			if props, _ := call[1].(map[string]any)["properties"].([]any); len(props) == 2 {
				restricted++
			} else if _, byID := call[1].(map[string]any)["ids"]; byID {
				whole++
			}
		}
	}
	if restricted != 1 || whole != 1 {
		t.Errorf("lectures des cartes : %d restreinte(s), %d entière(s)", restricted, whole)
	}
}
