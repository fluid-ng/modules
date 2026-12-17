// SPDX-License-Identifier: AGPL-3.0-or-later

package grant

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
)

// Each activation has its file, beside the door: activations/<digest>.json, its account and the
// grants made during it. The door's file keeps the domains and the closures alone, and stays small
// whatever the number of accounts active; a request reads its account's activation alone.
const activationsDir = "activations"

// activationFile is the file of the activation of the account of that identifier, named by a digest
// of the identifier: an identifier may hold any printable character, a slash included.
func activationFile(id string) string {
	sum := sha256.Sum256([]byte(id))
	return filepath.Join(activationsDir, hex.EncodeToString(sum[:])+".json")
}

// activation reads the activation of the account of that identifier: nil when it has none. One that
// cannot be read is an error: the door is closed for that account until the file is repaired or
// removed, which deactivates the account.
func (s *Store) activation(id string) (*Activation, error) {
	name := activationFile(id)
	raw, err := s.readSmall(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeActivation(filepath.Base(name), raw)
}

// decodeActivation reads an activation's file, strictly: its account as the door names one, under
// the name its identifier gives, and its grants as the store writes their identifiers, each once.
func decodeActivation(name string, raw []byte) (*Activation, error) {
	var a Activation
	if err := strictJSON(raw, &a); err != nil {
		return nil, fmt.Errorf("%w %s: %v", ErrCorrupt, name, err)
	}
	if n, err := namedAccount(a.ID, a.Address); err != nil || n != a.Account {
		return nil, fmt.Errorf("%w %s: account %q %q", ErrCorrupt, name, a.ID, a.Address)
	}
	if filepath.Base(activationFile(a.ID)) != name {
		return nil, fmt.Errorf("%w %s: the activation of another account (%s)", ErrCorrupt, name, a.ID)
	}
	listed := map[string]bool{}
	for _, id := range a.Grants {
		if !validID(id) || listed[id] {
			return nil, fmt.Errorf("%w %s: grant %q", ErrCorrupt, name, id)
		}
		listed[id] = true
	}
	return &a, nil
}

// UnreadableActivation is an activation's file that cannot be read, as Door names it: the account it
// holds stays closed until it is repaired, or removed, which deactivates that account.
type UnreadableActivation struct {
	Name string // its name under activations/
	Err  error  // why it cannot be read
}

func (u *UnreadableActivation) Error() string {
	return filepath.Join(activationsDir, u.Name) + ": " + u.Err.Error()
}

func (u *UnreadableActivation) Unwrap() error { return u.Err }

// ActivationUnreadable says whether the activation of the account of that identifier is one the door
// could not read: the account is closed, and its grants are refused.
func (d Door) ActivationUnreadable(account string) bool {
	name := filepath.Base(activationFile(account))
	return slices.ContainsFunc(d.Unreadable, func(err error) bool {
		u, ok := errors.AsType[*UnreadableActivation](err)
		return ok && u.Name == name
	})
}

// activations reads every activation, by address. One that cannot be read is named in problems, an
// *UnreadableActivation, and the others are still read: its account stays closed.
func (s *Store) activations() (out []Activation, problems []error, err error) {
	entries, err := s.readDir(activationsDir)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") || strings.HasPrefix(e.Name(), ".tmp-") {
			continue
		}
		name := filepath.Join(activationsDir, e.Name())
		raw, err := s.readSmall(name)
		var a *Activation
		if err == nil {
			a, err = decodeActivation(e.Name(), raw)
		}
		if err != nil {
			problems = append(problems, &UnreadableActivation{e.Name(), err})
			continue
		}
		out = append(out, *a)
	}
	slices.SortFunc(out, func(x, y Activation) int { return compareAccounts(x.Account, y.Account) })
	return out, problems, nil
}

// writeActivation writes an activation; the lock is held.
func (s *Store) writeActivation(a Activation) error {
	data, err := activationData(a)
	if err != nil {
		return err
	}
	return s.write(activationFile(a.ID), data)
}

// activationData is an activation's file, its grants sorted.
func activationData(a Activation) ([]byte, error) {
	a.Grants = slices.Sorted(slices.Values(a.Grants))
	return json.MarshalIndent(a, "", "\t")
}

// removeActivation removes the activation of an account, which may have none; the lock is held.
func (s *Store) removeActivation(id string) error {
	if err := s.remove(activationFile(id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// removeActivations removes every activation's file, the lock held.
func (s *Store) removeActivations() error {
	entries, err := s.readDir(activationsDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := s.root.Remove(filepath.Join(activationsDir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return s.syncDir(activationsDir)
}

// unlist takes a grant out of the activation of its account, the lock held, before its file goes:
// from then on it is refused, and its file put back serves nothing. An activation that cannot be
// read is left, whatever the error, a file corrupt or a read that failed: its account is closed
// while it stays so, since a request reads it too, and the grant's file goes all the same.
func (s *Store) unlist(account, id string) error {
	return s.unlistIf(account, func(g string) bool { return g == id })
}

// unlistAll takes every grant out of the activation of an account, the lock held.
func (s *Store) unlistAll(account string) error {
	return s.unlistIf(account, func(string) bool { return true })
}

// unlistAnywhere takes a grant out of whichever activation lists it, the lock held: its file cannot
// be read, and its account is not known.
func (s *Store) unlistAnywhere(id string) error {
	active, _, err := s.activations()
	if err != nil {
		return err
	}
	for _, a := range active {
		if slices.Contains(a.Grants, id) {
			if err := s.unlist(a.ID, id); err != nil {
				return err
			}
		}
	}
	return nil
}

// unlistIf takes out of the activation of an account the grants drop names, the lock held.
func (s *Store) unlistIf(account string, drop func(string) bool) error {
	a, err := s.activation(account)
	if err != nil || a == nil { // any error, as unlist says: the account stays closed

		return nil
	}
	n := len(a.Grants)
	if a.Grants = slices.DeleteFunc(a.Grants, drop); len(a.Grants) == n {
		return nil
	}
	return s.writeActivation(*a)
}
