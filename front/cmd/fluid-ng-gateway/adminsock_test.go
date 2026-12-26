// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/order"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
	adminwire "github.com/fluid-ng/modules/front/internal/gateway/wire"
)

func unixListener(t *testing.T, name string) (net.Listener, string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "gw") // a socket's path is short on macOS
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, name)
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	return l, path
}

// keyDirOf makes the directory the console leaves its key in, and makes the service run as another account than the test's, which
// owns it. It returns the directory, and writes the key when asked.
func keyDirOf(t *testing.T) (dir string, publish func(*order.Signer)) {
	t.Helper()
	dir = t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	prevRuns, prevEvery := order.RunsAs, order.ReadEvery
	order.RunsAs, order.ReadEvery = func() int { return -2 }, 20*time.Millisecond
	t.Cleanup(func() { order.RunsAs, order.ReadEvery = prevRuns, prevEvery })
	return dir, func(s *order.Signer) {
		p := filepath.Join(dir, order.KeyFile)
		if err := os.WriteFile(p, []byte(base64.RawURLEncoding.EncodeToString(s.Public())+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// The administration socket is served beside the others when systemd passes it; a relative order_keys is refused, and so is a socket
// that is not local. A file with no order_keys starts the service (TestAdminSocketWithoutOrderKeys), and so does one that still has
// admin_soap, which is no longer read.
func TestAdminSocketNeedsItsConfiguration(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, _ := setup(t, d)
	cfg := readConfig(t, cfgPath)
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cfg.OrderKeys = "keys/relative"
	l1, _ := unixListener(t, "s1")
	al1, _ := unixListener(t, "a1")
	if err := serveAll(ctx, &cfg, l1, nil, al1, discard); err == nil || !strings.Contains(err.Error(), "order_keys") {
		t.Fatalf("a relative order_keys: %v", err)
	}
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l2, _ := unixListener(t, "s2")
	if err := serveAll(ctx, &cfg, l2, nil, tcp, discard); err == nil || !strings.Contains(err.Error(), "administration socket must be local") {
		t.Fatalf("a network socket: %v", err)
	}
}

// A configuration from before has no order_keys: the service starts, the socket answers, and every order is refused with 503.
func TestAdminSocketWithoutOrderKeys(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, _ := setup(t, d)
	cfg := readConfig(t, cfgPath)
	cfg.AdminSOAP = "https://127.0.0.1:1" // from before, and not read
	cfg.OrderKeys = ""
	l, _ := unixListener(t, "s")
	al, apath := unixListener(t, "a")
	logs := &syncBuffer{}
	log := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveAll(ctx, &cfg, l, nil, al, log) }()
	client := adminClient(apath)
	waitServed(t, client)
	resp, err := client.Post("http://admin/v1/list", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(b), "no_key") {
		t.Errorf("%d %s", resp.StatusCode, b)
	}
	stopServe(t, cancel, done)
	if !strings.Contains(logs.String(), "order_keys is missing") {
		t.Errorf("the missing key directory is not in the log: %s", logs)
	}
}

// adminClient speaks to the administration socket at path.
func adminClient(path string) *http.Client {
	return &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dl net.Dialer
			return dl.DialContext(ctx, "unix", path)
		}}}
}

// waitServed waits until the socket answers.
func waitServed(t *testing.T, c *http.Client) {
	t.Helper()
	for range 100 {
		if resp, err := c.Get("http://admin/healthz"); err == nil {
			resp.Body.Close()
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the administration socket does not answer")
}

func stopServe(t *testing.T, cancel context.CancelFunc, done chan error) {
	t.Helper()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(40 * time.Second):
		t.Fatal("serve did not stop")
	}
}

// Through the whole serve: a socket with no key of the console answers 503; with the key, a request with no order, or with the
// administrator's token, is refused, and the token is nowhere in the audit log nor in the process log. The service holds no way to
// the administration port: admin_soap is in the file and is not read.
func TestAdminSocketRefuses(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, _ := setup(t, d)
	cfg := readConfig(t, cfgPath)
	cfg.AdminSOAP = "https://127.0.0.1:1"
	keys, publish := keyDirOf(t)
	cfg.OrderKeys = keys
	l, _ := unixListener(t, "s")
	al, apath := unixListener(t, "a")
	logs := &syncBuffer{}
	log := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveAll(ctx, &cfg, l, nil, al, log) }()
	client := adminClient(apath)
	waitServed(t, client)
	const secret = "0_the-administrators-token-of-this-test"
	post := func(token string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, "http://admin/v1/list", strings.NewReader("{}"))
		if token != "" {
			req.Header.Set("X-Admin-Token", token)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if status, body := post(""); status != http.StatusServiceUnavailable || !strings.Contains(body, "no_key") {
		t.Fatalf("no key yet: %d %s", status, body)
	}
	signer, err := order.NewSigner(adminwire.OrderAudience)
	if err != nil {
		t.Fatal(err)
	}
	publish(signer)
	time.Sleep(2 * order.ReadEvery)
	for _, c := range []struct{ name, token, in string }{{"no order", "", "no_order"}, {"the token", secret, "token_refused"}} {
		status, body := post(c.token)
		if status != http.StatusUnauthorized || !strings.Contains(body, c.in) || strings.Contains(body, secret) || strings.Contains(body, "127.0.0.1") {
			t.Fatalf("%s: %d %s", c.name, status, body)
		}
	}
	stopServe(t, cancel, done)
	if strings.Contains(logs.String(), secret) {
		t.Error("the token is in the process log")
	}
	if b, err := os.ReadFile(cfg.Audit); err != nil || strings.Contains(string(b), secret) || !strings.Contains(string(b), "admin_no_key") ||
		!strings.Contains(string(b), "admin_no_order") || !strings.Contains(string(b), "admin_token_refused") {
		t.Errorf("the audit log (%v): %s", err, b)
	}
	if !strings.Contains(logs.String(), "admin_soap is no longer read") {
		t.Errorf("a file with admin_soap does not say it is not read: %s", logs)
	}
}

// The service runs no program and holds no way to Zimbra's administration port: every gesture of the administration socket reads
// its accounts in the directory of its request, which the console joined. The fake zmprov and the fake administration port record
// each call they get; none may come. Close and open of an account, by an alias and by its name, a revoke by an alias, and the closing
// of a domain, which reads the accounts moved into it, all go through the whole serve, with orders of the console.
func TestAdminSocketReadsNoAccount(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, state := setup(t, d)
	cfg := readConfig(t, cfgPath)
	cfg.AdminSOAP = d.srv.URL // in the file, and not read
	keys, publish := keyDirOf(t)
	cfg.OrderKeys = keys
	signer, err := order.NewSigner(adminwire.OrderAudience)
	if err != nil {
		t.Fatal(err)
	}
	publish(signer)
	d.set(func() {
		d.aliases = []string{"alias@example.org"}
		d.others["autre@example.org"] = "acct-2"
	})
	store, err := grant.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Create(grant.Terms{Account: d.id, Address: d.name, Name: "Essai", Scopes: []tools.Scope{tools.ScopeSearch},
		Caps: grant.DefaultCaps}, []byte("abcdefghijklmnop"), grant.Span(7*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	l, _ := unixListener(t, "s")
	al, apath := unixListener(t, "a")
	logs := &syncBuffer{}
	log := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveAll(ctx, &cfg, l, nil, al, log) }()
	client := adminClient(apath)
	waitServed(t, client)
	time.Sleep(2100 * time.Millisecond) // an order made in the second the service started in is not trusted: it could have been used before a restart
	who := order.Admin{ID: "root-id", Name: "root@example.org"}
	acts := map[string]string{"/v1/list": "list", "/v1/door/open": "door.open", "/v1/door/close": "door.close", "/v1/revoke": "revoke"}
	entry := adminwire.DirEntry{ID: d.id, Name: d.name}
	dir := map[string]adminwire.DirEntry{"alias@example.org": entry, d.name: entry, d.id: entry}
	post := func(path string, body map[string]any) (int, string) {
		t.Helper()
		if body == nil {
			body = map[string]any{}
		}
		if body["directory"] == nil && path != "/v1/list" {
			body["directory"] = dir
		}
		raw, _ := json.Marshal(body)
		compact, _, err := signer.Sign(acts[path], raw, who)
		if err != nil {
			t.Fatal(err)
		}
		req, _ := http.NewRequest(http.MethodPost, "http://admin"+path, strings.NewReader(string(raw)))
		req.Header.Set("X-Admin-Order", compact)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	for _, c := range []struct {
		name, path string
		body       map[string]any
		status     int
		in         string // what the answer holds
	}{
		{"list", "/v1/list", nil, 200, ""},
		{"revoke by an alias: the grant of the account it is an alias of", "/v1/revoke", map[string]any{"account": "alias@example.org"}, 200, "Essai"},
		{"close by an alias", "/v1/door/close", map[string]any{"account": "alias@example.org"}, 200, ""},
		{"open by the name", "/v1/door/open", map[string]any{"account": d.name}, 200, ""},
		{"close a domain", "/v1/door/close", map[string]any{"domain": "example.org"}, 200, ""},
	} {
		if status, body := post(c.path, c.body); status != c.status || !strings.Contains(body, c.in) {
			t.Errorf("%s: %d %s", c.name, status, body)
		}
	}
	// An account the console did not read: the same answer to an opening and to a closing, whose cause is in the audit log only.
	var unread []string
	for _, path := range []string{"/v1/door/close", "/v1/door/open"} {
		status, body := post(path, map[string]any{"account": "personne@example.org"})
		if status != http.StatusUnprocessableEntity || !strings.Contains(body, `"account_not_read"`) || strings.Contains(body, "personne") {
			t.Errorf("%s of an unknown account: %d %s", path, status, body)
		}
		unread = append(unread, body)
	}
	if unread[0] != unread[1] {
		t.Errorf("not the same body: %s / %s", unread[0], unread[1])
	}
	if status, body := post("/v1/revoke", map[string]any{"account": "personne@example.org"}); status != http.StatusUnprocessableEntity || strings.Contains(body, "personne") {
		t.Errorf("revoke of an unknown account: %d %s", status, body)
	}
	stopServe(t, cancel, done)
	if calls := d.zmprovCallsNow(); len(calls) != 0 {
		t.Errorf("the service ran zmprov %d times: %v", len(calls), calls)
	}
	d.mu.Lock()
	reads := len(d.adminCalls)
	d.mu.Unlock()
	if reads != 0 {
		t.Errorf("the service reached the administration port %d times", reads)
	}
	b, _ := os.ReadFile(cfg.Audit)
	if !strings.Contains(string(b), "personne@example.org") || !strings.Contains(string(b), `"cle":"`+signer.KID()+`"`) {
		t.Errorf("the audit log lacks the unread account or the key: %s", b)
	}
}
