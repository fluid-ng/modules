// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

// asides keeps, for a moment and for one reading, the names of the columns of a file that an import left aside, until the page the import redirects to
// asks for them. An address can carry a number, never a text that somebody else chose: the names are read from here, by a random id, for the account that
// made the import, once.
type asides struct {
	mu    sync.Mutex
	items map[string]aside
}

type aside struct {
	owner string
	names []string
	until time.Time
}

const (
	asideLife = 2 * time.Minute
	asideMax  = 256 // in all: past it, the names are not kept and the page says the number alone
)

func newAsides() *asides { return &asides{items: map[string]aside{}} }

// put keeps names for owner and returns the id to read them by; "" when there is no room.
func (a *asides) put(owner string, names []string, now time.Time) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	for id, it := range a.items {
		if now.After(it.until) {
			delete(a.items, id)
		}
	}
	if len(a.items) >= asideMax || len(names) == 0 {
		return ""
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	id := hex.EncodeToString(b[:])
	a.items[id] = aside{owner: owner, names: names, until: now.Add(asideLife)}
	return id
}

// take reads the names of an id, once, when they were kept for owner and are still alive.
func (a *asides) take(owner, id string, now time.Time) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	it, ok := a.items[id]
	if !ok || it.owner != owner {
		return nil // another account's id is left where it is: its owner reads it
	}
	delete(a.items, id)
	if now.After(it.until) {
		return nil
	}
	return it.names
}
