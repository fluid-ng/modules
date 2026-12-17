// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/frontapi"
	"github.com/fluid-ng/modules/front/internal/gateway/mcp"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
)

// syncBuffer is a log the server and the test share.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// server is one run of serve on a local socket, and on the webmail's when fsock is not empty.
type server struct {
	t      *testing.T
	sock   string
	l      net.Listener
	fsock  string
	fl     net.Listener
	logs   *syncBuffer
	cancel context.CancelFunc
	done   chan error
	once   sync.Once
	err    error
	client *http.Client
}

func startServe(t *testing.T, cfg *config) *server {
	t.Helper()
	return startServeWith(t, cfg, false)
}

// startServeWith is startServe, with the webmail's socket when front is true.
func startServeWith(t *testing.T, cfg *config, front bool) *server {
	t.Helper()
	// A socket's path is short on macOS (104 bytes): not under the test's own directory.
	dir, err := os.MkdirTemp("", "gw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	s := &server{t: t, sock: filepath.Join(dir, "s"), logs: &syncBuffer{}, done: make(chan error, 1)}
	if s.l, err = net.Listen("unix", s.sock); err != nil {
		t.Fatal(err)
	}
	var fl net.Listener // a nil *UnixListener would not be a nil Listener
	if front {
		s.fsock = filepath.Join(dir, "f")
		if s.fl, err = net.Listen("unix", s.fsock); err != nil {
			t.Fatal(err)
		}
		fl = s.fl
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	log := slog.New(slog.NewJSONHandler(s.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	go func() { s.done <- serve(ctx, cfg, s.l, fl, log) }()
	s.client = &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", s.sock)
		}}}
	t.Cleanup(func() { s.stop() })
	return s
}

// stop ends the run, and returns what serve returned.
func (s *server) stop() error {
	s.once.Do(func() {
		s.cancel()
		select {
		case s.err = <-s.done:
		case <-time.After(40 * time.Second):
			s.t.Fatal("serve did not stop")
		}
	})
	return s.err
}

type answer struct {
	code   int
	header http.Header
	body   string
}

// folders calls mail_folders with bearer, for a client at from.
func (s *server) folders(bearer, from string) answer {
	s.t.Helper()
	var forwarded []string
	if from != "" {
		forwarded = []string{from}
	}
	return s.foldersFrom(bearer, forwarded...)
}

// foldersFrom calls mail_folders with bearer and X-Forwarded-For as given, one line per value.
func (s *server) foldersFrom(bearer string, forwarded ...string) answer {
	s.t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"mail_folders","_meta":{` +
		`"io.modelcontextprotocol/protocolVersion":"` + mcp.Version + `","io.modelcontextprotocol/clientCapabilities":{}}}}`
	r, _ := http.NewRequest("POST", "http://gateway"+mcp.Path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+bearer)
	r.Header.Set("Mcp-Method", "tools/call")
	r.Header.Set("Mcp-Name", "mail_folders")
	r.Header.Set("MCP-Protocol-Version", mcp.Version)
	for _, v := range forwarded {
		r.Header.Add("X-Forwarded-For", v)
	}
	w, err := s.client.Do(r)
	if err != nil {
		s.t.Fatal(err)
	}
	defer w.Body.Close()
	raw, _ := io.ReadAll(w.Body)
	return answer{code: w.StatusCode, header: w.Header, body: string(raw)}
}

// tool calls a tool with its arguments, for a client at from.
func (s *server) tool(bearer, from, name, args string) answer {
	s.t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args +
		`,"_meta":{"io.modelcontextprotocol/protocolVersion":"` + mcp.Version + `","io.modelcontextprotocol/clientCapabilities":{}}}}`
	r, _ := http.NewRequest("POST", "http://gateway"+mcp.Path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+bearer)
	r.Header.Set("Mcp-Method", "tools/call")
	r.Header.Set("Mcp-Name", name)
	r.Header.Set("MCP-Protocol-Version", mcp.Version)
	if from != "" {
		r.Header.Set("X-Forwarded-For", from)
	}
	w, err := s.client.Do(r)
	if err != nil {
		s.t.Fatal(err)
	}
	defer w.Body.Close()
	raw, _ := io.ReadAll(w.Body)
	return answer{code: w.StatusCode, header: w.Header, body: string(raw)}
}

// headerLines writes a header in a fixed order.
func headerLines(h http.Header) string {
	var lines []string
	for k, v := range h {
		lines = append(lines, k+": "+strings.Join(v, ", "))
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}

// waitFor waits until cond holds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !cond(); {
		if time.Now().After(end) {
			t.Fatalf("waited in vain: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// liveMTA lists the tokens of the authentication port mailboxd still holds.
func liveMTA(d *mailboxd) []string {
	return slices.DeleteFunc(d.live(), func(tok string) bool { return !strings.HasPrefix(tok, "mta-") })
}

// newGrant runs mcp grant on the fake, and returns the token shown.
func newGrant(t *testing.T, cfgPath, name string) string {
	t.Helper()
	r := play(t, typing(), "mcp", "grant", "-config", cfgPath, "--account", "boite@example.org", "--name", name,
		"--folder", "Inbox", "--days", "7")
	token := tokenRE.FindString(r.term.shown.String())
	if r.code != exitOK || token == "" {
		t.Fatalf("grant: %d %s", r.code, r.errOut)
	}
	return token
}

// checkServeSecrets: no token, password or Zimbra token in what the server logged or answered.
func checkServeSecrets(t *testing.T, d *mailboxd, texts []string, tokens ...string) {
	t.Helper()
	secrets := []string{mboxPassword, mboxCode, "mta-", "session-"}
	for _, tok := range tokens {
		secrets = append(secrets, tok, tok[len("zcsng_mcp_")+33:])
	}
	for _, p := range d.appPasswords() {
		secrets = append(secrets, p)
	}
	for _, text := range texts {
		for _, s := range secrets {
			if strings.Contains(text, s) {
				t.Errorf("a secret (%.4s…) in %.200q", s, text)
			}
		}
	}
}

// TestServe: the gateway reads the grant's mailbox through its local socket, passes the client's
// address to mailboxd, tells the token's end, and ends every Zimbra token it forgets: on a refusal,
// and at the stop.
func TestServe(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, state := setup(t, d)
	token := newGrant(t, cfgPath, "Essai")
	g := named(t, state, "boite@example.org", "Essai")
	cfg := readConfig(t, cfgPath)
	s := startServe(t, &cfg)
	loginsBefore := countOf(d.callList(), "Auth@7073") // grant proved the password

	ok := s.folders(token, "192.0.2.9")
	if ok.code != 200 || !strings.Contains(ok.body, "Projets") || strings.Contains(ok.body, "Sent") {
		t.Fatalf("%d %s", ok.code, ok.body)
	}
	if got := ok.header.Get(mcp.HeaderExpires); got != g.Expires.UTC().Format(http.TimeFormat) {
		t.Fatalf("expires %q, grant %v", got, g.Expires)
	}
	d.mu.Lock()
	forwarded := slices.Clone(d.forwarded)
	d.mu.Unlock()
	for _, want := range []string{"/service/admin/soap/AuthRequest=192.0.2.9", "/service/soap/GetInfoRequest=192.0.2.9",
		"/service/soap/GetFolderRequest=192.0.2.9"} {
		if !slices.Contains(forwarded, want) {
			t.Errorf("mailboxd did not learn the client's address: %s in %q", want, forwarded)
		}
	}
	// A client on the loopback tells mailboxd nothing: no address is passed.
	if again := s.folders(token, "127.0.0.1"); again.code != 200 {
		t.Fatalf("%d", again.code)
	}
	d.mu.Lock()
	last := d.forwarded[len(d.forwarded)-1]
	d.mu.Unlock()
	if last != "/service/soap/GetFolderRequest=" {
		t.Fatalf("loopback passed on: %q", last)
	}
	mta := liveMTA(d)
	if logins := countOf(d.callList(), "Auth@7073") - loginsBefore; len(mta) != 1 || logins != 1 {
		t.Fatalf("one login for two calls: %d %q", logins, mta)
	}

	info, err := os.Lstat(filepath.Join(state, "opaque.key"))
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() != opaque.KeySize {
		t.Fatalf("opaque key: %v %v", info, err)
	}
	// The identifiers the client got are sealed with that key: the next start gives the same ones.
	key, _ := os.ReadFile(filepath.Join(state, "opaque.key"))
	ids, err := opaque.New(key)
	if err != nil || !strings.Contains(ok.body, ids.Seal(opaque.Folder, "acct-1", "257")) {
		t.Fatalf("identifiers not sealed with the stored key: %v %s", err, ok.body)
	}

	wrong := s.folders("zcsng_mcp_0123456789abcdef0123456789abcdef_"+strings.Repeat("A", 43), "192.0.2.9")
	if r := play(t, nil, "mcp", "revoke", "-config", cfgPath, "--id", g.ID); r.code != exitOK {
		t.Fatalf("revoke: %d %s", r.code, r.errOut)
	}
	revoked := s.folders(token, "192.0.2.9")
	for _, a := range []answer{wrong, revoked} {
		if a.code != 401 || a.body != "" || a.header.Get(mcp.HeaderExpires) != "" {
			t.Fatalf("%d %v %q", a.code, a.header, a.body)
		}
		a.header.Del("Date")
	}
	if headerLines(wrong.header) != headerLines(revoked.header) {
		t.Fatalf("two 401s:\n%v\n%v", wrong.header, revoked.header)
	}
	// The refusal forgot the Zimbra token, and mailboxd ended it.
	waitFor(t, "EndSession after the refusal", func() bool { return len(liveMTA(d)) == 0 })
	d.mu.Lock()
	ended := slices.Clone(d.ended)
	d.mu.Unlock()
	if !slices.Contains(ended, mta[0]) {
		t.Fatalf("ended %q", ended)
	}

	second := newGrant(t, cfgPath, "Essai 2")
	if a := s.folders(second, ""); a.code != 200 {
		t.Fatalf("%d %s", a.code, a.body)
	}
	if len(liveMTA(d)) != 1 {
		t.Fatal("no Zimbra token")
	}
	if err := s.stop(); err != nil {
		t.Fatal(err)
	}
	if live := liveMTA(d); len(live) != 0 {
		t.Fatalf("Zimbra tokens left at the stop: %q", live)
	}
	if c, err := net.Dial("unix", s.sock); err == nil {
		c.Close()
		t.Fatal("the socket still answers")
	}
	logs := s.logs.String()
	for _, want := range []string{`"msg":"mcp: serving"`, `"msg":"mcp: daily byte counts start from zero at this start"`, `"msg":"mcp: stopped"`,
		`"msg":"front: no socket for the webmail: its users cannot manage their grants"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("not logged: %s", want)
		}
	}
	if strings.Contains(logs, "not ended") {
		t.Errorf("an EndSession failed: %s", logs)
	}
	checkServeSecrets(t, d, []string{logs, ok.body, wrong.body, revoked.body}, token, second)
}

// TestServeSortHeaders: mail_search and mail_read read each message's header block through the
// client serve builds toward mailboxd: the content servlet, the call's session in the cookie, and
// the client's address passed on, as on every other request.
func TestServeSortHeaders(t *testing.T) {
	d := newMailboxd(t)
	d.hits = []map[string]any{{"id": "301", "cid": "-301", "l": "2", "d": int64(1764288000000), "f": "", "su": "Lettre",
		"e": []any{map[string]any{"t": "f", "a": "annonces@example.org", "p": "Annonces"}}}}
	d.sources = map[string]string{"301": "Message-ID: <lettre-1@example.org>\r\nList-Id: Annonces <annonces.example.org>\r\n" +
		"Subject: Lettre\r\n\r\nBonjour\r\n"}
	cfgPath, _ := setup(t, d)
	token := newGrant(t, cfgPath, "Essai")
	cfg := readConfig(t, cfgPath)
	s := startServe(t, &cfg)

	type sorted struct {
		ID          string `json:"id"`
		MessageID   string `json:"message_id"`
		ListID      string `json:"list_id"`
		Unavailable bool   `json:"headers_unavailable"`
	}
	check := func(what string, got sorted) {
		t.Helper()
		if got.MessageID != "lettre-1@example.org" || got.ListID != "annonces.example.org" || got.Unavailable {
			t.Fatalf("%s: %+v", what, got)
		}
	}
	a := s.tool(token, "192.0.2.9", "mail_search", `{"limit":10}`)
	var found struct {
		Result struct {
			IsError           bool `json:"isError"`
			StructuredContent struct {
				Items []sorted `json:"items"`
			} `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(a.body), &found); err != nil || a.code != 200 || found.Result.IsError ||
		len(found.Result.StructuredContent.Items) != 1 {
		t.Fatalf("mail_search: %d %v %s", a.code, err, a.body)
	}
	item := found.Result.StructuredContent.Items[0]
	check("mail_search", item)

	a = s.tool(token, "192.0.2.9", "mail_read", `{"id":"`+item.ID+`"}`)
	var read struct {
		Result struct {
			IsError           bool   `json:"isError"`
			StructuredContent sorted `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(a.body), &read); err != nil || a.code != 200 || read.Result.IsError {
		t.Fatalf("mail_read: %d %v %s", a.code, err, a.body)
	}
	check("mail_read", read.Result.StructuredContent)

	d.mu.Lock()
	forwarded, calls := slices.Clone(d.forwarded), slices.Clone(d.calls)
	d.mu.Unlock()
	if n := countOf(forwarded, "/service/content/get=192.0.2.9"); n != 2 || countOf(calls, "content") != 2 {
		t.Fatalf("two reads of the block, the address passed on: %q", forwarded)
	}
}

// TestServeUnknownZone: serve gives soapcore its log. An account's time zone that the gateway
// does not know is told there.
func TestServeUnknownZone(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, _ := setup(t, d)
	token := newGrant(t, cfgPath, "Essai")
	d.mu.Lock()
	d.zone = "Nowhere/Else"
	d.mu.Unlock()
	cfg := readConfig(t, cfgPath)
	s := startServe(t, &cfg)
	if a := s.folders(token, "192.0.2.9"); a.code != 200 {
		t.Fatalf("%d %s", a.code, a.body)
	}
	if err := s.stop(); err != nil {
		t.Fatal(err)
	}
	if logs := s.logs.String(); !strings.Contains(logs,
		`"msg":"soapcore: unknown time zone, its accounts' dates in UTC","zone":"Nowhere/Else"`) {
		t.Errorf("not told: %s", logs)
	}
}

// TestServeEndSessionFails: when mailboxd does not end a Zimbra token, the gateway logs it without
// the token and goes on; the client never sees it.
func TestServeEndSessionFails(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, state := setup(t, d)
	token := newGrant(t, cfgPath, "Essai")
	g := named(t, state, "boite@example.org", "Essai")
	cfg := readConfig(t, cfgPath)
	s := startServe(t, &cfg)
	if a := s.folders(token, "192.0.2.9"); a.code != 200 {
		t.Fatalf("%d %s", a.code, a.body)
	}
	d.mu.Lock()
	d.hooks["EndSession"] = func(map[string]any) string { return "service.FAILURE" }
	d.mu.Unlock()

	wrong := s.folders("zcsng_mcp_0123456789abcdef0123456789abcdef_"+strings.Repeat("A", 43), "")
	if r := play(t, nil, "mcp", "revoke", "-config", cfgPath, "--id", g.ID); r.code != exitOK {
		t.Fatalf("revoke: %d %s", r.code, r.errOut)
	}
	revoked := s.folders(token, "192.0.2.9")
	for _, a := range []answer{wrong, revoked} {
		if a.code != 401 || a.body != "" || a.header.Get(mcp.HeaderExpires) != "" {
			t.Fatalf("%d %v %q", a.code, a.header, a.body)
		}
	}
	notEnded := func() int { return strings.Count(s.logs.String(), `"msg":"mcp: Zimbra session not ended"`) }
	waitFor(t, "the failure logged", func() bool { return notEnded() == 1 })
	if len(liveMTA(d)) != 1 {
		t.Fatal("the fake ended the token")
	}

	// The same at the stop, and serve stops all the same.
	second := newGrant(t, cfgPath, "Essai 2")
	ok := s.folders(second, "192.0.2.9")
	if ok.code != 200 {
		t.Fatalf("%d %s", ok.code, ok.body)
	}
	if err := s.stop(); err != nil {
		t.Fatal(err)
	}
	if n := notEnded(); n != 2 {
		t.Fatalf("%d failures logged", n)
	}
	logs := s.logs.String()
	for _, line := range strings.Split(logs, "\n") {
		if strings.Contains(line, "not ended") && !strings.Contains(line, `"level":"WARN"`) {
			t.Errorf("%s", line)
		}
	}
	if !strings.Contains(logs, `"msg":"mcp: stopped"`) {
		t.Error("not stopped")
	}
	checkServeSecrets(t, d, []string{logs, ok.body, wrong.body, revoked.body}, token, second)
}

// TestServeForgedForwardedFor: what a client writes in X-Forwarded-For stands to the left of what
// the proxy writes, and is never read. Neither the grant's network nor mailboxd ever sees it.
func TestServeForgedForwardedFor(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, _ := setup(t, d)
	r := play(t, typing(), "mcp", "grant", "-config", cfgPath, "--account", "boite@example.org", "--name", "Réseau",
		"--folder", "Inbox", "--days", "7", "--allowed-from", "192.0.2.0/24")
	token := tokenRE.FindString(r.term.shown.String())
	if r.code != exitOK || token == "" {
		t.Fatalf("grant: %d %s", r.code, r.errOut)
	}
	cfg := readConfig(t, cfgPath)
	s := startServe(t, &cfg)
	// The client writes an address inside the network; the proxy writes its own, outside it.
	const forged, real = "192.0.2.50", "198.51.100.7"
	for _, c := range []struct {
		name      string
		forwarded []string
	}{
		{"the proxy appends to the client's header", []string{forged + ", " + real}},
		{"the proxy adds a line of its own", []string{forged, real}},
		{"a trailing comma in the client's line", []string{forged + ",", real}},
		{"a last value that is not an address", []string{"192.0.2.9, not-an-address"}},
		{"an empty last line", []string{forged, ""}},
		{"no header", nil},
	} {
		if a := s.foldersFrom(token, c.forwarded...); a.code != 401 {
			t.Fatalf("%s: %d %s", c.name, a.code, a.body)
		}
	}
	// From inside the network, with a forged address on the left: accepted, and mailboxd is given the
	// proxy's address only.
	if a := s.foldersFrom(token, "203.0.113.66, 192.0.2.9"); a.code != 200 {
		t.Fatalf("%d %s", a.code, a.body)
	}
	d.mu.Lock()
	forwardedToZimbra := slices.Clone(d.forwarded)
	d.mu.Unlock()
	for _, f := range forwardedToZimbra {
		if strings.Contains(f, forged) || strings.Contains(f, real) || strings.Contains(f, "203.0.113.66") {
			t.Errorf("mailboxd was given %q", f)
		}
	}
	if last := forwardedToZimbra[len(forwardedToZimbra)-1]; last != "/service/soap/GetFolderRequest=192.0.2.9" {
		t.Fatalf("last: %q", last)
	}
}

// TestServeCaps: past its calls of the minute, a token gets HTTP 429 with Retry-After, and the
// JSON-RPC error of a rate; mailboxd is not asked.
func TestServeCaps(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, _ := setup(t, d)
	token := newGrant(t, cfgPath, "Essai")
	cfg := readConfig(t, cfgPath)
	s := startServe(t, &cfg)
	d.mu.Lock()
	before := countOf(d.calls, "GetFolder") // mcp grant's own
	d.mu.Unlock()
	ok := 0
	var limited answer
	for range 120 { // 60 at once, and one a second after: the first refusal comes past 60
		a := s.folders(token, "192.0.2.9")
		if a.code != 200 {
			limited = a
			break
		}
		ok++
	}
	if ok < 60 || limited.code != 429 || limited.header.Get("Retry-After") != "1" ||
		!strings.Contains(limited.body, `"code":-31001`) {
		t.Fatalf("%d answered, then %d %v %s", ok, limited.code, limited.header, limited.body)
	}
	d.mu.Lock()
	folders := countOf(d.calls, "GetFolder") - before
	d.mu.Unlock()
	if folders != ok {
		t.Fatalf("mailboxd asked %d times for %d answers", folders, ok)
	}
	checkServeSecrets(t, d, []string{s.logs.String(), limited.body}, token)
}

// TestServeSlowBody: a body that does not come within the request's time is given up; the call
// never runs.
func TestServeSlowBody(t *testing.T) {
	was := readTime
	readTime = 300 * time.Millisecond
	t.Cleanup(func() { readTime = was })
	d := newMailboxd(t)
	cfgPath, _ := setup(t, d)
	token := newGrant(t, cfgPath, "Essai")
	cfg := readConfig(t, cfgPath)
	s := startServe(t, &cfg)
	d.mu.Lock()
	before := len(d.calls) // mcp grant's own
	d.mu.Unlock()
	c, err := net.Dial("unix", s.sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"mail_folders"}}`
	head := "POST " + mcp.Path + " HTTP/1.1\r\nHost: gateway\r\nContent-Type: application/json\r\n" +
		"Authorization: Bearer " + token + "\r\nContent-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n"
	if _, err := io.WriteString(c, head+body[:10]); err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	start := time.Now()
	answer, _ := io.ReadAll(c) // the server answers and closes, or closes
	if time.Since(start) > 5*time.Second {
		t.Fatalf("waited %v for the body", time.Since(start))
	}
	if bytes.HasPrefix(answer, []byte("HTTP/1.1 200")) {
		t.Fatalf("%s", answer)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if after := d.calls[before:]; len(after) != 0 {
		t.Fatalf("the call ran: %q", after)
	}
}

// TestServeWriteTime: an answer not written within its time is never written; the client is not
// kept waiting past it.
func TestServeWriteTime(t *testing.T) {
	was := writeTime
	writeTime = 300 * time.Millisecond
	t.Cleanup(func() { writeTime = was })
	d := newMailboxd(t)
	cfgPath, _ := setup(t, d)
	token := newGrant(t, cfgPath, "Essai")
	cfg := readConfig(t, cfgPath)
	s := startServe(t, &cfg)
	d.mu.Lock()
	d.hooks["GetFolder"] = func(map[string]any) string {
		time.Sleep(time.Second)
		return ""
	}
	d.mu.Unlock()
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"mail_folders","_meta":{` +
		`"io.modelcontextprotocol/protocolVersion":"` + mcp.Version + `","io.modelcontextprotocol/clientCapabilities":{}}}}`
	r, _ := http.NewRequest("POST", "http://gateway"+mcp.Path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Mcp-Method", "tools/call")
	r.Header.Set("Mcp-Name", "mail_folders")
	r.Header.Set("MCP-Protocol-Version", mcp.Version)
	w, err := s.client.Do(r)
	if err == nil {
		raw, _ := io.ReadAll(w.Body)
		w.Body.Close()
		t.Fatalf("answered past its time: %d %s", w.StatusCode, raw)
	}
}

// TestServeLetsACallFinish: at the stop, a call under way is answered before serve returns, and its
// Zimbra token is ended after it.
func TestServeLetsACallFinish(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, _ := setup(t, d)
	token := newGrant(t, cfgPath, "Essai")
	cfg := readConfig(t, cfgPath)
	s := startServe(t, &cfg)
	arrived, goOn := make(chan struct{}, 1), make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(goOn) }) }
	t.Cleanup(release) // before the fake mailboxd closes: it waits for the call it holds
	d.mu.Lock()
	d.hooks["GetFolder"] = func(map[string]any) string {
		select {
		case arrived <- struct{}{}:
		default:
		}
		<-goOn
		return ""
	}
	d.mu.Unlock()
	called := make(chan answer, 1)
	go func() { called <- s.folders(token, "192.0.2.9") }()
	select {
	case <-arrived:
	case <-time.After(10 * time.Second):
		t.Fatal("the call did not reach mailboxd")
	}
	stopped := make(chan error, 1)
	go func() { stopped <- s.stop() }()
	select {
	case err := <-stopped:
		t.Fatalf("serve returned with a call under way: %v", err)
	case <-time.After(time.Second):
	}
	release()
	select {
	case a := <-called:
		if a.code != 200 || !strings.Contains(a.body, "Inbox") {
			t.Fatalf("%d %s", a.code, a.body)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the call was not answered")
	}
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("serve did not stop")
	}
	if live := liveMTA(d); len(live) != 0 {
		t.Fatalf("left alive: %q", live)
	}
	if logs := s.logs.String(); strings.Contains(logs, "still running") || !strings.Contains(logs, `"msg":"mcp: stopped"`) {
		t.Fatalf("%s", logs)
	}
}

// TestServeRefuses: serve does not start on a network socket, nor without what it needs, and never
// writes over a key it cannot use.
func TestServeRefuses(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, state := setup(t, d)
	good := readConfig(t, cfgPath)
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	unix := func() net.Listener {
		dir, err := os.MkdirTemp("", "gw")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		l, err := net.Listen("unix", filepath.Join(dir, "s"))
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	refusedWith := func(cfg config, l, fl net.Listener, want string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second) // a serve that starts stops
		defer cancel()
		err := serve(ctx, &cfg, l, fl, discard)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%v, want %q", err, want)
		}
		for _, l := range []net.Listener{l, fl} {
			if l == nil {
				continue
			}
			// A closed listener says so at once; one left open waits for the deadline.
			_ = l.(interface{ SetDeadline(time.Time) error }).SetDeadline(time.Now().Add(2 * time.Second))
			c, err := l.Accept()
			if err == nil {
				c.Close()
			}
			if !errors.Is(err, net.ErrClosed) {
				t.Fatalf("the listener %s is left open: %v", l.Addr(), err)
			}
		}
	}
	refused := func(cfg config, l net.Listener, want string) {
		t.Helper()
		refusedWith(cfg, l, nil, want)
	}
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	refused(good, tcp, "unix")
	if _, err := os.Lstat(filepath.Join(state, "opaque.key")); err == nil {
		t.Fatal("a key made for a refused start")
	}
	// The webmail's socket is a local one too, or nothing starts.
	tcpFront, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	refusedWith(good, unix(), tcpFront, "the webmail's socket must be local (unix), not tcp")
	if _, err := os.Lstat(filepath.Join(state, "opaque.key")); err == nil {
		t.Fatal("a key made for a refused start")
	}
	// Both listeners are closed when serve refuses later on.
	noSOAPFront := good
	noSOAPFront.SOAP = ""
	refusedWith(noSOAPFront, unix(), unix(), "soap")

	noSOAP := good
	noSOAP.SOAP = ""
	refused(noSOAP, unix(), "soap")
	noState := good
	noState.State = filepath.Join(t.TempDir(), "absent")
	refused(noState, unix(), "state directory")
	noCA := good
	noCA.CAFile = filepath.Join(t.TempDir(), "absent.pem")
	refused(noCA, unix(), "ca_file")

	key := filepath.Join(state, "opaque.key")
	if err := os.WriteFile(key, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	refused(good, unix(), "opaque.key")
	if raw, _ := os.ReadFile(key); string(raw) != "abc" {
		t.Fatal("the key was written over")
	}
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	// No audit log, no service.
	noAudit := good
	noAudit.Audit = filepath.Join(t.TempDir(), "absent", "audit.jsonl")
	refused(noAudit, unix(), "audit log")
	dirAudit := good
	dirAudit.Audit = t.TempDir()
	refused(dirAudit, unix(), "audit log")
	// A log that opens but takes no line: its last line cannot be read, so the start is not written.
	longAudit := good
	longAudit.Audit = filepath.Join(t.TempDir(), "audit.jsonl")
	if err := os.WriteFile(longAudit.Audit, bytes.Repeat([]byte("x"), 1<<20+1), 0o600); err != nil {
		t.Fatal(err)
	}
	refused(longAudit, unix(), "audit log")

	// Outside systemd, the command has no socket.
	t.Setenv("LISTEN_PID", "")
	if r := play(t, nil, "serve", "-config", cfgPath); r.code != exitRefused || !strings.Contains(r.errOut, "systemd") {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	for _, args := range [][]string{{"mcp", "serve"}, {"serve", "plus"}, {"serve", "--account", "x"}} {
		if r := play(t, nil, args...); r.code != exitUsage {
			t.Errorf("%v: %d %q", args, r.code, r.errOut)
		}
	}
}

// TestServeListenerLost: a socket that fails stops serve with an error, after the door is closed.
func TestServeListenerLost(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, _ := setup(t, d)
	token := newGrant(t, cfgPath, "Essai")
	cfg := readConfig(t, cfgPath)
	s := startServe(t, &cfg)
	if a := s.folders(token, ""); a.code != 200 {
		t.Fatalf("%d %s", a.code, a.body)
	}
	s.l.Close()
	select {
	case s.err = <-s.done:
		s.once.Do(func() {})
	case <-time.After(30 * time.Second):
		t.Fatal("serve did not stop")
	}
	if s.err == nil || !strings.Contains(s.err.Error(), "serve: ") {
		t.Fatalf("%v", s.err)
	}
	if live := liveMTA(d); len(live) != 0 {
		t.Fatalf("Zimbra tokens left: %q", live)
	}
}

// TestServeKillsTheGrant: an application password that opens another account, or that the
// authentication port refuses, kills the grant. The client gets the 401 of any refusal, and the
// token the wrong account gave is ended.
func TestServeKillsTheGrant(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(d *mailboxd)
		why  string
	}{
		{"wrong account", func(d *mailboxd) { d.mtaAccount = "acct-2" }, "another account"},
		{"refused", func(d *mailboxd) { d.refuseMTA = true }, "refused"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newMailboxd(t)
			cfgPath, state := setup(t, d)
			token := newGrant(t, cfgPath, "Essai")
			cfg := readConfig(t, cfgPath)
			s := startServe(t, &cfg)
			d.mu.Lock()
			c.set(d)
			d.mu.Unlock()
			for range 2 {
				if a := s.folders(token, "192.0.2.9"); a.code != 401 || a.body != "" || a.header.Get(mcp.HeaderExpires) != "" {
					t.Fatalf("%d %v %q", a.code, a.header, a.body)
				}
			}
			if g := named(t, state, "boite@example.org", "Essai"); !strings.Contains(g.Dead, c.why) {
				t.Fatalf("dead: %q", g.Dead)
			}
			if logins := countOf(d.callList(), "Auth@7073"); logins != 2 { // grant's proof, then one login
				t.Fatalf("%d logins: a dead grant logged in again", logins)
			}
			waitFor(t, "the wrong account's token ended", func() bool { return len(liveMTA(d)) == 0 })
			if err := s.stop(); err != nil {
				t.Fatal(err)
			}
			checkServeSecrets(t, d, []string{s.logs.String()}, token)
		})
	}
}

// TestServeAudit: the audit log gets the start, then one line per call, chained; under systemd,
// each line is copied to journald, and a journald that cannot be reached leaves the file alone.
func TestServeAudit(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, _ := setup(t, d)
	token := newGrant(t, cfgPath, "Essai")
	cfg := readConfig(t, cfgPath)
	dir, err := os.MkdirTemp("", "jd") // a short path: socket names are bounded
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	jd, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: sock, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer jd.Close()
	defer func(s string) { journalSocket = s }(journalSocket)
	journalSocket = sock
	t.Setenv("INVOCATION_ID", "essai")

	s := startServe(t, &cfg)
	if a := s.folders(token, "192.0.2.9"); a.code != 200 {
		t.Fatalf("%d %s", a.code, a.body)
	}
	if err := s.stop(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(cfg.Audit)
	if err != nil {
		t.Fatal(err)
	}
	// The open of the setup and the grant wrote their lines first: the server's follow, in the same
	// chain.
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(lines) != 6 {
		t.Fatalf("%d lines: %s", len(lines), raw)
	}
	admin, lines := lines[:4], lines[4:]
	var start, call audit.Event
	if json.Unmarshal([]byte(lines[0]), &start) != nil || json.Unmarshal([]byte(lines[1]), &call) != nil {
		t.Fatalf("%s", raw)
	}
	sum := sha256.Sum256([]byte(lines[0]))
	last := sha256.Sum256([]byte(admin[3]))
	if start.Prev != hex.EncodeToString(last[:]) || !strings.Contains(admin[3], `"action":"mcp.grant"`) {
		t.Fatalf("not one chain: %s", raw)
	}
	if start.Action != audit.ActionStart || start.Detail != "version dev; the day's bytes of each grant start again from zero" ||
		call.Action != audit.ActionCall || call.Prev != hex.EncodeToString(sum[:]) || call.Tool != "mail_folders" ||
		call.IP != "192.0.2.9" || call.Result != audit.ResultOK || call.Grant.Name != "Essai" || call.Account.Address != "boite@example.org" {
		t.Fatalf("%s", raw)
	}
	for i, want := range lines {
		buf := make([]byte, 1<<16)
		_ = jd.SetReadDeadline(time.Now().Add(5 * time.Second))
		n, err := jd.Read(buf)
		if err != nil {
			t.Fatalf("journald entry %d: %v", i, err)
		}
		if !strings.Contains(string(buf[:n]), "\nFLUIDNG_AUDIT_LIGNE="+want+"\n") ||
			!strings.Contains(string(buf[:n]), "SYSLOG_IDENTIFIER=fluid-ng-gateway\n") {
			t.Errorf("journald entry %d: %q", i, buf[:n])
		}
	}
	checkServeSecrets(t, d, []string{string(raw), s.logs.String()}, token)

	// journald gone: said, and the service goes on with its file.
	journalSocket = filepath.Join(dir, "absent")
	s = startServe(t, &cfg)
	if a := s.folders(token, "192.0.2.9"); a.code != 200 {
		t.Fatalf("%d %s", a.code, a.body)
	}
	if err := s.stop(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.logs.String(), `"msg":"mcp: no copy of the audit log to journald"`) {
		t.Fatalf("not said: %s", s.logs)
	}
	if raw, _ := os.ReadFile(cfg.Audit); strings.Count(string(raw), "\n") != 8 {
		t.Fatalf("%s", raw)
	}
}

// frontPeer makes the webmail's socket see peer at the other end, and front as the webmail's uid,
// until the test ends.
func frontPeer(t *testing.T, front uint32) (set func(frontapi.Peer)) {
	t.Helper()
	var mu sync.Mutex
	var peer frontapi.Peer
	oldPeer, oldUID := frontPeerOf, frontUID
	t.Cleanup(func() { frontPeerOf, frontUID = oldPeer, oldUID })
	frontPeerOf = func(net.Conn) (frontapi.Peer, error) {
		mu.Lock()
		defer mu.Unlock()
		return peer, nil
	}
	frontUID = func() (uint32, error) { return front, nil }
	return func(p frontapi.Peer) {
		mu.Lock()
		defer mu.Unlock()
		peer = p
	}
}

// frontGet asks the webmail's socket for the MCP path on a new connection: its status, or the
// error of a connection the gateway closed. MCP would answer 405 to a GET there; the webmail's
// socket has no such request, and answers 404.
func (s *server) frontGet() (int, error) {
	c := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", s.fsock)
		}}}
	r, err := c.Get("http://front" + mcp.Path)
	if err != nil {
		return 0, err
	}
	defer r.Body.Close()
	return r.StatusCode, nil
}

// frontPost sends a request of the webmail on its socket, on a new connection.
func (s *server) frontPost(path string, v any) (int, string) {
	s.t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		s.t.Fatal(err)
	}
	c := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", s.fsock)
		}}}
	r, err := c.Post("http://front"+path, "application/json", bytes.NewReader(raw))
	if err != nil {
		s.t.Fatal(err)
	}
	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	return r.StatusCode, string(body)
}

// serving waits for serve to have started: a serve that refuses to start closes its sockets too.
func (s *server) serving() {
	s.t.Helper()
	waitFor(s.t, "serve started", func() bool { return strings.Contains(s.logs.String(), `"msg":"mcp: serving"`) })
}

// refusedOnFront dials the webmail's socket of a started serve and reads: a refused peer gets its
// connection closed, with nothing written to it.
func (s *server) refusedOnFront() {
	s.t.Helper()
	s.serving()
	c, err := net.Dial("unix", s.fsock)
	if err != nil {
		s.t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	if n, err := c.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		s.t.Fatalf("not closed: %d %v", n, err)
	}
}

// alerts are the alert lines of the audit log.
func alerts(t *testing.T, path string) []audit.Event {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []audit.Event
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		var e audit.Event
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		if e.Action == audit.ActionAlert {
			out = append(out, e)
		}
	}
	return out
}

// TestServeFront: on the webmail's socket, the webmail's user is let in, and answered (404: the MCP
// path is none of its requests); any other peer has its connection closed before a byte of its
// request is read, with an alert in the audit log. MCP goes on meanwhile, and both sockets close at
// the stop.
func TestServeFront(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, _ := setup(t, d)
	token := newGrant(t, cfgPath, "Essai")
	cfg := readConfig(t, cfgPath)
	set := frontPeer(t, 1001)
	set(frontapi.Peer{UID: 1001, PID: 41})
	s := startServeWith(t, &cfg, true)

	if code, err := s.frontGet(); err != nil || code != http.StatusNotFound {
		t.Fatalf("the webmail: %d %v", code, err)
	}
	set(frontapi.Peer{UID: 0, PID: 42})
	s.refusedOnFront()
	if code, err := s.frontGet(); err == nil {
		t.Fatalf("root got an answer: %d", code)
	}
	if a := s.folders(token, "192.0.2.9"); a.code != 200 {
		t.Fatalf("MCP: %d %s", a.code, a.body)
	}
	set(frontapi.Peer{UID: 1001, PID: 43})
	if code, err := s.frontGet(); err != nil || code != http.StatusNotFound {
		t.Fatalf("the webmail again: %d %v", code, err)
	}
	// A connection the webmail keeps open between two requests is closed at the stop.
	idle, err := net.Dial("unix", s.fsock)
	if err != nil {
		t.Fatal(err)
	}
	defer idle.Close()
	if _, err := io.WriteString(idle, "GET /etat HTTP/1.1\r\nHost: front\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	_ = idle.SetReadDeadline(time.Now().Add(10 * time.Second))
	first, err := http.ReadResponse(bufio.NewReader(idle), nil)
	if err != nil || first.StatusCode != http.StatusNotFound || first.Close {
		t.Fatalf("kept open: %v %v", first, err)
	}
	first.Body.Close()
	if err := s.stop(); err != nil {
		t.Fatal(err)
	}
	_ = idle.SetReadDeadline(time.Now().Add(10 * time.Second))
	if n, err := idle.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Fatalf("the idle connection outlived the stop: %d %v", n, err)
	}
	for _, sock := range []string{s.sock, s.fsock} {
		if c, err := net.Dial("unix", sock); err == nil {
			c.Close()
			t.Fatalf("%s still answers", sock)
		}
	}
	// Two refusals in the same minute: one alert, the first, then the log for each.
	got := alerts(t, cfg.Audit)
	if len(got) != 1 || got[0].Code != frontapi.AlertPeer || got[0].Account != nil || got[0].IP != "" ||
		got[0].Detail != "connection refused on front.sock: uid 0, pid 42; only fluid-ng-front (uid 1001) is let in" {
		t.Fatalf("alerts: %+v", got)
	}
	logs := s.logs.String()
	if n := strings.Count(logs, `"msg":"front: connection refused"`); n != 2 {
		t.Errorf("%d refusals logged: %s", n, logs)
	}
	if strings.Contains(logs, "front: no socket for the webmail") || strings.Contains(logs, "not written") {
		t.Errorf("%s", logs)
	}
	raw, _ := os.ReadFile(cfg.Audit)
	checkServeSecrets(t, d, []string{logs, string(raw)}, token)
}

// TestServeFrontRevoke: on front.sock, the webmail lists its user's grants and revokes one, on
// the user's session, which mailboxd names (GetInfo, with the browser's address). The door ends the
// grant's Zimbra token at once, the revocation's line is in the audit log, and the token is refused
// from then on.
func TestServeFrontRevoke(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, _ := setup(t, d)
	token := newGrant(t, cfgPath, "Essai")
	cfg := readConfig(t, cfgPath)
	frontPeer(t, 1001)(frontapi.Peer{UID: 1001, PID: 41})
	s := startServeWith(t, &cfg, true)
	if a := s.folders(token, "192.0.2.9"); a.code != 200 {
		t.Fatalf("MCP: %d %s", a.code, a.body)
	}
	if mta := liveMTA(d); len(mta) != 1 {
		t.Fatalf("%q", mta)
	}
	d.mu.Lock()
	session := d.token("session")
	d.mu.Unlock()
	var bodies []string
	code, body := s.frontPost(frontapi.PathGrants, map[string]string{"session": session, "client": "192.0.2.10"})
	bodies = append(bodies, body)
	var list struct {
		Door, Complete bool
		Grants         []struct{ ID, Name, State string }
	}
	if err := json.Unmarshal([]byte(body), &list); code != http.StatusOK || err != nil || !list.Door || !list.Complete ||
		len(list.Grants) != 1 || list.Grants[0].Name != "Essai" || list.Grants[0].State != frontapi.StateLive {
		t.Fatalf("%d %s", code, body)
	}
	id := list.Grants[0].ID
	code, body = s.frontPost(frontapi.PathRevoke, map[string]string{"session": session, "client": "192.0.2.10", "id": id,
		"reason": "requested"})
	bodies = append(bodies, body)
	if code != http.StatusOK || body != `{"removed":true,"app_password":"MCP — Essai","credential":"app_password"}`+"\n" {
		t.Fatalf("%d %s", code, body)
	}
	waitFor(t, "the grant's Zimbra token ended", func() bool { return len(liveMTA(d)) == 0 })
	d.mu.Lock()
	forwarded := slices.Clone(d.forwarded)
	d.mu.Unlock()
	if n := countOf(forwarded, "/service/soap/GetInfoRequest=192.0.2.10"); n != 2 {
		t.Fatalf("mailboxd did not learn the browser's address: %q", forwarded)
	}
	if a := s.folders(token, "192.0.2.9"); a.code != http.StatusUnauthorized {
		t.Fatalf("the revoked token: %d %s", a.code, a.body)
	}
	if err := s.stop(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(cfg.Audit)
	if err != nil {
		t.Fatal(err)
	}
	var revoked []audit.Event
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		var e audit.Event
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		if e.Action == audit.ActionRevoke {
			revoked = append(revoked, e)
		}
	}
	if len(revoked) != 1 || revoked[0].Channel != audit.ChannelWebmail || revoked[0].IP != "192.0.2.10" ||
		revoked[0].Account == nil || *revoked[0].Account != (audit.Account{ID: "acct-1", Address: "boite@example.org"}) ||
		revoked[0].Grant == nil || revoked[0].Grant.ID != id || revoked[0].Result != audit.ResultOK {
		t.Fatalf("%+v", revoked)
	}
	checkServeSecrets(t, d, append(bodies, s.logs.String(), string(raw)), token)
	if strings.Contains(s.logs.String()+string(raw), session) {
		t.Fatal("the session was written")
	}
}

// TestServeFrontKernel: the kernel's answer, with the uid of this very test as the webmail's. On
// Linux, the test is let in, unless it runs as root: a webmail of uid 0 is never let in. Elsewhere,
// the peer cannot be read, and every connection is refused.
func TestServeFrontKernel(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, _ := setup(t, d)
	cfg := readConfig(t, cfgPath)
	oldUID := frontUID
	t.Cleanup(func() { frontUID = oldUID })
	frontUID = func() (uint32, error) { return uint32(os.Getuid()), nil }
	s := startServeWith(t, &cfg, true)
	var why string
	switch {
	case runtime.GOOS != "linux":
		why = "peer unreadable (SO_PEERCRED: Linux only)"
	case os.Getuid() == 0:
		why = "uid 0, pid " + strconv.Itoa(os.Getpid()) + "; fluid-ng-front has uid 0"
	default:
		if code, err := s.frontGet(); err != nil || code != http.StatusNotFound {
			t.Fatalf("this test as the webmail: %d %v", code, err)
		}
	}
	if why != "" {
		s.refusedOnFront()
	}
	if err := s.stop(); err != nil {
		t.Fatal(err)
	}
	got := alerts(t, cfg.Audit)
	if why == "" && len(got) != 0 || why != "" && (len(got) != 1 || got[0].Detail != "connection refused on front.sock: "+why) {
		t.Fatalf("alerts: %+v", got)
	}
}

// TestServeFrontLost: a webmail's socket that fails stops serve with an error, as the MCP one does.
func TestServeFrontLost(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, _ := setup(t, d)
	token := newGrant(t, cfgPath, "Essai")
	cfg := readConfig(t, cfgPath)
	frontPeer(t, 1001)(frontapi.Peer{UID: 1001, PID: 41})
	s := startServeWith(t, &cfg, true)
	if a := s.folders(token, ""); a.code != 200 {
		t.Fatalf("%d %s", a.code, a.body)
	}
	s.fl.Close()
	select {
	case s.err = <-s.done:
		s.once.Do(func() {})
	case <-time.After(30 * time.Second):
		t.Fatal("serve did not stop")
	}
	if s.err == nil || !strings.Contains(s.err.Error(), "serve: ") {
		t.Fatalf("%v", s.err)
	}
	if c, err := net.Dial("unix", s.sock); err == nil {
		c.Close()
		t.Fatal("the MCP socket still answers")
	}
	if live := liveMTA(d); len(live) != 0 {
		t.Fatalf("Zimbra tokens left: %q", live)
	}
}

// TestServeFrontAlertLost: an alert the audit log does not take is said in the process log, and the
// peer is refused all the same.
func TestServeFrontAlertLost(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, _ := setup(t, d)
	cfg := readConfig(t, cfgPath)
	frontPeer(t, 1001)(frontapi.Peer{UID: 1002, PID: 44})
	s := startServeWith(t, &cfg, true)
	s.serving()
	// The log becomes a directory: no line can be appended to it.
	if err := os.Rename(cfg.Audit, cfg.Audit+".mis-de-cote"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(cfg.Audit, 0o700); err != nil {
		t.Fatal(err)
	}
	s.refusedOnFront()
	waitFor(t, "the lost alert logged", func() bool {
		return strings.Contains(s.logs.String(), `"msg":"front: alert not written to the audit log","alert":"front_peer"`)
	})
	if err := s.stop(); err != nil {
		t.Fatal(err)
	}
}
