// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"fmt"
	"time"
)

// The window of the restart, and the guard of the expiry (docs/admin/certificats.md, § 6.10). A
// deploy reloads the proxy and the MTA at once; LDAP and mailboxd keep the old certificate until
// redemarrer, which waits for the nightly window. While it waits, the old certificate may near its
// expiry: a certificate expired on LDAP cuts mailboxd off (V4). Within 3 days of it, each window
// missed is an alert; within 24 h, the agent restarts without waiting for the window, once, even
// when that fails.

const (
	// AlertBefore: within this of the old certificate's expiry, a missed window is an alert.
	AlertBefore = 3 * 24 * time.Hour
	// ForceBefore: within this, the restart is run outside the window, once.
	ForceBefore = 24 * time.Hour
	// maxWindowHours bounds the window.
	maxWindowHours = 4
)

// Window is the nightly window of the restart, in the server's local time: from Hour, for Hours.
type Window struct {
	Hour  int `json:"hour" former:"heure"`
	Hours int `json:"hours" former:"duree"`
}

// DefaultWindow is 03:00 to 04:00.
var DefaultWindow = Window{Hour: 3, Hours: 1}

// Check: a start from 0 to 23 h, and a length from 1 to 4 h.
func (w Window) Check() error {
	if w.Hour < 0 || w.Hour > 23 || w.Hours < 1 || w.Hours > maxWindowHours {
		return fmt.Errorf("window of %d h for %d h: the start goes from 0 to 23 h, the duration from 1 to %d h", w.Hour, w.Hours,
			maxWindowHours)
	}
	return nil
}

// start is the start of the window of the day of t, in t's location.
func (w Window) start(t time.Time, days int) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d+days, w.Hour, 0, 0, 0, t.Location())
}

// Open returns the start of the window t is in, if it is in one. A window that begins late in the
// evening runs past midnight: yesterday's is looked at too.
func (w Window) Open(t time.Time) (time.Time, bool) {
	for _, days := range []int{0, -1} {
		s := w.start(t, days)
		if !t.Before(s) && t.Before(s.Add(time.Duration(w.Hours)*time.Hour)) {
			return s, true
		}
	}
	return time.Time{}, false
}

// LastEnded returns the start of the latest window that has ended at t.
func (w Window) LastEnded(t time.Time) time.Time {
	for _, days := range []int{0, -1, -2} {
		if s := w.start(t, days); !s.Add(time.Duration(w.Hours) * time.Hour).After(t) {
			return s
		}
	}
	return time.Time{} // never: the window of two days ago has always ended
}

// Next returns the start of the next window after t, or of the one t is in.
func (w Window) Next(t time.Time) time.Time {
	if s, ok := w.Open(t); ok {
		return s
	}
	for _, days := range []int{0, 1} {
		if s := w.start(t, days); s.After(t) {
			return s
		}
	}
	return w.start(t, 2)
}

// Due says when a waiting restart is to be run.
type Due string

const (
	// DueNot: not now.
	DueNot Due = ""
	// DueWindow: the window is open, and the restart was not tried in it.
	DueWindow Due = "window"
	// DueForced: less than ForceBefore before the expiry, outside the window: a decision taken alone,
	// kept in the journal (§ 7).
	DueForced Due = "force"
)

// Restart is a restart of LDAP and mailboxd that a deploy left for the window. It is marked before
// it is run, so that a fault in the middle does not run it twice.
type Restart struct {
	// Since: when the deploy left it.
	Since time.Time `json:"since" former:"depuis"`
	// Expires is the end of the certificate LDAP and mailboxd still serve.
	Expires time.Time `json:"expires" former:"expire"`
	// Cert is the fingerprint of the certificate deployed last, which they serve after the restart.
	// A restart left by an agent before it has none: the check then takes what 443 serves.
	Cert string `json:"certificate,omitempty" former:"certificat"`
	// Tried is the start of the last window it was tried in: one try per window.
	Tried time.Time `json:"tried,omitzero" former:"essaye"`
	// Forced: the restart outside the window was run, whatever came of it. Never twice.
	Forced bool `json:"forced,omitempty" former:"force"`
	// Missed is the start of the last window counted as missed.
	Missed time.Time `json:"missed,omitzero" former:"manquee"`
}

// Step says what is due at now. alert, when not empty, is the alert of a window that ended without
// the restart, within AlertBefore of the expiry; Step marks it, so it is said once.
func (r *Restart) Step(w Window, now time.Time) (due Due, start time.Time, alert string) {
	// A window counts once it has ended after the deploy: one opened before it, and tried in it,
	// counts too.
	last := w.LastEnded(now)
	if end := last.Add(time.Duration(w.Hours) * time.Hour); end.After(r.Since) && !last.Equal(r.Missed) {
		if r.Expires.Sub(end) < AlertBefore {
			r.Missed = last
			alert = fmt.Sprintf("The restart of LDAP and mailboxd did not happen in the window of %s. "+
				"The certificate they still serve expires on %s.", day(last), day(r.Expires.In(now.Location())))
		}
	}
	if s, ok := w.Open(now); ok {
		if !s.Equal(r.Tried) {
			return DueWindow, s, alert
		}
		return DueNot, time.Time{}, alert
	}
	if !r.Forced && r.Expires.Sub(now) < ForceBefore {
		return DueForced, time.Time{}, alert
	}
	return DueNot, time.Time{}, alert
}

// Mark records that the restart due is about to be run.
func (r *Restart) Mark(due Due, start time.Time) {
	switch due {
	case DueWindow:
		r.Tried = start
	case DueForced:
		r.Forced = true
	}
}

// day shows a time to the administrator, to the minute.
func day(t time.Time) string { return t.Format("2006-01-02 at 15:04") }
