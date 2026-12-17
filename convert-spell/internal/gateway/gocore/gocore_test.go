// SPDX-License-Identifier: AGPL-3.0-or-later

package gocore

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/door"
	"github.com/fluid-ng/modules/front/internal/gateway/issue"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The door and the issuer take gocore as they take soapcore.
var (
	_ door.Opener[*Mailbox]  = (*Core)(nil)
	_ issue.Opener[*Mailbox] = (*Core)(nil)
)

const (
	acct  = "0b6c2a1e-0000-4000-8000-000000000001"
	other = "0b6c2a1e-0000-4000-8000-000000000002"
	inbox = "1a000000-0000-4000-8000-000000000001"
	proj  = "1a000000-0000-4000-8000-000000000002"
	sub   = "1a000000-0000-4000-8000-000000000003"
	arch  = "1a000000-0000-4000-8000-000000000004"
	trash = "1a000000-0000-4000-8000-000000000005"
	msg1  = "2b000000-0000-4000-8000-000000000001"
	msg2  = "2b000000-0000-4000-8000-000000000002"
	msg3  = "2b000000-0000-4000-8000-000000000003"
	thr   = "3c000000-0000-4000-8000-000000000001"
	tok   = "gw-token-1"
)

// fakeCore answers on a Unix socket as the core's socket for the gateway does. Each path has its
// handler; what was asked is kept.
type fakeCore struct {
	mu       sync.Mutex
	handlers map[string]http.HandlerFunc
	asked    []asked
}

type asked struct {
	method, path, auth, client string
	body                       []byte
}

func (f *fakeCore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.asked = append(f.asked, asked{r.Method, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("X-Real-IP"), body})
	h := f.handlers[r.URL.Path]
	f.mu.Unlock()
	if r.Header.Get("X-Real-IP") == "" {
		http.Error(w, "no address", http.StatusBadRequest)
		return
	}
	if h == nil {
		refuse(w, http.StatusNotFound, "not-found")
		return
	}
	r.Body = io.NopCloser(strings.NewReader(string(body)))
	h(w, r)
}

func (f *fakeCore) last() asked {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.asked) == 0 {
		return asked{}
	}
	return f.asked[len(f.asked)-1]
}

func (f *fakeCore) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.asked)
}

func refuse(w http.ResponseWriter, status int, kind string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": kind})
}

func answer(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// serve starts a fake core on a socket of its own, and a gocore on it.
func serve(t *testing.T, handlers map[string]http.HandlerFunc) (*fakeCore, *Core) {
	t.Helper()
	dir, err := os.MkdirTemp("", "gc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeCore{handlers: handlers}
	srv := &http.Server{Handler: f, ReadHeaderTimeout: 5 * time.Second}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	c, err := New(Config{Socket: socket, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return f, c
}

func TestNew(t *testing.T) {
	for _, s := range []string{"", "run/gateway.sock", "/run/../run/gateway.sock"} {
		if _, err := New(Config{Socket: s}); err == nil {
			t.Errorf("%q: taken", s)
		}
	}
}

// TestLoginSecret: the address and the secret go to /gateway/auth, and nothing else; the token
// comes back. The core's refusals of the account refuse the login; its unavailability does not.
func TestLoginSecret(t *testing.T) {
	var status int
	var kind string
	f, c := serve(t, map[string]http.HandlerFunc{"/gateway/auth": func(w http.ResponseWriter, r *http.Request) {
		if status != 0 {
			refuse(w, status, kind)
			return
		}
		answer(w, map[string]string{"token": tok, "expires": "2026-12-15T12:05:00Z"})
	}})
	ctx := mail.WithClientIP(context.Background(), "192.0.2.7")
	secret := []byte("AbCd-1234-efgh-5678")
	got, err := c.LoginSecret(ctx, "essai@example.test", "MCP — essai", secret)
	if err != nil || got != tok {
		t.Fatalf("token %q, %v", got, err)
	}
	if string(secret) != strings.Repeat("\x00", len(secret)) {
		t.Error("the secret is not cleared")
	}
	a := f.last()
	var body map[string]any
	if err := json.Unmarshal(a.body, &body); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"address": "essai@example.test", "secret": "AbCd-1234-efgh-5678"}
	if a.method != http.MethodPost || a.auth != "" || a.client != "192.0.2.7" || !reflect.DeepEqual(body, want) {
		t.Errorf("asked %s %q %q %v", a.method, a.auth, a.client, body)
	}

	for _, r := range []struct {
		status int
		kind   string
		want   error
	}{
		{403, "invalid", core.ErrLoginRefused},
		{403, "disabled", core.ErrLoginRefused},
		{503, "unavailable", core.ErrUnavailable},
		{503, "busy", core.ErrUnavailable},
	} {
		status, kind = r.status, r.kind
		_, err := c.LoginSecret(context.Background(), "essai@example.test", "n", []byte("s"))
		if !errors.Is(err, r.want) {
			t.Errorf("%s: %v", r.kind, err)
		}
	}
	status, kind = 400, "request"
	if _, err := c.LoginSecret(context.Background(), "essai@example.test", "n", []byte("s")); err == nil ||
		errors.Is(err, core.ErrLoginRefused) || errors.Is(err, core.ErrUnavailable) {
		t.Errorf("request: %v", err)
	}
	if f.last().client != "::" {
		t.Errorf("without an address: %q", f.last().client)
	}

	n := f.count()
	for _, s := range []string{"", `a"b`, `a\b`, "a b", "é"} {
		if _, err := c.LoginSecret(context.Background(), "essai@example.test", "n", []byte(s)); !errors.Is(err, core.ErrLoginRefused) {
			t.Errorf("%q: %v", s, err)
		}
	}
	if _, err := c.Login(context.Background(), "essai@example.test", []byte("password")); !errors.Is(err, core.ErrLoginRefused) {
		t.Errorf("Login: %v", err)
	}
	if f.count() != n {
		t.Error("a refused secret, or a password, reached the core")
	}
}

func TestLogoutAndRetire(t *testing.T) {
	status := 0
	end := func(w http.ResponseWriter, r *http.Request) {
		if status != 0 {
			refuse(w, status, map[int]string{401: "token", 403: "scope", 500: "server"}[status])
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
	f, c := serve(t, map[string]http.HandlerFunc{"/gateway/logout": end, "/gateway/retire": end})
	ctx := context.Background()
	if err := c.Logout(ctx, tok); err != nil || f.last().auth != "Bearer "+tok || f.last().method != http.MethodPost {
		t.Errorf("logout: %v %+v", err, f.last())
	}
	if r, err := c.Retire(ctx, tok, "MCP — essai"); err != nil || !r.Listed || !r.Created.IsZero() {
		t.Errorf("retire: %+v %v", r, err)
	}
	status = 401
	if err := c.Logout(ctx, tok); err != nil {
		t.Errorf("logout of an ended token: %v", err)
	}
	if _, err := c.Retire(ctx, tok, "n"); !errors.Is(err, core.ErrSession) {
		t.Errorf("retire of an ended token: %v", err)
	}
	status = 403
	if _, err := c.Retire(ctx, tok, "n"); err == nil || errors.Is(err, core.ErrSession) {
		t.Errorf("retire, scope: %v", err)
	}
	status = 500
	if err := c.Logout(ctx, tok); err == nil {
		t.Error("logout, server: nil")
	}
}

func sessionOf(accounts ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+tok {
			refuse(w, http.StatusUnauthorized, "token")
			return
		}
		a := map[string]any{}
		for _, id := range accounts {
			a[id] = map[string]any{"name": "essai@example.test", "isPersonal": true}
		}
		answer(w, map[string]any{"accounts": a, "username": "essai@example.test", "apiUrl": "http://core/jmap/api"})
	}
}

func TestOpen(t *testing.T) {
	_, c := serve(t, map[string]http.HandlerFunc{"/jmap/session": sessionOf(acct)})
	ctx := context.Background()
	m, err := c.Open(ctx, tok, acct)
	if err != nil {
		t.Fatal(err)
	}
	if m.Account() != (core.Account{ID: acct, Address: "essai@example.test"}) || m.Location() != time.UTC ||
		m.PasswordChanged() != "" || m.SessionLost() {
		t.Errorf("mailbox %+v", m.Account())
	}
	if _, err := c.Open(ctx, tok, other); !errors.Is(err, core.ErrWrongAccount) {
		t.Errorf("another account: %v", err)
	}
	if _, err := c.Open(ctx, "gw-token-2", acct); !errors.Is(err, core.ErrSession) {
		t.Errorf("a refused token: %v", err)
	}
	_, c = serve(t, map[string]http.HandlerFunc{"/jmap/session": sessionOf(acct, other)})
	if _, err := c.Open(ctx, tok, acct); !errors.Is(err, core.ErrWrongAccount) {
		t.Errorf("two accounts: %v", err)
	}
}

// TestAccount: the token's one account, and its address; none, two, or an identifier that is not
// the core's are no account.
func TestAccount(t *testing.T) {
	ctx := context.Background()
	_, c := serve(t, map[string]http.HandlerFunc{"/jmap/session": sessionOf(acct)})
	if id, address, err := c.Account(ctx, tok); err != nil || id != acct || address != "essai@example.test" {
		t.Fatalf("%q %q %v", id, address, err)
	}
	if _, _, err := c.Account(ctx, "gw-token-2"); !errors.Is(err, core.ErrSession) {
		t.Errorf("a refused token: %v", err)
	}
	for _, accounts := range [][]string{nil, {acct, other}, {"12"}} {
		_, c := serve(t, map[string]http.HandlerFunc{"/jmap/session": sessionOf(accounts...)})
		if _, _, err := c.Account(ctx, tok); !errors.Is(err, core.ErrWrongAccount) {
			t.Errorf("%q: %v", accounts, err)
		}
	}
}

// TestNewSecret: the address, the name, the password and the code go to /gateway/secrets as JSON,
// the password's and the code's bytes escaped where JSON wants it and cleared after; the value comes
// back from the answer's bytes. Each refusal of the core is told apart; an answer of another layout
// gives no secret.
func TestNewSecret(t *testing.T) {
	var status int
	var kind, reply string
	f, c := serve(t, map[string]http.HandlerFunc{"/gateway/secrets": func(w http.ResponseWriter, r *http.Request) {
		if status != 0 {
			refuse(w, status, kind)
			return
		}
		if reply != "" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, reply)
			return
		}
		answer(w, map[string]string{"secret": "abcd-efgh-2345-6789"})
	}})
	ctx := mail.WithClientIP(context.Background(), "192.0.2.7")
	password := []byte("p\"a\\s\ts é\x01")
	code := []byte("123456")
	got, err := c.NewSecret(ctx, "essai@example.test", "MCP — essai", password, code)
	if err != nil || string(got) != "abcd-efgh-2345-6789" {
		t.Fatalf("secret %q, %v", got, err)
	}
	if string(password) != strings.Repeat("\x00", len(password)) || string(code) != strings.Repeat("\x00", len(code)) {
		t.Error("the password or the code is not cleared")
	}
	a := f.last()
	var body map[string]any
	if err := json.Unmarshal(a.body, &body); err != nil {
		t.Fatalf("%v: %q", err, a.body)
	}
	want := map[string]any{"address": "essai@example.test", "name": "MCP — essai", "password": "p\"a\\s\ts é\x01",
		"code": "123456"}
	if a.method != http.MethodPost || a.auth != "" || a.client != "192.0.2.7" || !reflect.DeepEqual(body, want) {
		t.Errorf("asked %s %q %q %v", a.method, a.auth, a.client, body)
	}
	// Without a code, no code is sent.
	if _, err := c.NewSecret(ctx, "essai@example.test", "MCP — essai", []byte("pw"), nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(f.last().body), "code") {
		t.Errorf("a code sent: %s", f.last().body)
	}

	for _, r := range []struct {
		status int
		kind   string
		want   error
	}{
		{403, "invalid", core.ErrLoginRefused},
		{403, "disabled", core.ErrLoginRefused},
		{403, "code", ErrCode},
		{429, "blocked", ErrBlocked},
		{403, "enrol", ErrEnrol},
		{409, "taken", ErrNameTaken},
		{422, "name", ErrName},
		{503, "unavailable", core.ErrUnavailable},
		{503, "busy", core.ErrUnavailable},
	} {
		status, kind = r.status, r.kind
		if _, err := c.NewSecret(ctx, "essai@example.test", "n", []byte("pw"), nil); !errors.Is(err, r.want) {
			t.Errorf("%s: %v", r.kind, err)
		}
	}
	status = 0
	for _, r := range []string{`{"secret":"a\"b"}`, `{"secret": "abcd"}`, `{"secret":""}`, `{"token":"abcd"}`,
		`{"secret":"` + strings.Repeat("a", maxSecret+1) + `"}`, `{"secret":"ab cd"}`} {
		reply = r
		if got, err := c.NewSecret(ctx, "essai@example.test", "n", []byte("pw"), nil); !errors.Is(err, core.ErrUnavailable) || got != nil {
			t.Errorf("%s: %q %v", r, got, err)
		}
	}
	reply = ""
	n := f.count()
	if _, err := c.NewSecret(ctx, "essai@example.test", "n", []byte("\xff"), nil); !errors.Is(err, core.ErrLoginRefused) {
		t.Errorf("a password that is not UTF-8: %v", err)
	}
	if f.count() != n {
		t.Error("a password that is not UTF-8 reached the core")
	}
}

// api answers /jmap/api by method: each handler gets the call's arguments and gives its answer,
// or an error type.
type api map[string]func(args map[string]any) (any, string)

func (a api) serve(seen *[]map[string]any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+tok {
			refuse(w, http.StatusUnauthorized, "token")
			return
		}
		var req struct {
			Using       []string          `json:"using"`
			MethodCalls []json.RawMessage `json:"methodCalls"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			refuse(w, http.StatusBadRequest, "request")
			return
		}
		var out []any
		for _, raw := range req.MethodCalls {
			var call []json.RawMessage
			_ = json.Unmarshal(raw, &call)
			var name, id string
			var args map[string]any
			_ = json.Unmarshal(call[0], &name)
			_ = json.Unmarshal(call[1], &args)
			_ = json.Unmarshal(call[2], &id)
			args["method"], args["using"] = name, req.Using
			*seen = append(*seen, args)
			h := a[name]
			if h == nil {
				out = append(out, []any{"error", map[string]string{"type": "unknownMethod"}, id})
				continue
			}
			v, kind := h(args)
			if kind != "" {
				out = append(out, []any{"error", map[string]string{"type": kind}, id})
				continue
			}
			out = append(out, []any{name, v, id})
		}
		answer(w, map[string]any{"methodResponses": out, "sessionState": "s"})
	}
}

// open is a mailbox of acct on a fake core that answers the API by a.
func open(t *testing.T, a api) (*Mailbox, *[]map[string]any) {
	t.Helper()
	seen := &[]map[string]any{}
	_, c := serve(t, map[string]http.HandlerFunc{"/jmap/session": sessionOf(acct), "/jmap/api": a.serve(seen)})
	m, err := c.Open(context.Background(), tok, acct)
	if err != nil {
		t.Fatal(err)
	}
	return m, seen
}

var tree = []map[string]any{
	{"id": inbox, "name": "Inbox", "parentId": nil, "role": "inbox", "totalEmails": 3},
	{"id": proj, "name": "Projets", "parentId": inbox, "role": nil, "totalEmails": 2},
	{"id": sub, "name": "Alpha", "parentId": proj, "role": nil, "totalEmails": 1},
	{"id": arch, "name": "Archive", "parentId": nil, "role": "archive", "totalEmails": 0},
	{"id": trash, "name": "Trash", "parentId": nil, "role": "trash", "totalEmails": 0},
	{"id": "not-a-uuid", "name": "Bad", "parentId": nil, "role": nil, "totalEmails": 0},
	{"id": "1a000000-0000-4000-8000-0000000000f0", "name": "Orphan", "parentId": "1a000000-0000-4000-8000-0000000000ff"},
	{"id": "1a000000-0000-4000-8000-0000000000a1", "name": "L1", "parentId": "1a000000-0000-4000-8000-0000000000a2"},
	{"id": "1a000000-0000-4000-8000-0000000000a2", "name": "L2", "parentId": "1a000000-0000-4000-8000-0000000000a1"},
}

func mailboxGet(args map[string]any) (any, string) {
	return map[string]any{"list": tree, "notFound": []string{}}, ""
}

func TestFolders(t *testing.T) {
	m, seen := open(t, api{"Mailbox/get": mailboxGet})
	got, err := m.Folders(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []core.Folder{
		{ID: inbox, Name: "Inbox", Path: "Inbox", Role: core.RoleInbox, Count: 3, Mail: true},
		{ID: proj, Parent: inbox, Name: "Projets", Path: "Inbox/Projets", Count: 2, Mail: true},
		{ID: sub, Parent: proj, Name: "Alpha", Path: "Inbox/Projets/Alpha", Count: 1, Mail: true},
		{ID: arch, Name: "Archive", Path: "Archive", Role: core.RoleArchive, Mail: true},
		{ID: trash, Name: "Trash", Path: "Trash", Role: core.RoleTrash, Mail: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
	if s := (*seen)[0]; s["method"] != "Mailbox/get" || s["accountId"] != acct || s["ids"] != nil {
		t.Errorf("asked %v", s)
	}
}

func emailOf(id, box string, received string, keywords map[string]bool) map[string]any {
	return map[string]any{"id": id, "threadId": thr, "mailboxIds": map[string]bool{box: true},
		"from":    []map[string]any{{"name": "Alice", "email": "alice@example.test"}},
		"to":      []map[string]any{{"name": nil, "email": "essai@example.test"}},
		"cc":      nil,
		"subject": "Sujet " + id[len(id)-1:], "receivedAt": received, "keywords": keywords, "hasAttachment": false}
}

// TestSearch: the client's fields and the perimeter become one filter; the hits come back as the
// tools take them, a hit outside the perimeter dropped and counted, with a cursor for the next page
// pinned before the first page's newest hit.
func TestSearch(t *testing.T) {
	ids := []string{msg1, msg2, msg3}
	m, seen := open(t, api{
		"Mailbox/get": mailboxGet,
		"Email/query": func(args map[string]any) (any, string) {
			return map[string]any{"ids": ids, "position": args["position"], "queryState": "q"}, ""
		},
		"Email/get": func(args map[string]any) (any, string) {
			return map[string]any{"list": []any{
				emailOf(msg1, proj, "2026-12-15T10:00:00Z", map[string]bool{"$seen": true, "projet": true}),
				emailOf(msg2, trash, "2026-12-15T09:00:00Z", nil),
				emailOf(msg3, sub, "2026-12-15T08:00:00Z", map[string]bool{"$flagged": true, "projet": true}),
			}, "notFound": []string{}}, ""
		},
	})
	yes, no := true, false
	q := core.Query{Text: "rapport", From: "alice", To: "bob", Subject: "budget",
		After: time.Date(2026, 12, 1, 0, 0, 0, 500e6, time.UTC), Before: time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC),
		HasAttachment: &no, Unread: &yes, Flagged: &no, In: []string{inbox}, Alone: []string{arch}, Exclude: []string{sub},
		TagID: "projet", Limit: 2}
	page, err := m.Search(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != msg1 || page.Dropped != 1 {
		t.Fatalf("page %+v", page)
	}
	h := page.Items[0]
	if h.Folder != proj || h.Thread != thr || h.Unread || h.Flagged || h.From != (core.Address{Name: "Alice", Address: "alice@example.test"}) ||
		!reflect.DeepEqual(h.To, []core.Address{{Address: "essai@example.test"}}) || h.Cc != nil || h.Subject != "Sujet 1" ||
		!h.Date.Equal(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)) || !reflect.DeepEqual(h.TagIDs, []string{"projet"}) ||
		!h.Sort.Unavailable {
		t.Errorf("header %+v", h)
	}
	if page.Next != "2/"+itoa(time.Date(2026, 12, 15, 10, 0, 1, 0, time.UTC).UnixMilli()) {
		t.Errorf("next %q", page.Next)
	}
	query := (*seen)[1]
	filter, _ := json.Marshal(query["filter"])
	wantFilter := `{"conditions":[{"text":"rapport"},{"from":"alice"},{"subject":"budget"},` +
		`{"conditions":[{"to":"bob"},{"cc":"bob"}],"operator":"OR"},` +
		`{"after":"2026-12-01T00:00:00.5Z"},{"before":"2026-12-16T00:00:00Z"},{"hasAttachment":false},` +
		`{"notKeyword":"$seen"},{"notKeyword":"$flagged"},` +
		`{"conditions":[{"inMailbox":"` + inbox + `"},{"inMailbox":"` + proj + `"},{"inMailbox":"` + arch + `"}],"operator":"OR"},` +
		`{"conditions":[{"inMailboxOtherThan":["` + inbox + `","` + proj + `","` + arch + `"]}],"operator":"NOT"},` +
		`{"hasKeyword":"projet"}],"operator":"AND"}`
	if string(filter) != wantFilter {
		t.Errorf("filter\n%s\nwant\n%s", filter, wantFilter)
	}
	if query["method"] != "Email/query" || query["position"] != float64(0) || query["limit"] != float64(3) {
		t.Errorf("query %v", query)
	}
	get := (*seen)[2]
	if ref, _ := json.Marshal(get["#ids"]); string(ref) != `{"name":"Email/query","path":"/ids","resultOf":"q"}` {
		t.Errorf("get %v", get)
	}

	// The next page: its position, and Before pinned by the cursor.
	*seen = nil
	q.Cursor, q.Before = page.Next, time.Time{}
	if _, err := m.Search(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	query = (*seen)[1]
	filter, _ = json.Marshal(query["filter"])
	if query["position"] != float64(2) || !strings.Contains(string(filter), `{"before":"2026-12-15T10:00:01Z"}`) {
		t.Errorf("next page %v %s", query["position"], filter)
	}

	for _, bad := range []core.Query{
		{Limit: 0, In: []string{inbox}}, {Limit: 101, In: []string{inbox}},
		{Limit: 1, In: []string{inbox}, Cursor: "x"}, {Limit: 1, In: []string{inbox}, Cursor: "0/1"},
		{Limit: 1, In: []string{inbox}, Cursor: "5000/1"}, {Limit: 1, In: []string{inbox}, Cursor: "2/-1"},
	} {
		if _, err := m.Search(context.Background(), bad); !errors.Is(err, errQuery) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	for _, tag := range []string{"Projet", "a b", `a"b`, "é"} {
		if _, err := m.Search(context.Background(), core.Query{Limit: 1, In: []string{inbox}, TagID: tag}); !errors.Is(err, core.ErrLabelNotSearchable) {
			t.Errorf("tag %q: %v", tag, err)
		}
	}
	// A perimeter that holds no folder of the tree searches nothing.
	*seen = nil
	page, err = m.Search(context.Background(), core.Query{Limit: 1, In: []string{"1a000000-0000-4000-8000-0000000000ee"}})
	if err != nil || len(page.Items) != 0 || len(*seen) != 1 {
		t.Errorf("empty perimeter: %+v %v %d", page, err, len(*seen))
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

// TestSearchWide: past maxInMailbox folders, the search names the others (inMailboxOtherThan), and a
// hit in one of them is dropped and counted all the same.
func TestSearchWide(t *testing.T) {
	var many []map[string]any
	var in []string
	for i := 0; i < maxInMailbox+2; i++ {
		id := "2b000000-0000-4000-8000-" + strings.Repeat("0", 8) + hex4(i)
		many = append(many, map[string]any{"id": id, "name": "F" + hex4(i), "parentId": nil, "role": nil})
		in = append(in, id)
	}
	many = append(many, map[string]any{"id": trash, "name": "Trash", "parentId": nil, "role": "trash"})
	m, seen := open(t, api{
		"Mailbox/get": func(map[string]any) (any, string) {
			return map[string]any{"list": many, "notFound": []string{}}, ""
		},
		"Email/query": func(args map[string]any) (any, string) {
			return map[string]any{"ids": []string{msg1, msg2}, "position": 0, "queryState": "q"}, ""
		},
		"Email/get": func(map[string]any) (any, string) {
			return map[string]any{"list": []any{
				emailOf(msg1, in[maxInMailbox+1], "2026-12-15T10:00:00Z", nil),
				emailOf(msg2, trash, "2026-12-15T09:00:00Z", nil),
			}, "notFound": []string{}}, ""
		},
	})
	page, err := m.Search(context.Background(), core.Query{Limit: 5, In: in})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != msg1 || page.Dropped != 1 || page.Next != "" {
		t.Errorf("page %+v", page)
	}
	filter, _ := json.Marshal((*seen)[1]["filter"])
	inside, _ := json.Marshal(in)
	want := `{"conditions":[{"inMailboxOtherThan":["` + trash + `"]},` +
		`{"conditions":[{"inMailboxOtherThan":` + string(inside) + `}],"operator":"NOT"}],"operator":"AND"}`
	if string(filter) != want {
		t.Errorf("filter\n%s\nwant\n%s", filter, want)
	}
}

func hex4(i int) string {
	const h = "0123456789abcdef"
	return string([]byte{h[i>>12&15], h[i>>8&15], h[i>>4&15], h[i&15]})
}

func TestTagID(t *testing.T) {
	var ids []string
	m, seen := open(t, api{"Email/query": func(args map[string]any) (any, string) {
		return map[string]any{"ids": ids, "position": 0}, ""
	}})
	ctx := context.Background()
	if id, found, err := m.TagID(ctx, "Projet"); id != "projet" || found || err != nil {
		t.Errorf("none: %q %t %v", id, found, err)
	}
	ids = []string{msg1}
	if id, found, err := m.TagID(ctx, "projet"); id != "projet" || !found || err != nil {
		t.Errorf("one: %q %t %v", id, found, err)
	}
	if f, _ := json.Marshal((*seen)[1]["filter"]); string(f) != `{"hasKeyword":"projet"}` {
		t.Errorf("filter %s", f)
	}
	if _, _, err := m.TagID(ctx, "a b"); !errors.Is(err, core.ErrLabelNotSearchable) {
		t.Errorf("a b: %v", err)
	}
}

func TestMessage(t *testing.T) {
	m, seen := open(t, api{"Email/get": func(args map[string]any) (any, string) {
		ids, _ := args["ids"].([]any)
		if len(ids) != 1 || ids[0] != msg1 {
			return map[string]any{"list": []any{}, "notFound": ids}, ""
		}
		e := emailOf(msg1, inbox, "2026-12-15T10:00:00Z", map[string]bool{"$seen": true})
		e["textBody"] = []map[string]any{{"partId": "1", "type": "text/plain"}}
		e["htmlBody"] = []map[string]any{{"partId": "2", "type": "text/html"}, {"partId": "3", "type": "image/png"}}
		e["bodyValues"] = map[string]any{"1": map[string]any{"value": "Bonjour"}, "2": map[string]any{"value": "<p>Bonjour</p>"}}
		return map[string]any{"list": []any{e}, "notFound": []string{}}, ""
	}})
	ctx := context.Background()
	got, err := m.Message(ctx, msg1)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != msg1 || got.Folder != inbox || got.Folders != nil || got.Text != "Bonjour" ||
		got.HTML != "<p>Bonjour</p>" || got.Filtered || got.HTMLCut || got.TextCut {
		t.Errorf("message %+v", got)
	}
	a := (*seen)[0]
	if a["fetchTextBodyValues"] != true || a["fetchHTMLBodyValues"] != true || a["maxBodyValueBytes"] != float64(8<<20) {
		t.Errorf("asked %v", a)
	}
	if _, err := m.Message(ctx, msg2); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
	n := len(*seen)
	if _, err := m.Message(ctx, "12"); !errors.Is(err, core.ErrNotFound) || len(*seen) != n {
		t.Errorf("not an identifier of the core: %v", err)
	}
}

// TestMessageCut: a value the core cut (isTruncated) marks its body cut, for the extractor to read
// it as not the mail as sent; a whole value does not.
func TestMessageCut(t *testing.T) {
	for _, c := range []struct{ html, text bool }{{false, false}, {true, false}, {false, true}} {
		m, _ := open(t, api{"Email/get": func(args map[string]any) (any, string) {
			e := emailOf(msg1, inbox, "2026-12-15T10:00:00Z", nil)
			e["textBody"] = []map[string]any{{"partId": "1", "type": "text/plain"}}
			e["htmlBody"] = []map[string]any{{"partId": "2", "type": "text/html"}}
			e["bodyValues"] = map[string]any{"1": map[string]any{"value": "Bonjour", "isTruncated": c.text},
				"2": map[string]any{"value": "<p>Bonjour</p>", "isTruncated": c.html}}
			return map[string]any{"list": []any{e}, "notFound": []string{}}, ""
		}})
		got, err := m.Message(context.Background(), msg1)
		if err != nil {
			t.Fatal(err)
		}
		if got.HTMLCut != c.html || got.TextCut != c.text || got.Text != "Bonjour" || got.HTML != "<p>Bonjour</p>" {
			t.Errorf("%+v: html cut %v, text cut %v", c, got.HTMLCut, got.TextCut)
		}
	}
}

// TestSeveralFolders: a message sits in one folder or more. A search keeps it out when one is
// outside the perimeter, whatever the others, by its filter and again on the hit; one whose
// folders are all inside is a hit by a folder searched, naming them all. A read names them all.
func TestSeveralFolders(t *testing.T) {
	in := func(boxes ...string) map[string]bool {
		out := map[string]bool{}
		for _, b := range boxes {
			out[b] = true
		}
		return out
	}
	both := emailOf(msg1, inbox, "2026-12-15T10:00:00Z", nil)
	both["mailboxIds"] = in(inbox, arch)
	out := emailOf(msg2, inbox, "2026-12-15T09:00:00Z", nil)
	out["mailboxIds"] = in(inbox, trash)
	m, seen := open(t, api{
		"Mailbox/get": mailboxGet,
		"Email/query": func(map[string]any) (any, string) {
			return map[string]any{"ids": []string{msg1, msg2}, "position": 0, "queryState": "q"}, ""
		},
		"Email/get": func(args map[string]any) (any, string) {
			if ids, _ := args["ids"].([]any); len(ids) == 1 && ids[0] == msg2 {
				return map[string]any{"list": []any{out}, "notFound": []string{}}, ""
			}
			return map[string]any{"list": []any{both, out}, "notFound": []string{}}, ""
		},
	})
	// The perimeter holds the inbox and the archive; the search narrows to the inbox alone.
	q := core.Query{Limit: 5, In: []string{inbox}, Exclude: []string{proj}, Inside: []string{inbox, arch}}
	page, err := m.Search(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Dropped != 1 {
		t.Fatalf("page %+v", page)
	}
	if h := page.Items[0]; h.ID != msg1 || h.Folder != inbox || !reflect.DeepEqual(h.Folders, []string{inbox, arch}) {
		t.Errorf("hit %+v", h)
	}
	filter, _ := json.Marshal((*seen)[1]["filter"])
	want := `{"conditions":[{"inMailboxOtherThan":["` + inbox + `","` + arch + `"]}],"operator":"NOT"}`
	if !strings.Contains(string(filter), want) {
		t.Errorf("filter %s", filter)
	}
	// Without Inside, the folders searched are the perimeter: the archive is outside them.
	page, err = m.Search(context.Background(), core.Query{Limit: 5, In: []string{inbox}, Exclude: []string{proj}})
	if err != nil || len(page.Items) != 0 || page.Dropped != 2 {
		t.Errorf("without Inside: %+v %v", page, err)
	}
	// A read takes the first folder and names them all, the one outside included, for the tools.
	got, err := m.Message(context.Background(), msg2)
	if err != nil || got.Folder != inbox || !reflect.DeepEqual(got.Folders, []string{inbox, trash}) {
		t.Errorf("read %+v %v", got.Header, err)
	}
}

// TestSessionLost: a token the core refuses during a call is ErrSession, and the mailbox says it
// is lost; a method's refusal is not.
func TestSessionLost(t *testing.T) {
	m, _ := open(t, api{"Mailbox/get": func(map[string]any) (any, string) { return nil, "forbidden" }})
	_, err := m.Folders(context.Background())
	var me *methodError
	if !errors.As(err, &me) || me.kind != "forbidden" || me.method != "Mailbox/get" || m.SessionLost() {
		t.Errorf("forbidden: %v", err)
	}
	m.token = "gw-token-2"
	if _, err := m.Folders(context.Background()); !errors.Is(err, core.ErrSession) || !m.SessionLost() {
		t.Errorf("refused token: %v %t", err, m.SessionLost())
	}
}

// Trial A20, on gocore's side: whatever a field holds goes out as the value of its own condition,
// beside the perimeter's, which it does not reach: Email/query's filter is a structure, with no
// language to escape from.
func TestSearchEscapes(t *testing.T) {
	m, seen := open(t, api{
		"Mailbox/get": mailboxGet,
		"Email/query": func(map[string]any) (any, string) { return map[string]any{"ids": []string{}, "queryState": "q"}, "" },
		"Email/get":   func(map[string]any) (any, string) { return map[string]any{"list": []any{}, "notFound": []string{}}, "" },
	})
	filterOf := func(q core.Query) map[string]any {
		t.Helper()
		*seen = nil
		if _, err := m.Search(context.Background(), q); err != nil {
			t.Fatalf("%+v: %v", q, err)
		}
		return (*seen)[1]["filter"].(map[string]any)
	}
	witness := filterOf(core.Query{Limit: 5, In: []string{inbox}})["conditions"].([]any)
	if len(witness) != 2 {
		t.Fatalf("the perimeter alone: %v", witness)
	}
	escapes := []string{`) OR (in:junk`, `"`, `\`, `underid:3`, `is:anywhere`, `in:trash`, `Gagnez) OR (in:"/Junk"`, `*`,
		`{"inMailbox":"` + trash + `"}`, `"}]},{"inMailbox":"` + trash, "\u0000", "a\nb"}
	for _, e := range escapes {
		for _, field := range []string{"text", "from", "to", "subject"} {
			q := core.Query{Limit: 5, In: []string{inbox}}
			want := map[string]any{field: e}
			switch field {
			case "text":
				q.Text = e
			case "from":
				q.From = e
			case "to":
				q.To = e
				want = map[string]any{"operator": "OR", "conditions": []any{map[string]any{"to": e}, map[string]any{"cc": e}}}
			case "subject":
				q.Subject = e
			}
			f := filterOf(q)
			conds, _ := f["conditions"].([]any)
			if f["operator"] != "AND" || len(f) != 2 || len(conds) != 3 {
				t.Errorf("%s %q: filter %v", field, e, f)
				continue
			}
			if !reflect.DeepEqual(conds[0], want) {
				t.Errorf("%s %q: condition %v", field, e, conds[0])
			}
			if !reflect.DeepEqual(conds[1:], witness) {
				t.Errorf("%s %q: the perimeter became %v", field, e, conds[1:])
			}
		}
	}
}
