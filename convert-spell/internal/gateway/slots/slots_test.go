// SPDX-License-Identifier: AGPL-3.0-or-later

package slots

import (
	"sync"
	"testing"
)

// An account takes its share and no more; the others take the rest, up to the bound in all; a
// place given back serves again.
func TestBounds(t *testing.T) {
	s := New(3, 2)
	if !s.Enter("a") || !s.Enter("a") {
		t.Fatal("the account's share refused")
	}
	if s.Enter("a") {
		t.Fatal("a third place for one account")
	}
	if !s.Enter("b") {
		t.Fatal("another account refused below the bound in all")
	}
	if s.Enter("c") || s.InUse() != 3 {
		t.Fatalf("past the bound in all: %d in use", s.InUse())
	}
	s.Leave("a")
	if !s.Enter("c") {
		t.Fatal("a place given back does not serve")
	}
	for _, a := range []string{"a", "b", "c"} {
		s.Leave(a)
	}
	if s.InUse() != 0 || len(s.busy) != 0 {
		t.Fatalf("left behind: %d, %v", s.InUse(), s.busy)
	}
}

// Many callers at once never hold more than the bound.
func TestConcurrent(t *testing.T) {
	s := New(16, 4)
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		most int
	)
	for i := range 200 {
		wg.Go(func() {
			account := string(rune('a' + i%10))
			if !s.Enter(account) {
				return
			}
			mu.Lock()
			most = max(most, s.InUse())
			mu.Unlock()
			s.Leave(account)
		})
	}
	wg.Wait()
	if most > 16 || s.InUse() != 0 {
		t.Fatalf("most %d, left %d", most, s.InUse())
	}
}
