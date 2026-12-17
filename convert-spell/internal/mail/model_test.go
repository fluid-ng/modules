// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"slices"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

func TestToUnfold(t *testing.T) {
	read, unread, draft := Message{}, Message{Unread: true}, Message{Draft: true}
	scenario := []struct {
		name     string
		ms       []Message
		expected []int
	}{
		{"fil vide", nil, nil},
		{"un seul message", []Message{read}, []int{0}},
		{"tout est lu : le dernier", []Message{read, read, read}, []int{2}},
		{"les non lus, et le dernier", []Message{unread, read, unread, read}, []int{0, 2, 3}},
		{"un brouillon final ne prend pas la place du dernier", []Message{read, read, draft}, []int{1}},
		{"que des brouillons : le dernier", []Message{draft, draft}, []int{1}},
	}
	for _, c := range scenario {
		t.Run(c.name, func(t *testing.T) {
			if got := ToUnfold(c.ms); !slices.Equal(got, c.expected) {
				t.Errorf("%v, attendu %v", got, c.expected)
			}
		})
	}
}

func TestSplit(t *testing.T) {
	scenario := []struct {
		name, text string
		body       []string
		quoted     []string
	}{
		{"sans citation", "Bonjour,\r\n\r\nLigne un\r\nligne deux\r\n\r\n\r\n-- \r\nClaire", []string{"Bonjour,", "Ligne un\nligne deux", "-- \nClaire"}, nil},
		{"réponse française", "Ça me va.\n\nLe 3 nov. 2026 à 10:00, Marc Lefèvre a écrit :\n> Tu valides ?\n> Merci", []string{"Ça me va."}, []string{"Le 3 nov. 2026 à 10:00, Marc Lefèvre a écrit :\n> Tu valides ?\n> Merci"}},
		{"réponse anglaise", "Ok.\n\nOn Tue, Nov 3, 2026 at 10:00 AM Marc <m@x.fr> wrote:\n> Hi", []string{"Ok."}, []string{"On Tue, Nov 3, 2026 at 10:00 AM Marc <m@x.fr> wrote:\n> Hi"}},
		{"réponse française, espace insécable avant les deux-points", "Ça me va.\n\nLe 3 nov. 2026 à 10:00, Marc Lefèvre a écrit\u00a0:\n> Tu valides ?", []string{"Ça me va."}, []string{"Le 3 nov. 2026 à 10:00, Marc Lefèvre a écrit\u00a0:\n> Tu valides ?"}},
		{"réponse française, espace fine insécable avant les deux-points", "Ça me va.\n\nLe 3 nov. 2026 à 10:00, Marc Lefèvre a écrit\u202f:\n> Tu valides ?", []string{"Ça me va."}, []string{"Le 3 nov. 2026 à 10:00, Marc Lefèvre a écrit\u202f:\n> Tu valides ?"}},
		{"Outlook sur le web : la règle de soulignés et l'en-tête", "Bonjour Marc,\n\nJe confirme jeudi.\n\n________________________________\nDe : Marc Lefèvre <marc@exemple.fr>\nEnvoyé : mardi 3 novembre 2026 10:00\nÀ : Claire Bernard <claire@exemple.fr>\nObjet : Réunion de jeudi\n\nBonjour Claire,\n\nPeux-tu confirmer la salle pour jeudi après-midi ?\n\nMarc", []string{"Bonjour Marc,", "Je confirme jeudi."}, []string{"________________________________\nDe : Marc Lefèvre <marc@exemple.fr>\nEnvoyé : mardi 3 novembre 2026 10:00\nÀ : Claire Bernard <claire@exemple.fr>\nObjet : Réunion de jeudi", "Bonjour Claire,", "Peux-tu confirmer la salle pour jeudi après-midi ?", "Marc"}},
		{"une règle de soulignés sans en-tête n'est pas une citation", "Un.\n\n________________________________\nDeux.", []string{"Un.", "________________________________\nDeux."}, nil},
		{"zimbra", "Ok.\n\n----- Mail original -----\nDe: Marc", []string{"Ok."}, []string{"----- Mail original -----\nDe: Marc"}},
		{"rien que des citations", "> Tu valides ?\n> Merci", []string{"> Tu valides ?\n> Merci"}, nil},
	}
	for _, c := range scenario {
		t.Run(c.name, func(t *testing.T) {
			body, quoted := Split(c.text)
			if !slices.Equal(body, c.body) || !slices.Equal(quoted, c.quoted) {
				t.Errorf("corps %q cite %q", body, quoted)
			}
		})
	}
}

func TestReadDate(t *testing.T) {
	now := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	scenario := map[string]string{"12/11/2026": "2026-11-12", "12/11": "2026-11-12", "1/2/26": "2026-02-01", "2026-03-04": "2026-03-04",
		"hier": "2026-11-04", "aujourd'hui": "2026-11-05", "yesterday": "2026-11-04", "Today": "2026-11-05"}
	for v, expected := range scenario {
		got, ok := ReadDate(v, now)
		if !ok || got.Format("2006-01-02") != expected {
			t.Errorf("%s : %v %v, attendu %s", v, got, ok, expected)
		}
	}
	for _, v := range []string{"32/01/2026", "12/13/2026", "demain", ""} {
		if _, ok := ReadDate(v, now); ok {
			t.Errorf("%q ne doit pas être reconnu", v)
		}
	}
}

func TestRecipients(t *testing.T) {
	me := Address{Name: "Camille Bernard", Email: "camille@exemple.fr"}
	julien := Address{Name: "Julien Roux", Email: "julien@exemple.fr"}
	if got := (Message{ReplyTo: julien, ListTo: []Address{me}}).Recipients(me.Email); !slices.Equal(got, []Address{julien}) {
		t.Errorf("message reçu : %+v", got)
	}
	if got := (Message{ReplyTo: me, ListTo: []Address{julien}}).Recipients("CAMILLE@exemple.fr"); !slices.Equal(got, []Address{julien}) {
		t.Errorf("son propre message : %+v", got)
	}
	if got := (Message{ReplyTo: me}).Recipients(me.Email); !slices.Equal(got, []Address{me}) {
		t.Errorf("sans destinataire connu : %+v", got)
	}
}

func TestExcerpt(t *testing.T) {
	for entry, expected := range map[string]string{
		"Bonjour à tous":                                     "Bonjour à tous",
		"> Bonjour, merci pour":                              "Bonjour, merci pour",
		">> > Bonjour":                                       "Bonjour",
		"-- Mail transféré -- De: Julien":                    "De: Julien",
		"----- Forwarded Message ----- From: Julien":         "From: Julien",
		"----- Mail original ----- > De: Julien":             "De: Julien",
		"-- Mail transféré --":                               "",
		"Bonjour, > > Pourrais-tu vérifier":                  "Bonjour, Pourrais-tu vérifier",
		"Bonjour, >> Pourrais-tu vérifier":                   "Bonjour, Pourrais-tu vérifier",
		"Le prix est > 10 € -- Mail transféré -- à la suite": "Le prix est > 10 € -- Mail transféré -- à la suite",
	} {
		if got := Excerpt(entry); got != expected {
			t.Errorf("Extrait(%q) = %q, attendu %q", entry, got, expected)
		}
	}
}

func TestWriteAddress(t *testing.T) {
	for _, c := range [][3]string{
		{"", "a@x.test", "a@x.test"},
		{"Éric", "a@x.test", "Éric <a@x.test>"},
		{"Carl, D", "a@x.test", `"Carl, D" <a@x.test>`},
		{`Le "patron"`, "a@x.test", `"Le \"patron\"" <a@x.test>`},
		{"J. Roux", "a@x.test", `"J. Roux" <a@x.test>`},
	} {
		if got := WriteAddress(c[0], c[1]); got != c[2] {
			t.Errorf("%q : %q, attendu %q", c[0], got, c[2])
		}
	}
}

func TestAddressesParticipants(t *testing.T) {
	got := AddressesParticipants("a@x.test, b@x.test;\"Roux, Julien\" <j@x.test>\n\n  c@x.test ")
	if !slices.Equal(got, []string{"a@x.test", "b@x.test", `"Roux, Julien" <j@x.test>`, "c@x.test"}) {
		t.Errorf("%q", got)
	}
}

func TestSplitVCard(t *testing.T) {
	if n := len(SplitVCard("BEGIN:VCARD\r\nFN:A\r\nEND:VCARD\r\nbegin:vcard\nFN:B\nend:vcard\n")); n != 2 {
		t.Errorf("%d cartes", n)
	}
	if n := len(SplitVCard("rien")); n != 0 {
		t.Errorf("%d cartes", n)
	}
}

func TestLabelContact(t *testing.T) {
	for expected, c := range map[string]Contact{
		"Claire Martin": {FirstName: "Claire", NameFamily: "Martin", Emails: []string{"c@x.test"}},
		"ACME":          {Company: "ACME"},
		"c@x.test":      {Emails: []string{"c@x.test"}},
		"(sans nom)":    {},
		// A directory entry by its full name: its last name may be only the local part.
		"Claire Survol": {AddressBookID: AddressBookDirectory, NameFamily: "essai-claire", NameFull: " Claire Survol "},
		"essai-paul":    {AddressBookID: AddressBookDirectory, NameFamily: "essai-paul"},
		// A record of the account keeps its first and last name, whatever its full name says.
		"Paul Martin": {AddressBookID: AddressBookContacts, FirstName: "Paul", NameFamily: "Martin", NameFull: "P. Martin"},
	} {
		if got := i18n.Choose("fr").T(c.Label()); got != expected {
			t.Errorf("%q, attendu %q", got, expected)
		}
	}
	if (Contact{}).Initials() != "?" {
		t.Error("initiales d'une fiche vide")
	}
}

func TestRights(t *testing.T) {
	for d, expected := range map[string]string{"r": "Lecture", "rwidx": "Lecture et écriture", "rwidxa": "Gestion", "": "Lecture"} {
		if got := i18n.Choose("fr").T(RightsKey(d)); got != expected {
			t.Errorf("%q : %q", d, got)
		}
	}
	if ValidRight("x") || !ValidRight(ReadRight) {
		t.Error("droits proposés")
	}
	if (Folder{Share: true, Rights: "r"}).Writable() || !(Folder{Share: true, Rights: "rwidx"}).Writable() || !(Folder{}).Writable() {
		t.Error("Inscriptible")
	}
}

func TestIsTrusted(t *testing.T) {
	l := []string{"a@x.fr", "y.fr", "@z.fr"}
	for email, expected := range map[string]bool{"A@X.fr": true, "b@x.fr": false, "c@y.fr": true, "d@Z.FR": true, "x@yy.fr": false, "": false} {
		if IsTrusted(l, email) != expected {
			t.Errorf("%q", email)
		}
	}
}

// The quoting preference, as Classic reads it (ZmMailApp.INC_MAP) and writes it back
// (INC_MAP_REV): each of Classic's values comes back as itself, but includeBody, which is
// includeBodyAndHeaders; anything else is the server's default.
func TestQuoting(t *testing.T) {
	values := []string{"includeNone", "includeAsAttachment", "includeBodyOnly", "includeBodyWithPrefix", "includeBodyAndHeaders",
		"includeBodyAndHeadersWithPrefix", "includeSmart", "includeSmartWithPrefix", "includeSmartAndHeaders", "includeSmartAndHeadersWithPrefix"}
	seen := map[Quoting]bool{}
	for _, v := range values {
		q := ReadQuoting(v)
		if got := q.Value(); got != v || seen[q] {
			t.Errorf("%s : %+v, réécrit %s", v, q, got)
		}
		seen[q] = true
	}
	for _, v := range []string{"includeBody", "", "includeEverything", "INCLUDENONE"} {
		if q := ReadQuoting(v); q != (Quoting{What: QuoteBody, Headers: true}) || q.Value() != "includeBodyAndHeaders" {
			t.Errorf("%q : %+v", v, q)
		}
	}
	for v, want := range map[string]Quoting{"includeAsAttachment": {What: QuoteAttach}, "includeNone": {What: QuoteBody},
		"includeSmartAndHeadersWithPrefix": {What: QuoteBody, Prefix: true, Headers: true}, "includeBodyOnly": {What: QuoteBody}} {
		if q := ReadForwardQuoting(v); q != want {
			t.Errorf("transfert %s : %+v", v, q)
		}
	}
	for v, want := range map[string]string{"|": "|", ">": ">", "": ">", "#": ">"} {
		if got := ReadQuotePrefix(v); got != want {
			t.Errorf("préfixe %q : %q", v, got)
		}
	}
}

// The reminder at login is due as Classic decides it: on, wanted, and now within the period, or
// no period at all; no longer offered, wanted or not.
func TestAbsenceReminderDue(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	from, until := now.Add(-time.Hour), now.Add(time.Hour)
	for name, c := range map[string]struct {
		i    Info
		want bool
	}{
		"en cours":                  {Info{AbsenceOn: true, AbsenceRemind: true, AbsenceOffered: true, AbsenceFrom: from, AbsenceUntil: until}, true},
		"sans période":              {Info{AbsenceOn: true, AbsenceRemind: true}, true},
		"pas commencée":             {Info{AbsenceOn: true, AbsenceRemind: true, AbsenceOffered: true, AbsenceFrom: until, AbsenceUntil: until.Add(time.Hour)}, false},
		"finie":                     {Info{AbsenceOn: true, AbsenceRemind: true, AbsenceOffered: true, AbsenceFrom: from.Add(-time.Hour), AbsenceUntil: from}, false},
		"début sans fin":            {Info{AbsenceOn: true, AbsenceRemind: true, AbsenceOffered: true, AbsenceFrom: from}, false},
		"coupée":                    {Info{AbsenceRemind: true, AbsenceOffered: true, AbsenceFrom: from, AbsenceUntil: until}, false},
		"sans rappel":               {Info{AbsenceOn: true, AbsenceOffered: true, AbsenceFrom: from, AbsenceUntil: until}, false},
		"plus offerte, sans rappel": {Info{AbsenceOn: true, AbsenceFrom: from, AbsenceUntil: until}, true},
		"plus offerte, finie":       {Info{AbsenceOn: true, AbsenceFrom: from.Add(-time.Hour), AbsenceUntil: from}, false},
	} {
		if got := c.i.AbsenceReminderDue(now); got != c.want {
			t.Errorf("%s : %v", name, got)
		}
	}
}

// A text attachment is known by its extension, or by its type when its name has none.
func TestAttachmentPlainText(t *testing.T) {
	for _, c := range []struct {
		name, typ string
		want      bool
	}{
		{"notes.TXT", "", true}, {"liste.csv", "application/octet-stream", true}, {"export.tsv", "", true},
		{"journal.log", "", true}, {"lisez-moi.md", "", true}, {"note.text", "", true}, {"guide.markdown", "", true},
		{"rapport.docx", "text/plain", false}, {"page.html", "text/plain", false}, {"lettre.rtf", "text/rtf", false},
		{"sans-extension", "text/plain; charset=utf-8", true}, {"sans-extension", "TEXT/CSV", true},
		{"sans-extension", "text/tab-separated-values", true}, {"sans-extension", "text/markdown", true},
		{"sans-extension", "text/html", false}, {"sans-extension", "application/octet-stream", false}, {"", "", false},
	} {
		if got := (Attachment{Name: c.name, Type: c.typ}).PlainText(); got != c.want {
			t.Errorf("%q (%s) : %v", c.name, c.typ, got)
		}
	}
}

// A conversation read in a folder takes from its counter its unread messages filed there, not
// those of another folder, nor those already read.
func TestUnreadIn(t *testing.T) {
	f := Thread{Messages: []Message{{FolderID: "2", Unread: true}, {FolderID: "2"}, {FolderID: "5", Unread: true}, {FolderID: "2", Unread: true}}}
	if f.UnreadIn("2") != 2 || f.UnreadIn("5") != 1 || f.UnreadIn("257") != 0 {
		t.Errorf("non lus : %d %d %d", f.UnreadIn("2"), f.UnreadIn("5"), f.UnreadIn("257"))
	}
}

// Searches as a tree: each after the one that holds it, by name at each level; one whose parent is
// not a search, or itself, at the top.
func TestTreeSearches(t *testing.T) {
	l := []SavedSearch{{ID: "3", Name: "zèbre", Parent: "1"}, {ID: "1", Name: "Banque"}, {ID: "4", Name: "Autre", Parent: "257"},
		{ID: "2", Name: "avoirs", Parent: "1"}, {ID: "5", Name: "Moi", Parent: "5"}, {ID: "6", Name: "Fond", Parent: "3"}}
	var got []string
	for _, x := range TreeSearches(l) {
		got = append(got, x.ID+":"+string(rune('0'+x.Depth)))
	}
	if want := []string{"4:0", "1:0", "2:1", "3:1", "6:2", "5:0"}; !slices.Equal(got, want) {
		t.Errorf("arbre : %v", got)
	}
	if got := TreeSearches([]SavedSearch{{ID: "7", Name: "a", Parent: "8"}, {ID: "8", Name: "b", Parent: "7"}}); len(got) != 2 {
		t.Errorf("l'une dans l'autre : %+v", got)
	}
	tree := TreeSearches(l)
	if !l[1].Within(tree, "6") || !l[1].Within(tree, "1") || l[1].Within(tree, "4") || l[1].Within(tree, "") || l[0].Within(tree, "2") {
		t.Error("sous une recherche")
	}
}
