// SPDX-License-Identifier: AGPL-3.0-or-later

// Package admin is the gateway's gestures for its administrator: open a domain, change its policy, close a domain or an
// account, open an account again. The command line calls them, and the administration socket will: one implementation,
// so that the two have the same rules. A gesture does what the store does and says what it found as data (notes, closures,
// the door as it is then, typed errors), never as text: each caller writes it in its own language. Auditing is the caller's:
// the command writes its intention before and its result after, around the gesture.
package admin

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/grant"
)

// Account is an account as the core reads it: its identifier, and its name (its primary address).
type Account struct{ ID, Name string }

// Finder reads an account in the core by one of its addresses or by its identifier. One it cannot read is an error:
// no gesture falls back to the address it was given.
type Finder func(key string) (Account, error)

// The verbs of a door gesture.
const (
	VerbOpen   = "open"
	VerbPolicy = "policy"
	VerbClose  = "close"
)

// DoorRequest is a door gesture: a domain or an account, never both nor neither, which the caller checks.
type DoorRequest struct {
	Verb            string // VerbOpen, VerbPolicy or VerbClose
	Domain, Account string
	// Policy is what opening a domain asks for.
	Policy grant.Policy
	// Change is what changing a domain's policy asks for: it receives the policy the domain has.
	Change func(grant.Policy) grant.Policy
}

// NoteKind says what a Note found.
type NoteKind int

// The notes a door gesture makes.
const (
	// NoteOtherAddress: Given is another address of the account Name, which the door keeps by its identifier ID.
	NoteOtherAddress NoteKind = iota + 1
	// NotePolicy: the policy of Domain is now After, it was Before.
	NotePolicy
	// NoteNotClosed: the account Name was not closed one by one: nothing to reopen.
	NoteNotClosed
	// NoteNotRead: the account ID, which grants or activations wrote as the addresses List, could not be read again in the
	// core (Err): its domain of today is not known.
	NoteNotRead
	// NoteMoved: the account Name (ID), written as List, was renamed into Domain: deactivated too.
	NoteMoved
	// NoteStayClosed: the accounts List, opened one by one by an older door, stay closed.
	NoteStayClosed
	// NoteDeactivated: the accounts List are deactivated too, with the domain.
	NoteDeactivated
	// NoteOpensOnActivation: the account opens once its user turns MCP on, in an open domain.
	NoteOpensOnActivation
)

// A Note is one thing a door gesture says to its administrator.
type Note struct {
	Kind          NoteKind
	Domain        string
	Given, Name   string
	ID            string
	List          []string
	Before, After grant.Policy
	Err           error
}

// DoorOutcome is what a door gesture did. Early are the notes made as it went, Late those after the closures; Closures
// what the gesture revoked, on an error too; Door the door as it is then, and DoorRead whether it could be read. Unread
// is an error that leaves the gesture done but incomplete (the accounts renamed into a domain just closed that the core
// could not be asked about).
type DoorOutcome struct {
	Early, Late []Note
	Closures    []grant.Closure
	Door        grant.Door
	DoorRead    bool
	Unread      error
}

// The typed errors of a door gesture. Each says itself in English; a caller that writes another language reads them with errors.As.

// NotOpenError: the domain is not open, and a policy cannot be changed.
type NotOpenError struct{ Domain string }

func (e *NotOpenError) Error() string { return e.Domain + " is not open" }

// AlreadyOpenError: the domain is open under another policy. Current is that policy, when the door could be read.
type AlreadyOpenError struct {
	Domain  string
	Current *grant.Policy
}

func (e *AlreadyOpenError) Error() string { return e.Domain + " is already open, under another policy" }

// NotReadError: the account to open or close could not be read in the core, so the door is not changed.
type NotReadError struct{ Err error }

func (e *NotReadError) Error() string { return "the account was not read: " + e.Err.Error() }
func (e *NotReadError) Unwrap() error { return e.Err }

// TooLargeError: closing the account one by one would make door.json too large.
type TooLargeError struct {
	Account string
	Err     error
}

func (e *TooLargeError) Error() string { return "the door is too large to close " + e.Account }
func (e *TooLargeError) Unwrap() error { return e.Err }

// DoorUnreadableError and GrantsUnreadableError: the accounts renamed into a closed domain are not read again.
type DoorUnreadableError struct {
	Domain string
	Err    error
}

func (e *DoorUnreadableError) Error() string { return "door unreadable: " + e.Err.Error() }
func (e *DoorUnreadableError) Unwrap() error { return e.Err }

// GrantsUnreadableError is the same for the grants' files.
type GrantsUnreadableError struct {
	Domain string
	Err    error
}

func (e *GrantsUnreadableError) Error() string { return "grants unreadable: " + e.Err.Error() }
func (e *GrantsUnreadableError) Unwrap() error { return e.Err }

// UnreadAccountsError: N accounts could not be read again in the core, perhaps renamed into Domain.
type UnreadAccountsError struct {
	N      int
	Domain string
}

func (e *UnreadAccountsError) Error() string {
	return fmt.Sprintf("%d account(s) not read again in the core, perhaps renamed into %s", e.N, e.Domain)
}

// Door does a door gesture on the store. Opening an account lifts its closure: it opens once its user activates MCP, in
// an open domain. A closure revokes the grants of what it closes; a domain closed also deactivates the accounts renamed
// into it since their grant or their activation, and revokes their grants (CloseMoved). When the account cannot be read,
// the door is not changed.
func Door(s *grant.Store, req DoorRequest, find Finder) (DoorOutcome, error) {
	var oc DoorOutcome
	var others []string
	var err error
	switch {
	case req.Verb == VerbPolicy:
		var before, after grant.Policy
		var c grant.Closure
		if before, after, c, err = s.ChangePolicy(req.Domain, req.Change); err == nil {
			oc.Early = append(oc.Early, Note{Kind: NotePolicy, Domain: req.Domain, Before: before, After: after})
		}
		oc.Closures = append(oc.Closures, c)
		if errors.Is(err, grant.ErrDomainNotOpen) {
			err = &NotOpenError{Domain: req.Domain}
		}
	case req.Domain != "" && req.Verb == VerbOpen:
		others, err = s.OpenDomain(req.Domain, req.Policy)
		if errors.Is(err, grant.ErrDomainOpen) {
			already := &AlreadyOpenError{Domain: req.Domain}
			if d, derr := s.DoorFor(""); derr == nil {
				p, _ := d.Policy(req.Domain)
				already.Current = &p
			}
			err = already
		}
	case req.Domain != "":
		var c grant.Closure
		c, err = s.CloseDomain(req.Domain)
		oc.Closures = append(oc.Closures, c)
		for _, a := range c.Deactivated {
			others = append(others, a.Address)
		}
		if err == nil {
			var moved []grant.Closure
			var notes []Note
			moved, notes, oc.Unread = CloseMoved(s, req.Domain, find)
			oc.Closures = append(oc.Closures, moved...)
			oc.Early = append(oc.Early, notes...)
		}
	default:
		var a Account
		var n string
		if n, err = grant.NormalizeAddress(req.Account); err != nil {
			break
		}
		if a, err = find(n); err != nil {
			// Open or close alike: an account that cannot be read is the same fact, and the same answer.
			err = &NotReadError{Err: err}
			break
		}
		if n != a.Name {
			oc.Early = append(oc.Early, Note{Kind: NoteOtherAddress, Given: n, Name: a.Name, ID: a.ID})
		}
		if req.Verb == VerbClose {
			var c grant.Closure
			c, err = s.CloseAccount(a.ID, a.Name)
			oc.Closures = append(oc.Closures, c)
			if errors.Is(err, grant.ErrTooLarge) {
				err = &TooLargeError{Account: a.Name, Err: err}
			}
			break
		}
		var wasClosed bool
		if wasClosed, err = s.ReopenAccount(a.ID, a.Name); err == nil && !wasClosed {
			oc.Early = append(oc.Early, Note{Kind: NoteNotClosed, Name: a.Name})
		}
	}
	if err != nil {
		return oc, err
	}
	switch {
	case req.Domain != "" && req.Verb == VerbOpen && len(others) > 0:
		oc.Late = append(oc.Late, Note{Kind: NoteStayClosed, List: others})
	case req.Domain != "" && req.Verb == VerbClose && len(others) > 0:
		oc.Late = append(oc.Late, Note{Kind: NoteDeactivated, List: others})
	case req.Account != "" && req.Verb == VerbOpen:
		oc.Late = append(oc.Late, Note{Kind: NoteOpensOnActivation})
	}
	d, err := s.Door()
	if err != nil {
		return oc, err
	}
	oc.Door, oc.DoorRead = d, true
	return oc, nil
}

// CloseMoved deactivates, by their identifier, the accounts now in a domain just closed that the door judged by
// another address: those of the live grants, and those activated, whose address written then is in another domain. It
// revokes their grants, as the closure of the domain does for its own accounts: reopening the domain gives none back,
// and each account opens again once its user activates MCP. Each is read in the core by its identifier. One that cannot
// be read is named, and never taken for an account outside the domain: the error says so. The closures it made are
// returned, on an error too.
func CloseMoved(s *grant.Store, domain string, find Finder) (closures []grant.Closure, notes []Note, _ error) {
	d, err := s.Door()
	if err != nil {
		return nil, nil, &DoorUnreadableError{Domain: domain, Err: err}
	}
	grants, _, err := s.List()
	if err != nil {
		return nil, nil, &GrantsUnreadableError{Domain: domain, Err: err}
	}
	// The addresses each account had when the door last judged it, by identifier.
	written := map[string][]string{}
	now := time.Now()
	for _, g := range grants {
		if g.Live(now) {
			written[g.Account] = append(written[g.Account], g.Address)
		}
	}
	for _, a := range d.Active {
		written[a.ID] = append(written[a.ID], a.Address)
	}
	var unread []string
	for _, id := range slices.Sorted(maps.Keys(written)) {
		if !slices.ContainsFunc(written[id], func(a string) bool { return DomainOf(a) != domain }) {
			continue // the closure of the domain took it, by every address it had
		}
		a, err := find(id)
		if err != nil {
			notes = append(notes, Note{Kind: NoteNotRead, ID: id, List: slices.Compact(slices.Sorted(slices.Values(written[id]))), Err: err})
			unread = append(unread, id)
			continue
		}
		if DomainOf(a.Name) != domain {
			continue
		}
		c, err := s.Deactivate(a.ID, grant.RevokedDomainClosed)
		closures = append(closures, c)
		if err != nil {
			return closures, notes, err
		}
		notes = append(notes, Note{Kind: NoteMoved, Domain: domain, Name: a.Name, ID: a.ID, List: slices.Compact(slices.Sorted(slices.Values(written[id])))})
	}
	if len(unread) > 0 {
		return closures, notes, &UnreadAccountsError{N: len(unread), Domain: domain}
	}
	return closures, notes, nil
}

// DomainOf is the domain of an address.
func DomainOf(address string) string { return address[strings.LastIndexByte(address, '@')+1:] }
