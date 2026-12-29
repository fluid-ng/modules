// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/httpsec"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func testServer(t *testing.T, store mail.Store, proxies string) *Server {
	t.Helper()
	s, err := New(store, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.TrustProxies(proxies); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestClientAddr(t *testing.T) {
	const client = "203.0.113.9"
	cases := []struct {
		name, proxies, peer, forwarded, want string
	}{
		{"no proxy declared: the header is the client's own word", "", "192.0.2.1:5", client, "192.0.2.1"},
		{"a stranger cannot claim to be a proxy", "10.0.0.0/8", "192.0.2.1:5", client, "192.0.2.1"},
		{"a declared proxy names the client", "10.0.0.0/8", "10.0.0.1:5", client, client},
		{"what the client wrote stands to the left", "10.0.0.0/8", "10.0.0.1:5", "6.6.6.6, " + client, client},
		{"each proxy is walked past", "10.0.0.0/8", "10.0.0.1:5", client + ", 10.0.0.2", client},
		{"garbage to the left does not matter", "10.0.0.0/8", "10.0.0.1:5", "x, " + client, client},
		{"garbage from the proxy stops the walk", "10.0.0.0/8", "10.0.0.1:5", "x", "10.0.0.1"},
		{"no header: the proxy itself", "10.0.0.0/8", "10.0.0.1:5", "", "10.0.0.1"},
		{"mapped IPv4", "10.0.0.1", "[::ffff:10.0.0.1]:5", client, client},
		{"IPv6 proxy", "2001:db8::/32", "[2001:db8::1]:5", "2001:db8:1::1, 2001:db9::7", "2001:db9::7"},
		{"a local socket declared: nginx names the client", "unix", "@", client, client},
		{"a local socket, unnamed peer", "unix", "", "6.6.6.6, " + client, client},
		{"a local socket and proxies", "unix, 10.0.0.0/8", "@", client + ", 10.0.0.2", client},
		{"a local socket not declared: no address", "10.0.0.0/8", "@", client, "invalid IP"},
		{"a local socket, no header: no address", "unix", "@", "", "invalid IP"},
		{"unix does not trust strangers over TCP", "unix", "192.0.2.1:5", client, "192.0.2.1"},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = c.peer
		if c.forwarded != "" {
			r.Header.Set("X-Forwarded-For", c.forwarded)
		}
		if got := testServer(t, demo.New(time.Now()), c.proxies).clientAddr(r).String(); got != c.want {
			t.Errorf("%s: %s", c.name, got)
		}
	}
}

func TestTrustProxiesRefusesNonsense(t *testing.T) {
	s := testServer(t, demo.New(time.Now()), "")
	if err := s.TrustProxies("10.0.0.1, partout"); err == nil {
		t.Error("an unreadable proxy must stop the server, not be left out")
	}
}

// Each call says the whole list: « unix » given once does not stay.
func TestTrustProxiesResets(t *testing.T) {
	s := testServer(t, demo.New(time.Now()), "unix, 10.0.0.1")
	if err := s.TrustProxies("192.0.2.1"); err != nil {
		t.Fatal(err)
	}
	if s.trustUnix || s.isProxy(netip.MustParseAddr("10.0.0.1")) || !s.isProxy(netip.MustParseAddr("192.0.2.1")) {
		t.Errorf("unix %v, proxys %v", s.trustUnix, s.proxies)
	}
}

// A loopback address is not passed on: a front on the same machine must not claim it.
func TestLoopbackIsNotPassedOn(t *testing.T) {
	s := testServer(t, demo.New(time.Now()), "")
	for peer, want := range map[string]string{"127.0.0.1:5": "", "[::1]:5": "", "198.51.100.7:5": "198.51.100.7"} {
		var got string
		h := s.withClient(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = mail.ClientIP(r.Context()) }))
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = peer
		h.ServeHTTP(httptest.NewRecorder(), r)
		if got != want {
			t.Errorf("%s: %q", peer, got)
		}
	}
}

// What the source does not offer yet is told, and is not logged as a failure of the mail server.
func TestNotOfferedIsNotAFailure(t *testing.T) {
	var logged bytes.Buffer
	s, err := New(demo.New(time.Now()), "/ng", slog.New(slog.NewTextHandler(&logged, nil)))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/ng/agenda", nil)
	r.Header.Set("Accept-Language", "fr")
	w := httptest.NewRecorder()
	s.failure(w, r, mail.ErrNotOffered)
	if w.Code != http.StatusNotImplemented || !strings.Contains(w.Body.String(), french.T("This is not offered to this account.")) {
		t.Errorf("%d %q", w.Code, w.Body.String())
	}
	if logged.Len() != 0 {
		t.Errorf("logged: %s", logged.String())
	}
}

// A line of search the source refuses is said as such, to the person who typed it: a 400 with the words of the error,
// and no warning as for a failure.
func TestABadSearchIsSaidNotLogged(t *testing.T) {
	var logged bytes.Buffer
	s, err := New(demo.New(time.Now()), "/ng", slog.New(slog.NewTextHandler(&logged, nil)))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/ng/recherche?q=x", nil)
	r.Header.Set("Accept-Language", "fr")
	w := httptest.NewRecorder()
	s.failure(w, r, mail.ErrBadSearch)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), french.T("the search is too long or not understood")) {
		t.Errorf("%d %q", w.Code, w.Body.String())
	}
	if logged.Len() != 0 {
		t.Errorf("logged: %s", logged.String())
	}
}

// The core of Fluid-NG asks for an address on every call: with it, the loopback goes through.
func TestLoopbackIsPassedOnForTheCore(t *testing.T) {
	s := testServer(t, demo.New(time.Now()), "")
	s.KeepLoopback(true)
	var got string
	h := s.withClient(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = mail.ClientIP(r.Context()) }))
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "127.0.0.1:5"
	h.ServeHTTP(httptest.NewRecorder(), r)
	if got != "127.0.0.1" {
		t.Errorf("%q", got)
	}
}

// The front's limiter is bounded, with the front's rules: the table's behaviour is httpsec's.
func TestFrontLimiterRules(t *testing.T) {
	now := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	l := newLoginLimiter(func() time.Time { return now })
	a := netip.MustParseAddr("198.51.100.1")
	if loginRules.Address != (httpsec.Rule{Limit: 20, Window: 15 * time.Minute}) || loginRules.Account != (httpsec.Rule{Limit: 50, Window: time.Hour}) {
		t.Errorf("règles : %+v", loginRules)
	}
	for range 5 {
		if l.Reserve(a, "alice@exemple.fr") != 0 {
			t.Fatal("refusé avant la limite")
		}
	}
	if w := l.Reserve(a, "alice@exemple.fr"); w <= 0 || w > 15*time.Minute {
		t.Errorf("après 5 essais : %v", w)
	}
}

type countingLogin struct {
	*withSession
	calls atomic.Int32
	err   error
}

func (c *countingLogin) Login(ctx context.Context, account, password string, device mail.Device) (string, error) {
	c.calls.Add(1)
	if c.err != nil {
		return "", c.err
	}
	return c.withSession.Login(ctx, account, password, device)
}

func loginForm(password string) url.Values {
	return url.Values{"csrf": {tokenCSRFTest}, "compte": {"camille.bernard@exemple.fr"}, "motdepasse": {password}}
}

func TestLoginStopsAskingZimbra(t *testing.T) {
	st := &countingLogin{withSession: &withSession{Store: demo.New(time.Now())}}
	h := testServer(t, st, "").Handler()
	csrf := map[string]string{cookieCSRF: tokenCSRFTest}
	for range loginRules.Pair.Limit {
		if res, _ := submit(t, h, http.MethodPost, "/ng/connexion", csrf, loginForm("faux"), nil); res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%d", res.StatusCode)
		}
	}
	res, body := submit(t, h, http.MethodPost, "/ng/connexion", csrf, loginForm("bon mot de passe"), nil)
	if res.StatusCode != http.StatusTooManyRequests || res.Header.Get("Retry-After") == "" || !strings.Contains(body, "Trop d") {
		t.Errorf("%d, Retry-After %q", res.StatusCode, res.Header.Get("Retry-After"))
	}
	if cookie(res, cookieSession) != nil {
		t.Error("even the right password waits")
	}
	if int(st.calls.Load()) != loginRules.Pair.Limit {
		t.Errorf("Zimbra asked %d times", st.calls.Load())
	}
}

func TestLoginUnreachedServerIsNotHeldAgainstAnyone(t *testing.T) {
	st := &countingLogin{withSession: &withSession{Store: demo.New(time.Now())}, err: unreached}
	h := testServer(t, st, "").Handler()
	csrf := map[string]string{cookieCSRF: tokenCSRFTest}
	for range 3 * loginRules.Pair.Limit {
		if res, _ := submit(t, h, http.MethodPost, "/ng/connexion", csrf, loginForm("x"), nil); res.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("%d", res.StatusCode)
		}
	}
}

// A line whose error is "not offered" is not written, as the page already says it, unless it is an Error; any other is.
func TestNotOfferedIsLeftOutOfTheLog(t *testing.T) {
	var logged bytes.Buffer
	s, err := New(demo.New(time.Now()), "/ng", slog.New(slog.NewTextHandler(&logged, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.log.Warn("saved searches", "err", mail.ErrNotOffered)
	s.log.With("page", "x").Warn("list order", "err", fmt.Errorf("wrapped: %w", mail.ErrNotOffered))
	if logged.Len() != 0 {
		t.Errorf("logged: %s", logged.String())
	}
	s.log.Error("connected applications: access not removed from the account", "err", mail.ErrNotOffered)
	if !strings.Contains(logged.String(), "access not removed") {
		t.Errorf("a line that says an access stays must stay in the log: %q", logged.String())
	}
	logged.Reset()
	s.log.Warn("saved searches", "err", errors.New("the core fell"))
	if !strings.Contains(logged.String(), "the core fell") {
		t.Errorf("a failure must stay in the log: %q", logged.String())
	}
}
