// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// cardOf is the card of the fake with this identifier, as the fake keeps it.
func cardOf(t *testing.T, f *fakeCore, id string) map[string]any {
	t.Helper()
	for _, c := range f.Cards {
		if c["id"] == id {
			return c
		}
	}
	t.Fatalf("no card %q", id)
	return nil
}

// patchKeys are the pointers of the last patch the front sent, in order.
func patchKeys(f *fakeCore) []string {
	if len(f.Patches) == 0 {
		return nil
	}
	return mapKeys(f.Patches[len(f.Patches)-1])
}

func sameJSON(t *testing.T, what string, got, want any) {
	t.Helper()
	g, w := deepCopy(map[string]any{"v": got}), deepCopy(map[string]any{"v": want})
	if !reflect.DeepEqual(g, w) {
		t.Errorf("%s: %v, want %v", what, g["v"], w["v"])
	}
}

func fullRecord() mail.Contact {
	return mail.Contact{AddressBookID: mail.AddressBookContacts, Prefix: "Dr", FirstName: "Jean", Middle: "Pierre", NameFamily: "Dupont", Maiden: "Martin", Suffix: "Jr",
		Nickname: "JD", Company: "Acme", Service: "R&D", Position: "CTO",
		Emails: []string{"jean@example.com", "jd@example.org"},
		Phones: []mail.Phone{{Kind: "mobilePhone", Number: "+33 1"}, {Kind: "workPhone", Number: "+33 2"}, {Kind: "workFax", Number: "+33 3"}, {Kind: "companyPhone", Number: "+33 4"}, {Kind: "homePhone", Number: "+33 5"},
			{Kind: "homeFax", Number: "+33 6"}, {Kind: "pager", Number: "+33 7"}, {Kind: "callbackPhone", Number: "+33 8"}, {Kind: "assistantPhone", Number: "+33 9"}, {Kind: "carPhone", Number: "+33 10"}, {Kind: "otherPhone", Number: "+33 11"},
			{Kind: "otherFax", Number: "+33 12"}},
		Addresses: []mail.PostalAddress{{Kind: "home", Street: "1 rue A", PostalCode: "75001", City: "Paris", State: "IdF", Country: "France"},
			{Kind: "work", Street: "2 rue B", City: "Lyon"}, {Kind: "other", Country: "Belgique"}},
		Sites: []mail.Site{{Kind: "homeURL", URL: "https://home.example/"}, {Kind: "workURL", URL: "https://work.example/"}, {Kind: "otherURL", URL: "https://other.example/"}},
		Dates: []mail.ContactDate{{Kind: "birthday", Date: "1980-02-29"}, {Kind: "birthday", Date: "--05-17"}, {Kind: "anniversary", Date: "2010-06-12"}},
		Notes: "first line\nsecond line"}
}

// A record is written as a JSContact card the core accepts, and read back as it was written: the twelve kinds of phone, the three of
// address and of site, the dates with and without a year, the parts of the name. The card is the core's own (kind, version, books).
func TestCreateContactWritesACard(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	in := fullRecord()
	id, err := s.CreateContact(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Contact(ctx, mail.AddressBookContacts, id)
	if err != nil {
		t.Fatal(err)
	}
	in.ID, in.NameFull, got.Members, got.Tags = got.ID, "Dr Jean Pierre Dupont, Jr", nil, nil
	if !reflect.DeepEqual(*got, in) {
		t.Errorf("read back %+v\nwritten  %+v", *got, in)
	}
	card := cardOf(t, f, got.ID)
	if card["kind"] != "individual" || card["@type"] != "Card" || card["version"] != "1.0" || card["uid"] == "" {
		t.Errorf("the card: %v", card)
	}
	sameJSON(t, "books", card["addressBookIds"], map[string]any{"bk-main": true})
	// The norm's words where it has them: a mobile is a feature, a work number a context; a car phone a label.
	ph := jobj(card["phones"])
	sameJSON(t, "mobile", ph["z"], map[string]any{"@type": "Phone", "number": "+33 1", "features": map[string]any{"mobile": true}})
	sameJSON(t, "work fax", ph["zzz"], map[string]any{"@type": "Phone", "number": "+33 3", "features": map[string]any{"fax": true}, "contexts": map[string]any{"work": true}})
	sameJSON(t, "car", ph["zzzzzzzzzz"], map[string]any{"@type": "Phone", "number": "+33 10", "label": "car"})
}

// A group is written with its name and its members: an address as mailto:, a record by its uid.
func TestCreateGroupWritesMembers(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	id, err := s.CreateContact(ctx, mail.Contact{AddressBookID: "7", Group: true, NameFull: "Team", Members: []mail.Member{
		{Email: "a@example.org"}, {Type: "C", Value: "c1"}, {Email: "A@example.org"}}})
	if err != nil {
		t.Fatal(err)
	}
	card := cardOf(t, f, id)
	if card["kind"] != "group" {
		t.Errorf("kind %v", card["kind"])
	}
	sameJSON(t, "name", card["name"], map[string]any{"@type": "Name", "full": "Team"})
	// The address twice, in two cases, is two keys: the core compares them as they are written, and the front does not fold what it writes.
	sameJSON(t, "members", card["members"], map[string]any{"mailto:a@example.org": true, "mailto:A@example.org": true, "u1": true})
}

// The refusals of the core are the core's: a book that does not exist, a card too large (said in the front's words), a custom field the
// core has no place for (said before any call).
func TestCreateContactRefusals(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	if _, err := s.CreateContact(ctx, mail.Contact{AddressBookID: "nope", FirstName: "A"}); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("no such book: %v", err)
	}
	if _, err := s.CreateContact(ctx, mail.Contact{AddressBookID: "7", FirstName: "A", Others: []string{"x"}}); !errors.Is(err, errNoCustom) {
		t.Errorf("custom field: %v", err)
	}
	if f.Called["ContactCard/set"] != 0 {
		t.Errorf("the core was asked %d times", f.Called["ContactCard/set"])
	}
	_, err := s.CreateContact(ctx, mail.Contact{AddressBookID: "7", FirstName: "A", Notes: strings.Repeat("x", 200<<10)})
	if !errors.Is(err, errCardTooLarge) {
		t.Errorf("a card too large: %v", err)
	}
	if len(f.Cards) != 6 {
		t.Errorf("a card was kept: %d", len(f.Cards))
	}
}

// A card a client of CardDAV wrote has what the front does not know: it is read, edited, written, and comes back with all of it. Only
// what changed is in the patch.
func TestEditContactKeepsWhatItDoesNotKnow(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	f.Cards = append(f.Cards, newCard("e1", "ue1", []string{"bk-main"}, map[string]any{
		"name": map[string]any{"isOrdered": true, "full": "Ada Lovelace", "components": []any{
			map[string]any{"kind": "given", "value": "Ada"}, map[string]any{"kind": "separator", "value": " "}, map[string]any{"kind": "surname", "value": "Lovelace"}}},
		"emails": map[string]any{
			"e1": cardEmail("ada@example.com", "pref", 1.0, "label", "work", "contexts", map[string]any{"work": true}),
			"e2": cardEmail("old@example.com")},
		"phones": map[string]any{
			"p1": map[string]any{"number": "+33 1", "features": map[string]any{"mobile": true, "voice": true}, "label": "main", "pref": 1.0},
			"p2": map[string]any{"number": "+33 2", "label": "car", "vCardParams": map[string]any{"type": "car,voice"}}},
		"x-ext":      map[string]any{"a": 1.0},
		"vCardProps": []any{[]any{"x-abc", map[string]any{}, "text", "1"}},
		"created":    "2020-01-01T00:00:00Z",
		"organizations": map[string]any{"o1": map[string]any{"name": "Old", "sortAs": "old",
			"units": []any{map[string]any{"name": "U1"}, map[string]any{"name": "U2"}}}},
		"notes": map[string]any{"n1": map[string]any{"note": "keep", "author": map[string]any{"name": "z"}}},
	}))
	c, err := s.Contact(ctx, "7", "e1")
	if err != nil {
		t.Fatal(err)
	}
	c.FirstName = "Augusta"
	c.Emails[1] = "new@example.com"
	c.Phones[1].Kind = "mobilePhone"
	c.Company = "New"
	c.Notes = "changed"
	if err := s.EditContact(ctx, *c); err != nil {
		t.Fatal(err)
	}
	want := []string{"emails/e2/address", "name/components", "name/full", "notes/n1/note", "organizations/o1/name", "phones/p2/features",
		"phones/p2/label", "phones/p2/vCardParams/type"}
	if got := patchKeys(f); !slices.Equal(got, want) {
		t.Errorf("the patch: %q, want %q", got, want)
	}
	card := cardOf(t, f, "e1")
	sameJSON(t, "x-ext", card["x-ext"], map[string]any{"a": 1})
	sameJSON(t, "vCardProps", card["vCardProps"], []any{[]any{"x-abc", map[string]any{}, "text", "1"}})
	sameJSON(t, "created", card["created"], "2020-01-01T00:00:00Z")
	sameJSON(t, "name", card["name"], map[string]any{"isOrdered": true, "full": "Augusta Lovelace", "components": []any{
		map[string]any{"@type": "NameComponent", "kind": "given", "value": "Augusta"}, map[string]any{"kind": "separator", "value": " "},
		map[string]any{"kind": "surname", "value": "Lovelace"}}})
	sameJSON(t, "emails", card["emails"], map[string]any{
		"e1": map[string]any{"address": "ada@example.com", "pref": 1, "label": "work", "contexts": map[string]any{"work": true}},
		"e2": map[string]any{"address": "new@example.com"}})
	sameJSON(t, "phones", card["phones"], map[string]any{
		"p1": map[string]any{"number": "+33 1", "features": map[string]any{"mobile": true, "voice": true}, "label": "main", "pref": 1},
		"p2": map[string]any{"number": "+33 2", "features": map[string]any{"mobile": true}, "vCardParams": map[string]any{}}})
	sameJSON(t, "organizations", card["organizations"], map[string]any{"o1": map[string]any{"name": "New", "sortAs": "old",
		"units": []any{map[string]any{"name": "U1"}, map[string]any{"name": "U2"}}}})
	sameJSON(t, "notes", card["notes"], map[string]any{"n1": map[string]any{"note": "changed", "author": map[string]any{"name": "z"}}})
}

// A record that is edited and not changed writes nothing, and a card the front reads but does not know how to write back whole (a death
// anniversary, a title of another kind, a phone with no number) is not lost by an edit of something else.
func TestEditContactWithoutChange(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	f.Cards = append(f.Cards, newCard("e1", "ue1", []string{"bk-main"}, map[string]any{
		"name":          cardName("Ada", "Lovelace"),
		"titles":        map[string]any{"t1": map[string]any{"kind": "role", "name": "Hors sujet"}},
		"anniversaries": map[string]any{"a1": map[string]any{"kind": "death", "date": map[string]any{"year": 1852.0, "month": 11.0, "day": 27.0}}},
		"phones":        map[string]any{"p0": map[string]any{"label": "empty"}, "p1": map[string]any{"number": "+33 1"}},
		"emails":        map[string]any{"e1": cardEmail("ada@example.com")},
	}))
	c, err := s.Contact(ctx, "7", "e1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EditContact(ctx, *c); err != nil {
		t.Fatal(err)
	}
	if f.Called["ContactCard/set"] != 0 {
		t.Errorf("the core was asked to write: %v", f.Patches)
	}
	c.Phones = []mail.Phone{{Kind: "workPhone", Number: "+33 1"}, {Kind: "homePhone", Number: "+33 9"}}
	c.Position = "Countess"
	if err := s.EditContact(ctx, *c); err != nil {
		t.Fatal(err)
	}
	card := cardOf(t, f, "e1")
	sameJSON(t, "titles", card["titles"], map[string]any{"t1": map[string]any{"kind": "role", "name": "Hors sujet"}, "t1z": map[string]any{"@type": "Title", "kind": "title", "name": "Countess"}})
	if jobj(card["anniversaries"])["a1"] == nil || jobj(card["phones"])["p0"] == nil {
		t.Errorf("what the front does not read was lost: %v %v", card["anniversaries"], card["phones"])
	}
}

// What a card does not have yet is added as the whole map (the core refuses a pointer into an object that is not there), then entries
// are taken away one by one; the second edit adds to the map that is there now.
func TestEditContactAddsAndRemovesEntries(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	f.Cards = append(f.Cards, newCard("e1", "ue1", []string{"bk-main"}, map[string]any{"name": cardName("Ada", "Lovelace")}))
	c, _ := s.Contact(ctx, "7", "e1")
	in := fullRecord()
	c.Emails, c.Phones, c.Addresses, c.Sites, c.Dates, c.Notes = in.Emails, in.Phones[:2], in.Addresses, in.Sites, in.Dates, in.Notes
	c.Nickname, c.Company, c.Service, c.Position = in.Nickname, in.Company, in.Service, in.Position
	if err := s.EditContact(ctx, *c); err != nil {
		t.Fatal(err)
	}
	want := []string{"addresses", "anniversaries", "emails", "links", "nicknames", "notes", "organizations", "phones", "titles"}
	if got := patchKeys(f); !slices.Equal(got, want) {
		t.Errorf("the patch: %q, want %q", got, want)
	}
	got, _ := s.Contact(ctx, "7", "e1")
	if !reflect.DeepEqual([]any{got.Emails, got.Phones, got.Addresses, got.Sites, got.Dates, got.Notes, got.Nickname, got.Company, got.Service, got.Position},
		[]any{c.Emails, c.Phones, c.Addresses, c.Sites, c.Dates, c.Notes, c.Nickname, c.Company, c.Service, c.Position}) {
		t.Errorf("read back %+v", got)
	}
	// One address and one site fewer, a phone added, the date of the second birthday changed.
	c = got
	c.Emails = c.Emails[:1]
	c.Phones = append(c.Phones, mail.Phone{Kind: "pager", Number: "+33 7"})
	c.Sites = c.Sites[1:]
	c.Dates[1].Date = "--06-18"
	c.Company, c.Service, c.Nickname, c.Notes = "", "", "", ""
	if err := s.EditContact(ctx, *c); err != nil {
		t.Fatal(err)
	}
	got2, _ := s.Contact(ctx, "7", "e1")
	if !reflect.DeepEqual([]any{got2.Emails, got2.Phones, got2.Sites, got2.Dates, got2.Notes, got2.Nickname, got2.Company, got2.Service},
		[]any{c.Emails, c.Phones, c.Sites, c.Dates, "", "", "", ""}) {
		t.Errorf("read back again %+v", got2)
	}
	card := cardOf(t, f, "e1")
	if card["nicknames"] == nil {
		t.Fatalf("nicknames lost: %v", card)
	}
	if n := jobj(card["nicknames"]); len(n) != 0 {
		t.Errorf("an entry that holds nothing else goes: %v", n)
	}
	if o := jobj(card["organizations"]); len(o) != 0 {
		t.Errorf("an organization that holds nothing else goes: %v", o)
	}
}

// A change of kind of a phone writes the flags that say it and takes away the words that said the old one, by the twelve kinds.
func TestPhoneKindsRoundTrip(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	for _, from := range mail.PhoneKinds {
		for _, to := range mail.PhoneKinds {
			if from == to {
				continue
			}
			f.Cards = []map[string]any{newCard("e1", "ue1", []string{"bk-main"}, map[string]any{"name": cardName("A", "B"),
				"phones": map[string]any{"p": phoneEntry(mail.Phone{Kind: from, Number: "+33 1"})}})}
			c, _ := s.Contact(ctx, "7", "e1")
			if c.Phones[0].Kind != from {
				t.Fatalf("%s is read as %s", from, c.Phones[0].Kind)
			}
			c.Phones[0].Kind = to
			if err := s.EditContact(ctx, *c); err != nil {
				t.Fatal(err)
			}
			if got, _ := s.Contact(ctx, "7", "e1"); got.Phones[0].Kind != to {
				t.Errorf("%s then %s is read as %s: %v", from, to, got.Phones[0].Kind, cardOf(t, f, "e1")["phones"])
			}
		}
	}
}

// The street is all that is no other part; changing the town does not touch it, nor the components the front does not name.
func TestEditAddress(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	f.Cards = append(f.Cards, newCard("e1", "ue1", []string{"bk-main"}, map[string]any{"name": cardName("A", "B"),
		"addresses": map[string]any{"a1": map[string]any{"full": "1 rue A\nParis", "contexts": map[string]any{"private": true, "delivery": true}, "components": []any{
			map[string]any{"kind": "number", "value": "1"}, map[string]any{"kind": "name", "value": "rue A"}, map[string]any{"kind": "locality", "value": "Paris"}}}}}))
	c, _ := s.Contact(ctx, "7", "e1")
	c.Addresses[0].City, c.Addresses[0].Kind = "Lyon", "work"
	if err := s.EditContact(ctx, *c); err != nil {
		t.Fatal(err)
	}
	a := jobj(jobj(cardOf(t, f, "e1")["addresses"])["a1"])
	if a["full"] != nil {
		t.Errorf("the text of the old address stays: %v", a["full"])
	}
	sameJSON(t, "components", a["components"], []any{map[string]any{"kind": "number", "value": "1"}, map[string]any{"kind": "name", "value": "rue A"},
		map[string]any{"@type": "AddressComponent", "kind": "locality", "value": "Lyon"}})
	sameJSON(t, "contexts", a["contexts"], map[string]any{"work": true, "delivery": true})
}

// The core refuses a write if the card changed since it was read; the front reads it again, once, and writes what it means over what
// is there now.
func TestEditContactStale(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	f.StaleSets = 1
	c, _ := s.Contact(ctx, "7", "c1")
	c.FirstName = "Augusta"
	gets := f.Called["ContactCard/get"]
	if err := s.EditContact(ctx, *c); err != nil {
		t.Fatal(err)
	}
	if f.Called["ContactCard/set"] != 2 || f.Called["ContactCard/get"]-gets != 2 {
		t.Errorf("set %d, get %d", f.Called["ContactCard/set"], f.Called["ContactCard/get"]-gets)
	}
	if got, _ := s.Contact(ctx, "7", "c1"); got.FirstName != "Augusta" {
		t.Errorf("name %q", got.FirstName)
	}
	f.StaleSets = 5
	c.FirstName = "Eve"
	err := s.EditContact(ctx, *c)
	var me *MethodError
	if !errors.As(err, &me) || me.Type != "stateMismatch" {
		t.Errorf("twice stale: %v", err)
	}
	if f.Called["ContactCard/set"] != 4 {
		t.Errorf("tried %d times in all", f.Called["ContactCard/set"])
	}
}

// The members of a group stay as they were written: an address in the case it had, a record by its uid, one the core does not find too;
// what the person took away goes, what they added comes.
func TestEditGroupMembers(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	f.Cards = append(f.Cards, newCard("g1", "ug1", []string{"bk-main"}, map[string]any{"kind": "group", "name": map[string]any{"full": "Team"},
		"members": map[string]any{"mailto:A@x.org": true, "u1": true, "u-lost": true}}))
	g, err := s.Contact(ctx, "7", "g1")
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Members) != 3 {
		t.Fatalf("members %+v", g.Members)
	}
	g.NameFull = "Team 2"
	g.Members = append(g.Members, mail.Member{Email: "b@x.org"})
	if err := s.EditContact(ctx, *g); err != nil {
		t.Fatal(err)
	}
	if got := patchKeys(f); !slices.Equal(got, []string{"members/mailto:b@x.org", "name/full"}) {
		t.Errorf("the patch: %q", got)
	}
	sameJSON(t, "members", cardOf(t, f, "g1")["members"], map[string]any{"mailto:A@x.org": true, "u1": true, "u-lost": true, "mailto:b@x.org": true})
	// The record, then the address, go.
	g, _ = s.Contact(ctx, "7", "g1")
	g.Members = slices.DeleteFunc(g.Members, func(m mail.Member) bool { return m.Type == "C" && m.Value != "u-lost" || m.Email == "b@x.org" })
	if err := s.EditContact(ctx, *g); err != nil {
		t.Fatal(err)
	}
	sameJSON(t, "members", cardOf(t, f, "g1")["members"], map[string]any{"mailto:A@x.org": true, "u-lost": true})
}

func TestActContactTags(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	// A card with no keywords gets the map; one with keywords gets the key, its slash and tilde written as a pointer says.
	if err := s.ActContact(ctx, "c1", mail.ContactTag, "a/b~c"); err != nil {
		t.Fatal(err)
	}
	sameJSON(t, "keywords", cardOf(t, f, "c1")["keywords"], map[string]any{"a/b~c": true})
	if err := s.ActContact(ctx, "c1,c2", mail.ContactTag, "x"); err != nil {
		t.Fatal(err)
	}
	sameJSON(t, "keywords", cardOf(t, f, "c1")["keywords"], map[string]any{"a/b~c": true, "x": true})
	sameJSON(t, "keywords", cardOf(t, f, "c2")["keywords"], map[string]any{"x": true})
	if err := s.ActContact(ctx, "c1,c3", mail.ContactUntag, "a/b~c"); err != nil {
		t.Fatal(err)
	}
	sameJSON(t, "keywords", cardOf(t, f, "c1")["keywords"], map[string]any{"x": true})
	sets := f.Called["ContactCard/set"]
	if err := s.ActContact(ctx, "c3", mail.ContactUntag, "x"); err != nil || f.Called["ContactCard/set"] != sets {
		t.Errorf("a label the card does not have: %v, %d calls", err, f.Called["ContactCard/set"]-sets)
	}
	if err := s.ActContact(ctx, "c1,nope", mail.ContactTag, "y"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a record that is not there: %v", err)
	}
	if err := s.ActContact(ctx, "c1", mail.ContactTrash, ""); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("the core has no trash: %v", err)
	}
}

func TestActContactMoveAndDestroy(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	f.Shared = map[string]*fakeShare{"S1": {Name: "claire@example.org", Books: []map[string]any{{"id": "sb", "name": "Clients", "isDefault": true,
		"myRights": map[string]any{"mayRead": true, "mayWrite": true}}}, Cards: []map[string]any{newCard("s1", "us1", []string{"sb"}, map[string]any{"name": cardName("Sam", "Shared")})}}}
	forgetSession(s, ctx)
	// Into another book of the account, from the page's: the card of the two books is in the target alone.
	if err := s.ActContact(mail.WithBook(ctx, "7"), "c5", mail.ContactMove, "bk-team"); err != nil {
		t.Fatal(err)
	}
	sameJSON(t, "books", cardOf(t, f, "c5")["addressBookIds"], map[string]any{"bk-team": true})
	// Into the account's own book from a share, or the reverse: the core has no copy between accounts, and nothing is written, not even
	// for the cards that could go.
	sets := f.Called["ContactCard/set"]
	for _, ids := range []string{"S1:s1", "c1,S1:s1"} {
		if err := s.ActContact(ctx, ids, mail.ContactMove, mail.AddressBookContacts); !errors.Is(err, errOtherAccount) {
			t.Errorf("%s: %v", ids, err)
		}
	}
	if err := s.ActContact(ctx, "c1", mail.ContactMove, "S1:sb"); !errors.Is(err, errOtherAccount) {
		t.Errorf("into a share: %v", err)
	}
	if f.Called["ContactCard/set"] != sets {
		t.Errorf("the core was asked %d times", f.Called["ContactCard/set"]-sets)
	}
	// Into a book that is not the core's (the front's trash and its emitted contacts are not there).
	if err := s.ActContact(ctx, "c1", mail.ContactMove, mail.AddressBookTrash); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("into the trash: %v", err)
	}
	// Within a share it can be written, and a destroy goes to the account that holds the card.
	if err := s.ActContact(ctx, "S1:s1", mail.ContactDestroy, ""); err != nil {
		t.Fatal(err)
	}
	if len(f.Shared["S1"].Cards) != 0 {
		t.Errorf("the shared card stays: %v", f.Shared["S1"].Cards)
	}
	// As many as the core takes in one call.
	f.MaxSet = 2
	forgetSession(s, ctx)
	sets = f.Called["ContactCard/set"]
	if err := s.ActContact(ctx, "c1,c2,c3,c4,c6", mail.ContactDestroy, ""); err != nil {
		t.Fatal(err)
	}
	if n := f.Called["ContactCard/set"] - sets; n != 3 || len(f.Cards) != 1 {
		t.Errorf("%d calls, %d cards left", n, len(f.Cards))
	}
	if err := s.ActContact(ctx, "c1", mail.ContactDestroy, ""); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a card that is gone: %v", err)
	}
}

// A card of a share is created, edited and read with the account in its identifier; a share that does not write refuses.
func TestSharedContactsWrite(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	f.Shared = map[string]*fakeShare{"S1": {Name: "claire@example.org", Books: []map[string]any{{"id": "sb", "name": "Clients", "isDefault": true,
		"myRights": map[string]any{"mayRead": true, "mayWrite": true}}}, Cards: []map[string]any{newCard("s1", "us1", []string{"sb"}, map[string]any{"name": cardName("Sam", "Shared")})}}}
	forgetSession(s, ctx)
	id, err := s.CreateContact(ctx, mail.Contact{AddressBookID: "S1:sb", FirstName: "New", NameFamily: "Shared"})
	if err != nil || !strings.HasPrefix(id, "S1:") {
		t.Fatalf("created %q: %v", id, err)
	}
	c, err := s.Contact(ctx, "S1:sb", "S1:s1")
	if err != nil {
		t.Fatal(err)
	}
	c.FirstName = "Samuel"
	if err := s.EditContact(ctx, *c); err != nil {
		t.Fatal(err)
	}
	if got := f.Shared["S1"].Cards[0]; jobj(got["name"])["full"] != "Samuel Shared" {
		t.Errorf("the shared card: %v", got["name"])
	}
	if len(f.Cards) != 6 {
		t.Errorf("the account's own cards: %d", len(f.Cards))
	}
	if err := s.EditContact(ctx, mail.Contact{ID: "S9:s1", FirstName: "X"}); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("an account that does not share: %v", err)
	}
}

// What the core refuses of a patch, the fake refuses the same: a pointer into an object that is not there, a prefix, a null property.
func TestTheFakeRefusesAsTheCoreDoes(t *testing.T) {
	_, f, _ := loggedIn(t)
	withContacts(f)
	for name, patch := range map[string]map[string]any{
		"no object":    {"phones/p/number": "+1"},
		"prefix":       {"name": map[string]any{}, "name/full": "x"},
		"uid":          {"uid": "other"},
		"id":           {"id": "c9"},
		"no book":      {"addressBookIds": map[string]any{}},
		"unknown book": {"addressBookIds/nope": true},
		"blob":         {"media": map[string]any{"m": map[string]any{"blobId": "b"}}},
		"not a map":    {"emails": "x"},
		"keywords":     {"keywords": map[string]any{"a": false}},
	} {
		before := len(f.Cards)
		ans := f.cardSet(map[string]any{"update": map[string]any{"c1": patch}})
		if len(jobj(ans["notUpdated"])) != 1 {
			t.Errorf("%s: %v", name, ans)
		}
		if len(f.Cards) != before || f.Cards[0]["uid"] != "u1" {
			t.Errorf("%s: the card changed", name)
		}
	}
	if ans := f.cardSet(map[string]any{"create": map[string]any{"a": map[string]any{"@type": "Card", "version": "1.0", "addressBookIds": map[string]any{"bk-main": true}, "media": map[string]any{"m": map[string]any{"blobId": "b"}}}}}); len(jobj(ans["notCreated"])) != 1 {
		t.Errorf("a media with a blob is created: %v", ans)
	}
}

// Taking a value out of a list takes out its own entry, with its label, preference and parameters, and the entry next to it is left
// alone, with its own: the entries are matched by value, not by rank.
func TestEditRemovesTheEntryOfTheValue(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	f.Cards = append(f.Cards, newCard("e1", "ue1", []string{"bk-main"}, map[string]any{"name": cardName("A", "B"),
		"emails": map[string]any{"e1": cardEmail("a@example.org", "label", "work", "pref", 1.0), "e2": cardEmail("b@example.org", "label", "home")},
		"phones": map[string]any{"p1": map[string]any{"number": "+33 1", "label": "main", "pref": 1.0, "features": map[string]any{"voice": true}},
			"p2": map[string]any{"number": "+33 2", "label": "other", "contexts": map[string]any{"private": true}}}}))
	c, _ := s.Contact(ctx, "7", "e1")
	c.Emails, c.Phones = c.Emails[1:], c.Phones[1:]
	if err := s.EditContact(ctx, *c); err != nil {
		t.Fatal(err)
	}
	if got := patchKeys(f); !slices.Equal(got, []string{"emails/e1", "phones/p1"}) {
		t.Errorf("the patch: %q", got)
	}
	card := cardOf(t, f, "e1")
	sameJSON(t, "emails", card["emails"], map[string]any{"e2": map[string]any{"address": "b@example.org", "label": "home"}})
	sameJSON(t, "phones", card["phones"], map[string]any{"p2": map[string]any{"number": "+33 2", "label": "other", "contexts": map[string]any{"private": true}}})
	// A value changed in place keeps the fields of its entry; the same values in another order write nothing.
	c, _ = s.Contact(ctx, "7", "e1")
	c.Emails[0] = "c@example.org"
	if err := s.EditContact(ctx, *c); err != nil {
		t.Fatal(err)
	}
	if got := patchKeys(f); !slices.Equal(got, []string{"emails/e2/address"}) {
		t.Errorf("the patch: %q", got)
	}
}

// A card in several address books leaves the page's alone when it is moved or deleted, and is destroyed with the last.
func TestActContactLeavesOneBook(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	f.Books = append(f.Books, newBook("bk-x", "Autres", false))
	forgetSession(s, ctx)
	if err := s.ActContact(mail.WithBook(ctx, "7"), "c5", mail.ContactMove, "bk-x"); err != nil {
		t.Fatal(err)
	}
	if got := patchKeys(f); !slices.Equal(got, []string{"addressBookIds/bk-main", "addressBookIds/bk-x"}) {
		t.Errorf("the patch: %q", got)
	}
	sameJSON(t, "books", cardOf(t, f, "c5")["addressBookIds"], map[string]any{"bk-team": true, "bk-x": true})
	if err := s.ActContact(mail.WithBook(ctx, "bk-team"), "c5,c6", mail.ContactDestroy, ""); err != nil {
		t.Fatal(err)
	}
	sameJSON(t, "books", cardOf(t, f, "c5")["addressBookIds"], map[string]any{"bk-x": true}) // c6 was in the one book: destroyed
	if slices.ContainsFunc(f.Cards, func(c map[string]any) bool { return c["id"] == "c6" }) {
		t.Error("c6 stays")
	}
	if err := s.ActContact(mail.WithBook(ctx, "bk-x"), "c5", mail.ContactDestroy, ""); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(f.Cards, func(c map[string]any) bool { return c["id"] == "c5" }) {
		t.Error("c5 stays in no book")
	}
}

// Two members that have one address are two lines of the group: the form's lines take one each.
func TestEditGroupTwoMembersOneAddress(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	f.Cards = append(f.Cards, newCard("g1", "ug1", []string{"bk-main"}, map[string]any{"kind": "group", "name": map[string]any{"full": "Team"},
		"members": map[string]any{"mailto:ada@example.com": true, "u1": true}})) // u1 is c1, whose address is ada@example.com
	g, _ := s.Contact(ctx, "7", "g1")
	g.NameFull = "Team 2"
	if err := s.EditContact(ctx, *g); err != nil {
		t.Fatal(err)
	}
	sameJSON(t, "members", cardOf(t, f, "g1")["members"], map[string]any{"mailto:ada@example.com": true, "u1": true})
}
