// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"log/slog"
	"sync"
	"time"
)

// refusalWindow is how often a refusal of one kind is written at most.
const refusalWindow = time.Minute

// quietLog writes a refusal at most once per window and per reason: what comes before any proof of
// origin, or in a burst, must not fill the service's log, nor make journald drop its other lines.
// The first refusal of a quiet reason is written at once, suppressed=0. Those that follow within
// the window are only counted; the window's end writes their number, suppressed=<n>, and that line
// opens the next window.
type quietLog struct {
	log    *slog.Logger
	msg    string
	window time.Duration
	now    func() time.Time

	mu      sync.Mutex
	reasons map[string]*quietReason
}

type quietReason struct {
	until      time.Time
	suppressed int
	flush      *time.Timer
}

func newQuietLog(log *slog.Logger, msg string, now func() time.Time) *quietLog {
	return &quietLog{log: log, msg: msg, window: refusalWindow, now: now, reasons: map[string]*quietReason{}}
}

// refuse writes or counts a refusal; attrs follow the reason and the count on a written line.
func (q *quietLog) refuse(reason string, attrs ...any) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.now()
	r := q.reasons[reason]
	if r == nil || !now.Before(r.until) {
		suppressed := 0
		if r != nil {
			suppressed = r.suppressed // a window whose end was not written yet: its count goes here
		}
		q.log.Warn(q.msg, append([]any{"reason", reason, "suppressed", suppressed}, attrs...)...)
		q.reasons[reason] = &quietReason{until: now.Add(q.window)}
		return
	}
	r.suppressed++
	if r.flush == nil {
		r.flush = time.AfterFunc(r.until.Sub(now), func() { q.end(reason, r) })
	}
}

// end writes how many refusals a window kept quiet, and opens the next one. A window a refusal
// already replaced is left alone: that refusal wrote its count.
func (q *quietLog) end(reason string, r *quietReason) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.reasons[reason] != r { // armed by a quiet refusal, so its count is at least 1
		return
	}
	q.log.Warn(q.msg, "reason", reason, "suppressed", r.suppressed)
	q.reasons[reason] = &quietReason{until: q.now().Add(q.window)}
}
