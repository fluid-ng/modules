// SPDX-License-Identifier: AGPL-3.0-or-later

package modules

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
)

// The other refusals of a module, beside ErrManifest and ErrSignature.
var (
	ErrCore   = errors.New("modules: the module does not work with this API")
	ErrBinary = errors.New("modules: the binary is refused")
	ErrUser   = errors.New("modules: the module's user is refused")
)

// fileRules are what the binary and every directory on its path must hold to: owned by owner,
// and written by no one else. The walk up stops at top. Outside the tests, root and /.
type fileRules struct {
	owner int
	top   string
}

var system = fileRules{owner: 0, top: "/"}

// Vouch checks a module, at activation, at start and every hour: the signature of module.json
// by a trusted key, before anything of it is decoded; the manifest; the API's version within its
// core range; and its binary. It gives the manifest; any refusal is one of the package's errors.
func Vouch(manifest, sig []byte, trusted []Key) (Manifest, error) {
	return system.vouch(manifest, sig, trusted)
}

func (fr fileRules) vouch(manifest, sig []byte, trusted []Key) (Manifest, error) {
	if err := Verify(manifest, sig, trusted); err != nil {
		return Manifest{}, err
	}
	m, err := Decode(manifest)
	if err != nil {
		return Manifest{}, err
	}
	if !m.Core.Holds(APIVersion) {
		return Manifest{}, fmt.Errorf("%w: its range does not hold %s", ErrCore, APIVersion)
	}
	if err := fr.checkBinary(m.Binary, m.BinarySHA); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// CheckBinary checks the binary a manifest names, as Vouch does: a regular file, not a link,
// owned by root and written by no one else, whose SHA-256 is binary_sha256; every directory from
// / down to it owned by root and written by no one else.
func CheckBinary(m Manifest) error { return system.checkBinary(m.Binary, m.BinarySHA) }

func (fr fileRules) checkBinary(name string, want [32]byte) error {
	if err := fr.checkDirs(filepath.Dir(name)); err != nil {
		return err
	}
	f, err := os.OpenFile(name, os.O_RDONLY|noFollow|noBlock, 0)
	if err != nil {
		return fmt.Errorf("%w: it does not open", ErrBinary)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("%w: it does not open", ErrBinary)
	}
	if err := fr.owned(info, false); err != nil {
		return err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("%w: it does not read", ErrBinary)
	}
	if got := h.Sum(nil); string(got) != string(want[:]) {
		return fmt.Errorf("%w: its SHA-256 is not binary_sha256", ErrBinary)
	}
	return nil
}

// checkDirs checks dir and each directory above it, up to top.
func (fr fileRules) checkDirs(dir string) error {
	for d := dir; ; {
		info, err := os.Lstat(d)
		if err != nil {
			return fmt.Errorf("%w: a directory of its path does not open", ErrBinary)
		}
		if err := fr.owned(info, true); err != nil {
			return err
		}
		if d == fr.top {
			return nil
		}
		parent := filepath.Dir(d)
		if parent == d {
			return fmt.Errorf("%w: its path is not under %s", ErrBinary, fr.top)
		}
		d = parent
	}
}

// owned checks a file or a directory: of its kind, not a link, owned by fr.owner, and written by
// no group nor other.
func (fr fileRules) owned(info os.FileInfo, dir bool) error {
	what := "the binary"
	if dir {
		what = "a directory of its path"
	}
	switch {
	case dir && !info.IsDir(), !dir && !info.Mode().IsRegular():
		return fmt.Errorf("%w: %s is not of its kind", ErrBinary, what)
	case info.Mode().Perm()&0o022 != 0:
		return fmt.Errorf("%w: %s may be written by its group or others", ErrBinary, what)
	}
	uid, ok := ownerOf(info)
	if !ok || uid != fr.owner {
		return fmt.Errorf("%w: %s is not root's", ErrBinary, what)
	}
	return nil
}

// CheckUser resolves the manifest's user to its uid, and refuses one that is not the module's
// own (a ticket is judged by the uid of the call that bears it): root, or any uid of taken,
// which gives whose it is: the gateway's, the front's, each other active module's.
func CheckUser(m Manifest, lookup func(name string) (int, error), taken map[int]string) (int, error) {
	uid, err := lookup(m.User)
	switch {
	case err != nil:
		return 0, fmt.Errorf("%w: %s does not resolve", ErrUser, m.User)
	case uid == 0:
		return 0, fmt.Errorf("%w: %s is root", ErrUser, m.User)
	}
	if who, ok := taken[uid]; ok {
		return 0, fmt.Errorf("%w: %s has the uid of %s", ErrUser, m.User, who)
	}
	return uid, nil
}

// LookupUID is the system's lookup of a user's uid by its name.
func LookupUID(name string) (int, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(u.Uid)
}
