// SPDX-License-Identifier: AGPL-3.0-or-later

package acmegestes

import "time"

// Margin: beyond what a gesture may take, what the agent grants to the start of its instance, to
// two waits for the output of a tool killed at a bound (outputWait: the gesture's, then its going
// back's or its state reading's), and to the answer.
const Margin = 15 * time.Second

// limits: the net of each unit (docs/admin/certificats.md, § 3.3), RuntimeMaxSec and
// TimeoutStopSec. delais_test.go reads them in the unit files.
var limits = map[Set]struct{ runtimeMax, timeoutStop time.Duration }{
	SetGestures: {660 * time.Second, 330 * time.Second},
	SetRelance:  {700 * time.Second, 45 * time.Second},
}

// Wait gives the set that serves a gesture, and how long the agent waits for its answer: the
// bound of the gesture, then its going back (deployer, revenir, auto-signe: RollbackBound) or the
// reading of the daemons' state (redemarrer: StateBound) or of the directory (dkim), then Margin. It is always under the
// RuntimeMaxSec of the unit: systemd never stops a gesture the agent still waits for.
func Wait(gesture string) (Set, time.Duration, bool) {
	for set, gestures := range bounds {
		b, ok := gestures[gesture]
		if !ok {
			continue
		}
		switch gesture {
		case GestureDeploy, GestureRevert, GestureSelf:
			b += RollbackBound
		case GestureRestart:
			b += StateBound
		case GestureDKIM:
			b += 2 * DKIMReadBound
		}
		return set, b + Margin, true
	}
	return "", 0, false
}

// Ceiling: from its start, the latest an instance of a set may still run. systemd stops it at
// RuntimeMaxSec, and kills it once TimeoutStopSec more has passed.
func Ceiling(set Set) time.Duration {
	l := limits[set]
	return l.runtimeMax + l.timeoutStop
}
