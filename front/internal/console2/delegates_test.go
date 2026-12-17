// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// A world of two domains and a third that is closed, as the fake answers from it.
func scopeWorld() *fakeWorld {
	return &fakeWorld{
		Domains: []DomainLine{
			{ID: "d1", Name: "own.example", Status: StatusActive, Accounts: 2},
			{ID: "d2", Name: "other.example", Status: StatusActive, Accounts: 1},
			{ID: "d3", Name: "shut.example", Status: StatusClosed},
		},
		Accounts: []AccountDocument{
			{ID: "a1", Domain: "d1", Address: "ann@own.example", Status: StatusActive},
			{ID: "a2", Domain: "d1", Address: "bob@own.example", Status: StatusActive},
			{ID: "a3", Domain: "d2", Address: "cat@other.example", Status: StatusActive},
		},
		Lists: []ListDocument{
			{ID: "l1", Domain: "d1", Address: "all@own.example", DisplayName: "All"},
			{ID: "l2", Domain: "d2", Address: "all@other.example", DisplayName: "All"},
		},
		Found: []SearchLine{
			{Address: "ann@own.example", Primary: true, Account: "a1", Domain: "d1", Status: StatusActive},
			{Address: "ann@other.example", Primary: true, Account: "a3", Domain: "d2", Status: StatusActive},
		},
		Journal: []JournalLine{
			{Seq: 1, Actor: "root", Gesture: "domain-create"},
			{Seq: 2, Actor: "del", Gesture: "account-lock"},
			{Seq: 3, Actor: "root", Gesture: "account-lock"},
		},
	}
}

var (
	delegateTok = Caller{Token: "tok-del", IP: "203.0.113.9"}
	rootTok     = Caller{Token: "tok-root", IP: "203.0.113.9"}
	strandedTok = Caller{Token: "tok-str", IP: "203.0.113.9"}
)

func scopedAdmin(t *testing.T) (*fakeAdmin, *Admin) {
	f, a := newFakeAdmin(t)
	f.World = scopeWorld()
	f.Roles = map[string]fakeRole{
		"tok-root": {Account: "root"},
		"tok-del":  {Account: "del", Delegate: true, Domains: []string{"d1", "d3"}},
		// a delegate of a closed domain alone: the core lets it sign in, and the service has no token for it
		"tok-str": {Account: "str", Delegate: true, Domains: []string{"d3"}},
	}
	return f, a
}

func refusedWith(err error, status int, code string) bool {
	var rf *Refusal
	return asRefusal(err, &rf) && rf.Status == status && rf.Code == code
}

// What the contract says is for the administrators of the server is refused to a delegate with "forbidden", gesture by
// gesture: the list is read from the contract, so that a gesture it adds to them is tried here too.
func TestADelegateIsRefusedWhatTheContractKeepsToTheServer(t *testing.T) {
	f, a := scopedAdmin(t)
	calls := clientCalls(a)
	n := 0
	for _, o := range f.ops {
		if !f.serverOnly(o) {
			continue
		}
		n++
		call := calls[o.ID]
		if call == nil {
			t.Fatalf("no call for %s", o.ID)
		}
		// The client's calls use the token "tok-a": a delegate's, here.
		f.Roles["tok-a"] = f.Roles["tok-del"]
		if err := call(); !refusedWith(err, http.StatusForbidden, "forbidden") {
			t.Errorf("%s as a delegate: %v", o.ID, err)
		}
	}
	// The eleven gestures of the plan: five of the domains and the quota, the administrators, the settings, the services,
	// and the three of the delegations.
	if n < 11 {
		t.Errorf("%d gestures kept to the server read in the contract, there are at least 11", n)
	}
	// An administrator of the server is refused none of them.
	f.Roles["tok-a"] = f.Roles["tok-root"]
	for _, o := range f.ops {
		if f.serverOnly(o) {
			if err := calls[o.ID](); err != nil {
				t.Errorf("%s as an administrator of the server: %v", o.ID, err)
			}
		}
	}
	if len(RefusalText("forbidden")) == 0 {
		t.Error("forbidden has no sentence")
	}
}

// The fake bounds a delegate as the service does: what it lists is its domains' alone, and what is out of them is not there.
func TestTheFakeBoundsADelegateToItsActiveDomains(t *testing.T) {
	_, a := scopedAdmin(t)
	ctx := context.Background()

	me, err := a.Me(ctx, delegateTok)
	if err != nil || me.Role != RoleDelegate || me.Account != "del" || !slices.Equal(me.Domains, []string{"d1"}) {
		t.Errorf("me = %+v, %v (a closed domain is not one it administers)", me, err)
	}
	if me, err := a.Me(ctx, rootTok); err != nil || me.Role != RoleGlobal || len(me.Domains) != 0 {
		t.Errorf("me of an administrator = %+v, %v", me, err)
	}

	doms, err := a.Domains(ctx, delegateTok, "", 0)
	if err != nil || len(doms.Domains) != 1 || doms.Domains[0].ID != "d1" {
		t.Errorf("domains of a delegate = %+v, %v", doms, err)
	}
	if all, _ := a.Domains(ctx, rootTok, "", 0); len(all.Domains) != 3 {
		t.Errorf("domains of an administrator = %d", len(all.Domains))
	}

	found, err := a.Search(ctx, delegateTok, "ann", 0)
	if err != nil || len(found.Addresses) != 1 || found.Addresses[0].Domain != "d1" {
		t.Errorf("search of a delegate = %+v, %v", found, err)
	}
	if all, _ := a.Search(ctx, rootTok, "ann", 0); len(all.Addresses) != 2 {
		t.Errorf("search of an administrator = %d", len(all.Addresses))
	}

	j, err := a.Journal(ctx, delegateTok, "", 0)
	if err != nil || len(j.Lines) != 1 || j.Lines[0].Actor != "del" {
		t.Errorf("journal of a delegate = %+v, %v (its own lines)", j, err)
	}
	if all, _ := a.Journal(ctx, rootTok, "", 0); len(all.Lines) != 3 {
		t.Errorf("journal of an administrator = %d", len(all.Lines))
	}

	// Out of its domains, a domain, an account, a list and a list of another domain are not there; in them, they are.
	for name, err := range map[string]error{
		"domain":   second(a.Domain(ctx, delegateTok, "d2")),
		"closed":   second(a.Domain(ctx, delegateTok, "d3")),
		"accounts": second(a.Accounts(ctx, delegateTok, "d2", "", 0)),
		"account":  second(a.Account(ctx, delegateTok, "a3")),
		"lists":    second(a.Lists(ctx, delegateTok, "d2", "", 0)),
		"list":     second(a.List(ctx, delegateTok, "l2")),
		"create":   second(a.CreateList(ctx, delegateTok, "news@other.example", "", "", false)),
	} {
		if !refusedWith(err, http.StatusNotFound, "not_found") {
			t.Errorf("%s out of its domains: %v", name, err)
		}
	}
	if acc, err := a.Accounts(ctx, delegateTok, "d1", "", 0); err != nil || len(acc.Accounts) != 2 {
		t.Errorf("accounts of its domain = %+v, %v", acc, err)
	}
	if _, err := a.Account(ctx, delegateTok, "a1"); err != nil {
		t.Errorf("account of its domain: %v", err)
	}
	if _, err := a.CreateList(ctx, delegateTok, "news@own.example", "", "", false); err != nil {
		t.Errorf("a list in its domain: %v", err)
	}

	// A delegate of a closed domain alone has no token left: whatever it asks, the service says 401.
	for _, err := range []error{second(a.Me(ctx, strandedTok)), second(a.Domains(ctx, strandedTok, "", 0)), second(a.Search(ctx, strandedTok, "a", 0))} {
		if !refusedWith(err, http.StatusUnauthorized, "token") {
			t.Errorf("a delegate with no active domain: %v", err)
		}
	}
}

func second[T any](_ T, err error) error { return err }

// The console shows what the service answers to a delegate, and filters nothing itself: the pages of a delegate are the
// fake's bounded answers, as they come.
func TestTheConsoleShowsWhatTheServiceSaysToADelegateAndFiltersNothing(t *testing.T) {
	rg := newRig(t)
	rg.admin.World = scopeWorld()
	rg.admin.ByAccount = map[string]fakeRole{
		"root@example.test": {Account: "root"},
		"del@example.test":  {Account: "del", Delegate: true, Domains: []string{"d1"}},
	}
	rg.core.Admins["del@example.test"] = "right"
	if resp, _ := rg.signIn("del@example.test", "right"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("sign-in of a delegate = %d", resp.StatusCode)
	}
	_, page := rg.get("/admin/domaines")
	if !strings.Contains(page, "own.example") || strings.Contains(page, "other.example") || strings.Contains(page, "shut.example") {
		t.Errorf("the domains of a delegate: %.800s", page)
	}
	// And what the fake says is the fake's alone: made to say more, the console shows more.
	rg.admin.World.Domains[0].Name = "renamed.example"
	_, page = rg.get("/admin/domaines")
	if !strings.Contains(page, "renamed.example") {
		t.Errorf("the console does not show what the service says")
	}
}
