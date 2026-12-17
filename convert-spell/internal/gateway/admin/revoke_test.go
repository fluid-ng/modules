// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

const appPassword = "abcdefghijklmnop" // a Zimbra application password: 16 letters

// storeWith opens a store whose domain example.org is open and in which each account is activated, then
// creates one grant per (account, name).
func storeWith(t *testing.T, grants ...[2]string) (*grant.Store, []*grant.Grant) {
	t.Helper()
	return storeIn(t, t.TempDir(), grants...)
}

func storeIn(t *testing.T, dir string, grants ...[2]string) (*grant.Store, []*grant.Grant) {
	t.Helper()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := grant.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenDomain("example.org", grant.DefaultPolicy()); err != nil {
		t.Fatal(err)
	}
	var made []*grant.Grant
	activated := map[string]bool{}
	for _, g := range grants {
		acc, name := g[0], g[1]
		addr := acc + "@example.org"
		if !activated[acc] {
			if err := s.Activate(acc, addr); err != nil {
				t.Fatal(err)
			}
			activated[acc] = true
		}
		_, gr, err := s.Create(grant.Terms{Account: acc, Address: addr, Name: name,
			Scopes: []tools.Scope{tools.ScopeSearch}, Caps: grant.DefaultCaps},
			[]byte(appPassword), grant.Span(grant.DefaultLifetime))
		if err != nil {
			t.Fatal(err)
		}
		made = append(made, gr)
	}
	return s, made
}

func finder(accounts ...Account) Finder {
	return func(key string) (Account, error) {
		for _, a := range accounts {
			if key == a.Name || key == a.ID || key == "alias-"+a.Name {
				return a, nil
			}
		}
		return Account{}, errors.New("no such account " + key)
	}
}

func left(t *testing.T, s *grant.Store) []string {
	t.Helper()
	all, _, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, g := range all {
		ids = append(ids, g.ID)
	}
	return ids
}

func TestRevokeByID(t *testing.T) {
	s, g := storeWith(t, [2]string{"a1", "one"}, [2]string{"a1", "two"})
	o, err := Revoke(s, RevokeRequest{ID: g[0].ID}, nil)
	if err != nil || len(o.Revoked) != 1 || o.Revoked[0].ID != g[0].ID || o.Address != "a1@example.org" {
		t.Fatalf("outcome %+v, err %v", o, err)
	}
	if ids := left(t, s); len(ids) != 1 || ids[0] != g[1].ID {
		t.Fatalf("left: %v", ids)
	}
	var none *NoGrantError
	if _, err := Revoke(s, RevokeRequest{ID: g[0].ID}, nil); !errors.As(err, &none) || none.ID != g[0].ID {
		t.Fatalf("a grant already removed: %v", err)
	}
}

func TestRevokeAccountByAnAlias(t *testing.T) {
	s, g := storeWith(t, [2]string{"a1", "one"}, [2]string{"a1", "two"}, [2]string{"a2", "other"})
	find := finder(Account{ID: "a1", Name: "a1@example.org"}, Account{ID: "a2", Name: "a2@example.org"})
	o, err := Revoke(s, RevokeRequest{Account: "alias-a1@example.org"}, find)
	if err != nil || len(o.Revoked) != 2 || o.Account == nil || o.Account.ID != "a1" || o.Address != "a1@example.org" {
		t.Fatalf("outcome %+v, err %v", o, err)
	}
	if o.Given != "alias-a1@example.org" {
		t.Fatalf("the address given: %q", o.Given)
	}
	if ids := left(t, s); len(ids) != 1 || ids[0] != g[2].ID {
		t.Fatalf("left: %v", ids)
	}
}

func TestRevokeAccountByNameKeepsTheOthers(t *testing.T) {
	s, g := storeWith(t, [2]string{"a1", "one"}, [2]string{"a1", "two"})
	find := finder(Account{ID: "a1", Name: "a1@example.org"})
	o, err := Revoke(s, RevokeRequest{Account: "a1@example.org", Name: "two"}, find)
	if err != nil || len(o.Revoked) != 1 || o.Revoked[0].ID != g[1].ID || o.Given != "" {
		t.Fatalf("outcome %+v, err %v", o, err)
	}
	if ids := left(t, s); len(ids) != 1 || ids[0] != g[0].ID {
		t.Fatalf("left: %v", ids)
	}
	// A name no grant of the account has removes nothing, and is not an error.
	if o, err := Revoke(s, RevokeRequest{Account: "a1@example.org", Name: "absent"}, find); err != nil || len(o.Revoked) != 0 {
		t.Fatalf("a name without a grant: %+v, %v", o, err)
	}
}

// An account the core cannot read: nothing is removed, and the error says so.
func TestRevokeAccountNotRead(t *testing.T) {
	s, g := storeWith(t, [2]string{"a1", "one"})
	var nr *AccountNotReadError
	o, err := Revoke(s, RevokeRequest{Account: "ghost@example.org"}, finder())
	if !errors.As(err, &nr) || len(o.Revoked) != 0 || o.Account != nil {
		t.Fatalf("outcome %+v, err %v", o, err)
	}
	if ids := left(t, s); len(ids) != 1 || ids[0] != g[0].ID {
		t.Fatalf("left: %v", ids)
	}
	if _, err := Revoke(s, RevokeRequest{Account: "not an address"}, finder()); err == nil || errors.As(err, &nr) {
		t.Fatalf("an address that does not normalize is refused before the core is asked: %v", err)
	}
}

func TestRevokeAll(t *testing.T) {
	s, _ := storeWith(t, [2]string{"a1", "one"}, [2]string{"a2", "two"})
	o, err := Revoke(s, RevokeRequest{All: true}, nil)
	if err != nil || len(o.Revoked) != 2 || o.Account != nil {
		t.Fatalf("outcome %+v, err %v", o, err)
	}
	if ids := left(t, s); len(ids) != 0 {
		t.Fatalf("left: %v", ids)
	}
}

func TestList(t *testing.T) {
	dir := t.TempDir()
	s, g := storeIn(t, dir, [2]string{"a1", "one"})
	l := List(s)
	if l.ListErr != nil || l.DoorErr != nil || l.Door == nil || len(l.Grants) != 1 || l.Grants[0].ID != g[0].ID || len(l.Problems) != 0 {
		t.Fatalf("listing %+v", l)
	}
	// A door that cannot be read leaves the grants listed, and says why.
	if err := os.WriteFile(filepath.Join(dir, "door.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	l = List(s)
	if l.DoorErr == nil || l.Door != nil || len(l.Grants) != 1 {
		t.Fatalf("a door unreadable: %+v", l)
	}
}

// A revocation of an account's grants by the kind of their credential removes the grants of that kind only.
func TestRevokeAccountByCredential(t *testing.T) {
	s, g := storeWith(t, [2]string{"a1", "app"})
	find := finder(Account{ID: "a1", Name: "a1@example.org"})
	_, sec, err := s.Create(grant.Terms{Account: "a1", Address: "a1@example.org", Name: "secret", Credential: grant.CredentialSecret,
		Scopes: []tools.Scope{tools.ScopeSearch}, Caps: grant.DefaultCaps}, []byte(appPassword), grant.Span(grant.DefaultLifetime))
	if err != nil {
		t.Fatal(err)
	}
	o, err := Revoke(s, RevokeRequest{Account: "a1@example.org", Credential: "app_password"}, find)
	if err != nil || len(o.Revoked) != 1 || o.Revoked[0].ID != g[0].ID {
		t.Fatalf("outcome %+v, err %v", o, err)
	}
	if ids := left(t, s); len(ids) != 1 || ids[0] != sec.ID {
		t.Fatalf("the grant with a secret must stay: %v", ids)
	}
	o, err = Revoke(s, RevokeRequest{Account: "a1@example.org", Credential: "mcp"}, find)
	if err != nil || len(o.Revoked) != 1 || o.Revoked[0].ID != sec.ID || len(left(t, s)) != 0 {
		t.Fatalf("outcome %+v, err %v", o, err)
	}
}
