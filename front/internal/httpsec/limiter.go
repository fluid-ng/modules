// SPDX-License-Identifier: AGPL-3.0-or-later

// Package httpsec holds what the front and the console share to defend their HTTP side: the login
// limiter, the seal, and the outgoing calls whose errors keep the query out of the log.
package httpsec

import (
	"container/list"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Rule allows so many attempts per window.
type Rule struct {
	Limit  int
	Window time.Duration
}

// Rules are a login's three counts. The pair, an address with an account, is the real limit: a
// user who mistypes is only slowed down from where they stand, and a stranger cannot lock them
// out. The address stops guessing across many accounts from one place, the account guessing one
// account from many places; they are set high enough that blocking a victim stays costly.
type Rules struct {
	Pair, Address, Account Rule
}

// maxAccountKey: the forms accept far more than any address needs.
const maxAccountKey = 320

type count struct {
	key      string
	limit    int
	attempts int
	ends     time.Time
	elem     *list.Element
	full     bool // in the list of the counts at their limit
}

// LoginLimiter counts login attempts, for this process only. An attempt is counted before it is
// tried, so that requests sent in parallel cannot all pass, and given back when it did not test a
// password. Past the limit the server behind is not asked at all.
//
// The table is bounded. When it is full, a new count takes the place of the one touched longest
// ago, among those that refuse nobody; a count at its limit goes only when nothing else is left.
// So a full table never forgets the counts that are holding someone back, nor those that are in
// use, and it never refuses a newcomer for lack of room.
type LoginLimiter struct {
	mu        sync.Mutex
	now       func() time.Time
	rules     Rules
	max       int
	counts    map[string]*count
	free      *list.List // the counts below their limit, the most recently touched first
	full      *list.List // the counts at their limit, likewise
	nextPurge time.Time
}

// NewLoginLimiter keeps at most maxEntries counts, three at least: one login touches three.
func NewLoginLimiter(rules Rules, maxEntries int, now func() time.Time) *LoginLimiter {
	return &LoginLimiter{now: now, rules: rules, max: max(maxEntries, 3), counts: map[string]*count{}, free: list.New(), full: list.New()}
}

// AddressKey groups IPv6 addresses by prefix: bits is 64 for the pair, a host's own network, and
// 48 for the address rule, so that a site's many networks count as one source. An IPv4 address
// written in IPv6 counts as itself.
func AddressKey(addr netip.Addr, bits int) string {
	if addr.Is6() && !addr.Is4In6() {
		if network, err := addr.Prefix(bits); err == nil {
			return network.String()
		}
	}
	return addr.Unmap().String()
}

type loginKey struct {
	key  string
	rule Rule
}

func (l *LoginLimiter) keys(addr netip.Addr, account string) [3]loginKey {
	account = strings.ToLower(strings.TrimSpace(account))
	if len(account) > maxAccountKey {
		account = account[:maxAccountKey]
	}
	return [3]loginKey{
		{"pair\x00" + AddressKey(addr, 64) + "\x00" + account, l.rules.Pair},
		{"address\x00" + AddressKey(addr, 48), l.rules.Address},
		{"account\x00" + account, l.rules.Account},
	}
}

// Reserve takes one attempt, and says how long to wait if none is left.
func (l *LoginLimiter) Reserve(addr netip.Addr, account string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	keys := l.keys(addr, account)
	var wait time.Duration
	for _, k := range keys {
		if c := l.counts[k.key]; c != nil && now.Before(c.ends) && c.attempts >= c.limit {
			wait = max(wait, c.ends.Sub(now))
		}
	}
	// What is touched, refused or not, is in use: the first to stay.
	for _, k := range keys {
		if c := l.counts[k.key]; c != nil {
			l.place(c, now)
		}
	}
	if wait > 0 {
		return wait
	}
	for _, k := range keys {
		c := l.counts[k.key]
		if c == nil {
			l.makeRoom(now, keys)
			c = &count{key: k.key, limit: k.rule.Limit}
			l.counts[k.key] = c
		}
		if !now.Before(c.ends) {
			c.attempts, c.ends = 0, now.Add(k.rule.Window)
		}
		c.attempts++
		l.place(c, now)
	}
	return 0
}

// place puts a count first in the list its state belongs to.
func (l *LoginLimiter) place(c *count, now time.Time) {
	full := now.Before(c.ends) && c.attempts >= c.limit
	if c.elem != nil && c.full == full {
		l.listOf(c).MoveToFront(c.elem)
		return
	}
	if c.elem != nil {
		l.listOf(c).Remove(c.elem)
	}
	c.full = full
	c.elem = l.listOf(c).PushFront(c)
}

func (l *LoginLimiter) listOf(c *count) *list.List {
	if c.full {
		return l.full
	}
	return l.free
}

func (l *LoginLimiter) remove(c *count) {
	l.listOf(c).Remove(c.elem)
	delete(l.counts, c.key)
}

// makeRoom frees one place if the table is full, never one of the keys being counted. The counts
// that have ended go first, looked for once a minute at most: the table is not walked at every
// attempt.
func (l *LoginLimiter) makeRoom(now time.Time, current [3]loginKey) {
	if len(l.counts) < l.max {
		return
	}
	if !now.Before(l.nextPurge) {
		for _, c := range l.counts {
			if !now.Before(c.ends) && !isCurrent(c.key, current) {
				l.remove(c)
			}
		}
		l.nextPurge = now.Add(time.Minute)
	}
	for len(l.counts) >= l.max {
		victim := oldest(l.free, current)
		if victim == nil {
			victim = oldest(l.full, current)
		}
		if victim == nil {
			return
		}
		l.remove(victim)
	}
}

// oldest is the count of a list touched longest ago, past the keys being counted.
func oldest(l *list.List, current [3]loginKey) *count {
	for e := l.Back(); e != nil; e = e.Prev() {
		if c := e.Value.(*count); !isCurrent(c.key, current) {
			return c
		}
	}
	return nil
}

func isCurrent(key string, current [3]loginKey) bool {
	return key == current[0].key || key == current[1].key || key == current[2].key
}

// Release gives an attempt back: no password was tested.
func (l *LoginLimiter) Release(addr netip.Addr, account string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for _, k := range l.keys(addr, account) {
		if c := l.counts[k.key]; c != nil && c.attempts > 0 {
			c.attempts--
			l.place(c, now)
		}
	}
}

// Succeeded forgets the pair's mistakes. The address keeps its count: otherwise anyone with one
// valid account could wipe it between two guesses on others.
func (l *LoginLimiter) Succeeded(addr netip.Addr, account string) {
	l.Release(addr, account)
	l.mu.Lock()
	defer l.mu.Unlock()
	if c := l.counts[l.keys(addr, account)[0].key]; c != nil {
		l.remove(c)
	}
}

// Len is the number of counts kept.
func (l *LoginLimiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.counts)
}
