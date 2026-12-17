// SPDX-License-Identifier: AGPL-3.0-or-later

package door

import (
	"context"
	"fmt"
	"math"
	"net/netip"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// The caps of framing 1.6 that are the door's, and the deadlines of a call. They are starting
// values, to be measured. Variables for the tests only.
var (
	// perAccount and inAll bound the calls under way towards mailboxd: for one account, whatever
	// its grants, and for the whole gateway.
	perAccount = 4
	inAll      = 16
	// callTime bounds one tools/call, from its first step to its answer. A login under way is
	// bounded by soapcore's own timeouts instead: see login.
	callTime = time.Minute
	// readTime bounds the reading of one mail body for the model. A reading stopped there gives
	// no text it has not judged: what it did not reach may stand over what it wrote.
	readTime = 10 * time.Second
)

// meter is what one grant took today, and the calls left in its minute.
type meter struct {
	calls  float64   // calls it may make now
	at     time.Time // when calls was brought up to date
	day    string    // the UTC day bytes counts
	bytes  int64     // bytes of results given that day
	warned bool      // the daily cap reached was logged that day
}

// day is the UTC day of t, the one the daily caps count.
func day(t time.Time) string { return t.UTC().Format(time.DateOnly) }

// admit takes one call from the grant's caps: its calls per minute, and its bytes of the day. A
// grant may make PerMinute calls at once, then gets one more every 60/PerMinute seconds. A call
// refused here is not counted.
func (d *Door) admit(g *grant.Grant) *tools.Problem {
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	m := d.meterLocked(g, now)
	if m.bytes >= g.Caps.BytesPerDay {
		next := now.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
		return limited(tools.CodeQuotaExceeded, next.Sub(now))
	}
	if m.calls < 1 {
		seconds := (1 - m.calls) * 60 / float64(g.Caps.PerMinute)
		return limited(tools.CodeRateLimited, time.Duration(seconds*float64(time.Second)))
	}
	m.calls--
	return nil
}

// meterLocked brings the grant's meter up to date: calls refill with time, bytes start again each
// day. A clock that goes back gives nothing.
func (d *Door) meterLocked(g *grant.Grant, now time.Time) *meter {
	full := float64(g.Caps.PerMinute)
	m := d.meters[g.ID]
	if m == nil {
		m = &meter{calls: full, at: now} // its day is set below
		d.meters[g.ID] = m
	}
	if since := now.Sub(m.at); since > 0 {
		m.calls = math.Min(full, m.calls+since.Seconds()*full/60)
		m.at = now
	}
	if today := day(now); m.day != today {
		m.day, m.bytes, m.warned = today, 0, false
	}
	return m
}

// limited is a refusal of the caps, with the seconds to wait, rounded up. Every wait is above
// zero: a call short of one, a day not yet over.
func limited(code string, wait time.Duration) *tools.Problem {
	p := tools.NewProblem(code, "")
	p.RetryAfter = int(math.Ceil(wait.Seconds()))
	return p
}

// spent counts the bytes of a result given to the client: its JSON, as the model receives it, not
// the envelope around it. The call that crosses the daily cap is answered; the next ones are
// refused, until the day changes. Reaching the cap is an alert, once a day.
func (d *Door) spent(g *grant.Grant, size int64, from netip.Addr) {
	now := d.now()
	d.mu.Lock()
	m := d.meterLocked(g, now)
	m.bytes += size
	reached := m.bytes >= g.Caps.BytesPerDay && !m.warned
	if reached {
		m.warned = true
	}
	d.mu.Unlock()
	if reached {
		d.log.Warn("mcp: daily byte cap reached", "grant", g.ID, "cap", g.Caps.BytesPerDay)
		d.alert(AlertDailyCap, ipText(from), g, fmt.Sprintf("daily cap reached: %d bytes", g.Caps.BytesPerDay))
	}
}

// enter takes a place among the calls under way towards mailboxd, for the account and in all: the
// door's own, then one of the slots it shares with the modules, when it has them.
func (d *Door) enter(account string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.inUse >= inAll || d.busy[account] >= perAccount {
		return false
	}
	if d.slots != nil && !d.slots.Enter(account) {
		return false
	}
	d.inUse++
	d.busy[account]++
	return true
}

// leave gives back the place enter took.
func (d *Door) leave(account string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.slots != nil {
		d.slots.Leave(account)
	}
	d.inUse--
	if d.busy[account]--; d.busy[account] == 0 {
		delete(d.busy, account)
	}
}

// pruneLocked forgets the meters that say nothing a new one would not: a full minute and no byte
// counted today.
func (d *Door) pruneLocked(now time.Time) {
	today := day(now)
	for id, m := range d.meters {
		if now.Sub(m.at) >= time.Minute && (m.day != today || m.bytes == 0) {
			delete(d.meters, id)
		}
	}
}

// extractWithin reads a mail body within readTime, and logs a reading stopped there.
func (d *Door) extractWithin(id string) tools.Extractor {
	return func(ctx context.Context, m core.Message, budget int) tools.Body {
		c, cancel := context.WithTimeout(ctx, readTime)
		defer cancel()
		body := d.extract(c, m, budget)
		if c.Err() != nil && ctx.Err() == nil {
			d.log.Warn("mcp: mail body reading stopped at its deadline", "grant", id, "deadline", readTime.String())
		}
		return body
	}
}
