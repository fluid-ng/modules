// SPDX-License-Identifier: AGPL-3.0-or-later

package grant

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
)

// Files are the files another package keeps in the store's directory, under directories of its own:
// the modules' state (internal/gateway/modules). They follow the store's rules: reached under the
// directory opened once, never through a link, checked when opened, written whole to a temporary
// file then renamed, handed to the directory's owner when root writes them, and changed under the
// store's lock, the one every change of a grant or of the door holds.
type Files struct {
	s    *Store
	dirs []string
}

// MaxStateFile bounds a file of Files: a list of availability by domain and by account may name
// many accounts.
const MaxStateFile = 1 << 20

// ErrStateName says a name is not one of Files: directly in one of its directories, a plain name
// of letters, digits, dots, dashes and underscores, not beginning with a dot.
var ErrStateName = errors.New("grant: not a name of these files")

// Files makes the directories when they are missing, closed to all but the store's owner, and
// gives their files. Each directory is a clean relative path, its parent named before it when it
// is one of them too, and none is the store's own: grants, activations, or one of its files.
func (s *Store) Files(dirs ...string) (*Files, error) {
	own := []string{"grants", activationsDir, doorFile, lockName, keyFile}
	for _, d := range dirs {
		first, _, _ := strings.Cut(d, "/")
		if d == "" || !filepath.IsLocal(d) || filepath.Clean(d) != d || slices.Contains(own, first) ||
			strings.HasPrefix(filepath.Base(d), ".") {
			return nil, fmt.Errorf("grant: %q is not a directory for other files", d)
		}
	}
	for _, d := range dirs {
		if err := s.makeDir(d); err != nil {
			return nil, err
		}
	}
	return &Files{s: s, dirs: slices.Clone(dirs)}, nil
}

// check refuses a name that is not directly in one of the directories, or not a plain name.
func (f *Files) check(name string) error {
	dir, base := filepath.Dir(name), filepath.Base(name)
	if !slices.Contains(f.dirs, dir) || filepath.Join(dir, base) != name || !plainName(base) {
		return fmt.Errorf("%w: %q", ErrStateName, name)
	}
	return nil
}

// plainName is a file's name of letters, digits, dots, dashes and underscores, 128 at most, not
// beginning with a dot: never a temporary file of the store's writes.
func plainName(s string) bool {
	if s == "" || len(s) > 128 || s[0] == '.' {
		return false
	}
	for _, c := range []byte(s) {
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', c == '.', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}

// Read reads a file whole, MaxStateFile bytes at most. A missing file is fs.ErrNotExist; one that
// is not what the store writes (a link, another owner's, several names) is ErrCorrupt.
func (f *Files) Read(name string) ([]byte, error) {
	if err := f.check(name); err != nil {
		return nil, err
	}
	return f.s.readUpTo(name, MaxStateFile)
}

// Exists says whether a file is there, as Read would find it.
func (f *Files) Exists(name string) (bool, error) {
	_, err := f.Read(name)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	}
	return false, err
}

// List names the files of a directory, sorted: its plain names alone, never a temporary file.
func (f *Files) List(dir string) ([]string, error) {
	if !slices.Contains(f.dirs, dir) {
		return nil, fmt.Errorf("%w: %q", ErrStateName, dir)
	}
	entries, err := f.s.readDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if plainName(e.Name()) {
			names = append(names, filepath.Join(dir, e.Name()))
		}
	}
	return names, nil
}

// Locked runs fn holding the store's lock: a change reads, then writes, under it.
func (f *Files) Locked(fn func() error) error { return f.s.locked(fn) }

// Write replaces a file whole; the lock is held (Locked). More than MaxStateFile bytes is
// ErrTooLarge, and nothing is written.
func (f *Files) Write(name string, data []byte) error {
	if err := f.check(name); err != nil {
		return err
	}
	if len(data) > MaxStateFile {
		return fmt.Errorf("%w: %s, %d bytes, %d at most", ErrTooLarge, name, len(data), MaxStateFile)
	}
	return f.s.writeWhole(name, data)
}

// Remove removes a file; the lock is held (Locked). A file that is not there is no error.
func (f *Files) Remove(name string) error {
	if err := f.check(name); err != nil {
		return err
	}
	if err := f.s.remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
