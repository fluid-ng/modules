// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func fullContact() Contact {
	return Contact{FirstName: "Ada", NameFamily: "Lovelace", NameFull: "Ada Lovelace", Prefix: "Lady", Middle: "Augusta", Suffix: "Jr", Nickname: "Ada",
		Company: "Analytical", Service: "Maths", Position: "Countess", Emails: []string{"ada@example.org", "ada@home.example"},
		Phones: []Phone{{"workPhone", "+44 20 7946 0000"}, {"mobilePhone", "0612345678"}, {"homeFax", "01 02 03"}},
		Addresses: []PostalAddress{{Kind: "work", Street: "1 Rue A", City: "Paris", State: "IDF", PostalCode: "75001", Country: "France"},
			{Kind: "home", Street: "2 Rue B\nBat C", City: "Lyon", PostalCode: "69001"}},
		Sites: []Site{{"workURL", "https://example.org"}}, Dates: []ContactDate{{"birthday", "1815-12-10"}}, Notes: "line 1\nline 2, \"quoted\""}
}

// What a format can say of a record comes back identical from its own file; what it cannot say is absent.
func TestCSVRoundTrip(t *testing.T) {
	for _, format := range FormatsCSVConverted() {
		text, err := ExportCSV(format, "en", []Contact{fullContact(), {Group: true, NameFull: "Team"}})
		if err != nil {
			t.Fatal(format, err)
		}
		got, err := ParseCSV(text)
		if err != nil || got.Format != format || len(got.Contacts) != 1 {
			t.Fatalf("%s: %+v %v\n%s", format, got, err, text)
		}
		c := got.Contacts[0]
		if c.FirstName != "Ada" || c.NameFamily != "Lovelace" || c.Company != "Analytical" || c.Position != "Countess" || c.Notes != "line 1\nline 2, \"quoted\"" {
			t.Errorf("%s: %+v", format, c)
		}
		if c.Phone("workPhone") != "+44 20 7946 0000" || c.Phone("mobilePhone") != "0612345678" || len(c.Emails) < 1 || c.Emails[0] != "ada@example.org" {
			t.Errorf("%s: %+v", format, c)
		}
		if len(c.Addresses) == 0 || c.Addresses[0].City == "" || len(c.Dates) != 1 || c.Dates[0].Date != "1815-12-10" {
			t.Errorf("%s: %+v", format, c)
		}
	}
	// Zimbra's own format says everything the front knows.
	text, _ := ExportCSV(CSVZimbra, "en", []Contact{fullContact()})
	got, _ := ParseCSV(text)
	if want := fullContact(); !reflect.DeepEqual(got.Contacts[0], want) {
		// Addresses and the other lists come back in the kinds' order, not the record's.
		got.Contacts[0].Addresses, want.Addresses = nil, nil
		got.Contacts[0].Phones, want.Phones = nil, nil
		if !reflect.DeepEqual(got.Contacts[0], want) {
			t.Errorf("%+v\n%+v", got.Contacts[0], want)
		}
	}
}

func TestCSVReadsASpreadsheetsFile(t *testing.T) {
	// A French spreadsheet: BOM gone (TextOfFile), semicolons, a blank line, a line with nothing known, a cell with a line break.
	text := "First Name;Last Name;Primary Email;Birth Month;Birth Day;Colonne inconnue\r\n" +
		"Ada;Lovelace;ada@example.org;12;10;x\r\n\r\n" +
		";;;;;seulement l'inconnue\r\n" +
		"Bob;\"Du\nrand\";bob@example.org;13;1;\r\n"
	got, err := ParseCSV(text)
	if err != nil || got.Format != CSVThunderbird || len(got.Contacts) != 2 || got.Skipped != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	if c := got.Contacts[0]; c.Dates[0].Date != "--12-10" {
		t.Errorf("a birthday without a year: %+v", c.Dates)
	}
	if c := got.Contacts[1]; c.NameFamily != "Du\nrand" || len(c.Dates) != 0 {
		t.Errorf("a month that is none is no date: %+v", c)
	}
}

func TestCSVUnreadable(t *testing.T) {
	for name, text := range map[string]string{"empty": "", "blank head": "firstName,,lastName\nAda,x,L\n", "no head known": "a,b,c\n1,2,3\n"} {
		if _, err := ParseCSV(text); !errors.Is(err, ErrUnreadable) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := ParseCSV("firstName\n" + strings.Repeat("Ada\n", csvLimitRows+1)); !errors.Is(err, ErrCSVTooLong) {
		t.Errorf("too many lines: %v", err)
	}
	if got, err := ParseCSV("firstName\n" + strings.Repeat("Ada\n", csvLimitRows)); err != nil || len(got.Contacts) != csvLimitRows {
		t.Errorf("the limit itself: %v", err)
	}
	if _, err := ExportCSV("yahoo-csv", "en", nil); !errors.Is(err, ErrNotOffered) {
		t.Errorf("a format that is not converted: %v", err)
	}
}

// A cell that starts as a formula does not run when the file is opened in a spreadsheet; a telephone number is no formula; the front reads its own file back.
func TestCSVFormulas(t *testing.T) {
	c := Contact{FirstName: "=HYPERLINK(\"http://x\")", NameFamily: "@evil", Company: "-1+1", Notes: "\tTab", Phones: []Phone{{"workPhone", "+33 1 23 45 67 89"}, {"homePhone", "-5"}}}
	text, _ := ExportCSV(CSVZimbra, "en", []Contact{c})
	for _, danger := range []string{",=HYPERLINK", ",@evil", ",-1+1", ",\t"} {
		if strings.Contains(text, danger) || strings.HasPrefix(text, danger[1:]) {
			t.Errorf("%q runs in a spreadsheet:\n%s", danger, text)
		}
	}
	if !strings.Contains(text, "+33 1 23 45 67 89") || strings.Contains(text, "'+33") {
		t.Errorf("a number is not a formula:\n%s", text)
	}
	got, err := ParseCSV(text)
	if err != nil || len(got.Contacts) != 1 || got.Contacts[0].FirstName != c.FirstName || got.Contacts[0].NameFamily != "@evil" || got.Contacts[0].Notes != "Tab" && got.Contacts[0].Notes != "\tTab" {
		t.Errorf("%+v %v", got, err)
	}
	// What a stranger wrote is read as it is, but for the apostrophe it needs not.
	if got, _ := ParseCSV("firstName,lastName\n=1+1,O'Neil\n"); got.Contacts[0].FirstName != "=1+1" || got.Contacts[0].NameFamily != "O'Neil" {
		t.Errorf("%+v", got.Contacts)
	}
}

// The semicolon is guessed outside quotes; the file is UTF-8 with a mark and CRLF, which the front reads back.
func TestCSVSeparatorAndFile(t *testing.T) {
	got, err := ParseCSV("\"First, Name\";\"Last Name\";Primary Email\nAda;Lovelace;ada@example.org\n")
	if err != nil || len(got.Contacts) != 1 || got.Contacts[0].Emails[0] != "ada@example.org" || got.Contacts[0].NameFamily != "Lovelace" {
		t.Errorf("%+v %v", got, err)
	}
	text, _ := ExportCSV(CSVZimbra, "en", []Contact{{FirstName: "Zoé", Notes: "a\nb"}})
	if !strings.HasPrefix(text, "\ufeff") || strings.Count(text, "\r\n") < 3 || strings.Contains(strings.ReplaceAll(text, "\r\n", ""), "\n\n") {
		t.Errorf("%q", text)
	}
	if got, err := ParseCSV(text); err != nil || got.Contacts[0].FirstName != "Zoé" || got.Contacts[0].Notes != "a\nb" {
		t.Errorf("%+v %v", got, err)
	}
}

// « Notes » is written the same in every language: alone, it is no format. A file in a language the front does not read is refused, not read as
// cards made of their notes. A year alone is no date, and a line that has only it makes no card; the second address before the first keeps both.
func TestCSVNeedsAName(t *testing.T) {
	for name, text := range map[string]string{"notes only": "Notes\nsomething\n", "other language": "Vorname;Nachname;Notizen\nAda;Lovelace;ansehen\n"} {
		if _, err := ParseCSV(text); !errors.Is(err, ErrUnreadable) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got, err := ParseCSV("Notes,First Name\nx,Ada\n"); err != nil || got.Format != CSVThunderbird && got.Format != CSVOutlook2003 || len(got.Contacts) != 1 {
		t.Errorf("a name beside the notes: %+v %v", got, err)
	}
	got, err := ParseCSV("First Name,Birth Year\nAda,\n,1815\n")
	if err != nil || len(got.Contacts) != 1 || got.Skipped != 1 {
		t.Errorf("a year alone: %+v %v", got, err)
	}
	got, err = ParseCSV("email2,email,firstName\nb@example.org,a@example.org,Ada\n")
	if err != nil || len(got.Contacts) != 1 || !reflect.DeepEqual(got.Contacts[0].Emails, []string{"a@example.org", "b@example.org"}) {
		t.Errorf("columns in the other order: %+v %v", got, err)
	}
}
