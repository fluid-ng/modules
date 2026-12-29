// SPDX-License-Identifier: AGPL-3.0-or-later

package acmegestes

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWait(t *testing.T) {
	for _, c := range []struct {
		gesture string
		set     Set
		wait    time.Duration
	}{
		{GestureRequest, SetGestures, 25 * time.Second},
		{GestureDeploy, SetGestures, 615 * time.Second},
		{GestureRevert, SetGestures, 615 * time.Second},
		{GestureState, SetGestures, 25 * time.Second},
		{GestureSelf, SetGestures, 615 * time.Second},
		{GestureDomains, SetGestures, 45 * time.Second},
		{GestureDKIM, SetGestures, 135 * time.Second},
		{GestureReload, SetRelance, 75 * time.Second},
		{GestureRestart, SetRelance, 645 * time.Second},
	} {
		set, wait, ok := Wait(c.gesture)
		if !ok || set != c.set || wait != c.wait {
			t.Errorf("Wait(%q) = %q, %s, %v ; voulu %q, %s", c.gesture, set, wait, ok, c.set, c.wait)
		}
	}
	if _, _, ok := Wait("inconnu"); ok {
		t.Error("un geste inconnu a un délai")
	}
	n := 0
	for _, gestures := range bounds {
		n += len(gestures)
	}
	if n != 9 {
		t.Errorf("%d gestes dans bounds : la table de TestWait les compte tous", n)
	}
}

// TestUnitLimits reads RuntimeMaxSec and TimeoutStopSec in the unit files the release ships (the directory is ZCSNG_UNITES_ADMIN), and
// checks that the agent never waits for a gesture beyond the net of its unit.
func TestUnitLimits(t *testing.T) {
	dir := os.Getenv("ZCSNG_UNITES_ADMIN")
	if dir == "" {
		t.Skip("ZCSNG_UNITES_ADMIN is not set: the shipped units are not read")
	}
	if len(limits) != 2 {
		t.Fatalf("%d sets in limits: the two units of the agent's gestures are the ones to read", len(limits))
	}
	for set, l := range limits {
		b, err := os.ReadFile(filepath.Join(dir, "fluid-ng-admin-acme-"+string(set)+"@.service"))
		if err != nil {
			t.Fatal(err)
		}
		got := map[string][]time.Duration{}
		for _, line := range strings.Split(string(b), "\n") {
			k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
			if !ok || (k != "RuntimeMaxSec" && k != "TimeoutStopSec") {
				continue
			}
			d, err := time.ParseDuration(v)
			if err != nil {
				t.Fatalf("%s : %s=%q : %v", set, k, v, err)
			}
			got[k] = append(got[k], d)
		}
		for k, want := range map[string]time.Duration{"RuntimeMaxSec": l.runtimeMax, "TimeoutStopSec": l.timeoutStop} {
			if len(got[k]) != 1 || got[k][0] != want {
				t.Errorf("%s : %s = %v dans l'unité ; voulu %s, une fois", set, k, got[k], want)
			}
		}
		if c := Ceiling(set); c != l.runtimeMax+l.timeoutStop {
			t.Errorf("Ceiling(%s) = %s", set, c)
		}
		for gesture := range bounds[set] {
			if _, wait, _ := Wait(gesture); wait >= l.runtimeMax {
				t.Errorf("%s : l'agent attend %s, au-delà du RuntimeMaxSec de l'unité (%s)", gesture, wait, l.runtimeMax)
			}
		}
	}
}
