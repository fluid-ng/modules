// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// Every page stacks its cards in one column. No template asks for the former grid of cards, whatever classes stand
// beside it, and the stylesheet sets several columns only for the frame, a pair of fields and a list of details.
func TestOneColumn(t *testing.T) {
	names, err := fs.Glob(templatesFS, "templates/*.html")
	if err != nil || len(names) == 0 {
		t.Fatalf("gabarits : %v, %d trouvés", err, len(names))
	}
	classAttr := regexp.MustCompile(`class="([^"]*)"`)
	for _, name := range names {
		b, err := templatesFS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range classAttr.FindAllStringSubmatch(string(b), -1) {
			for _, c := range strings.Fields(m[1]) {
				if c == "grille" {
					t.Errorf("%s : la grille de cartes revient (%s)", name, m[0])
				}
			}
		}
	}

	css, err := staticFS.ReadFile("static/console.css")
	if err != nil {
		t.Fatal(err)
	}
	src := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(css), "")
	allowed := map[string]bool{".app": true, ".ligne": true, "dl.infos": true}
	seen := map[string]bool{}
	// A rule without a nested block: its selector, then its declarations. Rules inside @media match the same way.
	for _, m := range regexp.MustCompile(`([^{}]*)\{([^{}]*)\}`).FindAllStringSubmatch(src, -1) {
		sel := strings.TrimSpace(m[1])
		for _, decl := range strings.Split(m[2], ";") {
			prop, _, ok := strings.Cut(decl, ":")
			if !ok {
				continue
			}
			switch strings.TrimSpace(prop) {
			case "grid-template-columns":
				if !allowed[sel] {
					t.Errorf("console.css : « %s » se met en colonnes", sel)
				}
				seen[sel] = true
			case "grid-template", "grid", "columns", "column-count":
				t.Errorf("console.css : « %s » se met en colonnes par %s", sel, strings.TrimSpace(prop))
			}
		}
	}
	// The allowed rules are read somewhere, in the sheet or under @media: proof that the sheet was parsed.
	for sel := range allowed {
		if !seen[sel] {
			t.Errorf("console.css : aucune règle de « %s » en colonnes n'a été lue", sel)
		}
	}
}

// cardsOf reads a rendered page: no element of class grille, and every element of class carte inside one of class
// pile. It gives the ids of the cards, and their number.
func cardsOf(t *testing.T, who, body string) (map[string]bool, int) {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		t.Fatalf("%s : %v", who, err)
	}
	classes := func(n *html.Node) []string {
		for _, a := range n.Attr {
			if a.Key == "class" {
				return strings.Fields(a.Val)
			}
		}
		return nil
	}
	ids, count := map[string]bool{}, 0
	var walk func(n *html.Node, inPile bool)
	walk = func(n *html.Node, inPile bool) {
		if n.Type == html.ElementNode {
			cs := classes(n)
			if slices.Contains(cs, "grille") {
				t.Errorf("%s : un élément de classe grille (%s)", who, n.Data)
			}
			if slices.Contains(cs, "carte") {
				count++
				id := ""
				for _, a := range n.Attr {
					if a.Key == "id" {
						id = a.Val
					}
				}
				if id != "" {
					ids[id] = true
				}
				if !inPile {
					t.Errorf("%s : la carte « %s » n'est dans aucune pile", who, id)
				}
			}
			inPile = inPile || slices.Contains(cs, "pile")
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, inPile)
		}
	}
	walk(doc, false)
	return ids, count
}

// The sheet of a delegated administrator, as the server renders it, stands in one column: its own cards, the
// domains, the classes and what is out of its reach, are there, each in a pile, and no grid. The sheet of a global
// administrator follows the same rules without those three cards: the proof that the first was a delegate's.
func TestDelegateSheetOneColumn(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	who := "louis.moreau@exemple.test"
	h.delegateWith(who, []string{"default", "direction"}, "2048", "filiale.test")

	res, body := h.get("/ngadmin/administrateurs/" + who)
	if res.StatusCode != 200 || !strings.Contains(body, "admin délégué") {
		t.Fatalf("la fiche du délégué : %d\n%s", res.StatusCode, body)
	}
	own := []string{"domaines", "classes", "hors-de-portee"}
	ids, n := cardsOf(t, "délégué", body)
	for _, id := range own {
		if !ids[id] {
			t.Errorf("délégué : la carte « %s » manque", id)
		}
	}

	res, body = h.get("/ngadmin/administrateurs/admin@exemple.test")
	if res.StatusCode != 200 || !strings.Contains(body, "admin global") {
		t.Fatalf("la fiche du global : %d\n%s", res.StatusCode, body)
	}
	gids, gn := cardsOf(t, "global", body)
	for _, id := range own {
		if gids[id] {
			t.Errorf("global : la carte « %s » est là", id)
		}
	}
	t.Logf("cartes : %d pour le délégué, %d pour le global", n, gn)
	if gn == 0 || n != gn+len(own) {
		t.Errorf("cartes : %d pour le délégué, %d pour le global ; attendu %d de plus", n, gn, len(own))
	}
}
