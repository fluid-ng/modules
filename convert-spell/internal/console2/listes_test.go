// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// listDoc is a ListDocument as the service says it: the address, the aliases (JSON), how many members and shares, and changed.
func listDoc(address, aliases string, members, shares int, changed string) string {
	return fmt.Sprintf(`{"id":"l1","domain":"d1","address":%q,"aliases":%s,"display_name":"Staff","description":"All of us","hidden":false,`+
		`"created_at":"2026-12-16T10:00:00Z","members":%d,"expansion":%d,"shares":%d,"changed":%s}`, address, aliases, members, members+2, shares, changed)
}

const domainDoc = `{"domain":"example.test","id":"d1","changed":false,"status":"active","closed_at":null,"delete_after":null,"contract_contact":null,"client":[],"client_addresses":0,"left_in_domain":0,"warning":"","support_warning":""}`

func TestTheListsOfADomainAreShownAPageAtATime(t *testing.T) {
	rg, _ := signed(t)
	rg.admin.Answers["domain"] = domainDoc
	rg.admin.Answers["lists"] = `{"lists":[{"id":"l1","address":"staff@example.test","display_name":"Staff","members":4,"hidden":true},
	 {"id":"l2","address":"<b>x</b>@example.test","display_name":"","members":0,"hidden":false}],"next":"cursor/1"}`
	resp, page := rg.get("/admin/domaines/d1/listes")
	if resp.StatusCode != 200 || !strings.Contains(page, `href="/admin/listes/l1"`) || !strings.Contains(page, "staff@example.test") {
		t.Fatalf("lists = %d %.500s", resp.StatusCode, page)
	}
	if strings.Contains(page, "<b>x</b>") || !strings.Contains(page, "&lt;b&gt;") {
		t.Errorf("an address is not escaped")
	}
	if !strings.Contains(page, "/admin/domaines/d1/listes?after=cursor%2f1") && !strings.Contains(page, "/admin/domaines/d1/listes?after=cursor%2F1") {
		t.Errorf("no link to the next page")
	}
	rg.get("/admin/domaines/d1/listes?after=cursor%2F1")
	if q := rg.admin.Seen[len(rg.admin.Seen)-1].URL.RawQuery; q != "after=cursor%2F1" {
		t.Errorf("the page asked %q", q)
	}
	// The domain page leads to its lists.
	rg.admin.Answers["accounts"] = `{"accounts":[],"next":null}`
	if _, dom := rg.get("/admin/domaines/d1"); !strings.Contains(dom, `href="/admin/domaines/d1/listes"`) {
		t.Errorf("the domain page does not lead to its lists")
	}
}

func TestAListIsCreatedOrTheFormComesBackWithTheSentence(t *testing.T) {
	rg, tok := signed(t)
	rg.admin.Answers["list-create"] = listDoc("staff@example.test", "[]", 0, 0, "true")
	resp, _ := rg.post("/admin/domaines/d1/listes", tok, url.Values{"adresse": {"staff@example.test"}, "nom": {"Staff"}, "description": {"All of us"}, "masquee": {"1"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/listes/l1" {
		t.Fatalf("create = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if id, body := rg.last(); id != "list-create" || body != `{"address":"staff@example.test","description":"All of us","display_name":"Staff","hidden":true}` {
		t.Errorf("sent %s %s", id, body)
	}
	// A refusal: the page of the lists says it, and gives the form back with what was typed, once.
	rg.admin.Refuse["list-create"] = Refusal{Status: 409, Code: "exists"}
	resp, _ = rg.post("/admin/domaines/d1/listes", tok, url.Values{"adresse": {"staff@example.test"}, "nom": {"Staff"}})
	if resp.Header.Get("Location") != "/admin/domaines/d1/listes" {
		t.Fatalf("refused create = %s", resp.Header.Get("Location"))
	}
	rg.admin.Answers["domain"] = domainDoc
	rg.admin.Answers["lists"] = `{"lists":[],"next":null}`
	_, page := rg.get("/admin/domaines/d1/listes")
	if !strings.Contains(page, "This already exists.") || !strings.Contains(page, `value="staff@example.test"`) {
		t.Errorf("refused: %.800s", page)
	}
	if _, again := rg.get("/admin/domaines/d1/listes"); strings.Contains(again, `value="staff@example.test"`) {
		t.Errorf("the draft was given back twice")
	}
}

func TestAListIsShownWithItsAddressesAndItsMembers(t *testing.T) {
	rg, _ := signed(t)
	rg.admin.Answers["list"] = listDoc("staff@example.test", `["all@example.test"]`, 3, 2, "false")
	rg.admin.Answers["list-members"] = `{"members":["a@example.test","<i>b</i>@example.test"],"next":"b@example.test"}`
	resp, page := rg.get("/admin/listes/l1")
	if resp.StatusCode != 200 || !strings.Contains(page, "staff@example.test") || !strings.Contains(page, "all@example.test") || !strings.Contains(page, "a@example.test") {
		t.Fatalf("list = %d %.600s", resp.StatusCode, page)
	}
	if strings.Contains(page, "<i>b</i>") || !strings.Contains(page, "?after=b%40example.test") {
		t.Errorf("a member is not escaped, or the next page is not linked")
	}
	// An id that is not the core's is not there, and nothing was asked.
	before := len(rg.admin.Hit)
	if resp, _ := rg.get("/admin/listes/..%2Fx"); resp.StatusCode != 404 || len(rg.admin.Hit) != before {
		t.Errorf("a bad id: %d, %d calls", resp.StatusCode, len(rg.admin.Hit)-before)
	}
	// The members that do not come are said, the list is shown.
	rg.admin.Refuse["list-members"] = Refusal{Status: 500, Code: "failed"}
	if _, p := rg.get("/admin/listes/l1"); !strings.Contains(p, "staff@example.test") || !strings.Contains(p, "The server could not do it.") {
		t.Errorf("members refused: %.500s", p)
	}
}

// Changing a list asks no proof: the service has none to ask, and the fake refuses only the deletion.
func TestAListIsChangedWithoutAProofAndTheMessageSaysWhenNothingChanged(t *testing.T) {
	rg, tok := signed(t)
	rg.admin.Answers["list-change"] = listDoc("staff@example.test", "[]", 3, 0, "true")
	resp, _ := rg.post("/admin/listes/l1/modifier", tok, url.Values{"nom": {"Staff"}, "description": {""}, "masquee": {"1"}})
	if resp.Header.Get("Location") != "/admin/listes/l1" {
		t.Fatalf("change = %s", resp.Header.Get("Location"))
	}
	if id, body := rg.last(); id != "list-change" || body != `{"display_name":"Staff","description":"","hidden":true}` {
		t.Errorf("sent %s %s", id, body)
	}
	rg.admin.Answers["list"] = listDoc("staff@example.test", "[]", 3, 0, "false")
	rg.admin.Answers["list-members"] = `{"members":[],"next":null}`
	if _, p := rg.get("/admin/listes/l1"); !strings.Contains(p, "The list staff@example.test is changed.") {
		t.Errorf("no message: %.300s", p)
	}
	rg.admin.Answers["list-change"] = listDoc("staff@example.test", "[]", 3, 0, "false")
	rg.post("/admin/listes/l1/modifier", tok, url.Values{"nom": {"Staff"}})
	if _, p := rg.get("/admin/listes/l1"); !strings.Contains(p, "Nothing changed for staff@example.test: it was so already.") {
		t.Errorf("nothing changed is not said: %.400s", p)
	}
}

func TestTheAliasesAndTheMembersOfAListAreAddedAndRemoved(t *testing.T) {
	rg, tok := signed(t)
	rg.admin.Answers["list-alias-add"] = listDoc("staff@example.test", `["all@example.test"]`, 0, 0, "true")
	rg.post("/admin/listes/l1/alias", tok, url.Values{"adresse": {" all@example.test "}})
	if id, body := rg.last(); id != "list-alias-add" || body != `{"address":"all@example.test"}` {
		t.Errorf("alias add: %s %s", id, body)
	}
	rg.admin.Answers["list-alias-remove"] = listDoc("staff@example.test", "[]", 0, 0, "true")
	rg.post("/admin/listes/l1/alias/retirer", tok, url.Values{"adresse": {"all@example.test"}})
	if id, _ := rg.last(); id != "list-alias-remove" {
		t.Errorf("alias removal: %s", id)
	}
	if got := rg.admin.Seen[len(rg.admin.Seen)-1].URL.EscapedPath(); got != "/admin/v1/lists/l1/aliases/all@example.test" && got != "/admin/v1/lists/l1/aliases/all%40example.test" {
		t.Errorf("alias path = %s", got)
	}

	// Members: one or many, typed with spaces, commas or lines, each once; the counts are said.
	rg.admin.Answers["list-members-add"] = `{"added":["a@example.test","b@example.test"],"unchanged":["c@example.test"],"list":` + listDoc("staff@example.test", "[]", 2, 0, "true") + `}`
	rg.post("/admin/listes/l1/membres", tok, url.Values{"adresses": {"a@example.test, b@example.test\nc@example.test  a@example.test"}})
	if id, body := rg.last(); id != "list-members-add" || body != `{"addresses":["a@example.test","b@example.test","c@example.test"]}` {
		t.Errorf("members add: %s %s", id, body)
	}
	rg.admin.Answers["list"] = listDoc("staff@example.test", "[]", 2, 0, "false")
	rg.admin.Answers["list-members"] = `{"members":[],"next":null}`
	if _, p := rg.get("/admin/listes/l1"); !strings.Contains(p, "Members added: 2. Already members: 1.") {
		t.Errorf("counts: %.300s", p)
	}
	// None, or more than the contract takes: said before any call.
	before := len(rg.admin.Hit)
	var many []string
	for i := 0; i < 101; i++ {
		many = append(many, fmt.Sprintf("m%d@example.test", i))
	}
	for _, in := range []string{"  ", strings.Join(many, "\n")} {
		rg.post("/admin/listes/l1/membres", tok, url.Values{"adresses": {in}})
	}
	if len(rg.admin.Hit) != before {
		t.Errorf("a bad set of addresses reached the service")
	}
	if _, p := rg.get("/admin/listes/l1"); !strings.Contains(p, "Give one address, or up to 100.") {
		t.Errorf("not said: %.300s", p)
	}
	// A refusal of the service is a sentence, as for the accounts.
	rg.admin.Refuse["list-members-add"] = Refusal{Status: 422, Code: "self"}
	rg.post("/admin/listes/l1/membres", tok, url.Values{"adresses": {"staff@example.test"}})
	if _, p := rg.get("/admin/listes/l1"); !strings.Contains(p, "A list cannot be its own member.") {
		t.Errorf("self: %.300s", p)
	}
	rg.admin.Answers["list-member-remove"] = listDoc("staff@example.test", "[]", 1, 0, "true")
	rg.post("/admin/listes/l1/membres/retirer", tok, url.Values{"adresse": {"a@example.test"}})
	if id, _ := rg.last(); id != "list-member-remove" {
		t.Errorf("member removal: %s", id)
	}
}

// Deleting a list says what it takes away first, then asks the proof, and goes back to the list's domain, read from the
// service and never from the form.
func TestDeletingAListSaysWhatItTakesThenAsksTheProof(t *testing.T) {
	rg, tok := signed(t)
	rg.core.Factor["root@example.test"] = "123456"
	rg.admin.Answers["list"] = listDoc("staff@example.test", "[]", 12, 3, "false")
	resp, page := rg.get("/admin/listes/l1/supprimer")
	if resp.StatusCode != 200 || !strings.Contains(page, "its 12 members") || !strings.Contains(page, "the 3 shares given to it") ||
		!strings.Contains(page, "leave the other lists that hold them as members") {
		t.Fatalf("confirmation = %d %.700s", resp.StatusCode, page)
	}
	if id, _ := rg.last(); id == "list-delete" {
		t.Fatalf("the page deleted the list")
	}
	rg.admin.Refuse["list-delete"] = Refusal{Status: 403, Code: "reauth"}
	// A form that names another place to go back to is not read.
	resp, _ = rg.post("/admin/listes/l1/supprimer", tok, url.Values{"retour": {"https://evil.example/"}, "domain": {"d9"}})
	if resp.Header.Get("Location") != "/admin/preuve" {
		t.Fatalf("delete = %s", resp.Header.Get("Location"))
	}
	_, proof := rg.get("/admin/preuve")
	if !strings.Contains(proof, "To delete this list, give your password and a code again.") {
		t.Errorf("the proof page does not say what for: %.500s", proof)
	}
	delete(rg.admin.Refuse, "list-delete")
	rg.admin.Answers["list-delete"] = `{"id":"l1","members":12,"shares":3,"changed":true}`
	resp, _ = rg.post("/admin/preuve", tokenOf(t, proof), url.Values{"motdepasse": {"right"}, "code": {"123456"}})
	if resp.Header.Get("Location") != "/admin/domaines/d1/listes" {
		t.Errorf("after the proof = %s", resp.Header.Get("Location"))
	}
	if id, _ := rg.last(); id != "list-delete" {
		t.Errorf("replay = %s", id)
	}
	rg.admin.Answers["domain"] = domainDoc
	rg.admin.Answers["lists"] = `{"lists":[],"next":null}`
	if _, p := rg.get("/admin/domaines/d1/listes"); !strings.Contains(p, "The list staff@example.test is deleted: 12 members and 3 shares went with it.") {
		t.Errorf("message: %.500s", p)
	}
}

// The draft of a refused list is the lists page's: the domain page, opened first, neither takes it nor fills the form of
// an account with the address of the list.
func TestTheDraftOfAListIsNotTheFormOfAnAccount(t *testing.T) {
	rg, tok := signed(t)
	rg.admin.Refuse["list-create"] = Refusal{Status: 409, Code: "exists"}
	rg.post("/admin/domaines/d1/listes", tok, url.Values{"adresse": {"staff@example.test"}, "nom": {"Staff"}})
	rg.admin.Answers["domain"] = domainDoc
	rg.admin.Answers["accounts"] = `{"accounts":[],"next":null}`
	rg.admin.Answers["lists"] = `{"lists":[],"next":null}`
	if _, dom := rg.get("/admin/domaines/d1"); strings.Contains(dom, `value="staff@example.test"`) {
		t.Errorf("the address of the list is in the form of an account")
	}
	if _, lists := rg.get("/admin/domaines/d1/listes"); !strings.Contains(lists, `value="staff@example.test"`) {
		t.Errorf("the draft of the list was lost by opening the domain page")
	}
}
