// SPDX-License-Identifier: AGPL-3.0-or-later

package grant

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// listed are the grants the door lists in the activation of an account.
func listed(t *testing.T, s *Store, account string) []string {
	t.Helper()
	d, err := s.Door()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(d.Active, activeID(account))
	if i < 0 {
		return nil
	}
	return d.Active[i].Grants
}

// A grant serves during the activation it was made in, and never after: an account deactivated,
// then activated again, finds none of its grants, whatever is left in the store. The clock never
// moves: every event falls in the same second, and none is told apart by its date.
func TestActivationServesItsOwnGrants(t *testing.T) {
	s, c := testStore(t) // acc-a activated at start
	named := func(name string) Terms {
		terms := testTerms()
		terms.Name = name
		return terms
	}
	// Made in the second of the activation: served.
	before, g := create(t, s, named("Avant"))
	checkAccepted(t, s, before.Reveal(), anywhere)
	if got := listed(t, s, "acc-a"); !slices.Equal(got, []string{g.ID}) {
		t.Fatalf("listed %q", got)
	}
	raw, err := os.ReadFile(s.path(g.ID))
	if err != nil {
		t.Fatal(err)
	}
	// A second file, which a closure would not see.
	hidden, h := create(t, s, named("Caché"))
	away := s.path(h.ID) + ".ailleurs"
	if err := os.Rename(s.path(h.ID), away); err != nil {
		t.Fatal(err)
	}

	// Deactivated, then activated again, in the same second: the first file put back, the second
	// found again, both are refused, and a renewal does not bring them back.
	if c, err := s.Deactivate("acc-a", RevokedDeactivated); err != nil || len(c.Revoked) != 1 || c.Revoked[0].ID != g.ID {
		t.Fatalf("%+v %v", c, err)
	}
	if err := s.Activate("acc-a", "a@example.org"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.path(g.ID), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(away, s.path(h.ID)); err != nil {
		t.Fatal(err)
	}
	checkRefused(t, s, before.Reveal(), anywhere, ReasonBeforeActivation, g.ID)
	checkRefused(t, s, hidden.Reveal(), anywhere, ReasonBeforeActivation, h.ID)
	for _, id := range []string{g.ID, h.ID} {
		if _, err := s.Renew(id, "acc-a", Span(DefaultLifetime)); !errors.Is(err, ErrNotLive) {
			t.Errorf("%s renewed: %v", id, err)
		}
	}
	if !s.now().Equal(start) {
		t.Fatal("the clock moved")
	}

	// Made after the activation, in its second still: served, beside the refused ones.
	after, a := create(t, s, named("Après"))
	checkAccepted(t, s, after.Reveal(), anywhere)
	checkRefused(t, s, before.Reveal(), anywhere, ReasonBeforeActivation, g.ID)
	if got := listed(t, s, "acc-a"); !slices.Equal(got, []string{a.ID}) {
		t.Fatalf("listed %q", got)
	}
	if _, err := s.Renew(a.ID, "acc-a", Span(DefaultLifetime)); err != nil {
		t.Fatal(err)
	}

	// Activated again while active, at another address of an open domain: the activation goes on.
	if _, err := s.OpenDomain("other.example", DefaultPolicy()); err != nil {
		t.Fatal(err)
	}
	if err := s.Activate("acc-a", "renamed@other.example"); err != nil {
		t.Fatal(err)
	}
	checkAccepted(t, s, after.Reveal(), anywhere)
	if got := listed(t, s, "acc-a"); !slices.Equal(got, []string{a.ID}) {
		t.Fatalf("listed %q", got)
	}

	// Later, the clock moving on, nothing changes.
	c.t = c.t.Add(time.Hour)
	checkAccepted(t, s, after.Reveal(), anywhere)
	checkRefused(t, s, hidden.Reveal(), anywhere, ReasonBeforeActivation, h.ID)
}

// A grant made under the door's first format is in no activation: once its user activates MCP, it is
// refused all the same, and a new one serves.
func TestFirstFormatGrantNeverServes(t *testing.T) {
	s, _ := testStore(t)
	old, g := create(t, s, testTerms())
	if err := os.WriteFile(s.doorPath(), []byte(`{"domains":["example.org"],"accounts_by_id":[{"id":"acc-a","address":"a@example.org"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	checkRefused(t, s, old.Reveal(), anywhere, ReasonDoor, g.ID)
	if err := s.Activate("acc-a", "a@example.org"); err != nil {
		t.Fatal(err)
	}
	checkRefused(t, s, old.Reveal(), anywhere, ReasonBeforeActivation, g.ID)
	if _, err := s.Renew(g.ID, "acc-a", Span(DefaultLifetime)); !errors.Is(err, ErrNotLive) {
		t.Fatalf("renewed: %v", err)
	}
	// The refusal names the grant's account, for the alert: its secret was right. A wrong secret
	// learns nothing.
	_, _, err := s.Check(old.Reveal(), anywhere)
	if r, ok := errors.AsType[*Refusal](err); !ok || r.Account != (Account{ID: "acc-a", Address: "a@example.org"}) || r.Name != g.Name {
		t.Fatalf("%+v", err)
	}
	wrong := Token{ID: g.ID, secret: NewToken().secret}
	_, _, err = s.Check(wrong.Reveal(), anywhere)
	if r, ok := errors.AsType[*Refusal](err); !ok || r.Reason != ReasonSecret || r.Account != (Account{}) || r.Name != "" {
		t.Fatalf("%+v", err)
	}
	terms := testTerms()
	terms.Name = "Nouveau"
	tok, _ := create(t, s, terms)
	checkAccepted(t, s, tok.Reveal(), anywhere)
}

// A revoked grant leaves its activation's list at once: its file put back, from a backup or by
// hand, serves nothing, whichever command revoked it. A file gone without a revocation is forgotten
// at the account's next grant.
func TestRevokedGrantNeverServesAgain(t *testing.T) {
	s, _ := testStore(t)
	n := 0
	made := func() (Token, *Grant, []byte) {
		t.Helper()
		n++
		terms := testTerms()
		terms.Name = fmt.Sprintf("Essai %d", n)
		tok, g := create(t, s, terms)
		raw, err := os.ReadFile(s.path(g.ID))
		if err != nil {
			t.Fatal(err)
		}
		return tok, g, raw
	}
	putBack := func(why string, tok Token, g *Grant, raw []byte) {
		t.Helper()
		if slices.Contains(listed(t, s, "acc-a"), g.ID) {
			t.Fatalf("%s: still listed", why)
		}
		if err := os.WriteFile(s.path(g.ID), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		checkRefused(t, s, tok.Reveal(), anywhere, ReasonBeforeActivation, g.ID)
		if s.Holds(g.ID) {
			t.Fatalf("%s: held", why)
		}
		if _, err := s.Renew(g.ID, "acc-a", Span(DefaultLifetime)); !errors.Is(err, ErrNotLive) {
			t.Fatalf("%s: renewed: %v", why, err)
		}
		os.Remove(s.path(g.ID))
	}
	kept, _, _ := made()
	for why, revoke := range map[string]func(*Grant) error{
		"Revoke":   func(g *Grant) error { _, err := s.Revoke(g.ID); return err },
		"RevokeOf": func(g *Grant) error { _, err := s.RevokeOf(g.ID, "acc-a"); return err },
		"RevokeFile": func(g *Grant) error {
			_, why, err := s.RevokeFile(g.ID)
			return errors.Join(why, err)
		},
		// Its file unreadable, its account is not known: the activation that lists it is found.
		"RevokeFile, unreadable": func(g *Grant) error {
			os.WriteFile(s.path(g.ID), []byte("{"), 0o600)
			if _, why, err := s.RevokeFile(g.ID); why == nil || err != nil {
				return fmt.Errorf("%v %v", why, err)
			}
			return nil
		},
	} {
		tok, g, raw := made()
		checkAccepted(t, s, tok.Reveal(), anywhere)
		if err := revoke(g); err != nil {
			t.Fatalf("%s: %v", why, err)
		}
		putBack(why, tok, g, raw)
	}
	checkAccepted(t, s, kept.Reveal(), anywhere)
	for why, revoke := range map[string]func() error{
		"RevokeAccount": func() error { _, _, err := s.RevokeAccount("acc-a"); return err },
		"RevokeAll":     func() error { _, err := s.RevokeAll(); return err },
	} {
		tok, g, raw := made()
		if err := revoke(); err != nil {
			t.Fatalf("%s: %v", why, err)
		}
		if got := listed(t, s, "acc-a"); len(got) != 0 {
			t.Fatalf("%s: listed %q", why, got)
		}
		putBack(why, tok, g, raw)
	}

	// Gone without a revocation, a file stays listed until the account's next grant.
	_, gone, _ := made()
	os.Remove(s.path(gone.ID))
	if got := listed(t, s, "acc-a"); !slices.Equal(got, []string{gone.ID}) {
		t.Fatalf("listed %q", got)
	}
	_, next, _ := made()
	if got := listed(t, s, "acc-a"); !slices.Equal(got, []string{next.ID}) {
		t.Fatalf("listed %q", got)
	}
}

// Each activation is in its own file, named by a digest of its account's identifier, which the file
// holds in clear. A file under the name of another account's, or written otherwise than the store
// writes it, is refused: its account alone is closed, and a full reading names the file.
func TestActivationFiles(t *testing.T) {
	s, _ := testStore(t) // acc-a active
	tok, g := create(t, s, testTerms())
	// Any printable identifier names a file of the directory, a slash or a dot included.
	odd := []string{"acc/../b", "../../x", `a\b`, "."}
	for _, id := range odd {
		if err := s.Activate(id, "odd@example.org"); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(filepath.Join(s.dir, activationsDir))
	if err != nil || len(entries) != 1+len(odd) {
		t.Fatalf("%v %v", entries, err)
	}
	named := regexp.MustCompile(`^[0-9a-f]{64}\.json$`)
	for _, e := range entries {
		if !named.MatchString(e.Name()) || !e.Type().IsRegular() {
			t.Fatalf("activation file %q", e.Name())
		}
	}
	if d, err := s.Door(); err != nil || len(d.Active) != 1+len(odd) || len(d.Unreadable) != 0 {
		t.Fatalf("%+v %v", d, err)
	}
	if raw, _ := os.ReadFile(s.doorPath()); bytes.Contains(raw, []byte("acc-a")) || bytes.Contains(raw, []byte("odd@")) {
		t.Fatalf("the door's file names an account: %s", raw)
	}

	// The file of acc-a under the name of another's: refused for that one, acc-a still served.
	path := func(id string) string { return filepath.Join(s.dir, activationFile(id)) }
	mine, _ := os.ReadFile(path("acc-a"))
	if err := os.WriteFile(path(odd[0]), mine, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DoorFor(odd[0]); !errors.Is(err, ErrCorrupt) || !strings.Contains(err.Error(), "the activation of another account (acc-a)") {
		t.Fatalf("%v", err)
	}
	checkAccepted(t, s, tok.Reveal(), anywhere)
	d, err := s.Door()
	if err != nil || len(d.Active) != len(odd) || len(d.Unreadable) != 1 || !d.ActivationUnreadable(odd[0]) || d.ActivationUnreadable("acc-a") ||
		!strings.Contains(d.Unreadable[0].Error(), filepath.Base(activationFile(odd[0]))) {
		t.Fatalf("%+v %v", d, err)
	}
	os.Remove(path(odd[0])) // which deactivates that account

	// Written otherwise than the store writes it: refused, and that account alone closed.
	for _, raw := range []string{
		`{`, `[]`, `{"id":"acc-a"}`, `{"address":"a@example.org"}`, `{"id":"acc-a","address":"A@example.org"}`,
		`{"id":"acc b","address":"a@example.org"}`, `{"id":"acc-a","address":"a@example.org","other":1}`,
		`{"id":"acc-a","address":"a@example.org"} {}`, `{"id":"acc-a","address":"a@example.org","grants":{}}`,
		// Its grants: identifiers as the store writes them, each once.
		`{"id":"acc-a","address":"a@example.org","grants":["../door"]}`,
		`{"id":"acc-a","address":"a@example.org","grants":["0123456789ABCDEF0123456789abcdef"]}`,
		`{"id":"acc-a","address":"a@example.org","grants":["0123456789abcdef0123456789abcde"]}`,
		`{"id":"acc-a","address":"a@example.org","grants":["0123456789abcdef0123456789abcdef0"]}`,
		`{"id":"acc-a","address":"a@example.org","grants":["0123456789abcdef0123456789abcdef","0123456789abcdef0123456789abcdef"]}`,
		`{"id":"acc-a","address":"a@example.org","grants":"0123456789abcdef0123456789abcdef"}`,
		`{"id":"acc-a","address":"a@example.org","grants":[1]}`,
	} {
		os.WriteFile(path("acc-a"), []byte(raw), 0o600)
		checkUnreadable(t, s, tok.Reveal(), anywhere)
		if d, err := s.Door(); err != nil || !d.ActivationUnreadable("acc-a") || len(d.Active) != len(odd)-1 {
			t.Fatalf("%s: %+v %v", raw, d, err)
		}
		if _, err := s.Renew(g.ID, "acc-a", Span(DefaultLifetime)); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("%s: renewed: %v", raw, err)
		}
	}
	// Written as the store writes it, put back by hand: served again.
	os.WriteFile(path("acc-a"), mine, 0o600)
	checkAccepted(t, s, tok.Reveal(), anywhere)

	// A deactivation does not wait for a file it cannot read: it removes it, and the account's
	// grants go.
	os.WriteFile(path("acc-a"), []byte("{"), 0o600)
	if c, err := s.Deactivate("acc-a", RevokedDeactivated); err != nil || len(c.Deactivated) != 1 || c.Deactivated[0].ID != "acc-a" ||
		len(c.Revoked) != 1 || c.Revoked[0].ID != g.ID {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := os.Stat(path("acc-a")); !os.IsNotExist(err) {
		t.Fatalf("left: %v", err)
	}
}

// No write makes a door the store cannot read: a change that would write a file larger than the
// store reads is refused (ErrTooLarge), and leaves every file as it was. The door's file and an
// activation's are read up to their bound, and refused beyond.
func TestDoorAtItsLimits(t *testing.T) {
	t.Run("bounds", func(t *testing.T) {
		s, _ := testStore(t)
		for _, name := range []string{doorFile, activationFile("acc-z")} {
			at := bytes.Repeat([]byte("x"), bound(name))
			if err := s.write(name, at); err != nil {
				t.Fatal(err)
			}
			if raw, err := s.readSmall(name); err != nil || len(raw) != len(at) {
				t.Fatalf("%s: %d %v", name, len(raw), err)
			}
			if err := s.write(name, append(at, 'x')); !errors.Is(err, ErrTooLarge) {
				t.Fatalf("%s: %v", name, err)
			}
			if raw, _ := s.readSmall(name); len(raw) != len(at) {
				t.Fatalf("%s: written over", name)
			}
			os.WriteFile(filepath.Join(s.dir, name), append(at, 'x'), 0o600)
			if _, err := s.readSmall(name); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("%s: %v", name, err)
			}
		}
		for _, dir := range []string{".", activationsDir} {
			entries, _ := os.ReadDir(filepath.Join(s.dir, dir))
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), ".tmp-") {
					t.Fatalf("left behind: %s", e.Name())
				}
			}
		}
	})

	t.Run("door", func(t *testing.T) {
		s, _ := testStore(t)
		tok, g := create(t, s, testTerms())
		d, err := s.DoorFor("")
		if err != nil {
			t.Fatal(err)
		}
		// Closures of addresses of one length, up to one or two short of the door's bound.
		filler := func(i int) Account {
			return Account{ID: fmt.Sprintf("closed-%06d", i), Address: fmt.Sprintf("closed-%06d@example.net", i)}
		}
		size := func(n int) int {
			x := d
			x.ClosedByID = make([]Account, n)
			for i := range n {
				x.ClosedByID[i] = filler(i)
			}
			data, err := doorData(x)
			if err != nil {
				t.Fatal(err)
			}
			return len(data)
		}
		entry := size(2) - size(1)
		n := (maxDoor-size(0))/entry - 1
		for size(n+1) <= maxDoor {
			n++
		}
		n-- // room for one more closure of an address of that length, and not two
		x := d
		for i := range n {
			x.ClosedByID = append(x.ClosedByID, filler(i))
		}
		data, _ := doorData(x)
		if room := maxDoor - len(data); room < entry || room >= 2*entry {
			t.Fatalf("room %d, entry %d", room, entry)
		}
		if err := os.WriteFile(s.doorPath(), data, 0o600); err != nil {
			t.Fatal(err)
		}
		// Read whole, at each request.
		checkAccepted(t, s, tok.Reveal(), anywhere)
		// The last closure that fits.
		if _, err := s.CloseAccount("acc-y", "closed-999999@example.net"); err != nil {
			t.Fatal(err)
		}
		if raw, _ := os.ReadFile(s.doorPath()); len(raw) > maxDoor || maxDoor-len(raw) >= entry {
			t.Fatalf("door of %d bytes", len(raw))
		}
		// The next one is refused, before anything is touched: acc-a's grant and activation stay,
		// and the door's file.
		before := tree(t, s.dir)
		long := strings.Repeat("l", 64) + "@" + strings.Repeat("d", 60) + ".example.net"
		if _, err := s.CloseAccount("acc-a", long); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("closed: %v", err)
		}
		if _, err := s.OpenDomain(strings.Repeat("d", 60)+".example.com", DefaultPolicy()); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("opened: %v", err)
		}
		if after := tree(t, s.dir); !maps.Equal(before, after) {
			t.Fatal("a refused change wrote")
		}
		checkAccepted(t, s, tok.Reveal(), anywhere)
		// What closes without growing the door's file still closes: the account deactivated.
		if c, err := s.Deactivate("acc-a", RevokedDeactivated); err != nil || len(c.Revoked) != 1 || c.Revoked[0].ID != g.ID {
			t.Fatalf("%+v %v", c, err)
		}
	})

	t.Run("activation", func(t *testing.T) {
		s, _ := testStore(t)
		_, first := create(t, s, testTerms())
		// Grants of acc-a listed, their files there, up to the activation's bound.
		a, err := s.activation("acc-a")
		if err != nil || a == nil {
			t.Fatal(err)
		}
		for {
			id := NewToken().ID
			next := *a
			next.Grants = append(slices.Clone(a.Grants), id)
			if data, _ := activationData(next); len(data) > maxFile {
				break
			}
			a.Grants = next.Grants
			if id != first.ID {
				if err := os.WriteFile(s.path(id), []byte("{}"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		data, _ := activationData(*a)
		if err := os.WriteFile(filepath.Join(s.dir, activationFile("acc-a")), data, 0o600); err != nil {
			t.Fatal(err)
		}
		if got := listed(t, s, "acc-a"); len(got) != len(a.Grants) || len(got) < 1000 {
			t.Fatalf("listed %d", len(got))
		}
		// One more grant is refused, and nothing is written.
		before := tree(t, s.dir)
		terms := testTerms()
		terms.Name = "De trop"
		if _, _, err := s.Create(terms, []byte(asp), Span(DefaultLifetime)); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("created: %v", err)
		}
		if after := tree(t, s.dir); !maps.Equal(before, after) {
			t.Fatal("a refused grant wrote")
		}
		// A grant revoked makes room: its listing goes with it.
		if _, _, err := s.RevokeFile(a.Grants[0]); err != nil {
			t.Fatal(err)
		}
		tok, _ := create(t, s, terms)
		checkAccepted(t, s, tok.Reveal(), anywhere)
	})
}

// tree is every file under a directory, by path, with its content.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		out[strings.TrimPrefix(path, dir)] = string(raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A thousand accounts activated: the door's file does not grow, a request reads its account's
// activation alone, and a domain closure deactivates every one.
func TestThousandAccounts(t *testing.T) {
	if testing.Short() {
		t.Skip("a thousand activations, each written and synced")
	}
	s, _ := testStore(t)
	before, _ := os.ReadFile(s.doorPath())
	const n = 1000
	for i := range n {
		if err := s.Activate(fmt.Sprintf("acc-%04d", i), fmt.Sprintf("u%04d@example.org", i)); err != nil {
			t.Fatal(err)
		}
	}
	if after, _ := os.ReadFile(s.doorPath()); !bytes.Equal(before, after) || len(after) > 1024 {
		t.Fatalf("door's file: %s", after)
	}
	terms := testTerms()
	terms.Account, terms.Address = fmt.Sprintf("acc-%04d", n-1), fmt.Sprintf("u%04d@example.org", n-1)
	tok, g := create(t, s, terms)
	checkAccepted(t, s, tok.Reveal(), anywhere)
	d, err := s.Door()
	if err != nil || len(d.Active) != n+1 || len(d.Unreadable) != 0 || !d.MadeDuring(terms.Account, g.ID) {
		t.Fatalf("%d active, %v", len(d.Active), err)
	}
	c, err := s.CloseDomain("example.org")
	if err != nil || len(c.Deactivated) != n+1 || len(c.Revoked) != 1 || c.Revoked[0].ID != g.ID {
		t.Fatalf("%d deactivated, %d revoked, %v", len(c.Deactivated), len(c.Revoked), err)
	}
	if entries, _ := os.ReadDir(filepath.Join(s.dir, activationsDir)); len(entries) != 0 {
		t.Fatalf("%d activations left", len(entries))
	}
}

// A domain closure stopped half way, an activation it cannot remove, leaves the domain's grants
// revoked and its door's file as it was; asked again, it ends. Nothing is more open than before.
func TestDomainClosureStoppedHalfWay(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes from a directory it cannot write")
	}
	s, _ := testStore(t)
	tok, g := create(t, s, testTerms())
	door, _ := os.ReadFile(s.doorPath())
	dir := filepath.Join(s.dir, activationsDir)
	os.Chmod(dir, 0o500)
	_, err := s.CloseDomain("example.org")
	os.Chmod(dir, 0o700)
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("%v", err)
	}
	if now, _ := os.ReadFile(s.doorPath()); !bytes.Equal(now, door) {
		t.Fatal("the door's file changed")
	}
	checkRefused(t, s, tok.Reveal(), anywhere, ReasonUnknown, g.ID)
	c, err := s.CloseDomain("example.org")
	if err != nil || len(c.Deactivated) != 1 || len(c.Revoked) != 0 {
		t.Fatalf("%+v %v", c, err)
	}
	if d, err := s.Door(); err != nil || len(d.Domains)+len(d.Active) != 0 {
		t.Fatalf("%+v %v", d, err)
	}
}

// RevokeFile removes a grant's file whether it can be read or not, by its identifier alone: a name
// not written as the store writes identifiers touches nothing.
func TestRevokeFile(t *testing.T) {
	s, _ := testStore(t)
	_, g := create(t, s, testTerms())
	if got, why, err := s.RevokeFile(g.ID); err != nil || why != nil || got == nil || got.ID != g.ID || s.Holds(g.ID) {
		t.Fatalf("%v %v %v", got, why, err)
	}
	bad := strings.Repeat("c", 32)
	os.WriteFile(s.path(bad), []byte("{"), 0o600)
	_, problems, _ := s.List()
	if u, ok := errors.AsType[*Unreadable](problems[0]); len(problems) != 1 || !ok || u.ID() != bad || !errors.Is(u, ErrCorrupt) {
		t.Fatalf("%v", problems)
	}
	// Outside the store, a file a path would reach.
	decoy := filepath.Join(filepath.Dir(s.dir), bad+".json")
	os.WriteFile(decoy, []byte("{}"), 0o600)
	t.Cleanup(func() { os.Remove(decoy) })
	for _, id := range []string{"../" + bad, "../../" + bad, strings.ToUpper(bad), bad[:31], bad + "c", "", bad + ".json"} {
		if _, _, err := s.RevokeFile(id); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: %v", id, err)
		}
	}
	if _, err := os.Stat(s.path(bad)); err != nil {
		t.Fatalf("removed by a malformed name: %v", err)
	}
	if _, err := os.Stat(decoy); err != nil {
		t.Fatalf("decoy removed: %v", err)
	}
	got, why, err := s.RevokeFile(bad)
	if err != nil || got != nil || !errors.Is(why, ErrCorrupt) {
		t.Fatalf("%v %v %v", got, why, err)
	}
	if _, err := os.Stat(s.path(bad)); !os.IsNotExist(err) {
		t.Fatalf("still there: %v", err)
	}
	if _, _, err := s.RevokeFile(bad); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	// A name not one of an identifier is named without one.
	os.WriteFile(filepath.Join(s.dir, "grants", "Notes.json"), []byte("{"), 0o600)
	if _, problems, _ := s.List(); len(problems) != 1 || problems[0].(*Unreadable).ID() != "" {
		t.Fatalf("%v", problems)
	}
}
