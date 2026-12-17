// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
)

// EAS keeps a state per device and per folder: this is what sets it apart from the front, which has
// none. SOGo holds it in a cache table; the POC writes it to one JSON file per device.
//
// The JSON keys are the French names of the first version, set by tags: files on a running server
// use them, so they do not follow the Go names.

// Device is what the server knows about a phone.
type Device struct {
	Key           string                 `json:"Cle"`      // FolderSync key
	Folders       map[string]Folder      `json:"Dossiers"` // hierarchy sent to the device
	PrevKey       string                 `json:"PrecCle"`  // previous key, with its hierarchy: the device may have lost the response
	PrevFolders   map[string]Folder      `json:"PrecDossiers"`
	Collections   map[string]*Collection `json:"Collections"`
	PingFolders   []string               `json:"PingDossiers"` // list of the last Ping, for an empty Ping
	PingHeartbeat int                    `json:"PingBattement"`
}

// Snapshot is the part of the state that changes with each response.
type Snapshot struct {
	Key     string            `json:"Cle"`     // Sync key
	Token   string            `json:"Jeton"`   // source token up to which changes have been collected
	Known   map[string]string `json:"Connus"`  // message on the device → its state (read, flagged); SOGo's SyncCache
	Pending []Change          `json:"Attente"` // changes collected, not yet sent: the response stops at WindowSize
}

// Change is a message to send to the device, or to remove from it.
type Change struct {
	ID      string `json:"ID"`
	Removed bool   `json:"Retire,omitempty"`
}

func (i Snapshot) clone() Snapshot {
	i.Known = maps.Clone(i.Known)
	i.Pending = slices.Clone(i.Pending)
	return i
}

// Collection is a folder a device synchronises.
//
// SOGo works out from the key it receives what to repair when a client has lost a response. Here,
// the state from before the last response stays in Prev: a key already used restores it, and the
// response is rebuilt identically.
type Collection struct {
	Snapshot
	Prev    *Snapshot `json:"Prec,omitempty"`
	Options Options   `json:"Options"`

	class string   // set for each request, from the folder
	who   identity // set for each request, from the login
}

// snapshots gives the current state and the one a replay would restore: what changes outside a Sync
// must apply to both.
func (c *Collection) snapshots() []*Snapshot {
	if c.Prev == nil {
		return []*Snapshot{&c.Snapshot}
	}
	return []*Snapshot{&c.Snapshot, c.Prev}
}

// Options are the preferences of a folder. A client does not repeat them with each request.
type Options struct {
	Body           string `json:"Corps"`      // body type: 1 text, 2 HTML, 4 MIME
	Truncation     int    `json:"Troncature"` // TruncationSize, in bytes; 0: see MIMETruncation
	MIMESupport    string `json:"MIMESupport"`
	MIMETruncation string `json:"MIMETroncature"`
	Filter         string `json:"Filtre"` // FilterType
}

// StateStore keeps the states, and serialises the requests of a same device.
type StateStore struct {
	dir   string
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// NewStateStore writes to this directory, created if needed.
func NewStateStore(dir string) (*StateStore, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &StateStore{dir: dir, locks: map[string]*sync.Mutex{}}, nil
}

func (m *StateStore) path(account, device string) string {
	h := sha256.Sum256([]byte(account + "\x00" + device))
	return filepath.Join(m.dir, hex.EncodeToString(h[:16])+".json")
}

func (m *StateStore) lock(path string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.locks[path]
	if v == nil {
		v = &sync.Mutex{}
		m.locks[path] = v
	}
	return v
}

// Open locks the device and reads its state. Calling release frees the lock; write saves the state
// first.
func (m *StateStore) Open(account, device string) (a *Device, write func() error, release func(), err error) {
	path := m.path(account, device)
	v := m.lock(path)
	v.Lock()
	a = &Device{Key: "0", Collections: map[string]*Collection{}}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		v.Unlock()
		return nil, nil, nil, err
	default:
		if err := json.Unmarshal(b, a); err != nil {
			v.Unlock()
			return nil, nil, nil, fmt.Errorf("unreadable device state: %w", err)
		}
	}
	return a, func() error { return writeJSON(path, a) }, v.Unlock, nil
}

// Read gives the state without keeping the lock: a Ping waits for a long time, and the device's
// other commands must not wait for it.
func (m *StateStore) Read(account, device string) (*Device, error) {
	a, _, release, err := m.Open(account, device)
	if err != nil {
		return nil, err
	}
	release()
	return a, nil
}

// writeJSON writes v to path atomically: a temporary file in the same directory, then a rename.
func writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".state-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// nextKey returns the key that follows this one.
func nextKey(key string) string {
	n, _ := strconv.Atoi(key)
	return strconv.Itoa(n + 1)
}
