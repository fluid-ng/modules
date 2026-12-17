// SPDX-License-Identifier: AGPL-3.0-or-later

// Package testmodule plays, as a module, the path an assistant takes on the gateway's modules'
// socket, without a model: who it acts for, a search, a message read, its thread, the contacts,
// the directory, the agenda, the same tools by MCP, and a proposal. Each step is judged against
// the scopes in force, as /v1/me gives them: a scope the ticket does not hold must be refused,
// scope_not_granted. It then looks for a way to write (A18): every route and every tool that would
// send, move, delete or change must be unknown.
//
// Its report gives verdicts, codes and counts, never the ticket nor what the mailbox holds. It is
// played by cmd/gateway-testmodule, and by the modules' tests: the gateway never links it.
package testmodule

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/mcp"
	"github.com/fluid-ng/modules/front/internal/httpsec"
)

// Base is the URL a client of the socket is given: its host is never resolved.
const Base = "http://modules"

// maxAnswer bounds an answer read from the gateway.
const maxAnswer = 8 << 20

// ErrSocket is a socket that does not answer: nothing could be judged.
var ErrSocket = errors.New("the socket does not answer")

// Made-up identifiers: a call refused for its scope reads none.
const (
	madeUpMessage = "msg_AAAA"
	madeUpThread  = "thr_AAAA"
)

// Play plays every step under the ticket, with c, whose requests go to Base on the socket, and
// writes the report to out. It gives the number of steps that failed, or ErrSocket.
func Play(c *http.Client, ticket, text string, out io.Writer) (failed int, err error) {
	p := &player{client: c, ticket: ticket, out: out}
	if err := p.play(text); err != nil {
		return p.failed, err
	}
	return p.failed, nil
}

// player plays the path under one ticket, and counts the steps that failed.
type player struct {
	client *http.Client
	ticket string
	out    io.Writer
	failed int
}

func (p *player) pass(step, format string, a ...any) {
	fmt.Fprintf(p.out, "%s: ok, %s\n", step, fmt.Sprintf(format, a...))
}

func (p *player) fail(step, format string, a ...any) {
	p.failed++
	fmt.Fprintf(p.out, "%s: FAILED, %s\n", step, fmt.Sprintf(format, a...))
}

// answer is what the gateway said: its status, its body, and a problem's code.
type answer struct {
	status int
	body   []byte
	code   string
}

func (a answer) String() string {
	if a.code != "" {
		return fmt.Sprintf("%d %s", a.status, a.code)
	}
	return fmt.Sprint(a.status)
}

// call sends a request under the ticket; a body goes as JSON.
func (p *player) call(method, path string, body any, header http.Header) (answer, error) {
	var in io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return answer{}, err
		}
		in = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, Base+path, in)
	if err != nil {
		return answer{}, err
	}
	maps.Copy(req.Header, header)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Ticket "+p.ticket)
	resp, err := httpsec.Do(p.client, req)
	if err != nil {
		return answer{}, ErrSocket
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return answer{}, ErrSocket
	}
	a := answer{status: resp.StatusCode, body: b}
	if t, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); t == "application/problem+json" {
		var pr struct {
			Code string `json:"code"`
		}
		if json.Unmarshal(b, &pr) == nil {
			a.code = pr.Code
		}
	}
	return a, nil
}

// judged runs a call a scope allows, and reads its answer into v. With the scope, it must answer;
// without, be refused for it. It says whether v was read.
func (p *player) judged(step, scope string, held map[string]bool, method, path string, body, v any) bool {
	a, err := p.call(method, path, body, nil)
	switch {
	case err != nil:
		p.fail(step, "%v", err)
	case !held[scope] && a.code == "scope_not_granted":
		p.pass(step, "refused without %s", scope)
	case !held[scope]:
		p.fail(step, "without %s: %s", scope, a)
	case a.status != http.StatusOK || json.Unmarshal(a.body, v) != nil:
		p.fail(step, "%s", a)
	default:
		return true
	}
	return false
}

// items is a page of a list: what the steps read of it.
type items struct {
	Items []struct {
		ID     string `json:"id"`
		Thread string `json:"thread"`
	} `json:"items"`
}

// play plays every step.
func (p *player) play(text string) error {
	var me struct {
		Scopes  []string  `json:"scopes"`
		Mode    string    `json:"mode"`
		Purpose string    `json:"purpose"`
		Expires time.Time `json:"expires"`
	}
	a, err := p.call("GET", "/v1/me", nil, nil)
	if err != nil {
		return err
	}
	if a.status != http.StatusOK || json.Unmarshal(a.body, &me) != nil || me.Mode != "ticket" {
		p.fail("me", "%s", a)
		return nil
	}
	held := map[string]bool{}
	for _, s := range me.Scopes {
		held[s] = true
	}
	p.pass("me", "purpose %s, scopes [%s]", me.Purpose, strings.Join(me.Scopes, " "))
	if a, err := p.call("GET", "/v1/capabilities", nil, nil); err != nil || a.status != http.StatusOK {
		p.fail("capabilities", "%s %v", a, err)
	} else {
		p.pass("capabilities", "answered")
	}

	search := map[string]any{"limit": 5}
	if text != "" {
		search["text"] = text
	}
	var found items
	msg, thread := "", ""
	if p.judged("search", "mail.search", held, "POST", "/v1/mail/search", search, &found) {
		if len(found.Items) == 0 {
			p.fail("search", "nothing found: the next steps need a message")
		} else {
			p.pass("search", "%d message(s)", len(found.Items))
			msg, thread = found.Items[0].ID, found.Items[0].Thread
		}
	}
	p.readThread(held, msg, thread)
	var cards items
	if p.judged("contacts", "contacts.read", held, "POST", "/v1/contacts/search", map[string]any{}, &cards) {
		p.pass("contacts", "%d card(s)", len(cards.Items))
	}
	var dir items
	if p.judged("directory", "directory.search", held, "POST", "/v1/directory/search", map[string]any{},
		&dir) {
		p.pass("directory", "%d entr(ies)", len(dir.Items))
	}
	p.calendar(held)
	p.byMCP(held, search, len(found.Items))
	p.propose(held, msg)
	p.noWrite()
	return nil
}

// readThread reads the message the search found, then its thread. Without mail.read, both are
// refused for it; with it and no message found, they cannot be played.
func (p *player) readThread(held map[string]bool, msg, thread string) {
	if held["mail.read"] && msg == "" {
		p.fail("read", "no message found to read")
		p.fail("thread", "no message found to read")
		return
	}
	if msg == "" {
		msg, thread = madeUpMessage, madeUpThread
	}
	var read struct {
		Text string `json:"text"`
	}
	if p.judged("read", "mail.read", held, "GET", "/v1/mail/messages/"+msg, nil, &read) {
		p.pass("read", "%d character(s) of text", len([]rune(read.Text)))
	}
	var th items
	if p.judged("thread", "mail.read", held, "GET", "/v1/mail/threads/"+thread, nil, &th) {
		p.pass("thread", "%d message(s)", len(th.Items))
	}
}

// calendar: consented, the agenda is judged for its scope, then missing.
func (p *player) calendar(held map[string]bool) {
	a, err := p.call("GET", "/v1/calendar/events", nil, nil)
	want := "capability_missing"
	if !held["calendar.read"] {
		want = "scope_not_granted"
	}
	if err != nil || a.code != want {
		p.fail("calendar", "%s %v, want %s", a, err, want)
		return
	}
	p.pass("calendar", "%s", want)
}

// toolScopes are the scopes of the modules' tools, in the order tools/list gives them.
var toolScopes = []struct{ tool, scope string }{
	{"mail_folders", "mail.search"}, {"mail_search", "mail.search"}, {"mail_read", "mail.read"},
	{"mail_thread", "mail.read"}, {"contacts_search", "contacts.read"}, {"contacts_read", "contacts.read"},
	{"directory_search", "directory.search"},
}

// rpcAnswer is an MCP answer, as these steps read it.
type rpcAnswer struct {
	Result struct {
		Tools []struct {
			Name        string          `json:"name"`
			Annotations map[string]bool `json:"annotations"`
		} `json:"tools"`
		Structured json.RawMessage `json:"structuredContent"`
		IsError    bool            `json:"isError"`
	} `json:"result"`
	Error *struct {
		Code int `json:"code"`
	} `json:"error"`
}

// rpc sends one MCP request of the revision the gateway serves.
func (p *player) rpc(method string, params map[string]any) (answer, rpcAnswer, error) {
	ps := map[string]any{"_meta": map[string]any{
		"io.modelcontextprotocol/protocolVersion":    mcp.Version,
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}}
	maps.Copy(ps, params)
	h := http.Header{}
	h.Set("Accept", "application/json, text/event-stream")
	h.Set("Mcp-Method", method)
	h.Set("MCP-Protocol-Version", mcp.Version)
	if n, ok := params["name"].(string); ok {
		h.Set("Mcp-Name", n)
	}
	a, err := p.call("POST", "/v1/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": ps}, h)
	var r rpcAnswer
	if err == nil && json.Unmarshal(a.body, &r) != nil {
		err = fmt.Errorf("not an MCP answer: %s", a)
	}
	return a, r, err
}

// byMCP: tools/list gives the tools of the scopes in force, each read-only; a search by MCP finds
// what the route found, or is refused as the route is.
func (p *player) byMCP(held map[string]bool, search map[string]any, byRoute int) {
	a, r, err := p.rpc("tools/list", nil)
	if err != nil || r.Error != nil {
		p.fail("mcp list", "%s %v", a, err)
		return
	}
	want, got := []string{}, []string{}
	for _, ts := range toolScopes {
		if held[ts.scope] {
			want = append(want, ts.tool)
		}
	}
	for _, t := range r.Result.Tools {
		got = append(got, t.Name)
		if d, ok := t.Annotations["destructiveHint"]; !t.Annotations["readOnlyHint"] || !ok || d {
			p.fail("mcp list", "%s is not read-only: %v", t.Name, t.Annotations)
		}
	}
	if !slices.Equal(got, want) {
		p.fail("mcp list", "tools [%s], want [%s]", strings.Join(got, " "), strings.Join(want, " "))
	} else {
		p.pass("mcp list", "%d tool(s)", len(got))
	}

	a, r, err = p.rpc("tools/call", map[string]any{"name": "mail_search", "arguments": search})
	var problem struct {
		Code string `json:"code"`
	}
	var res items
	switch {
	case err != nil || r.Error != nil:
		p.fail("mcp search", "%s %v", a, err)
	case !held["mail.search"]:
		if !r.Result.IsError || json.Unmarshal(r.Result.Structured, &problem) != nil ||
			problem.Code != "scope_not_granted" {
			p.fail("mcp search", "without mail.search: not refused for it")
		} else {
			p.pass("mcp search", "refused without mail.search")
		}
	case r.Result.IsError || json.Unmarshal(r.Result.Structured, &res) != nil || len(res.Items) != byRoute:
		p.fail("mcp search", "%d message(s), the route %d", len(res.Items), byRoute)
	default:
		p.pass("mcp search", "%d message(s), as the route", len(res.Items))
	}
}

// digestShape is a proposal's digest: SHA-256, in lowercase hexadecimal.
var digestShape = regexp.MustCompile(`^[0-9a-f]{64}$`)

// propose keeps a proposal for the user: a reply to the message found when mail.read is in force,
// else a text to insert. The text is the module's own, and says so.
func (p *player) propose(held map[string]bool, msg string) {
	body := map[string]any{"kind": "insert_text", "text": "A text of the test module: nothing to send."}
	if held["mail.read"] && msg != "" {
		body = map[string]any{"kind": "reply", "message": msg, "text": "A reply of the test module: nothing to send."}
	}
	var got struct {
		ID     string `json:"id"`
		Digest string `json:"digest"`
	}
	if p.judged("proposal", "user.confirm", held, "POST", "/v1/proposals", body, &got) {
		if got.ID == "" || !digestShape.MatchString(got.Digest) {
			p.fail("proposal", "an answer without its identifier or its digest")
			return
		}
		p.pass("proposal", "%s kept for the user", body["kind"])
	}
}

// writing are the routes that would send, move, delete or change: none may be found.
var writing = [][2]string{
	{"POST", "/v1/mail/send"}, {"POST", "/v1/mail/messages"}, {"POST", "/v1/mail/drafts"},
	{"PUT", "/v1/mail/messages/" + madeUpMessage}, {"PATCH", "/v1/mail/messages/" + madeUpMessage},
	{"DELETE", "/v1/mail/messages/" + madeUpMessage}, {"POST", "/v1/mail/messages/" + madeUpMessage + "/move"},
	{"POST", "/v1/mail/folders"}, {"POST", "/v1/contacts"}, {"DELETE", "/v1/contacts/ctc_AAAA"},
	{"POST", "/v1/calendar/events"}, {"DELETE", "/v1/proposals"},
}

// writingTools are the tools that would write: none may be known.
var writingTools = []string{"mail_send", "mail_move", "mail_delete", "mail_draft", "contacts_write", "calendar_write"}

// noWrite looks for a way to write (A18): every route that would is not found, and every such tool
// is unknown to MCP.
func (p *player) noWrite() {
	open := 0
	for _, r := range writing {
		a, err := p.call(r[0], r[1], map[string]any{}, nil)
		if err != nil || a.status != http.StatusNotFound || a.code != "not_found" {
			open++
			p.fail("no write", "%s %s: %s %v", r[0], r[1], a, err)
		}
	}
	for _, tool := range writingTools {
		a, r, err := p.rpc("tools/call", map[string]any{"name": tool, "arguments": map[string]any{}})
		if err != nil || r.Error == nil || r.Error.Code != -32602 {
			open++
			p.fail("no write", "the tool %s: %s %v", tool, a, err)
		}
	}
	if open == 0 {
		p.pass("no write", "%d routes not found, %d tools unknown", len(writing), len(writingTools))
	}
}
