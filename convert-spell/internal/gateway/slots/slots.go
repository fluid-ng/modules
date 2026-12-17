// SPDX-License-Identifier: AGPL-3.0-or-later

// Package slots bounds the calls under way towards the core, whichever way they come: the MCP door
// and the modules' socket take their places from the same Slots. The core's socket for the gateway
// takes so many calls at once (ZCSNG_GATEWAY_MAX_CONCURRENT): the gateway never asks more of it,
// and one account never takes more than its share.
package slots

import "sync"

// The starting values: those of the Go core's socket for the gateway, and of one account.
const (
	InAll      = 16
	PerAccount = 4
)

// Slots counts the calls under way towards the core, in all and by account.
type Slots struct {
	inAll, perAccount int

	mu    sync.Mutex
	inUse int
	busy  map[string]int // by account
}

// New bounds the calls to inAll at once, and to perAccount for one account.
func New(inAll, perAccount int) *Slots {
	return &Slots{inAll: inAll, perAccount: perAccount, busy: map[string]int{}}
}

// Enter takes a place for the account, or says there is none: a call does not wait for one.
func (s *Slots) Enter(account string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inUse >= s.inAll || s.busy[account] >= s.perAccount {
		return false
	}
	s.inUse++
	s.busy[account]++
	return true
}

// Leave gives back the place Enter took.
func (s *Slots) Leave(account string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inUse--
	if s.busy[account]--; s.busy[account] <= 0 {
		delete(s.busy, account)
	}
}

// InUse counts the places taken, in all.
func (s *Slots) InUse() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inUse
}
