// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"strings"
	"testing"
)

// Closing an account or a domain is asked on a page of its own first: the buttons of the pages of the account and of the
// domain lead to it, and only its button closes.
func TestClosingAnAccountIsConfirmedOnAPageOfItsOwn(t *testing.T) {
	rg, _ := signed(t)
	rg.admin.Answers["account"] = accountDoc("active", "null", "null", "null", "null", "false")
	_, page := rg.get("/admin/comptes/a1")
	if strings.Contains(page, `action="/admin/comptes/a1/fermer"`) || !strings.Contains(page, `href="/admin/comptes/a1/fermer"`) {
		t.Fatalf("the account page closes at once, or does not lead to the confirmation")
	}
	before := len(rg.admin.Hit)
	resp, conf := rg.get("/admin/comptes/a1/fermer")
	if resp.StatusCode != 200 || !strings.Contains(conf, "it leaves the address book and the shares") ||
		!strings.Contains(conf, `action="/admin/comptes/a1/fermer"`) || !strings.Contains(conf, "You will be asked for your password and a code again.") {
		t.Fatalf("confirmation = %d %.800s", resp.StatusCode, conf)
	}
	for _, id := range rg.admin.Hit[before:] {
		if id == "account-close" {
			t.Fatalf("the confirmation page closed the account")
		}
	}
	// A closed account, or an administrator's, has nothing to confirm: back to its page.
	rg.admin.Answers["account"] = accountDoc("closed", `"2026-12-16T00:00:00Z"`, `"active"`, "null", "null", "false")
	if resp, _ = rg.get("/admin/comptes/a1/fermer"); resp.StatusCode != 303 || resp.Header.Get("Location") != "/admin/comptes/a1" {
		t.Errorf("a closed account: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if resp, _ = rg.get("/admin/comptes/..%2Fx/fermer"); resp.StatusCode != 404 {
		t.Errorf("a bad id: %d", resp.StatusCode)
	}
}

func TestClosingADomainIsConfirmedOnAPageOfItsOwn(t *testing.T) {
	rg, _ := signed(t)
	rg.admin.Answers["domain"] = domainDoc
	rg.admin.Answers["accounts"] = `{"accounts":[],"next":null}`
	_, page := rg.get("/admin/domaines/d1")
	if strings.Contains(page, `action="/admin/domaines/d1/fermer"`) || !strings.Contains(page, `href="/admin/domaines/d1/fermer"`) {
		t.Fatalf("the domain page closes at once, or does not lead to the confirmation")
	}
	before := len(rg.admin.Hit)
	resp, conf := rg.get("/admin/domaines/d1/fermer")
	if resp.StatusCode != 200 || !strings.Contains(conf, "it is deleted when its month is over, unless it is reopened") || !strings.Contains(conf, `action="/admin/domaines/d1/fermer"`) {
		t.Fatalf("confirmation = %d %.800s", resp.StatusCode, conf)
	}
	for _, id := range rg.admin.Hit[before:] {
		if id == "domain-close" {
			t.Fatalf("the confirmation page closed the domain")
		}
	}
	rg.admin.Answers["domain"] = strings.Replace(domainDoc, `"status":"active"`, `"status":"closed"`, 1)
	if resp, _ = rg.get("/admin/domaines/d1/fermer"); resp.StatusCode != 303 || resp.Header.Get("Location") != "/admin/domaines/d1" {
		t.Errorf("a closed domain: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
}
