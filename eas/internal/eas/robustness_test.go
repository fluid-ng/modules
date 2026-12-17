// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fluid-ng/modules/front/internal/eas/wbxml"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func memoryServer(t testing.TB) *Server {
	t.Helper()
	store, err := NewStateStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	src := NewMemory()
	src.Add("2", "Claire", "claire@example.org", "Objet", "texte")
	srv := NewServer(src, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv.MinHeartbeat, srv.MaxHeartbeat = 1, 1
	return srv
}

func post(srv *Server, cmd string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, Path+"?Cmd="+url.QueryEscape(cmd)+"&DeviceId=TEL&DeviceType=iPhone", bytes.NewReader(body))
	req.SetBasicAuth("camille@example.org", "secret")
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req.WithContext(context.Background()))
	return w
}

// A body of nested tags would overflow the stack: in Go, that kills the process. The depth guard
// rejects it with 400. The body stays under the WBXML size cap, so it reaches the parser.
func TestDeepNesting(t *testing.T) {
	srv := memoryServer(t)
	body := append([]byte{0x03, 0x01, 0x6A, 0x00}, bytes.Repeat([]byte{0x45}, 100<<10)...)
	if w := post(srv, "Sync", body); w.Code != http.StatusBadRequest {
		t.Fatalf("HTTP %d", w.Code)
	}
}

// A non-MIME command over the small WBXML cap is refused with 413, well before the 64 MB a raw
// message is allowed. (Witness: on 9186e2e every command may be 64 MB.)
func TestWBXMLSizeCap(t *testing.T) {
	srv := memoryServer(t)
	body := append([]byte{0x03, 0x01, 0x6A, 0x00}, bytes.Repeat([]byte{0x0C}, 9<<20)...)
	if w := post(srv, "Sync", body); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("HTTP %d, want 413", w.Code)
	}
}

func FuzzRequest(f *testing.F) {
	reg := wbxml.DefaultRegistry()
	p, h, m, c := wbxml.PageAirSync, wbxml.PageFolderHierarchy, wbxml.PageItemOperations, wbxml.PageComposeMail
	seeds := map[string]*wbxml.Element{
		"FolderSync":        wbxml.E(h, "FolderSync", e(h, "SyncKey", "0")),
		"FolderCreate":      wbxml.E(h, "FolderCreate", e(h, "SyncKey", "1"), e(h, "ParentId", "0"), e(h, "DisplayName", "X"), e(h, "Type", "12")),
		"Sync":              syncCollection("2", "1", e(p, "WindowSize", "5"), wbxml.E(p, "Commands", wbxml.E(p, "Change", e(p, "ServerId", "101")), wbxml.E(p, "Fetch", e(p, "ServerId", "101")))),
		"Ping":              wbxml.E(wbxml.PagePing, "Ping", e(wbxml.PagePing, "HeartbeatInterval", "1"), wbxml.E(wbxml.PagePing, "Folders", wbxml.E(wbxml.PagePing, "Folder", e(wbxml.PagePing, "Id", "2")))),
		"ItemOperations":    wbxml.E(m, "ItemOperations", wbxml.E(m, "Fetch", e(m, "Store", "Mailbox"), e(wbxml.PageAirSyncBase, "FileReference", "101/2"), wbxml.E(m, "Options", e(m, "Range", "0-1")))),
		"SmartReply":        wbxml.E(c, "SmartReply", wbxml.E(c, "Source", e(c, "ItemId", "101")), wbxml.E(c, "Mime", wbxml.Opaque("a: b\r\n\r\nc"))),
		"Search":            mailboxSearch("objet", "2", "0-9"),
		"Settings":          wbxml.E(wbxml.PageSettings, "Settings", wbxml.E(wbxml.PageSettings, "Oof", wbxml.E(wbxml.PageSettings, "Get"))),
		"MoveItems":         wbxml.E(wbxml.PageMove, "MoveItems", wbxml.E(wbxml.PageMove, "Move", e(wbxml.PageMove, "SrcMsgId", "101"))),
		"ResolveRecipients": wbxml.E(wbxml.PageResolveRecipients, "ResolveRecipients", e(wbxml.PageResolveRecipients, "To", "c")),
		"GetItemEstimate":   wbxml.E(wbxml.PageGetItemEstimate, "GetItemEstimate", wbxml.E(wbxml.PageGetItemEstimate, "Collection", e(p, "CollectionId", "2"), e(p, "SyncKey", "1"))),
	}
	for cmd, r := range seeds {
		b, err := wbxml.Marshal(&wbxml.Document{Root: r}, reg)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(cmd, b)
	}
	f.Fuzz(func(t *testing.T, cmd string, body []byte) {
		srv := memoryServer(t)
		post(srv, "FolderSync", mustMarshal(t, reg, wbxml.E(h, "FolderSync", e(h, "SyncKey", "0"))))
		post(srv, "Sync", mustMarshal(t, reg, syncCollection("2", "0")))
		post(srv, "Sync", mustMarshal(t, reg, syncCollection("2", "1")))
		post(srv, cmd, body)
	})
}

func mustMarshal(t *testing.T, reg *wbxml.Registry, r *wbxml.Element) []byte {
	t.Helper()
	b, err := wbxml.Marshal(&wbxml.Document{Root: r}, reg)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// countingLogins counts the logins that reach the source.
type countingLogins struct {
	*Memory
	logins atomic.Int32
}

func (c *countingLogins) Login(ctx context.Context, account, password string) (string, error) {
	c.logins.Add(1)
	return c.Memory.Login(ctx, account, password)
}

func TestAccountsLimitAccess(t *testing.T) {
	src := &countingLogins{Memory: NewMemory()}
	store, err := NewStateStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(src, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv.Accounts = map[string]bool{"camille@example.org": true}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	status := func(account string) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodOptions, ts.URL+Path, nil)
		req.SetBasicAuth(account, "secret")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if got := status("claire@example.org"); got != http.StatusUnauthorized {
		t.Errorf("other account: %d", got)
	}
	if n := src.logins.Load(); n != 0 {
		t.Errorf("%d logins reached the source", n)
	}
	for _, account := range []string{"camille@example.org", "Camille@Example.org", `EXAMPLE\camille@example.org`} {
		if got := status(account); got != http.StatusOK {
			t.Errorf("%s: %d", account, got)
		}
	}
}

// A raw message/rfc822 request carries its options in the URL.
func TestRawSendHonoursSaveInSent(t *testing.T) {
	a, src, _ := bench(t)
	send := func(query string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, a.url+"?Cmd=SendMail&User=camille&DeviceId=TEL1&DeviceType=iPhone"+query,
			strings.NewReader("To: toi@example.org\r\nSubject: essai\r\n\r\ncorps\r\n"))
		req.SetBasicAuth("camille@example.org", "secret")
		req.Header.Set("MS-ASProtocolVersion", "14.0")
		req.Header.Set("Content-Type", "message/rfc822")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d", query, res.StatusCode)
		}
	}
	send("&SaveInSent=F")
	send("&SaveInSent=T")
	send("")
	if want := []bool{false, true, true}; !slices.Equal(src.SentCopies, want) {
		t.Fatalf("sent copies: %v, want %v", src.SentCopies, want)
	}
}

func TestRequestLog(t *testing.T) {
	var out bytes.Buffer
	store, err := NewStateStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(NewServer(NewMemory(), store, slog.New(slog.NewTextHandler(&out, nil))))
	t.Cleanup(ts.Close)
	req, _ := http.NewRequest(http.MethodPost, ts.URL+Path+"?Cmd=Nope&DeviceId=TEL1&DeviceType=iPhone&User=camille", nil)
	req.SetBasicAuth("camille@example.org", "secret-du-test")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	ts.Close()
	line := out.String()
	for _, want := range []string{"command=Nope", "device=TEL1", "http=501", "account=" + shortHash("camille@example.org")} {
		if !strings.Contains(line, want) {
			t.Errorf("no %q in %q", want, line)
		}
	}
	if strings.Contains(line, "secret-du-test") {
		t.Errorf("password in the log: %q", line)
	}
	if strings.Contains(line, "camille@example.org") {
		t.Errorf("address in the log: %q", line)
	}
}

// seenAddress notes the client address each login carries.
type seenAddress struct {
	*Memory
	seen chan string
}

func (s *seenAddress) Login(ctx context.Context, account, password string) (string, error) {
	s.seen <- mail.ClientIP(ctx)
	return s.Memory.Login(ctx, account, password)
}

// Behind nginx, Zimbra must see the device: otherwise one stale password counts against everyone.
func TestClientAddressBehindProxy(t *testing.T) {
	cases := []struct{ name, proxies, forwarded, want string }{
		{"declared proxy", "127.0.0.1", "203.0.113.9", "203.0.113.9"},
		{"what the device wrote stays out", "127.0.0.1", "1.2.3.4, 203.0.113.9", "203.0.113.9"},
		{"undeclared proxy: the header is the client's own word", "", "203.0.113.9", ""},
		{"no header: loopback stays out", "127.0.0.1", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := &seenAddress{Memory: NewMemory(), seen: make(chan string, 1)}
			store, err := NewStateStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			srv := NewServer(src, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if err := srv.TrustProxies(c.proxies); err != nil {
				t.Fatal(err)
			}
			ts := httptest.NewServer(srv)
			t.Cleanup(ts.Close)
			req, _ := http.NewRequest(http.MethodOptions, ts.URL+Path, nil)
			req.SetBasicAuth("camille@example.org", "secret")
			if c.forwarded != "" {
				req.Header.Set("X-Forwarded-For", c.forwarded)
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if got := <-src.seen; got != c.want {
				t.Errorf("address: %q", got)
			}
		})
	}
}

// An account without the attribute gets the same 401 as a wrong password, so the response is no
// oracle; a device that insists does not reach the server again until the answer expires.
func TestAccountNotEnabled(t *testing.T) {
	src := &countingLogins{Memory: NewMemory()}
	src.MobileSyncOff = true
	store, err := NewStateStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(NewServer(src, store, slog.New(slog.NewTextHandler(io.Discard, nil))))
	t.Cleanup(ts.Close)
	for range 3 {
		req, _ := http.NewRequest(http.MethodOptions, ts.URL+Path, nil)
		req.SetBasicAuth("camille@example.org", "secret")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status: %d", res.StatusCode)
		}
	}
	if n := src.logins.Load(); n != 1 {
		t.Errorf("%d logins", n)
	}
}

// A single request must not fan out to Zimbra without limit. A Sync naming more collections than
// the per-request cap is refused with 400. (Witness: on 9186e2e there is no cap.)
func TestSyncCollectionCap(t *testing.T) {
	srv := memoryServer(t)
	p := wbxml.PageAirSync
	var cols []wbxml.Node
	for i := range maxCollections + 1 {
		cols = append(cols, wbxml.E(p, "Collection", e(p, "SyncKey", "1"), e(p, "CollectionId", strconv.Itoa(i))))
	}
	body := mustMarshal(t, wbxml.DefaultRegistry(), wbxml.E(p, "Sync", wbxml.E(p, "Collections", cols...)))
	if w := post(srv, "Sync", body); w.Code != http.StatusBadRequest {
		t.Fatalf("HTTP %d, want 400", w.Code)
	}
}
