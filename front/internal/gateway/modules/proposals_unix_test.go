// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build unix

package modules

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/blocks"
	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/fakecore"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// confirmScopes are everyScope and user.confirm.
var confirmScopes = slices.Concat(everyScope, []Scope{ScopeUserConfirm})

// confirming gives goAccount's consent to user.confirm too.
func (c *cworld) confirming() {
	c.put(consentFile(goAccount), c.json(Consents{Account: goAccount, Modules: map[string]Consent{
		testModule: {Scopes: confirmScopes, At: c.now, ProvedAt: c.now, TOTP: true}}}))
}

// fpost sends a request of the webmail on front.sock: the status, the code of a refusal, the answer.
func (c *cworld) fpost(path string, body any) (int, string, map[string]any) {
	c.t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		c.t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	c.front.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(b))))
	got := code(c.t, rec)
	var out map[string]any
	if rec.Code == http.StatusOK && json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		c.t.Fatalf("answer %q", rec.Body)
	}
	return rec.Code, got, out
}

// listedProposals lists the proposals of goAccount's session.
func (c *cworld) listedProposals() []map[string]any {
	c.t.Helper()
	st, got, out := c.fpost(PathProposals, obj{"session": c.goSession})
	if st != http.StatusOK {
		c.t.Fatalf("the list: %d %s", st, got)
	}
	var list []map[string]any
	for _, v := range out["proposals"].([]any) {
		list = append(list, v.(map[string]any))
	}
	return list
}

type proposed struct {
	ID      string    `json:"id"`
	Digest  string    `json:"digest"`
	Expires time.Time `json:"expires"`
}

// proposal is a proposal's body; message "" leaves it out.
func proposal(kind, message, text string) string {
	m := map[string]string{"kind": kind, "text": text}
	if message != "" {
		m["message"] = message
	}
	b, _ := json.Marshal(m)
	return string(b)
}

const replyText = "Merci, je confirme pour jeudi.\n\nBien à vous,\tJeanne"

// A module proposes a reply to a message it reads, and text to insert; the webmail lists both,
// with the core's identifier of the message and the digest of their content, and takes each once.
// Each call writes its line: the fields named, never their values.
func TestProposalWitness(t *testing.T) {
	c := newCatalogWorld(t)
	c.confirming()
	ticket := c.ticket("", confirmScopes...)
	sealed := c.seal(opaque.Message, goAccount, c.seed.Ordinary)
	reply := ok[proposed](c, ticket, "POST", "/v1/proposals", proposal("reply", sealed, replyText))
	if len(reply.ID) != 43 || len(reply.Digest) != 64 || !reply.Expires.Equal(c.now.Add(time.Hour)) {
		t.Fatalf("the reply: %+v", reply)
	}
	message := fakecore.UUID(c.seed.Ordinary)
	if want := digestOfContent("reply", message, replyText); reply.Digest != want {
		t.Fatalf("the digest: %s, %s expected", reply.Digest, want)
	}
	insert := ok[proposed](c, ticket, "POST", "/v1/proposals", proposal("insert_text", "", "Deuxième paragraphe."))
	if c.slots.InUse() != 0 {
		t.Fatalf("%d places towards the core kept", c.slots.InUse())
	}
	// In blocks/1.0, a proposal is a block of its own text: nothing is kept at the gateway for it.
	if _, err := blocks.Parse([]byte(`[{"type":"proposal","text":"Répondre"}]`)); err != nil {
		t.Fatalf("a block of the proposal: %v", err)
	}

	list := c.listedProposals()
	if len(list) != 2 || list[0]["id"] != reply.ID || list[0]["kind"] != "reply" || list[0]["message"] != message ||
		list[0]["text"] != replyText || list[0]["digest"] != reply.Digest || list[0]["module"] != testModule ||
		list[1]["id"] != insert.ID || list[1]["message"] != nil {
		t.Fatalf("the list: %v", list)
	}
	st, got, out := c.fpost(PathProposalTake, obj{"session": c.goSession, "id": reply.ID, "digest": reply.Digest})
	if st != http.StatusOK || out["text"] != replyText || out["message"] != message {
		t.Fatalf("the take: %d %s %v", st, got, out)
	}
	if list := c.listedProposals(); len(list) != 1 || list[0]["id"] != insert.ID {
		t.Fatalf("after the take: %v", list)
	}

	var calls, takes int
	for _, l := range c.written() {
		switch {
		case l.Action == audit.ActionModuleCall && l.Tool == opProposal:
			calls++
			if l.Scope != string(ScopeUserConfirm) || l.Result != audit.ResultOK || l.Items != 1 ||
				l.Account == nil || l.Account.ID != goAccount || l.Target.Name != testModule {
				t.Errorf("a proposal's line: %+v", l)
			}
		case l.Action == audit.ActionModuleProposalTake:
			takes++
			if l.Channel != audit.ChannelWebmail || l.Detail != "kind: reply" || l.Target.Name != testModule {
				t.Errorf("a take's line: %+v", l)
			}
		}
	}
	if calls != 2 || takes != 1 {
		t.Fatalf("%d proposals, %d takes written", calls, takes)
	}
	b, _ := json.Marshal(c.written())
	for _, value := range []string{"je confirme", "paragraphe", sealed, message, reply.ID, reply.Digest} {
		if strings.Contains(string(b), value) {
			t.Fatalf("the audit log holds %q", value)
		}
	}
}

// A12: a proposal serves once; a digest that differs takes nothing, and the proposal stays; another
// account's session finds none.
func TestProposalTakenOnce(t *testing.T) {
	c := newCatalogWorld(t)
	c.confirming()
	p := ok[proposed](c, c.ticket("", confirmScopes...), "POST", "/v1/proposals",
		proposal("insert_text", "", "Un texte."))
	other := digestOfContent("insert_text", "", "Un autre texte.")
	if _, got, _ := c.fpost(PathProposalTake, obj{"session": c.goSession, "id": p.ID, "digest": other}); got !=
		tools.CodeNotFound {
		t.Fatalf("another digest: %s", got)
	}
	session, err := c.tickets.OpenSession(goOther, "autre@example.org", "token-de-l-autre")
	if err != nil {
		t.Fatal(err)
	}
	if _, got, _ := c.fpost(PathProposalTake, obj{"session": session, "id": p.ID, "digest": p.Digest}); got !=
		tools.CodeNotFound {
		t.Fatalf("another account: %s", got)
	}
	_, _, out := c.fpost(PathProposals, obj{"session": session})
	if list, _ := out["proposals"].([]any); len(list) != 0 {
		t.Fatalf("another account's list: %v", out)
	}
	if _, got, _ := c.fpost(PathProposalTake, obj{"session": c.goSession, "id": p.ID, "digest": p.Digest}); got !=
		"" {
		t.Fatalf("witness, the proposal stayed: %s", got)
	}
	if _, got, _ := c.fpost(PathProposalTake, obj{"session": c.goSession, "id": p.ID, "digest": p.Digest}); got !=
		tools.CodeNotFound {
		t.Fatalf("taken again: %s", got)
	}
	for _, q := range []obj{
		{"session": c.goSession, "id": p.ID},
		{"session": c.goSession, "id": p.ID, "digest": strings.ToUpper(p.Digest)},
		{"session": c.goSession, "id": "a/b", "digest": p.Digest},
		{"session": c.goSession, "id": p.ID, "digest": p.Digest, "text": "x"},
	} {
		if _, got, _ := c.fpost(PathProposalTake, q); got != tools.CodeInvalidRequest {
			t.Errorf("%v: %s", q, got)
		}
	}
	if _, got, _ := c.fpost(PathProposals, obj{"session": "inconnue"}); got != tools.CodeUnauthenticated {
		t.Fatalf("a session unknown: %s", got)
	}
}

// What a proposal may be: refused before anything is kept, each written as refused.
func TestProposalShapes(t *testing.T) {
	c := newCatalogWorld(t)
	c.confirming()
	ticket := c.ticket("", confirmScopes...)
	sealed := c.seal(opaque.Message, goAccount, c.seed.Ordinary)
	bell, bidi := string(rune(7)), string(rune(0x202E))
	for _, tc := range []struct {
		name, target, body, want string
	}{
		{"compose", "/v1/proposals", proposal("compose", "", "Bonjour"), tools.CodeInvalidRequest},
		{"event", "/v1/proposals", proposal("event", "", "Jeudi"), tools.CodeInvalidRequest},
		{"no kind", "/v1/proposals", `{"text":"Bonjour"}`, tools.CodeInvalidRequest},
		{"blank", "/v1/proposals", proposal("insert_text", "", " \n\t"), tools.CodeInvalidRequest},
		{"a control", "/v1/proposals", proposal("insert_text", "", "a"+bell+"b"), tools.CodeInvalidRequest},
		{"a bidi control", "/v1/proposals", proposal("insert_text", "", "a"+bidi+"b"), tools.CodeInvalidRequest},
		{"too long", "/v1/proposals", proposal("insert_text", "", strings.Repeat("é", proposalText+1)),
			tools.CodeInvalidRequest},
		{"a reply without message", "/v1/proposals", proposal("reply", "", "Oui"), tools.CodeInvalidRequest},
		{"text with a message", "/v1/proposals", proposal("insert_text", sealed, "Oui"), tools.CodeInvalidRequest},
		{"another name", "/v1/proposals", `{"kind":"insert_text","text":"Oui","to":"x@example.org"}`,
			tools.CodeInvalidRequest},
		{"a name in capitals", "/v1/proposals", `{"Kind":"insert_text","text":"Oui"}`, tools.CodeInvalidRequest},
		{"a name twice", "/v1/proposals", `{"kind":"reply","kind":"insert_text","text":"Oui"}`,
			tools.CodeInvalidRequest},
		{"after the object", "/v1/proposals", `{"kind":"insert_text","text":"Oui"} {}`, tools.CodeInvalidRequest},
		{"a query", "/v1/proposals?x=1", proposal("insert_text", "", "Oui"), tools.CodeInvalidRequest},
		// A3: another account's message; a message outside the perimeter; one that does not open.
		{"another account's message", "/v1/proposals",
			proposal("reply", c.seal(opaque.Message, goOther, c.other.Ordinary), "Oui"), tools.CodeNotFound},
		{"outside the perimeter", "/v1/proposals",
			proposal("reply", c.seal(opaque.Message, goAccount, c.seed.Junk), "Oui"), tools.CodeNotFound},
		{"not an identifier", "/v1/proposals", proposal("reply", "msg_x", "Oui"), tools.CodeNotFound},
		{"witness", "/v1/proposals", proposal("reply", sealed, "Oui"), ""},
	} {
		if got := c.code(ticket, "POST", tc.target, tc.body); got != tc.want {
			t.Errorf("%s: %s, %s expected", tc.name, got, tc.want)
		}
	}
	r := httptest.NewRequest("POST", "/v1/proposals", strings.NewReader(proposal("insert_text", "", "Oui")))
	r.Header.Set("Content-Type", "text/plain")
	r.Header.Set("Authorization", "Ticket "+ticket)
	rec := httptest.NewRecorder()
	c.api.ServeHTTP(rec, r.WithContext(context.WithValue(r.Context(), peerKey{}, Peer{UID: testUID, PID: 77})))
	if got := code(t, rec); got != tools.CodeInvalidRequest {
		t.Errorf("text/plain: %s", got)
	}
	// Without user.confirm in the ticket; a reply without mail.read.
	if got := c.code(c.ticket("", everyScope...), "POST", "/v1/proposals", proposal("insert_text", "", "Oui")); got !=
		tools.CodeScopeNotGranted {
		t.Errorf("without user.confirm: %s", got)
	}
	noRead := c.ticket("", ScopeMailSearch, ScopeUserConfirm)
	if got := c.code(noRead, "POST", "/v1/proposals", proposal("reply", sealed, "Oui")); got !=
		tools.CodeScopeNotGranted {
		t.Errorf("a reply without mail.read: %s", got)
	}
	if got := c.code(noRead, "POST", "/v1/proposals", proposal("insert_text", "", "Oui")); got != "" {
		t.Errorf("witness, text without mail.read: %s", got)
	}
	if list := c.listedProposals(); len(list) != 2 {
		t.Fatalf("%d proposals kept, 2 expected", len(list))
	}
	refused := 0
	for _, l := range c.written() {
		if l.Tool == opProposal && l.Result == audit.ResultRefused {
			refused++
		}
	}
	// The table's 17 refusals, text/plain, and the reply without mail.read. The judge's refusal of
	// a ticket without user.confirm names no tool.
	if refused != 19 {
		t.Fatalf("%d refusals written", refused)
	}
}

// Under a ticket bound to a message, a reply goes to that message or its thread alone.
func TestProposalItem(t *testing.T) {
	c := newCatalogWorld(t)
	c.confirming()
	ticket := c.ticket(fakecore.UUID(c.seed.Sent), confirmScopes...)
	if got := c.code(ticket, "POST", "/v1/proposals",
		proposal("reply", c.seal(opaque.Message, goAccount, c.seed.Sent), "Oui")); got != "" {
		t.Fatalf("the item: %s", got)
	}
	if got := c.code(ticket, "POST", "/v1/proposals",
		proposal("reply", c.seal(opaque.Message, goAccount, c.seed.Ordinary), "Oui")); got != tools.CodeNotFound {
		t.Fatalf("outside the item's thread: %s", got)
	}
}

// Three proposals per ticket, twenty per account; an hour each.
func TestProposalBounds(t *testing.T) {
	c := newCatalogWorld(t)
	c.confirming()
	ticket := c.ticket("", confirmScopes...)
	text := proposal("insert_text", "", "Oui")
	for range proposalsByTicket {
		if got := c.code(ticket, "POST", "/v1/proposals", text); got != "" {
			t.Fatalf("witness: %s", got)
		}
	}
	if got := c.code(ticket, "POST", "/v1/proposals", text); got != tools.CodeRateLimited {
		t.Fatalf("a fourth by one ticket: %s", got)
	}
	for n := proposalsByTicket; n < proposalsByAccount; n++ {
		if n%proposalsByTicket == 0 {
			ticket = c.ticket("", confirmScopes...)
		}
		if got := c.code(ticket, "POST", "/v1/proposals", text); got != "" {
			t.Fatalf("proposal %d: %s", n+1, got)
		}
	}
	rec := c.do(c.ticket("", confirmScopes...), "POST", "/v1/proposals", text)
	if got := code(t, rec); got != tools.CodeRateLimited || rec.Header().Get("Retry-After") != "60" {
		t.Fatalf("a 21st: %s, Retry-After %q", got, rec.Header().Get("Retry-After"))
	}
	if list := c.listedProposals(); len(list) != proposalsByAccount {
		t.Fatalf("%d listed", len(list))
	}
	c.now = c.now.Add(time.Hour)
	if list := c.listedProposals(); len(list) != 0 {
		t.Fatalf("an hour later: %d listed", len(list))
	}
	if got := c.code(c.ticket("", confirmScopes...), "POST", "/v1/proposals", text); got != "" {
		t.Fatalf("a new one: %s", got)
	}
}

// A consent withdrawn drops the module's proposals; user.confirm no longer approved hides them, and
// none is taken.
func TestProposalWithdrawn(t *testing.T) {
	c := newCatalogWorld(t)
	c.confirming()
	text := proposal("insert_text", "", "Oui")
	ok[proposed](c, c.ticket("", confirmScopes...), "POST", "/v1/proposals", text)
	ok[proposed](c, c.ticket("", confirmScopes...), "POST", "/v1/proposals", text)
	if _, got, out := c.fpost(PathConsentWithdraw, obj{"session": c.goSession, "module": testModule}); got != "" ||
		out["withdrawn"] != true {
		t.Fatalf("the withdrawal: %s %v", got, out)
	}
	var detail string
	for _, l := range c.written() {
		if l.Action == audit.ActionModuleWithdraw {
			detail = l.Detail
		}
	}
	if detail != "2 tickets ended, 2 proposals dropped" {
		t.Fatalf("the withdrawal's line: %q", detail)
	}
	c.confirming()
	if list := c.listedProposals(); len(list) != 0 {
		t.Fatalf("consented again: %d listed", len(list))
	}

	p := ok[proposed](c, c.ticket("", confirmScopes...), "POST", "/v1/proposals", text)
	c.activate(c.in.manifest, ScopeMailSearch, ScopeMailRead, ScopeContactsRead) // user.confirm withdrawn
	if _, got, _ := c.fpost(PathProposalTake, obj{"session": c.goSession, "id": p.ID, "digest": p.Digest}); got !=
		tools.CodeNotFound {
		t.Fatalf("user.confirm withdrawn: %s", got)
	}
	c.activate(c.in.manifest, confirmScopes...)
	if list := c.listedProposals(); len(list) != 0 {
		t.Fatalf("approved again: %d listed", len(list))
	}
}

// A proposal whose line cannot be written is not kept: the module learns nothing of it, the
// webmail finds none.
func TestProposalAuditWithheld(t *testing.T) {
	c := newCatalogWorld(t)
	c.confirming()
	ticket := c.ticket("", confirmScopes...)
	c.auditErr = errors.New("disque plein")
	if got := c.code(ticket, "POST", "/v1/proposals", proposal("insert_text", "", "Oui")); got !=
		tools.CodeUnavailable {
		t.Fatalf("the line not written: %s", got)
	}
	c.auditErr = nil
	if list := c.listedProposals(); len(list) != 0 {
		t.Fatalf("%d listed", len(list))
	}
	if got := c.code(ticket, "POST", "/v1/proposals", proposal("insert_text", "", "Oui")); got != "" {
		t.Fatalf("witness: %s", got)
	}
}
