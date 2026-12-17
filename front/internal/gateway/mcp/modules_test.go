// SPDX-License-Identifier: AGPL-3.0-or-later

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// listedTools reads the names of a tools/list, and checks each tool's annotations: read-only,
// and destructiveHint false rather than absent.
func listedTools(t testing.TB, raw json.RawMessage) []string {
	t.Helper()
	var list []struct {
		Name        string          `json:"name"`
		Annotations map[string]bool `json:"annotations"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatalf("tools %s: %v", raw, err)
	}
	names := []string{}
	for _, tl := range list {
		names = append(names, tl.Name)
		if d, ok := tl.Annotations["destructiveHint"]; !tl.Annotations["readOnlyHint"] || !ok || d {
			t.Errorf("%s: annotations %v", tl.Name, tl.Annotations)
		}
	}
	return names
}

// The catalogue a server serves, under every scope: the door's, or with Modules a module's, in
// both eras. A tool of the modules alone is unknown to the door, and its session is not called;
// a module's server calls it.
func TestModulesCatalogue(t *testing.T) {
	every := []tools.Scope{tools.ScopeSearch, tools.ScopeRead, tools.ScopeContacts, tools.ScopeDirectory}
	door := []string{tools.NameFolders, tools.NameSearch, tools.NameRead}
	theirs := []string{tools.NameThread, tools.NameContactsSearch, tools.NameContactsRead, tools.NameDirectorySearch}
	for _, modules := range []bool{false, true} {
		sess := &stubSession{scopes: every}
		s, err := New(Config{Path: "/v1/mcp", Modules: modules, Version: "0.0.0-test",
			Authenticate: func(*http.Request) (Session, error) { return sess, nil }})
		if err != nil {
			t.Fatal(err)
		}
		at := func(r *http.Request) *http.Request {
			r.URL.Path = "/v1/mcp"
			return r
		}
		want := door
		if modules {
			want = slices.Concat(door, theirs)
		}
		var res struct {
			Tools json.RawMessage `json:"tools"`
		}
		if err := json.Unmarshal(decodeAnswer(t, serve(s, at(newRequest(methodToolsList, nil)))).Result,
			&res); err != nil {
			t.Fatal(err)
		}
		if got := listedTools(t, res.Tools); !slices.Equal(got, want) {
			t.Errorf("modules %v: tools %v, want %v", modules, got, want)
		}
		old := members(t, serve(s, at(legacyRequest("2025-11-25", methodToolsList, nil))), "tools")
		if got := listedTools(t, old["tools"]); !slices.Equal(got, want) {
			t.Errorf("modules %v, an earlier era: tools %v, want %v", modules, got, want)
		}

		called := []string{}
		for _, name := range theirs {
			w := serve(s, at(newRequest(methodToolsCall, map[string]any{"name": name, "arguments": map[string]any{}})))
			if !modules {
				wantError(t, w, http.StatusBadRequest, codeInvalidParams, true)
				continue
			}
			called = append(called, name)
			if _, _, isError := toolResult(t, w); isError {
				t.Errorf("%s: a tool error", name)
			}
		}
		if !slices.Equal(sess.calls, called) {
			t.Errorf("modules %v: the session called for %v, want %v", modules, sess.calls, called)
		}
	}
}

// A call whose context ends while it runs: the door sends nothing, its client being gone; a
// module's server answers, the end being its ticket's.
func TestModulesCallCut(t *testing.T) {
	for _, modules := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch},
			call: func(context.Context, string, json.RawMessage) (tools.Outcome, *tools.Problem) {
				cancel()
				return tools.Outcome{}, tools.NewProblem(tools.CodeUnavailable, "")
			}}
		s, err := New(Config{Path: "/v1/mcp", Modules: modules,
			Authenticate: func(*http.Request) (Session, error) { return sess, nil }})
		if err != nil {
			t.Fatal(err)
		}
		r := newRequest(methodToolsCall, map[string]any{"name": tools.NameSearch, "arguments": map[string]any{}})
		r = r.WithContext(ctx)
		r.URL.Path = "/v1/mcp"
		w := serve(s, r)
		if len(sess.calls) != 1 {
			t.Fatalf("modules %v: calls %v", modules, sess.calls)
		}
		if !modules {
			if w.Body.Len() != 0 {
				t.Errorf("the door answered a client gone: %s", w.Body)
			}
			continue
		}
		if structured, _, isError := toolResult(t, w); !isError ||
			!bytes.Contains(structured, []byte(`"code":"unavailable"`)) {
			t.Errorf("a module's cut call: %s", structured)
		}
	}
}
