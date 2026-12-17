package web

import (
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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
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

func clockedLimiter() (*loginLimiter, *time.Time) {
	now := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	return newLoginLimiter(func() time.Time { return now }), &now
}

func ip(s string) netip.Addr { return netip.MustParseAddr(s) }

func TestLoginLimitPerPair(t *testing.T) {
	l, now := clockedLimiter()
	a, b := ip("198.51.100.1"), ip("198.51.100.2")
	for i := 0; i < pairRule.limit; i++ {
		if wait := l.reserve(a, "Alice@Exemple.fr"); wait != 0 {
			t.Fatalf("attempt %d refused", i+1)
		}
	}
	if wait := l.reserve(a, " alice@exemple.fr "); wait <= 0 || wait > pairRule.window {
		t.Errorf("past the limit, however the address is written: %v", wait)
	}
	if l.reserve(a, "bob@exemple.fr") != 0 {
		t.Error("another account from the same address must pass")
	}
	if l.reserve(b, "alice@exemple.fr") != 0 {
		t.Error("the same account elsewhere must pass: a stranger cannot lock a user out")
	}
	*now = now.Add(pairRule.window)
	if l.reserve(a, "alice@exemple.fr") != 0 {
		t.Error("the limit must end with its window")
	}
}

func TestLoginLimitPerAddressAndPerAccount(t *testing.T) {
	l, _ := clockedLimiter()
	a := ip("198.51.100.1")
	for i := 0; i < addressRule.limit; i++ {
		if l.reserve(a, fmt.Sprintf("u%d@exemple.fr", i)) != 0 {
			t.Fatalf("address: attempt %d refused", i+1)
		}
	}
	if l.reserve(a, "autre@exemple.fr") == 0 {
		t.Error("guessing across accounts from one address must stop")
	}
	l, _ = clockedLimiter()
	for i := 0; i < accountRule.limit; i++ {
		if l.reserve(ip(fmt.Sprintf("198.51.%d.%d", i/250, i%250+1)), "alice@exemple.fr") != 0 {
			t.Fatalf("account: attempt %d refused", i+1)
		}
	}
	if l.reserve(ip("203.0.113.1"), "alice@exemple.fr") == 0 {
		t.Error("guessing one account from many addresses must stop")
	}
}

func TestSuccessForgetsThePairNotTheAddress(t *testing.T) {
	l, _ := clockedLimiter()
	a := ip("198.51.100.1")
	for i := 0; i < pairRule.limit; i++ {
		l.reserve(a, "alice@exemple.fr")
	}
	l.succeeded(a, "alice@exemple.fr")
	if l.reserve(a, "alice@exemple.fr") != 0 {
		t.Error("after a success, mistakes are forgotten")
	}
	count := l.counts["address\x00"+addressKey(a)].attempts
	if count != pairRule.limit {
		t.Errorf("the address must keep its count: a valid account cannot wipe it (%d)", count)
	}
}

func TestReleasedAttemptsDoNotCount(t *testing.T) {
	l, _ := clockedLimiter()
	a := ip("198.51.100.1")
	for i := 0; i < 3*pairRule.limit; i++ {
		if l.reserve(a, "alice@exemple.fr") != 0 {
			t.Fatalf("attempt %d refused while the server was down", i+1)
		}
		l.release(a, "alice@exemple.fr")
	}
}

func TestParallelAttemptsCannotSlipThrough(t *testing.T) {
	l, _ := clockedLimiter()
	var passed atomic.Int32
	var wg sync.WaitGroup
	for range 200 {
		wg.Go(func() {
			if l.reserve(ip("198.51.100.1"), "alice@exemple.fr") == 0 {
				passed.Add(1)
			}
		})
	}
	wg.Wait()
	if int(passed.Load()) != pairRule.limit {
		t.Errorf("%d passed", passed.Load())
	}
}

func TestIPv6CountsByNetwork(t *testing.T) {
	l, _ := clockedLimiter()
	for i := 0; i < pairRule.limit; i++ {
		l.reserve(ip(fmt.Sprintf("2001:db8:1:2::%x", i+1)), "alice@exemple.fr")
	}
	if l.reserve(ip("2001:db8:1:2::ffff"), "alice@exemple.fr") == 0 {
		t.Error("one machine holds its whole /64")
	}
	if l.reserve(ip("2001:db8:1:3::1"), "alice@exemple.fr") != 0 {
		t.Error("another network is another client")
	}
}

func TestLimiterMemoryIsBounded(t *testing.T) {
	l, _ := clockedLimiter()
	for i := 0; i < maxLoginEntries; i++ {
		l.reserve(ip("198.51.100.1"), fmt.Sprintf("u%d", i))
		if i%1000 == 0 {
			clear(l.counts) // keeps the address rule from stopping the fill
		}
	}
	for i := 0; i < maxLoginEntries; i++ {
		l.counts[fmt.Sprintf("x%d", i)] = &loginCount{attempts: 1, ends: l.now().Add(time.Hour)}
	}
	l.reserve(ip("198.51.100.2"), "alice@exemple.fr")
	if len(l.counts) > maxLoginEntries {
		t.Errorf("%d entries", len(l.counts))
	}
	long := strings.Repeat("a", 16<<10)
	l.reserve(ip("198.51.100.3"), long)
	for key := range l.counts {
		if len(key) > maxAccountKey+128 {
			t.Fatalf("a %d byte key", len(key))
		}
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
	for range pairRule.limit {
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
	if int(st.calls.Load()) != pairRule.limit {
		t.Errorf("Zimbra asked %d times", st.calls.Load())
	}
}

func TestLoginFailureOfTheServerIsNotHeldAgainstAnyone(t *testing.T) {
	st := &countingLogin{withSession: &withSession{Store: demo.New(time.Now())}, err: errors.New("down")}
	h := testServer(t, st, "").Handler()
	csrf := map[string]string{cookieCSRF: tokenCSRFTest}
	for range 3 * pairRule.limit {
		if res, _ := submit(t, h, http.MethodPost, "/ng/connexion", csrf, loginForm("x"), nil); res.StatusCode != http.StatusBadGateway {
			t.Fatalf("%d", res.StatusCode)
		}
	}
}
