// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// signed gives a rig with an administrator signed in, and the CSRF token of his session.
func signed(t *testing.T) (*rig, string) {
	t.Helper()
	rg := newRig(t)
	rg.admin.Answers["domain"] = domainDoc // the pages that make an address in a domain read its name
	rg.signIn("root@example.test", "right")
	_, home := rg.get("/admin/")
	return rg, tokenOf(t, home)
}

// signedWithFactor is signed(t) for an administrator who has a second factor: the code is asked at the sign-in, and given.
func signedWithFactor(t *testing.T) (*rig, string) {
	t.Helper()
	rg := newRig(t)
	rg.admin.Answers["domain"] = domainDoc
	rg.core.Factor["root@example.test"] = "123456"
	_, page := rg.signIn("root@example.test", "right")
	if resp, _ := rg.post("/admin/connexion/code", tokenOf(t, page), url.Values{"code": {"123456"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("the code of the sign-in = %d", resp.StatusCode)
	}
	_, home := rg.get("/admin/")
	return rg, tokenOf(t, home)
}

func (rg *rig) last() (string, string) {
	rg.admin.mu.Lock()
	defer rg.admin.mu.Unlock()
	n := len(rg.admin.Hit)
	if n == 0 {
		return "", ""
	}
	return rg.admin.Hit[n-1], rg.admin.Bodies[n-1]
}

func TestTheDomainsAreListedAPageAtATime(t *testing.T) {
	rg, _ := signed(t)
	rg.admin.Answers["domains"] = `{"domains":[{"id":"d1","name":"example.test","status":"active","alias_of":null,"closing":false,"accounts":3},
	 {"id":"d2","name":"alias.test","status":"active","alias_of":"example.test","closing":false,"accounts":0},
	 {"id":"d3","name":"<script>x</script>.test","status":"active","alias_of":null,"closing":true,"accounts":1}],"next":"cursor/1"}`
	resp, page := rg.get("/admin/domaines")
	if resp.StatusCode != 200 || !strings.Contains(page, `href="/admin/domaines/d1"`) || !strings.Contains(page, "example.test") || !strings.Contains(page, "alias.test") {
		t.Fatalf("domains = %d %.400s", resp.StatusCode, page)
	}
	if strings.Contains(page, "<script>x") || !strings.Contains(page, "&lt;script&gt;") {
		t.Errorf("a name is not escaped")
	}
	if !strings.Contains(page, "?after=cursor%2f1") && !strings.Contains(page, "?after=cursor%2F1") {
		t.Errorf("no link to the next page: %.600s", page)
	}
	rg.get("/admin/domaines?after=cursor%2F1")
	if q := rg.admin.Seen[len(rg.admin.Seen)-1].URL.RawQuery; q != "after=cursor%2F1" {
		t.Errorf("the page asked %q", q)
	}
}

func TestADomainIsCreatedOrTheFormComesBackWithTheSentence(t *testing.T) {
	rg, tok := signed(t)
	rg.admin.Answers["domain-create"] = `{"domain":"new.test","id":"d9","changed":true,"status":"active","client":[],"client_addresses":0,"left_in_domain":0,"warning":"","support_warning":""}`
	resp, _ := rg.post("/admin/domaines", tok, url.Values{"nom": {"new.test"}, "contact": {"c@example.test"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/domaines/d9" {
		t.Fatalf("create = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if id, body := rg.last(); id != "domain-create" || !strings.Contains(body, `"contact":"c@example.test"`) {
		t.Errorf("sent %s %s", id, body)
	}
	rg.admin.Refuse["domain-create"] = Refusal{Status: 409, Code: "exists"}
	resp, page := rg.post("/admin/domaines", tok, url.Values{"nom": {"dup.test"}})
	if resp.StatusCode != 409 || !strings.Contains(page, "This already exists.") || !strings.Contains(page, `value="dup.test"`) {
		t.Errorf("exists = %d %.300s", resp.StatusCode, page)
	}
}

func TestADomainPageShowsItsAccountsAndOffersWhatItsStateAllows(t *testing.T) {
	rg, tok := signed(t)
	rg.admin.Answers["domain"] = `{"domain":"example.test","id":"d1","changed":false,"status":"active","closed_at":null,"delete_after":null,"contract_contact":"c@example.test","client":[],"client_addresses":0,"left_in_domain":0,"warning":"","support_warning":""}`
	rg.admin.Answers["accounts"] = `{"accounts":[{"id":"a1","address":"alice@example.test","display_name":"Alice","status":"active"}],"next":null}`
	_, page := rg.get("/admin/domaines/d1")
	for _, want := range []string{"alice@example.test", "/admin/domaines/d1/fermer", "/admin/domaines/d1/comptes", `value="c@example.test"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the domain page lacks %q", want)
		}
	}
	if strings.Contains(page, "/rouvrir") {
		t.Errorf("an open domain offers to reopen")
	}
	rg.admin.Answers["domain"] = strings.Replace(rg.admin.Answers["domain"], `"status":"active","closed_at":null,"delete_after":null`, `"status":"closed","closed_at":"2026-12-01T00:00:00Z","delete_after":"2027-01-01T00:00:00Z"`, 1)
	_, page = rg.get("/admin/domaines/d1")
	if !strings.Contains(page, "/admin/domaines/d1/rouvrir") || strings.Contains(page, "/admin/domaines/d1/fermer") || strings.Contains(page, "/admin/domaines/d1/comptes") {
		t.Errorf("a closed domain: reopen, not close, and no new account: %.800s", page)
	}
	// A domain that is not there is a 404 with the service's sentence.
	rg.admin.Refuse["domain"] = Refusal{Status: 404, Code: "not_found"}
	if resp, _ := rg.get("/admin/domaines/zz"); resp.StatusCode != 404 {
		t.Errorf("an unknown domain = %d", resp.StatusCode)
	}
	_ = tok
}

func TestAnIdentifierThatTheCoreWouldNotMakeIsNotFoundAndNeverAsked(t *testing.T) {
	rg, tok := signed(t)
	before := len(rg.admin.Hit)
	for _, p := range []string{"/admin/comptes/a%2F..%2Fb", "/admin/domaines/%3Cscript%3E", "/admin/comptes/a%20b"} {
		if resp, _ := rg.get(p); resp.StatusCode != 404 {
			t.Errorf("GET %s = %d", p, resp.StatusCode)
		}
	}
	if resp, _ := rg.post("/admin/comptes/a%2F..%2Fb/verrouiller", tok, nil); resp.StatusCode != 404 {
		t.Errorf("POST with a bad id = %d", resp.StatusCode)
	}
	if len(rg.admin.Hit) != before {
		t.Errorf("the service was asked with a bad identifier: %v", rg.admin.Hit[before:])
	}
}

const accountJSON = `{"id":"a1","domain":"d1","address":"alice@example.test","aliases":["a2@example.test"],"display_name":"Alice","status":"%s","created_at":"2026-01-01T00:00:00Z",
 "closed_at":%s,"closed_from":%s,"factor_since":%s,"app_passwords":2,"password_set":"2026-02-02T00:00:00Z","locked_until":%s,"admin":%s,"changed":true}`

func accountDoc(status, closedAt, closedFrom, factor, lockedUntil, admin string) string {
	parts := strings.Split(accountJSON, "%s")
	vals := []string{status, closedAt, closedFrom, factor, lockedUntil, admin}
	var b strings.Builder
	for i, p := range parts {
		b.WriteString(p)
		if i < len(vals) {
			b.WriteString(vals[i])
		}
	}
	return b.String()
}

func TestAnAccountPageOffersTheGesturesItsStateAllows(t *testing.T) {
	rg, _ := signed(t)
	has := func(page string, paths ...string) {
		t.Helper()
		for _, p := range paths {
			if !strings.Contains(page, "/admin/comptes/a1/"+p) {
				t.Errorf("the page lacks %s", p)
			}
		}
	}
	lacks := func(page string, paths ...string) {
		t.Helper()
		for _, p := range paths {
			if strings.Contains(page, "/admin/comptes/a1/"+p) {
				t.Errorf("the page offers %s", p)
			}
		}
	}
	rg.admin.Answers["account"] = accountDoc("active", "null", "null", `"2026-03-03T00:00:00Z"`, "null", "false")
	_, page := rg.get("/admin/comptes/a1")
	has(page, "verrouiller", "fermer", "facteur", "nom", "mot-de-passe", "alias")
	lacks(page, "deverrouiller", "rouvrir")
	if !strings.Contains(page, "a2@example.test") || !strings.Contains(page, "alias/retirer") {
		t.Errorf("the aliases: %.300s", page)
	}

	// Locked, and with no second factor: unlock; no way to remove a factor it has not.
	rg.admin.Answers["account"] = accountDoc("locked", "null", "null", "null", "null", "false")
	_, page = rg.get("/admin/comptes/a1")
	has(page, "deverrouiller", "fermer")
	lacks(page, "verrouiller\"", "facteur", "rouvrir")

	// Active, but its password locked after wrong ones: the two are not the same, and the page says the second.
	rg.admin.Answers["account"] = accountDoc("active", "null", "null", "null", `"2026-12-17T10:00:00Z"`, "false")
	_, page = rg.get("/admin/comptes/a1")
	if !strings.Contains(page, "Password locked until") || !strings.Contains(page, "2026-12-17 10:00:00") {
		t.Errorf("locked_until is not shown: %.500s", page)
	}

	// Closed, state kept: reopen with no choice. Closed, none kept: reopen asks which.
	rg.admin.Answers["account"] = accountDoc("closed", `"2026-12-01T00:00:00Z"`, `"locked"`, "null", "null", "false")
	_, page = rg.get("/admin/comptes/a1")
	has(page, "rouvrir")
	lacks(page, "fermer", "mot-de-passe")
	if strings.Contains(page, `name="etat"`) {
		t.Errorf("a closed account that kept its state is asked which state")
	}
	rg.admin.Answers["account"] = accountDoc("closed", `"2026-12-01T00:00:00Z"`, "null", "null", "null", "false")
	_, page = rg.get("/admin/comptes/a1")
	if !strings.Contains(page, `name="etat"`) {
		t.Errorf("a closed account that kept no state is not asked which")
	}

	// An administrator's account is not closed from here.
	rg.admin.Answers["account"] = accountDoc("active", "null", "null", "null", "null", "true")
	_, page = rg.get("/admin/comptes/a1")
	lacks(page, "fermer")
}

func TestAGestureOfAnAccountReachesTheServiceAndComesBackToTheAccount(t *testing.T) {
	rg, tok := signed(t)
	rg.admin.Answers["account-lock"] = accountDoc("locked", "null", "null", "null", "null", "false")
	// Where it goes back to is the account's page, whatever the form says.
	resp, _ := rg.post("/admin/comptes/a1/verrouiller", tok, url.Values{"back": {"https://evil.example/"}, "retour": {"https://evil.example/"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/comptes/a1" {
		t.Fatalf("lock = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if id, _ := rg.last(); id != "account-lock" {
		t.Errorf("the service saw %s", id)
	}
	rg.admin.Answers["account"] = accountDoc("locked", "null", "null", "null", "null", "false")
	_, page := rg.get("/admin/comptes/a1")
	if !strings.Contains(page, "The account alice@example.test is locked.") {
		t.Errorf("the page does not say it: %.600s", page)
	}
	// A refusal comes back as a sentence, on the account's page.
	rg.admin.Refuse["account-lock"] = Refusal{Status: 409, Code: "last_admin"}
	resp, _ = rg.post("/admin/comptes/a1/verrouiller", tok, nil)
	_, page = rg.get("/admin/comptes/a1")
	if resp.Header.Get("Location") != "/admin/comptes/a1" || !strings.Contains(page, "This would leave the server with no administrator.") {
		t.Errorf("last admin: %s %.600s", resp.Header.Get("Location"), page)
	}
	// An alias, and its removal, name the address the form gave.
	rg.admin.Answers["account"] = accountDoc("active", "null", "null", "null", "null", "false")
	rg.admin.Answers["alias-add"] = accountDoc("active", "null", "null", "null", "null", "false")
	rg.post("/admin/comptes/a1/alias", tok, url.Values{"adresse": {"new"}})
	if id, body := rg.last(); id != "alias-add" || !strings.Contains(body, "new@example.test") {
		t.Errorf("alias add: %s %s", id, body)
	}
	rg.admin.Answers["alias-remove"] = accountDoc("active", "null", "null", "null", "null", "false")
	rg.post("/admin/comptes/a1/alias/retirer", tok, url.Values{"adresse": {"a2@example.test"}})
	if id, _ := rg.last(); id != "alias-remove" {
		t.Errorf("alias removal: %s", id)
	}
	if got := rg.admin.Seen[len(rg.admin.Seen)-1].URL.EscapedPath(); got != "/admin/v1/accounts/a1/aliases/a2@example.test" && got != "/admin/v1/accounts/a1/aliases/a2%40example.test" {
		t.Errorf("alias path = %s", got)
	}
}

// Closing an account asks the proof: the gesture waits, and is replayed with the new token.
func TestClosingAnAccountAsksTheProofThenCloses(t *testing.T) {
	rg, tok := signedWithFactor(t)
	rg.admin.Refuse["account-close"] = Refusal{Status: 403, Code: "reauth"}
	resp, _ := rg.post("/admin/comptes/a1/fermer", tok, nil)
	if resp.Header.Get("Location") != "/admin/preuve" {
		t.Fatalf("close = %s", resp.Header.Get("Location"))
	}
	_, proof := rg.get("/admin/preuve")
	if !strings.Contains(proof, "To close this, give your password and a code again.") {
		t.Errorf("the proof page does not say what for: %.500s", proof)
	}
	delete(rg.admin.Refuse, "account-close")
	rg.admin.Answers["account-close"] = accountDoc("closed", `"2026-12-16T00:00:00Z"`, `"active"`, "null", "null", "false")
	resp, _ = rg.post("/admin/preuve", tokenOf(t, proof), url.Values{"motdepasse": {"right"}, "code": {"123456"}})
	if resp.Header.Get("Location") != "/admin/comptes/a1" {
		t.Errorf("after the proof = %s", resp.Header.Get("Location"))
	}
	if id, _ := rg.last(); id != "account-close" {
		t.Errorf("replay = %s", id)
	}
}

func TestAnAccountIsCreatedFromItsDomainAndAWeakPasswordIsNotGivenBack(t *testing.T) {
	rg, tok := signed(t)
	rg.admin.Refuse["account-create"] = Refusal{Status: 422, Code: "weak", Rule: "short", N: 15}
	resp, _ := rg.post("/admin/domaines/d1/comptes", tok, url.Values{"adresse": {"bob"}, "nom": {"Bob"}, "motdepasse": {"hunter2-secret"}})
	if resp.Header.Get("Location") != "/admin/domaines/d1" {
		t.Fatalf("weak create = %s", resp.Header.Get("Location"))
	}
	rg.admin.Answers["domain"] = `{"domain":"example.test","id":"d1","changed":false,"status":"active","closed_at":null,"delete_after":null,"contract_contact":null,"client":[],"client_addresses":0,"left_in_domain":0,"warning":"","support_warning":""}`
	rg.admin.Answers["accounts"] = `{"accounts":[],"next":null}`
	_, page := rg.get("/admin/domaines/d1")
	if !strings.Contains(page, "This password is too short: at least 15 characters.") || strings.Contains(page, "hunter2-secret") {
		t.Errorf("weak: %.700s", page)
	}
	// The form comes back with the address and the name it had, not the password; once.
	if !strings.Contains(page, `value="bob"`) || !strings.Contains(page, `value="Bob"`) {
		t.Errorf("the refused form lost its address or its name: %.900s", page)
	}
	_, page = rg.get("/admin/domaines/d1")
	if strings.Contains(page, `value="bob"`) {
		t.Errorf("the draft is given back twice")
	}
	delete(rg.admin.Refuse, "account-create")
	rg.admin.Answers["account-create"] = accountDoc("active", "null", "null", "null", "null", "false")
	resp, _ = rg.post("/admin/domaines/d1/comptes", tok, url.Values{"adresse": {"bob"}, "motdepasse": {"hunter2-secret"}})
	if resp.Header.Get("Location") != "/admin/comptes/a1" {
		t.Errorf("created = %s", resp.Header.Get("Location"))
	}
}

func TestTheSearchAsksOnlyWhenThereIsSomethingToSearch(t *testing.T) {
	rg, _ := signed(t)
	before := len(rg.admin.Hit)
	rg.get("/admin/recherche")
	if len(rg.admin.Hit) != before {
		t.Errorf("an empty search asked the service")
	}
	rg.admin.Answers["search"] = `{"addresses":[{"address":"alice@example.test","primary":true,"account":"a1","domain":"d1","status":"active"},{"address":"a2@example.test","primary":false,"account":"a1","domain":"d1","status":"active"}]}`
	_, page := rg.get("/admin/recherche?q=al")
	if !strings.Contains(page, `href="/admin/comptes/a1"`) || !strings.Contains(page, "a2@example.test") {
		t.Errorf("search = %.500s", page)
	}
	rg.admin.Answers["search"] = `{"addresses":[]}`
	_, page = rg.get("/admin/recherche?q=zz")
	if !strings.Contains(page, "No address found.") {
		t.Errorf("nothing found is not said")
	}
}

func TestTheAdministratorsTheJournalAndTheSettingsAreRead(t *testing.T) {
	rg, _ := signed(t)
	rg.admin.Answers["admins"] = `{"admins":[{"account":"a9","domain":"d1","address":"root@example.test","status":"active","domain_status":"active","added_at":"2026-01-01T00:00:00Z","added_by":"unix:root"}]}`
	_, page := rg.get("/admin/administrateurs")
	if !strings.Contains(page, "root@example.test") || !strings.Contains(page, "unix:root") {
		t.Errorf("administrators = %.400s", page)
	}
	rg.admin.Answers["journal"] = `{"lines":[{"seq":7,"at":"2026-12-16T10:00:00Z","actor":"a9","gesture":"account-lock","target":"a1","outcome":"done","request":"r1"}],"next":"6"}`
	_, page = rg.get("/admin/journal")
	if !strings.Contains(page, "account-lock") || !strings.Contains(page, "?after=6") {
		t.Errorf("journal = %.400s", page)
	}
	rg.admin.Answers["settings"] = `{"store":{"kind":"filesystem","dir":"/srv/mail","spool":"/srv/spool","s3":{"bucket":"b","region":"r"},"cold_days":null,"id":null,"cold_id":null},"backup":{"state":"on","retention_days":30,"target":{"bucket":"x"}},"db_backup":{"at":"2026-12-16T00:00:00Z"}}`
	_, page = rg.get("/admin/reglages")
	for _, want := range []string{"filesystem", "/srv/mail", "s3.bucket", "retention_days", "target.bucket", "2026-12-16T00:00:00Z"} {
		if !strings.Contains(page, want) {
			t.Errorf("settings lack %q", want)
		}
	}
}

func TestAReadingThatTheServiceRefusesForAToken(t *testing.T) {
	rg, _ := signed(t)
	rg.admin.Refuse["domains"] = Refusal{Status: 401, Code: "token"}
	resp, _ := rg.get("/admin/domaines")
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/connexion" {
		t.Errorf("a dead token on a reading = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
}

// A gesture whose state was there already says so: the service answers changed false.
func TestAGestureThatChangedNothingSaysSo(t *testing.T) {
	rg, tok := signed(t)
	rg.admin.Answers["account-lock"] = strings.Replace(accountDoc("locked", "null", "null", "null", "null", "false"), `"changed":true`, `"changed":false`, 1)
	rg.post("/admin/comptes/a1/verrouiller", tok, nil)
	rg.admin.Answers["account"] = accountDoc("locked", "null", "null", "null", "null", "false")
	_, page := rg.get("/admin/comptes/a1")
	if !strings.Contains(page, "Nothing changed for alice@example.test: it was so already.") || strings.Contains(page, "is locked.") {
		t.Errorf("changed false: %.600s", page)
	}
}

// The contact of a contract is refused when it is in the domain itself: the sentence says it must be outside it.
func TestTheContactInTheDomainItselfIsSaidOutsideIt(t *testing.T) {
	rg, tok := signed(t)
	rg.admin.Refuse["domain-create"] = Refusal{Status: 422, Code: "in_domain"}
	resp, page := rg.post("/admin/domaines", tok, url.Values{"nom": {"new.test"}, "contact": {"c@new.test"}})
	if resp.StatusCode != 422 || !strings.Contains(page, "This address is in the domain itself or in one of its alias domains: the contact of the contract must be outside them.") {
		t.Errorf("in_domain = %d %.400s", resp.StatusCode, page)
	}
}

// The home page says the alerts in progress: none when the core serves and its servers are up; the core that does not
// serve and a server that is down, with the date its state began, when they are.
func TestTheHomeSaysTheAlertsInProgress(t *testing.T) {
	rg := newRig(t)
	if resp, _ := rg.signIn("root@example.test", "right"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("sign in: %d", resp.StatusCode)
	}
	_, page := rg.get("/admin/")
	if !strings.Contains(page, "Alerts in progress") || !strings.Contains(page, "No alert in progress.") {
		t.Errorf("a quiet server: %.600s", page)
	}
	rg.core.mu.Lock()
	rg.core.NotServing = "the base does not answer"
	rg.core.StatusDown = []map[string]any{{"name": "mta", "down": true, "since": "2026-12-16T11:30:00Z"}}
	rg.core.mu.Unlock()
	_, page = rg.get("/admin/")
	for _, want := range []string{"The core is not serving. the base does not answer", "mta is down.", "since 2026-12-16 11:30:00"} {
		if !strings.Contains(page, want) {
			t.Errorf("alerts in progress lack %q: %.800s", want, page)
		}
	}
	if strings.Contains(page, "No alert in progress.") {
		t.Errorf("an alert and none: %.600s", page)
	}
}

// The home says the accounts that have an alert, as /alerts says them: the address (a link to the account), the kind in words (one
// that the console does not know as it comes), since when, until when the lock holds, the clients' prefixes for a global
// administrator; and says when the list is longer or incomplete.
func TestTheHomeSaysTheAccountsWithAnAlert(t *testing.T) {
	rg := newRig(t)
	if resp, _ := rg.signIn("root@example.test", "right"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("sign in: %d", resp.StatusCode)
	}
	_, page := rg.get("/admin/")
	if !strings.Contains(page, "Accounts with an alert") || !strings.Contains(page, "No account with an alert.") {
		t.Errorf("no alert: %.600s", page)
	}
	doc := `{"alerts":[
	 {"domain":"d1","account":"a1","address":"claire@example.test","kind":"password_locked","first_at":"2026-12-16T11:00:00.123456Z","last_at":"2026-12-16T11:59:00Z","events":5,"until":"2026-12-16T12:30:00.5Z","prefixes":["203.0.113.0/24"]},
	 {"domain":"d1","account":"a2","address":"","kind":"something_new","first_at":"2026-12-16T11:30:00Z","last_at":"2026-12-16T11:31:00Z","events":1,"until":null,"prefixes":[]}],
	 "more":true,"partial":true,"read_at":"2026-12-16T12:00:00Z"}`
	rg.core.mu.Lock()
	rg.core.Alerts = &doc
	rg.core.mu.Unlock()
	_, page = rg.get("/admin/")
	for _, want := range []string{`href="/admin/comptes/a1">claire@example.test</a>`, "The password is locked after wrong attempts.", "203.0.113.0/24",
		"2026-12-16 11:00:00", "2026-12-16 12:30:00", `href="/admin/comptes/a2">a2</a>`, ">something_new<", "There are more than 200.",
		"The list is incomplete: read again in a moment."} {
		if !strings.Contains(page, want) {
			t.Errorf("the alerts lack %q: %.1500s", want, page)
		}
	}
	if strings.Contains(page, "No account with an alert.") {
		t.Errorf("alerts and none: %.600s", page)
	}
}

// The fake core refuses as the real one does: another method (405, Allow: GET), another parameter and a domain given twice (400).
func TestTheFakeCoreRefusesAlertsAsTheRealOneDoes(t *testing.T) {
	f, c := newFakeCore(t)
	f.Admins["root@example.test"] = "right"
	ctx := context.Background()
	_, tok, err := c.Login(ctx, "203.0.113.9", "root@example.test", "right")
	if err != nil || tok.Token == "" {
		t.Fatalf("login: %v %+v", err, tok)
	}
	for _, d := range []string{"", "d1"} {
		if _, err := c.Alerts(ctx, "203.0.113.9", tok.Token, d); err != nil {
			t.Errorf("alerts %q: %v", d, err)
		}
	}
	var out AlertList
	for _, c2 := range []struct {
		method, path string
		status       int
	}{{http.MethodPost, "/alerts", http.StatusMethodNotAllowed}, {http.MethodGet, "/alerts?x=1", http.StatusBadRequest},
		{http.MethodGet, "/alerts?domain=a&domain=b", http.StatusBadRequest}} {
		err := c.do(ctx, "203.0.113.9", tok.Token, c2.method, c2.path, nil, &out)
		var rf *Refusal
		if !errors.As(err, &rf) || rf.Status != c2.status {
			t.Errorf("%s %s: %v, want %d", c2.method, c2.path, err, c2.status)
		}
	}
}

// A core that does not know /alerts (an older one) leaves the section out of the home, without a message.
func TestTheHomeLeavesTheAccountAlertsOutOfAnOlderCore(t *testing.T) {
	rg := newRig(t)
	rg.core.NoAlerts = true
	rg.signIn("root@example.test", "right")
	_, page := rg.get("/admin/")
	if strings.Contains(page, "Accounts with an alert") || strings.Contains(page, "This is not there any more.") || !strings.Contains(page, "Alerts in progress") {
		t.Errorf("an older core: %.800s", page)
	}
}

// A delegate has the section too, on its home, for its domains: the core gives it no prefix (null), and none is shown.
func TestTheDelegatesHomeSaysItsAccountsWithAnAlert(t *testing.T) {
	rg, _ := delegateRig(t)
	doc := `{"alerts":[{"domain":"d1","account":"a1","address":"claire@example.test","kind":"factor_blocked","first_at":"2026-12-16T11:00:00Z","last_at":"2026-12-16T11:59:00Z","events":3,"until":null,"prefixes":null}],"more":false,"partial":false,"read_at":"2026-12-16T12:00:00Z"}`
	rg.core.mu.Lock()
	rg.core.Alerts = &doc
	rg.core.mu.Unlock()
	_, page := rg.get("/admin/")
	for _, want := range []string{"Accounts with an alert", `href="/admin/comptes/a1">claire@example.test</a>`, "The second factor is blocked after wrong codes."} {
		if !strings.Contains(page, want) {
			t.Errorf("the delegate's alerts lack %q: %.900s", want, page)
		}
	}
	if strings.Contains(page, "203.0.113") || strings.Contains(page, `class="secondaire">null`) {
		t.Errorf("a prefix shown to a delegate: %.900s", page)
	}
}
