// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"html"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// queryOf is the query a filter's link leads to.
func queryOf(t *testing.T, link string) string {
	t.Helper()
	if link == "/ng/" {
		return "∅"
	}
	u, err := url.Parse(link)
	if err != nil || u.Path != "/ng/recherche" {
		t.Fatalf("lien %q", link)
	}
	return u.Query().Get("q")
}

func menuNamed(v *SearchFiltersView, name string) FilterMenu {
	for _, m := range v.Menus {
		if m.Name == name {
			return m
		}
	}
	return FilterMenu{}
}

func choiceNamed(m FilterMenu, label string) FilterLink {
	for _, c := range m.Choices {
		if c.Label == label {
			return c
		}
	}
	return FilterLink{}
}

// The switches add their term, or take it away with its opposite; a menu's choice replaces the one
// before it, typed or chosen, and the rest of the query stays as it was.
func TestSearchFilters(t *testing.T) {
	s := &Server{prefix: "/ng"}
	now := time.Date(2026, 11, 9, 10, 0, 0, 0, time.UTC)
	folders := []mail.Folder{{ID: "2", Name: "Boîte de réception"}, {ID: "257", Name: "Projets / Alpha"}, {ID: "abcd-ef01:12", Name: "Partagé", Share: true},
		{ID: "flag", Name: "Suivis"}, {ID: "7", Name: "Contacts", View: "contact"}, {ID: "t-1", Name: "Mes projets", IsTag: true}, {ID: "t-2", Name: "RH", IsTag: true}}

	v := s.searchFilters(french, `facture objet:"comité de direction" est:lu taille:>3Mo`, folders, now)
	toggles := map[string]FilterLink{}
	for _, f := range v.Toggles {
		toggles[f.Label] = f
	}
	if f := toggles["Non lus"]; f.On || queryOf(t, f.Link) != `facture objet:"comité de direction" taille:>3Mo est:nonlu` {
		t.Errorf("non lus : %+v", f)
	}
	if f := toggles["Pièce jointe"]; f.On || queryOf(t, f.Link) != `facture objet:"comité de direction" est:lu taille:>3Mo a:pj` {
		t.Errorf("pièce jointe : %+v", f)
	}
	size := menuNamed(v, "Taille")
	if size.Current != "taille:>3Mo" || queryOf(t, size.Clear) != `facture objet:"comité de direction" est:lu` || size.ClearLabel != "Toutes les tailles" {
		t.Errorf("taille tapée : %+v", size)
	}
	if c := choiceNamed(size, "Plus de 10 Mo"); c.On || queryOf(t, c.Link) != `facture objet:"comité de direction" est:lu taille:>10Mo` {
		t.Errorf("plus de 10 Mo : %+v", c)
	}

	// Chosen, then the switch on in Zimbra's words, then a label with a space.
	v = s.searchFilters(french, "has:attachment pj:PDF IS:REPLIED étiquette:RH -inid:257", folders, now)
	for _, f := range v.Toggles {
		if f.On != (f.Label == "Pièce jointe") {
			t.Errorf("%s : %v", f.Label, f.On)
		}
	}
	if f := v.Toggles[2]; queryOf(t, f.Link) != "pj:PDF IS:REPLIED étiquette:RH -inid:257" {
		t.Errorf("pièce jointe retirée : %q", queryOf(t, f.Link))
	}
	kind := menuNamed(v, "Type")
	if kind.Current != "PDF" || !choiceNamed(kind, "PDF").On || choiceNamed(kind, "Word").On ||
		queryOf(t, choiceNamed(kind, "Word").Link) != "has:attachment IS:REPLIED étiquette:RH -inid:257 pj:word" {
		t.Errorf("type : %+v", kind)
	}
	if state := menuNamed(v, "État"); state.Current != "Répondu" || queryOf(t, choiceNamed(state, "Transféré").Link) != "has:attachment pj:PDF étiquette:RH -inid:257 est:transfere" {
		t.Errorf("état : %+v", state)
	}
	folder := menuNamed(v, "Dossier")
	var offered []string
	for _, c := range folder.Choices {
		offered = append(offered, c.Label+"="+queryOf(t, c.Link))
	}
	if folder.Current != "-inid:257" || !slices.Equal(offered, []string{
		"Boîte de réception=has:attachment pj:PDF IS:REPLIED étiquette:RH inid:2",
		"Projets / Alpha=has:attachment pj:PDF IS:REPLIED étiquette:RH inid:257",
		"Partagé=has:attachment pj:PDF IS:REPLIED étiquette:RH inid:abcd-ef01:12"}) {
		t.Errorf("dossiers : %s %q", folder.Current, offered)
	}
	tags := menuNamed(v, "Étiquette")
	if tags.Current != "RH" || queryOf(t, choiceNamed(tags, "Mes projets").Link) != `has:attachment pj:PDF IS:REPLIED -inid:257 étiquette:"Mes projets"` {
		t.Errorf("étiquettes : %+v", tags)
	}

	// The dates count back from now; the last filter taken away leads back to the box.
	v = s.searchFilters(french, "après:01/01/2020", nil, now)
	date := menuNamed(v, "Date")
	if date.Current != "après:01/01/2020" || queryOf(t, choiceNamed(date, "7 derniers jours").Link) != "après:02/11/2026" ||
		queryOf(t, choiceNamed(date, "Plus d’un an").Link) != "avant:09/11/2025" || queryOf(t, date.Clear) != "∅" {
		t.Errorf("dates : %+v", date)
	}
	if menuNamed(v, "Dossier").Name != "" || menuNamed(v, "Étiquette").Name != "" {
		t.Error("menus sans dossier ni étiquette")
	}
	if f := s.searchFilters(french, "est:nonlu", nil, now).Toggles[0]; !f.On || queryOf(t, f.Link) != "∅" {
		t.Errorf("seul filtre retiré : %+v", f)
	}
	// In capitals, it is on; excluded, it is off, and switching it on takes the exclusion away.
	v = s.searchFilters(french, "EST:NONLU -a:pj facture", nil, now)
	if f := v.Toggles[0]; !f.On || queryOf(t, f.Link) != "-a:pj facture" {
		t.Errorf("en capitales : %+v", f)
	}
	if f := v.Toggles[2]; f.On || queryOf(t, f.Link) != "EST:NONLU facture a:pj" {
		t.Errorf("exclue : %+v", f)
	}
}

func TestSearchWords(t *testing.T) {
	for q, want := range map[string][]string{
		`a  b`:                     {"a", "b"},
		`objet:"un deux" trois`:    {`objet:"un deux"`, "trois"},
		`"phrase entière"`:         {`"phrase entière"`},
		"\tx\n":                    {"x"},
		`étiquette:"ouvert jamais`: {`étiquette:"ouvert jamais`},
		``:                         nil,
		`objet:"a \" b" c`:         {`objet:"a \" b"`, "c"},
		`dossier:"C:\\" x`:         {`dossier:"C:\\"`, "x"},
		`a\ b`:                     {`a\`, "b"},
	} {
		if got := mail.QueryWords(q); !slices.Equal(got, want) {
			t.Errorf("%q : %q", q, got)
		}
	}
	for v, want := range map[string]string{"RH": "RH", "Mes projets": `"Mes projets"`, `dit "oui"`: `"dit \"oui\""`, "a(b)": `"a(b)"`,
		`C:\dossier`: `"C:\\dossier"`, `fin\`: `"fin\\"`, `a \" b`: `"a \\\" b"`} {
		if got := quoteTerm(v); got != want {
			t.Errorf("%q : %s", v, got)
		}
		// What quoteTerm writes, the cut reads back as one word.
		if got := mail.QueryWords("objet:" + quoteTerm(v) + " x"); len(got) != 2 || got[0] != "objet:"+quoteTerm(v) {
			t.Errorf("%q : %q", v, got)
		}
	}
}

var filterChip = regexp.MustCompile(`<a class="chip( on)?" href="([^"]+)"`)

// The results of a search carry the bar, its links in the page; a folder's list does not.
func TestSearchFiltersShown(t *testing.T) {
	h := server(t)
	_, body := get(t, h, "/ng/recherche?q="+url.QueryEscape("a:pj pj:pdf"), nil)
	bar := body[strings.Index(body, `<nav class="filtres-recherche"`):]
	bar = bar[:strings.Index(bar, "</nav>")]
	var links []string
	for _, m := range filterChip.FindAllStringSubmatch(bar, -1) {
		links = append(links, m[1]+" "+html.UnescapeString(m[2]))
	}
	if !slices.Equal(links, []string{" /ng/recherche?q=a%3Apj+pj%3Apdf+est%3Anonlu", " /ng/recherche?q=a%3Apj+pj%3Apdf+est%3Asuivi", " on /ng/recherche?q=pj%3Apdf"}) {
		t.Errorf("bascules : %q", links)
	}
	if !strings.Contains(bar, `<summary class="chip on">Type : PDF`) || !strings.Contains(bar, `<a href="/ng/recherche?q=a%3Apj">Tous les types</a>`) ||
		!strings.Contains(bar, `data-menu-filtre`) || !strings.Contains(bar, ">Projets<") || !strings.Contains(bar, ">Finance<") {
		t.Errorf("menus : %s", bar)
	}
	if !strings.Contains(body, "Facture d’octobre à valider") || strings.Contains(body, "Contrat de prestation") {
		t.Error("résultats")
	}
	if _, body := get(t, h, "/ng/d/2", nil); strings.Contains(body, "filtres-recherche") {
		t.Error("barre dans un dossier")
	}
	if _, body := get(t, h, "/ng/recherche", nil); strings.Contains(body, "filtres-recherche") {
		t.Error("barre sans requête")
	}
}

// In English the bar speaks Zimbra's words, and a query typed in French still marks its choice.
func TestSearchFiltersInEnglish(t *testing.T) {
	s := &Server{prefix: "/ng"}
	now := time.Date(2026, 11, 9, 10, 0, 0, 0, time.UTC)
	folders := []mail.Folder{{ID: "t-2", Name: "RH", IsTag: true}}
	v := s.searchFilters(english, "invoice pj:pdf", folders, now)
	toggles := map[string]FilterLink{}
	for _, f := range v.Toggles {
		toggles[f.Label] = f
	}
	if f := toggles["Unread"]; f.On || queryOf(t, f.Link) != "invoice pj:pdf is:unread" {
		t.Errorf("unread: %+v", f)
	}
	kind := menuNamed(v, "Type")
	if c := choiceNamed(kind, "PDF"); !c.On || kind.ClearLabel != "All types" {
		t.Errorf("a kind typed in French is marked: %+v %q", c, kind.ClearLabel)
	}
	if c := choiceNamed(kind, "Video"); queryOf(t, c.Link) != "invoice attachment:video" {
		t.Errorf("video: %+v", c)
	}
	if c := choiceNamed(menuNamed(v, "Size"), "Over 1 MB"); queryOf(t, c.Link) != "invoice pj:pdf size:>1MB" {
		t.Errorf("size: %+v", c)
	}
	if c := choiceNamed(menuNamed(v, "Date"), "Today"); queryOf(t, c.Link) != "invoice pj:pdf after:2026-11-09" {
		t.Errorf("date: %+v", c)
	}
	if c := choiceNamed(menuNamed(v, "Label"), "RH"); queryOf(t, c.Link) != "invoice pj:pdf tag:RH" {
		t.Errorf("label: %+v", c)
	}
}

// A source that searches its account alone (the core's) does not offer the folder of a share to narrow a search, nor to refine one in the
// palette: the answer would be empty.
func TestAShareFolderDoesNotNarrowTheSearchOfAnAccountAlone(t *testing.T) {
	now := time.Date(2026, 11, 9, 10, 0, 0, 0, time.UTC)
	folders := []mail.Folder{{ID: "2", Name: "Boîte de réception"}, {ID: "abcd-ef01:12", Name: "Partagé", Share: true}}
	names := func(s *Server) []string {
		var out []string
		for _, c := range menuNamed(s.searchFilters(french, "facture", folders, now), "Dossier").Choices {
			out = append(out, c.Label)
		}
		return out
	}
	if got := names(&Server{prefix: "/ng"}); !slices.Equal(got, []string{"Boîte de réception", "Partagé"}) {
		t.Errorf("a source that searches the shares: %q", got)
	}
	if got := names(&Server{prefix: "/ng", noAway: menuCore{}}); !slices.Equal(got, []string{"Boîte de réception"}) {
		t.Errorf("a source that searches its account alone: %q", got)
	}
}

// ⇥ on a folder of the palette writes what narrows the search to it: its identifier, a label's name, the state of the followed (which is
// no folder), nothing for a book or a calendar, nor for a share's folder when the source searches its account alone.
func TestWhatTabWritesOnAFolderOfThePalette(t *testing.T) {
	const uuid = "82294651-7bb1-4501-831e-c0dfa80760ef"
	folders := map[string]mail.Folder{
		"inbox": {ID: "2"}, "personal": {ID: uuid}, "share": {ID: "abcd-ef01:12", Share: true}, "followed": {ID: "flag"},
		"label": {ID: "t-1", Name: "RH", IsTag: true}, "book": {ID: "7", View: "contact"}, "other": {ID: "x y"},
	}
	for name, withShares := range map[string]*Server{"a source that searches the shares": {prefix: "/ng"}, "the core": {prefix: "/ng", noAway: menuCore{}}} {
		want := map[string]string{"inbox": "inid:2 ", "personal": "inid:" + uuid + " ", "share": "inid:abcd-ef01:12 ", "followed": "est:suivi ",
			"label": "étiquette:RH ", "book": "", "other": ""}
		if withShares.noAway != nil {
			want["share"] = ""
		}
		for k, d := range folders {
			if got := withShares.folderRefine(d); got != want[k] {
				t.Errorf("%s, %s: %q, want %q", name, k, got, want[k])
			}
		}
	}
}

// A label with a space is one term of the search, between quotes: « Mon projet » is not « Mon » and a word.
func TestTabOnALabelWithASpaceQuotesIt(t *testing.T) {
	s := &Server{prefix: "/ng"}
	if got := s.folderRefine(mail.Folder{ID: "t-2", Name: "Mon projet", IsTag: true}); got != `étiquette:"Mon projet" ` {
		t.Errorf("%q", got)
	}
}
