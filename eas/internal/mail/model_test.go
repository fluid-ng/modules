package mail

import (
	"slices"
	"testing"
	"time"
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
		"hier": "2026-11-04", "aujourd'hui": "2026-11-05"}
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
	} {
		if got := c.Label(); got != expected {
			t.Errorf("%q, attendu %q", got, expected)
		}
	}
	if (Contact{}).Initials() != "?" {
		t.Error("initiales d'une fiche vide")
	}
}

func TestRights(t *testing.T) {
	for d, expected := range map[string]string{"r": "Lecture", "rwidx": "Lecture et écriture", "rwidxa": "Gestion", "": "Lecture"} {
		if got := RightsLabel(d); got != expected {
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
