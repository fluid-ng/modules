// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// cmd/permis-liens.txt says what each program of cmd/ may link (the packages and modules that are neither the standard library nor this
// module). The package's build reads it: a program without a line, or one that links a package outside its line, stops the build, long after
// the fault. Here it is seen with the suite, and the file is not optional: without it the test fails, it does not skip.
func TestEveryCommandHasItsListOfWhatItMayLink(t *testing.T) {
	src, err := os.ReadFile("../../cmd/permis-liens.txt")
	if err != nil {
		t.Fatalf("cmd/permis-liens.txt: %v", err)
	}
	listed := map[string][]string{}
	for _, line := range strings.Split(string(src), "\n") {
		line, _, _ = strings.Cut(line, "#")
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if _, dup := listed[f[0]]; dup {
			t.Errorf("cmd/permis-liens.txt: %s has two lines", f[0])
		}
		listed[f[0]] = f[1:]
	}
	entries, err := os.ReadDir("../../cmd")
	if err != nil {
		t.Fatal(err)
	}
	var commands []string
	for _, e := range entries {
		if e.IsDir() {
			commands = append(commands, e.Name())
		}
	}
	if len(commands) < 5 || len(listed) < 5 {
		t.Fatalf("read %d commands and %d lists: the reading is wrong", len(commands), len(listed))
	}
	for _, c := range commands {
		if _, ok := listed[c]; !ok {
			t.Errorf("cmd/%s has no line in cmd/permis-liens.txt: the package's build would stop", c)
		}
	}
	for name := range listed {
		if !slices.Contains(commands, name) {
			t.Errorf("cmd/permis-liens.txt lists %s, which is not in cmd/", name)
		}
	}
	mod := moduleOf(t)
	for _, c := range commands {
		allowed, ok := listed[c]
		if !ok {
			continue
		}
		list := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{if .Module}}{{.ImportPath}} {{.Module.Path}}{{end}}{{end}}", "./cmd/"+c)
		list.Dir = "../.." // the root of the module
		out, err := list.Output()
		if err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				err = fmt.Errorf("%w: %s", err, ee.Stderr)
			}
			t.Fatalf("go list -deps ./cmd/%s: %v", c, err)
		}
		for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			f := strings.Fields(l)
			if len(f) != 2 || f[1] == mod {
				continue
			}
			if !slices.Contains(allowed, f[0]) && !slices.Contains(allowed, f[1]) {
				t.Errorf("cmd/%s links %s (module %s), which its line in cmd/permis-liens.txt does not allow", c, f[0], f[1])
			}
		}
	}
}

// moduleOf is the path of this module, the one go.mod names.
func moduleOf(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(string(b), "\n") {
		if m, ok := strings.CutPrefix(l, "module "); ok {
			return strings.TrimSpace(m)
		}
	}
	t.Fatal("go.mod names no module")
	return ""
}
