// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// A search saved from its results: it appears in the column, opens under its name, is renamed and
// removed there. These routes act on searches only: a folder's identifier is refused.
func TestSavedSearchesInTheColumn(t *testing.T) {
	account, h := serverAccount(t)
	csrf := map[string]string{cookieCSRF: tokenTest}
	headers := map[string]string{"X-CSRF-Token": tokenTest}

	_, body := get(t, h, "/ng/recherche?q=de:compta", nil)
	if !strings.Contains(body, `action="/ng/recherches"`) || strings.Contains(body, `id="section-recherches"`) {
		t.Fatal("une recherche s'enregistre depuis ses résultats, et la colonne n'en a pas encore")
	}
	res, _ := submit(t, h, http.MethodPost, "/ng/recherches", csrf, url.Values{"nom": {"Factures"}, "q": {"de:compta"}}, headers)
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/ng/recherche?q=de%3Acompta&s=") {
		t.Fatalf("enregistrement : %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	saved, _ := account.SavedSearches(t.Context())
	if len(saved) != 1 || saved[0].Name != "Factures" {
		t.Fatalf("recherches : %+v", saved)
	}
	id := saved[0].ID

	_, body = get(t, h, res.Header.Get("Location"), nil)
	for _, want := range []string{`<h1 title="Factures">Factures</h1>`, `id="section-recherches"`, `aria-current="page"`,
		`action="/ng/recherches/` + id + `/renommer"`, "Comptabilité"} {
		if !strings.Contains(body, want) {
			t.Errorf("la recherche ouverte n'a pas %s", want)
		}
	}
	if _, body = get(t, h, "/ng/d/2", nil); !strings.Contains(body, `href="/ng/recherche?q=de%3Acompta&s=`+id+`"`) {
		t.Error("la colonne d'un dossier montre la recherche")
	}

	// Another name, then one already taken: a folder of the root counts.
	res, _ = submit(t, h, http.MethodPost, "/ng/recherches/"+id+"/renommer", csrf, url.Values{"nom": {"Compta"}, "q": {"de:compta"}}, headers)
	if saved, _ = account.SavedSearches(t.Context()); res.StatusCode != http.StatusSeeOther || saved[0].Name != "Compta" {
		t.Errorf("renommer : %d %+v", res.StatusCode, saved)
	}
	htmx := map[string]string{"X-CSRF-Token": tokenTest, "HX-Request": "true"}
	if res, body = submit(t, h, http.MethodPost, "/ng/recherches/"+id+"/renommer", csrf, url.Values{"nom": {"Projets"}}, htmx); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "porte déjà ce nom") {
		t.Errorf("nom d'un dossier : %d %s", res.StatusCode, body)
	}
	if res, _ = submit(t, h, http.MethodPost, "/ng/recherches", csrf, url.Values{"nom": {"a/b"}, "q": {"x"}}, htmx); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("nom avec / : %d", res.StatusCode)
	}
	if res, _ = submit(t, h, http.MethodPost, "/ng/recherches/257/renommer", csrf, url.Values{"nom": {"Autre"}}, headers); res.StatusCode != http.StatusNotFound {
		t.Errorf("un dossier renommé par la route des recherches : %d", res.StatusCode)
	}

	res, _ = submit(t, h, http.MethodPost, "/ng/recherches/"+id+"/supprimer", csrf, nil, htmx)
	if saved, _ = account.SavedSearches(t.Context()); res.Header.Get("HX-Redirect") != "/ng/" || len(saved) != 0 {
		t.Errorf("supprimer : %v %+v", res.Header, saved)
	}
}
