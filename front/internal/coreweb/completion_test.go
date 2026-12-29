// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func emailsOfAddresses(l []mail.Address) string {
	var out []string
	for _, a := range l {
		out = append(out, a.Name+" <"+a.Email+">")
	}
	return strings.Join(out, ", ")
}

// The start of a name or of an address completes: a word of the name, or the address, begins with it, accents and case folded.
func TestTheStartOfANameOrAnAddressCompletes(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	for start, want := range map[string]string{
		"ad":       "Ada Lovelace <ada@example.com>",
		"LOVE":     "Ada Lovelace <ada@example.com>", // a word of the name, case folded
		"zoe@":     "Zoé Zola <zoe@example.com>",
		"zoé":      "Zoé Zola <zoe@example.com>", // marks folded
		"claire@e": "Claire Martin <claire@example.com>",
	} {
		got, err := s.Contacts(ctx, start)
		if err != nil || emailsOfAddresses(got) != want {
			t.Errorf("%q: %q, %v; want %q", start, emailsOfAddresses(got), err, want)
		}
	}
	if got, err := s.Contacts(ctx, "  "); err != nil || got != nil || f.Called["ContactCard/query"] != 5 {
		t.Errorf("an empty start asks nothing: %v, %v, %d queries", got, err, f.Called["ContactCard/query"])
	}
}

// The core's filter finds a substring, in a name anywhere in it: the front keeps what a word begins with, and the one that begins with the start
// comes out whatever came before it from the core, with more than eight others before it.
func TestOnlyWhatABeginsWithTheStartIsKept(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	for i := 1; i <= 12; i++ { // « Madeleine » holds « ad » and is sorted before « Lovelace »
		f.Cards = append(f.Cards, newCard(fmt.Sprintf("m%d", i), fmt.Sprintf("um%d", i), []string{"bk-main"}, map[string]any{
			"name": cardName("Madeleine", fmt.Sprintf("Aaa%02d", i)), "emails": map[string]any{"e1": cardEmail(fmt.Sprintf("m%d@example.net", i))}}))
	}
	got, err := s.Contacts(ctx, "ad")
	if err != nil || emailsOfAddresses(got) != "Ada Lovelace <ada@example.com>" {
		t.Errorf("= %q, %v", emailsOfAddresses(got), err)
	}
	// A card found by its note alone is not proposed: the front asks for the name, the nickname and the address.
	f.Cards = append(f.Cards, newCard("n1", "un1", []string{"bk-main"}, map[string]any{"name": cardName("Zed", "Zorn"),
		"notes": map[string]any{"n": map[string]any{"note": "ami d'adrien"}}, "emails": map[string]any{"e1": cardEmail("zed@example.com")}}))
	if got, _ = s.Contacts(ctx, "adrien"); len(got) != 0 {
		t.Errorf("a note is not a name: %q", emailsOfAddresses(got))
	}
}

// Its own contacts come before those of the directory, an address is proposed once, at most eight are given, three addresses of a card, and the
// address of a list of the directory is proposed, as an address.
func TestTheOrderTheCapAndWhatIsProposedOnce(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	f.Cards = append(f.Cards, newCard("a1", "ua1", []string{"bk-main"}, map[string]any{"name": cardName("Adrien", "Roux"),
		"emails": map[string]any{"e1": cardEmail("adrien@example.com"), "e2": cardEmail("a.roux@example.org"), "e3": cardEmail("roux@example.net"), "e4": cardEmail("quatre@example.net")}}))
	f.Principals = []map[string]any{
		{"id": "P-1", "name": "Adrienne Annuaire", "email": "adrienne@example.org", "type": "individual"},
		{"id": "P-2", "name": "Adrien Roux", "email": "adrien@example.com", "type": "individual"}, // the contact's address, already given
		{"id": "P-3", "name": "Adresses de l'équipe", "email": "adresses@example.org", "type": "group"},
	}
	got, err := s.Contacts(ctx, "adr")
	want := "Adrien Roux <adrien@example.com>, Adrien Roux <a.roux@example.org>, Adrien Roux <roux@example.net>, Adrienne Annuaire <adrienne@example.org>, Adresses de l'équipe <adresses@example.org>"
	if err != nil || emailsOfAddresses(got) != want {
		t.Errorf("\n got %q, %v\nwant %q", emailsOfAddresses(got), err, want)
	}
	if got[len(got)-1].Group {
		t.Errorf("the address of a list is an address: its members are not unfolded")
	}
	for i := 1; i <= 12; i++ {
		f.Principals = append(f.Principals, map[string]any{"id": fmt.Sprintf("P-n%d", i), "name": fmt.Sprintf("Adrien %02d", i), "email": fmt.Sprintf("adrien%02d@example.org", i), "type": "individual"})
	}
	if got, _ = s.Contacts(ctx, "adr"); len(got) != 8 {
		t.Errorf("%d addresses: at most eight", len(got))
	}
}

// A source that answers badly leaves the others; a request holds whole pairs of a query and its get, whatever the bound on calls is.
func TestASourceThatFailsLeavesTheOthers(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	f.Shared = map[string]*fakeShare{"S1": {Name: "claire@example.org", Books: []map[string]any{newBook("sb", "Clients", true)},
		Cards: []map[string]any{newCard("sc1", "usc1", []string{"sb"}, map[string]any{"name": cardName("Ada", "Shared"), "emails": map[string]any{"e1": cardEmail("ada.shared@example.org")}})}}}
	f.Principals = []map[string]any{{"id": "P-1", "name": "Ada Annuaire", "email": "ada.annuaire@example.org", "type": "individual"}}
	f.MaxCalls = 3 // an odd bound: one pair a request
	want := "Ada Lovelace <ada@example.com>, Ada Shared <ada.shared@example.org>, Ada Annuaire <ada.annuaire@example.org>"
	got, err := s.Contacts(ctx, "ada")
	if err != nil || emailsOfAddresses(got) != want {
		t.Fatalf("\n got %q, %v\nwant %q", emailsOfAddresses(got), err, want)
	}
	delete(f.Shared, "S1") // the share went away; the list of accounts the front read still has it
	got, err = s.Contacts(ctx, "ada")
	if err != nil || emailsOfAddresses(got) != "Ada Lovelace <ada@example.com>, Ada Annuaire <ada.annuaire@example.org>" {
		t.Errorf("without the share: %q, %v", emailsOfAddresses(got), err)
	}
}

// A nickname is read and named by the start; several words typed must each begin a word of the name, a nickname or the address.
func TestANicknameAndSeveralWordsComplete(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	f.Cards = append(f.Cards, newCard("d1", "ud1", []string{"bk-main"}, map[string]any{"name": cardName("Jean", "Dupont"),
		"nicknames": map[string]any{"n1": map[string]any{"name": "Bobo"}}, "emails": map[string]any{"e1": cardEmail("jd@example.org")}}))
	for start, want := range map[string]string{
		"bob":        "Jean Dupont <jd@example.org>", // the nickname
		"dupont je":  "Jean Dupont <jd@example.org>", // each word begins a word of the name, in any order
		"jean dup":   "Jean Dupont <jd@example.org>",
		"jd@ex":      "Jean Dupont <jd@example.org>",
		"dupont zzz": "", // a word that begins none
		"dup on":     "", // the core finds both as substrings: « on » begins no word
	} {
		got, err := s.Contacts(ctx, start)
		if err != nil || emailsOfAddresses(got) != want {
			t.Errorf("%q: %q, %v; want %q", start, emailsOfAddresses(got), err, want)
		}
	}
}

// A source that answers with an error of the whole call leaves the others, and when none answers the error is given.
func TestTheDirectoryInErrorLeavesTheContactsAndAllInErrorGivesTheError(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withContacts(f)
	f.Principals = []map[string]any{{"id": "P-1", "name": "Ada Annuaire", "email": "ada.annuaire@example.org", "type": "individual"}}
	f.FailMethod = map[string]string{"Principal/query": "serverFail"}
	got, err := s.Contacts(ctx, "ada")
	if err != nil || emailsOfAddresses(got) != "Ada Lovelace <ada@example.com>" {
		t.Errorf("the directory in error: %q, %v", emailsOfAddresses(got), err)
	}
	f.FailMethod = map[string]string{"Principal/query": "serverFail", "ContactCard/query": "serverFail"}
	if got, err = s.Contacts(ctx, "ada"); err == nil || got != nil || errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("every source in error: %q, %v: the error is given", emailsOfAddresses(got), err)
	}
}
