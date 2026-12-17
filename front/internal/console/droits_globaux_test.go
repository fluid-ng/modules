// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// globalsCard is the card of the global administrators on the screen of global rights, up to the
// next card; "" when the page has none.
func globalsCard(body string) string {
	_, rest, ok := strings.Cut(body, `id="admins-globaux"`)
	if !ok {
		return ""
	}
	card, _, _ := strings.Cut(rest, `<div class="carte"`)
	return card
}

func (h *harness) adminsCalls() int {
	h.spy.mu.Lock()
	defer h.spy.mu.Unlock()
	return h.spy.adminsCalls
}

// A global administrator holds no grant one by one: the screen of global rights says why, and lists
// the global administrators, each with a link to their sheet; the delegated ones are not among them,
// and the grants are still shown.
func TestGlobalRightsSayGlobalAdmins(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	res, body := h.get("/ngadmin/droits")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("droits globaux : %d", res.StatusCode)
	}
	card := globalsCard(body)
	for _, want := range []string{"tous les droits, sur tous les domaines, par sa qualité", "Administrateurs globaux",
		`<span class="sous">· 2</span>`, `href="/ngadmin/administrateurs/admin@exemple.test"`, "Administratrice",
		`href="/ngadmin/administrateurs/sans2fa@exemple.test"`} {
		if !strings.Contains(card, want) {
			t.Errorf("la carte des admins globaux doit contenir %q :\n%.900s", want, card)
		}
	}
	for _, delegated := range []string{"domaine@filiale.test", "assistance@exemple.test", "zcs-ng-exporter@exemple.test"} {
		if strings.Contains(card, delegated) {
			t.Errorf("%s est délégué : il n'est pas un admin global", delegated)
		}
	}
	if !strings.Contains(body, "getServerStats") {
		t.Error("les droits accordés doivent rester affichés")
	}
	if strings.Index(body, `id="admins-globaux"`) > strings.Index(body, "Accordés") {
		t.Error("la phrase et la liste viennent avant le tableau des droits accordés")
	}
	if n := h.adminsCalls(); n != 1 {
		t.Errorf("une seule lecture des administrateurs : %d", n)
	}
}

// The list's error is the list's own: the page stands, with the sentence and the grants, and the
// list says what went wrong; a refusal reads as the missing right.
func TestGlobalRightsAdminsError(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{errors.New("panne"), "Le serveur Zimbra n&#39;a pas répondu comme prévu"},
		{&admin.Refused{Reason: "permission denied"}, "il vous manque un droit"},
	} {
		h := newHarness(t)
		h.signIn("admin@exemple.test")
		h.spy.mu.Lock()
		h.spy.adminsErr = c.err
		h.spy.mu.Unlock()
		res, body := h.get("/ngadmin/droits")
		card := globalsCard(body)
		if res.StatusCode != http.StatusOK || !strings.Contains(card, c.want) || !strings.Contains(card, "par sa qualité") {
			t.Errorf("%v : %d, carte :\n%.600s", c.err, res.StatusCode, card)
		}
		if strings.Contains(card, `<span class="sous">·`) {
			t.Errorf("%v : pas de compte quand la liste ne s'est pas lue", c.err)
		}
		if !strings.Contains(body, "getServerStats") {
			t.Errorf("%v : les droits accordés doivent rester affichés", c.err)
		}
	}
}

// A session the server no longer knows, while reading the list: back to the sign-in, as anywhere.
func TestGlobalRightsAdminsSessionGone(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.spy.mu.Lock()
	h.spy.adminsErr = admin.ErrSession
	h.spy.mu.Unlock()
	res, body := h.get("/ngadmin/droits")
	if res.StatusCode != http.StatusSeeOther || !strings.Contains(res.Header.Get("Location"), "/ngadmin/connexion") {
		t.Errorf("session perdue : %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if strings.Contains(body, "admins-globaux") {
		t.Error("rien de la page après une session perdue")
	}
}

// A delegated administrator who may read the global grants sees the sentence, not the list, and the
// console does not ask for it.
func TestDelegatedGlobalRightsNoList(t *testing.T) {
	h := newHarness(t)
	h.spy.mu.Lock()
	h.spy.openGlobal = true
	h.spy.mu.Unlock()
	h.signIn("domaine@filiale.test")
	res, body := h.get("/ngadmin/droits")
	card := globalsCard(body)
	if res.StatusCode != http.StatusOK || !strings.Contains(card, "par sa qualité") {
		t.Fatalf("délégué, droits globaux : %d\n%.600s", res.StatusCode, card)
	}
	if strings.Contains(card, "Administrateurs globaux") || strings.Contains(card, "/ngadmin/administrateurs/") {
		t.Error("un délégué ne voit pas la liste des admins globaux")
	}
	if n := h.adminsCalls(); n != 0 {
		t.Errorf("la liste n'est pas demandée pour un délégué : %d appel(s)", n)
	}
}

// The rights of a domain or of a class say nothing of the global administrators, and do not read
// them.
func TestRightsOfDomainAndCOSNoGlobals(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	for _, p := range []string{"/ngadmin/domaines/filiale.test/droits", "/ngadmin/cos/default/droits"} {
		res, body := h.get(p)
		if res.StatusCode != http.StatusOK || strings.Contains(body, "admins-globaux") || strings.Contains(body, "par sa qualité") {
			t.Errorf("%s : %d, la phrase ou la liste des globaux n'y ont pas leur place", p, res.StatusCode)
		}
	}
	if n := h.adminsCalls(); n != 0 {
		t.Errorf("ni le domaine ni la classe ne lisent les administrateurs : %d appel(s)", n)
	}
}

// The names and display names are the server's: escaped in the link and in the text. A technical
// account is said so; a delegated one is left out.
func TestGlobalRightsEscapes(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.spy.mu.Lock()
	h.spy.admins = []admin.Account{
		{ID: "1", Name: "a&b@exemple.test", Attrs: admin.Attrs{"zimbraIsAdminAccount": {"TRUE"}, "displayName": {"<b>x</b>"}}},
		{ID: "2", Name: "outil@exemple.test", Attrs: admin.Attrs{"zimbraIsAdminAccount": {"TRUE"}, "zimbraIsSystemAccount": {"TRUE"}}},
		{ID: "3", Name: "delegue@exemple.test", Attrs: admin.Attrs{"zimbraIsDelegatedAdminAccount": {"TRUE"}}},
		// « # » is allowed before the « @ »: in the link it is a segment, not the start of a fragment.
		{ID: "4", Name: "c#d@exemple.test", Attrs: admin.Attrs{"zimbraIsAdminAccount": {"TRUE"}}},
	}
	h.spy.mu.Unlock()
	_, body := h.get("/ngadmin/droits")
	card := globalsCard(body)
	for _, want := range []string{`href="/ngadmin/administrateurs/a&amp;b@exemple.test">a&amp;b@exemple.test</a>`,
		"&lt;b&gt;x&lt;/b&gt;", `outil@exemple.test</a> <span class="etiquette">compte technique</span>`, `<span class="sous">· 3</span>`,
		`href="/ngadmin/administrateurs/c%23d@exemple.test">c#d@exemple.test</a>`} {
		if !strings.Contains(card, want) {
			t.Errorf("la carte doit contenir %q :\n%.900s", want, card)
		}
	}
	if strings.Contains(card, "<b>x</b>") || strings.Contains(card, "delegue@exemple.test") {
		t.Errorf("nom affiché non échappé, ou délégué listé :\n%.900s", card)
	}
}
