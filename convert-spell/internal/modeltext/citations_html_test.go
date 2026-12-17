// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"context"
	"strings"
	"testing"
)

// The model reads the HTML part as the pane folds it: the replies written between the quotes reach it, the last
// quote and the long ones are only named. Invented messages, in the shapes the clients leave.
// The text part of an Outlook on the web reply quotes the original under a rule of underscores and its header,
// without « > »: the HTML part folds it after divRplyFwdMsg, so the text part does not differ (o3).
func TestOutlookWebPlainDoesNotDiffer(t *testing.T) {
	text := "Bonjour Marc,\n\nJe confirme jeudi.\n\n________________________________\nDe : Marc Lefèvre <marc@exemple.fr>\nEnvoyé : mardi 3 novembre 2026 10:00\nÀ : Claire Bernard <claire@exemple.fr>\nObjet : Réunion de jeudi\n\nBonjour Claire,\n\nPeux-tu confirmer la salle pour jeudi après-midi ?\n\nMarc"
	html := `<div>Bonjour Marc,</div><div>Je confirme jeudi.</div><div id="appendonsend"></div><hr style="display:inline-block;width:98%" tabindex="-1">` +
		`<div id="divRplyFwdMsg"><b>De :</b> Marc Lefèvre &lt;marc@exemple.fr&gt;<br><b>Envoyé :</b> mardi 3 novembre 2026 10:00<br><b>À :</b> Claire Bernard<br><b>Objet :</b> Réunion de jeudi</div>` +
		`<div>Bonjour Claire,</div><div>Peux-tu confirmer la salle pour jeudi après-midi avec toute l'équipe ?</div><div>Marc</div>`
	r := Extract(context.Background(), Mail{HTML: html, Text: text}, MaxChars)
	if r.PlainDiffers {
		t.Errorf("la partie texte est celle du HTML : %q", r.Text)
	}
	if strings.Contains(r.Text, "Peux-tu confirmer") {
		t.Errorf("l'original est plié : %q", r.Text)
	}
}

func TestHTMLRepliesBetweenQuotes(t *testing.T) {
	cite := func(q string) string {
		return `<div class="moz-cite-prefix">Le 3 nov. 2026, Marc a écrit :</div><blockquote type="cite">` + q + `</blockquote>`
	}
	seven := strings.Repeat("ligne citée<br>", 7)
	scenario := []struct {
		name, html string
		has, lacks []string
		marks      int
	}{
		{"réponses entre deux courtes citations", `<p>Bonjour Marc,</p>` + cite("<p>Qui vient ?</p>") + `<p>Réponse un.</p>` + cite("<p>Et le repas ?</p>") + `<p>Réponse deux.</p>`,
			[]string{"Réponse un.", "Réponse deux.", "Qui vient ?"}, []string{"quoted reply"}, 0},
		{"citation longue, réponse, dernière citation", `<p>Bonjour Marc,</p>` + cite("<p>"+seven+"</p>") + `<p>Réponse un.</p>` + cite("<p>Dernière.</p>"),
			[]string{"Bonjour Marc,", "Réponse un."}, []string{"ligne citée", "Dernière."}, 2},
		{"une seule citation, à la fin", `<p>Bonjour Marc,</p>` + cite("<p>Avant</p>"),
			[]string{"Bonjour Marc,"}, []string{"Avant"}, 1},
		{"Gmail : réponses entre les lignes, dans le conteneur", `<div dir="ltr">Bonjour Marc,</div><div class="gmail_quote"><div class="gmail_attr">Le 3 nov. 2026, Marc a écrit :</div><blockquote class="gmail_quote">Qui vient ?</blockquote><div>Réponse un.</div><blockquote class="gmail_quote">Et le repas ?</blockquote><div>Réponse deux.</div></div>`,
			[]string{"Bonjour Marc,", "Réponse un.", "Réponse deux.", "Qui vient ?"}, []string{"quoted reply"}, 0},
		{"le pied d'une liste après la dernière citation", `<p>Je réponds en haut.</p>` + cite("<p>Question ?</p>") + `<hr><div>liste-exemple mailing list</div><div>liste-exemple@listes.exemple.org</div><div>https://listes.exemple.org/info/liste-exemple</div>`,
			[]string{"Je réponds en haut.", "liste-exemple mailing list"}, []string{"Question ?"}, 1},
		{"Zimbra : tout ce qui suit la règle est cité", `<p>Ok</p><hr id="zwchr"><div>De: x</div><div>Avant</div>`,
			[]string{"Ok"}, []string{"Avant"}, 1},
	}
	for _, c := range scenario {
		t.Run(c.name, func(t *testing.T) {
			r := Extract(context.Background(), Mail{HTML: c.html}, MaxChars)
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
			if n := strings.Count(r.Text, "[quoted reply,"); n != c.marks {
				t.Errorf("%d mentions, attendu %d : %q", n, c.marks, r.Text)
			}
		})
	}
}
