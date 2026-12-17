// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"errors"

	"github.com/fluid-ng/modules/front/internal/gateway/grant"
)

// RevokeRequest is a revocation of grants' files: one grant by its identifier, one account's grants (all of them, or the
// one of a name), or every grant. The caller checks that exactly one of ID, Account and All is set.
type RevokeRequest struct {
	ID      string
	Account string
	Name    string // with Account: the grant of this name only
	All     bool
	// Credential, with Account: the grants of that kind only (UsesSecret true for "mcp", false for "app_password"); empty: all.
	Credential string
}

// RevokeOutcome is what a revocation removed. Revoked are the grants whose files are removed; Unreadable says why a file
// removed by its identifier could not be read (its grant is then not in Revoked); Problems are the files left because they
// cannot be read; Account is the account read in the core, when the request named one; Given is the address the request
// gave, when it is not the account's name.
type RevokeOutcome struct {
	Revoked    []*grant.Grant
	Unreadable error
	Problems   []error
	Account    *Account
	Given      string
	// Address is the mailbox the grants were for: the account's name, or the address of the grant removed by its identifier.
	Address string
}

// NoGrantError: no grant has the identifier ID.
type NoGrantError struct{ ID string }

func (e *NoGrantError) Error() string { return "no grant " + e.ID }

// AccountNotReadError: the account named could not be read in the core, so nothing is removed.
type AccountNotReadError struct{ Err error }

func (e *AccountNotReadError) Error() string {
	return e.Err.Error() + "; nothing is removed"
}
func (e *AccountNotReadError) Unwrap() error { return e.Err }

// Revoke removes the files of the grants asked. An account is read in the core first (find), and its grants are those of its
// identifier, whatever address they were written for: an alias names the account it is an alias of. When the account cannot
// be read, nothing is removed. By its identifier, a file that cannot be read is removed too. The outcome is returned on
// an error as well: what was removed before it stopped is in it.
func Revoke(s *grant.Store, req RevokeRequest, find Finder) (RevokeOutcome, error) {
	var o RevokeOutcome
	var err error
	switch {
	case req.ID != "":
		var g *grant.Grant
		switch g, o.Unreadable, err = s.RevokeFile(req.ID); {
		case err != nil:
			if errors.Is(err, grant.ErrNotFound) {
				err = &NoGrantError{ID: req.ID}
			}
		case g != nil:
			o.Revoked, o.Address = append(o.Revoked, g), g.Address
		}
	case req.All:
		o.Revoked, err = s.RevokeAll()
	default:
		var a Account
		if a, o.Given, err = findAccount(req.Account, find); err != nil {
			break
		}
		o.Account, o.Address = &a, a.Name
		if req.Name == "" && req.Credential == "" {
			o.Revoked, o.Problems, err = s.RevokeAccount(a.ID)
			break
		}
		var all []*grant.Grant
		all, o.Problems, err = s.List()
		for _, g := range all {
			if g.Account != a.ID || req.Name != "" && g.Name != req.Name {
				continue
			}
			if req.Credential != "" && (req.Credential == "mcp") != g.UsesSecret() {
				continue
			}
			if _, err = s.Revoke(g.ID); err != nil {
				break
			}
			o.Revoked = append(o.Revoked, g)
			if req.Name != "" {
				break // an address has one grant of a name
			}
		}
	}
	return o, err
}

// findAccount reads in the core the account the administrator names. given is the address as normalized, when it is not the
// account's name.
func findAccount(name string, find Finder) (a Account, given string, err error) {
	n, err := grant.NormalizeAddress(name)
	if err != nil {
		return Account{}, "", err
	}
	if a, err = find(n); err != nil {
		return Account{}, "", &AccountNotReadError{Err: err}
	}
	if n != a.Name {
		given = n
	}
	return a, given, nil
}

// Listing is the store as the administrator sees it: every grant, the files left that cannot be read, and the door read after
// the files, so that a grant listed is in the activation the door then says.
type Listing struct {
	Grants   []*grant.Grant
	Problems []error
	// ListErr is an error of the listing itself; the grants are then not complete.
	ListErr error
	// Door is nil when it cannot be read, and DoorErr says why.
	Door    *grant.Door
	DoorErr error
}

// List reads the grants, then the door.
func List(s *grant.Store) Listing {
	var l Listing
	l.Grants, l.Problems, l.ListErr = s.List()
	if d, err := s.Door(); err != nil {
		l.DoorErr = err
	} else {
		l.Door = &d
	}
	return l
}
