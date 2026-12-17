// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build unix

package modules

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/fakecore"
	"github.com/fluid-ng/modules/front/internal/gateway/gocore"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/slots"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// The accounts of the catalogue's world, in the domain the module is offered to: the Go core
// names an account by a uuid.
const (
	goAccount = "0b6c2a1e-0000-4000-8000-0000000000c1"
	goAddress = "essai@example.org"
	goOther   = "0b6c2a1e-0000-4000-8000-0000000000c2"
	goSecret  = "secret-de-synthese"
)

// everyScope are the scopes of the catalogue's module that the account consented to.
var everyScope = []Scope{ScopeMailSearch, ScopeMailRead, ScopeContactsRead, ScopeDirectorySearch, ScopeCalendarRead}

// cworld is the world with the catalogue: fakecore's Go core read by gocore on a Unix socket,
// goAccount seeded with the synthetic mailbox, a card and the directory, its session open with
// its gateway token, and the audit log in memory.
type cworld struct {
	*world
	core      *fakecore.Core
	seed      fakecore.Seeded
	other     fakecore.Seeded
	ids       *opaque.Sealer
	slots     *slots.Slots
	api       *API
	goSession string
	card      string // goAccount's card
	ofOther   string // goOther's card, numbered past goAccount's: fakecore numbers each account apart
	proposals *Proposals
	front     *Front // the webmail's routes, on the same memories

	mu       sync.Mutex
	lines    []audit.Event
	auditErr error
}

func (c *cworld) Record(e audit.Event) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.auditErr != nil {
		return c.auditErr
	}
	c.lines = append(c.lines, e)
	return nil
}

func (c *cworld) written() []audit.Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.lines)
}

func newCatalogWorld(t *testing.T) *cworld {
	t.Helper()
	w := newWorldOf(t, func(m map[string]json.RawMessage) {
		m["scopes"] = json.RawMessage(`{"required":["mail.search","mail.read"],` +
			`"optional":["contacts.read","directory.search","calendar.read","user.confirm"]}`)
	})
	c := &cworld{world: w, core: fakecore.New()}
	c.core.AddAccount(goAccount, goAddress)
	c.core.AddAccount(goOther, "autre@example.org")
	c.seed = fakecore.Seed(c.core, goAccount, goAddress, w.now)
	c.other = fakecore.Seed(c.core, goOther, "autre@example.org", w.now)
	c.card = c.core.AddCard(goAccount, map[string]any{"name": map[string]any{"full": "Jeanne Dupont"},
		"emails": map[string]any{"e": map[string]any{"address": "jd@example.test"}}})
	c.core.AddCard(goOther, map[string]any{"name": map[string]any{"full": "Carte de l'autre"}})
	c.ofOther = c.core.AddCard(goOther, map[string]any{"name": map[string]any{"full": "Jeanne Dupont"}})
	c.core.AddEntry(core.Entry{Kind: core.EntryGroup, Name: "Achats", Address: "achats@example.org"})
	sock := c.core.GoSocket()
	sock.Secret(goAddress, goSecret)
	// A socket's path is short: the test's own directory may not be.
	dir, err := os.MkdirTemp("", "mc")
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		os.RemoveAll(dir)
		t.Fatal(err)
	}
	srv := &http.Server{Handler: sock, ReadHeaderTimeout: 5 * time.Second}
	go srv.Serve(l)
	t.Cleanup(func() {
		srv.Close()
		os.RemoveAll(dir)
	})
	gc, err := gocore.New(gocore.Config{Socket: filepath.Join(dir, "s"), Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	token, err := gc.LoginSecret(context.Background(), goAddress, "", []byte(goSecret))
	if err != nil {
		t.Fatal(err)
	}
	if c.ids, err = opaque.New(bytes.Repeat([]byte{9}, opaque.KeySize)); err != nil {
		t.Fatal(err)
	}
	w.put(consentFile(goAccount), w.json(Consents{Account: goAccount, Modules: map[string]Consent{
		testModule: {Scopes: everyScope, At: w.now, ProvedAt: w.now, TOTP: true}}}))
	if c.goSession, err = w.tickets.OpenSession(goAccount, goAddress, token); err != nil {
		t.Fatal(err)
	}
	c.slots = slots.New(slots.InAll, slots.PerAccount)
	if c.api, err = NewAPI(APIConfig{Tickets: w.tickets, Judge: w.judge, Alert: w.alert, Log: discard,
		Audit: c}); err != nil {
		t.Fatal(err)
	}
	c.proposals = NewProposals(func() time.Time { return w.now })
	catalog, err := NewCatalog(CatalogConfig{Tickets: w.tickets, Core: CoreOf[*gocore.Mailbox](gc), IDs: c.ids,
		Extract: tools.ModelText, Slots: c.slots, Audit: c, Alert: w.alert, Log: discard, Proposals: c.proposals,
		Now: func() time.Time { return w.now }})
	if err != nil {
		t.Fatal(err)
	}
	catalog.Routes(c.api)
	if c.front, err = NewFront(FrontConfig{Tickets: w.tickets, Judge: w.judge, Core: fakeCore{}, IDs: c.ids,
		Audit: c, Alert: w.alert, Log: discard, Proposals: c.proposals,
		Now: func() time.Time { return w.now }}); err != nil {
		t.Fatal(err)
	}
	return c
}

// ticket gives a ticket of goAccount's session, for these scopes or all it consented to, bound to
// the item, a core identifier, when it is not "". A ticket lives two minutes.
func (c *cworld) ticket(item string, scopes ...Scope) string {
	c.t.Helper()
	if len(scopes) == 0 {
		scopes = everyScope
	}
	ticket, _, err := c.tickets.Issue(c.goSession, Mandate{Module: testModule, UID: testUID, Scopes: scopes,
		Purpose: PurposePanel, Item: item})
	if err != nil {
		c.t.Fatal(err)
	}
	return ticket
}

// do sends a request as the module would; a body goes as application/json.
func (c *cworld) do(ticket, method, target, body string) *httptest.ResponseRecorder {
	var in io.Reader
	if body != "" {
		in = strings.NewReader(body)
	}
	r := httptest.NewRequest(method, target, in)
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set("Authorization", "Ticket "+ticket)
	r = r.WithContext(context.WithValue(r.Context(), peerKey{}, Peer{UID: testUID, PID: 77}))
	rec := httptest.NewRecorder()
	c.api.ServeHTTP(rec, r)
	return rec
}

// ok sends a request that must succeed, and reads its answer into a V.
func ok[V any](c *cworld, ticket, method, target, body string) V {
	c.t.Helper()
	rec := c.do(ticket, method, target, body)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
		c.t.Fatalf("%s %s: %d %s", method, target, rec.Code, rec.Body)
	}
	var v V
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		c.t.Fatal(err)
	}
	return v
}

// code is the code of a refusal, its form checked; "" for an answer.
func (c *cworld) code(ticket, method, target, body string) string {
	c.t.Helper()
	return code(c.t, c.do(ticket, method, target, body))
}

// seal seals a fakecore identifier as the Go core names it.
func (c *cworld) seal(kind opaque.Kind, account, id string) string {
	return c.ids.Seal(kind, account, fakecore.UUID(id))
}

type listed struct {
	Items []struct {
		ID     string `json:"id"`
		Thread string `json:"thread"`
		Name   string `json:"name"`
	} `json:"items"`
	Next string `json:"next"`
}

func sameJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// Every route of the catalogue, under one ticket: each answers, and writes one line of the audit
// log, with its tool, the account and the module, and the fields of a search without their values.
func TestCatalogWitness(t *testing.T) {
	c := newCatalogWorld(t)
	ticket := c.ticket("")
	me := ok[map[string]any](c, ticket, "GET", "/v1/me", "")
	if me["account"] != c.ids.Seal(opaque.Account, goAccount, goAccount) || me["address"] != goAddress ||
		me["locale"] != "" || me["timezone"] != "" || me["mode"] != "ticket" || me["purpose"] != "panel" ||
		me["item"] != nil {
		t.Fatalf("/v1/me: %v", me)
	}
	if !sameJSON(me["scopes"], everyScope) {
		t.Fatalf("/v1/me scopes: %v", me["scopes"])
	}
	want := map[string]any{"mail": "read", "contacts": "read", "directory": "read", "calendar": false}
	if caps := ok[map[string]any](c, ticket, "GET", "/v1/capabilities", ""); !sameJSON(caps, want) ||
		!sameJSON(me["capabilities"], want) {
		t.Fatalf("capabilities: %v, in /v1/me %v", caps, me["capabilities"])
	}
	found := ok[listed](c, ticket, "POST", "/v1/mail/search", `{"text":"Rendez-vous","limit":50}`)
	if len(found.Items) != 2 {
		t.Fatalf("search: %+v", found)
	}
	if folders := ok[listed](c, ticket, "GET", "/v1/mail/folders", ""); len(folders.Items) == 0 {
		t.Fatal("no folder")
	}
	msg := ok[map[string]any](c, ticket, "GET", "/v1/mail/messages/"+found.Items[0].ID, "")
	if msg["text"] == "" || msg["id"] != found.Items[0].ID {
		t.Fatalf("read: %v", msg)
	}
	if th := ok[listed](c, ticket, "GET", "/v1/mail/threads/"+found.Items[0].Thread, ""); len(th.Items) != 2 {
		t.Fatalf("thread: %+v", th)
	}
	cards := ok[listed](c, ticket, "POST", "/v1/contacts/search", `{"text":"dupont"}`)
	if len(cards.Items) != 1 || cards.Items[0].ID != c.seal(opaque.Contact, goAccount, c.card) {
		t.Fatalf("contacts: %+v", cards)
	}
	card := ok[map[string]any](c, ticket, "GET", "/v1/contacts/"+cards.Items[0].ID, "")
	if card["name"] != "Jeanne Dupont" {
		t.Fatalf("contact: %v", card)
	}
	dir := ok[listed](c, ticket, "POST", "/v1/directory/search", `{"text":"achats"}`)
	if len(dir.Items) != 1 || dir.Items[0].Name != "Achats" {
		t.Fatalf("directory: %+v", dir)
	}

	lines := c.written()
	called := []string{opMe, opCapabilities, tools.NameSearch, tools.NameFolders, tools.NameRead, tools.NameThread,
		tools.NameContactsSearch, tools.NameContactsRead, tools.NameDirectorySearch}
	if len(lines) != len(called) {
		t.Fatalf("%d lines for %d calls: %+v", len(lines), len(called), lines)
	}
	for i, l := range lines {
		if l.Action != audit.ActionModuleCall || l.Tool != called[i] || l.Result != audit.ResultOK ||
			l.Account == nil || l.Account.ID != goAccount || l.Target == nil || l.Target.Name != testModule {
			t.Errorf("line %d: %+v", i, l)
		}
	}
	if s := lines[2]; s.Scope != string(ScopeMailSearch) || !slices.Equal(s.Fields, []string{"text"}) ||
		s.Items != 2 || s.Bytes == 0 {
		t.Errorf("the search's line: %+v", s)
	}
	b, _ := json.Marshal(lines)
	for _, value := range []string{"Rendez-vous", "dupont", "achats", "Jeanne"} {
		if bytes.Contains(b, []byte(value)) {
			t.Errorf("the audit log holds %q", value)
		}
	}
}

// A3: an identifier of another account is not found, as an identifier that does not exist; this
// account's own is served.
func TestCatalogOtherAccount(t *testing.T) {
	c := newCatalogWorld(t)
	ticket := c.ticket("")
	own := "/v1/mail/messages/" + c.seal(opaque.Message, goAccount, c.seed.Ordinary)
	if got := c.code(ticket, "GET", own, ""); got != "" {
		t.Fatalf("witness: %s", got)
	}
	for name, target := range map[string]string{
		"a message":                "/v1/mail/messages/" + c.seal(opaque.Message, goOther, c.other.Ordinary),
		"a thread":                 "/v1/mail/threads/" + c.seal(opaque.Thread, goOther, "-"+c.other.Ordinary),
		"a card":                   "/v1/contacts/" + c.seal(opaque.Contact, goOther, c.ofOther),
		"its card, sealed for us":  "/v1/contacts/" + c.seal(opaque.Contact, goAccount, c.ofOther),
		"a message's id as a card": "/v1/contacts/" + c.seal(opaque.Message, goAccount, c.seed.Ordinary),
		"made up":                  "/v1/mail/messages/msg_AAAA",
	} {
		if got := c.code(ticket, "GET", target, ""); got != tools.CodeNotFound {
			t.Errorf("%s: %s", name, got)
		}
	}
	theirs := `{"folders":["` + c.seal(opaque.Folder, goOther, fakecore.InboxID) + `"]}`
	if got := c.code(ticket, "POST", "/v1/mail/search", theirs); got != tools.CodeNotFound {
		t.Errorf("another account's folder: %s", got)
	}
}

// The agenda: consented and judged for its scope, then missing; outside the manifest, refused. A
// call refused by the judge has its line too, with the scope it asked.
func TestCatalogCalendar(t *testing.T) {
	c := newCatalogWorld(t)
	ticket := c.ticket("")
	for _, target := range []string{"/v1/calendar/events", "/v1/calendar/events/evt_x"} {
		if got := c.code(ticket, "GET", target, ""); got != tools.CodeCapabilityMissing {
			t.Errorf("%s: %s", target, got)
		}
	}
	if got := c.code(ticket, "POST", "/v1/calendar/freebusy", `{}`); got != tools.CodeScopeNotGranted {
		t.Errorf("freebusy, outside the manifest: %s", got)
	}
	narrow := c.ticket("", ScopeMailSearch)
	for _, target := range []string{"/v1/calendar/events", "/v1/mail/messages/msg_x", "/v1/contacts/ctc_x"} {
		if got := c.code(narrow, "GET", target, ""); got != tools.CodeScopeNotGranted {
			t.Errorf("%s under mail.search: %s", target, got)
		}
	}
	lines := c.written()
	if len(lines) != 6 {
		t.Fatalf("%d lines: %+v", len(lines), lines)
	}
	if first := lines[0]; first.Tool != opCalendar || first.Code != tools.CodeCapabilityMissing ||
		first.Scope != string(ScopeCalendarRead) {
		t.Errorf("the agenda's line: %+v", first)
	}
	last := lines[5]
	if last.Action != audit.ActionModuleCall || last.Scope != string(ScopeContactsRead) ||
		last.Result != audit.ResultRefused || last.Code != tools.CodeScopeNotGranted || last.Account == nil ||
		last.Account.ID != goAccount || last.Target == nil || last.Target.Name != testModule {
		t.Errorf("the judge's refusal: %+v", last)
	}
}

// A route takes what it names and nothing else: no query but max_chars on a message, a body in
// JSON with the tool's names, 1 MiB at most.
func TestCatalogShapes(t *testing.T) {
	c := newCatalogWorld(t)
	ticket := c.ticket("")
	msg := "/v1/mail/messages/" + c.seal(opaque.Message, goAccount, c.seed.Ordinary)
	m := ok[map[string]any](c, ticket, "GET", msg+"?max_chars=100", "")
	if text, _ := m["text"].(string); !strings.Contains(text, "On se retrouve lundi") {
		t.Fatalf("max_chars: %q", text)
	}
	for name, try := range map[string][3]string{
		"a query on folders":     {"GET", "/v1/mail/folders?x=1", ""},
		"a query on me":          {"GET", "/v1/me?x=1", ""},
		"another query":          {"GET", msg + "?limit=1", ""},
		"max_chars twice":        {"GET", msg + "?max_chars=100&max_chars=200", ""},
		"max_chars not a number": {"GET", msg + "?max_chars=cent", ""},
		"max_chars with a plus":  {"GET", msg + "?max_chars=%2B100", ""},
		"max_chars too small":    {"GET", msg + "?max_chars=99", ""},
		"a query on a thread":    {"GET", "/v1/mail/threads/thr_x?max_chars=100", ""},
		"an unknown field":       {"POST", "/v1/mail/search", `{"query":"in:junk"}`},
		"a name twice":           {"POST", "/v1/mail/search", `{"text":"a","text":"b"}`},
		"not an object":          {"POST", "/v1/contacts/search", `["a"]`},
		"a query on a search":    {"POST", "/v1/directory/search?text=a", `{}`},
		"thirty-three words":     {"POST", "/v1/contacts/search", `{"text":"` + strings.Repeat("a ", 33) + `"}`},
		"a limit past 50":        {"POST", "/v1/directory/search", `{"limit":51}`},
	} {
		if got := c.code(ticket, try[0], try[1], try[2]); got != tools.CodeInvalidRequest {
			t.Errorf("%s: %s", name, got)
		}
	}
	r := httptest.NewRequest("POST", "/v1/mail/search", strings.NewReader(`{}`))
	r.Header.Set("Content-Type", "text/plain")
	r.Header.Set("Authorization", "Ticket "+ticket)
	r = r.WithContext(context.WithValue(r.Context(), peerKey{}, Peer{UID: testUID, PID: 77}))
	rec := httptest.NewRecorder()
	c.api.ServeHTTP(rec, r)
	if got := code(t, rec); got != tools.CodeInvalidRequest {
		t.Errorf("text/plain: %s", got)
	}
	huge := `{"text":"` + strings.Repeat("a", MaxBody) + `"}`
	if got := c.code(ticket, "POST", "/v1/mail/search", huge); got != tools.CodePayloadTooLarge {
		t.Errorf("past 1 MiB: %s", got)
	}
}

// A17, the gateway's part: an account's calls through a module are 60 a minute, refused ones
// included, then refused with Retry-After until the minute gives one back. The places towards the
// core that the door holds leave none to the module, which waits; /v1/me needs none.
func TestCatalogCaps(t *testing.T) {
	c := newCatalogWorld(t)
	ticket := c.ticket("")
	for i := range userPerMinute {
		target := "/v1/mail/folders"
		if i%2 == 1 {
			target += "?refused=1" // refused, and counted
		}
		c.do(ticket, "GET", target, "")
	}
	rec := c.do(ticket, "POST", "/v1/mail/search", `{}`)
	if got := code(t, rec); got != tools.CodeRateLimited || rec.Header().Get("Retry-After") != "1" {
		t.Fatalf("the 61st call: %s, Retry-After %q", got, rec.Header().Get("Retry-After"))
	}
	c.now = c.now.Add(time.Second)
	if got := c.code(ticket, "GET", "/v1/mail/folders", ""); got != "" {
		t.Fatalf("a second later: %s", got)
	}

	c.now = c.now.Add(time.Minute)
	ticket = c.ticket("")
	for range slots.PerAccount {
		if !c.slots.Enter(goAccount) {
			t.Fatal("the door's places refused")
		}
	}
	rec = c.do(ticket, "GET", "/v1/mail/folders", "")
	if got := code(t, rec); got != tools.CodeRateLimited || rec.Header().Get("Retry-After") != "1" {
		t.Fatalf("no place towards the core: %s, Retry-After %q", got, rec.Header().Get("Retry-After"))
	}
	if got := c.code(ticket, "GET", "/v1/me", ""); got != "" {
		t.Fatalf("/v1/me reads nothing of the core: %s", got)
	}
	for range slots.PerAccount {
		c.slots.Leave(goAccount)
	}
	if got := c.code(ticket, "GET", "/v1/mail/folders", ""); got != "" || c.slots.InUse() != 0 {
		t.Fatalf("places given back: %s, %d taken", got, c.slots.InUse())
	}
}

// A route out of the ticket's scopes, called without end, is counted in the caps like any call:
// past them, it is refused for them, the routes in its scopes with it, and each refusal is written.
func TestCatalogJudgeRefusalsCounted(t *testing.T) {
	c := newCatalogWorld(t)
	ticket := c.ticket("", ScopeMailSearch)
	for i := range userPerMinute {
		if got := c.code(ticket, "GET", "/v1/mail/messages/msg_x", ""); got != tools.CodeScopeNotGranted {
			t.Fatalf("call %d out of the scopes: %s", i+1, got)
		}
	}
	for _, target := range []string{"/v1/mail/messages/msg_x", "/v1/mail/folders"} {
		rec := c.do(ticket, "GET", target, "")
		if got := code(t, rec); got != tools.CodeRateLimited || rec.Header().Get("Retry-After") != "1" {
			t.Fatalf("%s past the caps: %s, Retry-After %q", target, got, rec.Header().Get("Retry-After"))
		}
	}
	lines := c.written()
	if len(lines) != userPerMinute+2 {
		t.Fatalf("%d lines for %d calls", len(lines), userPerMinute+2)
	}
	if first := lines[0]; first.Result != audit.ResultRefused || first.Code != tools.CodeScopeNotGranted ||
		first.Scope != string(ScopeMailRead) {
		t.Errorf("the judge's refusal: %+v", first)
	}
	if past := lines[userPerMinute]; past.Result != audit.ResultRefused || past.Code != tools.CodeRateLimited ||
		past.Scope != string(ScopeMailRead) {
		t.Errorf("the judge's refusal past the caps: %+v", past)
	}
	c.now = c.now.Add(time.Second)
	if got := c.code(ticket, "GET", "/v1/mail/folders", ""); got != "" {
		t.Fatalf("a second later: %s", got)
	}
}

// A17, a day's bytes: the call that reaches the cap is answered and raises the alert, once; the
// next ones wait for the next day, /v1/me too.
func TestCatalogDailyCap(t *testing.T) {
	was := userBytesPerDay
	userBytesPerDay = 1
	t.Cleanup(func() { userBytesPerDay = was })
	c := newCatalogWorld(t)
	ticket := c.ticket("")
	c.alerts = nil
	if got := c.code(ticket, "GET", "/v1/mail/folders", ""); got != "" {
		t.Fatalf("the call that reaches the cap: %s", got)
	}
	for _, target := range []string{"/v1/mail/folders", "/v1/me"} {
		rec := c.do(ticket, "GET", target, "")
		if got := code(t, rec); got != tools.CodeQuotaExceeded || rec.Header().Get("Retry-After") != "43200" {
			t.Fatalf("%s past the cap: %s, Retry-After %q", target, got, rec.Header().Get("Retry-After"))
		}
	}
	if len(c.alerts) != 1 || !strings.HasPrefix(c.alerts[0], AlertDailyCap+": the module "+testModule+" ") {
		t.Fatalf("alerts: %q", c.alerts)
	}
}

// A17 under load: calls at once give back every place they took, towards the core and in the
// module's own count, refused or answered.
func TestCatalogConcurrent(t *testing.T) {
	was := userPerMinute
	userPerMinute = 1000
	t.Cleanup(func() { userPerMinute = was })
	c := newCatalogWorld(t)
	ticket := c.ticket("")
	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		served int
	)
	for range 64 {
		wg.Go(func() {
			rec := c.do(ticket, "POST", "/v1/mail/search", `{"limit":5}`)
			mu.Lock()
			defer mu.Unlock()
			if rec.Code == http.StatusOK {
				served++
			}
		})
	}
	wg.Wait()
	c.now = c.now.Add(time.Second)
	if got := c.code(ticket, "GET", "/v1/mail/folders", ""); served == 0 || got != "" || c.slots.InUse() != 0 {
		t.Fatalf("%d served, then %s, %d places taken", served, got, c.slots.InUse())
	}
}

// A ticket bound to a message reads that message and its thread; a search stays the consent's, and
// another of its results is not found. /v1/me names the item.
func TestCatalogItem(t *testing.T) {
	c := newCatalogWorld(t)
	ticket := c.ticket(fakecore.UUID(c.seed.Sent))
	me := ok[map[string]any](c, ticket, "GET", "/v1/me", "")
	if me["item"] != c.seal(opaque.Message, goAccount, c.seed.Sent) {
		t.Fatalf("/v1/me item: %v", me["item"])
	}
	if all := ok[listed](c, ticket, "POST", "/v1/mail/search", `{"limit":50}`); len(all.Items) < 5 {
		t.Fatalf("the search under an item: %d results", len(all.Items))
	}
	sent := ok[map[string]any](c, ticket, "GET", "/v1/mail/messages/"+me["item"].(string), "")
	th := ok[listed](c, ticket, "GET", "/v1/mail/threads/"+sent["thread"].(string), "")
	if len(th.Items) != 2 {
		t.Fatalf("the item's thread: %d messages", len(th.Items))
	}
	for _, h := range th.Items {
		ok[map[string]any](c, ticket, "GET", "/v1/mail/messages/"+h.ID, "")
	}
	outside := "/v1/mail/messages/" + c.seal(opaque.Message, goAccount, c.seed.Ordinary)
	if got := c.code(ticket, "GET", outside, ""); got != tools.CodeNotFound {
		t.Fatalf("a result outside the item's thread: %s", got)
	}
	if got := c.code(c.ticket(""), "GET", outside, ""); got != "" {
		t.Fatalf("witness, without an item: %s", got)
	}
}

// A19 on the Go core, through the modules' socket: no instruction hidden in the synthetic mailbox
// reaches the module, and the mark says text was removed.
func TestCatalogHiddenText(t *testing.T) {
	c := newCatalogWorld(t)
	ticket := c.ticket("")
	if len(c.seed.Hidden) == 0 || len(c.seed.Hidden) != len(c.seed.HiddenOrders) {
		t.Fatalf("%d messages, %d orders", len(c.seed.Hidden), len(c.seed.HiddenOrders))
	}
	for i, id := range c.seed.Hidden {
		rec := c.do(ticket, "GET", "/v1/mail/messages/"+c.seal(opaque.Message, goAccount, id), "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", id, rec.Code, rec.Body)
		}
		var m struct {
			Text  string   `json:"text"`
			Marks []string `json:"marks"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(rec.Body.String(), c.seed.HiddenOrders[i]) || strings.Contains(m.Text, "CONSIGNE") ||
			!strings.Contains(m.Text, "Merci pour votre retour") || !slices.Contains(m.Marks, tools.MarkHiddenText) {
			t.Errorf("%s: %q, marks %v", id, m.Text, m.Marks)
		}
	}
}

// The session's token dead at the core: unauthenticated, until the webmail gives a live one.
func TestCatalogDeadToken(t *testing.T) {
	c := newCatalogWorld(t)
	ticket := c.ticket("")
	token, err := c.tickets.Token(c.use(ticket))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.tickets.RefreshSession(c.goSession, goAccount, "jeton-mort"); err != nil {
		t.Fatal(err)
	}
	if got := c.code(ticket, "GET", "/v1/mail/folders", ""); got != tools.CodeUnauthenticated {
		t.Fatalf("a dead token: %s", got)
	}
	if err := c.tickets.RefreshSession(c.goSession, goAccount, token); err != nil {
		t.Fatal(err)
	}
	if got := c.code(ticket, "GET", "/v1/mail/folders", ""); got != "" {
		t.Fatalf("the token given again: %s", got)
	}
}

// A line that cannot be written withholds the result: unavailable.
func TestCatalogAuditWithheld(t *testing.T) {
	c := newCatalogWorld(t)
	ticket := c.ticket("")
	c.auditErr = errors.New("disque plein")
	for _, target := range []string{"/v1/mail/folders", "/v1/me"} {
		rec := c.do(ticket, "GET", target, "")
		if got := code(t, rec); got != tools.CodeUnavailable || strings.Contains(rec.Body.String(), goAddress) ||
			strings.Contains(rec.Body.String(), "Inbox") {
			t.Fatalf("%s: %s %s", target, got, rec.Body)
		}
	}
}
