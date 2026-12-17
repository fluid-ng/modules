// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build unix

package audit

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// A write the system cuts short (here the file size limit, as a full disk would) is an error for
// the writer, and the next writer ends the cut line and resumes the chain. The limit is set in a
// child process: it holds for the whole process.
func TestWriteCut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	a := open(t, path)
	record(t, a, Event{Action: ActionStart})
	cmd := exec.Command(os.Args[0], "-test.run=^TestWriteCutChild$", "-test.count=1")
	cmd.Env = append(os.Environ(), "AUDIT_CUT_PATH="+path)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "CUT: audit: "+path+": ") {
		t.Fatalf("%v: %s", err, out)
	}
	record(t, a, Event{Action: ActionCall})
	notes := intact(t, 3, path)
	if len(notes) != 1 || !strings.Contains(notes[0], "incomplète") {
		t.Fatalf("%q", notes)
	}
}

func TestWriteCutChild(t *testing.T) {
	path := os.Getenv("AUDIT_CUT_PATH")
	if path == "" {
		t.Skip("run by TestWriteCut")
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	signal.Ignore(syscall.SIGXFSZ)
	var was syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &was); err != nil {
		t.Fatal(err)
	}
	a, err := Open(path, "fluid-ng-gateway", nil)
	if err != nil {
		t.Fatal(err)
	}
	lim := was
	lim.Cur = uint64(st.Size()) + 20
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &lim); err != nil {
		t.Fatal(err)
	}
	err = a.Record(Event{Action: ActionCall, Detail: strings.Repeat("x", 100)})
	// The limit is lifted at once: the test's own files (a coverage profile) are written after.
	if lerr := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &was); lerr != nil {
		t.Fatal(lerr)
	}
	fmt.Printf("CUT: %v\n", err)
}
