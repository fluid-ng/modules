// SPDX-License-Identifier: AGPL-3.0-or-later

package adminapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/admin"
	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

const goodToken = "0_secret-administration-token-of-the-test"

type rig struct {
	t       *testing.T
	store   *grant.Store
	srv     *httptest.Server
	log     string
	alerts  []string
	verify  int
	failing error // what the verifier fails with, besides refusing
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
	r := &rig{t: t, store: s, log: filepath.Join(t.TempDir(), "audit.log")}
	lg := slog.New(slog.NewTextHandler(io.Discard, nil))
	tr, err := audit.Open(r.log, "test", lg)
	if err != nil {
		t.Fatal(err)
	}
	find := func(key string) (admin.Account, error) {
		switch key {
		case "a1@example.org", "a1":
			return admin.Account{ID: "a1", Name: "a1@example.org"}, nil
		}
		return admin.Account{}, errors.New("no such account")
	}
	verify := func(ctx context.Context, token string) (Identity, error) {
		r.verify++
		if r.failing != nil {
			return Identity{}, r.failing
		}
		if token != goodToken {
			return Identity{}, ErrNotAdmin
		}
		return Identity{ID: "root-id", Name: "root@example.org"}, nil
	}
	r.srv = httptest.NewServer(Handler(Config{Store: s, Verify: verify, Lookup: func(ctx context.Context, token, key string) (admin.Account, error) {
		if token != goodToken { // the lookup runs with the administrator's token, for the time of the request
			r.t.Errorf("lookup with the token %q", token)
		}
		return find(key)
	}, Audit: tr, Log: lg,
		Alert: func(code, detail string) { r.alerts = append(r.alerts, code) }}))
	t.Cleanup(r.srv.Close)
	return r
}

// post sends a gesture with a token, and returns the status and the answer.
func (r *rig) post(path, token, body string) (int, map[string]any) {
	r.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, r.srv.URL+path, strings.NewReader(body))
	if token != "" {
		req.Header.Set(TokenHeader, token)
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

// The token is proved before the body is read, and a refusal says the same whatever refused.
func TestTokenIsProvedFirst(t *testing.T) {
	r := newRig(t)
	for _, c := range []struct{ name, token string }{{"no token", ""}, {"wrong token", "0_someone-elses"}, {"too long", strings.Repeat("x", MaxToken+1)}} {
		before := r.verify
		status, out := r.post("/v1/door/open", c.token, `{this is not json`)
		if status != http.StatusUnauthorized {
			t.Errorf("%s: status %d, %v", c.name, status, out)
		}
		if c.name == "wrong token" && (r.verify != before+1 || code(out) != "not_global_admin") {
			t.Errorf("%s: %v", c.name, out)
		}
		if c.name != "wrong token" && r.verify != before {
			t.Errorf("%s: the verifier was asked", c.name)
		}
		if b, _ := json.Marshal(out); strings.Contains(string(b), "someone") {
			t.Errorf("%s: the answer repeats the token: %s", c.name, b)
		}
	}
	// A port that does not answer is not a refused token: 503, its own alert, and nothing of the error.
	r.failing = errors.New("dial tcp 127.0.0.1:7071: connection refused, token " + goodToken)
	status, out := r.post("/v1/list", goodToken, `{}`)
	if status != http.StatusServiceUnavailable || code(out) != "verify_unavailable" {
		t.Errorf("a port that does not answer: %d %v", status, out)
	}
	if b, _ := json.Marshal(out); strings.Contains(string(b), "7071") || strings.Contains(string(b), goodToken) {
		t.Errorf("the error is in the answer: %s", b)
	}
	if last := r.alerts[len(r.alerts)-1]; last != "admin_port_unreachable" {
		t.Errorf("alert: %v", r.alerts)
	}
	r.alerts = r.alerts[:len(r.alerts)-1]
	r.failing = nil
	if len(r.alerts) != 3 {
		t.Errorf("alerts: %v", r.alerts)
	}
	if strings.Contains(r.auditText(), "someone") {
		t.Error("a refused token is in the audit log")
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
		if status, out := r.post("/v1/door/open", goodToken, body); status != http.StatusBadRequest || code(out) != "bad_request" {
			t.Errorf("%s: %d %v", name, status, out)
		}
	}
	if status, out := r.post("/v1/door/open", goodToken, `{"domain":"`+strings.Repeat("a", int(MaxBody))+`"}`); status != http.StatusRequestEntityTooLarge {
		t.Errorf("too large: %d %v", status, out)
	}
	if d, _ := r.store.Door(); len(d.Domains) != 0 {
		t.Errorf("a refused request opened something: %v", d.Domains)
	}
}

func TestDoorOpenPolicyClose(t *testing.T) {
	r := newRig(t)
	if status, out := r.post("/v1/door/policy", goodToken, `{"domain":"example.org","shares":true}`); status != http.StatusConflict || code(out) != "not_open" {
		t.Fatalf("policy of a closed domain: %d %v", status, out)
	}
	status, out := r.post("/v1/door/open", goodToken, `{"domain":"Example.ORG","max_days":90}`)
	if status != http.StatusOK {
		t.Fatalf("open: %d %v", status, out)
	}
	d, _ := r.store.Door()
	if p, ok := d.Policy("example.org"); !ok || p.MaxDays != 90 || p.Shares {
		t.Fatalf("policy %+v %v", p, ok)
	}
	if status, out := r.post("/v1/door/open", goodToken, `{"domain":"example.org"}`); status != http.StatusConflict || code(out) != "already_open" {
		t.Fatalf("open twice: %d %v", status, out)
	}
	if status, out := r.post("/v1/door/policy", goodToken, `{"domain":"example.org","shares":true}`); status != http.StatusOK {
		t.Fatalf("policy: %d %v", status, out)
	}
	g := r.grant("a1", "one")
	status, out = r.post("/v1/door/close", goodToken, `{"domain":"example.org"}`)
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
	if strings.Contains(text, goodToken) {
		t.Error("the token is in the audit log")
	}
}

func TestAccountClosedAndReopened(t *testing.T) {
	r := newRig(t)
	r.post("/v1/door/open", goodToken, `{"domain":"example.org"}`)
	g := r.grant("a1", "one")
	status, out := r.post("/v1/door/close", goodToken, `{"account":"a1@example.org"}`)
	if status != http.StatusOK || len(out["revoked"].([]any)) != 1 {
		t.Fatalf("close: %d %v", status, out)
	}
	if left, _, _ := r.store.List(); len(left) != 0 {
		t.Fatalf("grant %s left", g.ID)
	}
	if status, out := r.post("/v1/door/close", goodToken, `{"account":"ghost@example.org"}`); status != http.StatusUnprocessableEntity || code(out) != "account_not_read" {
		t.Fatalf("ghost: %d %v", status, out)
	}
	status, out = r.post("/v1/door/open", goodToken, `{"account":"a1@example.org"}`)
	late, _ := out["late"].([]any)
	if status != http.StatusOK || len(late) != 1 || late[0].(map[string]any)["kind"] != "opens_on_activation" {
		t.Fatalf("reopen: %d %v", status, out)
	}
}

func TestRevoke(t *testing.T) {
	r := newRig(t)
	r.post("/v1/door/open", goodToken, `{"domain":"example.org"}`)
	g1, g2 := r.grant("a1", "one"), r.grant("a1", "two")
	if status, out := r.post("/v1/revoke", goodToken, `{"all":true}`); status != http.StatusBadRequest {
		t.Fatalf("every grant of the system is the command line's: %d %v", status, out)
	}
	if status, out := r.post("/v1/revoke", goodToken, `{"id":"`+g1.ID+`"}`); status != http.StatusOK || len(out["revoked"].([]any)) != 1 {
		t.Fatalf("by id: %d %v", status, out)
	}
	if status, out := r.post("/v1/revoke", goodToken, `{"id":"`+g1.ID+`"}`); status != http.StatusNotFound || code(out) != "no_grant" {
		t.Fatalf("again: %d %v", status, out)
	}
	if status, out := r.post("/v1/revoke", goodToken, `{"id":"../x"}`); status != http.StatusBadRequest {
		t.Fatalf("a path is not an id: %d %v", status, out)
	}
	if status, out := r.post("/v1/revoke", goodToken, `{"account":"a1@example.org","name":"two"}`); status != http.StatusOK || out["revoked"].([]any)[0].(map[string]any)["id"] != g2.ID {
		t.Fatalf("by name: %d %v", status, out)
	}
	if status, out := r.post("/v1/revoke", goodToken, `{"account":"ghost@example.org"}`); status != http.StatusUnprocessableEntity || code(out) != "account_not_read" {
		t.Fatalf("ghost: %d %v", status, out)
	}
	if !strings.Contains(r.auditText(), "stays in the account") {
		t.Error("the log does not say the application password stays")
	}
}

func TestList(t *testing.T) {
	r := newRig(t)
	r.post("/v1/door/open", goodToken, `{"domain":"example.org","max_days":30}`)
	g := r.grant("a1", "one")
	status, out := r.post("/v1/list", goodToken, `{}`)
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
	r.post("/v1/door/open", goodToken, `{"domain":"example.org"}`)
	r.grant("a1", "app")
	status, out := r.post("/v1/list", goodToken, `{}`)
	if status != http.StatusOK || out["credential"] != "app_password" || out["grants"].([]any)[0].(map[string]any)["credential"] != "app_password" {
		t.Fatalf("%d %v", status, out)
	}
	if status, out := r.post("/v1/revoke", goodToken, `{"account":"a1@example.org","credential":"nothing"}`); status != http.StatusBadRequest {
		t.Fatalf("a kind that does not exist: %d %v", status, out)
	}
	if status, out := r.post("/v1/revoke", goodToken, `{"id":"`+strings.Repeat("a", 32)+`","credential":"mcp"}`); status != http.StatusBadRequest {
		t.Fatalf("a kind goes with an account: %d %v", status, out)
	}
	if status, out := r.post("/v1/revoke", goodToken, `{"account":"a1@example.org","credential":"mcp"}`); status != http.StatusOK || len(out["revoked"].([]any)) != 0 {
		t.Fatalf("no grant with a secret: %d %v", status, out)
	}
	if status, out := r.post("/v1/revoke", goodToken, `{"account":"a1@example.org","credential":"app_password"}`); status != http.StatusOK || len(out["revoked"].([]any)) != 1 {
		t.Fatalf("by kind: %d %v", status, out)
	}
}

// The answer of a closure says, for each grant it removed, what it held in the account, and so does the line of the audit log: the page
// then says what stays there, an application password or an MCP secret.
func TestClosureSaysTheKindOfWhatStays(t *testing.T) {
	r := newRig(t)
	r.post("/v1/door/open", goodToken, `{"domain":"example.org"}`)
	r.grant("a1", "app")
	if err := r.store.Activate("a2", "a2@example.org"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.store.Create(grant.Terms{Account: "a2", Address: "a2@example.org", Name: "secret", Credential: grant.CredentialSecret,
		Scopes: []tools.Scope{tools.ScopeSearch}, Caps: grant.DefaultCaps}, []byte("abcdefghijklmnop"), grant.Span(7*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	status, out := r.post("/v1/door/close", goodToken, `{"domain":"example.org"}`)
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
