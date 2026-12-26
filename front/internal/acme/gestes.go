// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

// gesturesDir holds the two sockets of the gestures, actions.sock and renewal.sock (§ 3.3).
const gesturesDir = "/run/fluid-ng-admin-acme-actions"

// formerGesturesDir and the former names of the sockets: those of the units of before the update. The agent goes
// to them when the sockets of now are not there.
const formerGesturesDir = "/run/fluid-ng-admin-acme-gestes"

// Gestures is the agent's side of the gestures (docs/admin/certificats.md, § 3.3). It sends each
// gesture to the socket of its set, one gesture at a time, the two sockets taken together, and
// waits for its answer as long as acmegestes.Wait says. A gesture sent is waited for to its end,
// even when the request that asked for it is gone: the next one must not run beside it.
//
// A gesture that does not answer within its wait is a fault, and its instance may still run. No
// gesture is sent again before acmegestes.Ceiling of its set has passed since it was sent: systemd
// has then stopped that instance.
//
// A request the gestures closed unread (acmegestes.Unread) did not run: it goes again, after
// firstPause, then after twice the pause before, as long as the next sending falls within retryFor
// of the first. The fault of a gesture sent again is counted from its last sending.
type Gestures struct {
	// Dir holds actions.sock and renewal.sock; "" is /run/fluid-ng-admin-acme-actions.
	Dir string
	// Now is the clock; nil is time.Now.
	Now func() time.Time

	once sync.Once
	// turn holds the one gesture under way. Who holds it alone reads and writes what follows.
	turn chan struct{}
	// closedUntil: no gesture before then, since late did not answer.
	closedUntil time.Time
	late        string

	// For the tests: the wait and the ceiling; nil are acmegestes.Wait and acmegestes.Ceiling.
	wait    func(string) (acmegestes.Set, time.Duration, bool)
	ceiling func(acmegestes.Set) time.Duration
}

// firstPause and retryFor: systemd closes a connection unread while it still counts the instance
// that has just answered, a few milliseconds; retryFor, taken from acmegestes.Margin, leaves a
// gesture sent again its bound and 10 s more (docs/admin/certificats.md, § 3.3).
const (
	firstPause = 20 * time.Millisecond
	retryFor   = 5 * time.Second
)

// NotSent is a gesture that did not leave, because the request that asked for it ended first.
type NotSent struct {
	Gesture string
	Err     error
}

func (e *NotSent) Error() string {
	return fmt.Sprintf("The \"%s\" gesture did not leave: the request ended before.", e.Gesture)
}

func (e *NotSent) Unwrap() error { return e.Err }

// Do sends one gesture and gives its answer. A gesture the gestures refused or failed is an
// *acmegestes.Refusal, and its answer comes with it. The relance gets the gesture's name and
// nothing else, whatever req holds.
func (g *Gestures) Do(ctx context.Context, req acmegestes.Request) (acmegestes.Response, error) {
	waitFor := acmegestes.Wait
	if g.wait != nil {
		waitFor = g.wait
	}
	set, wait, ok := waitFor(req.Gesture)
	if !ok {
		return acmegestes.Response{}, fmt.Errorf("Gesture unknown to the agent: %.40q.", req.Gesture)
	}
	if set == acmegestes.SetRelance {
		req = acmegestes.Request{Gesture: req.Gesture}
	}
	g.once.Do(func() { g.turn = make(chan struct{}, 1) })
	select {
	case g.turn <- struct{}{}:
	case <-ctx.Done():
		return acmegestes.Response{}, &NotSent{Gesture: req.Gesture, Err: ctx.Err()}
	}
	defer func() { <-g.turn }()
	if err := ctx.Err(); err != nil {
		return acmegestes.Response{}, &NotSent{Gesture: req.Gesture, Err: err}
	}
	sent := g.now()
	if sent.Before(g.closedUntil) {
		return acmegestes.Response{}, fmt.Errorf("No gesture before %s UTC: \"%s\" did not answer in its time, and its instance may still be running.", clock(g.closedUntil), g.late)
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wait)
	defer cancel()
	socket := g.socketOf(set)
	first := time.Now()
	resp, err := acmegestes.Call(cctx, socket, req)
	for tries, pause := 1, firstPause; acmegestes.Unread(err); tries, pause = tries+1, pause*2 {
		if time.Since(first)+pause > retryFor {
			return resp, fmt.Errorf("The \"%s\" gesture was not read: the gestures closed the connection before reading the request, %d times in a row, and it did not run (%w).", req.Gesture, tries, err)
		}
		time.Sleep(pause)
		sent = g.now()
		resp, err = acmegestes.Call(cctx, socket, req)
	}
	// The answer may miss its wait by the deadline of the connection, a hair before cctx ends.
	timedOut := cctx.Err() != nil || errors.Is(err, os.ErrDeadlineExceeded)
	var refusal *acmegestes.Refusal
	if err != nil && timedOut && !errors.As(err, &refusal) {
		g.closedUntil, g.late = sent.Add(g.ceilingOf(set)), req.Gesture
		return resp, fmt.Errorf("The \"%s\" gesture did not answer in %d s: no gesture will leave before %s UTC, when systemd has stopped its instance.", req.Gesture, int(wait/time.Second), clock(g.closedUntil))
	}
	return resp, err
}

// socketOf is the socket of a set: the one of now, or the one of the unit of before when only that one is there, in the
// directory given or in the former default one.
func (g *Gestures) socketOf(set acmegestes.Set) string {
	now := filepath.Join(g.dir(), string(set)+".sock")
	if _, err := os.Stat(now); err == nil {
		return now
	}
	file := map[acmegestes.Set]string{acmegestes.SetGestures: "gestes.sock", acmegestes.SetRelance: "relance.sock"}[set]
	dirs := []string{g.dir()}
	if g.Dir == "" {
		dirs = append(dirs, formerGesturesDir)
	}
	for _, d := range dirs {
		if p := filepath.Join(d, file); p != now {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	return now
}

func (g *Gestures) dir() string {
	if g.Dir != "" {
		return g.Dir
	}
	return gesturesDir
}

func (g *Gestures) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

func (g *Gestures) ceilingOf(set acmegestes.Set) time.Duration {
	if g.ceiling != nil {
		return g.ceiling(set)
	}
	return acmegestes.Ceiling(set)
}

func clock(t time.Time) string { return t.UTC().Format("15:04:05") }
