// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestHighlightFind(t *testing.T) {
	for _, c := range []struct {
		query, text string
		want        []string
	}{
		// Classic's rules (UTSearchHighlighterZimlet): whole words, ?, + or * in front mean nothing,
		// only a last * opens the word.
		{"2015", "2015 *2015 2015* abc2015 2015abc abc2015xyz", []string{"2015", "2015", "2015"}},
		{"*2015", "*2015 abc2015", []string{"2015"}},
		{"+?2015", "2015", []string{"2015"}},
		{"2015*", "2015abc abc2015 2015", []string{"2015abc", "2015"}},
		{"2015**", "2015abc", []string{"2015abc"}},
		{"2015*?", "2015abc 2015", []string{"2015"}},
		{"fact*", "Factures, préfacture", []string{"Factures"}},
		{"(fact*)", "Factures", []string{"Factures"}},
		// Case and accents count no more than in Zimbra's index; the ligatures are two letters.
		{"ete", "Un Été chaud, l'été.", []string{"Été", "été"}},
		{"ÉTÉ", "ete", []string{"ete"}},
		{"coeur", "Le cœur", []string{"cœur"}},
		{"cœur", "coeur", []string{"coeur"}},
		{"ete", "été x", []string{"été"}},
		{"strasse", "Hauptstraße, Straße", []string{"Straße"}},
		// A phrase: its words apart by anything but a letter or a digit.
		{`"rapport annuel"`, "Rapport  annuel, rapport-annuel, rapport du annuel", []string{"Rapport  annuel", "rapport-annuel"}},
		{`"rapport annuel`, "rapport annuel", []string{"rapport annuel"}},
		{`"rapport annuel"`, "rapportannuel", nil},
		// Operators, in the front's syntax or Zimbra's, and what is negated, are left out.
		{"de:alice facture dans:Archives a:pj", "Facture de alice dans Archives", []string{"Facture"}},
		{"not in:inbox santé", "La santé", []string{"santé"}},
		{"facture -devis", "facture et devis", []string{"facture"}},
		{"facture NOT devis", "facture et devis", []string{"facture"}},
		{`facture -"bon de commande"`, "facture, bon de commande", []string{"facture"}},
		{"(facture OR devis) and", "facture et devis", []string{"facture", "devis"}},
		{`"re: facture"`, "Re: facture", []string{"Re: facture"}},
		// A plain word is searched as the start of a longer one, so it is marked as one.
		{"crédit agricol", "Crédit Agricole, agricoles", []string{"Crédit", "Agricole", "agricoles"}},
		{"-agricol facture", "agricole facture", []string{"facture"}},
		{"facture NOT (agricol OR crédit)", "facture agricole crédit", []string{"facture"}}, // the whole group is excluded
		{"NOT (agricol NOT banque) tarif", "agricole banque tarifs", []string{"tarifs"}},
		{"-(agricol OR crédit) tarif", "agricole crédit tarifs", []string{"tarifs"}},
		{"123", "1234 123", []string{"123"}}, // no letter: whole
		{`"agricol"`, "agricole agricol", []string{"agricol"}},
		// Two that overlap: the longest.
		{`rapport "rapport annuel"`, "le rapport annuel", []string{"rapport annuel"}},
	} {
		var got []string
		for _, f := range HighlightOf(c.query).Find(c.text) {
			got = append(got, c.text[f[0]:f[1]])
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%q dans %q : %q, attendu %q", c.query, c.text, got, c.want)
		}
	}
}

// What leaves nothing to mark: an operator alone, a negation, a single letter, the boolean words.
func TestHighlightNothing(t *testing.T) {
	for _, q := range []string{"", "  ", "a", "de:alice", "is:unread a:pj", "not facture", "-facture", `subject:"rapport annuel"`,
		"bigger:2", "and OR", `""`, "*"} {
		h := HighlightOf(q)
		if !h.Empty() || h.Find("a facture rapport annuel alice") != nil {
			t.Errorf("%q : %+v", q, h)
		}
	}
}

// A query of thousands of words, on 1 MB of text: ten distinct terms are marked, and the text read
// ten times at most.
func TestHighlightBounds(t *testing.T) {
	var q strings.Builder
	for i := range 3000 {
		fmt.Fprintf(&q, "mot%d ", i)
	}
	text := strings.Repeat("mot1 mot2 autre ", 1<<16)
	h := HighlightOf(q.String())
	if len(h.terms) != maxTerms {
		t.Fatalf("%d termes", len(h.terms))
	}
	done := make(chan [][2]int, 1)
	go func() { done <- h.Find(text) }()
	select {
	case found := <-done:
		if len(found) != 2<<16 {
			t.Errorf("%d trouvés", len(found))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("plus de 3 s")
	}
	// The same word twice is one term; a phrase too long, or a word too long, is not marked.
	h = HighlightOf(`facture Facture FACTURÉ devis "a b c d e f g h i" ` + strings.Repeat("z", maxWordRunes+1))
	if len(h.terms) != 2 {
		t.Errorf("termes : %v", h.terms)
	}
}

// The words the search opens with a star: the same for the query's translation and for the marking.
func TestPrefixable(t *testing.T) {
	for w, want := range map[string]bool{
		"agricol": true, "cré": true, "Été": true, "x1y": true, "abc": true,
		"de": false, "ab": false, "123": false, "2026": false, "1234": false,
		"and": false, "OR": false, "Not": false, "": false,
		"the": false, "For": false, "with": false, "this": false, "form": true, "theme": true,
		"a@b.fr": false, "12/11": false, "x-y": false, "agricol*": false, `"agricol"`: false, "de:x": false,
	} {
		if got := Prefixable(w); got != want {
			t.Errorf("Prefixable(%q) = %v, want %v", w, got, want)
		}
	}
}
