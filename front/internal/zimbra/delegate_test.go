// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// The answers below are those a Zimbra 10.1.21 gave to the three delegated administrators of the trial: GetEffectiveRights on a
// domain of theirs and on another, and the faults. A target outside the reach is not refused: 200, and lists that are empty.
const (
	erSeeOnly  = `{"target":[{"id":"d1","name":"a.test","type":"domain","getAttrs":[{"all":true}],"setAttrs":[{}]}]}`
	erModify   = `{"target":[{"id":"d1","name":"a.test","type":"domain","getAttrs":[{"all":true}],"setAttrs":[{"all":true,"a":[{"n":"description"}]}]}]}`
	erStandard = `{"target":[{"id":"d1","name":"a.test","type":"domain","right":[{"n":"createAccount"}],"getAttrs":[{"all":true}],` +
		`"setAttrs":[{"a":[{"n":"description"},{"n":"zimbraDomainDefaultCOSId"}]}]}]}`
	erOutside = `{"target":[{"id":"d2","name":"b.test","type":"domain"}]}`
)

func TestAdminProveAdmin(t *testing.T) {
	ctx := admin.WithToken(context.Background(), "j")
	global := `{"id":"u1","name":"root@x.test","attrs":{"_attrs":{"zimbraIsAdminAccount":"TRUE"}}}`
	account := `{"account":[{"id":"u1","name":"root@x.test","a":[{"n":"zimbraIsAdminAccount","_content":"TRUE"}]}]}`
	delegate := `{"id":"u9","name":"d@x.test","attrs":{"_attrs":{"zimbraIsDelegatedAdminAccount":"TRUE"}}}`
	all := `{"target":[]}`
	for _, c := range []struct {
		name      string
		answers   map[string]string
		want      error // nil: proved
		global    bool
		delegated bool
	}{
		{"global administrator", map[string]string{"GetInfo": global, "GetAccount": account}, nil, true, false},
		{"delegated administrator", map[string]string{"GetInfo": delegate, "GetAllEffectiveRights": all}, nil, false, true},
		{"webmail session of a delegated administrator: refused by the administration namespace",
			map[string]string{"GetInfo": delegate, "GetAllEffectiveRights": "FAULT service.AUTH_REQUIRED no valid authtoken"}, ErrNotAdmin, false, false},
		{"permission refused to the delegate's reading of its reach",
			map[string]string{"GetInfo": delegate, "GetAllEffectiveRights": "FAULT service.PERM_DENIED denied"}, ErrNotAdmin, false, false},
		{"webmail session of a global administrator", map[string]string{"GetInfo": global, "GetAccount": "FAULT service.AUTH_REQUIRED no valid authtoken"},
			ErrNotAdmin, false, false},
		{"ordinary user", map[string]string{"GetInfo": `{"id":"u2","name":"u@x.test","attrs":{"_attrs":{}}}`}, ErrNotAdmin, false, false},
		{"expired token", map[string]string{"GetInfo": "FAULT service.AUTH_EXPIRED expired"}, ErrNotAdmin, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, s := newFakeAdmin(t, c.answers)
			who, err := s.ProveAdmin(ctx)
			switch {
			case c.want == nil && (err != nil || who.Global != c.global || who.Delegated != c.delegated || who.ID == ""):
				t.Fatalf("who %+v, err %v", who, err)
			case c.want != nil && !errors.Is(err, c.want):
				t.Fatalf("want %v, got %v (%+v)", c.want, err, who)
			}
		})
	}
}

func TestAdminDomainPerimeter(t *testing.T) {
	ctx := admin.WithToken(context.Background(), "j")
	for _, c := range []struct {
		name, answer string
		want         Perimeter
	}{
		{"modifyDomain: setAttrs is all", erModify, Perimeter{See: true, Set: true}},
		{"getDomain only", erSeeOnly, Perimeter{See: true}},
		{"the standard delegate sets some attributes, not all: it sees, and does not open", erStandard, Perimeter{See: true}},
		{"outside the reach: 200 and empty lists", erOutside, Perimeter{}},
		{"no such domain: the same as outside", "FAULT account.NO_SUCH_DOMAIN no such domain: n.test", Perimeter{}},
		{"permission denied: the same as outside", "FAULT service.PERM_DENIED permission denied", Perimeter{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, s := newFakeAdmin(t, map[string]string{"GetEffectiveRights": c.answer})
			got, err := s.DomainPerimeter(ctx, "a.test")
			if err != nil || got != c.want {
				t.Fatalf("%+v, %v; want %+v", got, err, c.want)
			}
			tg, _ := f.got["GetEffectiveRights"]["target"].(map[string]any)
			if tg["type"] != "domain" || tg["by"] != "name" || tg["_content"] != "a.test" {
				t.Errorf("target asked: %#v", tg)
			}
		})
	}
	t.Run("a failure is an error, not « nothing »", func(t *testing.T) {
		_, s := newFakeAdmin(t, map[string]string{"GetEffectiveRights": "FAULT service.FAILURE broken"})
		if _, err := s.DomainPerimeter(ctx, "a.test"); err == nil {
			t.Fatal("a failure of the server reads as a target outside the reach")
		}
	})
}

func TestAdminAccountPerimeter(t *testing.T) {
	ctx := admin.WithToken(context.Background(), "j")
	const attr = "zimbraFeatureAppSpecificPasswordsEnabled"
	acc := func(setAttrs string) string {
		return `{"target":[{"id":"u1","name":"u@a.test","type":"account","getAttrs":[{"all":true}],"setAttrs":[` + setAttrs + `]}]}`
	}
	for _, c := range []struct {
		name, answer string
		want         Perimeter
	}{
		{"the standard delegate: many attributes, not this one", acc(`{"a":[{"n":"displayName"},{"n":"zimbraPrefLocale"}]}`), Perimeter{See: true}},
		{"granted: the attribute is settable", acc(`{"a":[{"n":"displayName"},{"n":"` + attr + `"}]}`), Perimeter{See: true, Set: true}},
		{"all attributes", acc(`{"all":true}`), Perimeter{See: true, Set: true}},
		{"the attribute, under a constraint: not settable", acc(`{"a":[{"n":"` + attr + `","constraint":{"values":{"v":["TRUE"]}}}]}`), Perimeter{See: true}},
		{"all attributes, the attribute under a constraint: not settable", acc(`{"all":true,"a":[{"n":"` + attr + `","constraint":{"max":"1"}}]}`), Perimeter{See: true}},
		{"an empty constraint is none", acc(`{"a":[{"n":"` + attr + `","constraint":{}}]}`), Perimeter{See: true, Set: true}},
		{"another account of another domain: 200 and nothing", `{"target":[{"id":"u2","name":"u@b.test","type":"account"}]}`, Perimeter{}},
		{"no such account", "FAULT account.NO_SUCH_ACCOUNT no such account", Perimeter{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, s := newFakeAdmin(t, map[string]string{"GetEffectiveRights": c.answer})
			got, err := s.AccountPerimeter(ctx, "u1", attr)
			if err != nil || got != c.want {
				t.Fatalf("%+v, %v; want %+v", got, err, c.want)
			}
			tg, _ := f.got["GetEffectiveRights"]["target"].(map[string]any)
			if tg["type"] != "account" || tg["by"] != "id" || !strings.Contains(tg["_content"].(string), "u1") {
				t.Errorf("target asked: %#v (the account is read by its identifier)", tg)
			}
		})
	}
}

// GetAllEffectiveRights as the three delegates of the trial received it (shapes recorded on a Zimbra 10.1.21).
const (
	reachStandard = `{"target":[` +
		`{"type":"domain","entries":[{"entry":[{"name":"a.test"}],"rights":[{"right":[{"n":"createAccount"}],"getAttrs":[{"all":true}],"setAttrs":[{"a":[{"n":"description"}]}]}]}]},` +
		`{"type":"account","inDomains":[{"domain":[{"name":"a.test"}],"rights":[{"right":[{"n":"getAccountInfo"},{"n":"listAccount"}],"getAttrs":[{"all":true}]}]}]},` +
		`{"type":"server"}]}`
	reachModify = `{"target":[{"type":"domain","entries":[{"entry":[{"name":"a.test"}],"rights":[{"getAttrs":[{"all":true}],"setAttrs":[{"all":true}]}]}]},{"type":"account"}]}`
	reachAll    = `{"target":[{"type":"domain","all":[{"right":[{"n":"listDomain"}]}]},{"type":"account","all":[{"right":[{"n":"listAccount"}]}]}]}`
	reachNames  = `{"target":[{"type":"account","entries":[{"entry":[{"name":"u1@a.test"}],"rights":[{"getAttrs":[{"all":true}]}]}]}]}`
)

func TestAdminDelegateReach(t *testing.T) {
	ctx := admin.WithToken(context.Background(), "j")
	for _, c := range []struct {
		name, answer string
		check        func(DelegateReach) string
	}{
		{"the standard delegate: A seen, A listed, A not modifiable", reachStandard, func(r DelegateReach) string {
			if p := r.Domains["a.test"]; !p.See || p.Set || !r.Lists("a.test") || r.Lists("b.test") || r.AllDomains {
				return "wrong"
			}
			return ""
		}},
		{"modifyDomain: setAttrs all, nothing to list", reachModify, func(r DelegateReach) string {
			if p := r.Domains["a.test"]; !p.See || !p.Set || r.Lists("a.test") {
				return "wrong"
			}
			return ""
		}},
		{"rights on every domain, every account listed", reachAll, func(r DelegateReach) string {
			if !r.AllDomains || !r.ListAll || !r.Lists("anything.test") {
				return "wrong"
			}
			return ""
		}},
		{"accounts named one by one: candidates, no listing", reachNames, func(r DelegateReach) string {
			if len(r.Entries) != 1 || r.Entries[0] != "u1@a.test" || r.Lists("a.test") || len(r.Domains) != 0 {
				return "wrong"
			}
			return ""
		}},
		{"nothing", `{"target":[]}`, func(r DelegateReach) string {
			if r.AllDomains || r.ListAll || len(r.Domains)+len(r.Entries)+len(r.ListDomains) != 0 {
				return "wrong"
			}
			return ""
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, s := newFakeAdmin(t, map[string]string{"GetAllEffectiveRights": c.answer})
			r, err := s.DelegateReach(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if msg := c.check(r); msg != "" {
				t.Fatalf("%s: %+v", msg, r)
			}
		})
	}
	t.Run("a failure is an error", func(t *testing.T) {
		_, s := newFakeAdmin(t, map[string]string{"GetAllEffectiveRights": "FAULT service.FAILURE broken"})
		if _, err := s.DelegateReach(ctx); err == nil {
			t.Fatal("a failure reads as an empty reach")
		}
	})
}

func TestAdminAccountsIn(t *testing.T) {
	ctx := admin.WithToken(context.Background(), "j")
	pages := func(total, perPage int) func(map[string]any) string {
		return func(body map[string]any) string {
			off, _ := body["offset"].(float64)
			var as []string
			for i := int(off); i < total && i < int(off)+perPage; i++ {
				as = append(as, `{"id":"u`+itoa(i)+`","name":"u`+itoa(i)+`@a.test"}`)
			}
			more := "false"
			if int(off)+perPage < total {
				more = "true"
			}
			return `{"account":[` + strings.Join(as, ",") + `],"more":` + more + `,"searchTotal":` + itoa(total) + `}`
		}
	}
	t.Run("read to the end, page after page", func(t *testing.T) {
		f, s := newFakeAdmin(t, map[string]string{})
		f.by = map[string]func(map[string]any) string{"SearchDirectory": pages(450, 200)}
		got, complete, err := s.AccountsIn(ctx, "a.test", 5000)
		if err != nil || !complete || len(got) != 450 || got["u449"] != "u449@a.test" {
			t.Fatalf("%d accounts, complete %v, %v", len(got), complete, err)
		}
		if n := len(f.calls["SearchDirectory"]); n != 3 {
			t.Errorf("%d pages", n)
		}
		if f.calls["SearchDirectory"][0]["domain"] != "a.test" {
			t.Errorf("the search is not in the domain: %#v", f.calls["SearchDirectory"][0])
		}
	})
	t.Run("the bound is reached: not complete", func(t *testing.T) {
		f, s := newFakeAdmin(t, map[string]string{})
		f.by = map[string]func(map[string]any) string{"SearchDirectory": pages(450, 200)}
		if _, complete, err := s.AccountsIn(ctx, "a.test", 300); err != nil || complete {
			t.Fatalf("complete %v, %v", complete, err)
		}
	})
	t.Run("a page that fails: an error, never a short list", func(t *testing.T) {
		f, s := newFakeAdmin(t, map[string]string{})
		calls := 0
		f.by = map[string]func(map[string]any) string{"SearchDirectory": func(b map[string]any) string {
			if calls++; calls == 2 {
				return "FAULT service.FAILURE broken"
			}
			return pages(450, 200)(b)
		}}
		if got, _, err := s.AccountsIn(ctx, "a.test", 5000); err == nil || got != nil {
			t.Fatalf("%d accounts, %v", len(got), err)
		}
	})
}

func itoa(n int) string { return strconv.Itoa(n) }

// The server's own bound on a search is not a failure: the list is not complete, and the caller reads it as too many.
func TestAdminAccountsInServerBound(t *testing.T) {
	ctx := admin.WithToken(context.Background(), "j")
	f, s := newFakeAdmin(t, map[string]string{})
	calls := 0
	f.by = map[string]func(map[string]any) string{"SearchDirectory": func(b map[string]any) string {
		if calls++; calls == 3 {
			return "FAULT account.TOO_MANY_SEARCH_RESULTS too many search results returned"
		}
		off, _ := b["offset"].(float64)
		var as []string
		for i := int(off); i < int(off)+200; i++ {
			as = append(as, `{"id":"u`+strconv.Itoa(i)+`","name":"u`+strconv.Itoa(i)+`@a.test"}`)
		}
		return `{"account":[` + strings.Join(as, ",") + `],"more":true}`
	}}
	got, complete, err := s.AccountsIn(ctx, "a.test", 5000)
	if err != nil || complete || len(got) != 400 {
		t.Fatalf("%d accounts, complete %v, %v", len(got), complete, err)
	}
}

// As measured on a domain of 5 001 accounts: the server refuses the very first page. The list is empty and not complete, which is « too many »
// for the caller, never a failure to read.
func TestAdminAccountsInServerBoundAtTheFirstPage(t *testing.T) {
	ctx := admin.WithToken(context.Background(), "j")
	_, s := newFakeAdmin(t, map[string]string{"SearchDirectory": "FAULT account.TOO_MANY_SEARCH_RESULTS number of results exceeded the limit: too many search results returned"})
	got, complete, err := s.AccountsIn(ctx, "a.test", 5000)
	if err != nil || complete || len(got) != 0 {
		t.Fatalf("%d accounts, complete %v, %v", len(got), complete, err)
	}
}

// The search of a domain for a global administrator's closure takes the calendar resources too, which a resource that was signed in
// to may hold an access of; the delegates' search stays on accounts.
func TestAccountsAndResourcesIn(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{"SearchDirectory": `{"account":[{"id":"a1","name":"a1@a.test"}],"calresource":[{"id":"r1","name":"salle@a.test"}],"more":0}`})
	ctx := admin.WithToken(context.Background(), "j")
	got, complete, err := s.AccountsAndResourcesIn(ctx, "a.test", 5000)
	if err != nil || !complete || len(got) != 2 || got["r1"] != "salle@a.test" || got["a1"] != "a1@a.test" {
		t.Fatalf("%v %v %v", got, complete, err)
	}
	if f.got["SearchDirectory"]["types"] != "accounts,resources" {
		t.Errorf("types: %v", f.got["SearchDirectory"]["types"])
	}
	if _, _, err := s.AccountsIn(ctx, "a.test", 5000); err != nil || f.got["SearchDirectory"]["types"] != "accounts" {
		t.Errorf("the delegates' search: %v %v", err, f.got["SearchDirectory"]["types"])
	}
}
