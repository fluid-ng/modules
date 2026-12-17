// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build unix

package grant

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A named pipe in the place of the door: the command neither waits at its opening nor reads it.
func TestStoreRefusesANamedPipe(t *testing.T) {
	s, _ := testStore(t)
	os.Remove(s.doorPath())
	if err := syscall.Mkfifo(s.doorPath(), 0o600); err != nil {
		t.Skip(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.Door()
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrCorrupt) || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("a named pipe read as the door: %v", err)
		}
	case <-time.After(5 * time.Second):
		// Open the other end, so that the opening waiting on it returns and the test ends.
		if f, err := os.OpenFile(s.doorPath(), os.O_WRONLY, 0); err == nil {
			f.Close()
		}
		t.Fatal("the opening of a named pipe waits")
	}
}

// Root hands what it writes to the directory's owner through the file it holds open, never by a
// name, which another may have pointed elsewhere meanwhile.
func TestRootGivesByTheOpenFile(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("root alone gives a file to another user")
	}
	dir := privateDir(t)
	if err := os.Chown(dir, 4242, 4242); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil || s.give == nil {
		t.Fatalf("open: %v, give %v", err, s != nil && s.give != nil)
	}
	f, err := os.CreateTemp(t.TempDir(), "given")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	decoy := filepath.Join(t.TempDir(), "decoy")
	os.WriteFile(decoy, []byte("x"), 0o600)
	if err := s.give(f, decoy); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]int{f.Name(): 4242, decoy: 0} {
		if uid, _, _ := ownerOf(mustLstat(t, path)); uid != want {
			t.Errorf("%s owned by %d, %d expected", path, uid, want)
		}
	}
	// What the store writes is the owner's, the door and the account's activation included: a gateway
	// that could not write them again would refuse every grant made after. The names are what must be
	// there at least; every entry under the directory is checked, so that a file the store writes one
	// day is checked without anyone adding it.
	for _, name := range storeWrites(t, s) {
		mustLstat(t, filepath.Join(dir, name))
	}
	checkOwned(t, dir, 4242)
}

// checkOwned checks every entry under dir, dir included, is uid's.
func checkOwned(t *testing.T, dir string, uid int) {
	t.Helper()
	n := 0
	err := filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		n++
		if owner, _, _ := ownerOf(mustLstat(t, path)); owner != uid {
			t.Errorf("%s owned by %d, %d expected", path, owner, uid)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d entries under the store's directory, each %d's", n, uid)
}

// storeWrites opens the door for an account, makes it a grant, and names what the store wrote, under
// its directory: what root must hand to the directory's owner.
func storeWrites(t *testing.T, s *Store) []string {
	t.Helper()
	terms := testTerms()
	if err := s.openFor(terms.Account, terms.Address); err != nil {
		t.Fatal(err)
	}
	_, g := create(t, s, terms)
	return []string{"grants", lockName, doorFile, activationsDir, activationFile(terms.Account), grantFile(g.ID)}
}

// The names the test of root checks are those the store writes, whoever runs it, and its walk of the
// directory meets them all.
func TestStoreWritesWhatRootGives(t *testing.T) {
	dir := privateDir(t)
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range storeWrites(t, s) {
		if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
			t.Error(err)
		}
	}
	checkOwned(t, dir, os.Getuid())
}

func mustLstat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}
