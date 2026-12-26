// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"html/template"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/lecture"
)

// A reply written under a quote, or between its parts, is not folded with it: the pane folds the last quote,
// and the long ones where they stand. The messages are invented, in the shapes the clients leave.
func TestFoldQuotedReplies(t *testing.T) {
	cite := func(q string) string {
		return `<div class="moz-cite-prefix">Le 3 nov. 2026, Marc a écrit :</div><blockquote type="cite">` + q + `</blockquote>`
	}
	seven := strings.Repeat("ligne citée<br>", 7)
	scenario := []struct {
		name, html string
		details    int      // <details> in the result
		inside     []string // words inside a <details>
		outside    []string // words outside any
		summaries  []string
	}{
		{"réponses entre deux courtes citations", `<p>Bonjour Marc,</p>` + cite("<p>Qui vient ?</p>") + `<p>Réponse un.</p>` + cite("<p>Et le repas ?</p>") + `<p>Réponse deux.</p>`,
			0, nil, []string{"Réponse un.", "Réponse deux.", "Qui vient ?", "Et le repas ?"}, nil},
		{"citation longue, réponse, dernière citation", `<p>Bonjour Marc,</p>` + cite("<p>"+seven+"</p>") + `<p>Réponse un.</p>` + cite("<p>Dernière.</p>"),
			2, []string{"ligne citée", "Dernière."}, []string{"Réponse un.", "Bonjour Marc,"}, []string{"8 lignes citées", "Texte cité"}},
		{"réponse sous la citation de Gmail", `<div>Intro</div><div class="gmail_quote"><div class="gmail_attr">Le 3 nov. 2026, Marc a écrit :</div><blockquote>Qui vient ?</blockquote></div><div>Réponse sous la citation.</div>`,
			0, nil, []string{"Intro", "Qui vient ?", "Réponse sous la citation."}, nil},
		{"la signature suit la dernière citation", `<p>Ok</p>` + cite("<p>Avant</p>") + `<div class="moz-signature">Claire</div>`,
			1, []string{"Avant", "Claire"}, []string{"Ok"}, []string{"Texte cité"}},
		{"le message de Zimbra se plie jusqu'au bout", `<p>Ok</p><blockquote><p>Court</p></blockquote><p>Réponse.</p><hr id="zwchr"><div>De: x</div><div>Avant</div>`,
			1, []string{"De: x", "Avant"}, []string{"Ok", "Réponse.", "Court"}, []string{"Texte cité"}},
		// Gmail écrit les réponses entre les lignes DANS son conteneur (N74)
		{"Gmail : réponses entre les lignes, dans le conteneur", `<div dir="ltr">Bonjour Marc,</div><div class="gmail_quote"><div class="gmail_attr">Le 3 nov. 2026, Marc a écrit :</div><blockquote class="gmail_quote">Qui vient ?</blockquote><div>Réponse un.</div><blockquote class="gmail_quote">Et le repas ?</blockquote><div>Réponse deux.</div></div>`,
			0, nil, []string{"Bonjour Marc,", "Qui vient ?", "Réponse un.", "Et le repas ?", "Réponse deux."}, nil},
		{"Gmail : une longue citation avant la réponse se plie sur place", `<div dir="ltr">Bonjour Marc,</div><div class="gmail_quote"><div class="gmail_attr">Le 3 nov. 2026, Marc a écrit :</div><blockquote class="gmail_quote">` + seven + `</blockquote><div>Réponse un.</div></div>`,
			1, []string{"ligne citée"}, []string{"Bonjour Marc,", "Réponse un."}, []string{"8 lignes citées"}},
		{"Gmail : la réponse en haut, la citation en bas, comme avant", `<div dir="ltr">Ok.</div><div class="gmail_quote"><div class="gmail_attr">Le 3 nov. 2026, Marc a écrit :</div><blockquote class="gmail_quote">Avant</blockquote></div>`,
			1, []string{"Avant"}, []string{"Ok."}, []string{"Texte cité"}},
		// Le pied d'une liste de diffusion, après la dernière citation : atténué, hors du pli
		{"le pied d'une liste après la dernière citation", `<p>Je réponds en haut.</p>` + cite("<p>Question ?</p>") + `<hr><div>liste-exemple mailing list</div><div>liste-exemple@listes.exemple.org</div><div><a href="https://listes.exemple.org/info/liste-exemple">Page de la liste</a></div>`,
			1, []string{"Question ?"}, []string{"Je réponds en haut.", "liste-exemple mailing list", "liste-exemple@listes.exemple.org"}, []string{"Texte cité"}},
		{"le pied d'une liste dans un seul bloc", `<p>Je réponds en haut.</p>` + cite("<p>Question ?</p>") + `<pre>_______________________________________________
liste-exemple mailing list
liste-exemple@listes.exemple.org
https://listes.exemple.org/info/liste-exemple</pre>`,
			1, []string{"Question ?"}, []string{"Je réponds en haut.", "liste-exemple mailing list"}, []string{"Texte cité"}},
		{"une règle et une phrase avec une adresse ne sont pas un pied", `<p>Ok.</p>` + cite("<p>Question ?</p>") + `<hr><p>Écris à paul@exemple.fr pour t'inscrire.</p>`,
			0, nil, []string{"Question ?", "Écris à paul@exemple.fr"}, nil},
		{"Outlook : tout ce qui suit l'en-tête est cité", `<div>Ma réponse</div><div id="divRplyFwdMsg">De : x</div><div>Avant</div><div>Encore</div>`,
			1, []string{"De : x", "Avant", "Encore"}, []string{"Ma réponse"}, []string{"Texte cité"}},
	}
	for _, c := range scenario {
		t.Run(c.name, func(t *testing.T) {
			got := foldQuoted(inFrench(), c.html)
			if n := strings.Count(got, "<details"); n != c.details {
				t.Fatalf("%d <details>, attendu %d : %s", n, c.details, got)
			}
			// The text outside any <details>, and the text inside them.
			outside, inside := got, ""
			for {
				a := strings.Index(outside, "<details")
				if a < 0 {
					break
				}
				b := strings.Index(outside, "</details>")
				if b < a {
					t.Fatalf("details mal fermé : %s", got)
				}
				inside += outside[a : b+len("</details>")]
				outside = outside[:a] + outside[b+len("</details>"):]
			}
			for _, w := range c.inside {
				if !strings.Contains(inside, w) {
					t.Errorf("%q doit être plié : %s", w, got)
				}
			}
			for _, w := range c.outside {
				if !strings.Contains(outside, w) {
					t.Errorf("%q doit rester visible : %s", w, got)
				}
			}
			if strings.Contains(c.name, "pied") && strings.Contains(c.name, "liste") && !strings.Contains(c.name, "ne sont pas") && !strings.Contains(got, `<div class="pied-texte">`) {
				t.Errorf("le pied doit être dans un bloc atténué : %s", got)
			}
			for _, w := range c.summaries {
				if !strings.Contains(got, "<summary>"+w+"</summary>") {
					t.Errorf("résumé %q absent : %s", w, got)
				}
			}
		})
	}
}

// The foot of a list is muted in the document of the pane, which has no style sheet but its own (N75): the rule is in the
// template, and the foot sits in it, outside the fold.
func TestFootIsMutedInThePane(t *testing.T) {
	body := `<p>Je réponds en haut.</p><div class="moz-cite-prefix">Le 3 nov. 2026, Marc a écrit :</div><blockquote type="cite">Question ?</blockquote>` +
		`<hr><div>liste-exemple mailing list</div><div>liste-exemple@listes.exemple.org</div><div>https://listes.exemple.org/info/liste-exemple</div>`
	var out strings.Builder
	if err := lecture.PaneTemplate().Execute(&out, lecture.BodyView{HTML: template.HTML(foldQuoted(inFrench(), body))}); err != nil {
		t.Fatal(err)
	}
	page := out.String()
	rule, foot := strings.Index(page, "div.pied-texte {"), strings.Index(page, `<div class="pied-texte">`)
	end := strings.Index(page, "</style>\n<style>")
	if rule < 0 || end < 0 || rule > end {
		t.Fatalf("la règle .pied-texte manque dans le style du gabarit : %d %d", rule, end)
	}
	if foot < 0 || foot < strings.Index(page, "</details>") || !strings.Contains(page[foot:], "liste-exemple mailing list") {
		t.Errorf("le pied n'est pas hors du pli : %s", page[strings.Index(page, "<body>"):])
	}
	if !strings.Contains(page[rule:end], "opacity") {
		t.Error("le pied n'est pas atténué")
	}
}

// The « a écrit : » line of a quote outside any client's mark goes into the fold with it, whatever the space before
// the colon (r1): the no-break space, the narrow no-break space and the thin space of French typography.
func TestFoldQuotedAttributionSpaces(t *testing.T) {
	for name, space := range map[string]string{"espace": " ", "insécable": "\u00a0", "fine insécable": "\u202f", "fine": "\u2009"} {
		t.Run(name, func(t *testing.T) {
			got := foldQuoted(inFrench(), `<div>Ma réponse</div><div>Le 3 nov. 2026 à 10:00, Marc a écrit`+space+`:</div><blockquote>Avant</blockquote>`)
			before, inside, ok := strings.Cut(got, "<details")
			if !ok || !strings.Contains(before, "Ma réponse") || strings.Contains(before, "a écrit") || !strings.Contains(inside, "a écrit") {
				t.Errorf("la ligne d'attribution doit passer dans le pli : %s", got)
			}
		})
	}
}
