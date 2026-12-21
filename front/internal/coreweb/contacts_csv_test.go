// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"errors"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The front converts the CSV formats itself: the core is asked for no file, only for the cards.
func TestExportCSVOfTheBook(t *testing.T) {
	s, f, ctx := withVCard(t)
	f.Cards = append(f.Cards, newCard("g1", "ug1", []string{"bk-main"}, map[string]any{"kind": "group", "name": map[string]any{"full": "Team"}}))
	formats, err := s.FormatsCSV(ctx)
	if err != nil || len(formats) != 3 {
		t.Fatalf("%v %v", formats, err)
	}
	for _, format := range formats {
		b, err := s.ExportAddressBookCSV(ctx, mail.AddressBookContacts, format)
		if err != nil {
			t.Fatal(format, err)
		}
		text := readAll(t, b)
		if b.Name != "contacts.csv" || !strings.HasPrefix(b.Type, "text/csv") {
			t.Errorf("%s: %+v", format, b)
		}
		if !strings.Contains(text, "ada@example.com") || !strings.Contains(text, "Zola") || strings.Contains(text, "Team") || strings.Contains(text, "Dan") {
			t.Errorf("%s: the book's cards, the group and the other book's left out:\n%s", format, text)
		}
		if n := strings.Count(text, "\n"); n != 6 { // the heads and five records of the book
			t.Errorf("%s: %d lines:\n%s", format, n, text)
		}
	}
	if f.Called["ContactCard/export"] != 0 {
		t.Errorf("the core's vCard export is not used")
	}
	// A book of a share that is read.
	f.Shared = map[string]*fakeShare{"S1": {Name: "claire@example.org", Books: []map[string]any{{"id": "sb", "name": "Clients", "isDefault": true,
		"myRights": map[string]any{"mayRead": true}}}, Cards: []map[string]any{newCard("s1", "us1", []string{"sb"}, map[string]any{"name": cardName("Sam", "Shared")})}}}
	forgetSession(s, ctx)
	b, err := s.ExportAddressBookCSV(ctx, "S1:sb", mail.CSVZimbra)
	if err != nil || !strings.Contains(readAll(t, b), "Shared") {
		t.Errorf("a shared book: %v", err)
	}
}

func TestExportCSVRefusals(t *testing.T) {
	s, f, ctx := withVCard(t)
	for _, id := range []string{mail.AddressBookDirectory, mail.AddressBookTrash, "nope"} {
		if _, err := s.ExportAddressBookCSV(ctx, id, mail.CSVZimbra); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("%s: %v", id, err)
		}
	}
	if _, err := s.ExportAddressBookCSV(ctx, mail.AddressBookContacts, "yahoo-csv"); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("a format the front does not convert: %v", err)
	}
	f.Books, f.Cards = nil, nil
	forgetSession(s, ctx)
	if _, err := s.FormatsCSV(ctx); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("a core without contacts: %v", err)
	}
}

func TestImportCSVMakesTheCards(t *testing.T) {
	s, f, ctx := withVCard(t)
	text := "First Name,Last Name,Primary Email,Mobile Number,Work City\nIris,Imp,iris@example.org,0611223344,Lyon\n,,,,\nJan,Imp,jan@example.org,,\n"
	n, err := s.ImportCSV(ctx, mail.AddressBookContacts, text)
	if err != nil || n != 2 {
		t.Fatalf("%d %v", n, err)
	}
	if f.Called["ContactCard/set"] != 1 || f.Called["ContactCard/parse"] != 0 {
		t.Errorf("one set, no parse: %v", f.Called)
	}
	var iris map[string]any
	for _, c := range f.Cards {
		if jstr(jobj(c["name"])["full"]) == "Iris Imp" {
			iris = c
		}
	}
	if iris == nil || iris["kind"] != "individual" || iris["@type"] != "Card" || len(jobj(iris["phones"])) != 1 || len(jobj(iris["addresses"])) != 1 {
		t.Fatalf("the card: %v", iris)
	}
	sameJSON(t, "books", iris["addressBookIds"], map[string]any{"bk-main": true})
	// What is exported is read again, by another book: the same records.
	b, _ := s.ExportAddressBookCSV(ctx, mail.AddressBookContacts, mail.CSVZimbra)
	if n, err := s.ImportCSV(ctx, "bk-team", readAll(t, b)); err != nil || n != 7 {
		t.Errorf("round trip: %d %v", n, err)
	}
}

func TestImportCSVRefusals(t *testing.T) {
	s, f, ctx := withVCard(t)
	for _, text := range []string{"", "x,y\n1,2\n"} {
		if _, err := s.ImportCSV(ctx, mail.AddressBookContacts, text); !errors.Is(err, mail.ErrUnreadable) {
			t.Errorf("%q: %v", text, err)
		}
	}
	f.Shared = map[string]*fakeShare{"S1": {Name: "claire@example.org", Books: []map[string]any{{"id": "sb", "name": "Clients", "isDefault": true,
		"myRights": map[string]any{"mayRead": true}}}}}
	forgetSession(s, ctx)
	if _, err := s.ImportCSV(ctx, "S1:sb", "firstName\nAda\n"); !errors.Is(err, mail.ErrRefused) {
		t.Errorf("a book that is read, not written: %v", err)
	}
	if _, err := s.ImportCSV(ctx, mail.AddressBookTrash, "firstName\nAda\n"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("the trash: %v", err)
	}
}

// A card that is alone larger than a request is refused and counted, the others are made; the core is not sent what it would refuse whole.
func TestImportCSVACardTooLarge(t *testing.T) {
	s, f, ctx := withVCard(t)
	f.MaxRequest = 20 << 10
	forgetSession(s, ctx)
	text := "firstName,notes\nAda,x\nBig," + strings.Repeat("y", 30<<10) + "\nCy,z\n"
	r, err := s.ImportCSVRecords(ctx, mail.AddressBookContacts, text)
	if err != nil || r.Created != 2 || r.Refused != 1 {
		t.Errorf("%+v %v", r, err)
	}
	if _, err := s.ImportCSVRecords(ctx, mail.AddressBookContacts, "firstName\n"+strings.Repeat("Ada\n", 10001)); !errors.Is(err, mail.ErrCSVTooLong) {
		t.Errorf("too many: %v", err)
	}
}

// A file in a language the front does not read makes no card, and nothing is sent to the core; a line that says nothing is counted refused.
func TestImportCSVOfAnotherLanguage(t *testing.T) {
	s, f, ctx := withVCard(t)
	if _, err := s.ImportCSVRecords(ctx, mail.AddressBookContacts, "Vorname;Nachname;Notizen\nAda;Lovelace;x\n"); !errors.Is(err, mail.ErrUnreadable) || f.Called["ContactCard/set"] != 0 {
		t.Errorf("%v, %d sets", err, f.Called["ContactCard/set"])
	}
	r, err := s.ImportCSVRecords(ctx, mail.AddressBookContacts, "First Name,Notes\nAda,x\n,,\n,only a note\n")
	if err != nil || r.Created != 2 || r.Refused != 1 { // the line of empty cells is said
		t.Errorf("%+v %v", r, err)
	}
	// What the table knows and the record has not, and what no table knows, are told with their names.
	r, err = s.ImportCSVRecords(ctx, mail.AddressBookContacts, "First Name,Custom 1,Whatever\nAda,x,y\n")
	if err != nil || r.Created != 1 || r.Ignored != 2 || r.IgnoredNames[0] != "Custom 1" || r.IgnoredNames[1] != "Whatever" || r.IgnoredNames[2] != "" {
		t.Errorf("columns left aside: %+v %v", r, err)
	}
	r, err = s.ImportCSVRecords(ctx, mail.AddressBookContacts, "First Name,Birth Year\nBob,\n,1815\n")
	if err != nil || r.Created != 1 || r.Refused != 1 {
		t.Errorf("a line with nothing: %+v %v", r, err)
	}
}

// The core caps a page of ContactCard/query below what is asked: the export goes on to the empty page, and has every card.
func TestExportCSVWhereTheCoreCapsAPage(t *testing.T) {
	s, f, ctx := withVCard(t)
	f.QueryCap = 2
	b, err := s.ExportAddressBookCSV(ctx, mail.AddressBookContacts, mail.CSVZimbra)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(readAll(t, b), "\r\n"); n != 6 {
		t.Errorf("%d lines", n)
	}
}
