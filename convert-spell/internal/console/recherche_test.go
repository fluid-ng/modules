// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// A global administrator finds an account in any domain, by what it is called, and the page links to it.
func TestSearchFindsAnAccountInAnyDomain(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	res, body := h.get("/ngadmin/recherche?q=louis")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `href="/ngadmin/comptes/louis.moreau@exemple.test"`) {
		t.Fatalf("recherche : %d", res.StatusCode)
	}
	if _, body = h.get("/ngadmin/recherche?q=" + url.QueryEscape("domaine@filiale")); !strings.Contains(body, `href="/ngadmin/comptes/domaine@filiale.test"`) {
		t.Error("un compte d'un autre domaine doit être trouvé")
	}
	if _, body = h.get("/ngadmin/recherche?q=zzzzzzzz"); !strings.Contains(body, "Aucun compte ne correspond.") {
		t.Error("aucun résultat doit être dit")
	}
}

// One letter, or nothing, is not searched: the server is not asked, and the page asks for more.
func TestSearchRefusesATextThatIsTooShort(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	before := h.spy.accountsCalls()
	if res, body := h.get("/ngadmin/recherche?q=a"); res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "au moins deux caractères") {
		t.Errorf("un caractère : %d", res.StatusCode)
	}
	if res, _ := h.get("/ngadmin/recherche"); res.StatusCode != http.StatusOK {
		t.Errorf("page vide : %d", res.StatusCode)
	}
	if h.spy.accountsCalls() != before {
		t.Error("le serveur ne doit pas être interrogé")
	}
}

// What a search is given cannot become another filter, and cannot break the page: the text is
// escaped for the filter (nameFilter) and for the page, whatever the characters.
func TestSearchTakesAnyCharacter(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	for _, q := range []string{"a*b", "(x)", `a\b`, "a)(uid=*", "<b>x</b>", "\x00\x01", "é😀", strings.Repeat("a", 500)} {
		res, body := h.get("/ngadmin/recherche?q=" + url.QueryEscape(q))
		if res.StatusCode >= 500 || strings.Contains(body, "<b>x</b>") {
			t.Errorf("%q : %d", q, res.StatusCode)
		}
	}
}

// A delegated administrator gets only its own domains: an entry the server returns beyond them, as a
// server that answered too much would, is left out of the page.
func TestSearchKeepsADelegatedAdministratorToItsDomains(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	h.spy.mu.Lock()
	h.spy.leak = []admin.Account{{ID: "x1", Name: "intrus@exemple.test"}, {ID: "x2", Name: "autre@filiale.test"}}
	h.spy.mu.Unlock()
	_, body := h.get("/ngadmin/recherche?q=" + url.QueryEscape("@filiale"))
	if strings.Contains(body, "intrus@exemple.test") {
		t.Fatal("un compte hors des domaines de l'administrateur est montré")
	}
	if !strings.Contains(body, "autre@filiale.test") {
		t.Error("un compte de son domaine doit rester")
	}
	if strings.Contains(body, "louis.moreau@exemple.test") {
		t.Error("le domaine d'un autre n'est pas à lui")
	}
}

// « Too many » comes from what the server answered, not from what is left after the domains are kept.
func TestSearchSaysTooManyBeforeTheDomainsAreKept(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	h.spy.mu.Lock()
	h.spy.searchMore = true
	for i := 0; i < 30; i++ {
		h.spy.leak = append(h.spy.leak, admin.Account{ID: fmt.Sprintf("x%d", i), Name: fmt.Sprintf("autre%d@exemple.test", i)})
	}
	h.spy.mu.Unlock()
	_, body := h.get("/ngadmin/recherche?q=" + url.QueryEscape("@filiale"))
	if !strings.Contains(body, "précisez la recherche") {
		t.Error("« trop de résultats » manque")
	}
	if strings.Contains(body, "autre0@exemple.test") {
		t.Error("un compte hors des domaines est montré")
	}
}

// The page shows 100 accounts, no more, and says there are more.
func TestSearchShowsAtMostOneHundred(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.spy.mu.Lock()
	for i := 0; i < 130; i++ {
		h.spy.leak = append(h.spy.leak, admin.Account{ID: fmt.Sprintf("y%d", i), Name: fmt.Sprintf("bulk%03d@exemple.test", i)})
	}
	h.spy.mu.Unlock()
	_, body := h.get("/ngadmin/recherche?q=bulk")
	if n := strings.Count(body, `href="/ngadmin/comptes/bulk`); n != 100 {
		t.Errorf("%d comptes montrés", n)
	}
	if !strings.Contains(body, "précisez la recherche") {
		t.Error("« trop de résultats » manque")
	}
}
