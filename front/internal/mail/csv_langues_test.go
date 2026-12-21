// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/text/unicode/norm"
)

// The files the server writes, in English and in French (testdata/csv: Zimbra 10.1.21, contacts made up): each is read by its own table, with every header known.
func TestCSVFilesOfTheServer(t *testing.T) {
	for file, want := range map[string]struct{ format, lang string }{
		"zimbra-csv-en.csv": {CSVZimbra, ""}, "zimbra-csv-fr.csv": {CSVZimbra, ""},
		"thunderbird-csv-en.csv": {CSVThunderbird, "en"}, "thunderbird-csv-fr.csv": {CSVThunderbird, "fr"},
		"outlook-2003-csv-en.csv": {CSVOutlook2003, "en"}, "outlook-2003-csv-fr.csv": {CSVOutlook2003, "fr"},
	} {
		b, err := os.ReadFile(filepath.Join("testdata", "csv", file))
		if err != nil {
			t.Fatal(err)
		}
		got, err := ParseCSV(string(b))
		if err != nil || got.Format != want.format || got.Language != want.lang || got.Variant == "thunderbird-162" || len(got.Contacts) != 3 || len(got.Unknown) != 0 {
			t.Errorf("%s: %+v %v", file, got, err)
			continue
		}
		var jeanne Contact
		for _, c := range got.Contacts {
			if c.FirstName == "Jeanne" {
				jeanne = c
			}
		}
		if jeanne.NameFamily != "Exemple" || jeanne.Company != "Société Exemple" || jeanne.Phone("mobilePhone") != "+33 6 00 00 00 02" || jeanne.Emails[0] != "jeanne.exemple@exemple.fr" ||
			len(jeanne.Addresses) != 1 || jeanne.Addresses[0].Kind != "work" || jeanne.Addresses[0].City != "Paris" || jeanne.Addresses[0].Country != "France" || jeanne.Addresses[0].Street != "1 rue de l'Exemple" {
			t.Errorf("%s: %+v", file, jeanne)
		}
		for _, c := range got.Contacts {
			if c.FirstName == "Paul" && (len(c.Dates) != 1 || c.Dates[0].Date != "1980-04-05" || len(c.Emails) != 2) {
				t.Errorf("%s: Paul: %+v", file, c)
			}
		}
	}
}

// What the writer writes in a language, the reader reads back, for each format: the language and the table are those that were written.
func TestCSVRoundTripInEachLanguage(t *testing.T) {
	for _, format := range FormatsCSVConverted() {
		for _, language := range []string{"fr", "en", "de"} {
			text, err := ExportCSV(format, language, []Contact{fullContact()})
			if err != nil {
				t.Fatal(format, language, err)
			}
			got, err := ParseCSV(text)
			if err != nil || got.Format != format || len(got.Contacts) != 1 || len(got.Unknown) != 0 {
				t.Errorf("%s %s: %+v %v", format, language, got, err)
				continue
			}
			want := "en"
			if language == "fr" {
				want = "fr"
			}
			if format != CSVZimbra && got.Language != want {
				t.Errorf("%s %s: read as %s", format, language, got.Language)
			}
			c := got.Contacts[0]
			if c.FirstName != "Ada" || c.NameFamily != "Lovelace" || c.Company != "Analytical" || c.Notes != "line 1\nline 2, \"quoted\"" || c.Phone("workPhone") != "+44 20 7946 0000" ||
				len(c.Dates) != 1 || c.Dates[0].Date != "1815-12-10" {
				t.Errorf("%s %s: %+v", format, language, c)
			}
		}
	}
	// French Outlook is written with the semicolon the server uses, and its first line is its French headers.
	text, _ := ExportCSV(CSVOutlook2003, "fr", nil)
	first, _, _ := strings.Cut(strings.TrimPrefix(text, "\ufeff"), "\r\n")
	if !strings.HasPrefix(first, "Titre;Prénom;Deuxième prénom;Nom;Suffixe;Nom;Société") || strings.Count(first, ";") != 88 {
		t.Errorf("%q", first)
	}
	text, _ = ExportCSV(CSVThunderbird, "fr", nil)
	if first, _, _ = strings.Cut(strings.TrimPrefix(text, "\ufeff"), "\r\n"); !strings.HasPrefix(first, "Prénom,Nom de famille,Nom à afficher,Surnom,Adresse électronique principale,") || strings.Count(first, ",") != 32 {
		t.Errorf("%q", first)
	}
	text, _ = ExportCSV(CSVThunderbird, "pt-BR", nil)
	if first, _, _ = strings.Cut(strings.TrimPrefix(text, "\ufeff"), "\r\n"); !strings.HasPrefix(first, "First Name,Last Name,Display Name,") {
		t.Errorf("a language with no table is written in English: %q", first)
	}
}

// thunderbird162 is the first line Thunderbird 162.0 writes in French (AddrBookUtils.sys.mjs; importMsgs.properties, Mozilla, MPL-2.0): 37 columns,
// other words than the server's table, and an apostrophe that is typographic.
const thunderbird162 = "Prénom,Nom de famille,Nom à afficher,Surnom,Adresse e-mail principale,Adresse e-mail secondaire,Nom de l’écran,Tél. professionnel,Tél. personnel,Fax,Pager,Portable," +
	"Adresse privée,Adresse privée 2,Ville,Pays/État,Code postal,Pays/Région (domicile),Adresse professionnelle,Adresse professionnelle 2,Ville,Pays/État,Code postal,Pays/Région (bureau)," +
	"Profession,Service,Société,Site web 1,Site web 2,Année de naissance,Mois,Jour,Divers 1,Divers 2,Divers 3,Divers 4,Notes"

// Thunderbird 162 in French is read by its own words; the headers that come twice (Ville, Pays/État, Code postal) are told by their rank: the home's, then the work's.
func TestCSVThunderbird162(t *testing.T) {
	row := "Jeanne,Exemple,,,jeanne@exemple.fr,,pseudo,+33 1,+33 2,,,+33 6,1 rue A,Bat B,Lyon,Rhône,69001,France,2 rue C,,Paris,IDF,75001,France,Directrice,Direction,Société,https://pro.example,https://perso.example,1980,4,5,x,,,,Une note"
	got, err := ParseCSV(thunderbird162 + "\n" + row + "\n")
	if err != nil || got.Variant != "thunderbird-162" || got.Language != "fr" || len(got.Contacts) != 1 || len(got.Unknown) != 0 {
		t.Fatalf("%+v %v", got, err)
	}
	c := got.Contacts[0]
	home, work := PostalAddress{}, PostalAddress{}
	for _, a := range c.Addresses {
		switch a.Kind {
		case "home":
			home = a
		case "work":
			work = a
		}
	}
	if home.Street != "1 rue A\nBat B" || home.City != "Lyon" || home.State != "Rhône" || home.PostalCode != "69001" || home.Country != "France" ||
		work.Street != "2 rue C" || work.City != "Paris" || work.State != "IDF" || work.PostalCode != "75001" || work.Country != "France" {
		t.Errorf("the rank of the headers that come twice: %+v %+v", home, work)
	}
	if c.Position != "Directrice" || c.Service != "Direction" || c.Company != "Société" || c.Phone("workPhone") != "+33 1" || c.Phone("mobilePhone") != "+33 6" || c.Notes != "Une note" ||
		len(c.Dates) != 1 || c.Dates[0].Date != "1980-04-05" || len(c.Sites) != 2 || c.Emails[0] != "jeanne@exemple.fr" {
		t.Errorf("%+v", c)
	}
	// What the table knows and the record has not is told: the screen name and the four custom fields.
	if !slices.Equal(got.Ignored, []string{"Nom de l’écran", "Divers 1", "Divers 2", "Divers 3", "Divers 4"}) {
		t.Errorf("ignored: %q", got.Ignored)
	}
	// Written, it is the server's table, which the server reads; Thunderbird 162's words are read and never written.
	text, _ := ExportCSV(CSVThunderbird, "fr", got.Contacts)
	if strings.Contains(text, "Adresse e-mail principale") {
		t.Errorf("Thunderbird 162's words are not written")
	}
}

// A header is compared in NFC, without case, with the apostrophe straight and the blanks one: a file typed on a Mac (decomposed letters), by a keyboard
// that writes ’, or by a spreadsheet that pads.
func TestCSVHeadersAreNormalised(t *testing.T) {
	for name, head := range map[string]string{
		"decomposed": norm.NFD.String("Prénom,Nom de famille,Adresse électronique principale"),
		"case":       "PRÉNOM,nom de famille,ADRESSE ÉLECTRONIQUE PRINCIPALE",
		"blanks":     "  Prénom , Nom\u00a0de   famille ,Adresse électronique principale",
	} {
		got, err := ParseCSV(head + "\nAda,Lovelace,ada@exemple.fr\n")
		if err != nil || len(got.Contacts) != 1 || got.Contacts[0].FirstName != "Ada" || got.Contacts[0].NameFamily != "Lovelace" || got.Contacts[0].Emails[0] != "ada@exemple.fr" || len(got.Unknown) != 0 {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
	got, err := ParseCSV("Prénom,Nom de l’écran\nAda,ada\n")
	if err != nil || len(got.Ignored) != 1 || got.Ignored[0] != "Nom de l’écran" {
		t.Errorf("the typographic apostrophe is the straight one: %+v %v", got, err)
	}
}

// A file cut by hand: the first of two headers that come twice is the first of the table's. « Nom;Titre » in French Outlook: the first « Titre » is the
// prefix (the title of a person), the first « Nom » the last name; a file with only the work group has its « Ville » read as the home's.
func TestCSVPartialFiles(t *testing.T) {
	got, err := ParseCSV("Prénom;Nom;Titre\nAda;Lovelace;Lady\n")
	if err != nil || len(got.Contacts) != 1 || got.Contacts[0].Prefix != "Lady" || got.Contacts[0].NameFamily != "Lovelace" || got.Contacts[0].Position != "" {
		t.Errorf("%+v %v", got, err)
	}
	got, err = ParseCSV("Prénom,Nom de famille,Ville\nAda,Lovelace,Paris\n")
	if err != nil || len(got.Contacts) != 1 || len(got.Contacts[0].Addresses) != 1 || got.Contacts[0].Addresses[0].Kind != "home" || got.Contacts[0].Addresses[0].City != "Paris" {
		t.Errorf("%+v %v", got, err)
	}
}

// The columns that were not taken are told: those the table knows and the record has not, and those it does not know; and a file that is mostly unknown
// is no file of contacts: one known column and ten unknown are read, eleven are refused.
func TestCSVColumnsLeftAside(t *testing.T) {
	got, err := ParseCSV("Prénom,Divers 1,Nom de famille,truc,Divers 2\nAda,x,Lovelace,y,z\n")
	if err != nil || len(got.Contacts) != 1 || !slices.Equal(got.Ignored, []string{"Divers 1", "Divers 2"}) || !slices.Equal(got.Unknown, []string{"truc"}) {
		t.Fatalf("%+v %v", got, err)
	}
	n, names := IgnoredColumns(got)
	if n != 3 || names[0] != "Divers 1" || names[2] != "truc" || names[3] != "" {
		t.Errorf("%d %q", n, names)
	}
	many := func(unknown int) string {
		h, r := []string{"Prénom"}, []string{"Ada"}
		for i := range unknown {
			h, r = append(h, "inconnu"+string(rune('a'+i))), append(r, "x")
		}
		return strings.Join(h, ",") + "\n" + strings.Join(r, ",") + "\n"
	}
	if got, err := ParseCSV(many(10)); err != nil || len(got.Contacts) != 1 || len(got.Unknown) != 10 {
		t.Errorf("one known and ten unknown: %v", err)
	}
	if _, err := ParseCSV(many(11)); err != ErrUnreadable {
		t.Errorf("one known and eleven unknown: %v", err)
	}
	// A page is told ten names at most, each bounded, without a control.
	var r CSVRead
	for i := range 14 {
		r.Unknown = append(r.Unknown, strings.Repeat("é", 70)+string(rune('a'+i))+"\n\x07")
	}
	n, names = IgnoredColumns(r)
	if n != 14 || names[9] == "" || len([]rune(names[0])) > 60 || strings.ContainsAny(names[0], "\n\x07") {
		t.Errorf("%d %q", n, names)
	}
}

// The file of B2b's own refusal, « Prénom;Nom;Notes », is read now: it is French Outlook.
func TestCSVFrenchFileIsRead(t *testing.T) {
	got, err := ParseCSV("Prénom;Nom;Notes\nAda;Lovelace;à voir\n")
	if err != nil || got.Format != CSVOutlook2003 || got.Language != "fr" || len(got.Contacts) != 1 || got.Contacts[0].Notes != "à voir" {
		t.Errorf("%+v %v", got, err)
	}
}

// What is written has the first line of the files the server writes (testdata/csv), column for column, in each language.
func TestCSVExportedHeadersAreTheServers(t *testing.T) {
	for _, format := range []string{CSVThunderbird, CSVOutlook2003} {
		for _, lang := range []string{"en", "fr"} {
			b, err := os.ReadFile(filepath.Join("testdata", "csv", format+"-"+lang+".csv"))
			if err != nil {
				t.Fatal(err)
			}
			want, _, _ := strings.Cut(strings.TrimPrefix(string(b), "\ufeff"), "\n")
			want = strings.NewReplacer("\"", "", "\r", "").Replace(want)
			text, _ := ExportCSV(format, lang, nil)
			got, _, _ := strings.Cut(strings.TrimPrefix(text, "\ufeff"), "\r\n")
			if got != want {
				t.Errorf("%s %s:\n%q\n%q", format, lang, got, want)
			}
		}
	}
}

// A street of several lines is whole in the first column of its row and comes back whole, in each format and each language (the server writes the whole
// street there); the columns for the next lines add nothing when they are empty, and add their line when they are not.
func TestCSVStreetOfSeveralLinesRoundTrips(t *testing.T) {
	for _, format := range FormatsCSVConverted() {
		for _, language := range []string{"fr", "en"} {
			c := fullContact()
			c.Addresses = []PostalAddress{{Kind: "home", Street: "1 rue A\nBat B\nEscalier C", City: "Lyon"}, {Kind: "work", Street: "2 rue D\nBat E", City: "Paris"}}
			text, err := ExportCSV(format, language, []Contact{c})
			if err != nil {
				t.Fatal(err)
			}
			got, err := ParseCSV(text)
			if err != nil || len(got.Contacts) != 1 {
				t.Fatalf("%s %s: %v", format, language, err)
			}
			for _, a := range got.Contacts[0].Addresses {
				want := map[string]string{"home": "1 rue A\nBat B\nEscalier C", "work": "2 rue D\nBat E"}[a.Kind]
				if a.Street != want || a.Kind == "home" && a.City != "Lyon" {
					t.Errorf("%s %s: %s: %q", format, language, a.Kind, a.Street)
				}
			}
		}
	}
	// A file that has the lines in their own columns (Thunderbird 162 writes two) is joined.
	got, err := ParseCSV("First Name,Home Address,Home Address 2\nAda,1 rue A,Bat B\nBob,2 rue C,\n")
	if err != nil || got.Contacts[0].Addresses[0].Street != "1 rue A\nBat B" || got.Contacts[1].Addresses[0].Street != "2 rue C" {
		t.Errorf("%+v %v", got, err)
	}
}

// Outlook 2007 and after write « Country/Region », in English as the French table does.
func TestCSVOutlookCountryRegion(t *testing.T) {
	got, err := ParseCSV("First Name,Last Name,Business Country/Region,Home Country/Region\nAda,Lovelace,UK,France\n")
	if err != nil || len(got.Unknown) != 0 || len(got.Contacts) != 1 || len(got.Contacts[0].Addresses) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	for _, a := range got.Contacts[0].Addresses {
		if a.Kind == "work" && a.Country != "UK" || a.Kind == "home" && a.Country != "France" {
			t.Errorf("%+v", a)
		}
	}
}

// A name that is drawn as text has no control of direction either: it would read the text after it backwards.
func TestIgnoredColumnsWithoutDirectionControls(t *testing.T) {
	n, names := IgnoredColumns(CSVRead{Unknown: []string{"a\u202eb\u2066c\u2069d\u200fe\u061cf\u00a0g"}})
	if n != 1 || strings.ContainsAny(names[0], "\u202e\u2066\u2069\u200f\u061c\u00a0") {
		t.Errorf("%q", names[0])
	}
}
