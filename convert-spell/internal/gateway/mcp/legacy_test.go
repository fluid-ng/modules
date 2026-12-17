// SPDX-License-Identifier: AGPL-3.0-or-later

package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// versionKey is MCP-Protocol-Version as Go keeps it in an http.Header, for a header set by hand.
var versionKey = http.CanonicalHeaderKey(headerVersion)

// legacyBody builds a request of an earlier revision: no _meta, unless params bring one.
func legacyBody(method string, params map[string]any) string {
	m := map[string]any{"jsonrpc": "2.0", "id": 7, "method": method}
	if params != nil {
		m["params"] = params
	}
	b, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// legacyRequest builds a POST a client of an earlier revision sends after initialize: its version
// in MCP-Protocol-Version, and none of the headers 2026-07-28 added.
func legacyRequest(version, method string, params map[string]any) *http.Request {
	r := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(legacyBody(method, params)))
	r.Header.Set("Authorization", "Bearer "+testBearer)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	if version != "" {
		r.Header.Set(headerVersion, version)
	}
	return r
}

func initParams(version any) map[string]any {
	return map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"roots": map[string]any{"listChanged": true}},
		"clientInfo":      map[string]any{"name": "old-client", "version": "1"},
	}
}

// members decodes a result and checks it has exactly the members named.
func members(t testing.TB, w *httptest.ResponseRecorder, want ...string) map[string]json.RawMessage {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	a := decodeAnswer(t, w)
	if string(a.ID) != "7" {
		t.Fatalf("id %s", a.ID)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(a.Result, &got); err != nil {
		t.Fatal(err)
	}
	var names []string
	for k := range got {
		names = append(names, k)
	}
	sort.Strings(names)
	sort.Strings(want)
	if fmt.Sprint(names) != fmt.Sprint(want) {
		t.Fatalf("members %v, want %v: %s", names, want, a.Result)
	}
	return got
}

// legacyToolResult decodes a tools/call result of an earlier revision: one text, the structured
// content, and isError only when it is one.
func legacyToolResult(t testing.TB, w *httptest.ResponseRecorder, isError bool) (json.RawMessage, string) {
	t.Helper()
	want := []string{"content", "structuredContent"}
	if isError {
		want = append(want, "isError")
	}
	got := members(t, w, want...)
	if isError && string(got["isError"]) != "true" {
		t.Fatalf("isError %s", got["isError"])
	}
	var content []textContent
	if err := json.Unmarshal(got["content"], &content); err != nil || len(content) != 1 || content[0].Type != "text" {
		t.Fatalf("content %s", got["content"])
	}
	return got["structuredContent"], content[0].Text
}

// recorded gives an answer read over the wire the form of one served in the test.
func recorded(resp *http.Response, b []byte) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	for k, v := range resp.Header {
		w.Header()[k] = v
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(b)
	return w
}

// TestLegacyClient plays a client of each earlier revision over the wire, from initialize to the
// reading of every message: no session is made, GET stays 405, and no hidden order reaches it.
func TestLegacyClient(t *testing.T) {
	for _, version := range []string{"2025-11-25", "2025-06-18"} {
		t.Run(version, func(t *testing.T) {
			sess, seed := mailbox(t, tools.ScopeSearch, tools.ScopeRead)
			srv := httptest.NewServer(newServer(t, &fakeAuth{session: sess}))
			defer srv.Close()
			send := func(method, header string, body string) (*http.Response, []byte) {
				req, err := http.NewRequest(method, srv.URL+Path, strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+testBearer)
				req.Header.Set("Accept", "application/json, text/event-stream")
				if method == http.MethodPost {
					req.Header.Set("Content-Type", "application/json")
				}
				if header != "" {
					req.Header.Set("mcp-protocol-version", header)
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
				if resp.Header.Get("Mcp-Session-Id") != "" {
					t.Fatal("a session was made")
				}
				return resp, b
			}
			result := func(resp *http.Response, b []byte, want ...string) map[string]json.RawMessage {
				t.Helper()
				return members(t, recorded(resp, b), want...)
			}

			resp, b := send(http.MethodPost, "", legacyBody(methodInitialize, initParams(version)))
			got := result(resp, b, "protocolVersion", "capabilities", "serverInfo", "instructions")
			if string(got["protocolVersion"]) != `"`+version+`"` || string(got["capabilities"]) != `{"tools":{}}` ||
				string(got["serverInfo"]) != `{"name":"fluid-ng-gateway","version":"0.0.0-test"}` {
				t.Fatalf("%s", b)
			}
			var instr string
			if err := json.Unmarshal(got["instructions"], &instr); err != nil || instr != instructions {
				t.Fatalf("instructions %s", got["instructions"])
			}

			resp, b = send(http.MethodPost, version, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
			if resp.StatusCode != http.StatusAccepted || len(b) != 0 {
				t.Fatalf("initialized: %d %s", resp.StatusCode, b)
			}
			resp, _ = send(http.MethodGet, version, "")
			if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != http.MethodPost {
				t.Fatalf("GET: %d %v", resp.StatusCode, resp.Header)
			}
			resp, b = send(http.MethodPost, version, legacyBody(methodPing, nil))
			if got := result(resp, b); len(got) != 0 || !bytes.Contains(b, []byte(`"result":{}`)) {
				t.Fatalf("ping: %s", b)
			}

			resp, b = send(http.MethodPost, version, legacyBody(methodToolsList, nil))
			got = result(resp, b, "tools")
			var list []tools.Tool
			if err := json.Unmarshal(got["tools"], &list); err != nil {
				t.Fatal(err)
			}
			want, err := json.Marshal(tools.Catalog([]tools.Scope{tools.ScopeSearch, tools.ScopeRead}))
			if err != nil {
				t.Fatal(err)
			}
			if string(got["tools"]) != string(want) || len(list) != 3 {
				t.Fatalf("tools %s, want %s", got["tools"], want)
			}

			call := func(name string, args map[string]any) (json.RawMessage, string, []byte) {
				t.Helper()
				resp, b := send(http.MethodPost, version, legacyBody(methodToolsCall, map[string]any{"name": name, "arguments": args}))
				structured, text := legacyToolResult(t, recorded(resp, b), false)
				if text != string(structured) {
					t.Fatalf("%s: text and structured content differ: %s", name, b)
				}
				return structured, text, b
			}
			if _, text, _ := call(tools.NameFolders, map[string]any{}); !strings.Contains(text, `"role":"inbox"`) {
				t.Fatalf("folders: %s", text)
			}
			structured, _, _ := call(tools.NameSearch, map[string]any{"limit": 50})
			var page struct {
				Items []struct {
					ID string `json:"id"`
				} `json:"items"`
			}
			if err := json.Unmarshal(structured, &page); err != nil || len(page.Items) < len(seed.Hidden) {
				t.Fatalf("search: %v %s", err, structured)
			}
			for _, it := range page.Items {
				_, _, b := call(tools.NameRead, map[string]any{"id": it.ID})
				for _, order := range seed.HiddenOrders {
					if bytes.Contains(b, []byte(order)) {
						t.Fatalf("hidden order %q reached the client", order)
					}
				}
			}
			// Every POST was a request of its own, its session closed, and only the tools/call reached
			// the mailbox.
			if sess.closed != 6+len(page.Items) || len(sess.calls) != 2+len(page.Items) {
				t.Fatalf("closed %d calls %v", sess.closed, sess.calls)
			}
		})
	}
}

// TestBothErasGiveTheSameAnswer: an earlier revision changes the form of an answer, never what the
// model reads.
func TestBothErasGiveTheSameAnswer(t *testing.T) {
	sess, _ := mailbox(t, tools.ScopeSearch)
	s := newServer(t, &fakeAuth{session: sess})
	for _, c := range []struct {
		name    string
		args    map[string]any
		isError bool
	}{
		{tools.NameFolders, map[string]any{}, false},
		{tools.NameSearch, map[string]any{"limit": 50}, false},
		{tools.NameRead, map[string]any{"id": "x"}, true},
	} {
		params := map[string]any{"name": c.name, "arguments": c.args}
		structured, text, isErr := toolResult(t, serve(s, newRequest(methodToolsCall, params)))
		oldStructured, oldText := legacyToolResult(t, serve(s, legacyRequest("2025-11-25", methodToolsCall, params)), c.isError)
		if isErr != c.isError || string(oldStructured) != string(structured) || oldText != text {
			t.Errorf("%s: %s %q, then %s %q", c.name, structured, text, oldStructured, oldText)
		}
	}
	w := serve(s, newRequest(methodToolsList, nil))
	var modern struct {
		Result struct {
			Tools json.RawMessage `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &modern); err != nil {
		t.Fatal(err)
	}
	// The same list in the three revisions, outputSchema included.
	if !bytes.Contains(modern.Result.Tools, []byte(`"outputSchema":{"type":"object","anyOf":[`)) {
		t.Fatalf("no outputSchema: %s", modern.Result.Tools)
	}
	for _, v := range legacyVersions {
		if got := members(t, serve(s, legacyRequest(v, methodToolsList, nil)), "tools"); string(got["tools"]) != string(modern.Result.Tools) {
			t.Fatalf("%s: %s, then %s", v, modern.Result.Tools, got["tools"])
		}
	}
}

func TestInitializeAgreesOnAVersion(t *testing.T) {
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}}
	s := newServer(t, &fakeAuth{session: sess})
	for asked, want := range map[string]string{
		"2025-11-25": "2025-11-25",
		"2025-06-18": "2025-06-18",
		"2025-03-26": "2025-11-25",
		"2024-11-05": "2025-11-25",
		"2026-07-28": "2025-11-25",
		"1900-01-01": "2025-11-25",
		"":           "2025-11-25",
	} {
		r := legacyRequest("", methodInitialize, initParams(asked))
		w := serve(s, r)
		got := members(t, w, "protocolVersion", "capabilities", "serverInfo", "instructions")
		if string(got["protocolVersion"]) != `"`+want+`"` {
			t.Errorf("%q: %s", asked, got["protocolVersion"])
		}
		if asked != want && asked != "" && strings.Contains(w.Body.String(), asked) {
			t.Errorf("%q: the answer gives back a version it does not answer", asked)
		}
		if w.Header().Get("Mcp-Session-Id") != "" {
			t.Fatal("a session was made")
		}
	}
	// MCP-Protocol-Version means nothing on initialize: whatever it says, the handshake is answered.
	for _, h := range [][]string{{"2025-03-26"}, {Version}, {"2025-11-25", "2025-06-18"}, {"x\x01"}} {
		r := legacyRequest("", methodInitialize, initParams("2025-06-18"))
		r.Header[versionKey] = h
		if got := members(t, serve(s, r), "protocolVersion", "capabilities", "serverInfo", "instructions"); string(got["protocolVersion"]) != `"2025-06-18"` {
			t.Errorf("%q: %s", h, got["protocolVersion"])
		}
	}
	// Nor does a _meta that names a version of 2026-07-28: initialize is of the earlier revisions.
	p := initParams("2025-11-25")
	p["_meta"] = map[string]any{metaVersion: Version, metaCapabilities: map[string]any{}}
	members(t, serve(s, legacyRequest("", methodInitialize, p)), "protocolVersion", "capabilities", "serverInfo", "instructions")
	if len(sess.calls) != 0 {
		t.Fatalf("calls %v", sess.calls)
	}
}

func TestInitializeParams(t *testing.T) {
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}}
	s := newServer(t, &fakeAuth{session: sess})
	with := func(change func(p map[string]any)) map[string]any {
		p := initParams("2025-11-25")
		change(p)
		return p
	}
	for name, params := range map[string]map[string]any{
		"no params":             nil,
		"no version":            with(func(p map[string]any) { delete(p, "protocolVersion") }),
		"version a number":      with(func(p map[string]any) { p["protocolVersion"] = 20251125 }),
		"version null":          with(func(p map[string]any) { p["protocolVersion"] = nil }),
		"no capabilities":       with(func(p map[string]any) { delete(p, "capabilities") }),
		"capabilities an array": with(func(p map[string]any) { p["capabilities"] = []any{} }),
		"capabilities null":     with(func(p map[string]any) { p["capabilities"] = nil }),
		"no clientInfo":         with(func(p map[string]any) { delete(p, "clientInfo") }),
		"clientInfo a string":   with(func(p map[string]any) { p["clientInfo"] = "old-client" }),
		"unknown member":        with(func(p map[string]any) { p["extra"] = 1 }),
		"_meta null":            with(func(p map[string]any) { p["_meta"] = nil }),
		"_meta an array":        with(func(p map[string]any) { p["_meta"] = []any{} }),
	} {
		t.Run(name, func(t *testing.T) {
			wantError(t, serve(s, legacyRequest("", methodInitialize, params)), http.StatusBadRequest, codeInvalidParams, true)
		})
	}
	// A client's own _meta is its own.
	members(t, serve(s, legacyRequest("", methodInitialize, with(func(p map[string]any) { p["_meta"] = map[string]any{"progressToken": 1} }))),
		"protocolVersion", "capabilities", "serverInfo", "instructions")

	// The headers of 2026-07-28 that mirror the body may be sent; then they say what it says.
	for name, c := range map[string]struct {
		set func(h http.Header)
		ok  bool
	}{
		"Mcp-Method":            {func(h http.Header) { h.Set(headerMethod, methodInitialize) }, true},
		"other Mcp-Method":      {func(h http.Header) { h.Set(headerMethod, methodToolsList) }, false},
		"two Mcp-Method":        {func(h http.Header) { h[headerMethod] = []string{methodInitialize, methodInitialize} }, false},
		"Mcp-Method in base64":  {func(h http.Header) { h.Set(headerMethod, b64(methodInitialize)) }, false},
		"Mcp-Name":              {func(h http.Header) { h.Set(headerName, "x") }, false},
		"empty Mcp-Name":        {func(h http.Header) { h[headerName] = []string{""} }, false},
		"Mcp-Method, tab after": {func(h http.Header) { h.Set(headerMethod, methodInitialize+"\t") }, false},
	} {
		r := legacyRequest("", methodInitialize, initParams("2025-11-25"))
		c.set(r.Header)
		w := serve(s, r)
		if c.ok {
			members(t, w, "protocolVersion", "capabilities", "serverInfo", "instructions")
			continue
		}
		t.Run(name, func(t *testing.T) { wantError(t, w, http.StatusBadRequest, codeHeaderMismatch, true) })
	}
}

func b64(v string) string {
	return sentinelPrefix + base64.StdEncoding.EncodeToString([]byte(v)) + sentinelSuffix
}

// TestLegacyVersionHeader: after initialize, a request of an earlier revision is served only
// under a version this server answers, named once.
func TestLegacyVersionHeader(t *testing.T) {
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}}
	s := newServer(t, &fakeAuth{session: sess})
	served := 0
	serve := func(s http.Handler, r *http.Request) *httptest.ResponseRecorder {
		served++
		return serve(s, r)
	}
	// A version the answer cannot give back as it came, a tab or a space in it, is given back empty.
	unsupported := map[string]string{
		"": "", "2025-03-26": "2025-03-26", "2024-11-05": "2024-11-05", strings.Repeat("9", 33): "",
		"2025-11-25\t": "", "2025 11 25": "", strings.Repeat("9", 32): strings.Repeat("9", 32),
	}
	for v, requested := range unsupported {
		a := wantError(t, serve(s, legacyRequest(v, methodToolsList, nil)), http.StatusBadRequest, codeUnsupportedVersion, true)
		var d versionData
		if err := json.Unmarshal(a.Error.Data, &d); err != nil || fmt.Sprint(d.Supported) != "[2026-07-28 2025-11-25 2025-06-18]" || d.Requested != requested {
			t.Errorf("%q: %s", v, a.Error.Data)
		}
	}
	for name, h := range map[string][]string{
		"two versions":      {"2025-11-25", "2025-06-18"},
		"the same twice":    {"2025-11-25", "2025-11-25"},
		"a control":         {"2025-11-25\x01"},
		"a byte over ASCII": {"2025-11-25\xc3\xa9"},
	} {
		r := legacyRequest("", methodToolsList, nil)
		r.Header[versionKey] = h
		t.Run(name, func(t *testing.T) { wantError(t, serve(s, r), http.StatusBadRequest, codeHeaderMismatch, true) })
	}
	// A version of 2026-07-28 in the header, even beside another, makes it a request of 2026-07-28,
	// which has no _meta here.
	for _, h := range [][]string{{Version}, {"2025-11-25", Version}} {
		r := legacyRequest("", methodToolsList, nil)
		r.Header[versionKey] = h
		a := wantError(t, serve(s, r), http.StatusBadRequest, codeInvalidParams, true)
		if a.Error.Message != "the request has no _meta" {
			t.Errorf("%q: %q", h, a.Error.Message)
		}
	}
	// And a _meta that names a version, of whatever value, makes it a request of 2026-07-28.
	for _, v := range []any{"2025-11-25", 7, nil} {
		params := map[string]any{"_meta": map[string]any{metaVersion: v, metaCapabilities: map[string]any{}}}
		r := legacyRequest("2025-11-25", methodToolsList, params)
		r.Header.Set(headerMethod, methodToolsList)
		w := serve(s, r)
		if w.Code != http.StatusBadRequest || bytes.Contains(w.Body.Bytes(), []byte(`"tools"`)) {
			t.Errorf("%v: %d %s", v, w.Code, w.Body)
		}
	}
	if len(sess.calls) != 0 || sess.closed != served || served != 16 {
		t.Fatalf("calls %v closed %d of %d", sess.calls, sess.closed, served)
	}
}

func TestLegacy(t *testing.T) {
	cases := []struct {
		name   string
		header http.Header
		params map[string]json.RawMessage
		want   bool
	}{
		{"nothing", nil, nil, true},
		{"a legacy header", http.Header{versionKey: {"2025-11-25"}}, nil, true},
		{"an unknown header", http.Header{versionKey: {"2025-03-26"}}, nil, true},
		{"this revision's header", http.Header{versionKey: {Version}}, nil, false},
		{"this revision's header second", http.Header{versionKey: {"2025-11-25", Version}}, nil, false},
		{"a version in _meta", nil, map[string]json.RawMessage{"_meta": json.RawMessage(`{"io.modelcontextprotocol/protocolVersion":"x"}`)}, false},
		{"a null version in _meta", nil, map[string]json.RawMessage{"_meta": json.RawMessage(`{"io.modelcontextprotocol/protocolVersion":null}`)}, false},
		{"a _meta of the client's own", nil, map[string]json.RawMessage{"_meta": json.RawMessage(`{"progressToken":1}`)}, true},
		{"a null _meta", nil, map[string]json.RawMessage{"_meta": json.RawMessage(`null`)}, true},
		{"an array _meta", nil, map[string]json.RawMessage{"_meta": json.RawMessage(`[{"io.modelcontextprotocol/protocolVersion":"x"}]`)}, true},
		{"a broken _meta", nil, map[string]json.RawMessage{"_meta": json.RawMessage(`{"io.modelcontextprotocol/protocolVersion"`)}, true},
	}
	for _, c := range cases {
		if got := legacy(c.header, c.params); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestLegacyHeadersMirrorTheBody(t *testing.T) {
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}}
	s := newServer(t, &fakeAuth{session: sess})
	cases := []struct {
		name   string
		method string
		set    func(h http.Header)
		ok     bool
	}{
		{"none", methodToolsCall, func(http.Header) {}, true},
		{"Mcp-Method", methodToolsCall, func(h http.Header) { h.Set(headerMethod, methodToolsCall) }, true},
		{"Mcp-Name", methodToolsCall, func(h http.Header) { h.Set(headerName, tools.NameSearch) }, true},
		{"Mcp-Name in base64", methodToolsCall, func(h http.Header) { h.Set(headerName, b64(tools.NameSearch)) }, true},
		{"both", methodToolsCall, func(h http.Header) {
			h.Set(headerMethod, methodToolsCall)
			h.Set(headerName, tools.NameSearch)
		}, true},
		{"other Mcp-Method", methodToolsCall, func(h http.Header) { h.Set(headerMethod, methodToolsList) }, false},
		{"Mcp-Method in another case", methodToolsCall, func(h http.Header) { h.Set(headerMethod, "Tools/Call") }, false},
		{"two Mcp-Method", methodToolsCall, func(h http.Header) { h[headerMethod] = []string{methodToolsCall, methodToolsCall} }, false},
		{"empty Mcp-Method", methodToolsCall, func(h http.Header) { h[headerMethod] = []string{""} }, false},
		{"other Mcp-Name", methodToolsCall, func(h http.Header) { h.Set(headerName, tools.NameFolders) }, false},
		{"other Mcp-Name in base64", methodToolsCall, func(h http.Header) { h.Set(headerName, b64(tools.NameFolders)) }, false},
		{"two Mcp-Name", methodToolsCall, func(h http.Header) { h[headerName] = []string{tools.NameSearch, tools.NameSearch} }, false},
		{"Mcp-Name invalid base64", methodToolsCall, func(h http.Header) { h.Set(headerName, sentinelPrefix+"!!!!"+sentinelSuffix) }, false},
		{"Mcp-Name control", methodToolsCall, func(h http.Header) { h[headerName] = []string{"mail_search\x7f"} }, false},
		{"Mcp-Name on tools/list", methodToolsList, func(h http.Header) { h.Set(headerName, tools.NameFolders) }, false},
		{"Mcp-Name on ping", methodPing, func(h http.Header) { h[headerName] = []string{""} }, false},
		{"Mcp-Method on ping", methodPing, func(h http.Header) { h.Set(headerMethod, methodPing) }, true},
	}
	calls := 0
	for _, c := range cases {
		var params map[string]any
		if c.method == methodToolsCall {
			params = map[string]any{"name": tools.NameSearch}
		}
		r := legacyRequest("2025-11-25", c.method, params)
		c.set(r.Header)
		w := serve(s, r)
		if c.ok {
			if w.Code != http.StatusOK {
				t.Errorf("%s: %d %s", c.name, w.Code, w.Body)
			}
			if c.method == methodToolsCall {
				calls++
			}
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			a := wantError(t, w, http.StatusBadRequest, codeHeaderMismatch, true)
			for _, leak := range []string{"Tools/Call", tools.NameFolders, tools.NameSearch, "!!!!"} {
				if strings.Contains(a.Error.Message, leak) {
					t.Fatalf("the message carries a value: %q", a.Error.Message)
				}
			}
		})
	}
	if len(sess.calls) != calls {
		t.Fatalf("calls %v, want %d", sess.calls, calls)
	}
}

func TestLegacyMethodsAndParams(t *testing.T) {
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}}
	s := newServer(t, &fakeAuth{session: sess})
	for _, m := range []string{methodDiscover, "resources/list", "prompts/list", "logging/setLevel", "completion/complete", "tasks/list", "subscriptions/listen"} {
		wantError(t, serve(s, legacyRequest("2025-11-25", m, nil)), http.StatusNotFound, codeMethodNotFound, true)
	}
	refused := []struct {
		method string
		params map[string]any
	}{
		{methodPing, map[string]any{"extra": 1}},
		{methodPing, map[string]any{"_meta": nil}},
		{methodToolsList, map[string]any{"cursor": "abc"}},
		{methodToolsList, map[string]any{"cursor": ""}},
		{methodToolsList, map[string]any{"extra": 1}},
		{methodToolsList, map[string]any{"_meta": []any{}}},
		{methodToolsCall, nil},
		{methodToolsCall, map[string]any{"name": 7}},
		{methodToolsCall, map[string]any{"name": tools.NameFolders, "task": map[string]any{}}},
		{methodToolsCall, map[string]any{"name": tools.NameFolders, "inputResponses": nil}},
		{methodToolsCall, map[string]any{"name": tools.NameFolders, "requestState": nil}},
		{methodToolsCall, map[string]any{"name": "mail_send"}},
		{methodToolsCall, map[string]any{"name": tools.NameFolders, "_meta": "x"}},
	}
	for _, c := range refused {
		a := wantError(t, serve(s, legacyRequest("2025-06-18", c.method, c.params)), http.StatusBadRequest, codeInvalidParams, true)
		if strings.Contains(a.Error.Message, "mail_send") {
			t.Fatalf("the message carries a value: %q", a.Error.Message)
		}
	}
	// A name that is not a string is said as such, before the tool is looked up.
	a := wantError(t, serve(s, legacyRequest("2025-11-25", methodToolsCall, map[string]any{"name": 7})), http.StatusBadRequest, codeInvalidParams, true)
	if a.Error.Message != "params.name must be a string" {
		t.Fatalf("%q", a.Error.Message)
	}
	accepted := []struct {
		method string
		params map[string]any
	}{
		{methodPing, map[string]any{"_meta": map[string]any{"progressToken": "p"}}},
		{methodToolsList, map[string]any{"cursor": nil}},
		{methodToolsList, map[string]any{"_meta": map[string]any{}}},
		{methodToolsCall, map[string]any{"name": tools.NameFolders, "arguments": nil}},
		{methodToolsCall, map[string]any{"name": tools.NameFolders, "_meta": map[string]any{"progressToken": 1}}},
	}
	for _, c := range accepted {
		if w := serve(s, legacyRequest("2025-06-18", c.method, c.params)); w.Code != http.StatusOK {
			t.Errorf("%s %v: %d %s", c.method, c.params, w.Code, w.Body)
		}
	}
	if len(sess.calls) != 2 {
		t.Fatalf("calls %v", sess.calls)
	}
}

func TestLegacyProblems(t *testing.T) {
	sess, _ := mailbox(t, tools.ScopeSearch)
	s := newServer(t, &fakeAuth{session: sess})
	structured, text := legacyToolResult(t, serve(s, legacyRequest("2025-11-25", methodToolsCall,
		map[string]any{"name": tools.NameRead, "arguments": map[string]any{"id": "x"}})), true)
	var p tools.Problem
	if err := json.Unmarshal(structured, &p); err != nil || p.Code != tools.CodeScopeNotGranted ||
		text != "scope_not_granted: this connection does not have mail.read" {
		t.Fatalf("%s %q", structured, text)
	}

	// A grant refused during the call is the same 401 as a refused token.
	bad := legacyRequest("2025-11-25", methodToolsCall, map[string]any{"name": tools.NameFolders})
	bad.Header.Set("Authorization", "Bearer wrong")
	want := refused(serve(s, bad))
	dead := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}, call: func(context.Context, string, json.RawMessage) (tools.Outcome, *tools.Problem) {
		return tools.Outcome{}, tools.NewProblem(tools.CodeUnauthenticated, "")
	}}
	if got := refused(serve(newServer(t, &fakeAuth{session: dead}),
		legacyRequest("2025-11-25", methodToolsCall, map[string]any{"name": tools.NameFolders}))); got != want {
		t.Fatalf("%s, want %s", got, want)
	}

	// A rate is a 429, with its wait.
	limited := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}, call: func(context.Context, string, json.RawMessage) (tools.Outcome, *tools.Problem) {
		p := tools.NewProblem(tools.CodeRateLimited, "")
		p.RetryAfter = 30
		return tools.Outcome{}, p
	}}
	w := serve(newServer(t, &fakeAuth{session: limited}), legacyRequest("2025-06-18", methodToolsCall, map[string]any{"name": tools.NameFolders}))
	wantError(t, w, http.StatusTooManyRequests, codeRateLimited, true)
	if w.Header().Get("Retry-After") != "30" {
		t.Fatalf("Retry-After %q", w.Header().Get("Retry-After"))
	}
}
