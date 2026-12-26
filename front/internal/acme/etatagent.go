// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmegestes"
	"github.com/fluid-ng/modules/front/internal/dialect"
)

// The agent's state, etat.json in its StateDirectory (docs/admin/certificats.md, § 3.2): what must
// outlive a restart of the agent. It holds no key and no token. It is rewritten whole at each change,
// or not at all, and read strictly: a state the agent does not understand stops it, rather than be
// taken for an empty one.

const (
	stateFile = "etat.json"
	// stateVersion: the version this agent writes, with the present names of its keys. It reads
	// formerStateVersion (the same state under the former, French names) and oldStateVersion too, and
	// refuses any other. A state read in the old version keeps it, and its former names, at every write,
	// until the timer takes it over (passage.go) or an order deploys: the agent of 0.8.3 does not start
	// on the new one (§ 3.2). A state of formerStateVersion is written in stateVersion at its first
	// write, and its file is kept beside as etat.json.v2, for a return by hand.
	stateVersion       = 3
	formerStateVersion = 2
	oldStateVersion    = 1
	// maxStateSize bounds etat.json.
	maxStateSize = 1 << 20
	// maxIssued bounds the history kept for the limit: more than SameSetMax per set, for a few sets.
	maxIssued = 64
)

// State is etat.json.
type State struct {
	Version int `json:"version"`
	// Window is the nightly window of the restart.
	Window Window `json:"window" former:"fenetre"`
	// Restart is the restart of LDAP and mailboxd a deploy left for the window, if any.
	Restart *Restart `json:"restart,omitempty" former:"redemarrage"`
	// Issued: the certificates obtained within SameSetPeriod, for the limit (§ 6.4).
	Issued []Issued `json:"issued,omitempty" former:"obtenus"`
	// Accounts: the ACME account of each environment, once registered (§ 6.1). Its key is beside,
	// in its own file (AccountKey), never here.
	Accounts map[string]Account `json:"accounts,omitempty" former:"comptes"`
	// Renewal is the record of the agent's last certificate (§ 6.5), from version 2 on.
	Renewal *Renewal `json:"renewal,omitempty" former:"renouvellement"`
}

// NewState is the state of an agent that has done nothing yet.
func NewState() State { return State{Version: stateVersion, Window: DefaultWindow} }

// check: a state this agent may act on.
func (st *State) check() error {
	switch {
	case st.Version != stateVersion && st.Version != formerStateVersion && st.Version != oldStateVersion:
		return fmt.Errorf("version %d, the agent reads %d, %d and %d", st.Version, oldStateVersion, formerStateVersion, stateVersion)
	case st.Version == oldStateVersion && st.Renewal != nil:
		return fmt.Errorf("version %d with a renewal, which exists only from %d on", st.Version, stateVersion)
	}
	if err := st.Window.Check(); err != nil {
		return err
	}
	if r := st.Renewal; r != nil {
		if err := r.check(); err != nil {
			return fmt.Errorf("renewal: %w", err)
		}
	}
	if r := st.Restart; r != nil && (r.Since.IsZero() || r.Expires.IsZero()) {
		return errors.New("a pending restart without its date or without the old certificate's expiry")
	}
	if r := st.Restart; r != nil && r.Cert != "" && !fingerprintHex.MatchString(r.Cert) {
		return fmt.Errorf("a pending restart whose expected fingerprint, %.80q, is not one", r.Cert)
	}
	if len(st.Issued) > maxIssued {
		return fmt.Errorf("%d certificates in the history, at most %d", len(st.Issued), maxIssued)
	}
	for _, h := range st.Issued {
		if h.At.IsZero() {
			return errors.New("a certificate of the history without its date")
		}
		if err := acmegestes.CheckNames(h.Names); err != nil {
			return err
		}
	}
	for env, a := range st.Accounts {
		if _, err := (Directories{}).URL(env); err != nil {
			return fmt.Errorf("account: %w", err)
		}
		if err := a.check(); err != nil {
			return fmt.Errorf("account %s: %w", env, err)
		}
	}
	return nil
}

// Record adds a certificate obtained at, and forgets those the limit no longer counts at that time.
func (st *State) Record(names []string, at time.Time) {
	st.Issued = slices.DeleteFunc(st.Issued, func(h Issued) bool { return !h.At.After(at.Add(-SameSetPeriod)) })
	st.Issued = append(st.Issued, Issued{Names: slices.Clone(names), At: at})
	if n := len(st.Issued) - maxIssued; n > 0 {
		st.Issued = slices.Delete(st.Issued, 0, n)
	}
}

// StateStore is the agent's StateDirectory (fluid-ng-acme, 0700).
type StateStore struct {
	Dir string
}

// stateDir: a directory of the agent's user, closed to every other.
func stateDir(p string) error {
	fi, err := os.Lstat(p)
	if err != nil {
		return fmt.Errorf("Agent state: %w", err)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	switch {
	case !fi.IsDir():
		return fmt.Errorf("Agent state: %s is not a directory.", p)
	case fi.Mode().Perm()&0o077 != 0:
		return fmt.Errorf("Agent state: %s is open to others (%04o); it must be 0700.", p, fi.Mode().Perm())
	case !ok || int(st.Uid) != os.Geteuid():
		return fmt.Errorf("Agent state: %s does not belong to the agent's user.", p)
	}
	return nil
}

// Load reads etat.json. Missing, it is NewState(). Anything else that is not a whole state of this
// version is an error.
func (s *StateStore) Load() (State, error) {
	if err := stateDir(s.Dir); err != nil {
		return State{}, err
	}
	p := filepath.Join(s.Dir, stateFile)
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return NewState(), nil
	}
	if err != nil {
		return State{}, fmt.Errorf("Agent state: %w", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return State{}, fmt.Errorf("Agent state: %w", err)
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o077 != 0 {
		return State{}, fmt.Errorf("Agent state: %s must be a regular file with mode 0600.", p)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxStateSize+1))
	if err != nil {
		return State{}, fmt.Errorf("Agent state: %w", err)
	}
	if len(b) > maxStateSize {
		return State{}, fmt.Errorf("Agent state: %s exceeds %d bytes.", p, maxStateSize)
	}
	// The version says the names: the keys follow it. A state of the former versions has the former
	// names only, one of the present version the present names only, and a mix is refused.
	var head struct {
		Version int `json:"version"`
	}
	// The file must end with its object: More would let a stray "]" or "}" through.
	var one json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(&one); err != nil {
		return State{}, fmt.Errorf("Agent state: %s unreadable: %w", p, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return State{}, fmt.Errorf("Agent state: %s holds something after its object.", p)
	}
	_ = json.Unmarshal(one, &head)
	mode := dialect.Present
	if head.Version == oldStateVersion || head.Version == formerStateVersion {
		mode = dialect.Former
	}
	var st State
	if err := dialect.Unmarshal(one, &st, mode, true); err != nil {
		return State{}, fmt.Errorf("Agent state: %s unreadable: %w", p, err)
	}
	if mode == dialect.Former {
		st.Accounts = accountsIn(st.Accounts, dialect.PresentWord)
	}
	if err := st.check(); err != nil {
		return State{}, fmt.Errorf("Agent state: %s refused: %w", p, err)
	}
	return st, nil
}

// accountsIn gives the accounts under the names of the environments in the words of word: they are the keys
// of the map, which the dialect does not rename.
func accountsIn(in map[string]Account, word func(vocab, w string) string) map[string]Account {
	if in == nil {
		return nil
	}
	out := make(map[string]Account, len(in))
	for env, a := range in {
		out[word("env", env)] = a
	}
	return out
}

// keepFormer keeps the file of the state as it is, when it is of an earlier version than the one written and
// nothing is kept yet: etat.json.v1 or etat.json.v2, in 0600, written whole, synced, then renamed. Nobody
// reads it; it is there for a return by hand to the agent that wrote it.
func (s *StateStore) keepFormer() error {
	cur, err := os.ReadFile(filepath.Join(s.Dir, stateFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("Agent state: %w", err)
	}
	var head struct {
		Version int `json:"version"`
	}
	if json.Unmarshal(cur, &head) != nil || (head.Version != formerStateVersion && head.Version != oldStateVersion) {
		return nil
	}
	keep := filepath.Join(s.Dir, stateFile+".v"+strconv.Itoa(head.Version))
	if _, err := os.Lstat(keep); err == nil {
		return nil
	}
	tmp := keep + ".tmp"
	if err := writeSynced(tmp, cur); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("Agent state: %w", err)
	}
	if err := os.Rename(tmp, keep); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("Agent state: %w", err)
	}
	return nil
}

// writeSynced writes data to a new file in 0600 and has it reach the disk before the file is renamed.
func writeSynced(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Save writes etat.json whole, in 0600, or leaves the previous one: a temporary file, synced, renamed
// over it, then the directory synced.
func (s *StateStore) Save(st State) error {
	if err := st.check(); err != nil {
		return fmt.Errorf("Agent state: refused before writing: %w", err)
	}
	if err := stateDir(s.Dir); err != nil {
		return err
	}
	// The former versions keep their names: the one of 0.8.3 stays readable until the timer takes it over.
	// The state of formerStateVersion goes to the present one, its file kept beside.
	if st.Version != oldStateVersion {
		if err := s.keepFormer(); err != nil {
			return err
		}
		if st.Version == formerStateVersion {
			st.Version = stateVersion
		}
	}
	if st.Version == oldStateVersion {
		st.Accounts = accountsIn(st.Accounts, dialect.FormerWord)
	}
	b, err := dialect.Marshal(st, st.Version == oldStateVersion)
	if err != nil {
		return err
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, b, "", "  "); err != nil {
		return err
	}
	b = append(indented.Bytes(), '\n')
	if len(b) > maxStateSize {
		return fmt.Errorf("Agent state: %d bytes, at most %d.", len(b), maxStateSize)
	}
	var suffix [16]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return err
	}
	tmp := filepath.Join(s.Dir, "."+stateFile+"."+hex.EncodeToString(suffix[:]))
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("Agent state: %w", err)
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, filepath.Join(s.Dir, stateFile))
	}
	if err != nil {
		os.Remove(tmp)
		return fmt.Errorf("Agent state: %w", err)
	}
	d, err := os.Open(s.Dir)
	if err != nil {
		return fmt.Errorf("Agent state: %w", err)
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("Agent state: %w", err)
	}
	return nil
}
