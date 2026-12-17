// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// The command's exits before any step: a usage error, a ticket missing or not one, a socket that
// does not answer. None prints the ticket.
func TestRun(t *testing.T) {
	const ticket = "AbCdEf0123456789_-essai"
	absent := []string{"-socket", filepath.Join(t.TempDir(), "absent.sock")}
	for name, c := range map[string]struct {
		args  []string
		stdin string
		want  int
	}{
		"an argument":         {[]string{"de-trop"}, ticket + "\n", exitUsage},
		"an unknown flag":     {[]string{"-ticket", ticket}, "", exitUsage},
		"no ticket":           {absent, "", exitPrereq},
		"not a ticket":        {absent, "un ticket ?\n", exitPrereq},
		"a ticket too long":   {absent, strings.Repeat("a", 65) + "\n", exitPrereq},
		"no socket":           {absent, ticket + "\n", exitPrereq},
		"no socket, no lines": {absent, ticket, exitPrereq},
	} {
		var out strings.Builder
		if got := run(c.args, strings.NewReader(c.stdin), &out); got != c.want {
			t.Errorf("%s: exit %d, want %d:\n%s", name, got, c.want, out.String())
		}
		if strings.Contains(out.String(), ticket) {
			t.Errorf("%s: the ticket is printed", name)
		}
	}
	var out strings.Builder
	run(append(absent, "-text", "x"), strings.NewReader(ticket+"\n"), &out)
	if !strings.Contains(out.String(), "prerequisite: the socket does not answer") {
		t.Errorf("no socket: %q", out.String())
	}
}
