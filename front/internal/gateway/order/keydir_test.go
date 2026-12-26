// SPDX-License-Identifier: AGPL-3.0-or-later

package order

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// keyDir makes a directory the way the console leaves it, and a KeyDir that does not own it (the test's account is the owner,
// so the service is made to run as someone else).
func keyDir(t *testing.T) (*KeyDir, string, *time.Time) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	clock := time.Unix(1_800_000_000, 0)
	k := NewKeyDir(dir)
	k.self = -2
	k.now = func() time.Time { return clock }
	return k, dir, &clock
}

func writeKey(t *testing.T, dir string, s *Signer, mode os.FileMode) {
	t.Helper()
	p := filepath.Join(dir, KeyFile)
	if err := os.WriteFile(p, []byte(b64.EncodeToString(s.Public())+"\n"), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

func newSigner(t *testing.T) *Signer {
	t.Helper()
	s, err := NewSigner("aud")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestKeyDirReadsTheKey(t *testing.T) {
	k, dir, _ := keyDir(t)
	if err := k.Ready(); !errors.Is(err, ErrNoKey) {
		t.Fatalf("no file: %v", err)
	}
	s := newSigner(t)
	writeKey(t, dir, s, 0o644)
	k.last = time.Time{}
	if err := k.Ready(); err != nil {
		t.Fatalf("with the file: %v", err)
	}
	if pub, ok := k.Key(s.KID()); !ok || string(pub) != string(s.Public()) {
		t.Fatalf("the key of %s: %v", s.KID(), ok)
	}
	if _, ok := k.Key("another"); ok {
		t.Fatal("a kid that is not the fingerprint of the key was served")
	}
}

// A new pair at each start of the console: the new kid is found by a new reading, the old one is no longer served.
func TestKeyDirFollowsTheConsole(t *testing.T) {
	k, dir, clock := keyDir(t)
	old, neu := newSigner(t), newSigner(t)
	writeKey(t, dir, old, 0o644)
	if _, ok := k.Key(old.KID()); !ok {
		t.Fatal("old key not read")
	}
	writeKey(t, dir, neu, 0o644)
	if _, ok := k.Key(neu.KID()); ok {
		t.Fatal("read again within the second")
	}
	*clock = clock.Add(ReadEvery)
	if _, ok := k.Key(neu.KID()); !ok {
		t.Fatal("the new key is not found without a restart")
	}
	if _, ok := k.Key(old.KID()); ok {
		t.Fatal("the old key is still served")
	}
}

// A run of unknown identifiers is one reading a second, not a reading each.
func TestKeyDirReadsOnceASecond(t *testing.T) {
	k, dir, clock := keyDir(t)
	s := newSigner(t)
	writeKey(t, dir, s, 0o644)
	k.Key(s.KID())
	if err := os.Remove(filepath.Join(dir, KeyFile)); err != nil {
		t.Fatal(err)
	}
	for range 50 {
		if _, ok := k.Key("unknown"); ok {
			t.Fatal("served")
		}
	}
	if k.pub == nil {
		t.Fatal("read again within the second: the key was dropped")
	}
	*clock = clock.Add(ReadEvery)
	k.Key("unknown")
	if k.pub != nil {
		t.Fatal("a file that is gone is still trusted after a new reading")
	}
}

func TestKeyDirRefuses(t *testing.T) {
	s := newSigner(t)
	for _, c := range []struct {
		name string
		set  func(t *testing.T, k *KeyDir, dir string)
	}{
		{"file writable by the group", func(t *testing.T, k *KeyDir, dir string) { writeKey(t, dir, s, 0o664) }},
		{"file writable by others", func(t *testing.T, k *KeyDir, dir string) { writeKey(t, dir, s, 0o646) }},
		{"directory writable by the group", func(t *testing.T, k *KeyDir, dir string) {
			writeKey(t, dir, s, 0o644)
			if err := os.Chmod(dir, 0o775); err != nil {
				t.Fatal(err)
			}
		}},
		{"owned by the service's own account", func(t *testing.T, k *KeyDir, dir string) {
			writeKey(t, dir, s, 0o644)
			k.self = os.Geteuid()
		}},
		{"owned by an account that is not the console's", func(t *testing.T, k *KeyDir, dir string) {
			writeKey(t, dir, s, 0o644)
			k.OwnedBy(os.Geteuid() + 1)
		}},
		{"a link", func(t *testing.T, k *KeyDir, dir string) {
			elsewhere := filepath.Join(t.TempDir(), "k")
			if err := os.WriteFile(elsewhere, []byte(b64.EncodeToString(s.Public())), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(elsewhere, filepath.Join(dir, KeyFile)); err != nil {
				t.Fatal(err)
			}
		}},
		{"not a key", func(t *testing.T, k *KeyDir, dir string) {
			if err := os.WriteFile(filepath.Join(dir, KeyFile), []byte("not a key\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"too long", func(t *testing.T, k *KeyDir, dir string) {
			b := make([]byte, 4096)
			for i := range b {
				b[i] = 'A'
			}
			if err := os.WriteFile(filepath.Join(dir, KeyFile), b, 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"a directory that is a link", func(t *testing.T, k *KeyDir, dir string) {
			writeKey(t, dir, s, 0o644)
			link := filepath.Join(t.TempDir(), "l")
			if err := os.Symlink(dir, link); err != nil {
				t.Fatal(err)
			}
			k.dir = link
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			k, dir, _ := keyDir(t)
			c.set(t, k, dir)
			if _, ok := k.Key(s.KID()); ok {
				t.Error("the key was served")
			}
			if err := k.Ready(); !errors.Is(err, ErrNoKey) {
				t.Errorf("Ready: %v", err)
			}
		})
	}
}

// What the console writes, the gateway reads; and the leftover of a write is not in the directory.
func TestWriteKey(t *testing.T) {
	k, dir, clock := keyDir(t)
	a, b := newSigner(t), newSigner(t)
	for _, s := range []*Signer{a, b} {
		if err := WriteKey(dir, s.Public()); err != nil {
			t.Fatal(err)
		}
		*clock = clock.Add(ReadEvery)
		if _, ok := k.Key(s.KID()); !ok {
			t.Fatalf("the key written is not read")
		}
	}
	fi, err := os.Stat(filepath.Join(dir, KeyFile))
	if err != nil || fi.Mode().Perm() != 0o644 {
		t.Fatalf("the key file: %v %v", fi, err)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Errorf("the directory holds more than the key: %v", ents)
	}
	if err := WriteKey(filepath.Join(dir, "absent"), a.Public()); err == nil {
		t.Error("written to a directory that is not there")
	}
}

// The account of the console, when the configuration names it, is the one that owns the key.
func TestKeyDirOwnedByTheConsole(t *testing.T) {
	k, dir, _ := keyDir(t)
	s := newSigner(t)
	writeKey(t, dir, s, 0o644)
	if _, ok := k.OwnedBy(os.Geteuid()).Key(s.KID()); !ok {
		t.Fatal("a key owned by the console's account was refused")
	}
}
