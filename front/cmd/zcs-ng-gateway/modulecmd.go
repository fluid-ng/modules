// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/modules"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The administrator's gestures on the modules, under root as mcp grant: fluid-ng-gateway modules
// <gesture>. Each one writes the state the gateway reads at its next ticket or call, without a
// signal, and its lines in the audit log. What opens (an activation, scopes approved, a module
// offered, the cut ended, the second factor no longer asked) writes its intention first, and does
// nothing when it cannot; what closes (scopes withdrawn, a module removed or offered off, the cut,
// the second factor asked) acts, then writes its line, and fails when it cannot. A command written
// wrong is no act: it writes no line.

// moduleSyntax is each gesture's operands, as the usage gives them.
var moduleSyntax = map[string]string{
	"activate":              "activate <module> [<scope>]...",
	"approve":               "approve <module> <scope>...",
	"withdraw":              "withdraw <module> <scope>...",
	"available":             "available <module> <domain>|<address> !|+|-|none",
	"remove":                "remove <module>",
	"off":                   "off",
	"on":                    "on",
	"list":                  "list",
	"require-second-factor": "require-second-factor <domain> on|off",
}

// moduleOperands bounds each gesture's operands: at least, at most; -1, no bound.
var moduleOperands = map[string][2]int{
	"activate": {1, -1}, "approve": {2, -1}, "withdraw": {2, -1}, "available": {3, 3}, "remove": {1, 1},
	"off": {0, 0}, "on": {0, 0}, "list": {0, 0}, "require-second-factor": {2, 2},
}

// vouchCandidate vouches a module before its activation (Registry.Candidate), by the keys of
// modules_keys. A variable for the tests: a package under /usr/lib, owned by root, is the VM's to
// test.
var vouchCandidate = func(cfg *config, state *modules.State, id string) (modules.Manifest, string, uint32, error) {
	if cfg.ModulesKeys == "" {
		return modules.Manifest{}, "", 0, i18n.New("configuration: modules_keys is missing: no module's signature " +
			"can be checked")
	}
	reg, err := modules.NewRegistry(modules.RegistryConfig{State: state, Keys: cfg.ModulesKeys, Taken: takenUIDs,
		Alert: func(string, string) {}, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		return modules.Manifest{}, "", 0, err
	}
	return reg.Candidate(id)
}

// gestureOptions is a gesture as its operands name it, read before anything is done.
type gestureOptions struct {
	verb   string
	module string
	scopes []modules.Scope
	who    *audit.Target // a domain or an account
	offer  modules.Availability
	on     bool // require-second-factor on
}

// readGesture reads a gesture's operands. A wrong one is a usage error.
func readGesture(l *i18n.Lang, verb string, operands []string) (*gestureOptions, error) {
	n := moduleOperands[verb]
	if len(operands) < n[0] || n[1] >= 0 && len(operands) > n[1] {
		return nil, usageError(l.Tf("usage: fluid-ng-gateway modules %s", moduleSyntax[verb]))
	}
	wrong := func(err error) error { return usageError(l.Tf("modules %s: %v", verb, err)) }
	o := &gestureOptions{verb: verb}
	switch verb {
	case "activate", "approve", "withdraw", "available", "remove":
		o.module = operands[0]
		if !modules.ValidName(o.module) {
			return nil, wrong(fmt.Errorf("%q is not a module's name", o.module))
		}
	}
	var err error
	switch verb {
	case "activate", "approve", "withdraw":
		if o.scopes, err = modules.ParseScopes(operands[1:]); err != nil {
			return nil, wrong(err)
		}
	case "available":
		who := operands[1]
		if strings.Contains(who, "@") {
			o.who, err = doorTarget("", who)
		} else {
			o.who, err = doorTarget(who, "")
		}
		if err != nil {
			return nil, wrong(err)
		}
		switch operands[2] {
		case "!", "+", "-":
			o.offer = modules.Availability(operands[2])
		case "none":
		default:
			return nil, usageError(l.Tf("modules available: %q: !, +, - or none", operands[2]))
		}
	case "require-second-factor":
		if o.who, err = doorTarget(operands[0], ""); err != nil {
			return nil, wrong(err)
		}
		switch operands[1] {
		case "on", "off":
			o.on = operands[1] == "on"
		default:
			return nil, usageError(l.Tf("modules require-second-factor: %q: on or off", operands[1]))
		}
	}
	return o, nil
}

// gesture is one gesture of the administrator on the modules.
type gesture struct {
	cfg   *config
	l     *i18n.Lang
	state *modules.State
	tr    *trail
	out   io.Writer
}

// modulesCommand reads a gesture, then does it.
func modulesCommand(cfg *config, l *i18n.Lang, verb string, operands []string, out, errOut io.Writer) error {
	o, err := readGesture(l, verb, operands)
	if err != nil {
		return err
	}
	s, err := grant.Open(cfg.State)
	if err != nil {
		return i18n.Errorf("state directory: %w", err)
	}
	files, err := s.Files(modules.StateDirs...)
	if err != nil {
		return i18n.Errorf("state directory: %w", err)
	}
	g := &gesture{cfg: cfg, l: l, state: modules.NewState(files), out: out}
	if verb == "list" {
		return g.list()
	}
	g.tr = openTrail(cfg, l, errOut)
	defer g.tr.close()
	switch verb {
	case "activate":
		return g.activate(o.module, o.scopes)
	case "approve":
		return g.approve(o.module, o.scopes)
	case "withdraw":
		return g.withdraw(o.module, o.scopes)
	case "available":
		return g.available(o.module, o.who, o.offer)
	case "remove":
		return g.remove(o.module)
	case "off", "on":
		return g.cut(verb == "off")
	}
	return g.secondFactor(o.who, o.on)
}

func moduleTarget(id string) *audit.Target { return &audit.Target{Type: "module", Name: id} }

// activate vouches a module and writes its activation: the required scopes of its manifest
// approved, those an earlier activation approved that its manifest still has, and those named.
func (g *gesture) activate(id string, named []modules.Scope) error {
	detail := "activating"
	if len(named) > 0 {
		detail += "; scopes named: " + scopesText(named)
	}
	a, err := g.tr.begin(audit.Event{Action: audit.ActionModuleActivate, Target: moduleTarget(id), Detail: detail})
	if err != nil {
		return err
	}
	m, sum, uid, err := vouchCandidate(g.cfg, g.state, id)
	if err != nil {
		err = i18n.Errorf("module %s refused: %w", id, err)
	}
	var rec modules.Record
	if err == nil {
		for _, s := range named {
			if !slices.Contains(m.Scopes(), s) {
				err = notInManifest(id, s)
				break
			}
		}
	}
	if err == nil {
		rec, err = g.state.UpdateRecord(id, func(had *modules.Record, _ error) (modules.Record, error) {
			// An activation that cannot be read is replaced: activating again is what repairs it.
			approved := slices.Concat(m.Required, named)
			if had != nil {
				approved = append(approved, had.Approved...)
			}
			return modules.Record{ID: id, ManifestSHA: sum, UID: uid, Approved: inManifest(m, approved),
				At: time.Now().UTC(), Gesture: "activate"}, nil
		})
	}
	var r audit.Event
	if err == nil {
		approved := scopesText(rec.Approved)
		r.Detail = fmt.Sprintf("version %s, manifest sha256 %s, uid %d; approved: %s", m.Version, rec.ManifestSHA,
			rec.UID, approved)
		fmt.Fprintln(g.out, g.l.Tf("module %s active: uid %d; scopes approved: %s", id, rec.UID, approved))
	}
	return unlogged(err, a.end(r, err), i18n.New("the module is active"))
}

// approve approves more scopes of an active module's manifest, the manifest it was activated with.
func (g *gesture) approve(id string, scopes []modules.Scope) error {
	a, err := g.tr.begin(audit.Event{Action: audit.ActionModuleApprove, Target: moduleTarget(id),
		Detail: "approving: " + scopesText(scopes)})
	if err != nil {
		return err
	}
	rec, err := g.state.UpdateRecord(id, func(had *modules.Record, unreadable error) (modules.Record, error) {
		if err := activeOnly(id, had, unreadable); err != nil {
			return modules.Record{}, err
		}
		m, sum, _, err := vouchCandidate(g.cfg, g.state, id)
		switch {
		case err != nil:
			return modules.Record{}, i18n.Errorf("module %s refused: %w", id, err)
		case sum != had.ManifestSHA:
			return modules.Record{}, i18n.Errorf("module %s: its manifest changed since its activation: "+
				"modules activate takes the new one", id)
		}
		for _, s := range scopes {
			if !slices.Contains(m.Scopes(), s) {
				return modules.Record{}, notInManifest(id, s)
			}
		}
		r := *had
		r.Approved = inManifest(m, slices.Concat(had.Approved, scopes))
		r.At, r.Gesture = time.Now().UTC(), "approve"
		return r, nil
	})
	var r audit.Event
	if err == nil {
		r.Detail = "approved: " + scopesText(rec.Approved)
		fmt.Fprintln(g.out, g.l.Tf("module %s: scopes approved: %s", id, scopesText(rec.Approved)))
	}
	return unlogged(err, a.end(r, err), i18n.New("the scopes are approved"))
}

// withdraw withdraws scopes from an active module: its calls under them are refused at once, its
// live tickets included.
func (g *gesture) withdraw(id string, scopes []modules.Scope) error {
	rec, err := g.state.UpdateRecord(id, func(had *modules.Record, unreadable error) (modules.Record, error) {
		if err := activeOnly(id, had, unreadable); err != nil {
			return modules.Record{}, err
		}
		r := *had
		r.Approved = slices.DeleteFunc(slices.Clone(had.Approved), func(s modules.Scope) bool {
			return slices.Contains(scopes, s)
		})
		r.At, r.Gesture = time.Now().UTC(), "withdraw"
		return r, nil
	})
	e := audit.Event{Action: audit.ActionModuleWithdrawScopes, Target: moduleTarget(id),
		Detail: "withdrawing: " + scopesText(scopes)}
	if err == nil {
		e.Detail += "; approved: " + scopesText(rec.Approved)
		fmt.Fprintln(g.out, g.l.Tf("module %s: scopes approved: %s", id, scopesText(rec.Approved)))
	}
	return unlogged(err, g.tr.done(e, err), i18n.New("the scopes are withdrawn"))
}

// available writes a module's line for a domain or an account: ! or + opens, - or none closes.
func (g *gesture) available(id string, who *audit.Target, offer modules.Availability) error {
	e := audit.Event{Action: audit.ActionModuleAvailable, Target: moduleTarget(id),
		Detail: who.Type + " " + who.Name + ": " + offerText(offer)}
	if who.Type == "account" {
		e.Account = &audit.Account{Address: who.Name}
	}
	write := func() error {
		was, err := g.state.SetAvailable(id, who.Name, offer)
		if err == nil {
			e.Detail = who.Type + " " + who.Name + ": " + offerText(offer) + " (before: " + offerText(was) + ")"
			fmt.Fprintln(g.out, g.l.Tf("module %s: %s for %s (before: %s)", id, offerText(offer), who.Name,
				offerText(was)))
		}
		return err
	}
	done := i18n.New("the line is written")
	if !offer.Usable() {
		err := write()
		return unlogged(err, g.tr.done(e, err), done)
	}
	a, err := g.tr.begin(e)
	if err != nil {
		return err
	}
	err = write()
	return unlogged(err, a.end(audit.Event{Detail: e.Detail}, err), done)
}

// remove removes a module's activation: its tickets are refused at their next call.
func (g *gesture) remove(id string) error {
	removed, err := g.state.RemoveRecord(id)
	e := audit.Event{Action: audit.ActionModuleRemove, Target: moduleTarget(id), Detail: "removed"}
	switch {
	case err != nil:
		e.Detail = "removing"
	case removed:
		fmt.Fprintln(g.out, g.l.Tf("module %s removed: its tickets are refused at their next call", id))
	default:
		e.Detail = "not active"
		fmt.Fprintln(g.out, g.l.Tf("module %s was not active", id))
	}
	return unlogged(err, g.tr.done(e, err), i18n.New("the module is removed"))
}

// cut cuts every module, which closes, or ends the cut, which opens.
func (g *gesture) cut(off bool) error {
	text := func(was bool) string {
		if was {
			return "cut before"
		}
		return "not cut before"
	}
	if off {
		was, err := g.state.SetOff(true)
		e := audit.Event{Action: audit.ActionModuleOff, Detail: "cutting every module"}
		if err == nil {
			e.Detail += "; " + text(was)
			fmt.Fprintln(g.out, g.l.T("every module is cut: modules on ends the cut"))
		}
		return unlogged(err, g.tr.done(e, err), i18n.New("every module is cut"))
	}
	a, err := g.tr.begin(audit.Event{Action: audit.ActionModuleOn, Detail: "ending the cut"})
	if err != nil {
		return err
	}
	was, err := g.state.SetOff(false)
	var r audit.Event
	if err == nil {
		r.Detail = text(was)
		fmt.Fprintln(g.out, g.l.T("the modules are no longer cut"))
	}
	return unlogged(err, a.end(r, err), i18n.New("the modules are no longer cut"))
}

// secondFactor writes a domain's rule: asking a second factor at a consent closes, no longer
// asking it opens.
func (g *gesture) secondFactor(domain *audit.Target, on bool) error {
	e := audit.Event{Action: audit.ActionModuleSecondFactor, Target: domain,
		Detail: "require_second_factor: " + onOff(on)}
	write := func() error {
		was, err := g.state.SetDomain(domain.Name, modules.DomainRules{RequireSecondFactor: on})
		if err != nil {
			return err
		}
		e.Detail += " (before: " + onOff(was.RequireSecondFactor) + ")"
		if on {
			fmt.Fprintln(g.out, g.l.Tf("domain %s: a consent asks for a second factor", domain.Name))
		} else {
			fmt.Fprintln(g.out, g.l.Tf("domain %s: a consent asks for a fresh password, without a second factor",
				domain.Name))
		}
		return nil
	}
	done := i18n.New("the domain's rule is written")
	if on {
		err := write()
		return unlogged(err, g.tr.done(e, err), done)
	}
	a, err := g.tr.begin(e)
	if err != nil {
		return err
	}
	err = write()
	return unlogged(err, a.end(audit.Event{Detail: e.Detail}, err), done)
}

// list says the state of the modules: the cut, the activations, the offers, the domains' rules. It
// writes nothing, not even in the audit log.
func (g *gesture) list() error {
	off, err := g.state.Off()
	switch {
	case err != nil:
		fmt.Fprintln(g.out, g.l.Tf("unreadable: %v", err))
	case off:
		fmt.Fprintln(g.out, g.l.T("modules: every module is cut (modules on ends the cut)"))
	default:
		fmt.Fprintln(g.out, g.l.T("modules: no cut"))
	}
	records, problems, err := g.state.Records()
	if err != nil {
		return err
	}
	if len(records) == 0 {
		fmt.Fprintln(g.out, g.l.T("no module active"))
	}
	for _, r := range records {
		fmt.Fprintln(g.out, g.l.Tf("%s  uid %d  scopes approved: %s", r.ID, r.UID, scopesText(r.Approved)))
		fmt.Fprintln(g.out, "    "+g.l.Tf("manifest sha256 %s; %s on %s", r.ManifestSHA, r.Gesture,
			r.At.UTC().Format(dateFormat)))
	}
	for _, p := range problems {
		fmt.Fprintln(g.out, g.l.Tf("unreadable: %v", p))
	}
	domains, accounts, err := g.state.Lines()
	if err != nil {
		fmt.Fprintln(g.out, g.l.Tf("unreadable: %v", err))
	} else if len(domains)+len(accounts) == 0 {
		fmt.Fprintln(g.out, g.l.T("no offer: every module is cut for every account"))
	}
	for _, lines := range []map[string]map[string]modules.Availability{domains, accounts} {
		for _, who := range sortedKeys(lines) {
			for _, id := range sortedKeys(lines[who]) {
				fmt.Fprintf(g.out, "%s  %s  %s\n", who, id, lines[who][id])
			}
		}
	}
	rules, err := g.state.Domains()
	if err != nil {
		fmt.Fprintln(g.out, g.l.Tf("unreadable: %v", err))
		return nil
	}
	var asking []string
	for _, d := range sortedKeys(rules) {
		if rules[d].RequireSecondFactor {
			asking = append(asking, d)
		}
	}
	if len(asking) == 0 {
		fmt.Fprintln(g.out, g.l.T("no domain asks for a second factor at a consent"))
	} else {
		fmt.Fprintln(g.out, g.l.Tf("a second factor at a consent: %s", strings.Join(asking, ", ")))
	}
	return nil
}

// activeOnly refuses a gesture on a module without an activation, or whose activation cannot be
// read.
func activeOnly(id string, had *modules.Record, unreadable error) error {
	switch {
	case unreadable != nil:
		return i18n.Errorf("module %s: %w", id, unreadable)
	case had == nil:
		return i18n.Errorf("module %s is not active (modules activate)", id)
	}
	return nil
}

func notInManifest(id string, s modules.Scope) error {
	return i18n.Errorf("module %s: %s is not a scope of its manifest", id, string(s))
}

// inManifest keeps the scopes of the manifest found in scopes, once each, in the manifest's order.
func inManifest(m modules.Manifest, scopes []modules.Scope) []modules.Scope {
	out := []modules.Scope{}
	for _, s := range m.Scopes() {
		if slices.Contains(scopes, s) {
			out = append(out, s)
		}
	}
	return out
}

func scopesText(scopes []modules.Scope) string {
	if len(scopes) == 0 {
		return "-"
	}
	s := make([]string, len(scopes))
	for i, sc := range scopes {
		s[i] = string(sc)
	}
	return strings.Join(s, ",")
}

func offerText(a modules.Availability) string {
	if a == "" {
		return "none"
	}
	return string(a)
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
