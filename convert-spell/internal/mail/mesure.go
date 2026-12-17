// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"context"
	"slices"
	"sync"
	"time"
)

// Meter counts what one request of the browser asks of the mail server: each call, by name, and
// how long it took. It serves to measure, not in service (-mesure).
type Meter struct {
	mu    sync.Mutex
	calls []MeterCall
}

// MeterCall is one call to the mail server.
type MeterCall struct {
	Name string
	Time time.Duration
}

type meterKey struct{}

// WithMeter gives the calls made with this context a meter.
func WithMeter(ctx context.Context) (context.Context, *Meter) {
	m := &Meter{}
	return context.WithValue(ctx, meterKey{}, m), m
}

// MeterOf is the meter of the context, nil when none counts.
func MeterOf(ctx context.Context) *Meter {
	m, _ := ctx.Value(meterKey{}).(*Meter)
	return m
}

// Add counts a call. Calls made side by side are counted each, their times added.
func (m *Meter) Add(name string, d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, MeterCall{name, d})
}

// Calls are the calls counted so far, in the order they ended.
func (m *Meter) Calls() []MeterCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.calls)
}
