// SPDX-License-Identifier: AGPL-3.0-or-later

package modules

import (
	"log/slog"
	"slices"

	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// Judge is the gateway's check of a module's call, and of a ticket's issue: it refuses at the
// least doubt, and reads the state of the moment, so that a change holds at the next call.
type Judge struct {
	Registry *Registry
	State    *State
	Log      *slog.Logger
}

// refusal is why a module is refused for an account. The modules' socket and the webmail's each
// name it with their own code.
type refusal int

const (
	accepted   refusal = iota
	cut                // modules off
	unreadable         // the state cannot be read: said in the process log
	inactive           // not active, refused at its vouching, or of another activation
	notOffered         // no line for the account nor for its domain
	offeredOff         // a line "-": offered, and off
	noConsent          // the account has not consented to it
)

// offer runs the first two checks: no cut of every module; the module active, its activation read
// again and its manifest the one activated (Registry.Current); a line for the account or its
// domain, whatever its value.
func (j *Judge) offer(module, address string) (*Module, Availability, refusal) {
	off, err := j.State.Off()
	if err != nil {
		return nil, "", j.unreadable(err)
	}
	if off {
		return nil, "", cut
	}
	m, err := j.Registry.Current(module)
	if err != nil {
		return nil, "", j.unreadable(err)
	}
	if m == nil {
		return nil, "", inactive
	}
	a, ok, err := j.State.Available(module, address)
	if err != nil {
		return nil, "", j.unreadable(err)
	}
	if !ok {
		return nil, "", notOffered
	}
	return m, a, accepted
}

// inForce gives the scopes a module has for an account now, checked in this order:
//
//  1. no cut of every module; the module is active, its manifest the one activated (Registry);
//  2. it is offered to the account, mandatory or on: a module offered and off has no ticket;
//  3. the account consented to it;
//  4. the scopes are those of its manifest that the administrator approved and the account
//     consented to.
//
// The first that fails is the refusal.
func (j *Judge) inForce(module, account, address string) (*Module, *Consent, []Scope, refusal) {
	m, a, why := j.offer(module, address)
	if why != accepted {
		return nil, nil, nil, why
	}
	if !a.Usable() {
		return nil, nil, nil, offeredOff
	}
	c, err := j.State.Consent(account, module)
	if err != nil {
		return nil, nil, nil, j.unreadable(err)
	}
	if c == nil {
		return nil, nil, nil, noConsent
	}
	return m, c, intersect(m.Granted(), c.Scopes), accepted
}

// InForce is inForce as the modules' socket answers it: unavailable for a cut or a state that
// cannot be read, unauthenticated for a module neither active nor offered, consent_required
// without a consent.
func (j *Judge) InForce(module, account, address string) (*Module, *Consent, []Scope, *tools.Problem) {
	m, c, scopes, why := j.inForce(module, account, address)
	switch why {
	case accepted:
		return m, c, scopes, nil
	case cut:
		return nil, nil, nil, tools.NewProblem(tools.CodeUnavailable, "every module is cut")
	case inactive:
		return nil, nil, nil, tools.NewProblem(tools.CodeUnauthenticated, "the module is not active")
	case notOffered, offeredOff:
		return nil, nil, nil, tools.NewProblem(tools.CodeUnauthenticated, "the module is not offered to the account")
	case noConsent:
		return nil, nil, nil, tools.NewProblem(tools.CodeConsentRequired, "")
	}
	return nil, nil, nil, tools.NewProblem(tools.CodeUnavailable, "")
}

// Check judges a call under a mandate for a scope: InForce again, the module of the same uid as
// when the ticket was issued, and the scope among those in force now and when the ticket was
// issued; scope "" for a route that asks none (/v1/me). The item and the caps are the route's to
// judge, after this.
func (j *Judge) Check(m Mandate, scope Scope) (*Module, *Consent, *tools.Problem) {
	mod, c, scopes, p := j.InForce(m.Module, m.Account, m.Address)
	switch {
	case p != nil:
		return nil, nil, p
	case mod.Record.UID != m.UID:
		return nil, nil, tools.NewProblem(tools.CodeUnauthenticated, "the module is not active")
	case scope != "" && (!slices.Contains(scopes, scope) || !slices.Contains(m.Scopes, scope)):
		return nil, nil, tools.NewProblem(tools.CodeScopeNotGranted, "")
	}
	return mod, c, nil
}

// unreadable is the refusal of a state that cannot be read, said in the process log.
func (j *Judge) unreadable(err error) refusal {
	j.Log.Error("modules: the state cannot be read: every call is refused", "error", err.Error())
	return unreadable
}
