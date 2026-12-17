// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build unix

package modules

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/mcp"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// rpcRequest is a request of the revision 2026-07-28, as a module's client sends it, with its
// headers mirroring the body.
func rpcRequest(method string, params map[string]any) *http.Request {
	p := map[string]any{"_meta": map[string]any{
		"io.modelcontextprotocol/protocolVersion":    mcp.Version,
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}}
	maps.Copy(p, params)
	b, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": method, "params": p})
	if err != nil {
		panic(err)
	}
	r := httptest.NewRequest(http.MethodPost, PathMCP, bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("Mcp-Method", method)
	r.Header.Set("MCP-Protocol-Version", mcp.Version)
	if n, ok := params["name"].(string); ok {
		r.Header.Set("Mcp-Name", n)
	}
	return r
}

// sendAs sends a request on the socket as the module would, under a ticket.
func (c *cworld) sendAs(ticket string, r *http.Request) *httptest.ResponseRecorder {
	r.Header.Set("Authorization", "Ticket "+ticket)
	r = r.WithContext(context.WithValue(r.Context(), peerKey{}, Peer{UID: testUID, PID: 77}))
	rec := httptest.NewRecorder()
	c.api.ServeHTTP(rec, r)
	return rec
}

// rpcAnswer is an MCP answer: a result, or an error.
type rpcAnswer struct {
	Result struct {
		Tools []struct {
			Name        string          `json:"name"`
			Annotations map[string]bool `json:"annotations"`
		} `json:"tools"`
		Structured json.RawMessage `json:"structuredContent"`
		IsError    bool            `json:"isError"`
		Meta       struct {
			Info struct {
				Version string `json:"version"`
			} `json:"io.modelcontextprotocol/serverInfo"`
		} `json:"_meta"`
	} `json:"result"`
	Error *struct {
		Code int `json:"code"`
	} `json:"error"`
}

// rpc sends an MCP request under a ticket, and reads its answer, which must be one.
func (c *cworld) rpc(ticket, method string, params map[string]any) (*httptest.ResponseRecorder, rpcAnswer) {
	c.t.Helper()
	rec := c.sendAs(ticket, rpcRequest(method, params))
	var a rpcAnswer
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		c.t.Fatalf("%s: %d, %q %s", method, rec.Code, ct, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
		c.t.Fatalf("%s: %s: %v", method, rec.Body, err)
	}
	return rec, a
}

// names are the tools a tools/list gives.
func (a rpcAnswer) names() []string {
	out := []string{}
	for _, tl := range a.Result.Tools {
		out = append(out, tl.Name)
	}
	return out
}

// problemOf is the code of a tool error.
func (a rpcAnswer) problemOf() string {
	var p tools.Problem
	if !a.Result.IsError || json.Unmarshal(a.Result.Structured, &p) != nil {
		return ""
	}
	return p.Code
}

// toolCall is the params of a tools/call.
func toolCall(name string, a map[string]any) map[string]any {
	return map[string]any{"name": name, "arguments": a}
}

// MCP on the modules' socket, under one ticket: tools/list gives the module's catalogue for the
// scopes in force, read-only, and writes no line; the answers carry the end of the ticket and the
// gateway's version. A tools/call gives what its route gives, and the same line of the audit log.
func TestMCPWitness(t *testing.T) {
	c := newCatalogWorld(t)
	ticket := c.ticket("")
	rec, a := c.rpc(ticket, "tools/list", nil)
	want := []string{tools.NameFolders, tools.NameSearch, tools.NameRead, tools.NameThread, tools.NameContactsSearch,
		tools.NameContactsRead, tools.NameDirectorySearch}
	if rec.Code != http.StatusOK || a.Error != nil || !slices.Equal(a.names(), want) {
		t.Fatalf("tools/list: %d %s", rec.Code, rec.Body)
	}
	for _, tl := range a.Result.Tools {
		if d, ok := tl.Annotations["destructiveHint"]; !tl.Annotations["readOnlyHint"] || !ok || d {
			t.Errorf("%s: annotations %v", tl.Name, tl.Annotations)
		}
	}
	if a.Result.Meta.Info.Version != "dev" {
		t.Errorf("version %q", a.Result.Meta.Info.Version)
	}
	end := c.use(ticket).Expires.UTC().Format(http.TimeFormat)
	if got := rec.Header().Get(mcp.HeaderExpires); got != end {
		t.Errorf("%s: %q, want %q", mcp.HeaderExpires, got, end)
	}
	if lines := c.written(); len(lines) != 0 {
		t.Fatalf("tools/list wrote %+v", lines)
	}

	search := map[string]any{"text": "Rendez-vous", "limit": 50}
	rec, a = c.rpc(ticket, "tools/call", toolCall(tools.NameSearch, search))
	if rec.Code != http.StatusOK || a.Error != nil || a.Result.IsError {
		t.Fatalf("tools/call: %d %s", rec.Code, rec.Body)
	}
	byRoute := ok[map[string]any](c, ticket, "POST", "/v1/mail/search", `{"text":"Rendez-vous","limit":50}`)
	var byMCP map[string]any
	if err := json.Unmarshal(a.Result.Structured, &byMCP); err != nil || !sameJSON(byMCP, byRoute) {
		t.Fatalf("by MCP %s, by the route %v", a.Result.Structured, byRoute)
	}
	lines := c.written()
	if len(lines) != 2 {
		t.Fatalf("%d lines: %+v", len(lines), lines)
	}
	l := lines[0]
	if l.Action != audit.ActionModuleCall || l.Tool != tools.NameSearch || l.Scope != string(ScopeMailSearch) ||
		l.Result != audit.ResultOK || l.Items != 2 || l.Bytes == 0 || !slices.Equal(l.Fields, []string{"text"}) ||
		l.Account == nil || l.Account.ID != goAccount || l.Target == nil || l.Target.Name != testModule {
		t.Errorf("the line: %+v", l)
	}
	if !sameJSON(lines[0], lines[1]) {
		t.Errorf("by MCP %+v, by the route %+v", lines[0], lines[1])
	}
	if b, _ := json.Marshal(lines); bytes.Contains(b, []byte("Rendez-vous")) {
		t.Error("the audit log holds the text searched")
	}
}

// tools/list follows the ticket's scopes. A tool outside them is a tool error, scope_not_granted,
// written as a route's refusal; A3, another account's message, is not found; a tool the modules do
// not have is a protocol error, and writes no line, as a route that does not exist.
func TestMCPScopes(t *testing.T) {
	c := newCatalogWorld(t)
	ticket := c.ticket("", ScopeMailSearch)
	if _, a := c.rpc(ticket, "tools/list", nil); !slices.Equal(a.names(), []string{tools.NameFolders,
		tools.NameSearch}) {
		t.Fatalf("tools/list under mail.search: %v", a.names())
	}
	own := c.seal(opaque.Message, goAccount, c.seed.Ordinary)
	if _, a := c.rpc(ticket, "tools/call", toolCall(tools.NameRead, map[string]any{"id": own})); a.problemOf() !=
		tools.CodeScopeNotGranted {
		t.Fatalf("mail_read outside the ticket: %+v", a)
	}
	rec, a := c.rpc(ticket, "tools/call", toolCall("mail_send", map[string]any{}))
	if rec.Code != http.StatusBadRequest || a.Error == nil || a.Error.Code != -32602 {
		t.Fatalf("mail_send: %d %s", rec.Code, rec.Body)
	}
	lines := c.written()
	if len(lines) != 1 || lines[0].Tool != tools.NameRead || lines[0].Scope != string(ScopeMailRead) ||
		lines[0].Result != audit.ResultRefused || lines[0].Code != tools.CodeScopeNotGranted {
		t.Fatalf("lines: %+v", lines)
	}

	ticket = c.ticket("")
	if _, a := c.rpc(ticket, "tools/call", toolCall(tools.NameRead, map[string]any{"id": own})); a.Result.IsError {
		t.Fatalf("witness, this account's message: %s", a.Result.Structured)
	}
	theirs := c.seal(opaque.Message, goOther, c.other.Ordinary)
	if _, a := c.rpc(ticket, "tools/call", toolCall(tools.NameRead, map[string]any{"id": theirs})); a.problemOf() !=
		tools.CodeNotFound {
		t.Fatalf("another account's message: %+v", a)
	}
}

// A17 by MCP: each tools/call is counted as a route's call; 60 a minute, then HTTP 429 with
// Retry-After. As at the door, tools/list is not counted.
func TestMCPCaps(t *testing.T) {
	c := newCatalogWorld(t)
	ticket := c.ticket("")
	for range userPerMinute {
		if rec, _ := c.rpc(ticket, "tools/list", nil); rec.Code != http.StatusOK {
			t.Fatalf("tools/list: %d", rec.Code)
		}
	}
	for i := range userPerMinute {
		if rec, a := c.rpc(ticket, "tools/call", toolCall(tools.NameFolders, map[string]any{})); rec.Code !=
			http.StatusOK || a.Result.IsError {
			t.Fatalf("call %d: %d %s", i+1, rec.Code, rec.Body)
		}
	}
	rec, a := c.rpc(ticket, "tools/call", toolCall(tools.NameFolders, map[string]any{}))
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "1" || a.Error == nil {
		t.Fatalf("the 61st call: %d, Retry-After %q, %s", rec.Code, rec.Header().Get("Retry-After"), rec.Body)
	}
	if n := len(c.written()); n != userPerMinute+1 {
		t.Fatalf("%d lines for %d calls", n, userPerMinute+1)
	}
}

// The door's bounds stay: a request from a web page is refused, as one past 1 MiB, declared or
// not; none writes a line. A ticket the socket refuses never reaches the server.
func TestMCPBounds(t *testing.T) {
	c := newCatalogWorld(t)
	ticket := c.ticket("")
	r := rpcRequest("tools/list", nil)
	r.Header.Set("Origin", "https://exemple.test")
	if rec := c.sendAs(ticket, r); rec.Code != http.StatusForbidden {
		t.Fatalf("Origin: %d %s", rec.Code, rec.Body)
	}
	r = rpcRequest("tools/list", nil)
	r.ContentLength = mcp.MaxRequest + 1
	if rec := c.sendAs(ticket, r); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("past 1 MiB: %d %s", rec.Code, rec.Body)
	}
	huge := rpcRequest("tools/call", toolCall(tools.NameSearch, map[string]any{"text": strings.Repeat("a", MaxBody)}))
	huge.ContentLength = -1 // undeclared: the reading stops at 1 MiB
	if rec := c.sendAs(ticket, huge); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("a body past 1 MiB, undeclared: %d", rec.Code)
	}
	if rec := c.sendAs("pas-un-ticket", rpcRequest("tools/list", nil)); code(t, rec) != tools.CodeUnauthenticated {
		t.Fatalf("an unknown ticket: %d %s", rec.Code, rec.Body)
	}
	if lines := c.written(); len(lines) != 0 {
		t.Fatalf("lines: %+v", lines)
	}
}

// A line that cannot be written withholds the result: a tool error, unavailable, without what the
// tool read.
func TestMCPAuditWithheld(t *testing.T) {
	c := newCatalogWorld(t)
	ticket := c.ticket("")
	c.auditErr = errors.New("disque plein")
	rec, a := c.rpc(ticket, "tools/call", toolCall(tools.NameFolders, map[string]any{}))
	if a.problemOf() != tools.CodeUnavailable || strings.Contains(rec.Body.String(), "Inbox") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}
