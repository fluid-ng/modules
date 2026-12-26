// SPDX-License-Identifier: AGPL-3.0-or-later

package adminapi

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/order"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
	"github.com/fluid-ng/modules/front/internal/gateway/wire"
)

// The accounts the console reads for the gestures below, as it joins them to a body.
const directoryJSON = `"directory":{"a1":{"id":"a1","name":"a1@example.org"},"a1@example.org":{"id":"a1","name":"a1@example.org"},` +
	`"a2":{"id":"a2","name":"a2@example.org"}}`

// dj joins the directory to a body.
func dj(body string) string { return strings.TrimSuffix(body, "}") + "," + directoryJSON + "}" }

var acts = map[string]string{"/v1/list": "list", "/v1/door/open": "door.open", "/v1/door/policy": "door.policy", "/v1/door/close": "door.close", "/v1/door/moved": "door.moved",
	"/v1/revoke": "revoke"}

type rig struct {
	t      *testing.T
	store  *grant.Store
	srv    *httptest.Server
	log    string
	mu     sync.Mutex
	alerts []string
	signer *order.Signer
	keys   map[string]ed25519.PublicKey
	ready  error
	now    time.Time
	who    order.Admin
	logs   *strings.Builder
}

func newRig(t *testing.T) *rig {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := grant.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, store: s, log: filepath.Join(t.TempDir(), "audit.log"), now: time.Unix(1_800_000_000, 0), logs: &strings.Builder{},
		who: order.Admin{ID: "root-id", Name: "root@example.org"}}
	prev := order.Now
	order.Now = func() time.Time { return r.now }
	t.Cleanup(func() { order.Now = prev })
	if r.signer, err = order.NewSigner(wire.OrderAudience); err != nil {
		t.Fatal(err)
	}
	r.keys = map[string]ed25519.PublicKey{r.signer.KID(): r.signer.Public()}
	verifier := order.NewVerifier(wire.OrderAudience, func(kid string) (ed25519.PublicKey, bool) { k, ok := r.keys[kid]; return k, ok })
	r.now = r.now.Add(2 * time.Second) // the service ran a full second: its orders are accepted
	lg := slog.New(slog.NewTextHandler(r.logs, nil))
	tr, err := audit.Open(r.log, "test", lg)
	if err != nil {
		t.Fatal(err)
	}
	r.srv = httptest.NewServer(Handler(Config{Store: s, Orders: verifier, Ready: func() error { return r.ready }, Audit: tr, Log: lg,
		Alert: func(code, detail string) { r.mu.Lock(); r.alerts = append(r.alerts, code); r.mu.Unlock() }}))
	t.Cleanup(r.srv.Close)
	return r
}

// sign makes the order of a gesture for a body.
func (r *rig) sign(path, body string) string {
	r.t.Helper()
	c, _, err := r.signer.Sign(acts[path], []byte(body), r.who)
	if err != nil {
		r.t.Fatal(err)
	}
	return c
}

// post sends a gesture with the console's order for exactly this body, and returns the status and the answer.
func (r *rig) post(path, body string) (int, map[string]any) {
	r.t.Helper()
	return r.send(path, body, map[string]string{OrderHeader: r.sign(path, body)})
}

// send sends a request with the headers given, whatever they are.
func (r *rig) send(path, body string, headers map[string]string) (int, map[string]any) {
	r.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, r.srv.URL+path, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		r.t.Fatalf("%s: not JSON: %q", path, raw)
	}
	return resp.StatusCode, out
}

func code(out map[string]any) string {
	e, _ := out["error"].(map[string]any)
	c, _ := e["code"].(string)
	return c
}

func (r *rig) auditText() string {
	b, err := os.ReadFile(r.log)
	if err != nil {
		r.t.Fatal(err)
	}
	return string(b)
}

func (r *rig) grant(account, name string) *grant.Grant {
	r.t.Helper()
	addr := account + "@example.org"
	if err := r.store.Activate(account, addr); err != nil {
		r.t.Fatal(err)
	}
	_, g, err := r.store.Create(grant.Terms{Account: account, Address: addr, Name: name, Scopes: []tools.Scope{tools.ScopeSearch},
		Caps: grant.DefaultCaps}, []byte("abcdefghijklmnop"), grant.Span(7*24*time.Hour))
	if err != nil {
		r.t.Fatal(err)
	}
	return g
}

// The order is proved before the body is decoded, and a refusal says the same whatever refused. The administrator's token is not
// read, and is not in any answer nor line.
func TestOrderIsProvedFirst(t *testing.T) {
	r := newRig(t)
	const bad = `{this is not json`
	good := r.sign("/v1/door/open", bad)
	other, _ := order.NewSigner(wire.OrderAudience) // a console that is not the one the socket knows
	counterfeit, _, _ := other.Sign("door.open", []byte(bad), r.who)
	wrongAct := r.sign("/v1/door/close", bad)
	wrongBody := r.sign("/v1/door/open", `{"domain":"example.org"}`)
	for _, c := range []struct {
		name string
		h    map[string]string
	}{
		{"no order", nil},
		{"garbage", map[string]string{OrderHeader: "not.an.order"}},
		{"a key that is not known", map[string]string{OrderHeader: counterfeit}},
		{"an order for another gesture", map[string]string{OrderHeader: wrongAct}},
		{"an order for another body", map[string]string{OrderHeader: wrongBody}},
		{"too long", map[string]string{OrderHeader: strings.Repeat("x", order.MaxSize+1)}},
	} {
		status, out := r.send("/v1/door/open", bad, c.h)
		if status != http.StatusUnauthorized {
			t.Errorf("%s: status %d, %v", c.name, status, out)
		}
		if c.name != "no order" && code(out) != "order_refused" {
			t.Errorf("%s: %v", c.name, out)
		}
	}
	// A good order for a body that is not JSON passes the proof: it is the decoding that refuses it, 400, and the order is spent.
	if status, out := r.send("/v1/door/open", bad, map[string]string{OrderHeader: good}); status != http.StatusBadRequest {
		t.Errorf("the good order: %d %v", status, out)
	}
	if status, out := r.send("/v1/door/open", bad, map[string]string{OrderHeader: good}); status != http.StatusUnauthorized || code(out) != "order_refused" {
		t.Errorf("the same order twice: %d %v", status, out)
	}
	// The token is refused whatever else the request holds, and never read nor repeated.
	const token = "0_the-administrators-token-of-this-test"
	status, out := r.send("/v1/list", `{}`, map[string]string{TokenHeader: token, OrderHeader: r.sign("/v1/list", `{}`)})
	if status != http.StatusUnauthorized || code(out) != "token_refused" {
		t.Errorf("an order with a token: %d %v", status, out)
	}
	if status, out := r.send("/v1/list", `{}`, map[string]string{TokenHeader: token}); status != http.StatusUnauthorized || code(out) != "token_refused" {
		t.Errorf("a token alone: %d %v", status, out)
	}
	if b, _ := json.Marshal(out); strings.Contains(string(b), token) {
		t.Errorf("the answer repeats the token: %s", b)
	}
	if strings.Contains(r.auditText(), token) || strings.Contains(r.logs.String(), token) {
		t.Error("the token is in a log")
	}
	if strings.Contains(r.logs.String(), "order refused") == false {
		t.Errorf("the reason of a refusal is not in the service's log: %s", r.logs)
	}
	// The refusals reached the supervision.
	if len(r.alerts) == 0 {
		t.Error("no alert")
	}
}

// A socket that holds no key yet answers 503, not 401: it is the service that is not ready, not the order that is wrong.
func TestNoKeyYet(t *testing.T) {
	r := newRig(t)
	r.ready = errors.New("order: no public key of the console to read")
	status, out := r.post("/v1/list", `{}`)
	if status != http.StatusServiceUnavailable || code(out) != "no_key" {
		t.Fatalf("%d %v", status, out)
	}
	if b, _ := json.Marshal(out); strings.Contains(string(b), "public key") {
		t.Errorf("the cause is in the answer: %s", b)
	}
	if r.alerts[len(r.alerts)-1] != "admin_no_key" {
		t.Errorf("alerts: %v", r.alerts)
	}
	r.ready = nil
	if status, out := r.post("/v1/list", `{}`); status != http.StatusOK {
		t.Fatalf("with the key: %d %v", status, out)
	}
}

// An order of an old key is refused, and one of the new key is accepted without a restart of the service: the keys are the directory's.
func TestNewKeyOfTheConsole(t *testing.T) {
	r := newRig(t)
	neu, _ := order.NewSigner(wire.OrderAudience)
	r.keys = map[string]ed25519.PublicKey{neu.KID(): neu.Public()}
	if status, _ := r.post("/v1/list", `{}`); status != http.StatusUnauthorized { // still signed by the old pair
		t.Errorf("the old key: %d", status)
	}
	r.signer = neu
	if status, out := r.post("/v1/list", `{}`); status != http.StatusOK {
		t.Errorf("the new key: %d %v", status, out)
	}
}

// The same order sent twice at once: one gesture.
func TestSameOrderInParallel(t *testing.T) {
	r := newRig(t)
	body := `{"domain":"example.org"}`
	h := map[string]string{OrderHeader: r.sign("/v1/door/open", body)}
	statuses := make(chan int, 8)
	for range cap(statuses) {
		go func() { s, _ := r.send("/v1/door/open", body, h); statuses <- s }()
	}
	ok := 0
	for range cap(statuses) {
		if <-statuses == http.StatusOK {
			ok++
		}
	}
	if ok != 1 {
		t.Errorf("%d gestures from one order", ok)
	}
}

func TestMethodAndBody(t *testing.T) {
	r := newRig(t)
	resp, err := http.Get(r.srv.URL + "/v1/list")
	if err != nil || resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != "POST" {
		t.Fatalf("GET: %v %v", resp, err)
	}
	for name, body := range map[string]string{
		"unknown field": `{"domain":"example.org","oops":1}`,
		"trailing":      `{"domain":"example.org"} {}`,
		"not an object": `[]`,
		"both":          `{"domain":"example.org","account":"a1@example.org"}`,
		"neither":       `{}`,
		"bad domain":    `{"domain":"not a domain"}`,
	} {
		if status, out := r.post("/v1/door/open", body); status != http.StatusBadRequest || code(out) != "bad_request" {
			t.Errorf("%s: %d %v", name, status, out)
		}
	}
	if status, out := r.post("/v1/door/open", `{"domain":"`+strings.Repeat("a", int(MaxBody))+`"}`); status != http.StatusRequestEntityTooLarge {
		t.Errorf("too large: %d %v", status, out)
	}
	if d, _ := r.store.Door(); len(d.Domains) != 0 {
		t.Errorf("a refused request opened something: %v", d.Domains)
	}
}

// The accounts a gesture reads are the console's: a key that is not in the directory is an account that was not read, whatever
// the gateway could have found, and a directory that is too long is refused.
func TestDirectory(t *testing.T) {
	r := newRig(t)
	noDirectory := `{"account":"a1@example.org"}`
	r.post("/v1/door/open", `{"domain":"example.org"}`)
	r.grant("a1", "one")
	if status, out := r.post("/v1/door/close", noDirectory); status != http.StatusUnprocessableEntity || code(out) != "account_not_read" {
		t.Errorf("no directory: %d %v", status, out)
	}
	if status, out := r.post("/v1/door/close", `{"account":"a1@example.org","directory":{"a1@example.org":{"id":"","name":""}}}`); status != http.StatusUnprocessableEntity {
		t.Errorf("an empty entry: %d %v", status, out)
	}
	big := map[string]wire.DirEntry{}
	for i := range wire.MaxDirectory + 1 {
		k := "k" + strconv.Itoa(i)
		big[k] = wire.DirEntry{ID: k, Name: k + "@example.org"}
	}
	b, _ := json.Marshal(map[string]any{"account": "a1@example.org", "directory": big})
	if status, out := r.post("/v1/door/close", string(b)); status != http.StatusRequestEntityTooLarge {
		t.Errorf("too long: %d %v", status, out)
	}
	if left, _, _ := r.store.List(); len(left) != 1 {
		t.Errorf("a refused gesture removed a grant")
	}
}

func TestDoorOpenPolicyClose(t *testing.T) {
	r := newRig(t)
	if status, out := r.post("/v1/door/policy", `{"domain":"example.org","shares":true}`); status != http.StatusConflict || code(out) != "not_open" {
		t.Fatalf("policy of a closed domain: %d %v", status, out)
	}
	status, out := r.post("/v1/door/open", `{"domain":"Example.ORG","max_days":90}`)
	if status != http.StatusOK {
		t.Fatalf("open: %d %v", status, out)
	}
	d, _ := r.store.Door()
	if p, ok := d.Policy("example.org"); !ok || p.MaxDays != 90 || p.Shares {
		t.Fatalf("policy %+v %v", p, ok)
	}
	if status, out := r.post("/v1/door/open", `{"domain":"example.org"}`); status != http.StatusConflict || code(out) != "already_open" {
		t.Fatalf("open twice: %d %v", status, out)
	}
	if status, out := r.post("/v1/door/policy", `{"domain":"example.org","shares":true}`); status != http.StatusOK {
		t.Fatalf("policy: %d %v", status, out)
	}
	g := r.grant("a1", "one")
	status, out = r.post("/v1/door/close", dj(`{"domain":"example.org"}`))
	if status != http.StatusOK {
		t.Fatalf("close: %d %v", status, out)
	}
	rv, _ := out["revoked"].([]any)
	if len(rv) != 1 || rv[0].(map[string]any)["id"] != g.ID || rv[0].(map[string]any)["why"] != string(grant.RevokedDomainClosed) {
		t.Fatalf("revoked: %v", out["revoked"])
	}
	// The log: who, what, the intention before the result, the grant revoked, and never the token.
	text := r.auditText()
	for _, want := range []string{`"phase":"intention"`, `"phase":"resultat"`, `"id":"root-id"`, `"nom":"root@example.org"`, "mcp.revoke", "domain closed"} {
		if !strings.Contains(text, want) {
			t.Errorf("the audit log lacks %s:\n%s", want, text)
		}
	}
	// The lines name the order the gesture was done on, and the key that signed it.
	if !strings.Contains(text, `"ordre":"`) || !strings.Contains(text, `"cle":"`+r.signer.KID()+`"`) {
		t.Errorf("the audit log does not name the order:\n%s", text)
	}
}

func TestAccountClosedAndReopened(t *testing.T) {
	r := newRig(t)
	r.post("/v1/door/open", `{"domain":"example.org"}`)
	g := r.grant("a1", "one")
	status, out := r.post("/v1/door/close", dj(`{"account":"a1@example.org"}`))
	if status != http.StatusOK || len(out["revoked"].([]any)) != 1 {
		t.Fatalf("close: %d %v", status, out)
	}
	if left, _, _ := r.store.List(); len(left) != 0 {
		t.Fatalf("grant %s left", g.ID)
	}
	if status, out := r.post("/v1/door/close", dj(`{"account":"ghost@example.org"}`)); status != http.StatusUnprocessableEntity || code(out) != "account_not_read" {
		t.Fatalf("ghost: %d %v", status, out)
	}
	status, out = r.post("/v1/door/open", dj(`{"account":"a1@example.org"}`))
	late, _ := out["late"].([]any)
	if status != http.StatusOK || len(late) != 1 || late[0].(map[string]any)["kind"] != "opens_on_activation" {
		t.Fatalf("reopen: %d %v", status, out)
	}
}

func TestRevoke(t *testing.T) {
	r := newRig(t)
	r.post("/v1/door/open", `{"domain":"example.org"}`)
	g1, g2 := r.grant("a1", "one"), r.grant("a1", "two")
	if status, out := r.post("/v1/revoke", `{"all":true}`); status != http.StatusBadRequest {
		t.Fatalf("every grant of the system is the command line's: %d %v", status, out)
	}
	if status, out := r.post("/v1/revoke", `{"id":"`+g1.ID+`"}`); status != http.StatusOK || len(out["revoked"].([]any)) != 1 {
		t.Fatalf("by id: %d %v", status, out)
	}
	if status, out := r.post("/v1/revoke", `{"id":"`+g1.ID+`"}`); status != http.StatusNotFound || code(out) != "no_grant" {
		t.Fatalf("again: %d %v", status, out)
	}
	if status, out := r.post("/v1/revoke", `{"id":"../x"}`); status != http.StatusBadRequest {
		t.Fatalf("a path is not an id: %d %v", status, out)
	}
	if status, out := r.post("/v1/revoke", dj(`{"account":"a1@example.org","name":"two"}`)); status != http.StatusOK || out["revoked"].([]any)[0].(map[string]any)["id"] != g2.ID {
		t.Fatalf("by name: %d %v", status, out)
	}
	if status, out := r.post("/v1/revoke", dj(`{"account":"ghost@example.org"}`)); status != http.StatusUnprocessableEntity || code(out) != "account_not_read" {
		t.Fatalf("ghost: %d %v", status, out)
	}
	if !strings.Contains(r.auditText(), "stays in the account") {
		t.Error("the log does not say the application password stays")
	}
}

func TestList(t *testing.T) {
	r := newRig(t)
	r.post("/v1/door/open", `{"domain":"example.org","max_days":30}`)
	g := r.grant("a1", "one")
	status, out := r.post("/v1/list", `{}`)
	if status != http.StatusOK {
		t.Fatalf("%d %v", status, out)
	}
	gs := out["grants"].([]any)
	if len(gs) != 1 || gs[0].(map[string]any)["id"] != g.ID || gs[0].(map[string]any)["live"] != true {
		t.Fatalf("grants %v", gs)
	}
	if doms := out["door"].(map[string]any)["domains"].([]any); len(doms) != 1 || doms[0].(map[string]any)["max_days"] != float64(30) {
		t.Fatalf("door %v", out["door"])
	}
	if b, _ := json.Marshal(out); strings.Contains(string(b), "abcdefghijklmnop") {
		t.Fatal("the application password is in the listing")
	}
}

// The list says the kind of credential of each grant and of the grants made from now on, and a revocation of
// an account may keep to one kind.
func TestCredentialKinds(t *testing.T) {
	r := newRig(t)
	r.post("/v1/door/open", `{"domain":"example.org"}`)
	r.grant("a1", "app")
	status, out := r.post("/v1/list", `{}`)
	if status != http.StatusOK || out["credential"] != "app_password" || out["grants"].([]any)[0].(map[string]any)["credential"] != "app_password" {
		t.Fatalf("%d %v", status, out)
	}
	if status, out := r.post("/v1/revoke", dj(`{"account":"a1@example.org","credential":"nothing"}`)); status != http.StatusBadRequest {
		t.Fatalf("a kind that does not exist: %d %v", status, out)
	}
	if status, out := r.post("/v1/revoke", `{"id":"`+strings.Repeat("a", 32)+`","credential":"mcp"}`); status != http.StatusBadRequest {
		t.Fatalf("a kind goes with an account: %d %v", status, out)
	}
	if status, out := r.post("/v1/revoke", dj(`{"account":"a1@example.org","credential":"mcp"}`)); status != http.StatusOK || len(out["revoked"].([]any)) != 0 {
		t.Fatalf("no grant with a secret: %d %v", status, out)
	}
	if status, out := r.post("/v1/revoke", dj(`{"account":"a1@example.org","credential":"app_password"}`)); status != http.StatusOK || len(out["revoked"].([]any)) != 1 {
		t.Fatalf("by kind: %d %v", status, out)
	}
}

// The answer of a closure says, for each grant it removed, what it held in the account, and so does the line of the audit log: the page
// then says what stays there, an application password or an MCP secret.
func TestClosureSaysTheKindOfWhatStays(t *testing.T) {
	r := newRig(t)
	r.post("/v1/door/open", `{"domain":"example.org"}`)
	r.grant("a1", "app")
	if err := r.store.Activate("a2", "a2@example.org"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.store.Create(grant.Terms{Account: "a2", Address: "a2@example.org", Name: "secret", Credential: grant.CredentialSecret,
		Scopes: []tools.Scope{tools.ScopeSearch}, Caps: grant.DefaultCaps}, []byte("abcdefghijklmnop"), grant.Span(7*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	status, out := r.post("/v1/door/close", dj(`{"domain":"example.org"}`))
	if status != http.StatusOK {
		t.Fatalf("%d %v", status, out)
	}
	kinds := map[string]string{}
	for _, v := range out["revoked"].([]any) {
		g := v.(map[string]any)
		kinds[g["name"].(string)], _ = g["credential"].(string)
	}
	if kinds["app"] != "app_password" || kinds["secret"] != "mcp" {
		t.Errorf("the kinds of the grants removed: %v", kinds)
	}
	text := r.auditText()
	if !strings.Contains(text, "(mcp) stays in the account") || !strings.Contains(text, "(app_password) stays in the account") {
		t.Errorf("the audit lines do not say the kind:\n%s", text)
	}
}

// The closure of a domain does not wait for the accounts renamed into it: with nothing read it closes, and says how many it did not
// look for; the follow-up order takes them again, from the directory it carries, and only for a domain that is closed.
func TestMovedAccountsAreTakenAgainAfterTheClosure(t *testing.T) {
	r := newRig(t)
	r.post("/v1/door/open", `{"domain":"example.org"}`)
	r.post("/v1/door/open", `{"domain":"old.test"}`) // where the grant was made, and which stays open
	if err := r.store.Activate("m1", "m1@old.test"); err != nil {
		t.Fatal(err)
	}
	_, g, err := r.store.Create(grant.Terms{Account: "m1", Address: "m1@old.test", Name: "moved", Scopes: []tools.Scope{tools.ScopeSearch},
		Caps: grant.DefaultCaps}, []byte("abcdefghijklmnop"), grant.Span(7*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	const dir = `"directory":{"m1":{"id":"m1","name":"m1@example.org"}}`
	if status, out := r.post("/v1/door/moved", `{"domain":"example.org",`+dir+`}`); status != http.StatusConflict || code(out) != "already_open" {
		t.Fatalf("an open domain: %d %v", status, out)
	}
	status, out := r.post("/v1/door/close", `{"domain":"example.org"}`)
	if status != http.StatusOK || out["remaining"] != float64(1) || out["unread"] == nil {
		t.Fatalf("the closure with nothing read: %d %v", status, out)
	}
	if left, _, _ := r.store.List(); len(left) != 1 || left[0].ID != g.ID {
		t.Fatal("the grant of the account not read was removed")
	}
	for name, body := range map[string]string{"an account": `{"account":"m1@example.org"}`, "a policy": `{"domain":"example.org","shares":true}`} {
		if status, out := r.post("/v1/door/moved", body); status != http.StatusBadRequest {
			t.Errorf("%s: %d %v", name, status, out)
		}
	}
	status, out = r.post("/v1/door/moved", `{"domain":"example.org",`+dir+`}`)
	if status != http.StatusOK || out["remaining"] != nil {
		t.Fatalf("the follow-up: %d %v", status, out)
	}
	if rv, _ := out["revoked"].([]any); len(rv) != 1 {
		t.Errorf("revoked: %v", out["revoked"])
	}
	if left, _, _ := r.store.List(); len(left) != 0 {
		t.Error("the grant of the moved account survived")
	}
	if !strings.Contains(r.auditText(), "accounts renamed into the closed domain") {
		t.Errorf("the audit log does not say it:\n%s", r.auditText())
	}
}
