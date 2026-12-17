// SPDX-License-Identifier: AGPL-3.0-or-later

package grant

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// keyFile holds the installation key of the opaque identifiers, beside the grants and the door.
const keyFile = "opaque.key"

// lstat is Lstat under the store's directory; a test makes it fail.
var lstat = func(r *os.Root, name string) (os.FileInfo, error) { return r.Lstat(name) }

// OpaqueKey returns the installation key of the opaque identifiers, size bytes, and makes it the
// first time: drawn at random, then written under the store's lock in the same atomic way as the
// door. Only a missing file is made. A key that cannot be read, or is not exactly size bytes, or is
// not a regular file, is an error, and nothing is written over it: a new key would change every
// identifier the clients hold, and would hide whatever damaged the old one. The gateway stops on
// it; the administrator repairs or removes the file.
//
// The key opens nothing: it keeps identifiers from being read, forged or carried from one account
// to another. Lost, the clients' identifiers and cursors answer not_found, and a new search gives
// new ones. The caller clears what it is given.
func (s *Store) OpaqueKey(size int) ([]byte, error) {
	if size <= 0 || size > maxFile {
		return nil, fmt.Errorf("grant: a key of %d bytes", size)
	}
	var key []byte
	err := s.locked(func() error {
		info, err := lstat(s.root, keyFile)
		if errors.Is(err, fs.ErrNotExist) {
			fresh := make([]byte, size)
			rand.Read(fresh)
			if err := s.write(keyFile, fresh); err != nil {
				clear(fresh)
				return err
			}
			key = fresh
			return nil
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%w %s: not a regular file", ErrCorrupt, keyFile)
		}
		raw, err := s.readSmall(keyFile)
		if err != nil {
			return err
		}
		if len(raw) != size {
			clear(raw)
			return fmt.Errorf("%w %s: %d bytes, not %d", ErrCorrupt, keyFile, len(raw), size)
		}
		key = raw
		return nil
	})
	if err != nil {
		return nil, err
	}
	return key, nil
}
