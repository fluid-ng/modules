// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"strings"
	"testing"
	"time"
)

// The server's zone, one hour ahead of UTC: the window is in local time.
var cet = time.FixedZone("CET", 3600)

// at is day d of December 2026, h:m, in zone.
func at(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, cet) }

func TestWindowCheck(t *testing.T) {
	for _, w := range []Window{{0, 1}, {23, 4}, DefaultWindow} {
		if err := w.Check(); err != nil {
			t.Errorf("%+v : %v", w, err)
		}
	}
	for _, w := range []Window{{-1, 1}, {24, 1}, {3, 0}, {3, 5}} {
		if err := w.Check(); err == nil || !strings.Contains(err.Error(), "the start goes from 0 to 23 h, the duration from 1 to 4 h") {
			t.Errorf("%+v : %v", w, err)
		}
	}
}

func TestWindowOpen(t *testing.T) {
	late := Window{Hour: 23, Hours: 4}
	cases := []struct {
		w     Window
		now   time.Time
		start time.Time // zero: closed
	}{
		{DefaultWindow, at(2, 2, 59), time.Time{}},
		{DefaultWindow, at(2, 3, 0), at(2, 3, 0)},
		{DefaultWindow, at(2, 3, 59), at(2, 3, 0)},
		{DefaultWindow, at(2, 4, 0), time.Time{}},
		{late, at(2, 22, 59), time.Time{}},
		{late, at(2, 23, 0), at(2, 23, 0)},
		{late, at(3, 2, 59), at(2, 23, 0)},
		{late, at(3, 3, 0), time.Time{}},
	}
	for _, c := range cases {
		s, ok := c.w.Open(c.now)
		if ok != !c.start.IsZero() || !s.Equal(c.start) {
			t.Errorf("%+v à %v : %v %v, voulu %v", c.w, c.now, s, ok, c.start)
		}
	}
}

func TestWindowLastEndedNext(t *testing.T) {
	late := Window{Hour: 23, Hours: 4}
	cases := []struct {
		w          Window
		now        time.Time
		last, next time.Time
	}{
		{DefaultWindow, at(2, 2, 0), at(1, 3, 0), at(2, 3, 0)},
		{DefaultWindow, at(2, 3, 30), at(1, 3, 0), at(2, 3, 0)},
		{DefaultWindow, at(2, 4, 0), at(2, 3, 0), at(3, 3, 0)},
		{late, at(2, 12, 0), at(1, 23, 0), at(2, 23, 0)},
		{late, at(3, 1, 0), at(1, 23, 0), at(2, 23, 0)},
		{late, at(3, 3, 0), at(2, 23, 0), at(3, 23, 0)},
	}
	for _, c := range cases {
		if got := c.w.LastEnded(c.now); !got.Equal(c.last) {
			t.Errorf("%+v à %v : dernière %v, voulu %v", c.w, c.now, got, c.last)
		}
		if got := c.w.Next(c.now); !got.Equal(c.next) {
			t.Errorf("%+v à %v : suivante %v, voulu %v", c.w, c.now, got, c.next)
		}
	}
}

// step runs Step, checks its answer, and marks what was due, as the agent does before running it.
func step(t *testing.T, r *Restart, w Window, now time.Time, due Due, alert string) {
	t.Helper()
	d, s, a := r.Step(w, now)
	if d != due {
		t.Errorf("à %v : %q, voulu %q", now, d, due)
	}
	if alert == "" && a != "" || alert != "" && !strings.Contains(a, alert) {
		t.Errorf("à %v : alerte %q, voulu %q", now, a, alert)
	}
	r.Mark(d, s)
}

func TestRestartWindow(t *testing.T) {
	w := DefaultWindow
	r := &Restart{Since: at(1, 10, 0), Expires: at(1, 10, 0).AddDate(0, 0, 30)}
	step(t, r, w, at(1, 12, 0), DueNot, "")
	step(t, r, w, at(2, 3, 10), DueWindow, "")
	if !r.Tried.Equal(at(2, 3, 0)) {
		t.Errorf("essayé %v", r.Tried)
	}
	// One try per window, whatever came of it.
	step(t, r, w, at(2, 3, 20), DueNot, "")
	// Far from the expiry, a missed window is no alert.
	step(t, r, w, at(2, 5, 0), DueNot, "")
	step(t, r, w, at(3, 3, 5), DueWindow, "")
	if !r.Missed.IsZero() || r.Forced {
		t.Errorf("%+v", r)
	}
}

func TestRestartForced(t *testing.T) {
	w := DefaultWindow
	// Deployed 22 h before the old certificate expires, outside the window: run at once.
	r := &Restart{Since: at(1, 10, 0), Expires: at(2, 8, 0)}
	step(t, r, w, at(1, 10, 0), DueForced, "")
	// Once, even when it failed.
	step(t, r, w, at(1, 11, 0), DueNot, "")
	step(t, r, w, at(2, 2, 59), DueNot, "")
	// The window still counts.
	step(t, r, w, at(2, 3, 10), DueWindow, "")
	// Missed within 3 days of the expiry: an alert, said once.
	step(t, r, w, at(2, 4, 30), DueNot, "window of 2026-12-02 at 03:00")
	step(t, r, w, at(2, 4, 40), DueNot, "")
	if !r.Missed.Equal(at(2, 3, 0)) {
		t.Errorf("manquée %v", r.Missed)
	}
}

func TestRestartForcedAfterWindow(t *testing.T) {
	w := DefaultWindow
	r := &Restart{Since: at(1, 10, 0), Expires: at(3, 3, 30)}
	// 24 h 20 min before the expiry: the window, not the force.
	step(t, r, w, at(2, 3, 10), DueWindow, "")
	// Within 24 h, but in a window already tried: nothing.
	step(t, r, w, at(2, 3, 40), DueNot, "")
	// Once it has ended, the force, and the alert of the window.
	step(t, r, w, at(2, 4, 0), DueForced, "window of 2026-12-02 at 03:00")
	step(t, r, w, at(2, 5, 0), DueNot, "")
}

func TestRestartThresholds(t *testing.T) {
	w := DefaultWindow
	// The force: less than 24 h, not 24 h.
	r := &Restart{Since: at(1, 10, 0), Expires: at(1, 12, 0).Add(ForceBefore)}
	step(t, r, w, at(1, 12, 0), DueNot, "")
	step(t, r, w, at(1, 12, 0).Add(time.Second), DueForced, "")
	// The alert: less than 3 days after the end of the window, not 3 days.
	end := at(2, 4, 0)
	r = &Restart{Since: at(1, 10, 0), Expires: end.Add(AlertBefore), Forced: true}
	step(t, r, w, end, DueNot, "")
	r = &Restart{Since: at(1, 10, 0), Expires: end.Add(AlertBefore - time.Second), Forced: true}
	step(t, r, w, end, DueNot, "window of 2026-12-02 at 03:00")
}

func TestRestartSince(t *testing.T) {
	w := DefaultWindow
	// A window that ended before the deploy is not missed.
	r := &Restart{Since: at(2, 5, 0), Expires: at(4, 0, 0)}
	step(t, r, w, at(2, 5, 0), DueNot, "")
	// A deploy in an open window: it is tried in what is left of it, and missed if that fails.
	r = &Restart{Since: at(2, 3, 20), Expires: at(4, 0, 0)}
	step(t, r, w, at(2, 3, 25), DueWindow, "")
	if !r.Tried.Equal(at(2, 3, 0)) {
		t.Errorf("essayé %v", r.Tried)
	}
	step(t, r, w, at(2, 4, 10), DueNot, "window of 2026-12-02 at 03:00")
}

func TestRestartAlertZone(t *testing.T) {
	// The expiry is shown in the server's time.
	r := &Restart{Since: at(1, 10, 0), Expires: time.Date(2026, 12, 3, 23, 30, 0, 0, time.UTC), Forced: true}
	_, _, a := r.Step(DefaultWindow, at(2, 4, 30))
	if !strings.Contains(a, "expires on 2026-12-04 at 00:30") {
		t.Errorf("alerte %q", a)
	}
}

func TestRestartMarkNot(t *testing.T) {
	r := &Restart{}
	r.Mark(DueNot, at(2, 3, 0))
	if !r.Tried.IsZero() || r.Forced {
		t.Errorf("%+v", r)
	}
}
