// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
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

// The administration socket is served beside the others when systemd passes it; it needs admin_soap, and a socket that is
// not local is refused.
func TestAdminSocketNeedsItsConfiguration(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, _ := setup(t, d)
	cfg := readConfig(t, cfgPath)
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	l, _ := unixListener(t, "s")
	al, _ := unixListener(t, "a")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cfg.AdminSOAP = ""
	if err := serveAll(ctx, &cfg, l, nil, al, discard); err == nil || !strings.Contains(err.Error(), "admin_soap is missing") {
		t.Fatalf("without admin_soap: %v", err)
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

// Through the whole serve: a request with no token, or a token the administration port does not vouch for (here, not
// reachable), is refused, and the token is nowhere in the audit log nor in the process log.
func TestAdminSocketRefuses(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, _ := setup(t, d)
	cfg := readConfig(t, cfgPath)
	cfg.AdminSOAP = "https://127.0.0.1:1"
	l, _ := unixListener(t, "s")
	al, apath := unixListener(t, "a")
	logs := &syncBuffer{}
	log := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveAll(ctx, &cfg, l, nil, al, log) }()
	client := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dl net.Dialer
			return dl.DialContext(ctx, "unix", apath)
		}}}
	const secret = "0_the-administrators-token-of-this-test"
	for _, token := range []string{"", secret} {
		var resp *http.Response
		var err error
		for range 50 { // serve may not be listening yet
			req, _ := http.NewRequest(http.MethodPost, "http://admin/v1/list", strings.NewReader("{}"))
			if token != "" {
				req.Header.Set("X-Admin-Token", token)
			}
			if resp, err = client.Do(req); err == nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		// No token: refused. A token the administration port cannot be asked about (here, not reachable): a failure, 503, which
		// is not a refused token.
		want := http.StatusUnauthorized
		if token != "" {
			want = http.StatusServiceUnavailable
		}
		if resp.StatusCode != want || strings.Contains(string(body), secret) || strings.Contains(string(body), "127.0.0.1") {
			t.Fatalf("token %q: %d %s", token, resp.StatusCode, body)
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(40 * time.Second):
		t.Fatal("serve did not stop")
	}
	if strings.Contains(logs.String(), secret) {
		t.Error("the token is in the process log")
	}
	if b, err := os.ReadFile(cfg.Audit); err != nil || strings.Contains(string(b), secret) || !strings.Contains(string(b), "admin_no_token") || !strings.Contains(string(b), "admin_port_unreachable") {
		t.Errorf("the audit log (%v): %s", err, b)
	}
}

// The service runs no program: every gesture of the administration socket reads its accounts through the administration port
// (GetAccountRequest, with the administrator's token), never through zmprov, which the unit of the service cannot run. The fake
// zmprov records each call it gets; none may come. Close and open of an account, by an alias and by its name, a revoke by
// an alias, and the closing of a domain, which reads the accounts moved into it, all go through the whole serve.
func TestAdminSocketRunsNoProgram(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, state := setup(t, d)
	cfg := readConfig(t, cfgPath)
	cfg.AdminSOAP = d.srv.URL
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
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dl net.Dialer
			return dl.DialContext(ctx, "unix", apath)
		}}}
	post := func(path, body string) (int, string) {
		t.Helper()
		var err error
		for range 50 { // serve may not be listening yet
			var resp *http.Response
			req, _ := http.NewRequest(http.MethodPost, "http://admin"+path, strings.NewReader(body))
			req.Header.Set("X-Admin-Token", adminToken)
			if resp, err = client.Do(req); err == nil {
				b, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				return resp.StatusCode, string(b)
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal(err)
		return 0, ""
	}
	for _, c := range []struct {
		name, path, body string
		status           int
		in               string // what the answer holds
	}{
		{"list", "/v1/list", `{}`, 200, ""},
		{"revoke by an alias: the grant of the account it is an alias of", "/v1/revoke", `{"account":"alias@example.org"}`, 200, "Essai"},
		{"close by an alias", "/v1/door/close", `{"account":"alias@example.org"}`, 200, ""},
		{"open by the name", "/v1/door/open", `{"account":"` + d.name + `"}`, 200, ""},
		{"close a domain", "/v1/door/close", `{"domain":"example.org"}`, 200, ""},
	} {
		if status, body := post(c.path, c.body); status != c.status || !strings.Contains(body, c.in) {
			t.Errorf("%s: %d %s", c.name, status, body)
		}
	}
	// An account the port does not know: the same answer to an opening and to a closing, whose cause is in the audit log only.
	var unread []string
	for _, path := range []string{"/v1/door/close", "/v1/door/open"} {
		status, body := post(path, `{"account":"personne@example.org"}`)
		if status != http.StatusUnprocessableEntity || !strings.Contains(body, `"account_not_read"`) || strings.Contains(body, "personne") {
			t.Errorf("%s of an unknown account: %d %s", path, status, body)
		}
		unread = append(unread, body)
	}
	if unread[0] != unread[1] {
		t.Errorf("not the same body: %s / %s", unread[0], unread[1])
	}
	if status, body := post("/v1/revoke", `{"account":"personne@example.org"}`); status != http.StatusUnprocessableEntity || strings.Contains(body, "personne") {
		t.Errorf("revoke of an unknown account: %d %s", status, body)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(40 * time.Second):
		t.Fatal("serve did not stop")
	}
	if calls := d.zmprovCallsNow(); len(calls) != 0 {
		t.Errorf("the service ran zmprov %d times: %v", len(calls), calls)
	}
	d.mu.Lock()
	reads := slices.Clone(d.adminCalls)
	d.mu.Unlock()
	if !slices.Contains(reads, "GetAccount by=name") || !slices.Contains(reads, "GetAccount by=id") {
		t.Errorf("the accounts were not read through the administration port: %v", reads)
	}
	b, _ := os.ReadFile(cfg.Audit)
	if strings.Contains(string(b), adminToken) || strings.Contains(logs.String(), adminToken) {
		t.Error("the token is in the audit log or the process log")
	}
	if !strings.Contains(string(b), "personne@example.org") {
		t.Errorf("the cause of the unread account is not in the audit log: %s", b)
	}
}
