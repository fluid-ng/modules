// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// delegateRig is a console over a world of two domains, where del@example.test is the delegate of the first and
// root@example.test an administrator of the server. It is signed in as the delegate; the token is the page's.
func delegateRig(t *testing.T) (*rig, string) {
	t.Helper()
	rg := newRig(t)
	rg.admin.World = scopeWorld()
	rg.admin.ByAccount = map[string]fakeRole{
		"root@example.test": {Account: "root"},
		"del@example.test":  {Account: "del", Delegate: true, Domains: []string{"d1"}},
		"str@example.test":  {Account: "str", Delegate: true, Domains: []string{"d3"}},
	}
	rg.core.Admins["del@example.test"] = "right"
	rg.core.Admins["str@example.test"] = "right"
	if resp, _ := rg.signIn("del@example.test", "right"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("sign-in of a delegate = %d", resp.StatusCode)
	}
	_, home := rg.get("/admin/")
	return rg, tokenOf(t, home)
}

func hits(rg *rig, id string) int {
	rg.admin.mu.Lock()
	defer rg.admin.mu.Unlock()
	if id == "me" {
		return rg.admin.MeHits
	}
	n := 0
	for _, h := range rg.admin.Hit {
		if h == id {
			n++
		}
	}
	return n
}

func coreAsked(rg *rig, line string) bool {
	rg.core.mu.Lock()
	defer rg.core.mu.Unlock()
	return slices.Contains(rg.core.Seen, line)
}

// A delegate's menu has no administrators, no settings and no new domain; its home is its domains, read from the
// service, and asks neither the core's /status nor the units, which are the server's.
func TestTheMenuAndTheHomeOfADelegateAreItsOwn(t *testing.T) {
	rg, _ := delegateRig(t)
	_, home := rg.get("/admin/")
	if !strings.Contains(home, "Your domains") || !strings.Contains(home, "own.example") || strings.Contains(home, "other.example") {
		t.Errorf("home of a delegate: %.900s", home)
	}
	for _, gone := range []string{`href="/admin/administrateurs"`, `href="/admin/reglages"`} {
		if strings.Contains(home, gone) {
			t.Errorf("a delegate's menu has %s", gone)
		}
	}
	for _, kept := range []string{`href="/admin/domaines"`, `href="/admin/recherche"`, `href="/admin/journal"`} {
		if !strings.Contains(home, kept) {
			t.Errorf("a delegate's menu lacks %s", kept)
		}
	}
	if coreAsked(rg, "GET /status") || hits(rg, "services") != 0 {
		t.Errorf("the home of a delegate asked what the server keeps to its administrators")
	}
	_, doms := rg.get("/admin/domaines")
	if strings.Contains(doms, "/admin/domaines/nouveau") {
		t.Errorf("a delegate is offered a new domain")
	}
	// An administrator of the server has all of it.
	rg2 := newRig(t)
	rg2.admin.World = scopeWorld()
	rg2.admin.ByAccount = map[string]fakeRole{"root@example.test": {Account: "root"}}
	rg2.signIn("root@example.test", "right")
	_, home2 := rg2.get("/admin/")
	if !strings.Contains(home2, `href="/admin/administrateurs"`) || !strings.Contains(home2, `href="/admin/reglages"`) {
		t.Errorf("an administrator of the server lacks its menu: %.600s", home2)
	}
	if _, doms2 := rg2.get("/admin/domaines"); !strings.Contains(doms2, "/admin/domaines/nouveau") {
		t.Errorf("an administrator of the server is not offered a new domain")
	}
}

// The role is read at every page and kept nowhere: a right taken away, or given, shows on the next page.
func TestTheRoleIsReadAtEveryPage(t *testing.T) {
	rg, _ := delegateRig(t)
	before := hits(rg, "me")
	_, page := rg.get("/admin/domaines")
	if hits(rg, "me") != before+1 {
		t.Errorf("a page asked who the caller is %d times", hits(rg, "me")-before)
	}
	if strings.Contains(page, `href="/admin/administrateurs"`) {
		t.Fatal("a delegate's menu has the administrators")
	}
	rg.admin.mu.Lock()
	rg.admin.ByAccount["del@example.test"] = fakeRole{Account: "del"} // now an administrator of the server
	rg.admin.mu.Unlock()
	if _, page = rg.get("/admin/domaines"); !strings.Contains(page, `href="/admin/administrateurs"`) {
		t.Errorf("the role was kept from a page to the next")
	}
	rg.admin.mu.Lock()
	rg.admin.ByAccount["del@example.test"] = fakeRole{Account: "del", Delegate: true, Domains: []string{"d1"}}
	rg.admin.mu.Unlock()
	if _, page = rg.get("/admin/domaines"); strings.Contains(page, `href="/admin/administrateurs"`) {
		t.Errorf("the role was kept from a page to the next")
	}
}

// The pages and the gestures of the server alone are forbidden to a delegate, before any call of the service.
func TestADelegateIsForbiddenTheServersPages(t *testing.T) {
	rg, tok := delegateRig(t)
	for _, p := range []string{"/admin/administrateurs", "/admin/reglages", "/admin/domaines/nouveau", "/admin/domaines/d1/fermer"} {
		resp, page := rg.get(p)
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(page, "This is kept to the administrators of the server.") {
			t.Errorf("GET %s = %d %.300s", p, resp.StatusCode, page)
		}
	}
	for _, p := range []string{"/admin/domaines", "/admin/domaines/d1/contact", "/admin/domaines/d1/fermer", "/admin/domaines/d1/rouvrir", "/admin/comptes/a1/limite"} {
		resp, _ := rg.post(p, tok, url.Values{"contact": {"c@example.test"}, "mode": {"none"}})
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("POST %s = %d", p, resp.StatusCode)
		}
	}
	for _, id := range []string{"admins", "settings", "domain-create", "domain-contact", "domain-close", "domain-reopen", "account-quota"} {
		if hits(rg, id) != 0 {
			t.Errorf("the console made %s for a delegate", id)
		}
	}
	// The domain page of a delegate has neither the contact of the contract, nor the closing; the account page, no limit.
	rg.admin.Answers["accounts"] = `{"accounts":[],"next":null}`
	_, dom := rg.get("/admin/domaines/d1")
	if strings.Contains(dom, "Contact of the contract") || strings.Contains(dom, "Close the domain") || !strings.Contains(dom, "New account") {
		t.Errorf("domain page of a delegate: %.1200s", dom)
	}
	_, acc := rg.get("/admin/comptes/a1")
	if strings.Contains(acc, "/comptes/a1/limite") {
		t.Errorf("a delegate is offered the limit of an account")
	}
}

// When the service says forbidden the console says it, in its own sentence: the menu is a convenience, not the check.
func TestTheConsoleSaysWhatTheServiceRefusesAnAdministratorOfTheServer(t *testing.T) {
	rg, _ := signed(t)
	rg.admin.Refuse["admins"] = Refusal{Status: 403, Code: "forbidden"}
	resp, page := rg.get("/admin/administrateurs")
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(page, "This is kept to the administrators of the server.") {
		t.Errorf("forbidden by the service = %d %.400s", resp.StatusCode, page)
	}
}

// The console shows what the service says to a delegate, and cuts nothing by what /me lists: made to say a domain that
// /me does not list, the service is believed on the home page, the list of the domains and the search.
func TestTheConsoleDoesNotCutWhatTheServiceSaysByTheDomainsOfMe(t *testing.T) {
	rg, _ := delegateRig(t)
	rg.admin.Leak = []string{"domains", "search"}
	for _, p := range []string{"/admin/", "/admin/domaines"} {
		if _, page := rg.get(p); !strings.Contains(page, "other.example") || !strings.Contains(page, "own.example") {
			t.Errorf("%s: the console cut what the service said: %.900s", p, page)
		}
	}
	if _, page := rg.get("/admin/recherche?q=ann"); !strings.Contains(page, "ann@other.example") || !strings.Contains(page, "ann@own.example") {
		t.Errorf("search: the console cut what the service said: %.900s", page)
	}
	// And bounded as the service bounds it, it shows its domain alone.
	rg.admin.Leak = nil
	if _, page := rg.get("/admin/recherche?q=ann"); strings.Contains(page, "ann@other.example") || !strings.Contains(page, "ann@own.example") {
		t.Errorf("search of a delegate: %.900s", page)
	}
}

// A delegate none of whose domains is active signs in at the core, and the service has no token for it: the sign-in says
// so, once, and the token of the core ends. An ended session is not what it says.
func TestADelegateWithNoActiveDomainIsToldAtTheSignIn(t *testing.T) {
	rg2 := newRig(t)
	rg2.admin.World = scopeWorld()
	rg2.admin.ByAccount = map[string]fakeRole{"str@example.test": {Account: "str", Delegate: true, Domains: []string{"d3"}}}
	rg2.core.Admins["str@example.test"] = "right"
	resp, page := rg2.signIn("str@example.test", "right")
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(page, "This account has nothing to administer here.") {
		t.Fatalf("stranded delegate = %d %.500s", resp.StatusCode, page)
	}
	if strings.Contains(page, "Your session ended") {
		t.Errorf("it says an ended session")
	}
	rg2.core.mu.Lock()
	live := 0
	for _, ok := range rg2.core.Tokens {
		if ok {
			live++
		}
	}
	rg2.core.mu.Unlock()
	if live != 0 {
		t.Errorf("%d tokens of the core left", live)
	}
	if resp, _ := rg2.get("/admin/"); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("the page after it = %d", resp.StatusCode)
	}
}

// A form that makes an address asks for its local part: the domain is the page's, named by the service. What has an "@"
// is refused before any gesture, so that an address of another domain is not made from this page.
func TestTheAddressesAFormMakesAreInTheDomainOfThePage(t *testing.T) {
	rg, tok := delegateRig(t)
	rg.admin.Answers["list-create"] = listDoc("news@own.example", "[]", 0, 0, "true")
	rg.admin.Answers["account-create"] = accountDoc("active", "null", "null", "null", "null", "false")
	rg.admin.Answers["alias-add"] = accountDoc("active", "null", "null", "null", "null", "false")
	rg.admin.Answers["list-alias-add"] = listDoc("all@own.example", `["x@own.example"]`, 0, 0, "true")

	rg.post("/admin/domaines/d1/listes", tok, url.Values{"adresse": {" news "}, "nom": {"News"}})
	if id, body := rg.last(); id != "list-create" || !strings.Contains(body, `"address":"news@own.example"`) {
		t.Errorf("list created as %s %s", id, body)
	}
	rg.post("/admin/domaines/d1/comptes", tok, url.Values{"adresse": {"zed"}, "motdepasse": {"pw"}})
	if id, body := rg.last(); id != "account-create" || !strings.Contains(body, `"address":"zed@own.example"`) {
		t.Errorf("account created as %s %s", id, body)
	}
	// An alias is in the domain of its account, a list's in the domain of the list.
	rg.post("/admin/comptes/a1/alias", tok, url.Values{"adresse": {"zz"}})
	if id, body := rg.last(); id != "alias-add" || body != `{"address":"zz@own.example"}` {
		t.Errorf("alias of an account as %s %s", id, body)
	}
	rg.post("/admin/listes/l1/alias", tok, url.Values{"adresse": {"zz"}})
	if id, body := rg.last(); id != "list-alias-add" || body != `{"address":"zz@own.example"}` {
		t.Errorf("alias of a list as %s %s", id, body)
	}

	// An address with an "@", of this domain or of another, is refused before the gesture; the form comes back with it.
	n := len(rg.admin.Hit)
	for _, c := range []struct{ path, field string }{
		{"/admin/domaines/d1/listes", "x@other.example"}, {"/admin/domaines/d1/comptes", "x@other.example"},
		{"/admin/comptes/a1/alias", "x@other.example"}, {"/admin/listes/l1/alias", "x@own.example"},
		{"/admin/domaines/d1/listes", "  "},
	} {
		resp, _ := rg.post(c.path, tok, url.Values{"adresse": {c.field}, "motdepasse": {"pw"}})
		if resp.StatusCode != http.StatusSeeOther {
			t.Errorf("%s with %q = %d", c.path, c.field, resp.StatusCode)
		}
	}
	for _, h := range rg.admin.Hit[n:] {
		if h == "list-create" || h == "account-create" || h == "alias-add" || h == "list-alias-add" {
			t.Errorf("a gesture was made with an address that has an @: %s", h)
		}
	}
	rg.admin.Answers["lists"] = `{"lists":[],"next":null}`
	rg.admin.Answers["domain"] = domainDoc
	rg.admin.Answers["accounts"] = `{"accounts":[],"next":null}`
	_, page := rg.get("/admin/domaines/d1/listes")
	if !strings.Contains(page, "Give the part before the @ alone: the domain is fixed.") || !strings.Contains(page, "@own.example") {
		t.Errorf("the lists page: %.900s", page)
	}
	// The domain of another is not the page's: nothing is made there from a page of this domain.
	if resp, _ := rg.post("/admin/domaines/d2/listes", tok, url.Values{"adresse": {"news"}}); resp.StatusCode != http.StatusSeeOther || hits(rg, "list-create") != 1 {
		t.Errorf("a list from the page of another domain: %d, %d creations (one expected)", resp.StatusCode, hits(rg, "list-create"))
	}
}
