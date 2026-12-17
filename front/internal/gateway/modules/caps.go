// SPDX-License-Identifier: AGPL-3.0-or-later

package modules

import (
	"math"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// The caps of a module's calls, on top of the places towards the core it shares with the MCP
// door (slots): starting values, to be measured. A module serves many users: it has caps of its
// own, and each of its users others, those of a grant of the door. Variables for the tests only.
var (
	modulePerMinute = 600 // calls of one module, all accounts together
	moduleAtOnce    = 8   // calls of one module under way
	userPerMinute   = grant.DefaultCaps.PerMinute
	userBytesPerDay = grant.DefaultCaps.BytesPerDay // bytes of results given to one module for one account
	// callTime bounds one call, from its first step to its answer; readTime the reading of one mail
	// body, as for the door.
	callTime = time.Minute
	readTime = 10 * time.Second
)

// AlertDailyCap: a module reached its bytes of the day for an account. Once a day for each.
const AlertDailyCap = "module_daily_cap"

// bucket is the calls one may make now: perMinute at once, then one more every 60/perMinute
// seconds.
type bucket struct {
	calls float64
	at    time.Time
}

// fill brings the bucket up to date. A clock that goes back gives nothing.
func (b *bucket) fill(now time.Time, perMinute int) {
	full := float64(perMinute)
	if b.at.IsZero() {
		b.calls, b.at = full, now
	}
	if since := now.Sub(b.at); since > 0 {
		b.calls = math.Min(full, b.calls+since.Seconds()*full/60)
		b.at = now
	}
}

// wait is how long until the bucket has a call.
func (b *bucket) wait(perMinute int) time.Duration {
	return time.Duration((1 - b.calls) * 60 / float64(perMinute) * float64(time.Second))
}

// moduleMeter is one module's: its minute, and its calls under way.
type moduleMeter struct {
	bucket
	running int
}

// userMeter is one module's for one account: its minute, and its bytes of the day.
type userMeter struct {
	bucket
	day    string
	bytes  int64
	warned bool
}

type userKey struct{ module, account string }

// caps counts in memory: a start counts every day from zero.
type caps struct {
	mu      sync.Mutex
	modules map[string]*moduleMeter
	users   map[userKey]*userMeter
	pruned  time.Time
}

func newCaps() *caps {
	return &caps{modules: map[string]*moduleMeter{}, users: map[userKey]*userMeter{}}
}

// utcDay is the UTC day of t, the one the daily caps count.
func utcDay(t time.Time) string { return t.UTC().Format(time.DateOnly) }

// admit takes one call from the module's minute and from the account's with it, and checks the
// account's bytes of the day. A call refused here is counted in neither.
func (c *caps) admit(module, account string, now time.Time) *tools.Problem {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneLocked(now)
	m, u := c.meters(module, account, now)
	switch {
	case u.bytes >= userBytesPerDay:
		next := now.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
		return limited(tools.CodeQuotaExceeded, next.Sub(now))
	case m.calls < 1:
		return limited(tools.CodeRateLimited, m.wait(modulePerMinute))
	case u.calls < 1:
		return limited(tools.CodeRateLimited, u.wait(userPerMinute))
	}
	m.calls--
	u.calls--
	return nil
}

func (c *caps) meters(module, account string, now time.Time) (*moduleMeter, *userMeter) {
	m := c.modules[module]
	if m == nil {
		m = &moduleMeter{}
		c.modules[module] = m
	}
	m.fill(now, modulePerMinute)
	k := userKey{module, account}
	u := c.users[k]
	if u == nil {
		u = &userMeter{}
		c.users[k] = u
	}
	u.fill(now, userPerMinute)
	if today := utcDay(now); u.day != today {
		u.day, u.bytes, u.warned = today, 0, false
	}
	return m, u
}

// enter takes a place among the module's calls under way, or says there is none.
func (c *caps) enter(module string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := c.modules[module]
	if m == nil || m.running >= moduleAtOnce { // admit made it
		return false
	}
	m.running++
	return true
}

func (c *caps) leave(module string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if m := c.modules[module]; m != nil && m.running > 0 {
		m.running--
	}
}

// spent counts the bytes of a result given to the module for the account. The call that crosses
// the daily cap is answered; the next ones are refused until the day changes. It says whether the
// cap was reached now, once a day.
func (c *caps) spent(module, account string, size int64, now time.Time) (reached bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, u := c.meters(module, account, now)
	u.bytes += size
	if u.bytes >= userBytesPerDay && !u.warned {
		u.warned = true
		return true
	}
	return false
}

// pruneLocked forgets, once a minute, the meters that say nothing a new one would not: a full
// minute, no call under way, no byte counted today.
func (c *caps) pruneLocked(now time.Time) {
	if now.Sub(c.pruned) < time.Minute && !c.pruned.After(now) {
		return
	}
	c.pruned = now
	today := utcDay(now)
	for k, u := range c.users {
		if now.Sub(u.at) >= time.Minute && (u.day != today || u.bytes == 0) {
			delete(c.users, k)
		}
	}
	for k, m := range c.modules {
		if now.Sub(m.at) >= time.Minute && m.running == 0 {
			delete(c.modules, k)
		}
	}
}

// limited is a refusal of the caps, with the seconds to wait, rounded up, one at least.
func limited(code string, wait time.Duration) *tools.Problem {
	p := tools.NewProblem(code, "")
	p.RetryAfter = max(1, int(math.Ceil(wait.Seconds())))
	return p
}
