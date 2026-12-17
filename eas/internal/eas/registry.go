// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// The device state files are named by a hash of account+device, so an account's devices cannot be
// listed from them. The registry fills that gap: one file per account (named by a hash of the
// account, so the account is not in the clear on disk either), holding the devices seen for it. The
// console reads it to show an account's devices, and — later — to ask for one to be wiped. The
// account name is never written inside: the caller gives the account, and the hash finds the file.

// Registration is what the registry remembers of one device of an account.
type Registration struct {
	DeviceType string    `json:"Type"`    // DeviceType of the URL (e.g. iPhone), may be empty
	FirstSeen  time.Time `json:"Vu"`      // first request from this device
	LastSeen   time.Time `json:"Dernier"` // most recent request
	// Wipe is the remote wipe a console asked for that the device has not acknowledged yet: "" means
	// none. RequestWipe queues it (only WipeFull at 14.1), Provision delivers it, and ClearWipe removes
	// it once the device reports the wipe done.
	Wipe string `json:"Effacement,omitempty"`
}

// Registry is the devices of one account, by device id.
type Registry struct {
	Devices map[string]Registration `json:"Appareils"`
}

// Device is one line of a listing: the device id with what the registry knows of it.
type DeviceLine struct {
	DeviceID string
	Registration
}

const recordThrottle = time.Minute // a known device seen again this soon is not rewritten

func (m *StateStore) regPath(account string) string {
	h := sha256.Sum256([]byte("registre\x00" + account))
	return filepath.Join(m.dir, hex.EncodeToString(h[:16])+".reg.json")
}

func (m *StateStore) readRegistry(path string) (*Registry, error) {
	reg := &Registry{Devices: map[string]Registration{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return reg, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, reg); err != nil {
		return nil, fmt.Errorf("unreadable registry: %w", err)
	}
	if reg.Devices == nil {
		reg.Devices = map[string]Registration{}
	}
	return reg, nil
}

// Record notes that a device of an account has just spoken. It is best-effort and cheap: a device
// already seen within the throttle, with the same type, is left as it is, so most requests write
// nothing.
// cleanDeviceType keeps a device type fit to store and show: no control characters (it is
// device-controlled and reaches the registry, the console and the log), and at most 64 bytes.
func cleanDeviceType(s string) string {
	if len(s) > 64 {
		s = s[:64]
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

func (m *StateStore) Record(account, device, deviceType string) error {
	if device == "" {
		return nil
	}
	deviceType = cleanDeviceType(deviceType)
	path := m.regPath(account)
	v := m.lock(path)
	v.Lock()
	defer v.Unlock()
	reg, err := m.readRegistry(path)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	r, ok := reg.Devices[device]
	if ok && now.Sub(r.LastSeen) < recordThrottle && (deviceType == "" || r.DeviceType == deviceType) {
		return nil
	}
	if !ok {
		r.FirstSeen = now
	}
	if deviceType != "" {
		r.DeviceType = deviceType
	}
	r.LastSeen = now
	reg.Devices[device] = r
	return writeJSON(path, reg)
}

// Devices lists an account's devices, newest activity first. An account the registry has never seen
// yields an empty list, not an error.
func (m *StateStore) Devices(account string) ([]DeviceLine, error) {
	path := m.regPath(account)
	v := m.lock(path)
	v.Lock()
	defer v.Unlock()
	reg, err := m.readRegistry(path)
	if err != nil {
		return nil, err
	}
	lines := make([]DeviceLine, 0, len(reg.Devices))
	for id, r := range reg.Devices {
		lines = append(lines, DeviceLine{DeviceID: id, Registration: r})
	}
	sort.Slice(lines, func(i, j int) bool { return lines[i].LastSeen.After(lines[j].LastSeen) })
	return lines, nil
}

// Wipe kinds. A full wipe returns the phone to its factory state; an account-only wipe removes only
// this account. Account-only needs EAS 16.1 (MS-ASPROV AccountOnlyRemoteWipe), which this module does
// not speak, so RequestWipe refuses it outright until that lands.
//
// The values are data: the registry stores them as written ("Effacement"), and they stay so. The
// console may name them "full" and "account" (wipeKind).
const (
	WipeFull    = "complet"
	WipeAccount = "compte"
)

// wipeKind is the stored kind of a kind the console names, in English or as stored.
func wipeKind(k string) string {
	switch k {
	case "full":
		return WipeFull
	case "account":
		return WipeAccount
	}
	return k
}

// wipeName is the English name of a stored kind, as the console reads it: "full" or "account".
func wipeName(k string) string {
	switch k {
	case WipeFull:
		return "full"
	case WipeAccount:
		return "account"
	}
	return k
}

// ErrUnknownDevice reports a wipe asked for a device the registry has never seen.
var ErrUnknownDevice = errors.New("unknown device")

// ErrWipeKindLocked reports an account-only wipe, which needs EAS 16.1.
var ErrWipeKindLocked = errors.New("account-only remote wipe needs EAS 16.1")

// ErrBadWipeKind reports a wipe kind that is neither full nor account-only.
var ErrBadWipeKind = errors.New("unknown wipe kind")

// RequestWipe queues a wipe for a known device of an account. Only a full wipe works at 14.1;
// account-only is refused explicitly (ErrWipeKindLocked), not silently, until the module speaks 16.1.
func (m *StateStore) RequestWipe(account, device, kind string) error {
	kind = wipeKind(kind)
	switch kind {
	case WipeFull:
	case WipeAccount:
		return ErrWipeKindLocked
	default:
		return ErrBadWipeKind
	}
	path := m.regPath(account)
	v := m.lock(path)
	v.Lock()
	defer v.Unlock()
	reg, err := m.readRegistry(path)
	if err != nil {
		return err
	}
	r, ok := reg.Devices[device]
	if !ok {
		return ErrUnknownDevice
	}
	r.Wipe = kind
	reg.Devices[device] = r
	return writeJSON(path, reg)
}

// WipePending returns the wipe kind queued for a device, or "" if none.
func (m *StateStore) WipePending(account, device string) (string, error) {
	path := m.regPath(account)
	v := m.lock(path)
	v.Lock()
	defer v.Unlock()
	reg, err := m.readRegistry(path)
	if err != nil {
		return "", err
	}
	return reg.Devices[device].Wipe, nil
}

// ClearWipe removes a device's pending wipe, once the device has acknowledged it.
func (m *StateStore) ClearWipe(account, device string) error {
	path := m.regPath(account)
	v := m.lock(path)
	v.Lock()
	defer v.Unlock()
	reg, err := m.readRegistry(path)
	if err != nil {
		return err
	}
	if _, ok := reg.Devices[device]; !ok {
		return nil
	}
	// The wipe is acknowledged: a full wipe has reset the device, so it leaves the registry — the
	// console no longer lists a device that is gone. If it ever connects again (after the reset), the
	// next request records it afresh. (An account-only wipe, once 16.1 allows it, would instead keep
	// the device and clear only its flag.)
	delete(reg.Devices, device)
	return writeJSON(path, reg)
}
