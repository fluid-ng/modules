// SPDX-License-Identifier: AGPL-3.0-or-later

package door

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/slots"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// grants numbers the names of the grants grantWith makes: a name is unique in an account.
var grants atomic.Int64

// grantWith makes another grant with its own caps, on account a or b, and returns its token.
func (f *fixture) grantWith(account, address string, caps grant.Caps, scopes ...tools.Scope) (string, *grant.Grant) {
	f.t.Helper()
	if len(scopes) == 0 {
		scopes = []tools.Scope{tools.ScopeSearch, tools.ScopeRead}
	}
	tok, g, err := f.store.Create(grant.Terms{Account: account, Address: address, Name: "Plafonds " + strconv.FormatInt(grants.Add(1), 10),
		Scopes: scopes, Caps: caps}, []byte(appPassword), grant.Span(24*time.Hour))
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { // the fixture's log check knows the main token only
		_, secret, _ := strings.Cut(strings.TrimPrefix(tok.Reveal(), grant.Prefix), "_")
		if strings.Contains(f.logs.String(), secret) {
			f.t.Errorf("the log carries a token's secret:\n%s", f.logs)
		}
	})
	return tok.Reveal(), g
}

// callAs runs one tool with a token.
func (f *fixture) callAs(bearer, name string, args any) (tools.Outcome, *tools.Problem) {
	f.t.Helper()
	sess, err := f.door.Authenticate(context.Background(), bearer, clientA)
	if err != nil {
		f.t.Fatalf("authenticate: %v", err)
	}
	defer sess.Close()
	raw, _ := json.Marshal(args)
	return sess.Call(context.Background(), name, raw)
}

// limitedAs checks that a call is refused by the caps, with this code and wait.
func (f *fixture) limitedAs(bearer, code string, retry int) {
	f.t.Helper()
	before := f.checks()
	_, p := f.callAs(bearer, tools.NameFolders, nil)
	if p == nil || p.Code != code || p.RetryAfter != retry {
		f.t.Fatalf("want %s after %d s: %+v", code, retry, p)
	}
	if f.checks() != before {
		f.t.Fatal("a refused call reached mailboxd")
	}
}

func (f *fixture) okAs(bearer string) {
	f.t.Helper()
	if _, p := f.callAs(bearer, tools.NameFolders, nil); p != nil {
		f.t.Fatalf("%+v", p)
	}
}

// 3 calls a minute: 3 at once, then one every 20 s, never more than 3 in reserve; another
// grant of the same account counts apart.
func TestCallsPerMinute(t *testing.T) {
	f := newFixture(t)
	three, _ := f.grantWith(accountA, addressA, grant.Caps{PerMinute: 3, BytesPerDay: grant.DefaultCaps.BytesPerDay})
	for range 3 {
		f.okAs(three)
	}
	f.limitedAs(three, tools.CodeRateLimited, 20)
	f.mustCall(tools.NameFolders, nil) // the fixture's own grant
	f.clock.add(10 * time.Second)
	f.limitedAs(three, tools.CodeRateLimited, 10)
	f.clock.add(10*time.Second + time.Millisecond)
	f.okAs(three)
	f.limitedAs(three, tools.CodeRateLimited, 20)
	f.clock.add(-time.Hour) // a clock that goes back gives nothing
	f.limitedAs(three, tools.CodeRateLimited, 20)
	f.clock.add(time.Hour + 10*time.Minute)
	for range 3 {
		f.okAs(three)
	}
	f.limitedAs(three, tools.CodeRateLimited, 20)
	// A call refused for its scope counts as well: it is a call.
	reader, _ := f.grantWith(accountA, addressA, grant.Caps{PerMinute: 1, BytesPerDay: 1 << 20}, tools.ScopeSearch)
	if _, p := f.callAs(reader, tools.NameRead, map[string]any{"id": "x"}); p == nil || p.Code != tools.CodeScopeNotGranted {
		t.Fatalf("%+v", p)
	}
	f.limitedAs(reader, tools.CodeRateLimited, 60)
	if !strings.Contains(f.logs.String(), `"msg":"mcp: call over the caps"`) {
		t.Fatalf("%s", f.logs)
	}
}

// The bytes of the day are those of the results' JSON. The call that crosses the cap is answered,
// the next ones are refused until the next UTC day, and the cap reached is logged once a day.
func TestBytesPerDay(t *testing.T) {
	f := newFixture(t)
	f.clock.mu.Lock()
	f.clock.t = f.clock.t.In(time.FixedZone("UTC+10", 10*3600)) // the server's zone is not the day's
	f.clock.mu.Unlock()
	big, g := f.grantWith(accountA, addressA, grant.Caps{PerMinute: 60, BytesPerDay: 1 << 20})
	out, p := f.callAs(big, tools.NameFolders, nil)
	if p != nil {
		t.Fatalf("%+v", p)
	}
	b, _ := json.Marshal(out.Value)
	f.door.mu.Lock()
	counted := f.door.meters[g.ID].bytes
	f.door.mu.Unlock()
	if counted != int64(len(b)) {
		t.Fatalf("counted %d, the result is %d bytes", counted, len(b))
	}
	// A cap of two results: two answered, the third refused.
	two, _ := f.grantWith(accountA, addressA, grant.Caps{PerMinute: 60, BytesPerDay: 2 * int64(len(b))})
	f.okAs(two)
	f.okAs(two)
	now := f.clock.now()
	midnight := now.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	wait := int(midnight.Sub(now).Seconds())
	if midnight.Sub(now) > time.Duration(wait)*time.Second {
		wait++
	}
	f.limitedAs(two, tools.CodeQuotaExceeded, wait)
	f.limitedAs(two, tools.CodeQuotaExceeded, wait)
	reached := func() int { return strings.Count(f.logs.String(), `"msg":"mcp: daily byte cap reached"`) }
	if reached() != 1 {
		t.Fatalf("%d lines:\n%s", reached(), f.logs)
	}
	// One byte: the first call of the day crosses it, and is answered.
	one, _ := f.grantWith(accountA, addressA, grant.Caps{PerMinute: 60, BytesPerDay: 1})
	f.okAs(one)
	f.limitedAs(one, tools.CodeQuotaExceeded, wait)
	if reached() != 2 {
		t.Fatalf("%d lines", reached())
	}
	f.clock.add(midnight.Sub(now) - time.Second)
	f.limitedAs(two, tools.CodeQuotaExceeded, 1)
	f.clock.add(time.Second) // the next day
	f.okAs(two)
	f.okAs(two)
	f.limitedAs(two, tools.CodeQuotaExceeded, 24*3600)
	if reached() != 3 {
		t.Fatalf("%d lines", reached())
	}
	// A problem is not counted: only results.
	f.okAs(big) // today's count
	f.door.mu.Lock()
	before := f.door.meters[g.ID].bytes
	f.door.mu.Unlock()
	if _, p := f.callAs(big, tools.NameRead, map[string]any{"id": f.ids.Seal(opaque.Message, accountA, "99999")}); p == nil {
		t.Fatal("read an unknown message")
	}
	f.door.mu.Lock()
	after := f.door.meters[g.ID].bytes
	f.door.mu.Unlock()
	if after != before {
		t.Fatalf("a problem counted %d bytes", after-before)
	}
}

// Two calls that cross the daily cap together: both are answered, the cap reached is logged once.
func TestBytesPerDayTogether(t *testing.T) {
	f := newFixture(t)
	one, _ := f.grantWith(accountA, addressA, grant.Caps{PerMinute: 60, BytesPerDay: 1})
	f.okAs(one) // its token is made, its first byte spent: it is over
	f.clock.add(24 * time.Hour)
	release1, done1 := f.heldAs(one, 0, false, tools.NameFolders, nil)
	release2, done2 := f.heldAs(one, 0, false, tools.NameFolders, nil)
	release1()
	release2()
	for _, done := range []<-chan *tools.Problem{done1, done2} {
		if p := result(t, done); p != nil {
			t.Fatalf("%+v", p)
		}
	}
	if n := strings.Count(f.logs.String(), `"msg":"mcp: daily byte cap reached"`); n != 2 { // yesterday, today
		t.Fatalf("%d lines:\n%s", n, f.logs)
	}
}

// 2 calls under way per account and 3 in all: a call past either waits for nothing, it is refused
// at once, before any login; once the calls return, the places are free again.
func TestCallsUnderWay(t *testing.T) {
	f := newFixture(t)
	was := [2]int{perAccount, inAll}
	perAccount, inAll = 2, 3
	t.Cleanup(func() { perAccount, inAll = was[0], was[1] })
	f.mustCall(tools.NameFolders, nil) // the token is made: the calls below find it
	otherA, _ := f.grantWith(accountA, addressA, grant.DefaultCaps)
	b, _ := f.grantWith(accountB, addressB, grant.DefaultCaps)
	f.okAs(otherA) // the other tokens are made as well
	f.okAs(b)
	logins, _, _ := f.state()
	release1, done1 := f.held(0, false, tools.NameFolders, nil)
	release2, done2 := f.heldAs(otherA, 0, false, tools.NameFolders, nil)
	f.limitedAs(f.bearer, tools.CodeRateLimited, 1) // a's two places are taken, by two grants
	f.limitedAs(otherA, tools.CodeRateLimited, 1)
	release3, done3 := f.heldAs(b, 0, false, tools.NameFolders, nil) // b has places
	f.limitedAs(b, tools.CodeRateLimited, 1)                         // but three are under way in all
	if n, _, _ := f.state(); n != logins {
		t.Fatalf("logged in for a refused call: %d", n-logins)
	}
	if !strings.Contains(f.logs.String(), `"msg":"mcp: too many calls under way"`) {
		t.Fatalf("%s", f.logs)
	}
	release1()
	if p := result(t, done1); p != nil {
		t.Fatalf("%+v", p)
	}
	f.okAs(b) // one place in all again, and b has its second
	release2()
	release3()
	for _, done := range []<-chan *tools.Problem{done2, done3} {
		if p := result(t, done); p != nil {
			t.Fatalf("%+v", p)
		}
	}
	f.okAs(otherA)
	f.door.mu.Lock()
	defer f.door.mu.Unlock()
	if f.door.inUse != 0 || len(f.door.busy) != 0 {
		t.Fatalf("places left taken: %d %v", f.door.inUse, f.door.busy)
	}
}

// The places towards the core the door shares with the modules' socket: an account whose share
// the modules hold has none at the door, and gets one back when they give theirs back; the door's
// calls give back what they took.
func TestSharedSlots(t *testing.T) {
	f := newFixture(t)
	shared := slots.New(slots.InAll, slots.PerAccount)
	f.door.slots = shared
	f.mustCall(tools.NameFolders, nil)
	if shared.InUse() != 0 {
		t.Fatalf("witness: %d places left taken", shared.InUse())
	}
	for range slots.PerAccount {
		if !shared.Enter(accountA) {
			t.Fatal("the modules' places refused")
		}
	}
	f.limitedAs(f.bearer, tools.CodeRateLimited, 1)
	shared.Leave(accountA)
	f.mustCall(tools.NameFolders, nil)
	if shared.InUse() != slots.PerAccount-1 {
		t.Fatalf("%d places taken, the modules' %d", shared.InUse(), slots.PerAccount-1)
	}
}

// A call that outlives its deadline is given up, and not played again; its place is free again.
func TestCallDeadline(t *testing.T) {
	f := newFixture(t)
	was := callTime
	callTime = 50 * time.Millisecond
	t.Cleanup(func() { callTime = was })
	f.mustCall(tools.NameFolders, nil)
	logins, _, _ := f.state()
	_, done := f.held(0, false, tools.NameFolders, nil)
	start := time.Now()
	p := result(t, done)
	if p == nil || p.Code != tools.CodeUnavailable {
		t.Fatalf("%+v", p)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("took %v", took)
	}
	if n, _, _ := f.state(); n != logins {
		t.Fatal("played again")
	}
	f.door.mu.Lock()
	inUse := f.door.inUse
	f.door.mu.Unlock()
	if inUse != 0 {
		t.Fatalf("%d places taken", inUse)
	}
	callTime = was
	f.mustCall(tools.NameFolders, nil)
}

// The reading of a mail body has its own deadline: a reading stopped there is logged, and the
// call is answered with what the extractor gives.
func TestReadDeadline(t *testing.T) {
	f := newFixture(t)
	was := readTime
	readTime = 20 * time.Millisecond
	t.Cleanup(func() { readTime = was })
	var gotDeadline bool
	f.door.extract = func(ctx context.Context, m core.Message, budget int) tools.Body {
		_, gotDeadline = ctx.Deadline()
		<-ctx.Done()
		return tools.Body{Truncated: true, HiddenText: true}
	}
	f.read(f.seed.Ordinary)
	if !gotDeadline {
		t.Fatal("no deadline")
	}
	stopped := func() int { return strings.Count(f.logs.String(), "reading stopped at its deadline") }
	if stopped() != 1 {
		t.Fatalf("%s", f.logs)
	}
	f.door.extract = tools.ModelText
	f.read(f.seed.Ordinary)
	if stopped() != 1 {
		t.Fatal("a reading in time was logged")
	}
	// A call cancelled by its client is not a reading stopped at its deadline.
	f.door.extract = func(ctx context.Context, m core.Message, budget int) tools.Body {
		<-ctx.Done()
		return tools.Body{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	sess, err := f.door.Authenticate(ctx, f.bearer, clientA)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	readTime = time.Minute
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	raw, _ := json.Marshal(map[string]any{"id": f.ids.Seal(opaque.Message, accountA, f.seed.Ordinary)})
	sess.Call(ctx, tools.NameRead, raw)
	if stopped() != 1 {
		t.Fatal("a cancelled call was logged as a deadline")
	}
}

// An unavailable that is not a lost session is not played again: one call to mailboxd, the same
// token kept for the next call.
func TestUnavailableIsNotPlayedAgain(t *testing.T) {
	f := newFixture(t)
	f.mustCall(tools.NameFolders, nil)
	f.core.mu.Lock()
	f.core.failNext = core.ErrUnavailable
	f.core.mu.Unlock()
	before := f.checks()
	if _, p := f.call(tools.NameFolders, nil); p == nil || p.Code != tools.CodeUnavailable {
		t.Fatalf("%+v", p)
	}
	if n := f.checks() - before; n != 1 {
		t.Fatalf("mailboxd asked %d times", n)
	}
	f.mustCall(tools.NameFolders, nil)
	if logins, live, ended := f.state(); logins != 1 || len(live) != 1 || len(ended) != 0 {
		t.Fatalf("logins %d live %v ended %v", logins, live, ended)
	}
}

// The meters that no longer count are forgotten at the sweep; one with bytes of the day is kept.
func TestMetersPruned(t *testing.T) {
	f := newFixture(t)
	now := f.clock.now()
	f.clock.add(now.Truncate(24 * time.Hour).Add(36 * time.Hour).Sub(now)) // noon tomorrow: no day changes below
	reader, rg := f.grantWith(accountA, addressA, grant.DefaultCaps, tools.ScopeSearch)
	if _, p := f.callAs(reader, tools.NameRead, map[string]any{"id": "x"}); p == nil {
		t.Fatal("read without the scope")
	}
	f.mustCall(tools.NameFolders, nil)
	has := func(id string) bool {
		f.door.mu.Lock()
		defer f.door.mu.Unlock()
		return f.door.meters[id] != nil
	}
	f.clock.add(59 * time.Second)
	f.door.sweep()
	if !has(rg.ID) || !has(f.grant.ID) {
		t.Fatal("a meter within its minute forgotten")
	}
	f.clock.add(time.Second)
	f.door.sweep()
	if has(rg.ID) || !has(f.grant.ID) {
		t.Fatalf("pruned wrong: %v %v", has(rg.ID), has(f.grant.ID))
	}
	f.clock.add(24 * time.Hour)
	f.door.sweep()
	if has(f.grant.ID) {
		t.Fatal("yesterday's meter kept")
	}
}
