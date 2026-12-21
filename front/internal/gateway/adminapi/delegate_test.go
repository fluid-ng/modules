// SPDX-License-Identifier: AGPL-3.0-or-later

package adminapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/admin"
	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// The world of the delegates' trial: two open domains, a.test and b.test; accounts a1 and a2 in A, b1 in B; r1, whose grant was made
// for r1@a.test and which is now in B (renamed). Two delegated administrators hold rights as the server would say them: the
// token « del-a » on A and its accounts, the token « del-b » on B and its accounts. A token « see-a » only sees A.
const (
	tokDelA = "0_delegate-of-a"
	tokDelB = "0_delegate-of-b"
	tokSeeA = "0_delegate-who-sees-a"
	// tokSetA changes A and sees it, but may not list its accounts (the delegate of the trial who holds modifyDomain only);
	// tokEntA holds one account of A, named, and nothing on the domain.
	tokSetA = "0_delegate-who-sets-a"
	tokEntA = "0_delegate-with-an-account-of-a"
)

type dRig struct {
	t      *testing.T
	dir    string
	store  *grant.Store
	srv    *httptest.Server
	log    string
	mu     sync.Mutex
	scope  map[string]map[string]Perim // token → "d:<domain>" or "a:<id>" → rights
	reads  int
	broken bool // the scope fails
	grants map[string]*grant.Grant
	// the accounts as the server has them today, by identifier: their name; what each token may list and holds one by one
	names   map[string]string
	lists   map[string][]string
	entries map[string][]string
	// the search is cut (max reached, more remain); the readings the server was asked for, by kind
	cut            bool
	accountReads   int
	searches       int
	closedByFinder []string
}

func newDRig(t *testing.T, withScope bool) *dRig {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := grant.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	r := &dRig{t: t, dir: dir, store: s, log: filepath.Join(t.TempDir(), "audit.log"), grants: map[string]*grant.Grant{}}
	r.scope = map[string]map[string]Perim{
		tokDelA: {"d:a.test": {See: true, Set: true}, "a:a1": {See: true, Set: true}, "a:a2": {See: true, Set: true}},
		tokDelB: {"d:b.test": {See: true, Set: true}, "a:b1": {See: true, Set: true}, "a:r1": {See: true, Set: true}},
		tokSeeA: {"d:a.test": {See: true}},
		tokSetA: {"d:a.test": {See: true, Set: true}, "a:a1": {See: true, Set: true}, "a:a2": {See: true, Set: true}},
		tokEntA: {"a:a1": {See: true, Set: true}},
	}
	r.lists = map[string][]string{tokDelA: {"a.test"}, tokDelB: {"b.test"}}
	r.entries = map[string][]string{tokEntA: {"a1@a.test"}}
	r.names = map[string]string{"a1": "a1@a.test", "a2": "a2@a.test", "b1": "b1@b.test", "r1": "r1@b.test"}
	lg := slog.New(slog.NewTextHandler(io.Discard, nil))
	tr, err := audit.Open(r.log, "test", lg)
	if err != nil {
		t.Fatal(err)
	}
	accounts := map[string]admin.Account{
		"a1@a.test": {ID: "a1", Name: "a1@a.test"}, "a1": {ID: "a1", Name: "a1@a.test"},
		"a2@a.test": {ID: "a2", Name: "a2@a.test"}, "a2": {ID: "a2", Name: "a2@a.test"},
		"b1@b.test": {ID: "b1", Name: "b1@b.test"}, "b1": {ID: "b1", Name: "b1@b.test"},
		"r1@b.test": {ID: "r1", Name: "r1@b.test"}, "r1": {ID: "r1", Name: "r1@b.test"},
		"m1@a.test": {ID: "m1", Name: "m1@a.test"}, "m1": {ID: "m1", Name: "m1@a.test"},
		"alias-a1@a.test": {ID: "a1", Name: "a1@a.test"}, // an alias: it names the account, whose name is the other
	}
	verify := func(ctx context.Context, token string) (Identity, error) {
		switch token {
		case goodToken:
			return Identity{ID: "root-id", Name: "root@example.org"}, nil
		case tokDelA, tokSeeA, tokSetA, tokEntA:
			return Identity{ID: "da-id", Name: "da@a.test", Delegated: true}, nil
		case tokDelB:
			return Identity{ID: "db-id", Name: "db@b.test", Delegated: true}, nil
		}
		return Identity{}, ErrNotAdmin
	}
	cfg := Config{Store: s, Verify: verify, Audit: tr, Log: lg, Lookup: func(ctx context.Context, token, key string) (admin.Account, error) {
		a, ok := accounts[key]
		if !ok {
			return admin.Account{}, errors.New("no such account") // the server's « no such account », or its refusal: the same
		}
		return a, nil
	}}
	if withScope {
		cfg.Scope = scopeFake{r}
	}
	r.srv = httptest.NewServer(Handler(cfg))
	t.Cleanup(r.srv.Close)
	for _, d := range []string{"a.test", "b.test"} {
		if _, err := s.OpenDomain(d, grant.DefaultPolicy()); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ id, addr string }{{"a1", "a1@a.test"}, {"a2", "a2@a.test"}, {"b1", "b1@b.test"}, {"r1", "r1@a.test"}} {
		if err := s.Activate(c.id, c.addr); err != nil {
			t.Fatal(err)
		}
		_, g, err := s.Create(grant.Terms{Account: c.id, Address: c.addr, Name: "app-" + c.id, Scopes: []tools.Scope{tools.ScopeSearch},
			Caps: grant.DefaultCaps}, []byte("abcdefghijklmnop"), grant.Span(7*24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		r.grants[c.id] = g
	}
	return r
}

type scopeFake struct{ r *dRig }

func (f scopeFake) Reach(ctx context.Context, token string) (Cover, error) {
	f.r.mu.Lock()
	defer f.r.mu.Unlock()
	if f.r.broken {
		return Cover{}, errors.New("the server does not answer")
	}
	c := Cover{Domains: map[string]Perim{}, ListDomains: map[string]bool{}, Entries: f.r.entries[token]}
	for k, p := range f.r.scope[token] {
		if name, ok := strings.CutPrefix(k, "d:"); ok {
			c.Domains[name] = p
		}
	}
	for _, d := range f.r.lists[token] {
		c.ListDomains[d] = true
	}
	return c, nil
}

func (f scopeFake) Domain(ctx context.Context, token, domain string) (Perim, error) {
	f.r.mu.Lock()
	defer f.r.mu.Unlock()
	return f.r.scope[token]["d:"+domain], nil
}

func (f scopeFake) Account(ctx context.Context, token, id string) (Perim, error) {
	f.r.mu.Lock()
	defer f.r.mu.Unlock()
	f.r.accountReads++
	if f.r.broken {
		return Perim{}, errors.New("the server does not answer")
	}
	return f.r.scope[token]["a:"+id], nil
}

func (f scopeFake) Accounts(ctx context.Context, token, domain string, max int) (map[string]string, bool, error) {
	f.r.mu.Lock()
	defer f.r.mu.Unlock()
	f.r.searches++
	if f.r.broken {
		return nil, false, errors.New("the server does not answer")
	}
	out := map[string]string{}
	for id, name := range f.r.names {
		if admin.DomainOf(name) == domain {
			out[id] = name
		}
	}
	return out, !f.r.cut, nil
}

// raw sends a gesture and returns the status and the whole body.
func (r *dRig) raw(path, token, body string) (int, string) {
	r.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, r.srv.URL+path, strings.NewReader(body))
	req.Header.Set(TokenHeader, token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func (r *dRig) door() grant.Door {
	r.t.Helper()
	d, err := r.store.Door()
	if err != nil {
		r.t.Fatal(err)
	}
	return d
}

func (r *dRig) hasGrant(id string) bool {
	_, err := os.Stat(filepath.Join(r.dir, "grants", r.grants[id].ID+".json"))
	return err == nil
}

// Nothing of B is in any answer a delegate of A gets: not its domain, its accounts, its grants, nor its identifiers.
func (r *dRig) noB(body string) {
	r.t.Helper()
	// the identifiers of accounts are quoted: a grant's identifier is hexadecimal and may hold « b1 » by chance
	for _, s := range []string{"b.test", `"b1"`, `"r1"`, r.grants["b1"].ID, r.grants["r1"].ID} {
		if strings.Contains(body, s) {
			r.t.Errorf("the answer holds %q, which is not of this delegate's reach:\n%s", s, body)
		}
	}
}

func TestDelegateListHoldsOnlyItsOwn(t *testing.T) {
	r := newDRig(t, true)
	st, body := r.raw("/v1/list", tokDelA, `{}`)
	if st != 200 {
		t.Fatalf("%d %s", st, body)
	}
	r.noB(body)
	for _, want := range []string{"a.test", "a1@a.test", "a2@a.test", r.grants["a1"].ID, r.grants["a2"].ID} {
		if !strings.Contains(body, want) {
			t.Errorf("the delegate of A does not see %q:\n%s", want, body)
		}
	}
	// the global one still sees all
	st, body = r.raw("/v1/list", goodToken, `{}`)
	if st != 200 || !strings.Contains(body, "b.test") || !strings.Contains(body, r.grants["b1"].ID) {
		t.Fatalf("the global administrator no longer sees everything: %d %s", st, body)
	}
}

// A grant made for an address the account has since left is judged by the account it belongs to, not by the address in its file.
func TestDelegateRenamedAccountFollowsTheServer(t *testing.T) {
	r := newDRig(t, true)
	_, a := r.raw("/v1/list", tokDelA, `{}`)
	_, b := r.raw("/v1/list", tokDelB, `{}`)
	if strings.Contains(a, r.grants["r1"].ID) {
		t.Errorf("the delegate of A sees the grant of an account that is no longer in A:\n%s", a)
	}
	if !strings.Contains(b, r.grants["r1"].ID) {
		t.Errorf("the delegate of B does not see the grant of the account that is now in B:\n%s", b)
	}
}

func TestDelegateSeesOnlyWhatItMaySet(t *testing.T) {
	r := newDRig(t, true)
	// it sees the domain, but holds nothing on its accounts: the domain row, no account row
	_, body := r.raw("/v1/list", tokSeeA, `{}`)
	if !strings.Contains(body, `"a.test"`) {
		t.Errorf("a delegate who sees A does not see its row:\n%s", body)
	}
	for _, s := range []string{"a1@a.test", "a2@a.test", r.grants["a1"].ID, "b.test"} {
		if strings.Contains(body, s) {
			t.Errorf("a delegate with no right on accounts sees %q:\n%s", s, body)
		}
	}
}

func TestDelegateGesturesOnItsDomain(t *testing.T) {
	r := newDRig(t, true)
	if st, body := r.raw("/v1/door/policy", tokDelA, `{"domain":"a.test","max_days":30}`); st != 200 {
		t.Fatalf("policy on its own domain: %d %s", st, body)
	} else {
		r.noB(body)
	}
	if p, _ := r.door().Policy("a.test"); p.MaxDays != 30 {
		t.Errorf("the policy of A did not change: %+v", p)
	}
	if p, _ := r.door().Policy("b.test"); p.MaxDays == 30 {
		t.Error("the policy of B changed")
	}
	if st, body := r.raw("/v1/door/close", tokDelA, `{"domain":"a.test"}`); st != 200 {
		t.Fatalf("close its own domain: %d %s", st, body)
	} else {
		r.noB(body)
	}
	if _, ok := r.door().Policy("a.test"); ok {
		t.Error("A is still open")
	}
	if _, ok := r.door().Policy("b.test"); !ok {
		t.Error("B was closed by the delegate of A")
	}
	if st, body := r.raw("/v1/door/open", tokDelA, `{"domain":"a.test","max_days":90}`); st != 200 {
		t.Fatalf("open its own domain: %d %s", st, body)
	}
}

// Outside the reach, and absent, are not told apart: the same status, code and text, and nothing is changed.
func TestDelegateUnknownIsUnknown(t *testing.T) {
	r := newDRig(t, true)
	before := r.door()
	cases := []struct{ name, path, theirs, absent string }{
		{"domain", "/v1/door/policy", `{"domain":"b.test","max_days":30}`, `{"domain":"n.test","max_days":30}`},
		{"domain close", "/v1/door/close", `{"domain":"b.test"}`, `{"domain":"n.test"}`},
		{"account close", "/v1/door/close", `{"account":"b1@b.test"}`, `{"account":"n1@n.test"}`},
		{"account of another domain, renamed", "/v1/door/close", `{"account":"r1@b.test"}`, `{"account":"n2@n.test"}`},
		{"revoke by account", "/v1/revoke", `{"account":"b1@b.test"}`, `{"account":"n1@n.test"}`},
		{"revoke by identifier", "/v1/revoke", `{"id":"` + r.grants["b1"].ID + `"}`, `{"id":"` + strings.Repeat("0", 32) + `"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st1, b1 := r.raw(c.path, tokDelA, c.theirs)
			st2, b2 := r.raw(c.path, tokDelA, c.absent)
			if st1 != http.StatusNotFound || st1 != st2 || b1 != b2 {
				t.Fatalf("what is not mine and what is not there differ:\n%d %s\n%d %s", st1, b1, st2, b2)
			}
			r.noB(b1)
		})
	}
	if d := r.door(); len(d.Domains) != len(before.Domains) || len(d.Closed) != len(before.Closed) {
		t.Errorf("the door changed: %+v → %+v", before, d)
	}
	for _, id := range []string{"a1", "a2", "b1", "r1"} {
		if !r.hasGrant(id) {
			t.Errorf("the grant of %s was removed", id)
		}
	}
	if !strings.Contains(r.auditText2(), `"refuse"`) {
		t.Error("a refused gesture is not in the audit log")
	}
	if !strings.Contains(r.auditText2(), `"delegue":true`) {
		t.Error("the audit log does not say the administrator is a delegated one")
	}
}

func (r *dRig) auditText2() string {
	b, err := os.ReadFile(r.log)
	if err != nil {
		r.t.Fatal(err)
	}
	return string(b)
}

// To see a domain is not to change it: a refusal that says so, and nothing done.
func TestDelegateWhoOnlySeesDoesNotChange(t *testing.T) {
	r := newDRig(t, true)
	st, body := r.raw("/v1/door/policy", tokSeeA, `{"domain":"a.test","max_days":30}`)
	if st != http.StatusForbidden || !strings.Contains(body, "forbidden") {
		t.Fatalf("%d %s", st, body)
	}
	if p, _ := r.door().Policy("a.test"); p.MaxDays == 30 {
		t.Error("the policy changed")
	}
}

func TestDelegateRevokeOwnAndNotOthers(t *testing.T) {
	r := newDRig(t, true)
	if st, body := r.raw("/v1/revoke", tokDelA, `{"id":"`+r.grants["a1"].ID+`"}`); st != 200 {
		t.Fatalf("its own grant by identifier: %d %s", st, body)
	}
	if r.hasGrant("a1") {
		t.Error("its own grant was not removed")
	}
	// a grant of B by identifier: the body cannot name an account of A beside it
	if st, _ := r.raw("/v1/revoke", tokDelA, `{"id":"`+r.grants["b1"].ID+`","account":"a2@a.test"}`); st != http.StatusBadRequest {
		t.Errorf("an identifier with an account of one's own: %d", st)
	}
	if !r.hasGrant("b1") {
		t.Error("a grant of B was removed")
	}
	if st, body := r.raw("/v1/revoke", tokDelA, `{"account":"a2@a.test"}`); st != 200 {
		t.Fatalf("its own account's grants: %d %s", st, body)
	}
	if r.hasGrant("a2") {
		t.Error("the grant of its own account was not removed")
	}
}

// A grant file that cannot be read is refused to a delegate: its account is unknown.
func TestDelegateUnreadableFileIsRefused(t *testing.T) {
	r := newDRig(t, true)
	p := filepath.Join(r.dir, "grants", r.grants["a2"].ID+".json")
	if err := os.WriteFile(p, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if st, _ := r.raw("/v1/revoke", tokDelA, `{"id":"`+r.grants["a2"].ID+`"}`); st != http.StatusNotFound {
		t.Errorf("an unreadable file, for a delegate: %d", st)
	}
	if _, err := os.Stat(p); err != nil {
		t.Error("the unreadable file was removed by a delegate")
	}
	// the global administrator keeps its way
	if st, _ := r.raw("/v1/revoke", goodToken, `{"id":"`+r.grants["a2"].ID+`"}`); st != 200 {
		t.Errorf("the global administrator removes an unreadable file: %d", st)
	}
}

func TestDelegateCloseOwnAccount(t *testing.T) {
	r := newDRig(t, true)
	st, body := r.raw("/v1/door/close", tokDelA, `{"account":"a1@a.test"}`)
	if st != 200 {
		t.Fatalf("%d %s", st, body)
	}
	r.noB(body)
	if r.hasGrant("a1") {
		t.Error("closing an account of A left its grant")
	}
	if !r.hasGrant("a2") || !r.hasGrant("b1") {
		t.Error("closing one account removed another's grant")
	}
}

// A failure to read the rights is not a refusal, and nothing is done.
func TestDelegateScopeFailure(t *testing.T) {
	r := newDRig(t, true)
	r.broken = true
	st, body := r.raw("/v1/door/policy", tokDelA, `{"domain":"a.test","max_days":30}`)
	if st != http.StatusServiceUnavailable || !strings.Contains(body, "scope_unavailable") {
		t.Fatalf("%d %s", st, body)
	}
	if p, _ := r.door().Policy("a.test"); p.MaxDays == 30 {
		t.Error("the policy changed")
	}
	if st, _ := r.raw("/v1/list", tokDelA, `{}`); st != http.StatusServiceUnavailable {
		t.Errorf("a list the rights of which could not be read: %d", st)
	}
}

// Without a Scope, as before, a delegated administrator is refused whatever it asks.
func TestDelegateWithoutScopeIsRefused(t *testing.T) {
	r := newDRig(t, false)
	for _, p := range []string{"/v1/list", "/v1/revoke", "/v1/door/close"} {
		if st, _ := r.raw(p, tokDelA, `{}`); st != http.StatusUnauthorized {
			t.Errorf("%s: %d", p, st)
		}
	}
}

// What a request reads follows the reach, never the size of the store: many accesses in B cost the delegate of A nothing.
func TestDelegateReadsFollowTheReach(t *testing.T) {
	r := newDRig(t, true)
	for i := 0; i < 40; i++ {
		id := "x" + strings.Repeat("0", 1) + string(rune('a'+i%26)) + string(rune('a'+i/26))
		r.names[id] = id + "@b.test"
		if err := r.store.Activate(id, id+"@b.test"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := r.store.Create(grant.Terms{Account: id, Address: id + "@b.test", Name: "app", Scopes: []tools.Scope{tools.ScopeSearch},
			Caps: grant.DefaultCaps}, []byte("abcdefghijklmnop"), grant.Span(7*24*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	old := maxScopeReads
	t.Cleanup(func() { maxScopeReads = old })
	maxScopeReads = 12 // fewer than the objects of B, more than what A holds
	st, body := r.raw("/v1/list", tokDelA, `{}`)
	if st != 200 {
		t.Fatalf("a delegate of two accounts, a store of forty more: %d %s", st, body)
	}
	if r.accountReads > 2 {
		t.Errorf("%d accounts were read for a delegate who holds two", r.accountReads)
	}
}

// The reach is read to the end: a cut search is a refusal, and nothing is done.
func TestDelegateCutSearchRefuses(t *testing.T) {
	r := newDRig(t, true)
	r.cut = true
	if st, _ := r.raw("/v1/list", tokDelA, `{}`); st != http.StatusRequestEntityTooLarge {
		t.Errorf("a list from a cut search: %d", st)
	}
	if st, _ := r.raw("/v1/door/close", tokDelA, `{"domain":"a.test"}`); st != http.StatusRequestEntityTooLarge {
		t.Errorf("a closure from a cut search: %d", st)
	}
	if _, ok := r.door().Policy("a.test"); !ok {
		t.Error("A was closed on a list that was cut")
	}
}

// To close a domain, to hold the right to list it: read in the reach, never deduced from a search that worked.
func TestDelegateClosingNeedsTheRightToList(t *testing.T) {
	r := newDRig(t, true)
	if st, body := r.raw("/v1/door/close", tokSetA, `{"domain":"a.test"}`); st != http.StatusForbidden {
		t.Fatalf("a delegate who changes A and may not list it closes it: %d %s", st, body)
	}
	if _, ok := r.door().Policy("a.test"); !ok {
		t.Error("A was closed")
	}
	if r.searches != 0 {
		t.Error("the accounts of A were searched for a delegate who may not list them")
	}
	// the policy does not revoke by the accounts of the domain: it asks no listing
	if st, body := r.raw("/v1/door/policy", tokSetA, `{"domain":"a.test","max_days":30}`); st != 200 {
		t.Fatalf("a policy change without the right to list: %d %s", st, body)
	}
	// holding some accounts of A, named, is not holding the domain's list
	if st, _ := r.raw("/v1/door/close", tokEntA, `{"domain":"a.test"}`); st != http.StatusNotFound {
		t.Errorf("a delegate with an account of A closes A: %d", st)
	}
}

// An account moved into a domain since its grant is revoked with the domain, as for the global administrator, and the note says so.
func TestDelegateClosingRevokesTheMoved(t *testing.T) {
	r := newDRig(t, true)
	r.names["m1"] = "m1@a.test" // renamed into A since its grant, which was made for m1@b.test
	r.scope[tokDelA]["a:m1"] = Perim{See: true, Set: true}
	if err := r.store.Activate("m1", "m1@b.test"); err != nil {
		t.Fatal(err)
	}
	_, g, err := r.store.Create(grant.Terms{Account: "m1", Address: "m1@b.test", Name: "app-m1", Scopes: []tools.Scope{tools.ScopeSearch},
		Caps: grant.DefaultCaps}, []byte("abcdefghijklmnop"), grant.Span(7*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	st, body := r.raw("/v1/door/close", tokDelA, `{"domain":"a.test"}`)
	if st != 200 {
		t.Fatalf("%d %s", st, body)
	}
	if _, err := os.Stat(filepath.Join(r.dir, "grants", g.ID+".json")); err == nil {
		t.Error("the grant of an account moved into A survived the closure of A")
	}
	if !strings.Contains(body, `"moved"`) {
		t.Errorf("the note of the moved account is not in the answer:\n%s", body)
	}
	if !r.hasGrant("b1") {
		t.Error("a grant of B was removed")
	}
	r.noB2(body)
}

// What the delegate of A reads of a closure holds nothing of B, but the address its moved account was given under.
func (r *dRig) noB2(body string) {
	r.t.Helper()
	rest := strings.ReplaceAll(body, "m1@b.test", "")
	for _, s := range []string{"b.test", `"b1"`, `"r1"`, r.grants["b1"].ID, r.grants["r1"].ID} {
		if strings.Contains(rest, s) {
			r.t.Errorf("the answer holds %q:\n%s", s, body)
		}
	}
}

// An account held one by one is in the reach: its grants are the delegate's, and it closes the account.
func TestDelegateWithAnAccountOfItsOwn(t *testing.T) {
	r := newDRig(t, true)
	_, body := r.raw("/v1/list", tokEntA, `{}`)
	if !strings.Contains(body, r.grants["a1"].ID) || strings.Contains(body, r.grants["a2"].ID) {
		t.Errorf("a delegate who holds a1 sees:\n%s", body)
	}
	if st, body := r.raw("/v1/door/close", tokEntA, `{"account":"a1@a.test"}`); st != 200 {
		t.Fatalf("close the one account it holds: %d %s", st, body)
	}
}

// The list says, for each domain a delegate sees, what it may do there: the page offers what the gateway will accept. The global
// administrator's rows carry nothing of it.
func TestDelegateListSaysWhatItMayDo(t *testing.T) {
	r := newDRig(t, true)
	for _, c := range []struct{ token, want string }{
		{tokDelA, `"can":{"set":true,"list":true}`},
		{tokSetA, `"can":{"set":true,"list":false}`},
		{tokSeeA, `"can":{"set":false,"list":false}`},
	} {
		_, body := r.raw("/v1/list", c.token, `{}`)
		if !strings.Contains(body, c.want) {
			t.Errorf("%s: %s not in\n%s", c.token, c.want, body)
		}
	}
	if _, body := r.raw("/v1/list", goodToken, `{}`); strings.Contains(body, `"can"`) {
		t.Errorf("the global administrator's list carries rights:\n%s", body)
	}
}

// n177: a delegate who holds one account by name pays nothing for the accounts closed one by one in the store.
func TestDelegateEntriesPayNothingForTheStore(t *testing.T) {
	r := newDRig(t, true)
	// the accounts closed by their address alone (the door's first format): the store keeps their addresses in a list
	var closed []string
	for i := 0; i < 40; i++ {
		closed = append(closed, "c"+string(rune('a'+i%26))+string(rune('a'+i/26))+"@b.test")
	}
	raw, err := os.ReadFile(filepath.Join(r.dir, "door.json"))
	if err != nil {
		t.Fatal(err)
	}
	var door map[string]any
	if err := json.Unmarshal(raw, &door); err != nil {
		t.Fatal(err)
	}
	door["closed"] = closed
	raw, _ = json.Marshal(door)
	if err := os.WriteFile(filepath.Join(r.dir, "door.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if d := r.door(); len(d.Closed) != 40 {
		t.Fatalf("the test did not put forty addresses in the door: %d", len(d.Closed))
	}
	old := maxScopeReads
	t.Cleanup(func() { maxScopeReads = old })
	maxScopeReads = 12
	if st, body := r.raw("/v1/list", tokEntA, `{}`); st != 200 {
		t.Fatalf("an account held by name, forty closed in the store: %d %s", st, body)
	}
}

// n178: a door that cannot be read says nothing of the accounts: a failure, never a closure that misses the moved.
func TestDelegateUnreadableDoorIsAFailure(t *testing.T) {
	r := newDRig(t, true)
	if err := os.WriteFile(filepath.Join(r.dir, "door.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if st, _ := r.raw("/v1/door/close", tokDelA, `{"domain":"a.test"}`); st != http.StatusServiceUnavailable {
		t.Errorf("a closure on a door that cannot be read: %d", st)
	}
	if st, _ := r.raw("/v1/list", tokDelA, `{}`); st != http.StatusServiceUnavailable {
		t.Errorf("a list of a door that cannot be read: %d", st)
	}
}

// n178: a domain that is not open has not been searched: the door says it is not open, and the finder is never taken from nothing.
func TestDelegateClosingAClosedDomain(t *testing.T) {
	r := newDRig(t, true)
	if st, body := r.raw("/v1/door/close", tokDelA, `{"domain":"a.test"}`); st != 200 {
		t.Fatalf("%d %s", st, body)
	}
	st, body := r.raw("/v1/door/close", tokDelA, `{"domain":"a.test"}`)
	if st != http.StatusConflict || !strings.Contains(body, "not_open") {
		t.Errorf("the closure of a domain that is closed: %d %s", st, body)
	}
}

// n179: a delegate reads the notes about what it sees and judges, and none of those that list addresses or name no object.
func TestDelegateNotes(t *testing.T) {
	r := newDRig(t, true)
	kinds := func(body string) map[string]bool {
		out := map[string]bool{}
		for _, k := range []string{"policy", "other_address", "stay_closed", "deactivated", "not_closed", "opens_on_activation", "not_read", "moved"} {
			out[k] = strings.Contains(body, `"kind":"`+k+`"`)
		}
		return out
	}
	// policy: kept, on a domain it sees
	_, body := r.raw("/v1/door/policy", tokDelA, `{"domain":"a.test","max_days":30}`)
	if !kinds(body)["policy"] {
		t.Errorf("the policy note of a domain the delegate sees is not kept:\n%s", body)
	}
	// other_address: kept, on an account it judges (an alias names a1)
	_, body = r.raw("/v1/door/close", tokDelA, `{"account":"alias-a1@a.test"}`)
	if !kinds(body)["other_address"] {
		t.Errorf("the note of the other address of an account it judges is not kept:\n%s", body)
	}
	// not_closed and opens_on_activation: said to the global administrator, not to a delegate
	global, deleg := map[string]bool{}, map[string]bool{}
	_, gb := r.raw("/v1/door/open", goodToken, `{"account":"a2@a.test"}`)
	global = kinds(gb)
	_, db := r.raw("/v1/door/open", tokDelA, `{"account":"a2@a.test"}`)
	deleg = kinds(db)
	for _, k := range []string{"not_closed", "opens_on_activation"} {
		if !global[k] {
			t.Fatalf("the test does not make the global administrator read %q:\n%s", k, gb)
		}
		if deleg[k] {
			t.Errorf("a delegate reads the note %q:\n%s", k, db)
		}
	}
	// deactivated, stay_closed: they list addresses. The global administrator reads them (the witness), a delegate does not.
	sequence := func(rg *dRig, token string) (closed, reopened string) {
		rg.raw("/v1/door/close", token, `{"account":"a1@a.test"}`) // one account closed by itself: it stays closed when the domain opens again
		_, closed = rg.raw("/v1/door/close", token, `{"domain":"a.test"}`)
		_, reopened = rg.raw("/v1/door/open", token, `{"domain":"a.test"}`)
		return
	}
	gc, gr := sequence(newDRig(t, true), goodToken)
	if !kinds(gc)["deactivated"] || !kinds(gr)["stay_closed"] {
		t.Fatalf("the test does not make the global administrator read deactivated and stay_closed:\n%s\n%s", gc, gr)
	}
	dc, dr := sequence(r, tokDelA)
	if k := kinds(dc); k["deactivated"] || k["not_read"] || k["stay_closed"] {
		t.Errorf("a delegate reads a note that lists addresses:\n%s", dc)
	}
	if kinds(dr)["stay_closed"] {
		t.Errorf("a delegate reads stay_closed:\n%s", dr)
	}
}
