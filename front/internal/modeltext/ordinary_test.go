// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Ordinary mails (testdata/gen_ordinary.py) weigh well under the work bound, and are read within
// the budgets: none is withheld, none marked unevaluated. But for the invoice, whose header lays
// its lines shorter than its letters (tight): read with taller lines, it is not marked either.
func TestOrdinary(t *testing.T) {
	witness := map[string]string{
		"lettre.html":        "La lettre de novembre",
		"lettre-longue.html": "Le programme de l'hiver",
		"notification.html":  "Votre commande est en route",
		"reponse.html":       "je t'envoie une première version vendredi",
		"facture.html":       "Total TTC",
	}
	files, err := filepath.Glob("testdata/ordinary/*.html")
	if err != nil || len(files) != len(witness) {
		t.Fatalf("%d mails, %d wanted: %v", len(files), len(witness), err)
	}
	for _, f := range files {
		name := filepath.Base(f)
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			mail := string(raw)
			if work := weightOf(mail); work > maxWork/2 {
				t.Errorf("work %d, past half the bound", work)
			}
			if name == "facture.html" {
				if r := Extract(context.Background(), Mail{HTML: mail}, MaxChars); !r.StylesUnevaluated {
					t.Errorf("its header's lines shorter than its letters, read as decided: %.200q", r.Text)
				}
				mail = strings.ReplaceAll(mail, "line-height:19px", "line-height:24px")
			}
			r := Extract(context.Background(), Mail{HTML: mail}, MaxChars)
			// The newsletters' preheader is hidden as sent: it counts hidden, and the rest is read.
			if r.StylesUnevaluated || !strings.Contains(r.Text, witness[name]) {
				t.Errorf("unevaluated %v, %d hidden, %.300q", r.StylesUnevaluated, r.Hidden, r.Text)
			}
		})
	}
}
