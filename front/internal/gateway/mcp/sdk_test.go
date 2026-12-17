// SPDX-License-Identifier: AGPL-3.0-or-later

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// The MCP clients of the SDKs, against this server. Each one lists the tools, calls mail_folders and
// mail_search, reads every message of the search, and draws a problem; the SDK validates what it
// receives against the outputSchema of tools/list. A double of the server then gives answers out
// of their schema, and the SDK must refuse them: without that control, a green run would not show
// that the validation ran.
//
// The SDKs are not dependencies of this module. testdata/sdk/installer.sh installs them on a test
// machine, in the directory that ZCSNG_SDK names; without ZCSNG_SDK, the test is skipped.
type sdkLine struct {
	dir      string // under ZCSNG_SDK, as installer.sh names it
	pkg      string // the package, at the version installer.sh pins
	version  string
	revision string // the protocol revision of its calls
	errors   bool   // the SDK validates the structured content of a tool error too
	script   string // under testdata/sdk
	node     bool
}

var sdkLines = []sdkLine{
	{dir: "ts-sdk-1", pkg: "@modelcontextprotocol/sdk", version: "1.32.2", revision: "2025-11-25", errors: true,
		script: "ts-sdk-1.mjs", node: true},
	{dir: "ts-client-2", pkg: "@modelcontextprotocol/client", version: "2.4.0", revision: Version,
		script: "ts-client-2.mjs", node: true},
	{dir: "py-mcp-2", pkg: "mcp", version: "2.3.0", revision: Version, script: "py_mcp_2.py"},
	{dir: "py-mcp-1", pkg: "mcp", version: "1.30.0", revision: "2025-11-25", script: "py_mcp_1.py"},
}

// sdkReport is what a client prints, on the last line of its output.
type sdkReport struct {
	SDK    string `json:"sdk"` // the version installed, as the client finds it
	Listed []struct {
		Name         string          `json:"name"`
		OutputSchema json.RawMessage `json:"outputSchema"`
	} `json:"listed"`
	Steps []sdkStep `json:"steps"`
}

// sdkStep is one call: what the SDK threw, or the result it gave back.
type sdkStep struct {
	Step       string          `json:"step"`
	Threw      string          `json:"threw"`
	IsError    bool            `json:"isError"`
	Structured json.RawMessage `json:"structured"`
}

func TestSDKClients(t *testing.T) {
	root := os.Getenv("ZCSNG_SDK")
	if root == "" {
		t.Skip("ZCSNG_SDK is not set: testdata/sdk/installer.sh prepares the SDK clients on a test machine")
	}
	for _, line := range sdkLines {
		t.Run(line.dir, func(t *testing.T) {
			sess, _ := mailbox(t, tools.ScopeSearch, tools.ScopeRead)
			server := newServer(t, &fakeAuth{session: sess})
			var reqs seen
			double := &outOfSchema{h: server}
			srv := httptest.NewServer(sdkMux(server, double, &reqs)) // on the loopback
			defer srv.Close()
			rep := runSDK(t, filepath.Join(root, line.dir), line, srv.URL)
			judgeSDK(t, line, rep, reqs.all(), double.count())
		})
	}
}

// The SDK clients find the double at outOfSchemaPath.
const (
	outOfSchemaPrefix = "/out-of-schema"
	outOfSchemaPath   = outOfSchemaPrefix + Path
)

// sdkMux serves server at Path, and double at outOfSchemaPath. The double serves the same server,
// which answers at Path only: the prefix is taken off before it. reqs keeps what reached either, at
// the path the client asked.
func sdkMux(server, double http.Handler, reqs *seen) *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle(Path, reqs.wrap(server))
	mux.Handle(outOfSchemaPath, reqs.wrap(http.StripPrefix(outOfSchemaPrefix, double)))
	return mux
}

// TestSDKMux runs without the SDKs. Both paths TestSDKClients gives them reach a server, and the
// double takes a result out of its schema. Without it, a mount that answers 404 shows only on a
// machine where the SDKs are installed.
func TestSDKMux(t *testing.T) {
	sess, _ := mailbox(t, tools.ScopeSearch, tools.ScopeRead)
	server := newServer(t, &fakeAuth{session: sess})
	var reqs seen
	double := &outOfSchema{h: server}
	mux := sdkMux(server, double, &reqs)
	for _, path := range []string{Path, outOfSchemaPath} {
		r := newRequest(methodToolsCall, map[string]any{"name": "mail_search", "arguments": map[string]any{"limit": 50}})
		r.URL.Path, r.RequestURI = path, path
		w := serve(mux, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %q", path, w.Code, w.Body.String())
		}
		var a answer
		if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil || a.Result == nil {
			t.Fatalf("%s: no result: %v %s", path, err, w.Body.String())
		}
	}
	if n := double.count(); n != 1 {
		t.Errorf("the double took %d answers out of their schema, not 1", n)
	}
	if got := reqs.all(); len(got) != 2 || got[0].path != Path || got[1].path != outOfSchemaPath {
		t.Errorf("requests seen: %+v", got)
	}
}

func runSDK(t *testing.T, dir string, line sdkLine, base string) sdkReport {
	t.Helper()
	script, err := filepath.Abs(filepath.Join("testdata", "sdk", line.script))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var cmd *exec.Cmd
	if line.node {
		src, err := os.ReadFile(script)
		if err != nil {
			t.Fatal(err)
		}
		// From its standard input, node resolves the module's imports from the working directory:
		// the packages installer.sh put there, never another copy.
		cmd = exec.CommandContext(ctx, "node", "--input-type=module")
		cmd.Stdin = bytes.NewReader(src)
	} else {
		cmd = exec.CommandContext(ctx, filepath.Join(dir, "bin", "python"), "-I", script)
	}
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"ZCSNG_MCP_URL=" + base + Path,
		"ZCSNG_MCP_URL_OUT_OF_SCHEMA=" + base + outOfSchemaPath,
		"ZCSNG_MCP_BEARER=" + testBearer,
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s: %v\n%s", line.dir, err, lastBytes(stderr.Bytes(), 4096))
	}
	out := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	var rep sdkReport
	if err := json.Unmarshal([]byte(out[len(out)-1]), &rep); err != nil {
		t.Fatalf("%s: no report: %v\n%s", line.dir, err, lastBytes(stdout.Bytes(), 4096))
	}
	return rep
}

func judgeSDK(t *testing.T, line sdkLine, rep sdkReport, reqs []seenRequest, rewritten int) {
	t.Helper()
	if rep.SDK != line.version {
		t.Errorf("%s %s installed, %s pinned", line.pkg, rep.SDK, line.version)
	}

	// tools/list, as the SDK keeps it: the outputSchema it validates with is the one served.
	if want := tools.Catalog([]tools.Scope{tools.ScopeSearch, tools.ScopeRead}); len(rep.Listed) != len(want) {
		t.Errorf("%d tools listed, %d served", len(rep.Listed), len(want))
	}
	for _, l := range rep.Listed {
		w, ok := tools.Lookup(l.Name)
		if !ok {
			t.Errorf("an unknown tool listed: %q", l.Name)
			continue
		}
		if !sameJSON(l.OutputSchema, w.OutputSchema) {
			t.Errorf("%s: the SDK keeps another outputSchema than the one served:\n%s", l.Name, l.OutputSchema)
		}
	}

	steps := map[string][]sdkStep{}
	for _, s := range rep.Steps {
		steps[s.Step] = append(steps[s.Step], s)
	}
	one := func(name string) sdkStep {
		if len(steps[name]) != 1 {
			t.Fatalf("%d steps %q, not 1", len(steps[name]), name)
		}
		return steps[name][0]
	}
	success := func(s sdkStep) {
		if s.Threw != "" || s.IsError {
			t.Errorf("%s: refused by the SDK (%q) or a tool error: %s", s.Step, s.Threw, s.Structured)
		}
	}
	success(one("folders"))
	search := one("search")
	success(search)
	var page struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(search.Structured, &page); err != nil || len(page.Items) == 0 {
		t.Errorf("search: no items (%v): %s", err, search.Structured)
	}
	if len(steps["read"]) != len(page.Items) {
		t.Errorf("%d messages read, %d found", len(steps["read"]), len(page.Items))
	}
	for _, s := range steps["read"] {
		success(s)
	}
	var p struct {
		Code   string `json:"code"`
		Status int    `json:"status"`
	}
	if s := one("problem"); s.Threw != "" || !s.IsError || json.Unmarshal(s.Structured, &p) != nil || p.Code == "" ||
		p.Status == 0 {
		t.Errorf("problem: a tool error, never refused by the SDK, carrying the problem: %q %v %s", s.Threw, s.IsError,
			s.Structured)
	}

	// The controls, from the double.
	if rewritten != 2 {
		t.Errorf("the double took %d answers out of their schema, not 2", rewritten)
	}
	// The negative witness, shown in the -v output: what the SDK did with the double's answers.
	for _, name := range []string{"out-of-schema-search", "out-of-schema-problem"} {
		s := one(name)
		t.Logf("%s, %s: threw %q, isError %v", line.dir, name, s.Threw, s.IsError)
	}
	if s := one("out-of-schema-search"); s.Threw == "" {
		t.Errorf("a success out of its schema was accepted: the SDK did not validate it")
	}
	switch s := one("out-of-schema-problem"); {
	case line.errors && s.Threw == "":
		t.Errorf("a problem out of its schema was accepted, by an SDK that validates tool errors")
	case !line.errors && (s.Threw != "" || !s.IsError):
		t.Errorf("a tool error was refused (%q), by an SDK that does not validate tool errors", s.Threw)
	}

	// The revision: the calls of each line are those of its era, and only a legacy line opens with
	// initialize.
	modern := line.revision == Version
	initialize, calls := false, 0
	for _, r := range reqs {
		initialize = initialize || r.method == methodInitialize
		if r.method != methodToolsCall {
			continue
		}
		calls++
		switch {
		case modern && r.meta != Version:
			t.Errorf("a call in %s names %q in _meta", line.revision, r.meta)
		case modern && r.header != "" && r.header != Version:
			t.Errorf("a call in %s names %q in %s", line.revision, r.header, headerVersion)
		case !modern && (r.meta != "" || r.header != line.revision):
			t.Errorf("a call in %s names %q in _meta and %q in %s", line.revision, r.meta, r.header, headerVersion)
		}
	}
	if initialize == modern {
		t.Errorf("initialize sent: %v, in %s", initialize, line.revision)
	}
	if want := len(page.Items) + 5; calls != want {
		t.Errorf("%d tools/call reached the servers, %d made", calls, want)
	}
}

// seen keeps the requests that reached the servers: the JSON-RPC method, and the revision they name.
type seen struct {
	mu   sync.Mutex
	reqs []seenRequest
}

type seenRequest struct {
	path, method string
	header, meta string // the revision in MCP-Protocol-Version, and in _meta
}

func (s *seen) wrap(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, MaxRequest+1))
		if err != nil {
			http.Error(w, "unreadable", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		var m struct {
			Method string `json:"method"`
			Params struct {
				Meta map[string]json.RawMessage `json:"_meta"`
			} `json:"params"`
		}
		_ = json.Unmarshal(body, &m) // a GET has no body; a broken one is the server's to judge
		var meta string
		_ = json.Unmarshal(m.Params.Meta[metaVersion], &meta)
		s.mu.Lock()
		s.reqs = append(s.reqs, seenRequest{path: r.URL.Path, method: m.Method, header: r.Header.Get(headerVersion), meta: meta})
		s.mu.Unlock()
		h.ServeHTTP(w, r)
	})
}

func (s *seen) all() []seenRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]seenRequest(nil), s.reqs...)
}

// outOfSchema serves h, and takes each tool result out of its schema: the items of a success become
// a string, the status of a problem a string.
type outOfSchema struct {
	h         http.Handler
	mu        sync.Mutex
	rewritten int
}

func (o *outOfSchema) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rec := httptest.NewRecorder()
	o.h.ServeHTTP(rec, r)
	body := rec.Body.Bytes()
	if out, ok := leaveSchema(body); ok {
		body = out
		o.mu.Lock()
		o.rewritten++
		o.mu.Unlock()
	}
	for k, v := range rec.Header() {
		w.Header()[k] = v
	}
	w.Header().Del("Content-Length")
	w.WriteHeader(rec.Code)
	_, _ = w.Write(body)
}

func (o *outOfSchema) count() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.rewritten
}

// leaveSchema rewrites the structured content of a tool result; ok is false for any other answer.
func leaveSchema(body []byte) ([]byte, bool) {
	var ans map[string]json.RawMessage
	if json.Unmarshal(body, &ans) != nil || ans["result"] == nil {
		return nil, false
	}
	var res map[string]json.RawMessage
	if json.Unmarshal(ans["result"], &res) != nil || res["structuredContent"] == nil {
		return nil, false
	}
	var sc map[string]any
	if json.Unmarshal(res["structuredContent"], &sc) != nil {
		return nil, false
	}
	var isError bool
	_ = json.Unmarshal(res["isError"], &isError) // absent: a success
	switch {
	case isError && sc["status"] != nil:
		sc["status"] = fmt.Sprint(sc["status"])
	case !isError && sc["items"] != nil:
		sc["items"] = "out of schema"
	default:
		return nil, false
	}
	var err error
	if res["structuredContent"], err = json.Marshal(sc); err != nil {
		return nil, false
	}
	if ans["result"], err = json.Marshal(res); err != nil {
		return nil, false
	}
	out, err := json.Marshal(ans)
	return out, err == nil
}

func sameJSON(a, b []byte) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

func lastBytes(b []byte, n int) []byte {
	if len(b) > n {
		return b[len(b)-n:]
	}
	return b
}

// TestLeaveSchema checks the double without any SDK: what it rewrites, and what it leaves.
func TestLeaveSchema(t *testing.T) {
	cases := []struct {
		name, in, want string
		ok             bool
	}{
		{"a success", `{"jsonrpc":"2.0","id":1,"result":{"structuredContent":{"items":[]}}}`,
			`{"id":1,"jsonrpc":"2.0","result":{"structuredContent":{"items":"out of schema"}}}`, true},
		{"a problem", `{"jsonrpc":"2.0","id":1,"result":{"isError":true,"structuredContent":{"status":404}}}`,
			`{"id":1,"jsonrpc":"2.0","result":{"isError":true,"structuredContent":{"status":"404"}}}`, true},
		{"a read", `{"jsonrpc":"2.0","id":1,"result":{"structuredContent":{"id":"x"}}}`, "", false},
		{"tools/list", `{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`, "", false},
		{"an error", `{"jsonrpc":"2.0","id":1,"error":{"code":-32600,"message":"x"}}`, "", false},
		{"not JSON", `event: x`, "", false},
	}
	for _, c := range cases {
		out, ok := leaveSchema([]byte(c.in))
		if ok != c.ok || ok && string(out) != c.want {
			t.Errorf("%s: %v %s", c.name, ok, out)
		}
	}
}
