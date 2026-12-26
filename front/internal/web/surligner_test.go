// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/fluid-ng/modules/front/internal/lecture"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// In an HTML body, the words are marked in the text, a link's text included, never in an address
// or a title; the quote that holds one opens; its « Texte cité » is never marked.
func TestForReadingMarksSearch(t *testing.T) {
	propre := `<p>Votre <b>facture</b> du mois : <span title="la facture">s</span> <a href="https://x.exemple.fr/facture">voir la facture</a></p>` +
		`<div class="gmail_quote"><div class="gmail_attr">Le 3 nov., Compta a écrit :</div><blockquote>Ancienne facture</blockquote></div>`
	got := lecture.ForReading(context.Background(), propre, mail.HighlightOf("facture"), nil)
	for _, want := range []string{`<b><mark class="trouve">facture</mark></b>`, `href="https://x.exemple.fr/facture"`, `title="la facture"`,
		`voir la <mark class="trouve">facture</mark>`, `<details class="cite" open="">`, `Ancienne <mark class="trouve">facture</mark>`} {
		if !strings.Contains(got, want) {
			t.Errorf("manque %s dans %s", want, got)
		}
	}
	if n := strings.Count(got, "<mark"); n != 3 {
		t.Errorf("%d marques : %s", n, got)
	}
	if plain := lecture.ForReading(context.Background(), propre, mail.Highlight{}, nil); strings.Contains(plain, "<mark") || strings.Contains(plain, "open") {
		t.Errorf("sans recherche : %s", plain)
	}
	if got := lecture.ForReading(context.Background(), propre, mail.HighlightOf("texte"), nil); strings.Contains(got, "<mark") || strings.Contains(got, "open") {
		t.Errorf("« Texte cité » marqué : %s", got)
	}
	// Nothing found, nothing to fold: the body stays as it is.
	body := `<p>Bonjour</p>`
	if got := lecture.ForReading(context.Background(), body, mail.HighlightOf("facture"), nil); got != body {
		t.Errorf("corps changé : %s", got)
	}
}

// The text of the elements that are not shown, or not as text, is left alone, even if a policy
// let them through one day.
func TestMarkFoundSkipsRawText(t *testing.T) {
	for _, tag := range []string{"style", "script", "title", "textarea", "summary", "mark"} {
		// A paragraph first: the parser keeps what follows in the body, not in <head>.
		body := lecture.ParseBody("<p>x</p><" + tag + ">.facture{}</" + tag + "><p>facture</p>")
		if !lecture.MarkFound(body, mail.HighlightOf("facture")) {
			t.Fatalf("%s : rien de marqué", tag)
		}
		out, err := lecture.RenderChildren(body)
		if err != nil || strings.Count(out, "<mark") != strings.Count("<"+tag, "<mark")+1 || !strings.Contains(out, "<"+tag+">.facture{}</"+tag+">") {
			t.Errorf("%s : %s %v", tag, out, err)
		}
	}
}

// Over the hostile corpus, marking adds marks and opens quotes, and nothing else: without them,
// the body is the one read without a search.
func TestHostileCorpusSearch(t *testing.T) {
	raw, err := os.ReadFile("testdata/hostile-mail.txt")
	if err != nil {
		t.Fatal(err)
	}
	h := mail.HighlightOf("XSS Image src img script onerror alert javascript svg style x")
	marked := 0
	for _, line := range strings.Split(string(raw), "\n") {
		propre, _ := lecture.Clean(line, false)
		got := lecture.ForReading(context.Background(), propre, h, nil)
		marked += strings.Count(got, `<mark class="trouve">`)
		if a, b := withoutMarks(t, got), withoutMarks(t, lecture.ForReading(context.Background(), propre, mail.Highlight{}, nil)); a != b {
			t.Errorf("%q :\n  avec la recherche %s\n  sans            %s", line, a, b)
		}
	}
	if marked == 0 {
		t.Error("rien de marqué dans le corpus : l'essai ne prouve rien")
	}
}

// withoutMarks takes the search's marks and the opening of quotes out of a body, and writes it
// back the way forReading does.
func withoutMarks(t *testing.T, body string) string {
	t.Helper()
	root := lecture.ParseBody(body)
	if root == nil {
		return body
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		for e := n.FirstChild; e != nil; {
			next := e.NextSibling
			walk(e)
			if e.DataAtom == atom.Mark && lecture.Attr(e, "class") == lecture.ClassFound {
				for c := e.FirstChild; c != nil; {
					after := c.NextSibling
					e.RemoveChild(c)
					n.InsertBefore(c, e)
					c = after
				}
				n.RemoveChild(e)
			}
			if e.DataAtom == atom.Details {
				e.Attr = slices.DeleteFunc(e.Attr, func(a html.Attribute) bool { return a.Key == "open" })
			}
			e = next
		}
	}
	walk(root)
	out, err := lecture.RenderChildren(root)
	if err != nil {
		t.Fatal(err)
	}
	// Text cut in several nodes writes the same as whole.
	return out
}

// A plain text body: marked paragraph by paragraph, escaped; the quote that holds a word opens.
func TestMarkText(t *testing.T) {
	h := mail.HighlightOf("conviendrait")
	if got := markText(h, "<b>me conviendrait</b> & toi ?"); got != `&lt;b&gt;me <mark class="trouve">conviendrait</mark>&lt;/b&gt; &amp; toi ?` {
		t.Errorf("marqué : %s", got)
	}
	if got := markText(h, "<rien>"); got != "&lt;rien&gt;" {
		t.Errorf("sans mot : %s", got)
	}
}

// From a search, in the demo: the conversation's messages carry the query to their body, the HTML
// body marks its words, the plain text one too, and its quote opens.
func TestSearchMarksMessage(t *testing.T) {
	h := server(t)
	_, page := get(t, h, "/ng/d/2/m/7?r=assemblee+de%3Alettre", nil)
	if !strings.Contains(page, `/msg/7/corps?r=assemblee&#43;de%3Alettre"`) {
		t.Errorf("le corps ne reçoit pas la recherche : %s", page[strings.Index(page, "corps-html"):][:400])
	}
	if !strings.Contains(page, `/msg/7/corps?images=1&r=assemblee&#43;de%3Alettre"`) {
		i := max(0, strings.Index(page, "images=1")-80)
		t.Errorf("« Afficher les images » perd la recherche : %s", page[i:min(len(page), i+200)])
	}
	_, body := get(t, h, "/ng/d/2/m/7/msg/7/corps?r=assemblee+de%3Alettre", nil)
	if !strings.Contains(body, `<mark class="trouve">assemblée</mark>`) || strings.Count(body, "<mark") != 1 {
		t.Errorf("corps HTML : %s", body)
	}
	_, body = get(t, h, "/ng/d/2/m/7/msg/7/corps", nil)
	if strings.Contains(body, "<mark") {
		t.Error("marque sans recherche")
	}

	_, page = get(t, h, "/ng/d/2/m/3?r=conviendrait", nil)
	for _, want := range []string{`<details class="cite" open>`, `me <mark class="trouve">conviendrait</mark>, à partir`,
		`hx-get="/ng/d/2/m/3/msg/31?r=conviendrait"`} {
		if !strings.Contains(page, want) {
			t.Errorf("manque %s", want)
		}
	}
	_, frag := get(t, h, "/ng/d/2/m/3/msg/32?r=conviendrait", map[string]string{"HX-Request": "true"})
	if !strings.Contains(frag, `<mark class="trouve">conviendrait</mark>`) {
		t.Errorf("message déplié : %s", frag)
	}
	if _, page = get(t, h, "/ng/d/2/m/3", nil); strings.Contains(page, `class="trouve"`) || strings.Contains(page, `class="cite" open`) {
		t.Error("marque hors d'une recherche")
	}
}
