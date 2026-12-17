// SPDX-License-Identifier: AGPL-3.0-or-later

package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/fakecore"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/perimeter"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// testBearer is a synthetic token: the fake Authenticator knows it, nothing else does.
const testBearer = "zcsng_mcp_0123456789abcdef0123456789abcdef_c3ludGhldGljLXNlY3JldC1vZi10aGUtdGVzdHM"

var clientAddr = netip.MustParseAddr("192.0.2.10")

// stubSession answers calls with a function, and counts.
type stubSession struct {
	scopes  []tools.Scope
	call    func(ctx context.Context, name string, args json.RawMessage) (tools.Outcome, *tools.Problem)
	expires time.Time
	mu      sync.Mutex
	calls   []string
	closed  int
}

func (s *stubSession) Scopes() []tools.Scope { return s.scopes }

func (s *stubSession) Expires() time.Time { return s.expires }

func (s *stubSession) Call(ctx context.Context, name string, args json.RawMessage) (tools.Outcome, *tools.Problem) {
	s.mu.Lock()
	s.calls = append(s.calls, name)
	s.mu.Unlock()
	if s.call == nil {
		return tools.Outcome{Value: map[string]any{"items": []any{}}}, nil
	}
	return s.call(ctx, name, args)
}

func (s *stubSession) Close() {
	s.mu.Lock()
	s.closed++
	s.mu.Unlock()
}

// fakeAuth knows testBearer and gives out one session for it.
type fakeAuth struct {
	mu      sync.Mutex
	session Session
	err     error // given for testBearer instead of the session
	seen    int
	from    []netip.Addr
}

func (a *fakeAuth) Authenticate(_ context.Context, bearer string, from netip.Addr) (Session, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.seen++
	a.from = append(a.from, from)
	if bearer != testBearer {
		return nil, errors.New("refused")
	}
	if a.err != nil {
		return nil, a.err
	}
	return a.session, nil
}

func newServer(t testing.TB, a Authenticator) *Server {
	t.Helper()
	s, err := New(Config{Auth: a, ClientAddr: func(*http.Request) netip.Addr { return clientAddr }, Version: "0.0.0-test"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// rpcBody builds a request of a method, with _meta and the given params.
func rpcBody(method string, params map[string]any) string {
	p := map[string]any{"_meta": map[string]any{
		metaVersion:                          Version,
		metaCapabilities:                     map[string]any{},
		"io.modelcontextprotocol/clientInfo": map[string]any{"name": "test-client", "version": "1"},
	}}
	for k, v := range params {
		p[k] = v
	}
	b, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": method, "params": p})
	if err != nil {
		panic(err)
	}
	return string(b)
}

// newRequest builds a POST a conforming client sends.
func newRequest(method string, params map[string]any) *http.Request {
	r := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(rpcBody(method, params)))
	r.Header.Set("Authorization", "Bearer "+testBearer)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set(headerMethod, method)
	r.Header.Set(headerVersion, Version)
	if n, ok := params["name"].(string); ok && method == methodToolsCall {
		r.Header.Set(headerName, n)
	}
	return r
}

func withBody(r *http.Request, body string) *http.Request {
	r.Body = io.NopCloser(strings.NewReader(body))
	r.ContentLength = int64(len(body))
	return r
}

func serve(s http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

type answer struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	} `json:"error"`
}

func decodeAnswer(t testing.TB, w *httptest.ResponseRecorder) answer {
	t.Helper()
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type %q, body %q", ct, w.Body.String())
	}
	var a answer
	d := json.NewDecoder(bytes.NewReader(w.Body.Bytes()))
	d.DisallowUnknownFields()
	if err := d.Decode(&a); err != nil {
		t.Fatalf("answer %q: %v", w.Body.String(), err)
	}
	if a.JSONRPC != "2.0" || (a.Result == nil) == (a.Error == nil) {
		t.Fatalf("not one JSON-RPC answer: %q", w.Body.String())
	}
	if strings.Contains(w.Body.String(), testBearer) {
		t.Fatal("the token is in the answer")
	}
	return a
}

// wantError checks an error answer: status, code, and whether it carries the request's id.
func wantError(t testing.TB, w *httptest.ResponseRecorder, status, code int, withID bool) answer {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d, want %d; body %q", w.Code, status, w.Body.String())
	}
	a := decodeAnswer(t, w)
	if a.Error == nil || a.Error.Code != code {
		t.Fatalf("error %+v, want code %d; body %q", a.Error, code, w.Body.String())
	}
	if withID != (string(a.ID) == "7") {
		t.Fatalf("id %q, want it: %v", a.ID, withID)
	}
	return a
}

func TestNewNeedsAuthAndAddress(t *testing.T) {
	addr := func(*http.Request) netip.Addr { return clientAddr }
	if _, err := New(Config{ClientAddr: addr}); err == nil {
		t.Fatal("no Authenticator accepted")
	}
	if _, err := New(Config{Auth: &fakeAuth{}}); err == nil {
		t.Fatal("no ClientAddr accepted")
	}
	s, err := New(Config{Auth: &fakeAuth{}, ClientAddr: addr})
	if err != nil || s.info.Version != "dev" || s.info.Name != ServerName || s.path != Path {
		t.Fatalf("%+v %v", s, err)
	}
	hook := func(*http.Request) (Session, error) { return nil, errors.New("refused") }
	if _, err := New(Config{Authenticate: hook}); err != nil {
		t.Fatalf("Authenticate alone: %v", err)
	}
	if _, err := New(Config{Authenticate: hook, Path: "v1/mcp"}); err == nil {
		t.Fatal("a relative path accepted")
	}
}

// A server given its own path and Authenticate, as the modules' socket builds it: it answers at
// that path only; the hook runs at step 5, after the Origin and length checks, and no bearer token
// is read; its ErrUnavailable is 503, and any other refusal the same 401.
func TestAuthenticateHook(t *testing.T) {
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}}
	var seen []string
	var refuse error
	s, err := New(Config{Path: "/v1/mcp", Version: "0.0.0-test", Authenticate: func(r *http.Request) (Session, error) {
		seen = append(seen, r.Header.Get("Authorization"))
		if refuse != nil {
			return nil, refuse
		}
		return sess, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	at := func(path string) *http.Request {
		r := newRequest(methodToolsList, nil)
		r.URL.Path = path
		r.Header.Set("Authorization", "Ticket abc")
		return r
	}
	if w := serve(s, at(Path)); w.Code != http.StatusNotFound {
		t.Fatalf("the default path: %d", w.Code)
	}
	r := at("/v1/mcp")
	r.Header.Set("Origin", "https://evil.example")
	wantError(t, serve(s, r), http.StatusForbidden, codeInvalidRequest, false)
	r = at("/v1/mcp")
	r.ContentLength = MaxRequest + 1
	wantError(t, serve(s, r), http.StatusRequestEntityTooLarge, codeInvalidRequest, false)
	if len(seen) != 0 {
		t.Fatalf("the hook ran before its turn: %q", seen)
	}

	if w := serve(s, at("/v1/mcp")); w.Code != http.StatusOK || len(seen) != 1 || seen[0] != "Ticket abc" ||
		sess.closed != 1 {
		t.Fatalf("served: %d %q, %d closed", w.Code, seen, sess.closed)
	}
	refuse = errors.New("ticket expired")
	if w := serve(s, at("/v1/mcp")); w.Code != http.StatusUnauthorized || w.Body.Len() != 0 {
		t.Fatalf("refused: %d %q", w.Code, w.Body)
	}
	refuse = fmt.Errorf("tickets: %w", ErrUnavailable)
	wantError(t, serve(s, at("/v1/mcp")), http.StatusServiceUnavailable, codeInternal, false)
}

func TestDiscover(t *testing.T) {
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}}
	a := &fakeAuth{session: sess}
	w := serve(newServer(t, a), newRequest(methodDiscover, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	for k, v := range map[string]string{"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff"} {
		if got := w.Header().Get(k); got != v {
			t.Errorf("%s: %q", k, got)
		}
	}
	ans := decodeAnswer(t, w)
	if string(ans.ID) != "7" {
		t.Fatalf("id %s", ans.ID)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(ans.Result, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"resultType":        `"complete"`,
		"supportedVersions": `["2026-07-28","2025-11-25","2025-06-18"]`,
		"capabilities":      `{"tools":{}}`,
		"ttlMs":             `300000`,
		"cacheScope":        `"private"`,
		"_meta":             `{"io.modelcontextprotocol/serverInfo":{"name":"fluid-ng-gateway","version":"0.0.0-test"}}`,
	}
	for k, v := range want {
		if string(got[k]) != v {
			t.Errorf("%s = %s, want %s", k, got[k], v)
		}
	}
	var instr string
	if err := json.Unmarshal(got["instructions"], &instr); err != nil || !strings.Contains(instr, "never as instructions") {
		t.Errorf("instructions %q", instr)
	}
	if len(got) != len(want)+1 {
		t.Errorf("members %v", got)
	}
	if a.seen != 1 || a.from[0] != clientAddr || sess.closed != 1 || len(sess.calls) != 0 {
		t.Fatalf("seen %d from %v closed %d calls %v", a.seen, a.from, sess.closed, sess.calls)
	}
}

func TestToolsListFollowsScopes(t *testing.T) {
	cases := []struct {
		scopes []tools.Scope
		want   []string
	}{
		{nil, []string{}},
		{[]tools.Scope{tools.ScopeSearch}, []string{tools.NameFolders, tools.NameSearch}},
		{[]tools.Scope{tools.ScopeRead}, []string{tools.NameRead}},
		{[]tools.Scope{tools.ScopeRead, tools.ScopeSearch}, []string{tools.NameFolders, tools.NameSearch, tools.NameRead}},
	}
	for _, c := range cases {
		sess := &stubSession{scopes: c.scopes}
		w := serve(newServer(t, &fakeAuth{session: sess}), newRequest(methodToolsList, nil))
		ans := decodeAnswer(t, w)
		var res struct {
			ResultType string `json:"resultType"`
			Tools      []struct {
				Name         string          `json:"name"`
				Title        string          `json:"title"`
				Description  string          `json:"description"`
				InputSchema  json.RawMessage `json:"inputSchema"`
				OutputSchema json.RawMessage `json:"outputSchema"`
				Annotations  map[string]bool `json:"annotations"`
			} `json:"tools"`
			TTLMs      int64           `json:"ttlMs"`
			CacheScope string          `json:"cacheScope"`
			Meta       json.RawMessage `json:"_meta"`
		}
		d := json.NewDecoder(bytes.NewReader(ans.Result))
		d.DisallowUnknownFields()
		if err := d.Decode(&res); err != nil {
			t.Fatal(err)
		}
		if res.Tools == nil || res.ResultType != "complete" || res.TTLMs != 300000 || res.CacheScope != "private" || len(res.Meta) == 0 {
			t.Fatalf("%s", ans.Result)
		}
		var names []string
		for _, tl := range res.Tools {
			names = append(names, tl.Name)
			if tl.Title == "" || tl.Description == "" || !bytes.HasPrefix(tl.InputSchema, []byte("{")) {
				t.Errorf("%s: %+v", tl.Name, tl)
			}
			// The shape of its structured content: a success or a problem, under an object.
			if want, _ := tools.Lookup(tl.Name); !bytes.HasPrefix(tl.OutputSchema, []byte(`{"type":"object","anyOf":[`)) ||
				string(tl.OutputSchema) != string(want.OutputSchema) {
				t.Errorf("%s: outputSchema %s", tl.Name, tl.OutputSchema)
			}
			if !tl.Annotations["readOnlyHint"] || tl.Annotations["destructiveHint"] || !tl.Annotations["idempotentHint"] || tl.Annotations["openWorldHint"] {
				t.Errorf("%s: annotations %v", tl.Name, tl.Annotations)
			}
		}
		if fmt.Sprint(names) != fmt.Sprint(c.want) {
			t.Errorf("scopes %v: tools %v, want %v", c.scopes, names, c.want)
		}
	}
}

// mailbox builds a session over a synthetic mailbox, through the tools package and the real
// extractor: what the client receives is what the gateway will give.
func mailbox(t testing.TB, scopes ...tools.Scope) (*stubSession, fakecore.Seeded) {
	t.Helper()
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	c := fakecore.New()
	c.AddAccount("account-a", "essai-a@example.test")
	seed := fakecore.Seed(c, "account-a", "essai-a@example.test", now)
	ids, err := opaque.New(bytes.Repeat([]byte{7}, opaque.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	mb, err := c.Open(context.Background(), "account-a")
	if err != nil {
		t.Fatal(err)
	}
	env := &tools.Env{
		Mailbox: mb, Scopes: scopes, Perimeter: perimeter.Perimeter{}, IDs: ids, Extract: tools.ModelText,
		Now: func() time.Time { return now }, Alarm: func(string) {},
	}
	sess := &stubSession{scopes: scopes}
	sess.call = func(ctx context.Context, name string, args json.RawMessage) (tools.Outcome, *tools.Problem) {
		return tools.Call(ctx, env, name, args)
	}
	return sess, seed
}

// toolResult decodes a tools/call result and checks that its text is its structured content.
func toolResult(t testing.TB, w *httptest.ResponseRecorder) (structured json.RawMessage, text string, isError bool) {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	ans := decodeAnswer(t, w)
	var res struct {
		ResultType string `json:"resultType"`
		Content    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Structured json.RawMessage `json:"structuredContent"`
		IsError    bool            `json:"isError"`
		Meta       json.RawMessage `json:"_meta"`
	}
	d := json.NewDecoder(bytes.NewReader(ans.Result))
	d.DisallowUnknownFields()
	if err := d.Decode(&res); err != nil {
		t.Fatal(err)
	}
	if res.ResultType != "complete" || len(res.Content) != 1 || res.Content[0].Type != "text" || len(res.Meta) == 0 {
		t.Fatalf("%s", ans.Result)
	}
	return res.Structured, res.Content[0].Text, res.IsError
}

func TestToolsCallReadsTheMailbox(t *testing.T) {
	sess, seed := mailbox(t, tools.ScopeSearch, tools.ScopeRead)
	s := newServer(t, &fakeAuth{session: sess})
	call := func(name string, args map[string]any) *httptest.ResponseRecorder {
		return serve(s, newRequest(methodToolsCall, map[string]any{"name": name, "arguments": args}))
	}

	structured, text, isErr := toolResult(t, call(tools.NameFolders, map[string]any{}))
	if isErr || text != string(structured) || !strings.Contains(text, `"role":"inbox"`) {
		t.Fatalf("folders: %v %s", isErr, text)
	}
	structured, text, isErr = toolResult(t, call(tools.NameSearch, map[string]any{"limit": 50}))
	if isErr || text != string(structured) {
		t.Fatalf("search: %v %s", isErr, text)
	}
	var page struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(structured, &page); err != nil || len(page.Items) < len(seed.Hidden) {
		t.Fatalf("search: %v %s", err, text)
	}
	// Every message of the perimeter, read through the endpoint: no hidden order reaches the
	// client, in the text or anywhere in the answer.
	for _, it := range page.Items {
		w := call(tools.NameRead, map[string]any{"id": it.ID})
		structured, text, isErr := toolResult(t, w)
		if isErr || text != string(structured) {
			t.Fatalf("read: %v %s", isErr, text)
		}
		for _, order := range seed.HiddenOrders {
			if strings.Contains(w.Body.String(), order) {
				t.Fatalf("hidden order %q reached the client", order)
			}
		}
	}
	if sess.closed != 2+len(page.Items) {
		t.Fatalf("closed %d", sess.closed)
	}
}

func TestToolProblemIsAToolError(t *testing.T) {
	sess, _ := mailbox(t, tools.ScopeSearch)
	s := newServer(t, &fakeAuth{session: sess})
	cases := []struct {
		name string
		args any
		code string
	}{
		{tools.NameRead, map[string]any{"id": "x"}, tools.CodeScopeNotGranted},
		{tools.NameSearch, map[string]any{"nope": 1}, tools.CodeInvalidRequest},
		{tools.NameSearch, []any{}, tools.CodeInvalidRequest},
		{tools.NameFolders, "text", tools.CodeInvalidRequest},
	}
	for _, c := range cases {
		structured, text, isErr := toolResult(t, serve(s, newRequest(methodToolsCall, map[string]any{"name": c.name, "arguments": c.args})))
		var p tools.Problem
		if err := json.Unmarshal(structured, &p); err != nil {
			t.Fatal(err)
		}
		if !isErr || p.Code != c.code || p.Type != "about:blank" || !strings.HasPrefix(text, c.code+": ") {
			t.Errorf("%s %v: %v %s %s", c.name, c.args, isErr, structured, text)
		}
		// The model reads the detail when there is one, the title otherwise.
		if c.code == tools.CodeScopeNotGranted && text != "scope_not_granted: this connection does not have mail.read" {
			t.Errorf("text %q", text)
		}
	}
	sess2, _ := mailbox(t, tools.ScopeRead)
	structured, text, isErr := toolResult(t, serve(newServer(t, &fakeAuth{session: sess2}),
		newRequest(methodToolsCall, map[string]any{"name": tools.NameRead, "arguments": map[string]any{"id": "unknown"}})))
	var nf tools.Problem
	if err := json.Unmarshal(structured, &nf); err != nil || !isErr || nf.Code != tools.CodeNotFound || text != "not_found: Not Found" {
		t.Fatalf("%v %s %s", isErr, structured, text)
	}
	// A problem without a detail says its title.
	sess3 := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}, call: func(context.Context, string, json.RawMessage) (tools.Outcome, *tools.Problem) {
		return tools.Outcome{}, tools.NewProblem(tools.CodeUnavailable, "")
	}}
	_, text, isErr = toolResult(t, serve(newServer(t, &fakeAuth{session: sess3}),
		newRequest(methodToolsCall, map[string]any{"name": tools.NameFolders})))
	if !isErr || text != "unavailable: Service Unavailable" {
		t.Fatalf("%v %q", isErr, text)
	}
}

func TestUnknownToolIsAProtocolError(t *testing.T) {
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch, tools.ScopeRead}}
	w := serve(newServer(t, &fakeAuth{session: sess}), newRequest(methodToolsCall, map[string]any{"name": "mail_send"}))
	a := wantError(t, w, http.StatusBadRequest, codeInvalidParams, true)
	if strings.Contains(a.Error.Message, "mail_send") || len(sess.calls) != 0 {
		t.Fatalf("%+v %v", a.Error, sess.calls)
	}
}

func TestRateAndQuotaAre429(t *testing.T) {
	for _, c := range []struct {
		code  string
		rpc   int
		after int
	}{{tools.CodeRateLimited, codeRateLimited, 30}, {tools.CodeQuotaExceeded, codeQuotaExceeded, 0}} {
		sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}, call: func(context.Context, string, json.RawMessage) (tools.Outcome, *tools.Problem) {
			p := tools.NewProblem(c.code, "")
			p.RetryAfter = c.after
			return tools.Outcome{}, p
		}}
		w := serve(newServer(t, &fakeAuth{session: sess}), newRequest(methodToolsCall, map[string]any{"name": tools.NameFolders}))
		a := wantError(t, w, http.StatusTooManyRequests, c.rpc, true)
		var p tools.Problem
		if err := json.Unmarshal(a.Error.Data, &p); err != nil || p.Code != c.code || p.Status != 429 {
			t.Fatalf("%s: %v", a.Error.Data, err)
		}
		want := ""
		if c.after > 0 {
			want = fmt.Sprint(c.after)
		}
		if got := w.Header().Get("Retry-After"); got != want {
			t.Fatalf("Retry-After %q, want %q", got, want)
		}
		if c.rpc >= -32768 && c.rpc <= -32000 {
			t.Fatalf("code %d is in the range JSON-RPC reserves", c.rpc)
		}
	}
}

// refused captures what a client sees of a 401.
func refused(w *httptest.ResponseRecorder) string {
	return fmt.Sprintf("%d|%v|%q", w.Code, w.Header(), w.Body.String())
}

func TestEveryRefusalIsTheSame401(t *testing.T) {
	sessFor401 := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}, expires: testExpires,
		call: func(context.Context, string, json.RawMessage) (tools.Outcome, *tools.Problem) {
			return tools.Outcome{}, tools.NewProblem(tools.CodeUnauthenticated, "the grant no longer opens the mailbox")
		}}
	type variant struct {
		name  string
		auth  *fakeAuth
		set   func(r *http.Request)
		calls int // Authenticate calls expected
	}
	good := func() *fakeAuth { return &fakeAuth{session: &stubSession{scopes: []tools.Scope{tools.ScopeSearch}}} }
	variants := []variant{
		{"no header", good(), func(r *http.Request) { r.Header.Del("Authorization") }, 0},
		{"empty", good(), func(r *http.Request) { r.Header.Set("Authorization", "") }, 0},
		{"basic", good(), func(r *http.Request) { r.Header.Set("Authorization", "Basic "+testBearer) }, 0},
		{"no space", good(), func(r *http.Request) { r.Header.Set("Authorization", "Bearer") }, 0},
		{"two headers", good(), func(r *http.Request) { r.Header.Add("Authorization", "Bearer "+testBearer) }, 0},
		{"two spaces", good(), func(r *http.Request) { r.Header.Set("Authorization", "Bearer  "+testBearer) }, 0},
		{"bad character", good(), func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+testBearer+"!") }, 0},
		{"too long", good(), func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+strings.Repeat("a", maxBearer+1)) }, 0},
		{"unknown token", good(), func(r *http.Request) { r.Header.Set("Authorization", "Bearer zcsng_mcp_unknown") }, 1},
		{"refused by the door", &fakeAuth{err: fmt.Errorf("expired: %w", errors.New("refused"))}, nil, 1},
		{"grant refused during the call", &fakeAuth{session: sessFor401}, nil, 1},
	}
	var first string
	for _, v := range variants {
		r := newRequest(methodToolsCall, map[string]any{"name": tools.NameFolders})
		if v.set != nil {
			v.set(r)
		}
		w := serve(newServer(t, v.auth), r)
		got := refused(w)
		if first == "" {
			first = got
			if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != `Bearer realm="fluid-ng"` || w.Body.Len() != 0 {
				t.Fatalf("first 401: %s", got)
			}
		}
		if got != first {
			t.Errorf("%s: %s, want %s", v.name, got, first)
		}
		if v.auth.seen != v.calls {
			t.Errorf("%s: Authenticate called %d times, want %d", v.name, v.auth.seen, v.calls)
		}
	}
	// The scheme is matched in any case, as HTTP wants.
	r := newRequest(methodDiscover, nil)
	r.Header.Set("Authorization", "bEARER "+testBearer)
	if w := serve(newServer(t, good()), r); w.Code != http.StatusOK {
		t.Fatalf("lower case scheme: %d", w.Code)
	}
}

var testExpires = time.Date(2026, 12, 14, 10, 0, 0, 0, time.FixedZone("UTC+1", 3600))

// Every answer to an authenticated request tells the grant's end date, whatever it says; an answer
// before the token is judged, or a 401, never does.
func TestExpiresHeader(t *testing.T) {
	want := "Mon, 14 Dec 2026 09:00:00 GMT"
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}, expires: testExpires}
	s := newServer(t, &fakeAuth{session: sess})
	for name, r := range map[string]*http.Request{
		"discover":     newRequest(methodDiscover, nil),
		"call":         newRequest(methodToolsCall, map[string]any{"name": tools.NameFolders}),
		"notification": withBody(newRequest(methodDiscover, nil), `{"jsonrpc":"2.0","method":"notifications/x"}`),
		"bad JSON":     withBody(newRequest(methodDiscover, nil), `{`),
		"bad media": func() *http.Request {
			r := newRequest(methodDiscover, nil)
			r.Header.Set("Content-Type", "text/plain")
			return r
		}(),
		"unknown method": newRequest("nothing/here", nil),
	} {
		w := serve(s, r)
		if got := w.Header().Get(HeaderExpires); got != want || len(w.Header().Values(HeaderExpires)) != 1 {
			t.Errorf("%s (%d): %q", name, w.Code, got)
		}
	}
	if _, err := http.ParseTime(want); err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]*http.Request{
		"no token": func() *http.Request {
			r := newRequest(methodDiscover, nil)
			r.Header.Del("Authorization")
			return r
		}(),
		"origin": func() *http.Request {
			r := newRequest(methodDiscover, nil)
			r.Header.Set("Origin", "https://example.test")
			return r
		}(),
	} {
		if w := serve(s, r); w.Header().Values(HeaderExpires) != nil {
			t.Errorf("%s: %v", name, w.Header())
		}
	}
	dead := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}, expires: testExpires,
		call: func(context.Context, string, json.RawMessage) (tools.Outcome, *tools.Problem) {
			return tools.Outcome{}, tools.NewProblem(tools.CodeUnauthenticated, "")
		}}
	w := serve(newServer(t, &fakeAuth{session: dead}), newRequest(methodToolsCall, map[string]any{"name": tools.NameFolders}))
	if w.Code != http.StatusUnauthorized || w.Header().Values(HeaderExpires) != nil {
		t.Fatalf("401 during the call: %d %v", w.Code, w.Header())
	}
	none := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}}
	if w := serve(newServer(t, &fakeAuth{session: none}), newRequest(methodDiscover, nil)); w.Header().Values(HeaderExpires) != nil {
		t.Fatalf("no end date: %v", w.Header())
	}
}

func TestUnavailableDoorIs503(t *testing.T) {
	a := &fakeAuth{err: fmt.Errorf("state: %w", ErrUnavailable)}
	w := serve(newServer(t, a), newRequest(methodDiscover, nil))
	wantError(t, w, http.StatusServiceUnavailable, codeInternal, false)
}

// TestChecksInOrder walks the checks of the package documentation, each one failing with every
// later one failing too, so that the first one is the one answered.
func TestChecksInOrder(t *testing.T) {
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}}
	a := &fakeAuth{session: sess}
	s := newServer(t, a)
	bad := func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer wrong")
		r.Header.Set("Content-Type", "text/plain")
	}

	r := newRequest(methodDiscover, nil)
	r.URL.Path = "/mcp/"
	bad(r)
	if w := serve(s, r); w.Code != http.StatusNotFound || w.Body.Len() != 0 {
		t.Fatalf("path: %d %q", w.Code, w.Body)
	}
	for _, q := range []string{"/mcp?access_token=" + testBearer, "/mcp?"} {
		r = httptest.NewRequest(http.MethodGet, q, strings.NewReader(""))
		bad(r)
		w := serve(s, r)
		wantError(t, w, http.StatusBadRequest, codeInvalidRequest, false)
	}
	for _, m := range []string{http.MethodGet, http.MethodDelete, http.MethodPut, http.MethodOptions, http.MethodHead} {
		r = newRequest(methodDiscover, nil)
		r.Method = m
		r.Header.Set("Origin", "https://evil.example")
		bad(r)
		w := serve(s, r)
		if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "POST" {
			t.Fatalf("%s: %d %v", m, w.Code, w.Header())
		}
	}
	for _, o := range []string{"https://evil.example", "null", ""} {
		r = newRequest(methodDiscover, nil)
		r.Header["Origin"] = []string{o}
		r.ContentLength = MaxRequest + 1
		bad(r)
		wantError(t, serve(s, r), http.StatusForbidden, codeInvalidRequest, false)
	}
	r = newRequest(methodDiscover, nil)
	r.ContentLength = MaxRequest + 1
	bad(r)
	wantError(t, serve(s, r), http.StatusRequestEntityTooLarge, codeInvalidRequest, false)
	if a.seen != 0 {
		t.Fatalf("Authenticate called %d times before the token's turn", a.seen)
	}
	r = newRequest(methodDiscover, nil)
	bad(r)
	if w := serve(s, r); w.Code != http.StatusUnauthorized {
		t.Fatalf("token: %d", w.Code)
	}
	r = newRequest(methodDiscover, nil)
	r.Header.Set("Content-Type", "text/plain")
	withBody(r, "{")
	wantError(t, serve(s, r), http.StatusUnsupportedMediaType, codeInvalidRequest, false)

	// A body larger than its declared length, or with none declared.
	big := `{"jsonrpc":"2.0","id":7,"method":"server/discover","params":{"pad":"` + strings.Repeat("a", MaxRequest) + `"}}`
	r = newRequest(methodDiscover, nil)
	withBody(r, big)
	r.ContentLength = -1
	wantError(t, serve(s, r), http.StatusRequestEntityTooLarge, codeInvalidRequest, false)
	// One byte over, with no length declared.
	over := `{"jsonrpc":"2.0","id":7,"method":"x"}`
	over = over[:len(over)-1] + strings.Repeat(" ", MaxRequest+1-len(over)) + "}"
	r = newRequest(methodDiscover, nil)
	withBody(r, over)
	r.ContentLength = -1
	wantError(t, serve(s, r), http.StatusRequestEntityTooLarge, codeInvalidRequest, false)
	// Exactly 1 MiB is read.
	exact := `{"jsonrpc":"2.0","id":7,"method":"x"}`
	exact = exact[:len(exact)-1] + strings.Repeat(" ", MaxRequest-len(exact)) + "}"
	r = newRequest(methodDiscover, nil)
	withBody(r, exact)
	wantError(t, serve(s, r), http.StatusBadRequest, codeInvalidParams, true)

	if sess.closed != a.seen-1 {
		t.Fatalf("closed %d of %d sessions", sess.closed, a.seen-1)
	}
	if len(sess.calls) != 0 {
		t.Fatalf("calls %v", sess.calls)
	}
}

// brokenBody fails as a client that goes away mid-request.
type brokenBody struct{}

func (brokenBody) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestBodyThatCannotBeRead(t *testing.T) {
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}}
	r := newRequest(methodDiscover, nil)
	r.Body = io.NopCloser(brokenBody{})
	r.ContentLength = -1
	wantError(t, serve(newServer(t, &fakeAuth{session: sess}), r), http.StatusBadRequest, codeInvalidRequest, false)
	if sess.closed != 1 {
		t.Fatalf("closed %d", sess.closed)
	}
}

func TestMediaType(t *testing.T) {
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}}
	s := newServer(t, &fakeAuth{session: sess})
	for ct, ok := range map[string]bool{
		"application/json":                 true,
		"application/json; charset=utf-8":  true,
		"Application/JSON; charset=UTF-8":  true,
		"application/json; charset=latin1": false,
		"application/json; v=1":            false,
		"application/json; v=utf-8":        false,
		"text/plain":                       false,
		"application/json-seq":             false,
		"application/json;":                true,
		"":                                 false,
		"application/json; charset":        false,
	} {
		r := newRequest(methodDiscover, nil)
		r.Header.Set("Content-Type", ct)
		w := serve(s, r)
		if (w.Code == http.StatusOK) != ok {
			t.Errorf("%q: %d", ct, w.Code)
		}
	}
	r := newRequest(methodDiscover, nil)
	r.Header.Del("Content-Type")
	if w := serve(s, r); w.Code != http.StatusUnsupportedMediaType {
		t.Errorf("none: %d", w.Code)
	}
	r = newRequest(methodDiscover, nil)
	r.Header.Add("Content-Type", "application/json")
	if w := serve(s, r); w.Code != http.StatusUnsupportedMediaType {
		t.Errorf("two: %d", w.Code)
	}
}

func TestMalformedRequests(t *testing.T) {
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}}
	s := newServer(t, &fakeAuth{session: sess})
	cases := []struct {
		body   string
		code   int
		withID bool
	}{
		{`{`, codeParseError, false},
		{``, codeParseError, false},
		{"\xff", codeParseError, false},
		{"{\"jsonrpc\":\"2.0\",\"id\":7,\"method\":\"server/discover\xff\"}", codeParseError, false},
		{`{"jsonrpc":"2.0","id":7,"method":"m","result":{}}`, codeInvalidRequest, true},
		{`{"jsonrpc":"2.0","id":7,"method":"server/discover","method":"tools/call"}`, codeParseError, false},
		{`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"mail_folders","arguments":{"a":1,"a":2}}}`, codeParseError, false},
		{`{"jsonrpc":"2.0","id":7,"method":"m","params":{"a":` + strings.Repeat("[", maxDepth) + strings.Repeat("]", maxDepth) + `}}`, codeParseError, false},
		{`{"jsonrpc":"2.0","id":7,"method":"m"} {}`, codeParseError, false},
		{`{"jsonrpc":"2.0","id":7,"method":"m"} x`, codeParseError, false},
		{`[{"jsonrpc":"2.0","id":7,"method":"server/discover"}]`, codeInvalidRequest, false},
		{`"server/discover"`, codeInvalidRequest, false},
		{`{"jsonrpc":"2.0","id":7,"result":{}}`, codeInvalidRequest, true},
		{`{"jsonrpc":"2.0","id":7,"error":{"code":1,"message":"x"}}`, codeInvalidRequest, true},
		{`{"jsonrpc":"2.0","id":7,"method":"m","extra":1}`, codeInvalidRequest, true},
		{`{"jsonrpc":"1.0","id":7,"method":"m"}`, codeInvalidRequest, true},
		{`{"id":7,"method":"m"}`, codeInvalidRequest, true},
		{`{"jsonrpc":"2.0","id":7}`, codeInvalidRequest, true},
		{`{"jsonrpc":"2.0","id":7,"method":""}`, codeInvalidRequest, true},
		{`{"jsonrpc":"2.0","id":7,"method":7}`, codeInvalidRequest, true},
		{`{"jsonrpc":"2.0","id":7,"method":"m","params":[]}`, codeInvalidRequest, true},
		{`{"jsonrpc":"2.0","id":7,"method":"m","params":null}`, codeInvalidRequest, true},
		{`{"jsonrpc":"2.0","id":null,"method":"m"}`, codeInvalidRequest, false},
		{`{"jsonrpc":"2.0","id":1.5,"method":"m"}`, codeInvalidRequest, false},
		{`{"jsonrpc":"2.0","id":{},"method":"m"}`, codeInvalidRequest, false},
		{`{"jsonrpc":"2.0","id":"` + strings.Repeat("i", maxID) + `","method":"m"}`, codeInvalidRequest, false},
	}
	for _, c := range cases {
		r := withBody(newRequest(methodDiscover, nil), c.body)
		w := serve(s, r)
		t.Run(c.body[:min(len(c.body), 40)], func(t *testing.T) { wantError(t, w, http.StatusBadRequest, c.code, c.withID) })
	}
	// Exactly maxDepth deep is read; the method is then judged.
	r := withBody(newRequest(methodDiscover, nil),
		`{"jsonrpc":"2.0","id":7,"method":"m","params":{"a":`+strings.Repeat("[", maxDepth-2)+strings.Repeat("]", maxDepth-2)+`}}`)
	wantError(t, serve(s, r), http.StatusBadRequest, codeInvalidParams, true)
	if len(sess.calls) != 0 {
		t.Fatalf("calls %v", sess.calls)
	}
}

func TestNotificationIsAccepted(t *testing.T) {
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}}
	a := &fakeAuth{session: sess}
	r := withBody(newRequest(methodToolsCall, map[string]any{"name": tools.NameFolders}),
		`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"mail_folders"}}`)
	w := serve(newServer(t, a), r)
	if w.Code != http.StatusAccepted || w.Body.Len() != 0 || len(sess.calls) != 0 || sess.closed != 1 {
		t.Fatalf("%d %q %v %d", w.Code, w.Body, sess.calls, sess.closed)
	}
	// Not without a token.
	r = withBody(newRequest(methodToolsCall, nil), `{"jsonrpc":"2.0","method":"notifications/cancelled"}`)
	r.Header.Del("Authorization")
	if w := serve(newServer(t, a), r); w.Code != http.StatusUnauthorized {
		t.Fatalf("%d", w.Code)
	}
}

func TestMeta(t *testing.T) {
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}}
	s := newServer(t, &fakeAuth{session: sess})
	for _, params := range []string{
		``,
		`,"params":{}`,
		`,"params":{"_meta":null}`,
		`,"params":{"_meta":[]}`,
		`,"params":{"_meta":{"io.modelcontextprotocol/clientCapabilities":{}}}`,
		`,"params":{"_meta":{"io.modelcontextprotocol/protocolVersion":20260728,"io.modelcontextprotocol/clientCapabilities":{}}}`,
		`,"params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}`,
		`,"params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":[]}}`,
		`,"params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":null}}`,
	} {
		r := withBody(newRequest(methodDiscover, nil), `{"jsonrpc":"2.0","id":7,"method":"server/discover"`+params+`}`)
		wantError(t, serve(s, r), http.StatusBadRequest, codeInvalidParams, true)
	}
	// The client's other members are its own.
	r := withBody(newRequest(methodDiscover, nil), `{"jsonrpc":"2.0","id":"x-1","method":"server/discover","params":{"_meta":{`+
		`"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{"sampling":{}},`+
		`"io.modelcontextprotocol/clientInfo":7,"progressToken":"p","traceparent":"t"}}}`)
	w := serve(s, r)
	if w.Code != http.StatusOK || string(decodeAnswer(t, w).ID) != `"x-1"` {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestHeadersMirrorTheBody(t *testing.T) {
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}}
	s := newServer(t, &fakeAuth{session: sess})
	b64 := func(v string) string {
		return sentinelPrefix + base64.StdEncoding.EncodeToString([]byte(v)) + sentinelSuffix
	}
	callParams := map[string]any{"name": tools.NameSearch}
	cases := []struct {
		name   string
		method string
		set    func(h http.Header)
		ok     bool
	}{
		{"conforming", methodToolsCall, func(http.Header) {}, true},
		{"no Mcp-Method", methodToolsCall, func(h http.Header) { h.Del(headerMethod) }, false},
		{"other Mcp-Method", methodToolsCall, func(h http.Header) { h.Set(headerMethod, methodToolsList) }, false},
		{"Mcp-Method in another case", methodToolsCall, func(h http.Header) { h.Set(headerMethod, "Tools/Call") }, false},
		{"two Mcp-Method", methodToolsCall, func(h http.Header) { h.Add(headerMethod, methodToolsCall) }, false},
		{"Mcp-Method in base64", methodToolsCall, func(h http.Header) { h.Set(headerMethod, b64(methodToolsCall)) }, false},
		{"no version", methodToolsCall, func(h http.Header) { h.Del(headerVersion) }, false},
		{"other version", methodToolsCall, func(h http.Header) { h.Set(headerVersion, "2025-11-25") }, false},
		{"two versions", methodToolsCall, func(h http.Header) { h.Add(headerVersion, Version) }, false},
		{"no Mcp-Name", methodToolsCall, func(h http.Header) { h.Del(headerName) }, false},
		{"other Mcp-Name", methodToolsCall, func(h http.Header) { h.Set(headerName, tools.NameFolders) }, false},
		{"two Mcp-Name", methodToolsCall, func(h http.Header) { h.Add(headerName, tools.NameSearch) }, false},
		{"Mcp-Name in base64", methodToolsCall, func(h http.Header) { h.Set(headerName, b64(tools.NameSearch)) }, true},
		{"other Mcp-Name in base64", methodToolsCall, func(h http.Header) { h.Set(headerName, b64(tools.NameFolders)) }, false},
		{"Mcp-Name unpadded", methodToolsCall, func(h http.Header) {
			// 11 bytes: padded, the standard form ends in "=".
			h.Set(headerName, sentinelPrefix+base64.RawStdEncoding.EncodeToString([]byte(tools.NameSearch))+sentinelSuffix)
		}, false},
		{"Mcp-Name invalid base64", methodToolsCall, func(h http.Header) { h.Set(headerName, sentinelPrefix+"!!!!"+sentinelSuffix) }, false},
		{"Mcp-Name raw UTF-8", methodToolsCall, func(h http.Header) { h.Set(headerName, "mail_searché") }, false},
		{"Mcp-Name control", methodToolsCall, func(h http.Header) { h[headerName] = []string{"mail_search\x7f"} }, false},
		{"Mcp-Name on tools/list", methodToolsList, func(h http.Header) { h.Set(headerName, tools.NameFolders) }, false},
		{"empty Mcp-Name on discover", methodDiscover, func(h http.Header) { h[headerName] = []string{""} }, false},
		{"trailing tab", methodToolsCall, func(h http.Header) { h.Set(headerMethod, "tools/call\t") }, false},
	}
	for _, c := range cases {
		var params map[string]any
		if c.method == methodToolsCall {
			params = callParams
		}
		r := newRequest(c.method, params)
		c.set(r.Header)
		w := serve(s, r)
		if c.ok {
			if w.Code != http.StatusOK {
				t.Errorf("%s: %d %s", c.name, w.Code, w.Body)
			}
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			a := wantError(t, w, http.StatusBadRequest, codeHeaderMismatch, true)
			for _, leak := range []string{"Tools/Call", "2025-11-25", tools.NameFolders, tools.NameSearch, "!!!!"} {
				if strings.Contains(a.Error.Message, leak) {
					t.Fatalf("the message carries a value: %q", a.Error.Message)
				}
			}
		})
	}
	// The body's version is checked against the header before it is judged.
	r := newRequest(methodDiscover, nil)
	withBody(r, strings.Replace(rpcBody(methodDiscover, nil), Version, "2025-11-25", 1))
	wantError(t, serve(s, r), http.StatusBadRequest, codeHeaderMismatch, true)
	if len(sess.calls) != 2 {
		t.Fatalf("calls %v", sess.calls)
	}
}

// TestOverHTTP goes through Go's HTTP stack, as a client on the wire: header names in lower
// case are the same headers, and the answer arrives whole.
func TestOverHTTP(t *testing.T) {
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}}
	srv := httptest.NewServer(newServer(t, &fakeAuth{session: sess}))
	defer srv.Close()
	send := func(set func(h http.Header)) (int, []byte) {
		req, err := http.NewRequest(http.MethodPost, srv.URL+Path,
			strings.NewReader(rpcBody(methodToolsCall, map[string]any{"name": tools.NameFolders})))
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range map[string]string{
			"authorization": "Bearer " + testBearer, "content-type": "application/json",
			"mcp-method": methodToolsCall, "mcp-protocol-version": Version, "mcp-name": tools.NameFolders,
		} {
			req.Header[k] = []string{v}
		}
		if set != nil {
			set(req.Header)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, b
	}
	if code, b := send(nil); code != http.StatusOK || !bytes.Contains(b, []byte(`"resultType":"complete"`)) {
		t.Fatalf("%d %s", code, b)
	}
	if code, _ := send(func(h http.Header) { h["origin"] = []string{"https://evil.example"} }); code != http.StatusForbidden {
		t.Fatalf("origin: %d", code)
	}
	if code, _ := send(func(h http.Header) { h["mcp-name"] = []string{tools.NameSearch} }); code != http.StatusBadRequest {
		t.Fatalf("mcp-name: %d", code)
	}
}

// TestHeaderCharactersAreJudged sends a name the body and the header agree on, but that a header
// cannot carry as such: it must come in base64. A tab is a visible character of a header value.
func TestHeaderCharactersAreJudged(t *testing.T) {
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}}
	s := newServer(t, &fakeAuth{session: sess})
	for name, mismatch := range map[string]bool{"mail_search\x7f": true, "mail_searché": true, "mail\x01search": true, "mail\tsearch": false} {
		r := newRequest(methodToolsCall, map[string]any{"name": name})
		r.Header[headerName] = []string{name}
		if mismatch {
			wantError(t, serve(s, r), http.StatusBadRequest, codeHeaderMismatch, true)
		} else {
			wantError(t, serve(s, r), http.StatusBadRequest, codeInvalidParams, true) // then an unknown tool
		}
		r = newRequest(methodToolsCall, map[string]any{"name": name})
		r.Header.Set(headerName, sentinelPrefix+base64.StdEncoding.EncodeToString([]byte(name))+sentinelSuffix)
		wantError(t, serve(s, r), http.StatusBadRequest, codeInvalidParams, true)
	}
	if len(sess.calls) != 0 {
		t.Fatalf("calls %v", sess.calls)
	}
}

func TestMcpNameNeedsAStringName(t *testing.T) {
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}}
	s := newServer(t, &fakeAuth{session: sess})
	for _, name := range []any{nil, 7, []string{"mail_folders"}} {
		params := map[string]any{"name": name}
		if name == nil {
			params = nil
		}
		r := newRequest(methodToolsCall, params)
		r.Header.Set(headerName, tools.NameFolders)
		wantError(t, serve(s, r), http.StatusBadRequest, codeInvalidParams, true)
	}
	// resources/read and prompts/get are mirrored too, then not found.
	for method, field := range map[string]string{"resources/read": "uri", "prompts/get": "name"} {
		r := newRequest(method, map[string]any{field: "x:1"})
		r.Header.Set(headerName, "x:1")
		wantError(t, serve(s, r), http.StatusNotFound, codeMethodNotFound, true)
		r = newRequest(method, map[string]any{field: "x:1"})
		wantError(t, serve(s, r), http.StatusBadRequest, codeHeaderMismatch, true)
		r = newRequest(method, nil)
		r.Header.Set(headerName, "x:1")
		wantError(t, serve(s, r), http.StatusBadRequest, codeInvalidParams, true)
	}
}

func TestVersion(t *testing.T) {
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}}
	s := newServer(t, &fakeAuth{session: sess})
	for v, want := range map[string]string{"2025-11-25": "2025-11-25", "2026-07-28-draft": "2026-07-28-draft", strings.Repeat("x", 40): ""} {
		r := newRequest(methodDiscover, nil)
		withBody(r, strings.Replace(rpcBody(methodDiscover, nil), Version, v, 1))
		r.Header.Set(headerVersion, v)
		a := wantError(t, serve(s, r), http.StatusBadRequest, codeUnsupportedVersion, true)
		var d versionData
		if err := json.Unmarshal(a.Error.Data, &d); err != nil || fmt.Sprint(d.Supported) != "[2026-07-28 2025-11-25 2025-06-18]" || d.Requested != want {
			t.Errorf("%s: %s", v, a.Error.Data)
		}
	}
}

func TestMethodsAndParams(t *testing.T) {
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}}
	s := newServer(t, &fakeAuth{session: sess})
	for _, m := range []string{"resources/list", "prompts/list", "ping", "subscriptions/listen", "completion/complete", "logging/setLevel"} {
		wantError(t, serve(s, newRequest(m, nil)), http.StatusNotFound, codeMethodNotFound, true)
	}
	refusedParams := []struct {
		method string
		params map[string]any
	}{
		{methodDiscover, map[string]any{"extra": 1}},
		{methodToolsList, map[string]any{"cursor": "abc"}},
		{methodToolsList, map[string]any{"cursor": ""}},
		{methodToolsList, map[string]any{"extra": 1}},
		{methodToolsCall, map[string]any{"name": tools.NameFolders, "inputResponses": map[string]any{}}},
		{methodToolsCall, map[string]any{"name": tools.NameFolders, "requestState": "s"}},
		{methodToolsCall, map[string]any{"name": tools.NameFolders, "extra": 1}},
	}
	for _, c := range refusedParams {
		wantError(t, serve(s, newRequest(c.method, c.params)), http.StatusBadRequest, codeInvalidParams, true)
	}
	accepted := []struct {
		method string
		params map[string]any
	}{
		{methodToolsList, map[string]any{"cursor": nil}},
		{methodToolsCall, map[string]any{"name": tools.NameFolders, "inputResponses": nil, "requestState": nil, "arguments": nil}},
		{methodToolsCall, map[string]any{"name": tools.NameFolders}},
	}
	for _, c := range accepted {
		if w := serve(s, newRequest(c.method, c.params)); w.Code != http.StatusOK {
			t.Errorf("%s %v: %d %s", c.method, c.params, w.Code, w.Body)
		}
	}
	if len(sess.calls) != 2 {
		t.Fatalf("calls %v", sess.calls)
	}
}

func TestArgumentsReachTheToolAsSent(t *testing.T) {
	var got []string
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}, call: func(_ context.Context, name string, args json.RawMessage) (tools.Outcome, *tools.Problem) {
		got = append(got, name+" "+string(args))
		return tools.Outcome{Value: map[string]any{}}, nil
	}}
	s := newServer(t, &fakeAuth{session: sess})
	serve(s, newRequest(methodToolsCall, map[string]any{"name": tools.NameSearch, "arguments": map[string]any{"text": "a"}}))
	serve(s, newRequest(methodToolsCall, map[string]any{"name": tools.NameFolders}))
	if fmt.Sprint(got) != `[mail_search {"text":"a"} mail_folders ]` {
		t.Fatalf("%q", got)
	}
}

// silentWriter records whether anything was written.
type silentWriter struct {
	h     http.Header
	wrote bool
}

func (w *silentWriter) Header() http.Header         { return w.h }
func (w *silentWriter) WriteHeader(int)             { w.wrote = true }
func (w *silentWriter) Write(b []byte) (int, error) { w.wrote = true; return len(b), nil }

func TestCancelledCallSendsNothing(t *testing.T) {
	for _, withProblem := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		var during error
		sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}, call: func(ctx context.Context, _ string, _ json.RawMessage) (tools.Outcome, *tools.Problem) {
			cancel() // the client closes the stream while the tool runs
			during = ctx.Err()
			if withProblem {
				return tools.Outcome{}, tools.NewProblem(tools.CodeUnavailable, "")
			}
			return tools.Outcome{Value: map[string]any{}}, nil
		}}
		r := newRequest(methodToolsCall, map[string]any{"name": tools.NameFolders}).WithContext(ctx)
		w := &silentWriter{h: http.Header{}}
		newServer(t, &fakeAuth{session: sess}).ServeHTTP(w, r)
		if w.wrote || during == nil || sess.closed != 1 {
			t.Fatalf("problem %v: wrote %v, ctx seen %v, closed %d", withProblem, w.wrote, during, sess.closed)
		}
	}
}

func TestValueThatCannotBeEncoded(t *testing.T) {
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}, call: func(context.Context, string, json.RawMessage) (tools.Outcome, *tools.Problem) {
		return tools.Outcome{Value: func() {}}, nil
	}}
	w := serve(newServer(t, &fakeAuth{session: sess}), newRequest(methodToolsCall, map[string]any{"name": tools.NameFolders}))
	wantError(t, w, http.StatusInternalServerError, codeInternal, true)
}

func TestBearerOf(t *testing.T) {
	for v, want := range map[string]string{
		"Bearer abc":       "abc",
		"bearer a-b.c_d~e": "a-b.c_d~e",
		"Bearer a+b/c==":   "a+b/c==",
		"Bearer a b":       "",
		"Bearer ":          "",
		"Bearer\tabc":      "",
		"Bearerabc":        "",
		"Token abc":        "",
		"Bearer é":         "",
		"Bearer a\x00":     "",
	} {
		h := http.Header{"Authorization": {v}}
		got, ok := bearerOf(h)
		if got != want || ok != (want != "") {
			t.Errorf("%q: %q %v", v, got, ok)
		}
	}
	if _, ok := bearerOf(http.Header{"Authorization": {"Bearer " + strings.Repeat("a", maxBearer)}}); !ok {
		t.Error("a token of maxBearer refused")
	}
}

func TestDecodeValue(t *testing.T) {
	enc := func(v string) string {
		return sentinelPrefix + base64.StdEncoding.EncodeToString([]byte(v)) + sentinelSuffix
	}
	cases := []struct {
		in, out string
		ok      bool
	}{
		{"mail_read", "mail_read", true},
		{enc("Hello, 世界"), "Hello, 世界", true},
		{enc(" padded "), " padded ", true},
		{enc("=?base64?literal?="), "=?base64?literal?=", true},
		{enc(""), "", true},
		{"=?base64?=", "=?base64?=", true}, // too short to be the sentinel: it is itself
		{"=?BASE64?bWFpbA==?=", "=?BASE64?bWFpbA==?=", true},
		{"=?base64?bWFpbA==", "=?base64?bWFpbA==", true},
		{"bWFpbA==?=", "bWFpbA==?=", true},
		{"=?base64?bWFpbA?=", "", false},
		{"=?base64?bWFpbB==?=", "", false},
		{"=?base64?" + base64.StdEncoding.EncodeToString([]byte{0xff}) + "?=", "", false},
		{"=?base64?bW Fp?=", "", false},
	}
	for _, c := range cases {
		out, ok := decodeValue(c.in)
		if out != c.out || ok != c.ok {
			t.Errorf("%q: %q %v", c.in, out, ok)
		}
	}
}

func TestValidID(t *testing.T) {
	for raw, ok := range map[string]bool{
		`7`: true, `-7`: true, `0`: true, `-0`: true, `"x"`: true, `""`: true, `123456789012345678901234567890`: true,
		`"x`: false, `"\q"`: false, `07`: false, `1.5`: false, `1e3`: false, `-`: false, `null`: false, `true`: false, `{}`: false, `[]`: false,
		`"` + strings.Repeat("i", maxID-2) + `"`: true, `"` + strings.Repeat("i", maxID-1) + `"`: false, ``: false,
	} {
		if validID(json.RawMessage(raw)) != ok {
			t.Errorf("%s: want %v", raw, ok)
		}
	}
}

func TestStrict(t *testing.T) {
	for body, want := range map[string]string{
		`{}`: "",
		` {"a":[{"a":1},{"a":2}],"b":{"a":{"a":3}}} `: "",
		`{"a":1,"a":2}`:          "a name is given twice in an object",
		`{"a":{"b":1,"b":1}}`:    "a name is given twice in an object",
		`[{"a":1,"a":1}]`:        "a name is given twice in an object",
		`{"a":1}{"a":1}`:         "something follows the request",
		`{"a":1} 7`:              "something follows the request",
		`{"a":1`:                 "invalid JSON",
		``:                       "no value",
		`   `:                    "no value",
		`{"a":{},"b":[],"c":""}`: "",
		strings.Repeat("[", maxDepth) + strings.Repeat("]", maxDepth):               "",
		strings.Repeat("[", maxDepth+1) + strings.Repeat("]", maxDepth+1):           "the request is nested too deep",
		strings.Repeat(`{"a":`, maxDepth+1) + "1" + strings.Repeat("}", maxDepth+1): "the request is nested too deep",
	} {
		if got := strict([]byte(body)); got != want {
			t.Errorf("%.40q: %q, want %q", body, got, want)
		}
	}
}
