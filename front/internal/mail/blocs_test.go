// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

// The messages are invented: the shapes of a mailing list (a reply under the quote, between its lines, an
// attribution on several lines, the foot of the list), not any real message.
func TestTextBlocks(t *testing.T) {
	long := strings.Repeat("> ligne citée\n", 8)
	foot := "_______________________________________________\nliste-exemple mailing list\nliste-exemple@listes.exemple.org\nhttps://listes.exemple.org/info/liste-exemple"
	scenario := []struct {
		name, text string
		want       string // kind, then « * » a folded quote, « ! » the last one; the first words of each block
	}{
		{"sans citation", "Bonjour,\n\nUne ligne.", "texte"},
		{"réponse au-dessus, citation à la fin", "Je confirme.\n\nLe 3 nov. 2026, Marc a écrit :\n> Tu valides ?\n> Merci", "texte citation!"},
		{"réponse sous la citation", "Le 3 nov. 2026, Marc a écrit :\n> Tu valides ?\n\nOui, je valide.", "citation texte"},
		{"réponse entre les lignes", "Marc a écrit :\n\nLe 3 nov. 2026, Marc a écrit :\n> Première question ?\n\nRéponse un.\n\n> Deuxième question ?\n\nRéponse deux.", "texte citation texte citation texte"},
		{"citation longue suivie d'une réponse : pliée en place", "Le 3 nov. 2026, Marc a écrit :\n" + long + "\nMa réponse.", "citation* texte"},
		{"seule la dernière se plie", "Le 3 nov. 2026, Marc a écrit :\n> Court.\n\nRéponse.\n\nLe 2 nov. 2026, Paul a écrit :\n" + long, "citation texte citation!"},
		{"attribution sur deux lignes", "Ok.\n\nLe 3 nov. 2026 à 10:00, Marc Dupont <marc@exemple.fr> a\nécrit :\n> Question ?\n\nRéponse.", "texte citation texte"},
		{"attribution mutt sur trois lignes", "Ok.\n\nOn Tue, Nov 3, 2026 at 10:00,\nMarc Dupont wrote\na message of 12 lines which said:\n> Question ?\n\nAnswer.", "texte citation texte"},
		{"pied de liste après la dernière citation", "Réponse.\n\nLe 3 nov. 2026, Marc a écrit :\n> Question ?\n\n" + foot, "texte citation! pied"},
		{"pied de liste après une réponse", "Le 3 nov. 2026, Marc a écrit :\n> Question ?\n\nRéponse.\n\n" + foot, "citation texte pied"},
		{"signature", "Réponse.\n\n-- \nClaire\nPoste 4242", "texte pied"},
		{"signature après la dernière citation", "Réponse.\n\nLe 3 nov. 2026, Marc a écrit :\n> Question ?\n\n-- \nClaire", "texte citation! pied"},
		{"attribution sans citation derrière, jusqu'à la fin", "Ok.\n\nLe 3 nov. 2026 à 10:00, Marc a écrit :\nTu valides ?\nMerci", "texte citation!"},
		{"marque d'un message d'origine", "Ok.\n\n----- Mail original -----\nDe: Marc\nTu valides ?", "texte citation!"},
		{"rien que des citations", "> Tu valides ?\n> Merci", "texte"},
		// les espaces de la typographie française devant les deux-points
		{"espace insécable avant les deux-points", "Ok.\n\nLe 3 nov. 2026, Marc a écrit\u00a0:\n> Question ?", "texte citation!"},
		{"espace fine insécable avant les deux-points", "Ok.\n\nLe 3 nov. 2026, Marc a écrit\u202f:\n> Question ?", "texte citation!"},
		{"espaces insécables dans l'attribution sur deux lignes", "Ok.\n\nLe\u00a03 nov. 2026, Marc a\u00a0\nécrit\u202f:\n> Question ?\n\nRéponse.", "texte citation texte"},
		{"attribution sans citation derrière, espace insécable", "Ok.\n\nLe 3 nov. 2026, Marc a écrit\u00a0:\nTu valides ?", "texte citation!"},
		// o3 : la partie texte d'Outlook sur le web cite l'original sans « > », sous une règle de soulignés
		{"Outlook sur le web", "Bonjour Marc,\n\nJe confirme jeudi.\n\n________________________________\nDe : Marc Lefèvre <marc@exemple.fr>\nEnvoyé : mardi 3 novembre 2026 10:00\nÀ : Claire Bernard <claire@exemple.fr>\nObjet : Réunion de jeudi\n\nBonjour Claire,\n\nPeux-tu confirmer la salle pour jeudi après-midi ?\n\nMarc", "texte citation!"},
		{"une règle de soulignés sans en-tête reste du texte", "Un.\n\n________________________________\nDeux.", "texte"},
		// B2 : une règle de tirets suivie de phrases n'est pas un pied de liste
		{"une réponse après une règle de tirets n'est pas un pied", "Le 3 nov. 2026, Marc a écrit :\n> Tu valides ?\n\n----------\nOui, d'accord.\nClaire", "citation texte"},
		{"un titre souligné n'est pas un pied", "Compte rendu\n============\n\nTout va bien.\nRien à signaler.", "texte"},
		{"une règle suivie d'une adresse et d'un lien est un pied", "Merci.\n\n----------\nliste@exemple.org\nhttps://listes.exemple.org/info", "texte pied"},
		{"une règle suivie de deux adresses est un pied", "Merci.\n\n----------\nliste@exemple.org\nliste-owner@exemple.org", "texte pied"},
		// N72 : ni le mot « liste », ni une adresse, ni un lien ne font un pied à eux seuls
		{"« la liste » après une règle n'est pas un pied", "Je regarde.\n\nLe 3 nov. 2026, Marc a écrit :\n> Qui vient ?\n\n----------\nVoici la liste : Paul, Claire.", "texte citation texte"},
		{"une adresse après une règle n'est pas un pied", "Je regarde.\n\nLe 3 nov. 2026, Marc a écrit :\n> Qui vient ?\n\n----------\nÉcris à paul@exemple.fr pour t'inscrire.", "texte citation texte"},
		{"un lien après une règle n'est pas un pied", "Le compte rendu est prêt.\n\n----------\nhttps://exemple.fr/cr\nÀ lire avant jeudi.", "texte"},
		// B3 : une ligne de réponse en « Le » collée à l'attribution reste de la réponse
		{"réponse en « Le » collée à l'attribution", "Bonjour,\n\nLe rapport est prêt.\nLe 3 nov. 2026, Marc a écrit :\n> Tu valides ?", "texte citation!"},
		{"réponse en « Le » en tête, collée à l'attribution", "Le rapport est prêt.\nLe 3 nov. 2026, Marc a écrit :\n> Tu valides ?", "texte citation!"},
		{"réponse en « On » collée à l'attribution sur trois lignes", "On verra.\nOn Tue, Nov 3, 2026 at 10:00,\nMarc Dupont wrote\na message of 12 lines which said:\n> Question ?", "texte citation!"},
		// B4 : une citation et une signature ne font pas un message avec du texte
		{"citation et signature seules", "> Tu valides ?\n> Merci\n\n-- \nClaire", "texte"},
		{"une règle de tirets seule n'est pas un pied", "Un.\n\n----------------\n\nDeux\n\nTrois\n\nQuatre\n\nCinq\n\nSix\n\nSept\n\nHuit", "texte"},
	}
	for _, c := range scenario {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			for _, b := range TextBlocks(c.text) {
				k := b.Kind
				if b.Last {
					k += "!"
				} else if b.Fold {
					k += "*"
				}
				got = append(got, k)
			}
			if strings.Join(got, " ") != c.want {
				t.Errorf("%q, attendu %q", strings.Join(got, " "), c.want)
			}
		})
	}
	// What each block holds, not only its kind.
	for _, c := range []struct {
		name, text string
		block      int
		want       string
		prefix     bool // the block starts with it, otherwise holds it
	}{
		{"B3 la réponse reste dans le texte", "Bonjour,\n\nLe rapport est prêt.\nLe 3 nov. 2026, Marc a écrit :\n> Tu valides ?", 0, "Le rapport est prêt.", false},
		{"B3 la citation ne contient pas la réponse", "Bonjour,\n\nLe rapport est prêt.\nLe 3 nov. 2026, Marc a écrit :\n> Tu valides ?", 1, "Le 3 nov. 2026", true},
		{"B3 la citation commence à l'attribution", "Bonjour,\n\nLe rapport est prêt.\nLe 3 nov. 2026, Marc a écrit :\n> Tu valides ?", 1, "Le 3 nov. 2026, Marc a écrit :\n> Tu valides ?", true},
		{"B2 la réponse reste du texte", "Le 3 nov. 2026, Marc a écrit :\n> Tu valides ?\n\n----------\nOui, d'accord.\nClaire", 1, "----------\nOui, d'accord.\nClaire", true},
		{"B4 tout le message reste du texte", "> Tu valides ?\n> Merci\n\n-- \nClaire", 0, "> Tu valides ?\n> Merci", true},
		{"le pied", "Merci.\n\n----------\nliste@exemple.org\nhttps://listes.exemple.org/info", 1, "----------\nliste@exemple.org", true},
	} {
		bs := TextBlocks(c.text)
		if c.block >= len(bs) {
			t.Errorf("%s : pas de bloc %d dans %+v", c.name, c.block, bs)
			continue
		}
		if got := strings.Join(bs[c.block].Paragraphs, "\n\n"); (c.prefix && !strings.HasPrefix(got, c.want)) || (!c.prefix && !strings.Contains(got, c.want)) {
			t.Errorf("%s : bloc %d, %q attendu dans %+v", c.name, c.block, c.want, bs)
		}
	}
	if b := TextBlocks("Bonjour,\n\nLe rapport est prêt.\nLe 3 nov. 2026, Marc a écrit :\n> a\n> b")[1]; b.Lines != 2 {
		t.Errorf("l'attribution n'est pas une ligne citée : %+v", b)
	}
	// Five quoted lines stay open, six fold, the attribution not counted.
	for lines, fold := range map[int]bool{5: false, 6: true} {
		q := "Le 3 nov. 2026, Marc a écrit :\n" + strings.Repeat("> a\n", lines) + "\nRéponse."
		if b := TextBlocks(q)[0]; b.Fold != fold || b.Lines != lines {
			t.Errorf("%d lignes citées : %+v", lines, b)
		}
	}
	// Nothing is lost: the paragraphs of the blocks, in order, are those of the message.
	text := "Marc a écrit :\n\nLe 3 nov. 2026, Marc a écrit :\n> A ?\n\nRéponse.\n\n> B ?\n\nRéponse deux.\n\n-- \nClaire"
	var all []string
	for _, b := range TextBlocks(text) {
		all = append(all, b.Paragraphs...)
	}
	for _, want := range []string{"Marc a écrit :", "> A ?", "Réponse.", "> B ?", "Réponse deux.", "-- \nClaire"} {
		if !strings.Contains(strings.Join(all, "\n\n"), want) {
			t.Errorf("perdu : %q", want)
		}
	}
	if b := TextBlocks(strings.Repeat("> x\n", 8) + "\nRéponse.")[0]; !b.Fold || b.Lines != 8 {
		t.Errorf("citation longue : %+v", b)
	}
}

// The reading is linear: a body made of blank lines between quoted lines, or of very many lines, is read at once
// (B1: a blank row was once judged again and again, n²/2 steps). The proof is a ratio, not a bound in seconds: the
// time of 2n lines over the time of n is about 2 when the reading is linear and about 4 when it is quadratic, on any
// machine, with or without the race detector. Each time is the best of five, taken with the collector still, and n doubles until a reading lasts long
// enough (30 ms) to be told from the noise.
func TestTextBlocksLinear(t *testing.T) {
	cases := map[string]func(n int) string{
		"lignes vides entre deux citations": func(n int) string { return "> a" + strings.Repeat("\n", 2*n) + "> b" },
		"lignes vides puis réponse":         func(n int) string { return "> a" + strings.Repeat("\n", 2*n) + "Réponse." },
		"attributions en rafale":            func(n int) string { return strings.Repeat("Le 3 nov. 2026, Marc a\n", n) },
		"citations en rafale":               func(n int) string { return strings.Repeat("> a\n\nb\n", n) },
		"règles en rafale":                  func(n int) string { return strings.Repeat("----------\n", n) },
	}
	best := func(text string) time.Duration {
		// A collection that falls in a reading is what makes the ratio of two readings drift on a loaded machine (it reached 3.5
		// where 2 is what linear gives): the memory is collected before each reading and left alone during it.
		defer debug.SetGCPercent(debug.SetGCPercent(-1))
		d := time.Duration(1<<63 - 1)
		for i := 0; i < 5; i++ {
			runtime.GC()
			start := time.Now()
			TextBlocks(text)
			if e := time.Since(start); e < d {
				d = e
			}
		}
		return d
	}
	for name, build := range cases {
		n, t1 := 5000, time.Duration(0)
		for t1 < 30*time.Millisecond && n <= 1<<21 {
			if t1 = best(build(n)); t1 < 30*time.Millisecond {
				n *= 2
			}
		}
		if t1 < 30*time.Millisecond {
			t.Errorf("%s : %d lignes se lisent en %v, sous le plancher de 30 ms : le rapport ne dirait rien", name, n, t1)
			continue
		}
		t2 := best(build(2 * n))
		ratio := float64(t2) / float64(t1)
		t.Logf("%s : n = %d, %v, 2n, %v, rapport %.2f", name, n, t1, t2, ratio)
		if ratio > 3.2 {
			t.Errorf("%s : 2n lignes prennent %.2f fois le temps de n (linéaire : environ 2, quadratique : environ 4)", name, ratio)
		}
	}
}
