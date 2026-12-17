// SPDX-License-Identifier: AGPL-3.0-or-later

package httpsec

import (
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var rules = Rules{Pair: Rule{5, 15 * time.Minute}, Address: Rule{20, 15 * time.Minute}, Account: Rule{50, time.Hour}}

func clocked(maxEntries int) (*LoginLimiter, *time.Time) {
	now := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	return NewLoginLimiter(rules, maxEntries, func() time.Time { return now }), &now
}

func ip(s string) netip.Addr { return netip.MustParseAddr(s) }

// source is the i-th of many clients, each in its own /48.
func source(i int) netip.Addr {
	return ip(fmt.Sprintf("2001:%x:%x::1", 0xdb8+i>>16, i&0xffff))
}

func TestLoginLimitPerPair(t *testing.T) {
	l, now := clocked(1000)
	a, b := ip("198.51.100.1"), ip("198.51.100.2")
	for i := 0; i < rules.Pair.Limit; i++ {
		if wait := l.Reserve(a, "Alice@Exemple.fr"); wait != 0 {
			t.Fatalf("attempt %d refused", i+1)
		}
	}
	if wait := l.Reserve(a, " alice@exemple.fr "); wait <= 0 || wait > rules.Pair.Window {
		t.Errorf("past the limit, however the address is written: %v", wait)
	}
	if l.Reserve(a, "bob@exemple.fr") != 0 {
		t.Error("another account from the same address must pass")
	}
	if l.Reserve(b, "alice@exemple.fr") != 0 {
		t.Error("the same account elsewhere must pass: a stranger cannot lock a user out")
	}
	*now = now.Add(rules.Pair.Window)
	if l.Reserve(a, "alice@exemple.fr") != 0 {
		t.Error("the limit must end with its window")
	}
	// A new window, the same limit.
	for i := 1; i < rules.Pair.Limit; i++ {
		l.Reserve(a, "alice@exemple.fr")
	}
	if l.Reserve(a, "alice@exemple.fr") == 0 {
		t.Error("the next window must count from zero, and stop at the limit again")
	}
}

func TestLoginLimitPerAddressAndPerAccount(t *testing.T) {
	l, _ := clocked(1000)
	a := ip("198.51.100.1")
	for i := 0; i < rules.Address.Limit; i++ {
		if l.Reserve(a, fmt.Sprintf("u%d@exemple.fr", i)) != 0 {
			t.Fatalf("address: attempt %d refused", i+1)
		}
	}
	if l.Reserve(a, "autre@exemple.fr") == 0 {
		t.Error("guessing across accounts from one address must stop")
	}
	l, _ = clocked(1000)
	for i := 0; i < rules.Account.Limit; i++ {
		if l.Reserve(ip(fmt.Sprintf("198.51.%d.%d", i/250, i%250+1)), "alice@exemple.fr") != 0 {
			t.Fatalf("account: attempt %d refused", i+1)
		}
	}
	if l.Reserve(ip("203.0.113.1"), "alice@exemple.fr") == 0 {
		t.Error("guessing one account from many addresses must stop")
	}
}

func TestSuccessForgetsThePairNotTheAddress(t *testing.T) {
	l, _ := clocked(1000)
	a := ip("198.51.100.1")
	for i := 0; i < rules.Pair.Limit; i++ {
		l.Reserve(a, "alice@exemple.fr")
	}
	l.Succeeded(a, "alice@exemple.fr")
	if l.Reserve(a, "alice@exemple.fr") != 0 {
		t.Error("after a success, mistakes are forgotten")
	}
	if n := l.counts["address\x00"+AddressKey(a, 48)].attempts; n != rules.Pair.Limit {
		t.Errorf("the address must keep its count: a valid account cannot wipe it (%d)", n)
	}
}

func TestReleasedAttemptsDoNotCount(t *testing.T) {
	l, _ := clocked(1000)
	a := ip("198.51.100.1")
	for i := 0; i < 3*rules.Pair.Limit; i++ {
		if l.Reserve(a, "alice@exemple.fr") != 0 {
			t.Fatalf("attempt %d refused while the server was down", i+1)
		}
		l.Release(a, "alice@exemple.fr")
	}
}

func TestParallelAttemptsCannotSlipThrough(t *testing.T) {
	l, _ := clocked(1000)
	var passed atomic.Int32
	var wg sync.WaitGroup
	for range 200 {
		wg.Go(func() {
			if l.Reserve(ip("198.51.100.1"), "alice@exemple.fr") == 0 {
				passed.Add(1)
			}
		})
	}
	wg.Wait()
	if int(passed.Load()) != rules.Pair.Limit {
		t.Errorf("%d passed", passed.Load())
	}
}

// IPv6: the pair counts per /64, the address rule per /48; IPv4 and IPv4 written in IPv6 are one.
func TestAddressKeys(t *testing.T) {
	l, _ := clocked(1000)
	for i := 0; i < rules.Pair.Limit; i++ {
		l.Reserve(ip(fmt.Sprintf("2001:db8:1:2::%x", i+1)), "alice@exemple.fr")
	}
	if l.Reserve(ip("2001:db8:1:2::ffff"), "alice@exemple.fr") == 0 {
		t.Error("one machine holds its whole /64")
	}
	if l.Reserve(ip("2001:db8:1:3::1"), "alice@exemple.fr") != 0 {
		t.Error("another network is another client")
	}
	a, b := l.keys(ip("2001:db8:1:2::5"), "x"), l.keys(ip("2001:db8:1:ff::5"), "x")
	if a[0].key == b[0].key || a[1].key != b[1].key || a[1].key != "address\x002001:db8:1::/48" {
		t.Errorf("/64 et /48 : %q %q, %q %q", a[0].key, b[0].key, a[1].key, b[1].key)
	}
	v4, mapped, other := l.keys(ip("192.0.2.1"), "x"), l.keys(ip("::ffff:192.0.2.1"), "x"), l.keys(ip("::ffff:192.0.2.2"), "x")
	if v4 != mapped || mapped[1].key == other[1].key {
		t.Errorf("IPv4 : %q, %q, %q", v4[1].key, mapped[1].key, other[1].key)
	}
}

// blockPair brings a pair to its limit.
func blockPair(t *testing.T, l *LoginLimiter, a netip.Addr, account string) {
	t.Helper()
	for range rules.Pair.Limit {
		l.Reserve(a, account)
	}
	if l.Reserve(a, account) == 0 {
		t.Fatal("la limite du couple ne tient pas")
	}
}

// The witness: a table that overflows with running counts used to start over, and gave a blocked
// pair its attempts back. Now the counts that hold someone back stay, however many come after.
func TestOverflowKeepsBlockedCounts(t *testing.T) {
	const size = 3000
	l, _ := clocked(size)
	blocked := ip("192.0.2.10")
	blockPair(t, l, blocked, "alice@exemple.fr")
	for i := range 3 * size {
		if w := l.Reserve(source(i), fmt.Sprintf("u%d@exemple.fr", i)); w != 0 {
			t.Fatalf("un nouveau venu refusé faute de place : %v", w)
		}
	}
	if n := l.Len(); n > size {
		t.Errorf("%d comptes pour %d places", n, size)
	}
	if l.Reserve(blocked, "alice@exemple.fr") == 0 {
		t.Error("débordement : le couple bloqué a retrouvé ses essais")
	}
}

// Among the counts that refuse nobody, the one touched longest ago goes first: a count in use stays.
func TestOverflowDropsTheLeastRecentlyUsed(t *testing.T) {
	const size = 300
	l, _ := clocked(size)
	busy, idle := ip("192.0.2.20"), ip("192.0.2.30")
	l.Reserve(idle, "idle@exemple.fr")
	l.Reserve(busy, "busy@exemple.fr")
	for i := range 2 * size {
		l.Reserve(source(i), fmt.Sprintf("u%d@exemple.fr", i))
		if i%50 == 0 {
			l.Reserve(busy, "busy@exemple.fr") // in use: touched as the others come
		}
	}
	pair := func(a netip.Addr, account string) *count { return l.counts[l.keys(a, account)[0].key] }
	if c := pair(busy, "busy@exemple.fr"); c == nil || c.attempts < 2 {
		t.Errorf("le compte en usage a été retiré : %+v", c)
	}
	if pair(idle, "idle@exemple.fr") != nil {
		t.Error("le compte le plus ancien devait partir le premier")
	}
}

// Counts that have ended go before any that runs; with nothing else left, the oldest blocked one.
func TestOverflowDropsEndedThenOldestBlocked(t *testing.T) {
	l, now := clocked(6)
	first, second := ip("192.0.2.40"), ip("192.0.2.41")
	blockPair(t, l, first, "a@exemple.fr")
	*now = now.Add(time.Minute)
	blockPair(t, l, second, "b@exemple.fr")
	// Six counts, the two pairs blocked; the second's address and account will end first.
	for _, c := range l.counts {
		if !strings.HasPrefix(c.key, "pair\x00") {
			c.ends = now.Add(time.Second)
		}
	}
	*now = now.Add(2 * time.Second)
	l.nextPurge = time.Time{}
	l.Reserve(ip("192.0.2.42"), "c@exemple.fr")
	if l.Reserve(first, "a@exemple.fr") == 0 || l.Reserve(second, "b@exemple.fr") == 0 {
		t.Fatal("les comptes échus devaient partir avant les couples bloqués")
	}
	// Full of blocked pairs and new counts: the pair blocked first goes, not the other.
	for i := range 3 {
		blockPair(t, l, ip(fmt.Sprintf("192.0.2.%d", 50+i)), "c@exemple.fr")
	}
	if l.counts[l.keys(first, "a@exemple.fr")[0].key] != nil || l.counts[l.keys(second, "b@exemple.fr")[0].key] == nil {
		t.Error("le plus ancien des couples bloqués devait partir avant l'autre")
	}
}

// A blocked source that keeps trying stays the most recent of the blocked: when one must go, it is
// the one that stopped.
func TestBlockedSourceThatInsistsStays(t *testing.T) {
	l, _ := clocked(9)
	insists, stopped := ip("192.0.2.70"), ip("192.0.2.71")
	blockPair(t, l, insists, "a@exemple.fr")
	blockPair(t, l, stopped, "b@exemple.fr")
	l.Reserve(insists, "a@exemple.fr") // refused, and touched
	// Six more blocked pairs: the table must give up one of the blocked ones.
	for i := range 6 {
		blockPair(t, l, ip(fmt.Sprintf("192.0.2.%d", 80+i)), "c@exemple.fr")
	}
	if l.counts[l.keys(insists, "a@exemple.fr")[0].key] == nil || l.counts[l.keys(stopped, "b@exemple.fr")[0].key] != nil {
		t.Error("le couple qui insiste devait rester, celui qui s'est arrêté partir")
	}
}

// A blocked count whose window has ended goes before a running one, even one that blocks nobody.
func TestEndedBlockedCountGoesBeforeARunningOne(t *testing.T) {
	l, now := clocked(6)
	ended, running := ip("192.0.2.90"), ip("192.0.2.91")
	blockPair(t, l, ended, "a@exemple.fr")
	l.Reserve(running, "b@exemple.fr")
	l.Reserve(running, "b@exemple.fr")
	*now = now.Add(time.Minute)
	l.counts[l.keys(ended, "a@exemple.fr")[0].key].ends = now.Add(-time.Second)
	l.nextPurge = time.Time{}
	l.Reserve(ip("192.0.2.92"), "a@exemple.fr")
	if c := l.counts[l.keys(running, "b@exemple.fr")[0].key]; c == nil || c.attempts != 2 {
		t.Errorf("un compte en cours est parti avant un compte échu : %+v", c)
	}
}

// A count given back below its limit refuses nobody again: it can go like the others.
func TestReleasedCountIsFreeAgain(t *testing.T) {
	l, _ := clocked(1000)
	a := ip("192.0.2.60")
	blockPair(t, l, a, "a@exemple.fr")
	c := l.counts[l.keys(a, "a@exemple.fr")[0].key]
	if !c.full {
		t.Fatal("un couple à sa limite est parmi les bloqués")
	}
	l.Release(a, "a@exemple.fr")
	if c.full {
		t.Error("rendu sous sa limite, il ne bloque plus personne")
	}
}

func TestMemoryIsBounded(t *testing.T) {
	l, _ := clocked(500)
	for i := range 5000 {
		l.Reserve(source(i), fmt.Sprintf("u%d", i))
	}
	if l.Len() > 500 || l.free.Len()+l.full.Len() != l.Len() {
		t.Errorf("%d comptes, listes %d et %d", l.Len(), l.free.Len(), l.full.Len())
	}
	l.Reserve(ip("198.51.100.3"), strings.Repeat("a", 16<<10))
	for key := range l.counts {
		if len(key) > maxAccountKey+128 {
			t.Fatalf("a %d byte key", len(key))
		}
	}
}
