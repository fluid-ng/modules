// SPDX-License-Identifier: AGPL-3.0-or-later

package grant

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// openFor opens the door for one account in these tests: its domain, under the default policy, and
// its activation.
func (s *Store) openFor(id, address string) error {
	a, err := NormalizeAddress(address)
	if err != nil {
		return err
	}
	if _, err := s.OpenDomain(domainOf(a), DefaultPolicy()); err != nil {
		return err
	}
	return s.Activate(id, address)
}

func TestDoorClosedByDefault(t *testing.T) {
	s, err := Open(privateDir(t))
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.Door()
	if err != nil || d.OpensFor("acc-a", "a@example.org") || d.Admits("acc-a", "a@example.org") ||
		len(d.Domains)+len(d.Closed)+len(d.ClosedByID)+len(d.Active)+len(d.Dropped) != 0 {
		t.Fatalf("door %+v %v", d, err)
	}
	if _, err := os.Stat(s.doorPath()); err == nil {
		t.Fatal("a door written without a command")
	}
}

// putDoor writes the door's file as given, and these activations in their own files, those there
// before removed: a door as an administrator, or a backup, would leave it.
func putDoor(t *testing.T, s *Store, door string, active ...Activation) {
	t.Helper()
	dir := filepath.Join(s.dir, activationsDir)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.doorPath(), []byte(door), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, a := range active {
		raw, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s.dir, activationFile(a.ID)), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// onDisk are the activations in their files, as the store reads them.
func onDisk(t *testing.T, s *Store) []Activation {
	t.Helper()
	active, problems, err := s.activations()
	if err != nil || len(problems) != 0 {
		t.Fatalf("%v %v", problems, err)
	}
	return active
}

// idOf is the identifier in the core of the account of an address, in these tests: one account per
// address.
func idOf(address string) string { return "id-" + strings.ToLower(address) }

// accounts are the accounts of activations.
func accounts(as []Activation) []Account {
	var out []Account
	for _, a := range as {
		out = append(out, a.Account)
	}
	return out
}

func addresses(as []Account) []string {
	var out []string
	for _, a := range as {
		out = append(out, a.Address)
	}
	return out
}

func names(ds []Domain) []string {
	var out []string
	for _, d := range ds {
		out = append(out, d.Name)
	}
	return out
}

func TestDoorOpensAndCloses(t *testing.T) {
	s, err := Open(privateDir(t))
	if err != nil {
		t.Fatal(err)
	}
	opens := func(want map[string]bool) {
		t.Helper()
		d, err := s.Door()
		if err != nil {
			t.Fatal(err)
		}
		for a, w := range want {
			if d.OpensFor(idOf(a), a) != w {
				t.Errorf("%s: open %v, expected %v (%+v)", a, !w, w, d)
			}
		}
	}
	activate := func(a string) error { return s.Activate(idOf(a), a) }
	closeOne := func(a string) error { _, err := s.CloseAccount(idOf(a), a); return err }

	// Nothing activates outside an open domain: no account opens one by one.
	if err := activate("solo@example.org"); !errors.Is(err, ErrDoorClosed) {
		t.Fatalf("activated in a closed domain: %v", err)
	}
	still, err := s.OpenDomain("Example.Org", DefaultPolicy())
	if err != nil || len(still) != 0 {
		t.Fatalf("open domain: %v %v", still, err)
	}
	// An open domain opens none of its accounts until each is activated.
	opens(map[string]bool{"solo@example.org": false, "other@example.org": false})
	for _, a := range []string{"Solo@Example.ORG", "other@example.org", "third@example.org"} {
		if err := activate(a); err != nil {
			t.Fatal(err)
		}
	}
	opens(map[string]bool{"solo@example.org": true, "SOLO@example.org": true, "other@example.org": true,
		"a@example.org": false, "solo@example.org.evil": false, "solo@sub.example.org": false, "x-solo@example.org": false})

	// One account closed inside the open domain stays closed, and is no longer active.
	if err := closeOne("other@example.org"); err != nil {
		t.Fatal(err)
	}
	opens(map[string]bool{"other@example.org": false, "third@example.org": true})
	if err := activate("other@example.org"); !errors.Is(err, ErrDoorClosed) {
		t.Fatalf("a closed account activated: %v", err)
	}
	still, _ = s.OpenDomain("example.org", DefaultPolicy())
	if !slices.Equal(still, []string{"other@example.org"}) {
		t.Fatalf("still closed %v", still)
	}
	opens(map[string]bool{"other@example.org": false})

	// Closing the domain deactivates its accounts, and says so.
	c, err := s.CloseDomain("EXAMPLE.org")
	if err != nil || !slices.Equal(addresses(c.Deactivated), []string{"solo@example.org", "third@example.org"}) ||
		c.Why != RevokedDomainClosed {
		t.Fatalf("close domain: %+v %v", c, err)
	}
	opens(map[string]bool{"solo@example.org": false, "third@example.org": false, "other@example.org": false})
	// Opened again, the domain opens nothing until its accounts activate again, and not what was
	// closed one by one.
	still, _ = s.OpenDomain("example.org", DefaultPolicy())
	if !slices.Equal(still, []string{"other@example.org"}) {
		t.Fatalf("still closed %v", still)
	}
	opens(map[string]bool{"solo@example.org": false, "other@example.org": false})
	activate("solo@example.org")
	opens(map[string]bool{"solo@example.org": true})
	// Reopening the account lifts its closure, and nothing else: it still activates itself.
	if was, err := s.ReopenAccount(idOf("other@example.org"), "other@example.org"); err != nil || !was {
		t.Fatalf("reopen: %v %v", was, err)
	}
	opens(map[string]bool{"other@example.org": false})
	if err := activate("other@example.org"); err != nil {
		t.Fatal(err)
	}
	opens(map[string]bool{"other@example.org": true})
	if was, err := s.ReopenAccount(idOf("other@example.org"), "other@example.org"); err != nil || was {
		t.Fatalf("reopen of an account not closed: %v %v", was, err)
	}
	d, _ := s.Door()
	if len(d.ClosedByID)+len(d.Closed) != 0 || !slices.Equal(names(d.Domains), []string{"example.org"}) ||
		!slices.Equal(addresses(accounts(d.Active)), []string{"other@example.org", "solo@example.org"}) {
		t.Fatalf("door %+v", d)
	}
	// A closure outside any open domain holds when its domain opens later.
	if err := closeOne("x@example.net"); err != nil {
		t.Fatal(err)
	}
	if still, _ := s.OpenDomain("example.net", DefaultPolicy()); !slices.Equal(still, []string{"x@example.net"}) {
		t.Fatalf("still closed %v", still)
	}
	activate("y@example.net")
	opens(map[string]bool{"x@example.net": false, "y@example.net": true})
	if d, _ := s.Door(); d.Admits(idOf("x@example.net"), "x@example.net") || !d.Admits(idOf("z@example.net"), "z@example.net") {
		t.Fatalf("door %+v", d)
	}

	// A domain opened says nothing of the closures of other domains.
	if still, _ := s.OpenDomain("a.example", DefaultPolicy()); len(still) != 0 {
		t.Fatalf("still closed in a.example: %v", still)
	}
	// Deactivating takes the account off the list, and says whether it was on it.
	if c, err := s.Deactivate(idOf("y@example.net"), RevokedDeactivated); err != nil || !slices.Equal(addresses(c.Deactivated), []string{"y@example.net"}) {
		t.Fatalf("deactivate: %+v %v", c, err)
	}
	if c, err := s.Deactivate(idOf("y@example.net"), RevokedDeactivated); err != nil || len(c.Deactivated) != 0 {
		t.Fatalf("deactivate again: %+v %v", c, err)
	}
	opens(map[string]bool{"y@example.net": false})
	// Repeats change nothing, and the lists stay sorted.
	s.OpenDomain("a.example", DefaultPolicy())
	s.OpenDomain("a.example", DefaultPolicy())
	activate("b@a.example")
	activate("a@a.example")
	activate("a@a.example")
	closeOne("c@q.example")
	closeOne("b@q.example")
	closeOne("b@q.example")
	d, _ = s.Door()
	for _, l := range [][]string{names(d.Domains), addresses(accounts(d.Active)), addresses(d.ClosedByID)} {
		if !slices.IsSorted(l) || len(slices.Compact(slices.Clone(l))) != len(l) {
			t.Fatalf("door %+v", d)
		}
	}
	if !slices.Equal(names(d.Domains), []string{"a.example", "example.net", "example.org"}) ||
		!slices.Equal(addresses(accounts(d.Active)), []string{"a@a.example", "b@a.example", "other@example.org", "solo@example.org"}) ||
		!slices.Equal(addresses(d.ClosedByID), []string{"b@q.example", "c@q.example", "x@example.net"}) {
		t.Fatalf("door %+v", d)
	}
	// Closing what is not open writes the closure and nothing else.
	if c, err := s.CloseDomain("never.example"); err != nil || len(c.Deactivated)+len(c.Revoked)+len(c.Problems) != 0 {
		t.Fatalf("close never: %+v %v", c, err)
	}
	info, _ := os.Stat(s.doorPath())
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("door mode %v", info.Mode())
	}
	// The door's file holds the domains and the closures; each activation is in its own file.
	raw, _ := os.ReadFile(s.doorPath())
	var back Door
	if err := strictJSON(raw, &back); err != nil || back.Version != DoorVersion || !slices.Equal(back.Domains, d.Domains) ||
		!slices.Equal(back.ClosedByID, d.ClosedByID) || bytes.Contains(raw, []byte(`"active"`)) {
		t.Fatalf("door file %s", raw)
	}
	if got := onDisk(t, s); !slices.EqualFunc(got, d.Active, sameActivation) {
		t.Fatalf("activations %+v, door %+v", got, d.Active)
	}
}

// The door keeps an account by its identifier in the core: its grants open or not whatever address
// they were written for, and another account that takes its old address inherits nothing.
func TestDoorKeepsAccountsByID(t *testing.T) {
	s, err := Open(privateDir(t))
	if err != nil {
		t.Fatal(err)
	}
	door := func() Door {
		t.Helper()
		d, err := s.Door()
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	s.OpenDomain("x.example", DefaultPolicy())
	s.OpenDomain("y.example", DefaultPolicy())
	// Activated under its address of then, the account is open under any address of an open domain:
	// renamed, or by a grant written before the rename.
	if err := s.Activate("acc-1", "old@x.example"); err != nil {
		t.Fatal(err)
	}
	if d := door(); !d.OpensFor("acc-1", "old@x.example") || !d.OpensFor("acc-1", "new@y.example") ||
		d.OpensFor("acc-1", "new@z.example") || d.OpensFor("acc-2", "old@x.example") || d.OpensFor("", "old@x.example") {
		t.Fatalf("door %+v", d)
	}
	// One entry per identifier: the address written is the last one activated.
	s.Activate("acc-1", "again@y.example")
	if d := door(); !slices.Equal(accounts(d.Active), []Account{{ID: "acc-1", Address: "again@y.example"}}) {
		t.Fatalf("door %+v", d)
	}
	// Closed by its identifier, the account stays closed whatever domain opens its addresses.
	s.Activate("acc-2", "old@x.example")
	if _, err := s.CloseAccount("acc-1", "new@y.example"); err != nil {
		t.Fatal(err)
	}
	if d := door(); d.OpensFor("acc-1", "old@x.example") || d.OpensFor("acc-1", "new@y.example") ||
		!d.OpensFor("acc-2", "old@x.example") || d.Admits("acc-1", "new@y.example") || !d.Admits("acc-3", "new@y.example") ||
		!slices.Equal(accounts(d.Active), []Account{{ID: "acc-2", Address: "old@x.example"}}) {
		t.Fatalf("door %+v", d)
	}
	// Closures by address, written before identifiers were kept, still count, and a reopening lifts
	// them.
	putDoor(t, s, `{"version":2,"domains":[{"name":"open.example","max_days":365}],"closed":["x@open.example"]}`,
		Activation{Account: Account{ID: "acc-x", Address: "x@open.example"}},
		Activation{Account: Account{ID: "acc-y", Address: "y@open.example"}})
	if d := door(); d.OpensFor("acc-x", "x@open.example") || !d.OpensFor("acc-y", "y@open.example") || d.OpensFor("acc-y", "x@open.example") {
		t.Fatalf("door %+v", d)
	}
	if was, err := s.ReopenAccount("acc-x", "x@open.example"); err != nil || !was {
		t.Fatalf("reopen: %v %v", was, err)
	}
	if d := door(); !d.OpensFor("acc-x", "x@open.example") || len(d.Closed) != 0 {
		t.Fatalf("door %+v", d)
	}
	// The domain of an activation is that of the address written: closing the domain names it.
	if c, _ := s.CloseDomain("open.example"); !slices.Equal(addresses(c.Deactivated), []string{"x@open.example", "y@open.example"}) {
		t.Fatalf("deactivated %+v", c)
	}
}

// A domain is opened under a policy, which a second opening never changes: only ChangePolicy does.
func TestDoorPolicy(t *testing.T) {
	s, err := Open(privateDir(t))
	if err != nil {
		t.Fatal(err)
	}
	policy := func(domain string) (Policy, bool) {
		t.Helper()
		d, err := s.Door()
		if err != nil {
			t.Fatal(err)
		}
		return d.Policy(domain)
	}
	if p, open := policy("example.org"); open || p != (Policy{}) {
		t.Fatalf("policy of a closed domain: %+v %v", p, open)
	}
	if DefaultPolicy() != (Policy{Shares: false, MaxDays: 365}) || MaxDaysCeiling != 365 {
		t.Fatalf("default %+v", DefaultPolicy())
	}
	for _, p := range []Policy{{MaxDays: 0}, {MaxDays: -1}, {Shares: true, MaxDays: 366}} {
		if _, err := s.OpenDomain("example.org", p); !errors.Is(err, ErrInvalid) {
			t.Errorf("open under %+v: %v", p, err)
		}
	}
	if _, err := os.Stat(s.doorPath()); err == nil {
		t.Fatal("a refused policy wrote the door")
	}
	want := Policy{Shares: true, MaxDays: 180}
	if _, err := s.OpenDomain("Example.org", want); err != nil {
		t.Fatal(err)
	}
	if p, open := policy("example.org"); !open || p != want {
		t.Fatalf("policy %+v %v", p, open)
	}
	// The same opening again is nothing; another policy is refused, and changes nothing.
	if _, err := s.OpenDomain("example.org", want); err != nil {
		t.Fatal(err)
	}
	for _, p := range []Policy{DefaultPolicy(), {Shares: true, MaxDays: 90}, {MaxDays: 180}} {
		if _, err := s.OpenDomain("example.org", p); !errors.Is(err, ErrDomainOpen) {
			t.Errorf("open again under %+v: %v", p, err)
		}
	}
	if p, _ := policy("example.org"); p != want {
		t.Fatalf("policy %+v", p)
	}
	// ChangePolicy changes what it is asked, and returns both policies.
	before, after, _, err := s.ChangePolicy("EXAMPLE.org", func(p Policy) Policy { p.Shares = false; return p })
	if err != nil || before != want || after != (Policy{MaxDays: 180}) {
		t.Fatalf("change: %+v %+v %v", before, after, err)
	}
	if p, _ := policy("example.org"); p != after {
		t.Fatalf("policy %+v", p)
	}
	// An activated account keeps its activation through a change of policy.
	s.Activate("acc-a", "a@example.org")
	if _, _, _, err := s.ChangePolicy("example.org", func(p Policy) Policy { p.MaxDays = 30; return p }); err != nil {
		t.Fatal(err)
	}
	if d, _ := s.Door(); !d.OpensFor("acc-a", "a@example.org") {
		t.Fatalf("door %+v", d)
	}
	// A bad policy, or a domain not open, changes nothing.
	for _, max := range []int{0, 366} {
		if _, _, _, err := s.ChangePolicy("example.org", func(p Policy) Policy { p.MaxDays = max; return p }); !errors.Is(err, ErrInvalid) {
			t.Errorf("change to %d days: %v", max, err)
		}
	}
	if _, _, _, err := s.ChangePolicy("example.net", func(p Policy) Policy { return DefaultPolicy() }); !errors.Is(err, ErrDomainNotOpen) {
		t.Fatalf("change of a domain not open: %v", err)
	}
	if p, _ := policy("example.org"); p != (Policy{MaxDays: 30}) {
		t.Fatalf("policy %+v", p)
	}
	if _, open := policy("example.net"); open {
		t.Fatal("a change opened a domain")
	}
	// Closed and opened again, the domain takes the policy of the new opening.
	s.CloseDomain("example.org")
	if _, err := s.OpenDomain("example.org", DefaultPolicy()); err != nil {
		t.Fatal(err)
	}
	if p, _ := policy("example.org"); p != DefaultPolicy() {
		t.Fatalf("policy %+v", p)
	}
}

func TestDoorRefusesBadNames(t *testing.T) {
	s, err := Open(privateDir(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"", ".", "a..b", "-a.b", "a-.b", "a_b.c", "é.fr", "a b", "a/b", strings.Repeat("a", 64) + ".b",
		strings.Repeat("a.", 126) + "aa", "a@b"} {
		if _, err := s.OpenDomain(d, DefaultPolicy()); !errors.Is(err, ErrInvalid) {
			t.Errorf("open domain %q: %v", d, err)
		}
		if _, _, _, err := s.ChangePolicy(d, func(p Policy) Policy { return p }); !errors.Is(err, ErrInvalid) {
			t.Errorf("change policy of %q: %v", d, err)
		}
		if _, err := s.CloseDomain(d); !errors.Is(err, ErrInvalid) {
			t.Errorf("close domain %q: %v", d, err)
		}
	}
	for _, a := range []string{"", "a", "@b.c", "a@", "a@b@c", "a b@c", "a\"b@c", "a<b@c", "a,b@c", "a;b@c", "a:b@c",
		"a(b@c", "a)b@c", "a[b@c", "a]b@c", "a\\b@c", "a\x00b@c", "a​b@c", strings.Repeat("a", 65) + "@b.c", "a@b_c"} {
		if err := s.Activate("acc-a", a); !errors.Is(err, ErrInvalid) {
			t.Errorf("activate %q: %v", a, err)
		}
		if _, err := s.ReopenAccount("acc-a", a); !errors.Is(err, ErrInvalid) {
			t.Errorf("reopen account %q: %v", a, err)
		}
		if _, err := s.CloseAccount("acc-a", a); !errors.Is(err, ErrInvalid) {
			t.Errorf("close account %q: %v", a, err)
		}
	}
	for _, id := range []string{"", "a b", "a\x00b", "a\nb", strings.Repeat("a", 129), "\xff"} {
		if err := s.Activate(id, "a@b.c"); !errors.Is(err, ErrInvalid) {
			t.Errorf("activate account of identifier %q: %v", id, err)
		}
		if _, err := s.Deactivate(id, RevokedDeactivated); !errors.Is(err, ErrInvalid) {
			t.Errorf("deactivate account of identifier %q: %v", id, err)
		}
		if _, err := s.ReopenAccount(id, "a@b.c"); !errors.Is(err, ErrInvalid) {
			t.Errorf("reopen account of identifier %q: %v", id, err)
		}
		if _, err := s.CloseAccount(id, "a@b.c"); !errors.Is(err, ErrInvalid) {
			t.Errorf("close account of identifier %q: %v", id, err)
		}
	}
	for _, why := range []Revocation{"", RevokedAccountClosed, "other"} {
		if _, err := s.Deactivate("acc-a", why); !errors.Is(err, ErrInvalid) {
			t.Errorf("deactivate for %q: %v", why, err)
		}
	}
	if _, err := os.Stat(s.doorPath()); err == nil {
		t.Fatal("a refused name wrote the door")
	}
	// The limits are accepted.
	for _, d := range []string{"a", strings.Repeat("a", 63) + ".b", "xn--bcher-kva.example", "1.2", strings.Repeat("a.", 126) + "a"} {
		if _, err := s.OpenDomain(d, DefaultPolicy()); err != nil {
			t.Errorf("open domain %q: %v", d, err)
		}
	}
	s.OpenDomain("b.c", DefaultPolicy())
	for _, a := range []string{strings.Repeat("a", 64) + "@b.c", "a.b+c-d_e@b.c", "é@b.c"} {
		if err := s.Activate("acc-"+a, a); err != nil {
			t.Errorf("activate %q: %v", a, err)
		}
	}
	if err := s.Activate(strings.Repeat("a", 128), "a@b.c"); err != nil {
		t.Errorf("identifier of 128 bytes: %v", err)
	}
	open := Door{Domains: []Domain{{Name: "b.c", Policy: DefaultPolicy()}}, Active: []Activation{{Account: Account{ID: "i", Address: "a@b.c"}}}}
	if open.OpensFor("i", "not an address") || open.OpensFor("", "a@b.c") || open.Admits("", "a@b.c") ||
		(Door{Domains: []Domain{{Name: ""}}}).Admits("i", "not an address") || !open.OpensFor("i", "a@b.c") {
		t.Fatal("a bad address, or an unknown identifier, is let in")
	}
}

// A door file that cannot be read, or that holds a name not in its written form, is never
// rewritten: every change is refused until the administrator repairs it.
func TestDoorFileIsChecked(t *testing.T) {
	s, err := Open(privateDir(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"{", "[]", `"door"`, `{"version":1}`, `{"version":3}`, `{"version":"2"}`, `{"version":2.5}`,
		`{"version":null,"domains":["a"]}`,
		// The first format, read as it was read.
		`{"domains":["Example.org"]}`, `{"accounts":["A@b.c"]}`, `{"closed":["a b@c"]}`,
		`{"domains":["a"],"open":true}`, `{"domains":["a"]} {}`, `{"accounts":["a@b..c"]}`,
		`{"domains":["a"]}]`, `{"domains":["a"]}}`, `{"domains":["a"]} x`,
		`{"accounts_by_id":[{"id":"","address":"a@b.c"}]}`, `{"closed_by_id":[{"id":"i","address":"A@b.c"}]}`,
		`{"accounts_by_id":[{"id":"i"}]}`, `{"closed_by_id":[{"id":"a b","address":"a@b.c"}]}`,
		`{"accounts_by_id":[{"id":"i","address":"a@b.c","domain":"b.c"}]}`, `{"closed_by_id":{"id":"i","address":"a@b.c"}}`,
		`{"domains":[{"name":"a","max_days":365}]}`, `{"active":[{"id":"i","address":"a@b.c"}]}`,
		// This format: no field of the first, and every name and policy checked.
		`{"version":2,"domains":["a"]}`, `{"version":2,"accounts":["a@b.c"]}`,
		`{"version":2,"accounts_by_id":[{"id":"i","address":"a@b.c"}]}`, `{"version":2,"open":true}`, `{"version":2} {}`,
		`{"version":2,"domains":[{"name":"A","max_days":365}]}`, `{"version":2,"domains":[{"name":"a"}]}`,
		`{"version":2,"domains":[{"name":"a","max_days":0}]}`, `{"version":2,"domains":[{"name":"a","max_days":366}]}`,
		`{"version":2,"domains":[{"name":"a","max_days":"365"}]}`, `{"version":2,"domains":[{"name":"a","shares":1,"max_days":365}]}`,
		`{"version":2,"domains":[{"name":"a","max_days":365,"accounts":[]}]}`,
		`{"version":2,"domains":[{"name":"a","max_days":365},{"name":"a","shares":true,"max_days":365}]}`,
		`{"version":2,"closed":["A@b.c"]}`, `{"version":2,"closed_by_id":[{"id":"","address":"a@b.c"}]}`,
		// The activations are in their own files: a door's file of this format naming any, as a
		// version of this format before them wrote it, is refused, whatever it holds.
		`{"version":2,"active":[{"id":"i","address":"a@b.c"}]}`, `{"version":2,"active":[]}`, `{"version":2,"active":null}`,
		`{"version":2,"Active":[]}`, `{"version":2,"Dropped":[{"id":"i","address":"a@b.c"}]}`, `{"version":2,"-":[]}`,
		`{"version":2,"Unreadable":[]}`, `{"version":2,"closed_by_id":[{"id":"i","address":"a@b.c","grants":[]}]}`} {
		os.WriteFile(s.doorPath(), []byte(raw), 0o600)
		if _, err := s.Door(); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", raw, err)
		}
		if _, err := s.OpenDomain("b.c", DefaultPolicy()); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s rewritten: %v", raw, err)
		}
		if got, _ := os.ReadFile(s.doorPath()); string(got) != raw {
			t.Errorf("%s changed into %s", raw, got)
		}
	}
	os.WriteFile(s.doorPath(), []byte(`{"version":2,"active":[]}`), 0o600)
	if _, err := s.Door(); err == nil || !strings.Contains(err.Error(), "active: each activation is in its own file, under activations/") {
		t.Fatalf("%v", err)
	}
	putDoor(t, s, `{"version":2,"domains":[{"name":"b.c","max_days":90},{"name":"example.org","shares":true,"max_days":365}],`+
		`"closed":["x@example.org"],"closed_by_id":[{"id":"z","address":"z@example.org"}]}`,
		Activation{Account: Account{ID: "i", Address: "i@d.example"}},
		Activation{Account: Account{ID: "x", Address: "x@example.org"}},
		Activation{Account: Account{ID: "y", Address: "y@example.org"},
			Grants: []string{"0123456789abcdef0123456789abcdef", "fedcba9876543210fedcba9876543210"}},
		Activation{Account: Account{ID: "z", Address: "z@example.org"}, Grants: []string{}})
	d, err := s.Door()
	if err != nil || !d.OpensFor("y", "y@example.org") || d.OpensFor("x", "x@example.org") || !d.OpensFor("i", "other@b.c") ||
		d.OpensFor("i", "i@d.example") || d.OpensFor("z", "z@example.org") || d.OpensFor("w", "w@example.org") {
		t.Fatalf("witness: %+v %v", d, err)
	}
	if !d.MadeDuring("y", "fedcba9876543210fedcba9876543210") || d.MadeDuring("i", "fedcba9876543210fedcba9876543210") ||
		d.MadeDuring("y", "00000000000000000000000000000000") || d.MadeDuring("w", "0123456789abcdef0123456789abcdef") {
		t.Fatalf("witness grants: %+v", d.Active)
	}
	if p, _ := d.Policy("b.c"); p != (Policy{MaxDays: 90}) {
		t.Fatalf("witness policy %+v", p)
	}
}

// A door of the first format is read strictly: its closures hold, its domains open under the default
// policy, its accounts opened one by one are dropped and named, and no account is active. Its first
// change writes it in this format, which a gateway of the first format cannot read.
func TestDoorReadsTheFirstFormat(t *testing.T) {
	s, err := Open(privateDir(t))
	if err != nil {
		t.Fatal(err)
	}
	v1 := `{"domains":["example.org"],"accounts":["a@b.example"],"closed":["x@example.org"],` +
		`"accounts_by_id":[{"id":"i","address":"i@d.example"}],"closed_by_id":[{"id":"z","address":"z@example.org"}]}`
	// Activations left by a return to the first format, written before it: not read, and gone at the
	// first change, so that none comes back.
	stale := strings.Repeat("a", 32)
	putDoor(t, s, v1, Activation{Account: Account{ID: "y", Address: "y@example.org"}, Grants: []string{stale}},
		Activation{Account: Account{ID: "w", Address: "w@example.org"}})
	d, err := s.Door()
	if err != nil {
		t.Fatal(err)
	}
	if d.Version != DoorVersion || !slices.Equal(d.Domains, []Domain{{Name: "example.org", Policy: DefaultPolicy()}}) ||
		!slices.Equal(d.Closed, []string{"x@example.org"}) || !slices.Equal(d.ClosedByID, []Account{{ID: "z", Address: "z@example.org"}}) ||
		len(d.Active) != 0 || !slices.Equal(d.Dropped, []Account{{Address: "a@b.example"}, {ID: "i", Address: "i@d.example"}}) {
		t.Fatalf("door %+v", d)
	}
	// What the first format opened one by one is closed; its domain opens its activated accounts.
	if d.OpensFor("any", "a@b.example") || d.OpensFor("i", "i@d.example") || d.OpensFor("y", "y@example.org") ||
		!d.Admits("y", "y@example.org") || d.Admits("z", "z@example.org") || d.Admits("x", "x@example.org") {
		t.Fatalf("door %+v", d)
	}
	// Reading writes nothing.
	if got, _ := os.ReadFile(s.doorPath()); string(got) != v1 {
		t.Fatalf("read rewrote the door: %s", got)
	}
	if err := s.Activate("y", "y@example.org"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(s.doorPath())
	var back Door
	if err := strictJSON(raw, &back); err != nil || back.Version != DoorVersion || len(back.Dropped) != 0 ||
		bytes.Contains(raw, []byte(`"accounts`)) || !slices.Equal(back.Closed, d.Closed) || !slices.Equal(back.ClosedByID, d.ClosedByID) ||
		!slices.Equal(accounts(onDisk(t, s)), []Account{{ID: "y", Address: "y@example.org"}}) || len(onDisk(t, s)[0].Grants) != 0 {
		t.Fatalf("door rewritten %s", raw)
	}
	if d, err := s.Door(); err != nil || len(d.Dropped) != 0 || !d.OpensFor("y", "y@example.org") || d.MadeDuring("y", stale) ||
		d.OpensFor("w", "w@example.org") {
		t.Fatalf("door %+v %v", d, err)
	}
	// The first format reads strictly: this door, with its version, is refused by it.
	var old doorV1
	if err := strictJSON(raw, &old); err == nil {
		t.Fatalf("the first format reads %s", raw)
	}
}

// The door is written with its version always, even when nothing in it differs from the first
// format, which would read it as its own otherwise.
func TestDoorAlwaysWritesItsVersion(t *testing.T) {
	s, err := Open(privateDir(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CloseDomain("example.org"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(s.doorPath())
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil || string(probe["version"]) != "2" || len(probe) != 1 {
		t.Fatalf("door %s", raw)
	}
	var old doorV1
	if err := strictJSON(raw, &old); err == nil {
		t.Fatalf("the first format reads %s", raw)
	}
}

// A closure revokes the grants of what it closes, at once: reopening, then activating again, gives
// none of them back. The others stay.
func TestClosureRevokes(t *testing.T) {
	s, _ := testStore(t) // example.org open, acc-a active
	grantFor := func(account, address, name string) Token {
		t.Helper()
		terms := testTerms()
		terms.Account, terms.Address, terms.Name = account, address, name
		tok, _ := create(t, s, terms)
		return tok
	}
	refused := func(why string, toks ...Token) {
		t.Helper()
		t.Run(why, func(t *testing.T) {
			for _, tok := range toks {
				checkRefused(t, s, tok.Reveal(), anywhere, ReasonUnknown, tok.ID)
			}
		})
	}
	accepted := func(toks ...Token) {
		t.Helper()
		for _, tok := range toks {
			checkAccepted(t, s, tok.Reveal(), anywhere)
		}
	}
	ids := func(gs []*Grant) []string {
		var out []string
		for _, g := range gs {
			out = append(out, g.ID)
		}
		slices.Sort(out)
		return out
	}
	sorted := func(toks ...Token) []string {
		var out []string
		for _, tok := range toks {
			out = append(out, tok.ID)
		}
		slices.Sort(out)
		return out
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	a1 := grantFor("acc-a", "a@example.org", "Un")
	a2 := grantFor("acc-a", "a@example.org", "Deux")
	must(s.Activate("acc-b", "b@example.org"))
	b := grantFor("acc-b", "b@example.org", "Un")
	must(s.openFor("acc-n", "n@example.net"))
	n := grantFor("acc-n", "n@example.net", "Un")
	// Written for the domain, then renamed out of it: the grant is the domain's.
	must(s.Activate("acc-m", "m@example.org"))
	m := grantFor("acc-m", "m@example.org", "Un")
	must(s.Activate("acc-m", "m@example.net"))
	// Written outside the domain, then renamed into it and activated there: the account is the
	// domain's.
	must(s.Activate("acc-r", "r@example.net"))
	r := grantFor("acc-r", "r@example.net", "Un")
	must(s.Activate("acc-r", "r@example.org"))
	accepted(a1, a2, b, n, m, r)

	// The domain closed: its grants go, and those of the accounts it deactivates.
	c, err := s.CloseDomain("example.org")
	if err != nil || c.Why != RevokedDomainClosed || len(c.Problems) != 0 ||
		!slices.Equal(addresses(c.Deactivated), []string{"a@example.org", "b@example.org", "r@example.org"}) ||
		!slices.Equal(ids(c.Revoked), sorted(a1, a2, b, m, r)) {
		t.Fatalf("close domain: %+v %v", c, err)
	}
	refused("domain closed", a1, a2, b, m, r)
	accepted(n)
	if d, _ := s.Door(); !d.OpensFor("acc-m", "m@example.net") {
		t.Fatalf("an account active outside the domain deactivated: %+v", d)
	}
	// Reopened, and the account active again: what was revoked stays revoked.
	must(s.openFor("acc-a", "a@example.org"))
	refused("domain reopened", a1, a2)
	again := grantFor("acc-a", "a@example.org", "Un")
	accepted(again)

	// The account closed: every grant of its identifier goes, whatever its address then.
	must(s.Activate("acc-a", "a@example.net"))
	elsewhere := grantFor("acc-a", "a@example.net", "Ailleurs")
	c, err = s.CloseAccount("acc-a", "a@example.org")
	if err != nil || c.Why != RevokedAccountClosed || !slices.Equal(addresses(c.Deactivated), []string{"a@example.net"}) ||
		!slices.Equal(ids(c.Revoked), sorted(again, elsewhere)) {
		t.Fatalf("close account: %+v %v", c, err)
	}
	refused("account closed", again, elsewhere)
	accepted(n)
	if _, err := s.ReopenAccount("acc-a", "a@example.org"); err != nil {
		t.Fatal(err)
	}
	must(s.Activate("acc-a", "a@example.org"))
	refused("account reopened", again, elsewhere)

	// Deactivated by its user: the same, and once more changes nothing.
	n2 := grantFor("acc-n", "n@example.net", "Deux")
	c, err = s.Deactivate("acc-n", RevokedDeactivated)
	if err != nil || c.Why != RevokedDeactivated || !slices.Equal(addresses(c.Deactivated), []string{"n@example.net"}) ||
		!slices.Equal(ids(c.Revoked), sorted(n, n2)) {
		t.Fatalf("deactivate: %+v %v", c, err)
	}
	refused("deactivated", n, n2)
	if c, err := s.Deactivate("acc-n", RevokedDeactivated); err != nil || len(c.Deactivated)+len(c.Revoked) != 0 {
		t.Fatalf("deactivate again: %+v %v", c, err)
	}
	must(s.Activate("acc-n", "n@example.net"))
	refused("activated again", n, n2)
	// Inactive already, its grants go all the same: those a door of the first format left.
	must(s.Activate("acc-v", "v@example.net"))
	v := grantFor("acc-v", "v@example.net", "Un")
	if err := os.Remove(filepath.Join(s.dir, activationFile("acc-v"))); err != nil {
		t.Fatal(err)
	}
	if c, err := s.Deactivate("acc-v", RevokedDeactivated); err != nil || len(c.Deactivated) != 0 || !slices.Equal(ids(c.Revoked), sorted(v)) {
		t.Fatalf("deactivate an inactive account: %+v %v", c, err)
	}
}

// A closure never waits for a file it cannot read: the file is named, and stays. When a grant
// cannot be removed, the door is not changed, and the closure asked again finds the same grants.
func TestClosureOrder(t *testing.T) {
	s, _ := testStore(t)
	tok, _ := create(t, s, testTerms())
	bad := NewToken().ID
	if err := os.WriteFile(filepath.Join(s.dir, grantFile(bad)), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 { // root removes from a directory it cannot write
		grants := filepath.Join(s.dir, "grants")
		os.Chmod(grants, 0o500)
		_, err := s.CloseDomain("example.org")
		os.Chmod(grants, 0o700)
		if !errors.Is(err, os.ErrPermission) {
			t.Fatalf("closed without removing the grant: %v", err)
		}
		if d, _ := s.Door(); !d.OpensFor("acc-a", "a@example.org") {
			t.Fatalf("the door changed: %+v", d)
		}
		checkAccepted(t, s, tok.Reveal(), anywhere)
	}
	c, err := s.CloseDomain("example.org")
	if err != nil || len(c.Revoked) != 1 || c.Revoked[0].ID != tok.ID || len(c.Problems) != 1 ||
		!strings.Contains(c.Problems[0].Error(), bad) {
		t.Fatalf("close domain: %+v %v", c, err)
	}
	if _, err := os.Stat(filepath.Join(s.dir, grantFile(bad))); err != nil {
		t.Fatalf("the file that cannot be read is gone: %v", err)
	}
	if d, _ := s.Door(); len(d.Domains)+len(d.Active) != 0 {
		t.Fatalf("door %+v", d)
	}
}
