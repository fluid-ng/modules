// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// varyingRefusal rejects every password and counts the logins that reach it.
type varyingRefusal struct {
	*Memory
	logins atomic.Int32
}

func (s *varyingRefusal) Login(context.Context, string, string) (string, error) {
	s.logins.Add(1)
	return "", mail.ErrCredentials
}

// Guessing an account's password from one address is stopped after pairRule.limit tries, and the
// extra tries never reach the mail server. A different password each time is a fresh pair, so the
// per-pair refusal cache does not hide them: only the limiter does. (Witness: on 9186e2e, which has
// no limiter, every guess reaches the source.)
func TestLimiterStopsGuessing(t *testing.T) {
	src := &varyingRefusal{Memory: NewMemory()}
	store, err := NewStateStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(NewServer(src, store, slog.New(slog.NewTextHandler(io.Discard, nil))))
	t.Cleanup(ts.Close)
	tries := pairRule.limit + 5
	for i := range tries {
		req, _ := http.NewRequest(http.MethodOptions, ts.URL+Path, nil)
		req.SetBasicAuth("camille@example.org", "guess-"+strconv.Itoa(i))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("try %d: HTTP %d, want 401", i, res.StatusCode)
		}
	}
	if n := int(src.logins.Load()); n != pairRule.limit {
		t.Fatalf("%d logins reached the source, want %d", n, pairRule.limit)
	}
}

// A right password is held against nothing: a device behind the same address as a guesser still
// gets in, and its address and account counters are given back.
func TestLimiterReleasesOnSuccess(t *testing.T) {
	l := newLoginLimiter(time.Now)
	addr := netip.MustParseAddr("203.0.113.7")
	for range 100 {
		if wait := l.reserve(addr, "camille@example.org"); wait != 0 {
			t.Fatal("blocked while every attempt succeeds")
		}
		l.succeeded(addr, "camille@example.org")
	}
}

// Wrong attempts across many accounts from one address are stopped by the address rule.
func TestLimiterAddressRule(t *testing.T) {
	l := newLoginLimiter(time.Now)
	addr := netip.MustParseAddr("203.0.113.9")
	blockedAt := 0
	for i := 1; i <= addressRule.limit+1; i++ {
		if wait := l.reserve(addr, "u"+strconv.Itoa(i)+"@example.org"); wait != 0 {
			blockedAt = i
			break
		}
	}
	if blockedAt != addressRule.limit+1 {
		t.Fatalf("blocked at %d, want %d", blockedAt, addressRule.limit+1)
	}
}

// IPv6 is grouped by its /64: an attacker cannot step through a /64 to dodge the address rule.
func TestLimiterIPv6Prefix(t *testing.T) {
	l := newLoginLimiter(time.Now)
	blockedAt := 0
	for i := 0; i <= addressRule.limit; i++ {
		addr := netip.MustParseAddr("2001:db8::" + strconv.FormatInt(int64(i), 16))
		if wait := l.reserve(addr, "camille@example.org"); wait != 0 {
			blockedAt = i
			break
		}
	}
	if blockedAt == 0 {
		t.Fatal("the whole /64 was never blocked")
	}
}

// Overflow evicts, it never clears the table: a flood cannot reset everyone's counter at once (the
// bug fixed from the front's limiter). After far more distinct keys than it holds, the table stays
// at its cap, not near zero.
func TestLimiterOverflowDoesNotClear(t *testing.T) {
	l := newLoginLimiter(time.Now)
	end := time.Now().Add(time.Hour)
	for i := range maxLoginEntries + 500 {
		l.insert("k"+strconv.Itoa(i), &loginCount{attempts: 1, ends: end})
	}
	if n := len(l.counts); n != maxLoginEntries {
		t.Fatalf("table holds %d entries, want it pinned at %d", n, maxLoginEntries)
	}
}

// oneGoodPassword accepts exactly one password and refuses the rest with ErrCredentials, allowing
// mobile sync: the application password is correct and all the guesses are wrong.
type oneGoodPassword struct {
	*Memory
	good string
}

func (s *oneGoodPassword) Login(_ context.Context, account, password string) (string, error) {
	if password != s.good {
		return "", mail.ErrCredentials
	}
	return "token-" + account, nil
}

// TestBrakeHoldsForACorrectPasswordOnASaturatedAddress, end to end, through the HTTP
// handler with X-Forwarded-For honoured as nginx's unix peer would: from ONE address, pairRule.limit
// wrong application passwords, then the CORRECT one from that saturated address, then the correct one
// from a fresh address. The brake must refuse the saturated one (401, without reaching the source)
// and let the fresh one through (200).
func TestBrakeHoldsForACorrectPasswordOnASaturatedAddress(t *testing.T) {
	src := &oneGoodPassword{Memory: NewMemory(), good: "bon-mot-de-passe-app"}
	store, err := NewStateStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(src, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := srv.TrustProxies("127.0.0.0/8"); err != nil { // the httptest peer is 127.0.0.1: trust it so XFF is read
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	const acct = "deux@example.org"
	const flood = "203.0.113.42"
	probe := func(password, xff string) int {
		req, _ := http.NewRequest(http.MethodOptions, ts.URL+Path, nil)
		req.SetBasicAuth(acct, password)
		req.Header.Set("X-Forwarded-For", xff)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}

	for i := range pairRule.limit {
		if st := probe("faux-"+strconv.Itoa(i), flood); st != http.StatusUnauthorized {
			t.Fatalf("wrong password %d: HTTP %d, want 401", i, st)
		}
	}
	if braked := probe(src.good, flood); braked != http.StatusUnauthorized {
		t.Errorf("saturated address: HTTP %d, the brake did not hold (want 401)", braked)
	}
	if fresh := probe(src.good, "203.0.113.200"); fresh != http.StatusOK {
		t.Errorf("fresh address: HTTP %d, want 200", fresh)
	}
}

// TestCacheMustNotBypassASaturatedBrake: the session cache is
// keyed by account+password, address-independent, and open() serves it before reserve(). So a success
// one address cached with the right credentials could let ANOTHER, saturated address in with the same
// password — the brake bypassed. A legitimate device opens the session from one address; a guesser then
// saturates the per-pair budget from a flood address and, on hitting the right password, must still be
// refused, even with the right password: 401.
func TestCacheMustNotBypassASaturatedBrake(t *testing.T) {
	src := &oneGoodPassword{Memory: NewMemory(), good: "bon-mot-de-passe-app"}
	store, err := NewStateStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(src, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := srv.TrustProxies("127.0.0.0/8"); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	const acct = "deux@example.org"
	const legit = "203.0.113.9" // the legitimate device's address
	const flood = "203.0.113.42"
	probe := func(password, xff string) int {
		req, _ := http.NewRequest(http.MethodOptions, ts.URL+Path, nil)
		req.SetBasicAuth(acct, password)
		req.Header.Set("X-Forwarded-For", xff)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}

	if st := probe(src.good, legit); st != http.StatusOK { // the legit device caches the session
		t.Fatalf("legit login: HTTP %d, want 200", st)
	}
	for i := range pairRule.limit { // the guesser saturates the pair from the flood address
		if st := probe("faux-"+strconv.Itoa(i), flood); st != http.StatusUnauthorized {
			t.Fatalf("wrong password %d: HTTP %d, want 401", i, st)
		}
	}
	if st := probe(src.good, flood); st != http.StatusUnauthorized {
		t.Errorf("the right password on the saturated flood address: HTTP %d, the cache bypassed the brake (want 401)", st)
	}
}
