// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"errors"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// The server-wide entries of the menu follow the rights read at sign-in.
var serverEntries = map[string]string{
	"Serveurs":         `href="/ngadmin/serveurs"`,
	"Certificats":      `href="/ngadmin/certificats"`,
	"Services":         `href="/ngadmin/services"`,
	"Files d'attente":  `href="/ngadmin/files"`,
	"Réglages globaux": `href="/ngadmin/reglages"`,
}

func menuHas(t *testing.T, body string, want map[string]bool) {
	t.Helper()
	nav, _, _ := strings.Cut(body, "</nav>")
	for name, link := range serverEntries {
		if strings.Contains(nav, link) != want[name] {
			t.Errorf("%s dans le menu : %v, attendu %v", name, !want[name], want[name])
		}
	}
}

// A global administrator's menu is whole, and the server is not asked.
func TestMenuGlobal(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	_, body := h.get("/ngadmin/domaines")
	menuHas(t, body, map[string]bool{"Serveurs": true, "Certificats": true, "Services": true, "Files d'attente": true, "Réglages globaux": true})
	if h.spy.reachCalls != 0 {
		t.Errorf("droits effectifs demandés pour un global : %d", h.spy.reachCalls)
	}
}

// The demo's domain administrator holds nothing on the servers nor on the configuration: the
// entries leave the menu, and a page asked by its address is still served, the server judging.
func TestMenuDelegate(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	_, body := h.get("/ngadmin/domaines")
	menuHas(t, body, map[string]bool{})
	for _, keep := range []string{`href="/ngadmin/domaines"`, `href="/ngadmin/cos"`, `href="/ngadmin/administrateurs"`} {
		if !strings.Contains(body, keep) {
			t.Errorf("%s manque au menu", keep)
		}
	}
	if res, _ := h.get("/ngadmin/serveurs"); res.StatusCode == 404 {
		t.Error("la page des serveurs reste servie à qui tape son adresse")
	}
}

// Rights on one server at least: the entries they open come back, the others stay out.
func TestMenuDelegatePartial(t *testing.T) {
	h := newHarness(t)
	h.spy.reach = &admin.Reach{Known: true, ListServer: true, MailQueue: true}
	h.signIn("domaine@filiale.test")
	_, body := h.get("/ngadmin/domaines")
	menuHas(t, body, map[string]bool{"Serveurs": true, "Certificats": true, "Files d'attente": true})
}

// A server that will not say leaves the whole menu, as before.
func TestMenuDelegateUnknown(t *testing.T) {
	h := newHarness(t)
	h.spy.reachErr = errors.New("injoignable")
	h.signIn("domaine@filiale.test")
	_, body := h.get("/ngadmin/domaines")
	menuHas(t, body, map[string]bool{"Serveurs": true, "Certificats": true, "Services": true, "Files d'attente": true, "Réglages globaux": true})
}

// An empty list says why: for a global administrator, it is empty; for a delegate, it may be
// what their rights let them see.
func TestEmptyListsByRole(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	if _, err := h.spy.CreateDomain(h.adminCtx(), "vide.test", admin.Attrs{}); err != nil {
		t.Fatal(err)
	}
	_, body := h.get("/ngadmin/domaines/vide.test")
	if !strings.Contains(body, "Aucun compte.") || strings.Contains(body, "visible avec vos droits") {
		t.Error("domaine vide vu d'un global : « Aucun compte. »")
	}
}
