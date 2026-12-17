// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// rootRig is a console over the world of scopeWorld, signed in as an administrator of the server.
func rootRig(t *testing.T) (*rig, string) {
	t.Helper()
	rg := newRig(t)
	rg.admin.World = scopeWorld()
	rg.admin.World.Found = append(rg.admin.World.Found, SearchLine{Address: "alias@own.example", Primary: false, Account: "a1", Domain: "d1", Status: StatusActive})
	rg.admin.ByAccount = map[string]fakeRole{
		"root@example.test": {Account: "root"},
		"del@example.test":  {Account: "del", Delegate: true, Domains: []string{"d1"}},
	}
	rg.core.Admins["del@example.test"] = "right"
	rg.signIn("root@example.test", "right")
	_, home := rg.get("/admin/")
	return rg, tokenOf(t, home)
}

// proofed gives the proof the console asks, with the right password and a code, and says where it led.
func proofed(t *testing.T, rg *rig) string {
	t.Helper()
	resp, proof := rg.get("/admin/preuve")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the proof page = %d", resp.StatusCode)
	}
	resp, _ = rg.post("/admin/preuve", tokenOf(t, proof), url.Values{"motdepasse": {"right"}, "code": {"123456"}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("the proof = %d", resp.StatusCode)
	}
	return resp.Header.Get("Location")
}

// An account is named by its primary address, which the search resolves; the page says whose account it is before the
// gesture, which wants a fresh proof, is made.
func TestADelegateIsNamedByTheAddressOfItsAccountAfterAConfirmationAndAProof(t *testing.T) {
	rg, tok := rootRig(t)
	_, page := rg.get("/admin/domaines/d1/delegues")
	if !strings.Contains(page, "No delegate.") || !strings.Contains(page, "own.example") {
		t.Fatalf("delegates page: %.800s", page)
	}
	// An address no account has as its primary one, or none, comes back to the form with it, saying so.
	for _, typed := range []string{"ghost@own.example", "alias@own.example", ""} {
		resp, _ := rg.post("/admin/domaines/d1/delegues", tok, url.Values{"adresse": {typed}})
		if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/domaines/d1/delegues" {
			t.Fatalf("%q = %d %s", typed, resp.StatusCode, resp.Header.Get("Location"))
		}
		_, page = rg.get("/admin/domaines/d1/delegues")
		if !strings.Contains(page, "No account has this address as its primary address.") || (typed != "" && !strings.Contains(page, `value="`+typed+`"`)) {
			t.Errorf("%q: %.900s", typed, page)
		}
	}
	// A found one: the confirmation, and no gesture yet.
	resp, conf := rg.post("/admin/domaines/d1/delegues", tok, url.Values{"adresse": {" ANN@own.example "}})
	if resp.StatusCode != http.StatusOK || !strings.Contains(conf, "ann@own.example") || !strings.Contains(conf, `name="compte" value="a1"`) ||
		!strings.Contains(conf, "/admin/domaines/d1/delegues/nommer") || !strings.Contains(conf, "You will be asked for your password and a code again.") {
		t.Fatalf("confirmation = %d %.1200s", resp.StatusCode, conf)
	}
	if hits(rg, "delegate-add") != 0 {
		t.Fatal("the gesture was made before the confirmation")
	}
	// The confirmation: the proof is asked, the gesture replayed once, the page says it.
	rg.admin.Refuse["delegate-add"] = Refusal{Status: 403, Code: "reauth"}
	resp, _ = rg.post("/admin/domaines/d1/delegues/nommer", tokenOf(t, conf), url.Values{"compte": {"a1"}})
	if resp.Header.Get("Location") != "/admin/preuve" {
		t.Fatalf("delegate-add = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	delete(rg.admin.Refuse, "delegate-add")
	if back := proofed(t, rg); back != "/admin/domaines/d1/delegues" {
		t.Fatalf("after the proof: %s", back)
	}
	if hits(rg, "delegate-add") != 2 || // the refusal for want of a proof, then the replay
		!slices.Equal(rg.admin.World.Delegations[0][:], []string{"d1", "a1"}) {
		t.Fatalf("delegations = %v", rg.admin.World.Delegations)
	}
	_, page = rg.get("/admin/domaines/d1/delegues")
	if !strings.Contains(page, "ann@own.example is now a delegate of own.example.") || !strings.Contains(page, "/admin/domaines/d1/delegues/a1/retirer") {
		t.Errorf("after naming: %.1500s", page)
	}
	// The account's page says what it is a delegate of, with a link.
	_, acc := rg.get("/admin/comptes/a1")
	if !strings.Contains(acc, "Delegate of") || !strings.Contains(acc, `<a href="/admin/domaines/d1">own.example</a>`) {
		t.Errorf("the account page: %.1500s", acc)
	}
	// Taking it away: a page first, then the proof, then the gesture.
	resp, conf = rg.get("/admin/domaines/d1/delegues/a1/retirer")
	if resp.StatusCode != http.StatusOK || !strings.Contains(conf, "ann@own.example") || hits(rg, "delegate-remove") != 0 {
		t.Fatalf("removal page = %d %.600s", resp.StatusCode, conf)
	}
	rg.admin.Refuse["delegate-remove"] = Refusal{Status: 403, Code: "reauth"}
	resp, _ = rg.post("/admin/domaines/d1/delegues/a1/retirer", tokenOf(t, conf), nil)
	if resp.Header.Get("Location") != "/admin/preuve" {
		t.Fatalf("delegate-remove = %s", resp.Header.Get("Location"))
	}
	delete(rg.admin.Refuse, "delegate-remove")
	proofed(t, rg)
	if len(rg.admin.World.Delegations) != 0 {
		t.Errorf("delegations = %v", rg.admin.World.Delegations)
	}
	if _, page = rg.get("/admin/domaines/d1/delegues"); !strings.Contains(page, "ann@own.example is no longer a delegate of own.example.") {
		t.Errorf("after the removal: %.900s", page)
	}
	// A closed domain takes no delegate: the service says state, and the page says it.
	rg.admin.World.Domains[0].Status = StatusClosed
	resp, _ = rg.post("/admin/domaines/d1/delegues/nommer", tok, url.Values{"compte": {"a1"}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Errorf("a closed domain = %d", resp.StatusCode)
	}
	if len(rg.admin.World.Delegations) != 0 {
		t.Errorf("a delegate was named in a closed domain: %v", rg.admin.World.Delegations)
	}
	if _, page = rg.get("/admin/domaines/d1/delegues"); !strings.Contains(page, "This is not in a state that allows it.") {
		t.Errorf("the refusal of a closed domain: %.900s", page)
	}
}

// What a delegate sees of an account's delegations: its own domains by name, the others as a number alone.
func TestADelegateSeesTheDelegationsOfAnAccountItsOwnByNameAndTheOthersCounted(t *testing.T) {
	rg, _ := delegateRig(t)
	rg.admin.World.Delegations = [][2]string{{"d2", "a1"}, {"d1", "a1"}}
	_, acc := rg.get("/admin/comptes/a1")
	if !strings.Contains(acc, `<a href="/admin/domaines/d1">own.example</a>`) || !strings.Contains(acc, "Other domains: 1") ||
		strings.Contains(acc, "other.example") || strings.Contains(acc, "/admin/domaines/d2") {
		t.Errorf("the account page of a delegate: %.2000s", acc)
	}
	// A delegate has no page of delegates.
	if resp, _ := rg.get("/admin/domaines/d1/delegues"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("delegates page for a delegate = %d", resp.StatusCode)
	}
	if _, dom := rg.get("/admin/domaines/d1"); strings.Contains(dom, "/delegues") {
		t.Errorf("a delegate is offered the delegates")
	}
}

// The routes that are the server's alone, by the gesture each one makes: the table is checked against the contract, so that
// a gesture the contract keeps to the server and the console has no route for (or a route that is not kept) is seen.
func TestEveryGestureOfTheServerAloneHasItsRouteKeptToIt(t *testing.T) {
	routes := map[string]struct{ method, path string }{
		"domain-create":      {"POST", "/admin/domaines"},
		"domain-contact":     {"POST", "/admin/domaines/d1/contact"},
		"domain-close":       {"POST", "/admin/domaines/d1/fermer"},
		"domain-reopen":      {"POST", "/admin/domaines/d1/rouvrir"},
		"account-quota":      {"POST", "/admin/comptes/a1/limite"},
		"admins":             {"GET", "/admin/administrateurs"},
		"settings":           {"GET", "/admin/reglages"},
		"delegates":          {"GET", "/admin/domaines/d1/delegues"},
		"delegate-add":       {"POST", "/admin/domaines/d1/delegues/nommer"},
		"delegate-remove":    {"POST", "/admin/domaines/d1/delegues/a1/retirer"},
		"backup-retention":   {"POST", "/admin/reglages/sauvegardes/retention"},
		"store-cold-days":    {"POST", "/admin/reglages/magasin/age"},
		"store-keys":         {"POST", "/admin/reglages/magasin/cles"},
		"backup-target-add":  {"POST", "/admin/reglages/sauvegardes/cible"},
		"backup-target-keys": {"POST", "/admin/reglages/sauvegardes/cles"},
		"backup-start":       {"POST", "/admin/reglages/sauvegardes/mise-en-marche"},
		"backup-move":        {"POST", "/admin/reglages/sauvegardes/deplacer"},
	}
	// The units are read by the home page alone, which a delegate's is not: it has no route of its own.
	noRoute := map[string]bool{"services": true}
	rg, tok := delegateRig(t)
	for _, o := range rg.admin.ops {
		if !rg.admin.serverOnly(o) {
			continue
		}
		if noRoute[o.ID] {
			continue
		}
		rt, ok := routes[o.ID]
		if !ok {
			t.Errorf("%s is the server's alone in the contract, and the table has no route for it", o.ID)
			continue
		}
		var resp *http.Response
		if rt.method == "GET" {
			resp, _ = rg.get(rt.path)
		} else {
			resp, _ = rg.post(rt.path, tok, url.Values{"contact": {"c@example.test"}, "mode": {"none"}, "compte": {"a1"}, "adresse": {"x"}, "jours": {"30"}})
		}
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s (%s) for a delegate = %d", rt.method, rt.path, o.ID, resp.StatusCode)
		}
		if hits(rg, o.ID) != 0 {
			t.Errorf("the console made %s for a delegate", o.ID)
		}
	}
	for id := range routes {
		found := false
		for _, o := range rg.admin.ops {
			found = found || (o.ID == id && rg.admin.serverOnly(o))
		}
		if !found {
			t.Errorf("the table has %s, which the contract does not keep to the server", id)
		}
	}
}

// A session whose token the service no longer knows (the last domain of a delegate closed) ends the token of the core too.
func TestAnEndedSessionEndsTheTokenOfTheCore(t *testing.T) {
	rg, _ := delegateRig(t)
	rg.admin.World.Domains[0].Status = StatusClosed
	resp, _ := rg.get("/admin/domaines")
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/connexion" {
		t.Fatalf("a page after the domain closed = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	rg.core.mu.Lock()
	live := 0
	for _, ok := range rg.core.Tokens {
		if ok {
			live++
		}
	}
	rg.core.mu.Unlock()
	if live != 0 {
		t.Errorf("%d tokens of the core left", live)
	}
}

// The table of the delegates says when each was named, to the minute, and the address of who named it: neither the
// fractions of a second nor an identifier.
func TestTheDelegatesTableSaysWhenAndByWhomInWords(t *testing.T) {
	rg, _ := rootRig(t)
	rg.admin.World.Delegations = [][2]string{{"d1", "a1"}}
	rg.admin.World.NamedBy = "a2" // bob@own.example
	_, page := rg.get("/admin/domaines/d1/delegues")
	if !strings.Contains(page, "2026-12-16 10:00 · bob@own.example") || strings.Contains(page, "10:00:00") || strings.Contains(page, ".899069") || strings.Contains(page, "a2<") {
		t.Errorf("the delegates table: %.1500s", page)
	}
	// A command of root on the server is no account: it is shown as it comes, and no account is asked for it.
	rg.admin.World.NamedBy = "unix:root"
	before := hits(rg, "account")
	if _, page = rg.get("/admin/domaines/d1/delegues"); !strings.Contains(page, "2026-12-16 10:00 · unix:root") {
		t.Errorf("a command of root: %.1500s", page)
	}
	if got := hits(rg, "account"); got != before {
		t.Errorf("%d accounts were asked for unix:root", got-before)
	}
	// Who named it is not an account that is there: no identifier is shown in its place.
	rg.admin.World.NamedBy = "gone"
	if _, page = rg.get("/admin/domaines/d1/delegues"); !strings.Contains(page, "2026-12-16 10:00") || strings.Contains(page, "gone") {
		t.Errorf("an author that is not there: %.1500s", page)
	}
}

// A page that is the answer of a refusal says what the refusal is: the server answered. The page of an alias domain says
// it is one.
func TestThePageOfAnAliasDomainSaysWhatItIsAndNotThatNothingAnswered(t *testing.T) {
	rg, _ := rootRig(t)
	rg.admin.Refuse["domain"] = Refusal{Status: 422, Code: "alias_domain"}
	resp, page := rg.get("/admin/domaines/d1")
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(page, "<title>This domain is an alias") ||
		strings.Contains(page, "did not answer") || !strings.Contains(page, "This domain is another&#39;s alias") {
		t.Errorf("alias domain page = %d %.700s", resp.StatusCode, page)
	}
	// A refusal of another kind is a refusal, and a failure to answer is still one.
	rg.admin.Refuse["domain"] = Refusal{Status: 409, Code: "state"}
	if _, page = rg.get("/admin/domaines/d1"); !strings.Contains(page, "<title>The server refused") {
		t.Errorf("a refusal: %.500s", page)
	}
	rg.admin.Refuse["domain"] = Refusal{Status: 503, Code: "core_down"}
	if _, page = rg.get("/admin/domaines/d1"); !strings.Contains(page, "<title>The server did not answer") {
		t.Errorf("a failure: %.500s", page)
	}
}
