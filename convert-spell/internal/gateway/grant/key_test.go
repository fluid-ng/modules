// SPDX-License-Identifier: AGPL-3.0-or-later

package grant

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestOpaqueKeyIsMadeOnce(t *testing.T) {
	s, _ := testStore(t)
	path := filepath.Join(s.dir, keyFile)
	key, err := s.OpaqueKey(32)
	if err != nil || len(key) != 32 || bytes.Equal(key, make([]byte, 32)) {
		t.Fatalf("%x %v", key, err)
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", info, err)
	}
	if raw, _ := os.ReadFile(path); !bytes.Equal(raw, key) {
		t.Fatal("the file is not the key")
	}
	again, err := s.OpaqueKey(32)
	if err != nil || !bytes.Equal(again, key) {
		t.Fatalf("read again: %v", err)
	}
	other, _ := testStore(t)
	if k, _ := other.OpaqueKey(32); bytes.Equal(k, key) {
		t.Fatal("two installations drew the same key")
	}
	if entries, _ := os.ReadDir(s.dir); len(entries) != 5 { // activations, door.json, grants, lock, opaque.key
		t.Fatalf("left behind: %v", entries)
	}
	if grants, _, err := s.List(); err != nil || len(grants) != 0 {
		t.Fatalf("the key is listed as a grant: %v %v", grants, err)
	}
}

// Two gateways starting together on the same directory get the same key: it is made under the lock.
// The race is run fifty times: once does not always cross the making of the lock (os.Root on macOS,
// openOrMake).
func TestOpaqueKeyRace(t *testing.T) {
	for range 50 {
		dir := privateDir(t)
		keys := make([][]byte, 8)
		var wg sync.WaitGroup
		for i := range keys {
			wg.Add(1)
			go func() {
				defer wg.Done()
				s, err := Open(dir)
				if err != nil {
					t.Error(err)
					return
				}
				if keys[i], err = s.OpaqueKey(32); err != nil {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		for _, k := range keys[1:] {
			if !bytes.Equal(k, keys[0]) {
				t.Fatal("two keys")
			}
		}
		if t.Failed() {
			return
		}
	}
}

// A key that cannot be used stops the caller, and nothing is written over it.
func TestOpaqueKeyIsNeverReplaced(t *testing.T) {
	for name, c := range map[string]struct {
		make    func(path string)
		corrupt bool
	}{
		"too short":   {func(p string) { os.WriteFile(p, make([]byte, 31), 0o600) }, true},
		"too long":    {func(p string) { os.WriteFile(p, make([]byte, 33), 0o600) }, true},
		"empty":       {func(p string) { os.WriteFile(p, nil, 0o600) }, true},
		"huge":        {func(p string) { os.WriteFile(p, make([]byte, maxFile+1), 0o600) }, true},
		"a directory": {func(p string) { os.Mkdir(p, 0o700) }, true},
		"a link":      {func(p string) { os.Symlink(p+".elsewhere", p) }, true},
		"unreadable":  {func(p string) { os.WriteFile(p, make([]byte, 32), 0o000) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := testStore(t)
			path := filepath.Join(s.dir, keyFile)
			c.make(path)
			before, _ := os.Lstat(path)
			raw, _ := os.ReadFile(path)
			if name == "unreadable" && os.Geteuid() == 0 {
				t.Skip("root reads a file it cannot read, and nothing else fails the reading of a regular file " +
					"lstat has just seen; the other cases run")
			}
			key, err := s.OpaqueKey(32)
			if err == nil || key != nil {
				t.Fatalf("used: %x", key)
			}
			if errors.Is(err, ErrCorrupt) != c.corrupt {
				t.Fatalf("%v", err)
			}
			after, _ := os.Lstat(path)
			again, _ := os.ReadFile(path)
			if after == nil || !os.SameFile(before, after) || after.Mode() != before.Mode() || !bytes.Equal(raw, again) {
				t.Fatal("written over")
			}
			if entries, _ := os.ReadDir(s.dir); len(entries) != 5 {
				t.Fatalf("left behind: %v", entries)
			}
		})
	}
	s, _ := testStore(t)
	for _, size := range []int{0, -1, maxFile + 1} {
		if _, err := s.OpaqueKey(size); err == nil {
			t.Errorf("size %d", size)
		}
	}
}

// A file that cannot be looked at is an error, and no key is drawn.
func TestOpaqueKeyStatFails(t *testing.T) {
	s, _ := testStore(t)
	before := lstat
	lstat = func(*os.Root, string) (os.FileInfo, error) { return nil, errors.New("input/output error") }
	t.Cleanup(func() { lstat = before })
	if key, err := s.OpaqueKey(32); err == nil || key != nil || errors.Is(err, ErrCorrupt) {
		t.Fatalf("%x %v", key, err)
	}
	if entries, _ := os.ReadDir(s.dir); len(entries) != 4 {
		t.Fatalf("written: %v", entries)
	}
}

// A write that fails leaves no key, and no temporary file: the next start draws again.
func TestOpaqueKeyFailedWrite(t *testing.T) {
	s, _ := testStore(t)
	s.give = func(*os.File, string) error { return errors.New("chown refused") }
	if _, err := s.OpaqueKey(32); err == nil {
		t.Fatal("written")
	}
	s.give = nil
	if entries, _ := os.ReadDir(s.dir); len(entries) != 4 {
		t.Fatalf("left behind: %v", entries)
	}
	if _, err := s.OpaqueKey(32); err != nil {
		t.Fatal(err)
	}
}
