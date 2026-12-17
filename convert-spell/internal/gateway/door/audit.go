// SPDX-License-Identifier: AGPL-3.0-or-later

package door

import (
	"context"
	"fmt"
	"net/netip"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// The alerts of framing 1.7 the door raises, besides those of the tools (tools.Alarm*, a result
// outside the perimeter among them). Each is a line of the audit log, priority alert in journald,
// which the supervision reads.
const (
	AlertNewAddress     = "new_address"           // a grant used from another address than its last one
	AlertTokenFailures  = "token_failures"        // a series of token refusals from one address
	AlertFailuresSpread = "token_failures_spread" // the same, from more addresses than are counted apart
	AlertDailyCap       = "daily_cap"             // a grant reached its bytes of the day
	// A grant out of its account's current activation presented with its secret: made before it, a
	// grant of the gateway 0.1 among them, or revoked and its file put back, from a backup or by hand.
	// It never serves again.
	AlertBeforeActivation = "before_activation"
)

// The series of token refusals: failAlert refusals within failWindow from one source give one
// alert, and no more until that window is over. At most failTracked sources are counted apart;
// past them, the others are counted together. Starting values, to be measured. Variables for the
// tests only.
var (
	failWindow  = 10 * time.Minute
	failAlert   = 10
	failTracked = 4096
)

// moveWindow: one new_address alert per grant within it; the changes of address past the first
// are counted, and told by the next alert. One before_activation alert per
// grant within it too, the refusals in between counted the same way. A variable for the tests.
var moveWindow = 10 * time.Minute

// moves is one grant's events of one kind since its last alert of that kind: its changes of
// address, or its refusals as of an earlier activation.
type moves struct {
	told   time.Time // the last alert
	untold int       // events since, not told
}

// moved counts a change of a grant's address, and says whether to tell it now, with how many
// changes were not told since the alert before.
func (d *Door) moved(id string) (tell bool, untold int) { return d.once(d.moves, id) }

// earlier counts a refusal of a grant as of an earlier activation, as moved counts its changes.
func (d *Door) earlier(id string) (tell bool, untold int) { return d.once(d.earliers, id) }

// once counts an event of a grant, and says whether to tell it now: once per grant within
// moveWindow, with how many events were not told since the alert before.
func (d *Door) once(set map[string]*moves, id string) (tell bool, untold int) {
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	m := set[id]
	if m != nil && now.Sub(m.told) < moveWindow && now.Sub(m.told) >= 0 {
		m.untold++
		return false, 0
	}
	if m != nil {
		untold = m.untold
	}
	set[id] = &moves{told: now}
	return true, untold
}

// pruneMovesLocked forgets the grants whose window is over with nothing left to tell.
func (d *Door) pruneMovesLocked(now time.Time) {
	for _, set := range []map[string]*moves{d.moves, d.earliers} {
		for id, m := range set {
			if m.untold == 0 && now.Sub(m.told) >= moveWindow {
				delete(set, id)
			}
		}
	}
}

// beforeActivation writes the alert of a grant refused as out of the current activation of its account,
// once per grant within moveWindow: its code, the account, the grant, and how many such refusals
// were not told since the alert before.
func (d *Door) beforeActivation(r *grant.Refusal, from netip.Addr) {
	tell, untold := d.earlier(r.ID)
	if !tell {
		return
	}
	detail := "grant outside the account's current activation, presented with its secret: refused, it will not serve again"
	if untold > 0 {
		detail += fmt.Sprintf("; %d other refusal(s) of this grant since the previous alert", untold)
	}
	d.alertOf(AlertBeforeActivation, ipText(from), &audit.Account{ID: r.Account.ID, Address: r.Account.Address},
		&audit.Grant{ID: r.ID, Name: r.Name}, detail)
}

// sourceOf is source for an address written as text, as a grant keeps its last one.
func sourceOf(s string) string {
	a, err := netip.ParseAddr(s)
	if err != nil {
		return s
	}
	return source(a)
}

// failures is one source's refusals within its window.
type failures struct {
	since time.Time // the window's start
	n     int       // refusals since then
	told  bool      // the window's alert is written
}

// source is what token refusals are counted by: the address, and an IPv6 address by its /64,
// which one holder usually has whole. A request without an address counts as one source.
func source(a netip.Addr) string {
	if !a.IsValid() {
		return ""
	}
	a = a.Unmap()
	if a.Is6() {
		p, _ := a.Prefix(64)
		return p.String()
	}
	return a.String()
}

// refused counts one token refusal from an address, and says when the series is to be told.
func (d *Door) refused(from netip.Addr) (code, src string, tell bool) {
	now := d.now()
	src, code = source(from), AlertTokenFailures
	d.mu.Lock()
	defer d.mu.Unlock()
	f := d.fails[src]
	if f == nil {
		if len(d.fails) < failTracked {
			f = &failures{since: now}
			d.fails[src] = f
		} else {
			f, src, code = &d.spread, "", AlertFailuresSpread
		}
	}
	if since := now.Sub(f.since); since < 0 || since >= failWindow {
		*f = failures{since: now}
	}
	f.n++
	if f.n < failAlert || f.told {
		return "", "", false
	}
	f.told = true
	return code, src, true
}

// pruneFailsLocked forgets the sources whose window is over.
func (d *Door) pruneFailsLocked(now time.Time) {
	for src, f := range d.fails {
		if now.Sub(f.since) >= failWindow {
			delete(d.fails, src)
		}
	}
}

// failuresTold writes the alert of a series of token refusals.
func (d *Door) failuresTold(code, src string) {
	detail := fmt.Sprintf("%d token refusals in less than %d min from this source", failAlert, int(failWindow.Minutes()))
	if code == AlertFailuresSpread {
		detail = fmt.Sprintf("%d token refusals in less than %d min, from sources beyond the %d counted apart",
			failAlert, int(failWindow.Minutes()), failTracked)
	}
	d.alert(code, src, nil, detail)
}

// Retiring is the target type of a retirement's line: an application password, by its name.
const Retiring = "application password"

// retire removes from the account the application password of a grant the door just killed because
// the account's password changed: the model wants the cascade of a password change to remove the
// grant's application password as well. The name is the grant's own, from its sealed terms, never an
// argument nor a request; the session is the one that password just opened, on the grant's account,
// and a password's name is unique in an account. The account's list is read again after the
// revocation.
//
// The audit has one line: the retirement, or its failure. It names the password, and its creation
// date as the list gave it or, failing that, the bound it was created before, the grant's death;
// never the name alone. Until the intention registry, a failure leaves only that line: the grant is
// dead all the same, and refused from then on.
func (d *Door) retire(ctx context.Context, g *grant.Grant, token string, died time.Time) {
	name := g.AppPasswordName()
	if g.UsesSecret() || g.OnCore() {
		// An MCP secret dies with the password: Zimbra removes it when the password changes, and its
		// date, which it compares at each login, kills it all the same. The Go core removes the
		// gateway's secrets of an account whose password changes. There is nothing to retire.
		return
	}
	r, err := d.core.Retire(ctx, token, name)
	created := "created before " + died.UTC().Format(createdFormat) + ", the grant's death"
	if !r.Created.IsZero() {
		created = "created on " + r.Created.UTC().Format(createdFormat)
	}
	e := audit.Event{Action: audit.ActionRetire, Account: accountOf(g), Grant: grantOf(g),
		Target: &audit.Target{Type: Retiring, Name: name}, Code: RetireCausePasswordChanged}
	switch {
	case err != nil:
		e.Result, e.Detail = audit.ResultError, created+"; not removed: "+logged(err)
		d.log.Error("mcp: application password not retired", "grant", g.ID, "error", logged(err))
	case !r.Listed:
		e.Result, e.Detail = audit.ResultOK, "not in the account's list: nothing to remove"
	case r.Unverified:
		e.Result, e.Detail = audit.ResultOK, created+"; removed from the account, not verified: the list read again was refused to the session"
		d.log.Info("mcp: application password retired, not verified", "grant", g.ID)
	default:
		e.Result, e.Detail = audit.ResultOK, created+"; removed from the account, absent from the list read again"
		d.log.Info("mcp: application password retired", "grant", g.ID)
	}
	if err := d.audit.Record(e); err != nil {
		d.log.Error("mcp: retirement not written to the audit log", "grant", g.ID, "error", logged(err))
	}
}

// RetireCausePasswordChanged is the code of a retirement's line: why the grant died.
const RetireCausePasswordChanged = "password_changed"

// createdFormat writes a creation date, to the millisecond, as the audit log writes its own.
const createdFormat = "2006-01-02T15:04:05.000Z"

// alert writes an alert to the audit log. One that cannot be written is said in the process log.
func (d *Door) alert(code, ip string, g *grant.Grant, detail string) {
	if g == nil {
		d.alertOf(code, ip, nil, nil, detail)
		return
	}
	d.alertOf(code, ip, accountOf(g), grantOf(g), detail)
}

// alertOf writes an alert of an account and a grant, either nil.
func (d *Door) alertOf(code, ip string, account *audit.Account, g *audit.Grant, detail string) {
	e := audit.Event{IP: ip, Action: audit.ActionAlert, Code: code, Account: account, Grant: g, Detail: detail}
	if err := d.audit.Record(e); err != nil {
		d.log.Error("mcp: alert not written to the audit log", "alert", code, "error", logged(err))
	}
}

// record writes the line of one call: the tool, its scope, the search fields used and never their
// values, how many items and bytes it gave, its result and its length.
func (s *session) record(name string, out tools.Outcome, size int64, p *tools.Problem, start time.Time) error {
	g := s.grant
	e := audit.Event{IP: ipText(s.from), Action: audit.ActionCall, Account: accountOf(g), Grant: grantOf(g),
		DurationMS: s.door.now().Sub(start).Milliseconds()}
	if t, ok := tools.Lookup(name); ok {
		e.Tool, e.Scope = t.Name, string(t.Scope) // a name the client made up is not written
	}
	switch {
	case p == nil:
		e.Result, e.Items, e.Fields, e.Bytes = audit.ResultOK, out.Items, out.Fields, size
	case p.Code == tools.CodeUnavailable:
		e.Result, e.Code = audit.ResultError, p.Code
	default:
		e.Result, e.Code = audit.ResultRefused, p.Code
	}
	return s.door.audit.Record(e)
}

func accountOf(g *grant.Grant) *audit.Account {
	return &audit.Account{ID: g.Account, Address: g.Address}
}

func grantOf(g *grant.Grant) *audit.Grant { return &audit.Grant{ID: g.ID, Name: g.Name} }

// ipText is an address as the grant store notes it: "" for none.
func ipText(a netip.Addr) string {
	if !a.IsValid() {
		return ""
	}
	return a.Unmap().String()
}
