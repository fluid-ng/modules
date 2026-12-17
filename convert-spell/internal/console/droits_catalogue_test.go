// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// getHX asks a page as htmx does.
func (h *harness) getHX(path string) (*http.Response, string) {
	h.t.Helper()
	req, err := http.NewRequest(http.MethodGet, h.srv.URL+path, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("HX-Request", "true")
	res, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	return res, string(b)
}

// No name to type any more: past the usual rights, the second list holds the rights the server
// declares for the target, each with its description. A right on one attribute is in neither list,
// and the table still says it in words.
func TestRightCatalogInForm(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	_, body := h.get("/ngadmin/domaines/exemple.test/droits")
	for _, want := range []string{
		`<select name="droit_autre" size="8">`,
		`<option value="createAlias">createAlias — Créer des alias dans le domaine</option>`,
		`<option value="setAccountPassword">setAccountPassword — Changer le mot de passe d&#39;un compte</option>`,
		`Autre droit, dans la liste du serveur ci-dessous`,
		`Changer l&#39;état des comptes<br><code class="sous">set.account.zimbraAccountStatus</code>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("domaine : %s absent", want)
		}
	}
	for _, not := range []string{`type="text" name="droit_autre"`, `<option value="set.account.`, `value="assignCos"`} {
		if strings.Contains(body, not) {
			t.Errorf("domaine : %s ne devrait pas y être", not)
		}
	}
	_, body = h.get("/ngadmin/cos/default/droits")
	if !strings.Contains(body, `<option value="assignCos">assignCos — `) || strings.Contains(body, `value="createAlias"`) {
		t.Error("classe : la liste du serveur pour une classe")
	}
	// A delegated administrator has no form, and the console does not read the catalogue for him.
	h2 := newHarness(t)
	h2.signIn("domaine@filiale.test")
	_, body = h2.get("/ngadmin/domaines/filiale.test/droits")
	h2.spy.mu.Lock()
	calls := h2.spy.catalogCalls
	h2.spy.mu.Unlock()
	if strings.Contains(body, `name="droit_autre"`) || calls != 0 {
		t.Errorf("délégué : formulaire ou lecture du catalogue (%d)", calls)
	}
	if res, _ := h2.getHX("/ngadmin/droits/catalogue?cible_type=domain&cible=filiale.test"); res.StatusCode != http.StatusForbidden {
		t.Errorf("délégué, recherche : %d", res.StatusCode)
	}
}

// The live search answers the second list alone, every word of the search in the name or the
// description, accents and case aside. It records nothing. Without htmx, the search is the screen of
// rights itself, « Autre droit » chosen.
func TestRightCatalogSearch(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	before := h.auditLines()
	res, body := h.getHX("/ngadmin/droits/catalogue?cible_type=domain&cible=exemple.test&chercher=" + url.QueryEscape("CREER  alias"))
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(body, `<div id="catalogue">`) || !strings.Contains(body, `value="createAlias"`) ||
		strings.Contains(body, `value="createAccount"`) || !strings.Contains(body, "· 1 sur ") || strings.Contains(body, "<html") {
		t.Errorf("recherche : %d\n%s", res.StatusCode, body)
	}
	if h.auditLines() != before {
		t.Error("la recherche dans la liste du serveur n'est pas une consultation")
	}
	if _, body := h.getHX("/ngadmin/droits/catalogue?cible_type=domain&cible=exemple.test&chercher=zzz"); !strings.Contains(body,
		"Aucun droit du serveur ne répond à « zzz ».") {
		t.Error("recherche sans réponse")
	}
	if res, _ := h.getHX("/ngadmin/droits/catalogue?cible_type=account&cible=x@exemple.test"); res.StatusCode != http.StatusBadRequest {
		t.Errorf("cible inconnue : %d", res.StatusCode)
	}
	res, _ = h.get("/ngadmin/droits/catalogue?cible_type=cos&cible=default&chercher=attribuer")
	if loc := res.Header.Get("Location"); res.StatusCode != http.StatusSeeOther || loc != "/ngadmin/cos/default/droits?chercher=attribuer&droit=autre" {
		t.Fatalf("sans htmx : %d %s", res.StatusCode, loc)
	}
	_, body = h.get("/ngadmin/cos/default/droits?chercher=attribuer&droit=autre")
	if !strings.Contains(body, `<option value="autre" selected>`) || !strings.Contains(body, `value="attribuer"`) ||
		!strings.Contains(body, `value="assignCos"`) || strings.Contains(body, `value="listCos"`) {
		t.Error("sans htmx : la page des droits, filtrée, « autre » choisi")
	}
}

// A right of the second list is granted like a usual one. A right outside both lists is refused by
// the console, the server never asked; one on an attribute too. When the catalogue cannot be read, the
// second list says so and the usual rights are still granted.
func TestGrantFromCatalog(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/domaines/exemple.test/droits")
	form := h.grantForm(tok)
	form.Set("droit", "autre")
	form.Set("droit_autre", "createAlias")
	if res, _ := h.post("/ngadmin/droits/accorder", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("droit de la liste du serveur : %d", res.StatusCode)
	}
	if _, body := h.get("/ngadmin/domaines/exemple.test/droits"); !strings.Contains(body, `<code class="sous">createAlias</code>`) {
		t.Error("le droit accordé doit être listé")
	}
	before := h.grants()
	for _, right := range [][2]string{{"autre", "set.account.zimbraAccountStatus"}, {"adminConsoleRights", ""}, {"autre", ""}} {
		form.Set("droit", right[0])
		form.Set("droit_autre", right[1])
		if res, body := h.post("/ngadmin/droits/accorder", form); res.StatusCode != http.StatusBadRequest ||
			!strings.Contains(body, "dans la liste") {
			t.Errorf("%v : %d", right, res.StatusCode)
		}
	}
	if h.grants() != before {
		t.Errorf("le serveur ne doit pas être appelé : %d appel(s)", h.grants()-before)
	}
	h.spy.mu.Lock()
	h.spy.catalogErr = errors.New("panne")
	h.spy.mu.Unlock()
	if _, body := h.get("/ngadmin/domaines/exemple.test/droits"); !strings.Contains(body, "La liste des droits du serveur ne se lit pas") ||
		strings.Contains(body, `name="droit_autre"`) || !strings.Contains(body, `<option value="setAccountPassword"`) {
		t.Error("catalogue illisible : la seconde liste le dit, les droits courants restent")
	}
	form.Set("droit", "autre")
	form.Set("droit_autre", "createAlias")
	if res, body := h.post("/ngadmin/droits/accorder", form); res.StatusCode != http.StatusBadRequest ||
		!strings.Contains(body, "seuls les droits courants") {
		t.Errorf("catalogue illisible, droit de la liste : %d", res.StatusCode)
	}
	form.Set("droit", "listAccount")
	form.Set("droit_autre", "")
	if res, _ := h.post("/ngadmin/droits/accorder", form); res.StatusCode != http.StatusSeeOther {
		t.Errorf("catalogue illisible, droit courant : %d", res.StatusCode)
	}
	// The session is gone between the page and the catalogue: back to the sign-in.
	h.spy.mu.Lock()
	h.spy.catalogErr = admin.ErrSession
	h.spy.mu.Unlock()
	if res, _ := h.get("/ngadmin/domaines/exemple.test/droits"); res.StatusCode != http.StatusSeeOther ||
		!strings.HasPrefix(res.Header.Get("Location"), "/ngadmin/connexion") {
		t.Errorf("session perdue : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
}
