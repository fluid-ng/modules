// SPDX-License-Identifier: AGPL-3.0-or-later

package fakeexec

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

// A file written is run at once, whatever else forks meanwhile (golang/go#22315): a process forked while the file was open
// for writing holds it open until its own exec, and an exec of it in that window fails with "text file busy".
func TestAFileWrittenRunsAtOnceWhileOthersFork(t *testing.T) {
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_ = exec.Command("/bin/true").Run()
				}
			}
		}()
	}
	defer func() { close(stop); wg.Wait() }()
	dir := t.TempDir()
	busy := 0
	for i := 0; i < 300; i++ {
		p := filepath.Join(dir, fmt.Sprintf("tool%d", i))
		if err := WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(p).CombinedOutput(); err != nil {
			if busy++; busy == 1 {
				t.Logf("first failure, run %d: %v %s", i, err, out)
			}
		}
	}
	if busy > 0 {
		t.Fatalf("%d of 300 files written did not run at once", busy)
	}
}

// The content is what was given, and the file is executable by its owner (the mode asked for goes through the umask, as with os.WriteFile).
func TestTheFileIsWhatWasGiven(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x")
	if err := WriteFile(p, []byte("data"), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if fi, serr := os.Stat(p); err != nil || string(b) != "data" || serr != nil || fi.Mode().Perm()&0o100 == 0 {
		t.Fatalf("file = %q, %v, %v", b, err, serr)
	}
}
