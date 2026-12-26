// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

// The controls before an order (docs/admin/certificats.md, § 6.3): the domains of Zimbra, the rule
// of the names, the probes of the challenge route, what is in service, and the limit of § 6.4. They
// give the summary the administrator confirms, and the agent keeps it a few minutes under an id,
// for "Obtenir". They change nothing: the probes serve their tokens only while they ask.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

// ActionControls and its steps, besides StepAsked and StepDone.
const (
	ActionControls = "certificate.acme.checks"

	StepDomains = "domains"
	StepNames   = "names"
	StepProbes  = "probes"
	StepState   = "state"
)

// The reasons of the controls, besides those of agent.go and emission.go.
const (
	ReasonNames  = "names"  // the server's own name does not pass the rule: nothing can be ordered
	ReasonRoute  = "route"  // the local probe of the server's name failed: the route is missing
	ReasonClosed = "closed" // the console closed its request: the controls stop, and nobody reads why
)

// statusClosed is the status of a request its client closed, as nginx writes it.
const statusClosed = 499

// errClosed: the console left before the end. Neither DNS nor the route is to blame.
var errClosed = errors.New("the console closed the request before the checks ended")

const (
	// controlsTimeout bounds the controls, gestures, rule and probes together, as an order.
	controlsTimeout = 5 * time.Minute
	// summaryLife: how long a summary waits for "Obtenir".
	summaryLife = 10 * time.Minute
)

// The files the internal view reads its servers from (§ 5.2).
const (
	ResolvConf   = "/etc/resolv.conf"
	ResolvedConf = "/run/systemd/resolve/resolv.conf"
)

// Views makes the rule of the names of the agent: the public view from the roots, and the internal
// one by the servers of the system, read again at each run.
type Views struct {
	ResolvConf, ResolvedConf string
	// Roots replace the root servers (-dns-racines, the bench); they then answer for every name.
	Roots []netip.AddrPort
	// Public: ranges held public besides those PublicAddr says (-plages-publiques, the bench), for
	// the rule and the public view. The bench's network is private.
	Public []netip.Prefix
}

// Rule makes the rule for one run: a fresh public view, whose delegations and questions are those
// of this run alone.
func (v Views) Rule() (*Rule, error) {
	servers, local, err := SystemServers(v.ResolvConf, v.ResolvedConf)
	if err != nil {
		return nil, err
	}
	public := &Iterative{Roots: v.Roots, RootsAnswer: len(v.Roots) > 0}
	r := &Rule{Public: public, Internal: &DNS{Servers: servers}, Local: local}
	if len(v.Public) > 0 {
		r.IsPublic, public.IsPublic = v.isPublic, v.isPublic
	}
	return r, nil
}

// isPublic: in one of the ranges given, or public for PublicAddr. An address with a zone is in no
// range, as it is never public for PublicAddr.
func (v Views) isPublic(a netip.Addr) bool {
	if !a.IsValid() || a.Zone() != "" {
		return false
	}
	for _, p := range v.Public {
		if p.Contains(a.Unmap()) {
			return true
		}
	}
	return PublicAddr(a)
}

// ControlsRequest is the body of POST /controles.
type ControlsRequest struct {
	Env string `json:"environment" former:"environnement" vocab:"env"`
	// Names are those the administrator typed, besides the server's, the autodiscover and the autoconfig names.
	Names []string `json:"names" former:"noms"`
	// KeyBits: 0 is 2048.
	KeyBits int `json:"key_bits" former:"taille"`
}

// Summary is what the controls give the console, before the second confirmation (§ 6.3).
type Summary struct {
	ID      string        `json:"id"`
	Expires time.Time     `json:"expires" former:"expire"`
	Env     string        `json:"environment" former:"environnement" vocab:"env"`
	KeyBits int           `json:"key_bits" former:"taille"`
	Names   []SummaryName `json:"names" former:"noms"`
	// Notes are the sentences of the rule, in the order they arose.
	Notes []string `json:"notes,omitempty"`
	// Skipped: the lines of zmprov that are not a domain.
	Skipped int `json:"skipped,omitempty" former:"lignes_ecartees"`
	// Limit: the proposed set has reached the limit of § 6.4, counted in production only.
	Limit *Limit `json:"limit,omitempty" former:"limite"`
	// State is what the gesture state read: the commercial set, the certificate deployed, the
	// previous sets.
	State *acmegestes.State `json:"state" former:"etat"`
	// Window, and the start of the next one, or of the one under way.
	Window     Window    `json:"window" former:"fenetre"`
	NextWindow time.Time `json:"next_window" former:"prochaine_fenetre"`
	// ServedUntil: the end of the certificate LDAP and mailboxd still serve, when known. NowFirst:
	// it ends before the next window, and "now" is offered first.
	ServedUntil time.Time `json:"served_until,omitzero" former:"servi_jusqu_au"`
	NowFirst    bool      `json:"now_first" former:"maintenant_d_abord"`
	// Changes: the names that change against the certificate deployed, for a renewal (§ 6.4);
	// nil when nothing is deployed.
	Changes *Changes `json:"changes,omitempty" former:"changements"`
	// own: the candidates of the server and of the domains, without the names typed, for the
	// renewal of a record taken over from version 1 (§ 3.2).
	own []string
}

// Changes are the names that change against the certificate deployed, without case.
type Changes struct {
	// In: the names proposed that the certificate deployed does not carry.
	In []string `json:"entering,omitempty" former:"entrent"`
	// Out: the names of the certificate deployed that are not proposed.
	Out []string `json:"leaving,omitempty" former:"sortent"`
	// Partial: etat counts names it does not list (past MaxNames); what goes in and out is then not
	// all known.
	Partial bool `json:"incomplete,omitempty" former:"incomplet"`
}

// changesOf compares the names proposed, in lower case, to those of the certificate deployed.
func changesOf(d *acmegestes.CertInfo, proposed []string) *Changes {
	if d == nil {
		return nil
	}
	deployed := map[string]bool{}
	for _, n := range d.Names {
		deployed[strings.ToLower(n)] = true
	}
	c := &Changes{Partial: d.OtherNames > 0}
	kept := map[string]bool{}
	for _, n := range proposed {
		kept[n] = true
		if !deployed[n] {
			c.In = append(c.In, n)
		}
	}
	for _, n := range d.Names {
		k := strings.ToLower(n)
		if !kept[k] {
			kept[k] = true
			c.Out = append(c.Out, k)
		}
	}
	return c
}

// SummaryName is one candidate name.
type SummaryName struct {
	Name string `json:"name" former:"nom"`
	// Proposed: the name passed the rule and its local probe, and may be chosen.
	Proposed bool   `json:"proposed" former:"propose"`
	Reason   string `json:"reason,omitempty" former:"raison"`
	View     View   `json:"view,omitempty" former:"vue"`
	// Public and Internal are what each view gave.
	Public   *SeenView `json:"public,omitempty" former:"publique"`
	Internal *SeenView `json:"internal,omitempty" former:"interne"`
	// Differ: both views answered, and differ.
	Differ bool `json:"differs,omitempty" former:"differe"`
	// The probes, of a name the rule kept.
	LocalProbe  *Routed `json:"local_probe,omitempty" former:"sonde_locale"`
	PublicProbe *Routed `json:"public_probe,omitempty" former:"sonde_publique"`
}

// SeenView is what one view gave for a name.
type SeenView struct {
	Addrs []string `json:"addresses,omitempty" former:"adresses"`
	Error string   `json:"error,omitempty" former:"erreur"`
}

// Limit is the limit of § 6.4, reached: its message, and when an order for this set is possible
// again.
type Limit struct {
	Message string    `json:"message"`
	Again   time.Time `json:"again" former:"possible_le"`
}

// summary is the summary kept for "Obtenir". Who holds act alone reads and writes Agent.summary.
type summary struct {
	id      string
	expires time.Time
	env     string
	keyBits int
	// names are the proposed names, the server's first.
	names []string
	// typed: the names the administrator typed that the rule reads as DNS names, besides the
	// server's own: candidates again at each renewal (§ 6.5).
	typed []string
	// servedUntil: the end of the certificate LDAP and mailboxd still serve, when known.
	servedUntil time.Time
}

// controls: POST /controles.
func (a *Agent) controls(w http.ResponseWriter, r *http.Request) {
	q, ok := a.begin(w, r, ActionControls, ActRights)
	if !ok {
		return
	}
	var req ControlsRequest
	if err := readRequest(w, r, &req); err != nil {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", err)
		return
	}
	if _, err := (Directories{}).URL(req.Env); err != nil {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", err)
		return
	}
	bits, err := acmegestes.KeyBits(req.KeyBits)
	if err != nil {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", err)
		return
	}
	if len(req.Names) > acmegestes.MaxNames {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", fmt.Errorf("%d names entered, at most %d", len(req.Names), acmegestes.MaxNames))
		return
	}
	if !a.act.TryLock() {
		refuse(w, http.StatusConflict, ReasonBusy, "", errBusy)
		return
	}
	defer a.act.Unlock()

	ctx, cancel := context.WithTimeout(r.Context(), controlsTimeout)
	defer cancel()
	start := time.Now()
	asked := q.event(ActionControls, StepAsked)
	asked.Env = req.Env
	asked.Detail = fmt.Sprintf("size %d; %d names entered", bits, len(req.Names))
	if a.Trace(asked) != nil {
		refuse(w, http.StatusServiceUnavailable, ReasonJournal, "", errNothingDone)
		return
	}
	// When a step's line could not be written (errUnwritten), the agent is stopping: the fin line
	// does not pass either, and the console gets 503.
	sum, ie := a.runControls(ctx, q, ActionControls, req.Env, bits, req.Names)
	done := q.event(ActionControls, StepDone)
	done.Env = req.Env
	done.DurationMS = time.Since(start).Milliseconds()
	if ie != nil {
		done.result(ie)
	} else {
		done.Result, done.Names = ResultOK, proposed(sum.Names)
		done.Detail = fmt.Sprintf("summary %s: %d names proposed out of %d", sum.ID, len(done.Names), len(sum.Names))
		if c := sum.Changes; c != nil {
			done.Detail += fmt.Sprintf("; compared with the deployed one, names that come in: %d, that go out: %d", len(c.In), len(c.Out))
			if c.Partial {
				done.Detail += " (deployed names incomplete)"
			}
		}
		if sum.Limit != nil {
			done.Detail += "; " + sum.Limit.Message
		}
	}
	if a.Trace(done) != nil {
		refuse(w, http.StatusServiceUnavailable, ReasonJournal, "", errNothingDone)
		return
	}
	if ie != nil {
		refuse(w, ie.status, ie.reason, "", ie.err)
		return
	}
	a.summary = &summary{id: sum.ID, expires: sum.Expires, env: sum.Env, keyBits: sum.KeyBits, names: done.Names,
		typed: typedNames(a.Rights.Server, req.Names), servedUntil: sum.ServedUntil}
	writeJSON(w, http.StatusOK, sum)
}

// result gives a line the outcome of a step that failed, after its detail: refused when the agent
// declines (409), an error otherwise.
func (e *Event) result(ie *issueError) {
	e.Result, e.Code = ResultError, ie.reason
	if ie.status == http.StatusConflict {
		e.Result = ResultRefused
	}
	if e.Detail != "" {
		e.Detail += ": "
	}
	e.Detail += ie.Error()
}

// runControls runs the steps, each after the line of the one before, under action: that of the
// controls, or that of the automatic renewal (§ 6.5). Its error is errUnwritten when a line could
// not be written.
func (a *Agent) runControls(ctx context.Context, q *request, action, env string, bits int, extra []string) (*Summary, *issueError) {
	st, err := a.Store.Load()
	if err != nil {
		return nil, failed(http.StatusInternalServerError, ReasonState, err)
	}
	if _, ok := st.Accounts[env]; !ok {
		return nil, failed(http.StatusConflict, ReasonNoAccount,
			fmt.Errorf("no account is registered for the %s environment: the terms must be accepted first", env))
	}
	// A request the console closed stops the controls at the step under way, which says so: what
	// failed with its context is not the fault of DNS nor of the route, and nothing is probed with it.
	closed := func() bool { return action == ActionControls && errors.Is(ctx.Err(), context.Canceled) }
	line := func(step string, start time.Time, names []string, cert, detail string, ie *issueError) *issueError {
		switch {
		case closed():
			detail, ie = "", failed(statusClosed, ReasonClosed, errClosed)
		case ie != nil:
			// The agent's stop (Base ended) cut the step under way: its line says so, as an order
			// and the issue do, not with the words of the call cut. The failure of the route carries
			// the probes' words only, not their error: under a context the stop ended, it is cut too.
			if stop, ok := a.cut(errors.Join(ie, ctx.Err())); ok {
				detail, ie = "", stop
			}
		}
		e := q.event(action, step)
		e.Env, e.Names, e.Cert, e.Detail, e.Result = env, names, cert, detail, ResultOK
		e.DurationMS = time.Since(start).Milliseconds()
		if ie != nil {
			e.result(ie)
		}
		if a.Trace(e) != nil {
			return errUnwritten
		}
		return ie
	}

	start := time.Now()
	resp, ie := a.gesture(ctx, acmegestes.GestureDomains)
	detail := ""
	if ie == nil {
		detail = fmt.Sprintf("%d domains; %d lines dropped", len(resp.Domains), resp.Skipped)
	}
	if ie := line(StepDomains, start, nil, "", detail, ie); ie != nil {
		return nil, ie
	}
	skipped, domains := resp.Skipped, resp.Domains

	start = time.Now()
	res, ie := a.point(ctx, a.Rights.Server, resp.Domains, extra)
	var kept []Name
	detail = ""
	if ie == nil {
		var out []string
		for _, n := range res.Names {
			if n.Kept {
				kept = append(kept, n)
			} else {
				out = append(out, n.Name+" ("+n.Reason+")")
			}
		}
		detail = fmt.Sprintf("%d names kept out of %d", len(kept), len(res.Names))
		if len(out) > 0 {
			detail += "; dropped: " + strings.Join(out, "; ")
		}
		// The notes too: the summary that carries them is not shown when a probe fails.
		if len(res.Notes) > 0 {
			detail += "; " + strings.Join(res.Notes, " ")
		}
	}
	if ie := line(StepNames, start, Kept(kept), "", detail, ie); ie != nil {
		return nil, ie
	}

	start = time.Now()
	route := a.Route
	route.Challenges, route.Server = a.Challenges, ProbeAddrs(kept[0])
	routes := route.All(ctx, kept)
	var parts []string
	for _, nr := range routes {
		parts = append(parts, fmt.Sprintf("%s: local %s, public %s", nr.Name, probeText(nr.Local), probeText(nr.Public)))
	}
	ie = nil
	if !routes[0].Local.OK {
		ie = failed(http.StatusConflict, ReasonRoute,
			fmt.Errorf("the challenge route does not lead to the agent for %s: %s. Nothing can be ordered", routes[0].Name, routes[0].Local.Error))
	}
	if ie := line(StepProbes, start, nil, "", strings.Join(parts, "; "), ie); ie != nil {
		return nil, ie
	}

	start = time.Now()
	resp, ie = a.gesture(ctx, acmegestes.GestureState)
	if ie == nil && resp.State == nil {
		ie = failed(http.StatusBadGateway, ReasonGestures, errors.New("the state gesture returned nothing"))
	}
	cert, detail := "", ""
	if ie == nil {
		cert, detail = stateText(resp.State)
	}
	if ie := line(StepState, start, nil, cert, detail, ie); ie != nil {
		return nil, ie
	}

	now := time.Now()
	sum := &Summary{
		ID: newEventID(), Expires: now.Add(summaryLife).UTC(), Env: env, KeyBits: bits,
		Notes: res.Notes, Skipped: skipped, State: resp.State,
		Window: st.Window, NextWindow: st.Window.Next(now),
	}
	probes := map[string]NameRoute{}
	for _, nr := range routes {
		probes[nr.Name] = nr
	}
	for _, n := range res.Names {
		sn := SummaryName{Name: n.Name, Proposed: n.Kept, Reason: n.Reason, View: n.View,
			Public: seenOf(n.Public), Internal: seenOf(n.Internal), Differ: n.Differ()}
		if nr, ok := probes[n.Name]; ok {
			sn.LocalProbe, sn.PublicProbe = &nr.Local, &nr.Public
			if !nr.Local.OK {
				sn.Proposed, sn.Reason = false, "the local probe failed: "+nr.Local.Error
			}
		}
		sum.Names = append(sum.Names, sn)
	}
	// The history holds the certificates of production alone: the limits are those of production.
	if env == EnvProduction {
		if again, err := CheckSameSet(st.Issued, proposed(sum.Names), now); err != nil {
			sum.Limit = &Limit{Message: err.Error(), Again: again}
		}
	}
	switch {
	case st.Restart != nil:
		sum.ServedUntil = st.Restart.Expires
	case resp.State.Deployed != nil:
		sum.ServedUntil = resp.State.Deployed.NotAfter
	}
	sum.NowFirst = !sum.ServedUntil.IsZero() && sum.ServedUntil.Before(sum.NextWindow)
	sum.Changes = changesOf(resp.State.Deployed, proposed(sum.Names))
	for _, n := range Candidates(a.Rights.Server, domains, nil) {
		sum.own = append(sum.own, n.Name)
	}
	return sum, nil
}

// gesture sends a gesture without input.
func (a *Agent) gesture(ctx context.Context, name string) (acmegestes.Response, *issueError) {
	resp, err := a.Gestures.Do(ctx, acmegestes.Request{Gesture: name})
	if err != nil {
		return resp, failed(http.StatusBadGateway, ReasonGestures, err)
	}
	return resp, nil
}

// point applies the rule to the candidates of the server, the domains and the typed names. Nothing
// can be ordered when it does not conclude for the server's name.
func (a *Agent) point(ctx context.Context, server string, domains, extra []string) (*Result, *issueError) {
	rule, err := a.Names()
	if err != nil {
		return nil, failed(http.StatusConflict, ReasonNames, fmt.Errorf("the names rule does not conclude: %w", err))
	}
	res, err := rule.Point(ctx, Candidates(server, domains, extra))
	if err != nil {
		return nil, failed(http.StatusConflict, ReasonNames, fmt.Errorf("%w. Nothing can be ordered", err))
	}
	return res, nil
}

// typedNames: the names typed, as the rule reads them (Candidates), without the server's own and
// without those that are not DNS names, which never are candidates.
func typedNames(server string, typed []string) []string {
	var out []string
	for _, n := range Candidates(server, nil, typed)[1:] {
		if n.Kept {
			out = append(out, n.Name)
		}
	}
	return out
}

// proposed lists the names that may be chosen, the server's first.
func proposed(names []SummaryName) []string {
	var out []string
	for _, n := range names {
		if n.Proposed {
			out = append(out, n.Name)
		}
	}
	return out
}

func seenOf(s Seen) *SeenView {
	if !s.Asked {
		return nil
	}
	if s.Err != nil {
		return &SeenView{Error: s.Err.Error()}
	}
	v := &SeenView{}
	for _, a := range s.Addrs {
		v.Addrs = append(v.Addrs, a.String())
	}
	return v
}

func probeText(r Routed) string {
	if r.OK {
		return "ok"
	}
	return "failure (" + r.Error + ")"
}

// stateText: the fingerprint of the certificate deployed, and what etat read, for the line.
func stateText(st *acmegestes.State) (cert, detail string) {
	var parts []string
	if c := st.Commercial; c != nil {
		parts = append(parts, fmt.Sprintf("commercial %s: key that fits %s, in service %s, copyable %s",
			c.Fingerprint, yesNo(c.KeyMatches), yesNo(c.InService), yesNo(c.Copyable)))
	} else {
		parts = append(parts, "no commercial set")
	}
	if d := st.Deployed; d != nil {
		cert = d.Fingerprint
		parts = append(parts, "deployed "+d.Fingerprint+", until "+d.NotAfter.Format(time.RFC3339))
	}
	parts = append(parts, fmt.Sprintf("%d previous ones", len(st.Previous)))
	return cert, strings.Join(parts, "; ")
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}
