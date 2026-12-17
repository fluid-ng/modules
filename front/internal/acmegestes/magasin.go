// SPDX-License-Identifier: AGPL-3.0-or-later

package acmegestes

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"time"
)

const (
	// pendingDir holds the keys that wait for their certificate, each with its request.
	pendingDir = "attente"
	lockFile   = "verrou"
	// pendingLife: a key waits 24 h at most (docs/admin/certificats.md, § 4.1).
	pendingLife = 24 * time.Hour
	// maxPending bounds the keys that wait: one order makes one, and manual renewals are capped.
	maxPending = 8
)

var (
	// pendingKey: <id>.key, the id 16 random bytes in hex; its request is <id>.csr.
	pendingKey = regexp.MustCompile(`^[0-9a-f]{32}\.key$`)
	// purgeable: a waiting key or request, or the temporary file of one that a crash left behind.
	purgeable = regexp.MustCompile(`^\.?[0-9a-f]{32}\.(key|csr)(\.[0-9a-f]{32})?$`)
)

// Store is the gestures' directory (StateDirectory, zimbra, 0700).
type Store struct {
	Dir string
}

// check: the store is a directory of the user the gestures run as, closed to every other, and
// holds its directories of waiting keys, of previous sets, and of the self-signed certificate an
// auto-signe replaces.
func (s *Store) check() error {
	if err := ownDir(s.Dir); err != nil {
		return err
	}
	for _, d := range []string{pendingDir, previousDir, returnDir} {
		p := filepath.Join(s.Dir, d)
		if err := os.Mkdir(p, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("Gestures store: %w", err)
		}
		if err := ownDir(p); err != nil {
			return err
		}
	}
	return nil
}

func ownDir(p string) error {
	fi, err := os.Lstat(p)
	if err != nil {
		return fmt.Errorf("Gestures store: %w", err)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	switch {
	case !fi.IsDir():
		return fmt.Errorf("Gestures store: %s is not a directory.", p)
	case fi.Mode().Perm()&0o077 != 0:
		return fmt.Errorf("Gestures store: %s is open to others (%04o); it must be 0700.", p, fi.Mode().Perm())
	case !ok || int(st.Uid) != os.Geteuid():
		return fmt.Errorf("Gestures store: %s does not belong to the gestures' user.", p)
	}
	return nil
}

// lock takes the store for one gesture, on top of MaxConnections=1: another gesture waits for
// nothing and is refused.
func (s *Store) lock() (func(), error) {
	f, err := os.OpenFile(filepath.Join(s.Dir, lockFile), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("Gestures store: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("Gestures store busy: another gesture is under way.")
	}
	return func() {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

// purge removes the waiting keys and requests older than pendingLife, and the temporary files of
// those; then the previous sets that have expired (prune), serving being the fingerprint of the
// certificate deployed, or empty. Nothing else is touched.
func (s *Store) purge(now time.Time, serving string) error {
	dir := filepath.Join(s.Dir, pendingDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("Gestures store: %w", err)
	}
	for _, e := range entries {
		if !purgeable.MatchString(e.Name()) || !e.Type().IsRegular() {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		if now.Sub(fi.ModTime()) > pendingLife {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("Gestures store: %w", err)
			}
		}
	}
	return s.prune(now, serving)
}

// pending counts the keys that wait.
func (s *Store) pending() (int, error) {
	entries, err := os.ReadDir(filepath.Join(s.Dir, pendingDir))
	if err != nil {
		return 0, fmt.Errorf("Gestures store: %w", err)
	}
	n := 0
	for _, e := range entries {
		if pendingKey.MatchString(e.Name()) {
			n++
		}
	}
	return n, nil
}

func newID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// writeNew writes a new file of the store, in 0600, whole or not at all: a temporary file, synced,
// then renamed, then the directory synced. An existing file is never replaced.
func writeNew(dir, name string, data []byte) error {
	final := filepath.Join(dir, name)
	if _, err := os.Lstat(final); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("Gestures store: %s already exists.", name)
	}
	suffix, err := newID()
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "."+name+"."+suffix)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("Gestures store: %w", err)
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, final)
	}
	if err != nil {
		os.Remove(tmp)
		return fmt.Errorf("Gestures store: %w", err)
	}
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("Gestures store: %w", err)
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("Gestures store: %w", err)
	}
	return nil
}
