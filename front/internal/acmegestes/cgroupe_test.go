// SPDX-License-Identifier: AGPL-3.0-or-later

package acmegestes

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestInstanceAlone: the relance runs nothing unless it is alone in the group of its instance,
// and a group it cannot read is a refusal too.
func TestInstanceAlone(t *testing.T) {
	me := strconv.Itoa(os.Getpid())
	cases := []struct {
		name, line, procs, err string
	}{
		{"seule", "0::" + testGroup + "\n", me + "\n", ""},
		{"seule, v2 parmi d'autres lignes", "1:name=systemd:/x\n0::" + testGroup + "\n", me, ""},
		{"une relance précédente", "0::" + testGroup + "\n", "4242\n" + me + "\n4243\n", "already holds 2 other process(es)"},
		{"sans elle-même", "0::" + testGroup + "\n", "4242\n", "does not hold the renewal itself"},
		{"groupe vide", "0::" + testGroup + "\n", "\n", "does not hold the renewal itself"},
		{"hiérarchie v1 seule", "1:name=systemd:" + testGroup + "\n", me, "unified hierarchy"},
		{"racine", "0::/\n", me, "unified hierarchy"},
		{"chemin relatif", "0::system.slice/x.service\n", me, "unified hierarchy"},
		{"chemin qui remonte", "0::/system.slice/../../etc\n", me, "unified hierarchy"},
		{"procs absent", "0::" + testGroup + "\n", "", "nothing is restarted"},
		{"unreadable line", "0::" + testGroup + "\n", me + "\nabc\n", "unreadable line"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir, log := fakeBin(t, zimbra(nil))
			g := relance(dir)
			g.ProcSelf, g.Cgroup = fakeCgroup(dir, c.line, c.procs)
			if c.procs == "" {
				if err := os.Remove(g.Cgroup + testGroup + "/cgroup.procs"); err != nil {
					t.Fatal(err)
				}
			}
			for _, gesture := range []string{GestureReload, GestureRestart} {
				resp, _ := serve(t, g, map[string]string{"gesture": gesture})
				if c.err == "" {
					if !resp.OK {
						t.Fatalf("%s : %+v", gesture, resp)
					}
					continue
				}
				if resp.OK || !strings.Contains(resp.Error, c.err) || resp.Steps != nil {
					t.Fatalf("%s : %+v", gesture, resp)
				}
			}
			if got := calls(t, log); c.err != "" && got != nil {
				t.Errorf("commandes lancées : %q", got)
			}
		})
	}
}

// TestInstanceAloneGestures: the set of the gestures does not read the group: its KillMode kills
// whatever would outlive an instance.
func TestInstanceAloneGestures(t *testing.T) {
	z := newFakeZimbra(t)
	z.g.ProcSelf, z.g.Cgroup = t.TempDir(), t.TempDir()
	resp, _ := serve(t, z.g, Request{Gesture: GestureState})
	if !resp.OK {
		t.Fatalf("%+v", resp)
	}
}
