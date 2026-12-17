package web

import (
	"net/netip"
	"strings"
	"sync"
	"time"
)

// loginRule allows so many attempts per window.
type loginRule struct {
	limit  int
	window time.Duration
}

// The pair is the real limit: a user who mistypes is only slowed down from where they stand, and a
// stranger cannot lock them out. The other two rules stop guessing across many accounts from one
// address, and one account from many addresses, high enough that blocking a victim stays costly.
var (
	pairRule    = loginRule{5, 15 * time.Minute}
	addressRule = loginRule{20, 15 * time.Minute}
	accountRule = loginRule{50, time.Hour}
)

const (
	maxLoginEntries = 100_000 // keeps spraying from filling the memory
	maxAccountKey   = 320     // the form accepts far more than any address needs
)

type loginCount struct {
	attempts int
	ends     time.Time
}

// loginLimiter counts login attempts, for this process only. An attempt is counted before it is
// tried, so that requests sent in parallel cannot all pass, and given back when it did not test a
// password. Past the limit Zimbra is not asked at all.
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

// addressKey groups an IPv6 client by its /64: one machine commonly holds the whole network.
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

// reserve takes one attempt, and says how long to wait if none is left.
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
			if c == nil && len(l.counts) >= maxLoginEntries {
				l.purge(now)
			}
			c = &loginCount{ends: now.Add(k.rule.window)}
			l.counts[k.key] = c
		}
		c.attempts++
	}
	return 0
}

// purge makes room. Should live entries fill the table, it starts over: limits forgotten during
// such an attack are better than a server out of memory.
func (l *loginLimiter) purge(now time.Time) {
	for key, c := range l.counts {
		if !now.Before(c.ends) {
			delete(l.counts, key)
		}
	}
	if len(l.counts) >= maxLoginEntries {
		clear(l.counts)
	}
}

// release gives an attempt back: the server did not answer, so no password was tested.
func (l *loginLimiter) release(addr netip.Addr, account string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range loginKeys(addr, account) {
		if c := l.counts[k.key]; c != nil && c.attempts > 0 {
			c.attempts--
		}
	}
}

// succeeded forgets the pair's mistakes. The address keeps its count: otherwise anyone with one
// valid account could wipe it between two guesses on others.
func (l *loginLimiter) succeeded(addr netip.Addr, account string) {
	l.release(addr, account)
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.counts, loginKeys(addr, account)[0].key)
}
