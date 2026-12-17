// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
)

// A revocation of an account's grants that stops on its second file: the first grant has its line,
// and the request one more, an error. A file its owner made immutable (chflags uchg) is one that unlink refuses, on darwin,
// without root.
func TestTrailRevokeStops(t *testing.T) {
	const immutable = 0x2 // UF_IMMUTABLE
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	grantNamed(t, cfg, state, "Un")
	grantNamed(t, cfg, state, "Deux")
	// The store removes in the order it lists the grants: by address, then by creation, then by
	// name, two grants made in different seconds keeping the order they were made in. b, second,
	// stays.
	listed := grants(t, state)
	a, b := listed[0], listed[1]
	held := filepath.Join(state, "grants", b.ID+".json")
	if err := syscall.Chflags(held, immutable); err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { syscall.Chflags(held, 0) })
	r := play(t, nil, "mcp", "revoke", "-config", cfg, "--account", "boite@example.org")
	lines := actsOf(trailOf(t, state), audit.ActionRevoke)
	if r.code != exitRefused || len(lines) != 2 || lines[0].Grant.ID != a.ID || lines[0].Result != audit.ResultOK ||
		lines[1].Grant != nil || lines[1].Result != audit.ResultError || !strings.HasPrefix(lines[1].Detail, "revocation stopped: ") {
		t.Fatalf("%d %q %v", r.code, r.errOut, lines)
	}
	if left := grants(t, state); len(left) != 1 || left[0].ID != b.ID {
		t.Fatalf("left %v", left)
	}
}
