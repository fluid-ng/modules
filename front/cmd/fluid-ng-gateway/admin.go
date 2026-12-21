// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/admin"
	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/issue"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

const dateFormat = issue.DateFormat

// list prints the door, then every grant by account, in the language l. Nothing secret is in the
// store to print: the token's secret is not kept, and the application password is sealed under it.
// A grant's state and its end are the door's: the end is the instant it is refused from, its end
// date or, nearer, the bound of its domain's ceiling (grant.Door.End), with its end date beside.
func list(s *grant.Store, l *i18n.Lang, out io.Writer, now time.Time) error {
	ls := admin.List(s)
	grants, problems, lerr, door := ls.Grants, ls.Problems, ls.ListErr, ls.Door
	if ls.DoorErr != nil {
		fmt.Fprintln(out, l.Tf("door: unreadable, closed to all (%v)", ls.DoorErr))
	} else {
		fmt.Fprintln(out, l.Tf("door: %s", doorText(l, *door, true)))
		for _, p := range door.Unreadable {
			fmt.Fprintln(out, unreadableActivationText(l, p))
		}
	}
	if lerr != nil {
		return lerr
	}
	if len(grants) == 0 {
		fmt.Fprintln(out, l.T("no grant"))
	}
	for _, g := range grants {
		fmt.Fprintln(out, l.Tf(`%s  %s  "%s"  %s`, g.ID, g.Address, g.Name, state(l, g, now, door)))
		fmt.Fprintln(out, "    "+l.Tf("account %s; scopes %s; perimeter: %s", g.Account, issue.ScopesText(g.Scopes), issue.PerimeterText(l, g.Terms)))
		used := l.T("never used")
		if !g.LastUsed.IsZero() {
			used = l.Tf("last used %s from %s", g.LastUsed.UTC().Format(dateFormat), g.LastFrom)
		}
		end := g.Expires.UTC().Format(dateFormat)
		if door != nil && door.End(g).Before(g.Expires) {
			end = l.Tf("%s (domain's ceiling; end date %s)", door.End(g).UTC().Format(dateFormat), end)
		}
		fmt.Fprintln(out, "    "+l.Tf("created %s; end %s; %s", g.Created.UTC().Format(dateFormat), end, used))
		fmt.Fprintln(out, "    "+l.Tf("accepted %s; caps %d calls per minute, %d bytes per day", issue.FromText(l, g.AllowedFrom), g.Caps.PerMinute, g.Caps.BytesPerDay))
	}
	for _, p := range problems {
		fmt.Fprintln(out, l.Tf("unreadable: %v (%s)", p, removedBy(l, p)))
	}
	return nil
}

// state is a grant's state at now, in the language l, refused as the door refuses it, in the order
// it does: under the activation, the shares its domain no longer offers, then the bound of its
// domain's ceiling. door is nil when it cannot be read.
func state(l *i18n.Lang, g *grant.Grant, now time.Time, door *grant.Door) string {
	switch {
	case g.Dead != "":
		return l.Tf("dead (%s)", g.Dead)
	case !now.Before(g.Expires):
		return l.T("expired|grant")
	case door == nil:
		return l.T("door unreadable: refused as long as it is")
	case door.ActivationUnreadable(g.Account):
		return l.T("its account's activation unreadable: refused as long as it is")
	case !door.MadeDuring(g.Account, g.ID):
		return l.T("refused, outside the account's current activation: it will not serve again")
	case door.SharesWithdrawn(g):
		return l.T("refused, the domain no longer offers shares")
	case !now.Before(door.End(g)):
		return l.T("refused, beyond the domain's ceiling")
	}
	return l.T("live|grant")
}

// unreadableActivationText names an activation's file that cannot be read, and what removing it does.
func unreadableActivationText(l *i18n.Lang, p error) string {
	return l.Tf("unreadable activation: %s (its account stays closed; removing this file deactivates it)", p.Error())
}

// doorText writes the door in the language l: the accounts activated one by one with accounts,
// their number without, as the audit log writes them (in English), a line of which stays short
// whatever their number.
func doorText(l *i18n.Lang, d grant.Door, accounts bool) string {
	var parts []string
	if len(d.Domains) == 0 {
		parts = append(parts, l.T("closed to all"))
	} else {
		var domains []string
		for _, x := range d.Domains {
			domains = append(domains, x.Name+" ("+policyText(l, x.Policy)+")")
		}
		parts = append(parts, l.Tf("open domains: %s", strings.Join(domains, ", ")))
	}
	switch {
	case len(d.Active) > 0 && accounts:
		var active []grant.Account
		for _, a := range d.Active {
			active = append(active, a.Account)
		}
		parts = append(parts, l.Tf("activated accounts: %s", strings.Join(byID(l, active), ", ")))
	case len(d.Active) > 0:
		parts = append(parts, l.Tf("activated accounts: %d", len(d.Active)))
	}
	if n := len(d.Unreadable); n > 0 {
		parts = append(parts, l.Tf("unreadable activations: %d", n))
	}
	if closed := append(slices.Clone(d.Closed), byID(l, d.ClosedByID)...); len(closed) > 0 {
		parts = append(parts, l.Tf("closed one by one: %s", strings.Join(closed, ", ")))
	}
	if len(d.Dropped) > 0 {
		parts = append(parts, l.Tf("opened one by one by the v1 door, no longer open: %s", strings.Join(byID(l, d.Dropped), ", ")))
	}
	text := parts[0]
	for _, p := range parts[1:] {
		text = l.Tf("%s; %s", text, p)
	}
	return text
}

func policyText(l *i18n.Lang, p grant.Policy) string {
	shares := l.T("no shares")
	if p.Shares {
		shares = l.T("shares allowed")
	}
	return l.Tf("%s, %d days at most", shares, p.MaxDays)
}

// byID writes the accounts the door keeps by their identifier: the address they had when named,
// and the identifier, when there is one.
func byID(l *i18n.Lang, as []grant.Account) []string {
	var out []string
	for _, a := range as {
		if a.ID == "" {
			out = append(out, a.Address)
			continue
		}
		out = append(out, l.Tf("%s [account %s]", a.Address, a.ID))
	}
	return out
}

// doorOptions are those of open, policy and close.
type doorOptions struct {
	verb            string // open, policy or close
	domain, account string
	shares          bool
	max             maxDays
	given           map[string]bool // the flags written on the command line
}

// maxDays is --max: the longest grant a domain allows, in days, written 180 or 180d.
type maxDays int

func (m *maxDays) String() string { return strconv.Itoa(int(*m)) }

func (m *maxDays) Set(s string) error {
	n, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
	if err != nil || n < 1 || n > grant.MaxDaysCeiling {
		return i18n.Errorf("a number of days from 1 to %d, for example 180d", grant.MaxDaysCeiling)
	}
	*m = maxDays(n)
	return nil
}

func (o *doorOptions) check(l *i18n.Lang) error {
	usage := func(s string) error { return usageError(l.Tf("mcp %s: %s", o.verb, s)) }
	switch {
	case o.verb == "policy" && o.domain == "":
		return usage(l.T("--domain, with --shares or --max"))
	case o.verb == "policy" && !o.given["shares"] && !o.given["max"]:
		return usage(l.T("--shares or --max, at least one of the two"))
	case o.verb != "policy" && (o.domain == "") == (o.account == ""):
		return usage(l.T("--domain or --account, one of the two"))
	case o.account != "" && (o.given["shares"] || o.given["max"]):
		return usage(l.T("--shares and --max go with --domain: the policy is the domain's"))
	}
	return nil
}

// policy is the policy open asks for: what is not written is the default.
func (o *doorOptions) policy() grant.Policy {
	p := grant.DefaultPolicy()
	p.Shares = o.shares
	if o.given["max"] {
		p.MaxDays = int(o.max)
	}
	return p
}

// change is the change policy asks for: what is not written stays.
func (o *doorOptions) change(p grant.Policy) grant.Policy {
	if o.given["shares"] {
		p.Shares = o.shares
	}
	if o.given["max"] {
		p.MaxDays = int(o.max)
	}
	return p
}

// doorCommand opens the door, changes a domain's policy, or closes the door. Opening and changing
// write their intention to the audit log first, and stop when they cannot; closing is done whatever
// the log, then written: its line, then one per grant it revoked. The first change of a door of the
// first format writes, in its line, the accounts that door opened one by one, which no longer open.
func doorCommand(cfg *config, l *i18n.Lang, o *doorOptions, out, errOut io.Writer) error {
	if err := o.check(l); err != nil {
		return err
	}
	target, err := doorTarget(o.domain, o.account)
	if err != nil {
		return err
	}
	if o.domain != "" {
		o.domain = target.Name
	}
	s, err := grant.Open(cfg.State)
	if err != nil {
		return i18n.Errorf("state directory: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	find := cfg.finder(ctx, s)
	tr := openTrail(cfg, l, errOut)
	defer tr.close()
	before, _ := s.DoorFor("")
	if o.verb == "close" {
		e := audit.Event{Action: audit.ActionDoor, Target: target, Detail: "closing"}
		text, closures, err := door(s, l, o, find, out)
		if text != "" {
			e.Detail += "; door: " + text + droppedText(before)
		}
		lines := append([]audit.Event{outcome(e, err)}, revokedLines(closures)...)
		return unlogged(err, tr.doneAll(lines), i18n.New("the door is closed"))
	}
	detail, done := "opening", i18n.New("the door is open: mcp close closes it again")
	switch {
	case o.verb == "policy":
		detail, done = "policy: "+o.changeText(), i18n.New("the policy is changed")
	case o.domain != "":
		detail += "; " + policyText(i18n.English, o.policy())
	}
	a, err := tr.begin(audit.Event{Action: audit.ActionDoor, Target: target, Detail: detail})
	if err != nil {
		return err
	}
	text, closures, err := door(s, l, o, find, out)
	var r audit.Event
	if text != "" {
		r.Detail = "door: " + text + droppedText(before)
	}
	// A policy that withdraws the shares revokes grants: one line each, after the change's own.
	lerr := a.end(r, err)
	if l := tr.doneAll(revokedLines(closures)); lerr == nil {
		lerr = l
	}
	return unlogged(err, lerr, done)
}

// droppedText names, for the line of the change that rewrites it, the accounts a door of the first
// format opened one by one, which no longer open: once rewritten, the door no longer has them.
func droppedText(before grant.Door) string {
	return admin.DroppedText(before)
}

// whyText says a revocation's reason to the administrator.
func whyText(l *i18n.Lang, why grant.Revocation) string {
	switch why {
	case grant.RevokedDomainClosed:
		return l.T("domain closed")
	case grant.RevokedAccountClosed:
		return l.T("account closed")
	case grant.RevokedDeactivated:
		return l.T("MCP deactivated")
	case grant.RevokedDomainPolicy:
		return l.T("the domain no longer offers shares")
	}
	return string(why)
}

// revokedLines are the audit lines of the grants closures revoked, one per grant, with its reason.
func revokedLines(closures []grant.Closure) []audit.Event { return admin.RevokedEvents(closures) }

// closedText says what closures revoked, grant by grant, and the files they could not read.
func closedText(l *i18n.Lang, closures []grant.Closure, out io.Writer) {
	n := 0
	var left []string
	for _, c := range closures {
		for _, g := range c.Revoked {
			fmt.Fprintln(out, l.Tf(`removed, %s: %s  %s  "%s"`, whyText(l, c.Why), g.ID, g.Address, g.Name))
			n++
		}
		for _, p := range c.Problems {
			left = append(left, leftText(l, p))
		}
		for _, p := range c.Activations {
			left = append(left, unreadableActivationText(l, p))
		}
	}
	for _, line := range slices.Compact(slices.Sorted(slices.Values(left))) {
		fmt.Fprintln(out, line)
	}
	if n > 0 {
		fmt.Fprintln(out, l.T("their \"MCP — \" application passwords stay in the accounts: nothing opens them without the file removed; "+
			"the webmail's Connected applications page, or mcp revoke --account <address> --name <name> --in-account, removes them from Zimbra"))
	}
}

// changeText says what policy asks to change.
func (o *doorOptions) changeText() string {
	var parts []string
	if o.given["shares"] {
		parts = append(parts, map[bool]string{true: "shares allowed", false: "no shares"}[o.shares])
	}
	if o.given["max"] {
		parts = append(parts, fmt.Sprintf("%d days at most", o.max))
	}
	return strings.Join(parts, ", ")
}

// doorTarget is the domain or the account of an open, a policy or a close, as the door writes it.
func doorTarget(domain, account string) (*audit.Target, error) {
	if domain != "" {
		d, err := grant.NormalizeDomain(domain)
		return &audit.Target{Type: "domain", Name: d}, err
	}
	a, err := grant.NormalizeAddress(account)
	return &audit.Target{Type: "account", Name: a}, err
}

// door does a door gesture (internal/gateway/admin, which the administration socket calls too), says what it
// did in the language l, and returns the door as it is then, in English for the audit log, with what the closures
// revoked, on an error too.
func door(s *grant.Store, l *i18n.Lang, o *doorOptions, find func(string) (coreAccount, error), out io.Writer) (_ string, closures []grant.Closure, err error) {
	req := admin.DoorRequest{Verb: o.verb, Domain: o.domain, Account: o.account, Policy: o.policy(), Change: o.change}
	oc, err := admin.Door(s, req, func(key string) (admin.Account, error) {
		a, err := find(key)
		return admin.Account{ID: a.id, Name: a.name}, err
	})
	printNotes(l, out, oc.Early)
	closedText(l, oc.Closures, out)
	if err != nil {
		return "", oc.Closures, doorError(l, err)
	}
	printNotes(l, out, oc.Late)
	fmt.Fprintln(out, l.Tf("door: %s", doorText(l, oc.Door, true)))
	return doorText(i18n.English, oc.Door, false), oc.Closures, doorError(l, oc.Unread)
}

// printNotes writes the notes of a door gesture in the language l.
func printNotes(l *i18n.Lang, out io.Writer, notes []admin.Note) {
	for _, n := range notes {
		switch n.Kind {
		case admin.NoteOtherAddress:
			fmt.Fprintln(out, l.Tf("%s is another address of %s: the door keeps it by its identifier (account %s)", n.Given, n.Name, n.ID))
		case admin.NotePolicy:
			fmt.Fprintln(out, l.Tf("%s: %s; until now %s", n.Domain, policyText(l, n.After), policyText(l, n.Before)))
		case admin.NoteNotClosed:
			fmt.Fprintln(out, l.Tf("%s was not closed one by one: nothing to reopen", n.Name))
		case admin.NoteNotRead:
			fmt.Fprintln(out, l.Tf("not read again: the account %s (%s), its domain of today is not known: %s", n.ID, strings.Join(n.List, ", "), i18n.In(l, n.Err)))
		case admin.NoteMoved:
			fmt.Fprintln(out, l.Tf("deactivated too, renamed into %s: %s (account %s, written %s)", n.Domain, n.Name, n.ID, strings.Join(n.List, ", ")))
		case admin.NoteStayClosed:
			fmt.Fprintln(out, l.Tf("stay closed, one by one: %s (mcp open --account for each)", strings.Join(n.List, ", ")))
		case admin.NoteDeactivated:
			fmt.Fprintln(out, l.Tf("deactivated too: %s (their user turns MCP on again when the domain reopens)", strings.Join(n.List, ", ")))
		case admin.NoteOpensOnActivation:
			fmt.Fprintln(out, l.T("the account opens when its user turns MCP on, in an open domain"))
		}
	}
}

// doorError says a gesture's error in the language l, with the command that goes on from it.
func doorError(l *i18n.Lang, err error) error {
	if err == nil {
		return nil
	}
	var (
		notOpen     *admin.NotOpenError
		already     *admin.AlreadyOpenError
		notRead     *admin.NotReadError
		tooLarge    *admin.TooLargeError
		doorBad     *admin.DoorUnreadableError
		grantsBad   *admin.GrantsUnreadableError
		unreadCount *admin.UnreadAccountsError
	)
	switch {
	case errors.As(err, &notOpen):
		return i18n.Errorf("%s is not open: mcp open --domain %s opens it, with its policy", notOpen.Domain, notOpen.Domain)
	case errors.As(err, &already):
		current := l.T("unreadable")
		if already.Current != nil {
			current = policyText(l, *already.Current)
		}
		return i18n.Errorf("%s is already open, under another policy (%s): mcp policy --domain %s changes it", already.Domain, current, already.Domain)
	case errors.As(err, &notRead):
		return i18n.Errorf("%w; the door is not changed: mcp close --domain, or mcp revoke --id, cut without reading the account", notRead.Err)
	case errors.As(err, &tooLarge):
		return i18n.Errorf("%w; the closing is not done, nothing is removed. mcp revoke --account %s "+
			"removes its grants without growing door.json, the account staying activated; mcp open --account, "+
			"on an account closed one by one that no longer needs to be, makes room; mcp close --domain "+
			"closes its whole domain", tooLarge.Err, tooLarge.Account)
	case errors.As(err, &doorBad):
		return i18n.Errorf("door unreadable, the accounts renamed into %s are not read again: %w", doorBad.Domain, doorBad.Err)
	case errors.As(err, &grantsBad):
		return i18n.Errorf("grants unreadable, the accounts renamed into %s are not read again: %w", grantsBad.Domain, grantsBad.Err)
	case errors.As(err, &unreadCount):
		return i18n.Errorf("%d account(s) not read again in the core, perhaps renamed into %s: mcp close --account, or mcp revoke --id, for each", unreadCount.N, unreadCount.Domain)
	}
	return err
}
