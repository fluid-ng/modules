// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"slices"
	"testing"
	"time"
)

// The demo searches by kind of attachment, size and state, and a minus excludes.
func TestSearchOperators(t *testing.T) {
	s := New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	subjects := func(q string) []string {
		l, err := s.Search(context.Background(), q, 100)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, c := range l {
			out = append(out, c.Subject)
		}
		return out
	}
	invoice, contract, photos := "Facture d’octobre à valider", "Contrat de prestation", "Photos de l’événement"
	for q, want := range map[string][]string{
		"pj:pdf":                {invoice},
		"pj:Word":               {contract},
		"pj:images":             {invoice, photos},
		"pj:excel":              {"Planning des remplacements — semaine 46", invoice},
		"pj:zip":                nil,
		"taille:>200Ko":         {invoice},
		"a:pj taille:<20Ko":     {photos},
		"a:pj -pj:pdf -pj:word": {"Planning des remplacements — semaine 46", photos, "Fwd: Réservation confirmée — salle du conseil"},
		"est:suivi":             {invoice},
		"est:envoyé":            {"Formation sécurité au travail", contract},
		"est:repondu":           nil,
		"taille:grand":          nil,
		"-est:nonsuivi a:pj":    {invoice},
	} {
		if got := subjects(q); !slices.Equal(got, want) {
			t.Errorf("%s : %q", q, got)
		}
	}
	if received := subjects("est:recu"); !slices.Contains(received, invoice) || len(received) != len(subjects("-est:repondu")) {
		t.Errorf("reçus : %q", received)
	}
}
