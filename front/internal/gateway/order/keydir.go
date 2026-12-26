// SPDX-License-Identifier: AGPL-3.0-or-later

package order

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// KeyFile is the name, in the console's directory, of the public key it signs its orders with: the unpadded base64url of the
// 32 bytes, and a newline.
const KeyFile = "admin-order.pub"

// RunsAs is the account the service runs as. A variable for the tests only.
var RunsAs = os.Geteuid

// ReadEvery is the shortest time between two readings of the directory, whatever the identifiers asked for.
var ReadEvery = time.Second

// WriteKey publishes the console's public key in dir, for the gateway to read: written to a file of its own, then renamed over the
// key, so that the gateway sees the old file or the new, never half of one. The directory is the console's (0755), the file 0644.
func WriteKey(dir string, pub ed25519.PublicKey) error {
	f, err := os.CreateTemp(dir, ".admin-order-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // gone after the rename; the leftover of a failure otherwise
	if _, err := f.WriteString(b64.EncodeToString(pub) + "\n"); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0o644); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, KeyFile))
}

// ErrNoKey says the directory holds no key the service may trust yet: the socket answers 503 until the console writes it.
var ErrNoKey = errors.New("order: no public key of the console to read")

// KeyDir is the gateway's view of the console's directory. The console writes the key there and nothing else; the gateway reads
// it and cannot write it: both the directory and the file belong to another account than the one the service runs as, and no
// one else may write them. Safe for concurrent use.
type KeyDir struct {
	dir  string
	self int // the account the service runs as: a key it owns is not trusted, it could have written it
	want int // the account of the console, which must own the key and its directory; -1: any other than the service's
	now  func() time.Time

	mu   sync.Mutex
	pub  ed25519.PublicKey
	last time.Time
	err  error
}

// NewKeyDir reads the keys of dir, which the console writes.
func NewKeyDir(dir string) *KeyDir {
	return &KeyDir{dir: dir, self: RunsAs(), want: -1, now: time.Now}
}

// OwnedBy says the key and its directory must belong to the account uid, the console's: another owner is not trusted. Without it,
// any account but the service's is.
func (k *KeyDir) OwnedBy(uid int) *KeyDir {
	k.want = uid
	return k
}

// Key is the function a Verifier asks: the key whose identifier is kid. An identifier it does not hold makes it read the
// directory again, once a second at the most, however often it is asked: a new console pair is found without a restart, and a run
// of unknown identifiers does not make a run of readings.
func (k *KeyDir) Key(kid string) (ed25519.PublicKey, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.pub != nil && KeyID(k.pub) == kid {
		return k.pub, true
	}
	k.read()
	if k.pub != nil && KeyID(k.pub) == kid {
		return k.pub, true
	}
	return nil, false
}

// Ready says whether the service holds a key at all: ErrNoKey (with the cause) when it does not. It reads like Key does.
func (k *KeyDir) Ready() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.pub == nil {
		k.read()
	}
	if k.pub == nil {
		return fmt.Errorf("%w: %v", ErrNoKey, k.err)
	}
	return nil
}

// read replaces the key by the one in the file, when the last reading is old enough. A reading that fails leaves no key: one
// that is not trusted any more (changed owner, a mode that lets another write) is not kept. Under the lock.
func (k *KeyDir) read() {
	now := k.now()
	if !k.last.IsZero() && now.Sub(k.last) < ReadEvery {
		return
	}
	k.last = now
	pub, err := k.load()
	k.pub, k.err = pub, err
}

func (k *KeyDir) load() (ed25519.PublicKey, error) {
	di, err := os.Lstat(k.dir)
	if err != nil {
		return nil, err
	}
	if !di.IsDir() {
		return nil, errors.New("the key directory is not a directory")
	}
	if err := k.trusted(di, "directory"); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(k.dir, KeyFile), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("the key file is not a regular file")
	}
	if err := k.trusted(fi, "file"); err != nil {
		return nil, err
	}
	if du, fu := owner(di), owner(fi); du != fu {
		return nil, errors.New("the key file and its directory belong to different accounts")
	}
	raw, err := io.ReadAll(io.LimitReader(f, 129))
	if err != nil {
		return nil, err
	}
	if len(raw) > 128 {
		return nil, errors.New("the key file is too long")
	}
	for len(raw) > 0 && (raw[len(raw)-1] == '\n' || raw[len(raw)-1] == '\r') {
		raw = raw[:len(raw)-1]
	}
	pub, err := b64.DecodeString(string(raw))
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("the key file does not hold an Ed25519 public key")
	}
	return ed25519.PublicKey(pub), nil
}

// trusted: not owned by the service's own account, and writable by its owner alone.
func (k *KeyDir) trusted(fi os.FileInfo, what string) error {
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("the key %s may be written by its group or by others", what)
	}
	u := owner(fi)
	if u < 0 || u == k.self {
		return fmt.Errorf("the key %s belongs to the account the service runs as", what)
	}
	if k.want >= 0 && u != k.want {
		return fmt.Errorf("the key %s does not belong to the console's account", what)
	}
	return nil
}

func owner(fi os.FileInfo) int {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int(st.Uid)
	}
	return -1
}
