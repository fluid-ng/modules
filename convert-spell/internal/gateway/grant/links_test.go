// SPDX-License-Identifier: AGPL-3.0-or-later

package grant

// Root runs the administrator's commands in a directory the gateway's user owns
// A gateway that runs code not its own could put links there: root must never follow one out
// of the directory, nor through the last name, nor read a file of two names.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The review's test (froida_lock_symlink_test.go): a lock linked to a file elsewhere must not make
// it, and a grant's file linked to a secret elsewhere must not be read.
func TestStoreFollowsNoLink(t *testing.T) {
	s, _ := testStore(t)
	elsewhere := filepath.Join(t.TempDir(), "nologin") // stands for /etc/nologin
	os.Remove(filepath.Join(s.dir, "lock"))
	if err := os.Symlink(elsewhere, filepath.Join(s.dir, "lock")); err != nil {
		t.Fatal(err)
	}
	_, rerr := s.Revoke(NewToken().ID)
	_, oerr := s.OpenDomain("example.test", DefaultPolicy())
	if _, err := os.Lstat(elsewhere); err == nil || rerr == nil || oerr == nil {
		t.Errorf("the lock followed a link: %s made %v ; revoke %v ; open %v", elsewhere, err == nil, rerr, oerr)
	}
	os.Remove(filepath.Join(s.dir, "lock"))

	secret := filepath.Join(t.TempDir(), "secret.json")
	os.WriteFile(secret, []byte(`{"root_password":"x"}`), 0o600)
	id := NewToken().ID
	if err := os.Symlink(secret, s.path(id)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Revoke(id); err == nil || strings.Contains(err.Error(), "root_password") {
		t.Errorf("a grant linked out was read: %v", err)
	}
}

// grants/ replaced by a link out of the directory: nothing is written where it leads.
func TestStoreWritesNothingThroughALinkedDirectory(t *testing.T) {
	s, _ := testStore(t)
	out := t.TempDir()
	os.RemoveAll(filepath.Join(s.dir, "grants"))
	if err := os.Symlink(out, filepath.Join(s.dir, "grants")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Create(testTerms(), []byte(asp), Span(DefaultLifetime)); err == nil {
		t.Error("a grant written through a link")
	}
	if entries, _ := os.ReadDir(out); len(entries) != 0 {
		t.Errorf("written where the link leads: %v", entries)
	}
}

// A link that stays under the directory is refused too, at the end of a name: the lock linked to
// the door is not taken for the lock.
func TestStoreRefusesALinkInside(t *testing.T) {
	s, _ := testStore(t)
	if err := s.openFor("acc-a", "a@example.org"); err != nil {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(s.dir, "lock"))
	if err := os.Symlink(doorFile, filepath.Join(s.dir, "lock")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CloseAccount("acc-a", "a@example.org"); err == nil {
		t.Error("the lock linked to the door was taken")
	}
	g := mustCreateAfterUnlink(t, s)
	other := NewToken().ID
	if err := os.Symlink(g.ID+".json", s.path(other)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.load(other); !errors.Is(err, ErrCorrupt) {
		t.Errorf("a grant linked to another read as one: %v", err)
	}
}

// mustCreateAfterUnlink puts the lock back as a file, and creates a grant.
func mustCreateAfterUnlink(t *testing.T, s *Store) *Grant {
	t.Helper()
	os.Remove(filepath.Join(s.dir, "lock"))
	_, g := create(t, s, testTerms())
	return g
}

// A file of two names: the second may be one root must not read nor write.
func TestStoreRefusesAFileOfTwoNames(t *testing.T) {
	s, _ := testStore(t)
	_, g := create(t, s, testTerms())
	if err := os.Link(s.path(g.ID), filepath.Join(s.dir, "second")); err != nil {
		t.Skip(err)
	}
	if _, err := s.load(g.ID); !errors.Is(err, ErrCorrupt) {
		t.Errorf("a file of two names read: %v", err)
	}
	os.Remove(filepath.Join(s.dir, "second"))
	os.Link(filepath.Join(s.dir, "lock"), filepath.Join(s.dir, "second"))
	if err := s.openFor("acc-b", "b@example.org"); !errors.Is(err, ErrCorrupt) {
		t.Errorf("a lock of two names taken: %v", err)
	}
}

// A file of another user than the directory's owner and the one running: refused. Root alone can
// make one.
func TestStoreRefusesAFileOfAnotherUser(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("root alone gives a file to another user")
	}
	s, _ := testStore(t)
	_, g := create(t, s, testTerms())
	if err := os.Chown(s.path(g.ID), 4242, 4242); err != nil {
		t.Fatal(err)
	}
	if _, err := s.load(g.ID); !errors.Is(err, ErrCorrupt) {
		t.Errorf("a file of another user read: %v", err)
	}
}

// hook sets a step of the store for one test.
func hook(t *testing.T, step *func(string), fn func(string)) {
	t.Helper()
	old := *step
	*step = fn
	t.Cleanup(func() { *step = old })
}

// A file renamed over the name between its opening and its check, as every write does: the file
// read is the one the name gives then.
func TestStoreReopensAFileRenamedOver(t *testing.T) {
	s, _ := testStore(t)
	if _, err := s.OpenDomain("before.example", DefaultPolicy()); err != nil {
		t.Fatal(err)
	}
	next := filepath.Join(s.dir, "door.next")
	os.WriteFile(next, []byte(`{"version":2,"domains":[{"name":"after.example","max_days":365}]}`), 0o600)
	once := true
	hook(t, &opened, func(name string) {
		if name == doorFile && once {
			once = false
			if err := os.Rename(next, filepath.Join(s.dir, doorFile)); err != nil {
				t.Error(err)
			}
		}
	})
	d, err := s.Door()
	if err != nil || len(d.Domains) != 1 || d.Domains[0].Name != "after.example" || once {
		t.Fatalf("door %+v %v (renamed: %v)", d, err, !once)
	}
}

// The directory opened is the one checked: another put in its place in between is refused.
func TestStoreOpensTheDirectoryChecked(t *testing.T) {
	dir := privateDir(t)
	old := openRoot
	t.Cleanup(func() { openRoot = old })
	openRoot = func(name string) (*os.Root, error) {
		if err := os.Rename(name, name+".checked"); err != nil {
			return nil, err
		}
		if err := os.Mkdir(name, 0o700); err != nil {
			return nil, err
		}
		return old(name)
	}
	if _, err := Open(dir); err == nil || !strings.Contains(err.Error(), "changed while it was opened") {
		t.Fatalf("another directory opened: %v", err)
	}
}

// grants/ replaced by a link out of the directory between a read and a removal: nothing is removed
// where it leads.
func TestStoreRemovesNothingThroughALinkedDirectory(t *testing.T) {
	s, _ := testStore(t)
	_, g := create(t, s, testTerms())
	out := t.TempDir()
	decoy := filepath.Join(out, g.ID+".json")
	os.WriteFile(decoy, []byte("x"), 0o600)
	hook(t, &removing, func(string) {
		grants := filepath.Join(s.dir, "grants")
		if err := os.Rename(grants, grants+".moved"); err != nil {
			t.Error(err)
		}
		if err := os.Symlink(out, grants); err != nil {
			t.Error(err)
		}
	})
	if _, err := s.Revoke(g.ID); err == nil {
		t.Error("removed through a link")
	}
	if _, err := os.Stat(decoy); err != nil {
		t.Errorf("removed where the link leads: %v", err)
	}
}

// grants/ replaced by a link to another directory of the store: refused, as a link out is.
func TestStoreRefusesGrantsLinkedInside(t *testing.T) {
	s, _ := testStore(t)
	if err := os.Mkdir(filepath.Join(s.dir, "other"), 0o700); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(filepath.Join(s.dir, "grants"))
	if err := os.Symlink("other", filepath.Join(s.dir, "grants")); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(s.dir); err == nil || !strings.Contains(err.Error(), "is not a directory") {
		t.Fatalf("grants/ linked inside: %v", err)
	}
}

// A directory in the place of the door is not read as a door.
func TestStoreRefusesADirectoryForAFile(t *testing.T) {
	s, _ := testStore(t)
	os.Remove(s.doorPath())
	if err := os.Mkdir(s.doorPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Door(); !errors.Is(err, ErrCorrupt) || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("a directory read as the door: %v", err)
	}
}
