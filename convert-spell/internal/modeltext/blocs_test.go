// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"context"
	"strings"
	"testing"
)

// A text part read in blocks: what the author wrote under a quote, or between its lines, reaches the model;
// the last quote and the long ones are only named. The messages are invented.
func TestTextPartInBlocks(t *testing.T) {
	long := strings.Repeat("> ligne citée\n", 8)
	scenario := []struct {
		name, text string
		has, lacks []string
		folded     int
	}{
		{"réponse sous la citation", "Le 3 nov. 2026, Marc a écrit :\n> Qui vient ?\n\nPaul et Claire viennent.", []string{"> Qui vient ?", "Paul et Claire viennent."}, []string{"quoted reply"}, 0},
		{"réponse entre les lignes", "Le 3 nov. 2026, Marc a écrit :\n> Première question ?\n\nPremière réponse.\n\n> Seconde question ?\n\nSeconde réponse.", []string{"Première réponse.", "Seconde réponse."}, []string{"quoted reply"}, 0},
		{"la dernière citation est nommée", "Je confirme.\n\nLe 3 nov. 2026, Marc a écrit :\n> Tu viens ?\n> Merci", []string{"Je confirme.", "[quoted reply, 3 lines, folded]"}, []string{"Tu viens ?"}, 3},
		{"une longue citation suivie d'une réponse est nommée", "Le 3 nov. 2026, Marc a écrit :\n" + long + "\nMa réponse.", []string{"Ma réponse.", "[quoted reply, 9 lines, folded]"}, []string{"ligne citée"}, 9},
		{"la citation et le pied", "Merci.\n\nLe 3 nov. 2026, Marc a écrit :\n> Question ?\n\n-- \nClaire", []string{"Merci.", "[quoted reply, 2 lines, folded]", "Claire"}, []string{"Question ?"}, 2},
		{"une introduction, puis des réponses entre les lignes", "Bonjour.\n\nRéponses dans le texte.\n\nLe 3 nov. 2026, Marc a écrit :\n> Première question ?\n\nRéponse un.\n\n> Seconde question ?\n\nRéponse deux.", []string{"Bonjour.", "Réponses dans le texte.", "Réponse un.", "Réponse deux."}, []string{"quoted reply"}, 0},
		{"attribution avec espace insécable avant les deux-points", "Ok.\n\nLe 3 nov. 2026, Marc a écrit\u00a0:\n> Question ?", []string{"[quoted reply, 2 lines, folded]"}, []string{"Question ?"}, 2},
		{"attribution avec espace fine insécable", "Ok.\n\nLe 3 nov. 2026, Marc a\u202f écrit\u202f:\n> Question ?", []string{"[quoted reply, 2 lines, folded]"}, []string{"Question ?"}, 2},
	}
	for _, c := range scenario {
		t.Run(c.name, func(t *testing.T) {
			r := Extract(context.Background(), Mail{Text: c.text}, MaxChars)
			for _, w := range c.has {
				if !strings.Contains(r.Text, w) {
					t.Errorf("manque %q dans %q", w, r.Text)
				}
			}
			for _, w := range c.lacks {
				if strings.Contains(r.Text, w) {
					t.Errorf("%q ne doit pas y être : %q", w, r.Text)
				}
			}
			if r.Folded != c.folded {
				t.Errorf("Folded %d, attendu %d", r.Folded, c.folded)
			}
		})
	}
}

// The text part and the HTML part of one message, a client's reply with answers between the quotes: the HTML
// part folds the first quote and what follows it, so the text part's answers under it are not "something the HTML
// does not show" (N73). An answer that no HTML shows, before the quote, still counts.
func TestPlainDiffersFollowsTheFold(t *testing.T) {
	text := "Bonjour Marc,\nRéponses dans le texte.\n\nLe 3 nov. 2026, Marc a écrit :\n> Qui vient samedi ?\n\nPaul et Claire viennent samedi avec Camille, Julien et Sarah.\n\n> Et pour le repas ?\n\nChacun apporte quelque chose de salé ou de sucré pour partager."
	html := `<p>Bonjour Marc, Réponses dans le texte.</p><div class="moz-cite-prefix">Le 3 nov. 2026, Marc a écrit :</div>` +
		`<blockquote><p>Qui vient samedi ?</p></blockquote><p>Paul et Claire viennent samedi avec Camille, Julien et Sarah.</p>` +
		`<blockquote><p>Et pour le repas ?</p></blockquote><p>Chacun apporte quelque chose de salé ou de sucré pour partager.</p>`
	if r := Extract(context.Background(), Mail{HTML: html, Text: text}, MaxChars); r.PlainDiffers {
		t.Errorf("la même réponse en texte et en HTML ne diffère pas : %q", r.Text)
	}
	other := "Voici le programme détaillé de la journée complète : accueil, ateliers, déjeuner, conférence, visite, clôture, remerciements.\n\nLe 3 nov. 2026, Marc a écrit :\n> Qui vient ?"
	if r := Extract(context.Background(), Mail{HTML: html, Text: other}, MaxChars); !r.PlainDiffers {
		t.Error("un texte qui dit autre chose, avant la citation, diffère")
	}
}
