// SPDX-License-Identifier: AGPL-3.0-or-later

package door

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/fakecore"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

var clientB = netip.MustParseAddr("198.51.100.20")

// lines returns the audit log's lines, decoded.
func (f *fixture) lines() []audit.Event {
	f.t.Helper()
	b, err := os.ReadFile(f.trail)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []audit.Event
	for l := range bytes.Lines(b) {
		var e audit.Event
		if err := json.Unmarshal(l, &e); err != nil {
			f.t.Fatalf("%q: %v", l, err)
		}
		out = append(out, e)
	}
	return out
}

// only returns the lines of one action.
func only(events []audit.Event, action string) []audit.Event {
	return slices.DeleteFunc(slices.Clone(events), func(e audit.Event) bool { return e.Action != action })
}

// authAs presents a token from an address, and returns the refusal, if any.
func (f *fixture) authAs(bearer string, from netip.Addr) error {
	f.t.Helper()
	sess, err := f.door.Authenticate(context.Background(), bearer, from)
	if err == nil {
		sess.Close()
	}
	return err
}

// Each call leaves one line: the account, the grant, the client's address, the tool, its scope,
// the names of the search fields used, the items and bytes given, the result.
func TestAuditCallLines(t *testing.T) {
	f := newFixture(t)
	f.mustCall(tools.NameFolders, nil)
	found := f.mustCall(tools.NameSearch, map[string]any{"text": "Réunion", "unread": true})
	read := f.read(f.seed.Ordinary)
	calls := only(f.lines(), audit.ActionCall)
	if len(calls) != 3 {
		t.Fatalf("%d lines: %+v", len(calls), calls)
	}
	for i, want := range []struct {
		tool, scope string
		fields      []string
	}{
		{tools.NameFolders, string(tools.ScopeSearch), nil},
		{tools.NameSearch, string(tools.ScopeSearch), []string{"text", "unread"}},
		{tools.NameRead, string(tools.ScopeRead), nil},
	} {
		e := calls[i]
		if e.Tool != want.tool || e.Scope != want.scope || !slices.Equal(e.Fields, want.fields) || e.Result != audit.ResultOK ||
			e.Code != "" || e.IP != clientA.String() || e.Items < 1 || e.Bytes < 1 {
			t.Errorf("line %d: %+v", i, e)
		}
		if *e.Account != (audit.Account{ID: accountA, Address: addressA}) || *e.Grant != (audit.Grant{ID: f.grant.ID, Name: "Essai"}) {
			t.Errorf("line %d: %+v %+v", i, e.Account, e.Grant)
		}
	}
	b, _ := json.Marshal(found)
	if calls[1].Bytes != int64(len(b)) || calls[2].Bytes != int64(len(read)) || calls[2].Items != 1 {
		t.Errorf("bytes %d (want %d), %d (want %d), items %d", calls[1].Bytes, len(b), calls[2].Bytes, len(read), calls[2].Items)
	}
	// The length is the door's clock's.
	slow := func(ctx context.Context, m core.Message, budget int) tools.Body {
		f.clock.add(1500 * time.Millisecond)
		return tools.ModelText(ctx, m, budget)
	}
	d, _ := New(Config{Store: f.store, Core: f.core, IDs: f.ids, Extract: slow, Audit: f.audit, Now: f.clock.now})
	sess, err := d.Authenticate(context.Background(), f.bearer, clientA)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	raw, _ := json.Marshal(map[string]any{"id": f.ids.Seal(opaque.Message, accountA, f.seed.Ordinary)})
	if _, p := sess.Call(context.Background(), tools.NameRead, raw); p != nil {
		t.Fatal(p)
	}
	if calls := only(f.lines(), audit.ActionCall); calls[3].DurationMS != 1500 {
		t.Errorf("length %d ms", calls[3].DurationMS)
	}
}

// untilMidnight is the Retry-After of a day's cap: the seconds to midnight UTC, rounded up.
func (f *fixture) untilMidnight() int {
	now := f.clock.now()
	midnight := now.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	wait := int(midnight.Sub(now).Seconds())
	if midnight.Sub(now) > time.Duration(wait)*time.Second {
		wait++
	}
	return wait
}

// A refused call has its line too, with its code: over the caps, outside the grant's scopes, an
// unknown tool (whose name the client chose, and which is not written), mailboxd unavailable.
func TestAuditRefusedCalls(t *testing.T) {
	f := newFixture(t, tools.ScopeSearch)
	if _, p := f.call(tools.NameRead, map[string]any{"id": "x"}); p == nil || p.Code != tools.CodeScopeNotGranted {
		t.Fatalf("%+v", p)
	}
	if _, p := f.call("CANARI-outil-invente", nil); p == nil {
		t.Fatal("an unknown tool ran")
	}
	f.core.failNext = core.ErrUnavailable
	if _, p := f.call(tools.NameFolders, nil); p == nil || p.Code != tools.CodeUnavailable {
		t.Fatalf("%+v", p)
	}
	one, _ := f.grantWith(accountA, addressA, grant.Caps{PerMinute: 1, BytesPerDay: grant.DefaultCaps.BytesPerDay}, tools.ScopeSearch)
	f.okAs(one)
	f.limitedAs(one, tools.CodeRateLimited, 60)
	calls := only(f.lines(), audit.ActionCall)
	if len(calls) != 5 {
		t.Fatalf("%d lines: %+v", len(calls), calls)
	}
	for i, want := range []struct{ tool, result, code string }{
		{tools.NameRead, audit.ResultRefused, tools.CodeScopeNotGranted},
		{"", audit.ResultRefused, tools.CodeInvalidRequest},
		{tools.NameFolders, audit.ResultError, tools.CodeUnavailable},
		{tools.NameFolders, audit.ResultOK, ""},
		{tools.NameFolders, audit.ResultRefused, tools.CodeRateLimited},
	} {
		e := calls[i]
		if e.Tool != want.tool || e.Result != want.result || e.Code != want.code {
			t.Errorf("line %d: %+v, want %+v", i, e, want)
		}
		if want.result != audit.ResultOK && (e.Items != 0 || e.Bytes != 0 || e.Fields != nil) {
			t.Errorf("line %d: a refusal gave %+v", i, e)
		}
	}
	if calls[1].Scope != "" || strings.Contains(readTrail(t, f), "CANARI-outil") {
		t.Error("the made-up tool name reached the log")
	}
}

func readTrail(t *testing.T, f *fixture) string {
	t.Helper()
	b, err := os.ReadFile(f.trail)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A result whose line cannot be written is withheld; the next call, once the log takes lines
// again, is answered.
func TestAuditWithholds(t *testing.T) {
	f := newFixture(t)
	f.mustCall(tools.NameFolders, nil)
	if err := os.Remove(f.trail); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(f.trail, 0o700); err != nil {
		t.Fatal(err)
	}
	out, p := f.call(tools.NameSearch, map[string]any{"text": "Réunion"})
	if p == nil || p.Code != tools.CodeUnavailable || out.Value != nil || out.Items != 0 || out.Fields != nil {
		t.Fatalf("a result left without its line: %+v %+v", out, p)
	}
	if !strings.Contains(f.logs.String(), "mcp: audit line not written, the result is withheld") {
		t.Fatalf("not said: %s", f.logs)
	}
	if err := os.Remove(f.trail); err != nil {
		t.Fatal(err)
	}
	f.mustCall(tools.NameFolders, nil)
	if calls := only(f.lines(), audit.ActionCall); len(calls) != 1 || calls[0].Result != audit.ResultOK {
		t.Fatalf("%+v", calls)
	}
}

// Neither the audit log nor its journald copy carries mail content: a synthetic message whose
// subject, body, sender and recipient carry a marker is searched for by that marker in every
// field, and read; the marker is nowhere, nor the token, nor the application password, nor the
// canaries of the synthetic mailbox (trial A31). On Zimbra's side, and on the Go core's, whose
// gateway secret and tokens are withheld too.
func TestAuditCarriesNoContent(t *testing.T) {
	for _, c := range []struct {
		name string
		new  func(*testing.T, ...tools.Scope) *fixture
	}{{"zimbra", newFixture}, {"gocore", newGoFixture}} {
		t.Run(c.name, func(t *testing.T) {
			f := c.new(t)
			read := journaldStub(t, f)
			const marker = "MARQUEUR-AUDIT-4417"
			id := f.core.mail.AddMessage(f.grant.Account, core.Message{Header: core.Header{Folder: fakecore.InboxID,
				From: core.Address{Name: marker, Address: "expediteur-" + strings.ToLower(marker) + "@example.test"},
				To:   []core.Address{{Name: "Compte d'essai", Address: addressA}}, Subject: "Sujet " + marker, Date: f.clock.now()},
				Text: "Corps du message " + marker + ", à ne jamais journaliser.",
				HTML: "<p>Corps HTML " + marker + "</p>"})
			found, _ := json.Marshal(f.mustCall(tools.NameSearch, map[string]any{"text": marker, "subject": marker,
				"from": "expediteur-" + strings.ToLower(marker) + "@example.test", "to": addressA}))
			if !strings.Contains(string(found), marker) {
				t.Fatalf("the marked message was not found: %s", found)
			}
			if text := f.read(id); !strings.Contains(text, marker) {
				t.Fatalf("the marked message was not read: %s", text)
			}
			for _, m := range append([]string{f.seed.Ordinary, f.seed.External}, f.seed.Hidden...) {
				f.read(m)
			}
			f.core.mail.SetTrap(true) // an alert, with its grant
			f.mustCall(tools.NameSearch, map[string]any{"limit": 50})
			trail := readTrail(t, f)
			var copies strings.Builder
			for {
				e, ok := read()
				if !ok {
					break
				}
				for k, v := range e {
					copies.WriteString(k + "=" + v + "\n")
				}
			}
			if strings.Count(copies.String(), "FLUIDNG_AUDIT_LIGNE=") != strings.Count(trail, "\n") {
				t.Fatalf("journald got %d lines, the file %d", strings.Count(copies.String(), "FLUIDNG_AUDIT_LIGNE="), strings.Count(trail, "\n"))
			}
			if !strings.Contains(copies.String(), "PRIORITY=1") || len(only(f.lines(), audit.ActionAlert)) == 0 {
				t.Fatal("no alert")
			}
			_, secret, _ := strings.Cut(strings.TrimPrefix(f.bearer, grant.Prefix), "_")
			for name, text := range map[string]string{"file": trail, "journald": copies.String()} {
				withheld := []string{marker, strings.ToLower(marker), f.bearer, secret, appPassword, "zt-"}
				if f.onGo {
					withheld = append(withheld, goSecret, "gt-")
				}
				for _, s := range append(withheld, append(f.seed.Canaries, f.seed.HiddenOrders...)...) {
					if strings.Contains(text, s) {
						t.Errorf("the %s carries %q", name, s)
					}
				}
			}
			if fields := only(f.lines(), audit.ActionCall)[0].Fields; !slices.Equal(fields, []string{"text", "from", "to", "subject"}) {
				t.Errorf("fields %v", fields)
			}
		})
	}
}

// journaldStub copies the fixture's audit log to a socket that listens like journald, and returns
// a reader of its entries: false once none comes. Like journald, it reads each entry as it comes:
// on Linux, a sender to a datagram socket whose queue is full waits, and that queue holds
// net.unix.max_dgram_qlen datagrams, 10 where nothing raised it.
func journaldStub(t *testing.T, f *fixture) func() (map[string]string, bool) {
	t.Helper()
	dir, err := os.MkdirTemp("", "jd") // a short path: socket names are bounded
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	c, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: sock, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadBuffer(4 << 20)
	var (
		mu      sync.Mutex
		entries []map[string]string
		came    = make(chan struct{}, 1)
		done    = make(chan struct{})
	)
	go func() {
		defer close(done)
		buf := make([]byte, 1<<20)
		for {
			n, err := c.Read(buf)
			if err != nil {
				return // closed at the end of the test
			}
			e, err := journalEntry(buf[:n])
			if err != nil {
				t.Errorf("journald got %q: %v", buf[:n], err)
				return
			}
			mu.Lock()
			entries = append(entries, e)
			mu.Unlock()
			select {
			case came <- struct{}{}:
			default:
			}
		}
	}()
	// The reader stops before the test ends: it may still fail it.
	t.Cleanup(func() { c.Close(); <-done })
	j, err := audit.DialJournal(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	f.audit.CopyTo(j)
	return func() (map[string]string, bool) {
		none := time.After(200 * time.Millisecond)
		for {
			mu.Lock()
			if len(entries) > 0 {
				e := entries[0]
				entries = entries[1:]
				mu.Unlock()
				return e, true
			}
			mu.Unlock()
			select {
			case <-came:
			case <-none:
				return nil, false
			}
		}
	}
}

// journalEntry decodes one datagram of journald's native protocol: KEY=value lines, or a KEY line
// followed by the value's size, the value and a newline.
func journalEntry(b []byte) (map[string]string, error) {
	out := map[string]string{}
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			return nil, errors.New("a field without its newline")
		}
		line := string(b[:i])
		b = b[i+1:]
		if k, v, ok := strings.Cut(line, "="); ok {
			out[k] = v
			continue
		}
		if len(b) < 8 {
			return nil, errors.New("a binary field without its size")
		}
		size := binary.LittleEndian.Uint64(b[:8])
		if b = b[8:]; uint64(len(b)) < size+1 || b[size] != '\n' {
			return nil, errors.New("a binary field shorter than its size")
		}
		out[line], b = string(b[:size]), b[size+1:]
	}
	return out, nil
}

// A grant used from another source than its last use (an IPv4 address, an IPv6 address by its /64)
// raises an alert, with the new address and the previous one; its first use, the same address
// again (an IPv4 address written as IPv6 included), or a request without an address do not. One
// alert per grant within moveWindow: the changes in between are counted, and told by the next
// alert. The grant's file keeps the address of its last write, at most once a minute (Touch).
func TestAlertNewAddress(t *testing.T) {
	f := newFixture(t)
	for _, from := range []netip.Addr{clientA, clientA, clientB, clientB, netip.AddrFrom16(clientA.As16()), clientA, {}, clientB} {
		if err := f.authAs(f.bearer, from); err != nil {
			t.Fatal(err)
		}
	}
	// The file kept A, written at the first use: B three times is a change three times, told once.
	alerts := only(f.lines(), audit.ActionAlert)
	if len(alerts) != 1 || alerts[0].Code != AlertNewAddress || alerts[0].IP != clientB.String() ||
		alerts[0].Detail != "previous address: "+clientA.String() || alerts[0].Grant == nil || alerts[0].Grant.ID != f.grant.ID ||
		alerts[0].Account.Address != addressA {
		t.Fatalf("%d alerts: %+v", len(alerts), alerts)
	}
	// The window over, B again: told, with the two changes not told.
	f.clock.add(moveWindow)
	if err := f.authAs(f.bearer, clientB); err != nil {
		t.Fatal(err)
	}
	alerts = only(f.lines(), audit.ActionAlert)
	if len(alerts) != 2 || alerts[1].IP != clientB.String() ||
		alerts[1].Detail != "previous address: "+clientA.String()+"; 2 other address change(s) since the previous alert" {
		t.Fatalf("%d alerts: %+v", len(alerts), alerts)
	}
	// B again, within the new window (the store's clock is the real one: its file still has A):
	// counted, not told.
	if err := f.authAs(f.bearer, clientB); err != nil {
		t.Fatal(err)
	}
	if n := len(only(f.lines(), audit.ActionAlert)); n != 2 {
		t.Fatalf("%d alerts", n)
	}
	f.clock.add(moveWindow)
	f.door.sweep()
	f.door.mu.Lock()
	kept := len(f.door.moves)
	f.door.mu.Unlock()
	if kept != 1 {
		t.Fatalf("%d grant(s) kept: a change not told yet is kept", kept)
	}
}

// A grant of an earlier activation, presented with its secret, raises an alert: its code, the
// account, the grant, the address. One per grant within moveWindow: the refusals in between are
// counted, and told by the next alert. A wrong secret for the same identifier raises none: only the
// holder of the grant's secret meets this refusal.
func TestAlertBeforeActivation(t *testing.T) {
	f := newFixture(t)
	// Its file left, the account activated again under a door of the first format.
	os.WriteFile(filepath.Join(f.dir, "door.json"), []byte(`{"domains":["example.test"]}`), 0o600)
	if err := f.store.Activate(accountA, addressA); err != nil {
		t.Fatal(err)
	}
	const detail = "grant outside the account's current activation, presented with its secret: refused, it will not serve again"
	id, _, _ := strings.Cut(strings.TrimPrefix(f.bearer, grant.Prefix), "_")
	_, otherSecret, _ := strings.Cut(strings.TrimPrefix(grant.NewToken().Reveal(), grant.Prefix), "_")
	for _, bearer := range []string{grant.Prefix + id + "_" + otherSecret, f.bearer, f.bearer, f.bearer} {
		if err := f.authAs(bearer, clientA); refusal(t, err) == "" {
			t.Fatal("accepted")
		}
	}
	alerts := only(f.lines(), audit.ActionAlert)
	if len(alerts) != 1 || alerts[0].Code != AlertBeforeActivation || alerts[0].IP != clientA.String() || alerts[0].Detail != detail ||
		alerts[0].Account == nil || *alerts[0].Account != (audit.Account{ID: accountA, Address: addressA}) ||
		alerts[0].Grant == nil || *alerts[0].Grant != (audit.Grant{ID: f.grant.ID, Name: "Essai"}) {
		t.Fatalf("%d alerts: %+v", len(alerts), alerts)
	}
	// The window over: told again, with the two refusals not told.
	f.clock.add(moveWindow)
	if err := f.authAs(f.bearer, clientB); refusal(t, err) != grant.ReasonBeforeActivation {
		t.Fatal(err)
	}
	alerts = only(f.lines(), audit.ActionAlert)
	if len(alerts) != 2 || alerts[1].IP != clientB.String() ||
		alerts[1].Detail != detail+"; 2 other refusal(s) of this grant since the previous alert" {
		t.Fatalf("%d alerts: %+v", len(alerts), alerts)
	}
	// Kept until its window is over with nothing left to tell.
	f.clock.add(moveWindow)
	f.door.sweep()
	f.door.mu.Lock()
	kept := len(f.door.earliers)
	f.door.mu.Unlock()
	if kept != 0 {
		t.Fatalf("%d grant(s) kept", kept)
	}
}

// A grant whose window is over with nothing left to tell is forgotten by the sweep, and not before.
func TestMovesForgotten(t *testing.T) {
	f := newFixture(t)
	for _, from := range []netip.Addr{clientA, clientB} {
		if err := f.authAs(f.bearer, from); err != nil {
			t.Fatal(err)
		}
	}
	kept := func() int {
		f.door.mu.Lock()
		defer f.door.mu.Unlock()
		return len(f.door.moves)
	}
	f.clock.add(moveWindow - time.Second)
	f.door.sweep()
	if n := kept(); n != 1 {
		t.Fatalf("%d grant(s) kept within the window", n)
	}
	f.clock.add(time.Second)
	f.door.sweep()
	if n := kept(); n != 0 {
		t.Fatalf("%d grant(s) kept past the window, nothing to tell", n)
	}
}

// The test (froida_touch_flood_test.go): one token, two addresses of one /64 in turn,
// and requests without a tool call. No alert, and the grant's file is written once.
func TestAddressesInTurn(t *testing.T) {
	f := newFixture(t)
	a := netip.MustParseAddr("2001:db8:1:2::a")
	b := netip.MustParseAddr("2001:db8:1:2::b") // the same /64
	if err := f.authAs(f.bearer, a); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.dir, "grants", f.grant.ID+".json")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 200 {
		from := a
		if i%2 == 0 {
			from = b
		}
		if err := f.authAs(f.bearer, from); err != nil {
			t.Fatal(err)
		}
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(only(f.lines(), audit.ActionAlert)); n != 0 || !os.SameFile(before, after) {
		t.Fatalf("%d alert(s) ; the file rewritten: %v", n, !os.SameFile(before, after))
	}
	// Two IPv4 addresses in turn: one alert in the window, the file still written once.
	c := netip.MustParseAddr("192.0.2.9")
	for i := range 200 {
		from := c
		if i%2 == 0 {
			from = clientA
		}
		if err := f.authAs(f.bearer, from); err != nil {
			t.Fatal(err)
		}
	}
	after, _ = os.Stat(path)
	if n := len(only(f.lines(), audit.ActionAlert)); n != 1 || !os.SameFile(before, after) {
		t.Fatalf("%d alert(s) ; the file rewritten: %v", n, !os.SameFile(before, after))
	}
}

// A series of token refusals from one source raises one alert per window: an IPv4 address, an IPv6
// address by its /64. Past the sources counted apart, the others are counted together.
func TestAlertTokenFailures(t *testing.T) {
	defer func(n, k int) { failAlert, failTracked = n, k }(failAlert, failTracked)
	failAlert, failTracked = 3, 3
	f := newFixture(t)
	bad := func(from netip.Addr, n int) {
		t.Helper()
		for range n {
			if err := f.authAs("zcsng_mcp_pas-un-jeton", from); err == nil {
				t.Fatal("a bad token passed")
			}
		}
	}
	count := func() []audit.Event {
		b, _ := os.ReadFile(f.trail)
		if len(b) == 0 {
			return nil
		}
		return only(f.lines(), audit.ActionAlert)
	}
	bad(clientA, 2)
	if n := len(count()); n != 0 {
		t.Fatalf("%d alerts before the series", n)
	}
	bad(clientA, 1)
	bad(clientA, 5)
	six1 := netip.MustParseAddr("2001:db8:1:2::1")
	bad(six1, 2)
	bad(netip.MustParseAddr("2001:db8:1:2:ffff::9"), 1) // the same /64
	bad(netip.MustParseAddr("2001:db8:1:3::1"), 2)      // another /64: 2 only
	alerts := count()
	if len(alerts) != 2 {
		t.Fatalf("%d alerts: %+v", len(alerts), alerts)
	}
	if e := alerts[0]; e.Code != AlertTokenFailures || e.IP != clientA.String() || e.Grant != nil ||
		e.Detail != "3 token refusals in less than 10 min from this source" {
		t.Errorf("%+v", e)
	}
	if e := alerts[1]; e.Code != AlertTokenFailures || e.IP != "2001:db8:1:2::/64" {
		t.Errorf("%+v", e)
	}
	// Three sources are counted: the fourth and the next ones together, under one alert.
	bad(netip.MustParseAddr("192.0.2.1"), 1)
	bad(netip.MustParseAddr("192.0.2.2"), 1)
	bad(netip.MustParseAddr("192.0.2.3"), 1)
	alerts = count()
	if len(alerts) != 3 || alerts[2].Code != AlertFailuresSpread || alerts[2].IP != "" ||
		alerts[2].Detail != "3 token refusals in less than 10 min, from sources beyond the 3 counted apart" {
		t.Fatalf("%+v", alerts)
	}
	// The window over, the sources are forgotten at the sweep, and a series counts again.
	f.clock.add(failWindow)
	f.door.sweep()
	f.door.mu.Lock()
	left := len(f.door.fails)
	f.door.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d sources kept", left)
	}
	bad(clientA, 3)
	bad(netip.MustParseAddr("192.0.2.4"), 3)
	if alerts = count(); len(alerts) != 5 || alerts[3].IP != clientA.String() || alerts[4].IP != "192.0.2.4" {
		t.Fatalf("%+v", alerts)
	}
	// A window still open keeps its source; a clock gone back starts a new window.
	f.clock.add(failWindow - time.Second)
	f.door.sweep()
	f.door.mu.Lock()
	left = len(f.door.fails)
	f.door.mu.Unlock()
	if left != 2 {
		t.Fatalf("%d sources kept", left)
	}
	f.clock.add(-time.Hour)
	bad(clientA, 3)
	if alerts = count(); len(alerts) != 6 {
		t.Fatalf("%+v", alerts)
	}
	// A store that cannot be read is no token refusal.
	d, _ := New(Config{Store: failingStore{Store: f.store, check: errors.New("disk")}, Core: f.core, IDs: f.ids,
		Extract: tools.ModelText, Audit: f.audit, Now: f.clock.now})
	for range 5 {
		if _, err := d.Authenticate(context.Background(), "zcsng_mcp_x", clientB); err == nil {
			t.Fatal("authenticated")
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.fails) != 0 {
		t.Fatalf("counted: %v", d.fails)
	}
}

// The tools' alarm and the daily cap are alerts, with their grant.
func TestAlertsOfTheCalls(t *testing.T) {
	f := newFixture(t)
	f.core.mail.SetTrap(true)
	f.mustCall(tools.NameSearch, map[string]any{"limit": 50})
	f.core.mail.SetTrap(false)
	small, g := f.grantWith(accountA, addressA, grant.Caps{PerMinute: 60, BytesPerDay: 1})
	f.okAs(small)
	f.limitedAs(small, tools.CodeQuotaExceeded, f.untilMidnight())
	alerts := only(f.lines(), audit.ActionAlert)
	var perimeter, capped int
	for _, e := range alerts {
		switch e.Code {
		case tools.AlarmOutOfPerimeter:
			perimeter++
			if e.Grant.ID != f.grant.ID || e.IP != clientA.String() || e.Account.ID != accountA {
				t.Errorf("%+v", e)
			}
		case AlertDailyCap:
			capped++
			if e.Grant.ID != g.ID || e.Detail != "daily cap reached: 1 bytes" || e.IP != clientA.String() {
				t.Errorf("%+v", e)
			}
		default:
			t.Errorf("%+v", e)
		}
	}
	if perimeter == 0 || capped != 1 {
		t.Fatalf("%d %d: %+v", perimeter, capped, alerts)
	}
}

// An alert that cannot be written is said in the process log; the request goes on.
func TestAlertNotWritten(t *testing.T) {
	f := newFixture(t)
	if err := f.authAs(f.bearer, clientA); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(f.trail); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Mkdir(f.trail, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := f.authAs(f.bearer, clientB); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.logs.String(), `"msg":"mcp: alert not written to the audit log","alert":"new_address"`) {
		t.Fatalf("not said: %s", f.logs)
	}
	if err := os.Remove(f.trail); err != nil {
		t.Fatal(err)
	}
}

// What token refusals are counted by: an IPv4 address mapped into IPv6 is that address; requests
// without an address are one source, whose alert names none; a window lasts failWindow exactly.
func TestTokenFailureSources(t *testing.T) {
	defer func(n int) { failAlert = n }(failAlert)
	failAlert = 3
	f := newFixture(t)
	bad := func(from netip.Addr, n int) {
		t.Helper()
		for range n {
			if err := f.authAs("zcsng_mcp_pas-un-jeton", from); err == nil {
				t.Fatal("a bad token passed")
			}
		}
	}
	plain := netip.MustParseAddr("192.0.2.30")
	bad(plain, 1)
	bad(netip.AddrFrom16(plain.As16()), 1)
	bad(plain, 1)
	alerts := only(f.lines(), audit.ActionAlert)
	if len(alerts) != 1 || alerts[0].IP != "192.0.2.30" {
		t.Fatalf("%+v", alerts)
	}
	bad(netip.Addr{}, 3)
	alerts = only(f.lines(), audit.ActionAlert)
	if len(alerts) != 2 || alerts[1].IP != "" || alerts[1].Code != AlertTokenFailures {
		t.Fatalf("%+v", alerts)
	}
	other := netip.MustParseAddr("192.0.2.31")
	bad(other, 2)
	f.clock.add(failWindow)
	bad(other, 1) // a new window
	if alerts = only(f.lines(), audit.ActionAlert); len(alerts) != 2 {
		t.Fatalf("%+v", alerts)
	}
}
