// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

// ChallengePrefix is the path nginx relays to the agent, on port 80 only.
const ChallengePrefix = "/.well-known/acme-challenge/"

const (
	// maxChallengeRate: the challenge server answers 64 requests a second at most.
	maxChallengeRate = 64
	// maxChallenges bounds what is served at once: an order's tokens and the probes.
	maxChallenges = 4 * 100
)

// token: what ACME and the probes put in the path, base64url without padding.
var token = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)

type challenge struct {
	value   string
	names   map[string]bool
	expires time.Time
}

// Challenges is the server of the HTTP-01 challenges, behind defi.sock (docs/admin/certificats.md,
// § 3.4). It answers GET /.well-known/acme-challenge/<token> for a token of an order under way, or
// of a probe, and only when Host is one of that token's names. Anything else is 404. It holds
// nothing on disk.
type Challenges struct {
	mu     sync.Mutex
	tokens map[string]challenge
	now    func() time.Time
	second time.Time
	served int
}

// NewChallenges returns an empty server.
func NewChallenges() *Challenges {
	return &Challenges{tokens: map[string]challenge{}, now: time.Now}
}

// Put serves value under token, for these names, until ttl has passed or Remove. It is false when
// the token is malformed or too many are served already.
func (c *Challenges) Put(tok, value string, names []string, ttl time.Duration) bool {
	if !token.MatchString(tok) {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	for t, ch := range c.tokens {
		if !now.Before(ch.expires) {
			delete(c.tokens, t)
		}
	}
	if _, ok := c.tokens[tok]; !ok && len(c.tokens) >= maxChallenges {
		return false
	}
	set := make(map[string]bool, len(names))
	for _, n := range names {
		set[strings.ToLower(n)] = true
	}
	c.tokens[tok] = challenge{value: value, names: set, expires: now.Add(ttl)}
	return true
}

// Remove stops serving a token.
func (c *Challenges) Remove(tok string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.tokens, tok)
}

// ServeHTTP answers GET <ChallengePrefix><token> for a known token, when Host is among its names.
// The query is ignored: in the proxy's mixed mode, the redirection to 443 adds ?zminitmode=http.
func (c *Challenges) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	tok, ok := strings.CutPrefix(r.URL.Path, ChallengePrefix)
	if !ok || !token.MatchString(tok) {
		http.NotFound(w, r)
		return
	}
	host := strings.ToLower(r.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	c.mu.Lock()
	now := c.now()
	if now.Sub(c.second) >= time.Second {
		c.second, c.served = now, 0
	}
	c.served++
	over := c.served > maxChallengeRate
	ch, found := c.tokens[tok]
	c.mu.Unlock()
	switch {
	case over:
		http.Error(w, "too many requests", http.StatusTooManyRequests)
	case !found || !now.Before(ch.expires) || !ch.names[host]:
		http.NotFound(w, r)
	default:
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(ch.value))
	}
}
