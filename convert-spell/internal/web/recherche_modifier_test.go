// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// savedNamed gives the saved search of that name.
func savedNamed(t *testing.T, s *demo.Store, name string) mail.SavedSearch {
	t.Helper()
	l, err := s.SavedSearches(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(l, func(x mail.SavedSearch) bool { return x.Name == name })
	if i < 0 {
		t.Fatalf("pas de recherche %q : %+v", name, l)
	}
	return l[i]
}

// A saved search changes its query and its place, as Classic's properties and move of a search:
// under another search or at the top, never under itself or what it holds; the column shows the tree.
func TestSavedSearchModifyAndMove(t *testing.T) {
	s, h := serverAccount(t)
	for _, c := range [][2]string{{"Banque", "de:banque"}, {"Avoirs", "avoir"}} {
		if res, _ := sendScript(t, h, "/ng/recherches", "/ng/recherche", url.Values{"nom": {c[0]}, "q": {c[1]}}); res.Header.Get("HX-Redirect") == "" {
			t.Fatalf("enregistrer %s : %d", c[0], res.StatusCode)
		}
	}
	bank, credit := savedNamed(t, s, "Banque"), savedNamed(t, s, "Avoirs")
	page := func(x mail.SavedSearch) string {
		_, body := get(t, h, "/ng/recherche?q="+url.QueryEscape(x.Query)+"&s="+x.ID, nil)
		return body
	}
	body := page(credit)
	if !strings.Contains(body, `<input id="recherche-requete" name="requete" value="avoir" required maxlength="2000"`) || !strings.Contains(body, `<option value="`+bank.ID+`">Sous « Banque »</option>`) ||
		strings.Contains(body, `value="racine"`) || strings.Contains(body, `<option value="`+credit.ID+`">`) {
		t.Errorf("la barre d'Avoirs : %.3000s", body)
	}
	// A new query: the same search, the page on it.
	res, _ := sendScript(t, h, "/ng/recherches/"+credit.ID+"/requete", "/ng/recherche", url.Values{"requete": {"avoir est:nonlu"}})
	if res.Header.Get("HX-Redirect") != "/ng/recherche?q="+url.QueryEscape("avoir est:nonlu")+"&s="+credit.ID || savedNamed(t, s, "Avoirs").Query != "avoir est:nonlu" {
		t.Errorf("requête : %d %v %+v", res.StatusCode, res.Header, savedNamed(t, s, "Avoirs"))
	}
	for _, q := range []string{"", "   "} {
		if res, _ := sendScript(t, h, "/ng/recherches/"+credit.ID+"/requete", "/ng/recherche", url.Values{"requete": {q}}); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("requête vide : %d", res.StatusCode)
		}
	}
	if res, _ := sendScript(t, h, "/ng/recherches/"+credit.ID+"/requete", "/ng/recherche", url.Values{"requete": {strings.Repeat("a", maxQuery+1)}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("requête démesurée : %d", res.StatusCode)
	}
	if res, _ := sendScript(t, h, "/ng/recherches/inconnue/requete", "/ng/recherche", url.Values{"requete": {"x"}}); res.StatusCode != http.StatusNotFound {
		t.Errorf("recherche inconnue : %d", res.StatusCode)
	}
	// Under Banque: the column shows it so.
	if res, _ := sendScript(t, h, "/ng/recherches/"+credit.ID+"/deplacer", "/ng/recherche", url.Values{"vers": {bank.ID}}); res.Header.Get("HX-Redirect") == "" || savedNamed(t, s, "Avoirs").Parent != bank.ID {
		t.Errorf("sous Banque : %d %+v", res.StatusCode, savedNamed(t, s, "Avoirs"))
	}
	credit = savedNamed(t, s, "Avoirs")
	body = page(credit)
	if i, j := strings.Index(body, `nav prof-0" href="/ng/recherche?q=de%3Abanque&s=`+bank.ID+`"`), strings.Index(body, `nav prof-1 on" href="/ng/recherche?q=`); i < 0 || j < i {
		t.Errorf("l'arbre : %d %d", i, j)
	}
	if !strings.Contains(body, `<option value="racine">En haut des recherches</option>`) || strings.Contains(body, `<option value="`+bank.ID+`">`) {
		t.Error("sous Banque : en haut, plus sous Banque")
	}
	// Never under itself, what it holds, where it is, nor a search that does not exist.
	for _, c := range [][2]string{{bank.ID, credit.ID}, {credit.ID, credit.ID}, {credit.ID, bank.ID}, {credit.ID, "999"}, {bank.ID, "racine"}} {
		if res, _ := sendScript(t, h, "/ng/recherches/"+c[0]+"/deplacer", "/ng/recherche", url.Values{"vers": {c[1]}}); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%s vers %s : %d", c[0], c[1], res.StatusCode)
		}
	}
	if savedNamed(t, s, "Banque").Parent != "" || savedNamed(t, s, "Avoirs").Parent != bank.ID {
		t.Error("refusés : rien n'a bougé")
	}
	if res, _ := sendScript(t, h, "/ng/recherches/"+credit.ID+"/deplacer", "/ng/recherche", url.Values{"vers": {"racine"}}); res.Header.Get("HX-Redirect") == "" || savedNamed(t, s, "Avoirs").Parent != "" {
		t.Errorf("en haut : %d", res.StatusCode)
	}
	// Back at the top, Avoirs takes Banque under it.
	if _, body := get(t, h, "/ng/recherche?q=de:banque&s="+bank.ID, nil); !strings.Contains(body, `<option value="`+credit.ID+`">Sous « Avoirs »</option>`) {
		t.Error("Banque peut aller sous Avoirs")
	}
}
