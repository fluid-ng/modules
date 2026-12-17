// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

// A brake on password guessing. ActiveSync is open to the Internet and carries HTTP Basic: without
// it, an address could try the passwords of every account that has no second factor. The front and
// the console have the same brake (internal/web/limiter.go); this one evicts rather than clearing
// the whole table when it overflows, so a flood cannot wipe a victim's counter.

import (
	"net/netip"
	"strings"
	"sync"
	"time"
)

type loginRule struct {
	limit  int
	window time.Duration
}

// The pair is the real limit; the other two stop one address from sweeping accounts, and one
// account from being swept from many addresses. A device logs in once per session (15 min) with a
// right password, so a legitimate user is nowhere near these.
var (
	pairRule    = loginRule{10, 15 * time.Minute}
	addressRule = loginRule{30, 15 * time.Minute}
	accountRule = loginRule{60, time.Hour}
)

const (
	maxLoginEntries = 100_000
	maxAccountKey   = 320
)

type loginCount struct {
	attempts int
	ends     time.Time
}

type loginLimiter struct {
	mu     sync.Mutex
	now    func() time.Time
	counts map[string]*loginCount
}

func newLoginLimiter(now func() time.Time) *loginLimiter {
	return &loginLimiter{now: now, counts: map[string]*loginCount{}}
}

type loginKey struct {
	key  string
	rule loginRule
}

// addressKey groups IPv6 by its /64: one holder owns the whole block.
func addressKey(addr netip.Addr) string {
	if addr.Is6() {
		if network, err := addr.Prefix(64); err == nil {
			return network.String()
		}
	}
	return addr.String()
}

func loginKeys(addr netip.Addr, account string) [3]loginKey {
	account = strings.ToLower(strings.TrimSpace(account))
	if len(account) > maxAccountKey {
		account = account[:maxAccountKey]
	}
	address := addressKey(addr)
	return [3]loginKey{
		{"pair\x00" + address + "\x00" + account, pairRule},
		{"address\x00" + address, addressRule},
		{"account\x00" + account, accountRule},
	}
}

// reserve takes one attempt before it is tried, and says how long to wait when none is left.
func (l *loginLimiter) reserve(addr netip.Addr, account string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	keys := loginKeys(addr, account)
	var wait time.Duration
	for _, k := range keys {
		if c := l.counts[k.key]; c != nil && now.Before(c.ends) && c.attempts >= k.rule.limit {
			wait = max(wait, c.ends.Sub(now))
		}
	}
	if wait > 0 {
		return wait
	}
	for _, k := range keys {
		c := l.counts[k.key]
		if c == nil || !now.Before(c.ends) {
			c = &loginCount{ends: now.Add(k.rule.window)}
			l.insert(k.key, c)
		}
		c.attempts++
	}
	return 0
}

// saturated says whether this pair is already at one of its login limits, without taking an attempt.
// It lets open() refuse a guesser before serving a cached session, so a saturated address cannot ride
// a session that another address opened with the same credentials.
func (l *loginLimiter) saturated(addr netip.Addr, account string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for _, k := range loginKeys(addr, account) {
		if c := l.counts[k.key]; c != nil && now.Before(c.ends) && c.attempts >= k.rule.limit {
			return true
		}
	}
	return false
}

// insert adds an entry, making room first. It never clears the whole table: a flood would then
// reset the counters of the very accounts under attack. Expired entries go first; if the table is
// still full, arbitrary entries are evicted one by one (Go randomises map order), which an attacker
// cannot aim at a chosen victim.
func (l *loginLimiter) insert(key string, c *loginCount) {
	if len(l.counts) >= maxLoginEntries {
		now := l.now()
		for k, v := range l.counts {
			if !now.Before(v.ends) {
				delete(l.counts, k)
			}
		}
		for k := range l.counts {
			if len(l.counts) < maxLoginEntries {
				break
			}
			delete(l.counts, k)
		}
	}
	l.counts[key] = c
}

// release gives an attempt back: no password was tested (a cached refusal, a server fault).
func (l *loginLimiter) release(addr netip.Addr, account string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range loginKeys(addr, account) {
		if c := l.counts[k.key]; c != nil && c.attempts > 0 {
			c.attempts--
		}
	}
}

// succeeded forgets the pair's mistakes; the address and account keep their count.
func (l *loginLimiter) succeeded(addr netip.Addr, account string) {
	l.release(addr, account)
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.counts, loginKeys(addr, account)[0].key)
}
