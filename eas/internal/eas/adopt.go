// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"errors"
	"os"
	"sort"
	"sync"
)

// Adopt moves what is kept for a device, its registry line (with a pending wipe) and its sync state,
// from the name it was kept under to the account's own name. Before this version, a device that
// signed in by an alias, or by the account's name in another case, had both kept under the name it
// typed: the console, which asks under the account's name, saw no device, and a wipe it asked for
// never reached the phone.
//
// Nothing moves once the account's name has a line or a state for this device: the device has been
// seen under it since, and what is there is the newer. What stays under the old name is then left as
// it is, unread. Adopt says if something moved.
func (m *StateStore) Adopt(from, to, device string) (bool, error) {
	if from == to || device == "" {
		return false, nil
	}
	// Almost always, the device is known under the account's name already. That is read under the
	// registry's lock alone, without waiting for a command that holds the device's state.
	if known, err := m.known(to, device); err != nil || known {
		return false, err
	}
	fromState, toState := m.path(from, device), m.path(to, device)
	fromReg, toReg := m.regPath(from), m.regPath(to)
	// The state locks first, then the registry's, each pair in a fixed order: no other code holds two
	// of them at once, so two adoptions of the same device cannot wait on each other.
	unlock := m.lockInOrder(fromState, toState)
	defer unlock()
	unlockReg := m.lockInOrder(fromReg, toReg)
	defer unlockReg()

	target, err := m.readRegistry(toReg)
	if err != nil {
		return false, err
	}
	if _, ok := target.Devices[device]; ok {
		return false, nil
	}
	if found, err := exists(toState); err != nil || found {
		return false, err
	}
	old, err := m.readRegistry(fromReg)
	if err != nil {
		return false, err
	}
	line, hasLine := old.Devices[device]
	hasState, err := exists(fromState)
	if err != nil {
		return false, err
	}
	// The line, then the state, then the old line's removal. If the state's move fails, the device
	// starts its sync again, but a wipe pending on the line is not lost. If the removal fails, the old
	// line stays, unread.
	if hasLine {
		target.Devices[device] = line
		if err := writeJSON(toReg, target); err != nil {
			return false, err
		}
	}
	if hasState {
		if err := os.Rename(fromState, toState); err != nil {
			return hasLine, err
		}
	}
	if hasLine {
		delete(old.Devices, device)
		if len(old.Devices) == 0 {
			err = os.Remove(fromReg)
		} else {
			err = writeJSON(fromReg, old)
		}
	}
	return hasLine || hasState, err
}

// known says if the registry has a line for this device of the account.
func (m *StateStore) known(account, device string) (bool, error) {
	path := m.regPath(account)
	v := m.lock(path)
	v.Lock()
	defer v.Unlock()
	reg, err := m.readRegistry(path)
	if err != nil {
		return false, err
	}
	_, ok := reg.Devices[device]
	return ok, nil
}

// lockInOrder takes the locks of these paths in the order of their names, and returns what frees them.
func (m *StateStore) lockInOrder(paths ...string) func() {
	sort.Strings(paths)
	var held []*sync.Mutex
	for i, p := range paths {
		if i > 0 && p == paths[i-1] {
			continue
		}
		v := m.lock(p)
		v.Lock()
		held = append(held, v)
	}
	return func() {
		for i := len(held) - 1; i >= 0; i-- {
			held[i].Unlock()
		}
	}
}

func exists(path string) (bool, error) {
	_, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
