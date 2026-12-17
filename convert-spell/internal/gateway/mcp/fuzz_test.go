// SPDX-License-Identifier: AGPL-3.0-or-later

package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

var fuzzBodies = []string{
	rpcBody(methodDiscover, nil),
	rpcBody(methodToolsList, nil),
	rpcBody(methodToolsCall, map[string]any{"name": tools.NameFolders}),
	rpcBody(methodToolsCall, map[string]any{"name": tools.NameSearch, "arguments": map[string]any{"text": "a"}}),
	`{"jsonrpc":"2.0","method":"notifications/cancelled"}`,
	`{"jsonrpc":"2.0","id":"a","method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
	legacyBody(methodInitialize, initParams("2025-11-25")),
	legacyBody(methodPing, nil),
	legacyBody(methodToolsList, nil),
	legacyBody(methodToolsCall, map[string]any{"name": tools.NameFolders}),
	`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
	`{"jsonrpc":"2.0","id":1,"method":"tools/call","method":"server/discover"}`,
	`[{"jsonrpc":"2.0","id":1,"method":"tools/list"}]`,
	`{"jsonrpc":"2.0","id":1,"result":{}}`,
	`{"a":{"b":[1,{"c":2,"c":3}]}}`,
}

func FuzzParse(f *testing.F) {
	for _, b := range fuzzBodies {
		f.Add([]byte(b))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		if msg := strict(body); msg == "" && !json.Valid(body) {
			t.Fatalf("strict accepts invalid JSON %q", body)
		}
		req, rerr := parse(body)
		if (req == nil) == (rerr == nil) {
			t.Fatalf("parse %q: %v %v", body, req, rerr)
		}
		if rerr != nil {
			if rerr.id != nil && !validID(rerr.id) {
				t.Fatalf("error id %q", rerr.id)
			}
			return
		}
		if !utf8.Valid(body) || strict(body) != "" || req.method == "" {
			t.Fatalf("accepted %q", body)
		}
		if req.id != nil && !validID(req.id) {
			t.Fatalf("id %q", req.id)
		}
		// What was read is what encoding/json reads: one object whose members are all known.
		var env map[string]json.RawMessage
		if err := json.Unmarshal(body, &env); err != nil {
			t.Fatal(err)
		}
		for k := range env {
			if k != "jsonrpc" && k != "id" && k != "method" && k != "params" {
				t.Fatalf("member %q accepted", k)
			}
		}
	})
}

func FuzzDecodeValue(f *testing.F) {
	for _, s := range []string{"mail_read", "Hello, 世界", " padded ", "=?base64?literal?=", "", "\xff"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		out, ok := decodeValue(s)
		if ok && strings.HasPrefix(s, sentinelPrefix) && strings.HasSuffix(s, sentinelSuffix) && len(s) >= len(sentinelPrefix)+len(sentinelSuffix) {
			if !utf8.ValidString(out) {
				t.Fatalf("%q decoded to invalid UTF-8", s)
			}
		} else if ok && out != s {
			t.Fatalf("%q is not itself: %q", s, out)
		}
		if !utf8.ValidString(s) {
			return
		}
		enc := sentinelPrefix + base64.StdEncoding.EncodeToString([]byte(s)) + sentinelSuffix
		if out, ok := decodeValue(enc); !ok || out != s {
			t.Fatalf("%q: %q %v", s, out, ok)
		}
	})
}

// FuzzServe sends any body with any mirrored headers. Whatever comes in, the answer is one of the
// known statuses, a JSON-RPC answer or nothing, never the token unless the body carried it; and a
// tool is reached only when the headers say what the body says: all of them in 2026-07-28, those
// that are there in an earlier revision, whose version must be one this server answers.
func FuzzServe(f *testing.F) {
	for _, b := range fuzzBodies {
		f.Add([]byte(b), methodToolsCall, Version, tools.NameFolders, "Bearer "+testBearer)
	}
	f.Add([]byte(rpcBody(methodToolsCall, map[string]any{"name": tools.NameSearch})), methodToolsCall, Version,
		sentinelPrefix+base64.StdEncoding.EncodeToString([]byte(tools.NameSearch))+sentinelSuffix, "Bearer "+testBearer)
	for _, v := range legacyVersions {
		f.Add([]byte(legacyBody(methodToolsCall, map[string]any{"name": tools.NameFolders})), "", v, "", "Bearer "+testBearer)
		f.Add([]byte(legacyBody(methodToolsCall, map[string]any{"name": tools.NameSearch})), methodToolsCall, v, tools.NameSearch, "Bearer "+testBearer)
	}
	statuses := map[int]bool{200: true, 202: true, 400: true, 401: true, 404: true, 413: true, 415: true}
	f.Fuzz(func(t *testing.T, body []byte, hMethod, hVersion, hName, auth string) {
		var reached []string
		sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch, tools.ScopeRead}}
		sess.call = func(_ context.Context, name string, _ json.RawMessage) (tools.Outcome, *tools.Problem) {
			reached = append(reached, name)
			return tools.Outcome{Value: map[string]any{}}, nil
		}
		a := &fakeAuth{session: sess}
		r := httptest.NewRequest(http.MethodPost, Path, bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		for k, v := range map[string]string{"Authorization": auth, headerMethod: hMethod, headerVersion: hVersion, headerName: hName} {
			if v != "" {
				r.Header.Set(k, v)
			}
		}
		w := serve(newServer(t, a), r)
		if !statuses[w.Code] {
			t.Fatalf("status %d", w.Code)
		}
		switch w.Code {
		case 202, 401:
			if w.Body.Len() != 0 {
				t.Fatalf("%d with a body", w.Code)
			}
		default:
			if !json.Valid(w.Body.Bytes()) {
				t.Fatalf("answer %q", w.Body)
			}
		}
		if !bytes.Contains(body, []byte(testBearer)) && strings.Contains(w.Body.String(), testBearer) {
			t.Fatal("the token is in the answer")
		}
		if sess.closed != a.seen && !(a.seen == 1 && sess.closed == 0 && w.Code == 401) {
			t.Fatalf("seen %d closed %d", a.seen, sess.closed)
		}
		if len(reached) == 0 {
			return
		}
		req, rerr := parse(body)
		if rerr != nil || req.method != methodToolsCall || len(reached) != 1 {
			t.Fatalf("a tool reached with %q", body)
		}
		var meta map[string]json.RawMessage
		_ = json.Unmarshal(req.params["_meta"], &meta) // absent, null or not an object: no member
		_, modern := meta[metaVersion]
		old := !modern && (hVersion == "2025-11-25" || hVersion == "2025-06-18")
		if !old && (hMethod != methodToolsCall || hVersion != Version) {
			t.Fatalf("a tool reached with %q / %q %q", body, hMethod, hVersion)
		}
		if old && hMethod != "" && hMethod != methodToolsCall {
			t.Fatalf("a tool reached in %s with Mcp-Method %q", hVersion, hMethod)
		}
		var name string
		_ = stringOf(req.params["name"], &name)
		if decoded, ok := decodeValue(hName); (!old || hName != "") && (!ok || decoded != name) || reached[0] != name {
			t.Fatalf("tool %q reached with Mcp-Name %q and body name %q", reached[0], hName, name)
		}
	})
}
