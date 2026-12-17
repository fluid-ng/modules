// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

// The automatic renewal (docs/admin/certificats.md, § 6.5), in the timer of the window. Each minute
// the timer reads the due date and the retry of the agent's certificate, and takes the lock of the
// actions only when one has passed, or when the look at the drift is due, every 12 h give or take
// one. The renewal alone follows the path of "Obtenir" under certificate.acme.renew, without an
// administrator: the drift, the controls, the choice of the names and the limit in production, then
// the steps of an order. Its try is counted in the state before it leaves, as the restart's.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// The steps of the automatic renewal, besides those of the controls and of an order.
const (
	// StepDrift: what 443 serves, against the agent's last certificate.
	StepDrift = "derive"
	// StepChoice: the names chosen, and the limit in production.
	StepChoice = "choix"
)

// alertBefore: under this before the end of the agent's certificate, each failure of its renewal
// writes an alert besides its fin line.
const alertBefore = 7 * 24 * time.Hour

// retryAfter is the wait after the nth failure in a row: 1 h, 2 h, 4 h, 8 h, then 12 h. One hour
// at least keeps to the limit of the failed validations (§ 8).
func retryAfter(n int) time.Duration {
	switch {
	case n <= 1:
		return time.Hour
	case n >= 5:
		return 12 * time.Hour
	}
	return time.Hour << (n - 1)
}

// next tells what the timer does with r at now: renew it, its due date or its retry having passed;
// or look at the drift; or nothing. Only an automatic record, neither drifted nor withdrawn, is
// acted on.
func (r *Renewal) next(now time.Time) (renew, look bool) {
	if r == nil || r.Mode != ModeAuto || r.Drift != nil || !r.Withdrawn.IsZero() {
		return false, false
	}
	at := r.Due
	if r.Failures > 0 {
		at = r.Retry
	}
	if !now.Before(at) {
		return true, false
	}
	return false, !now.Before(r.Look)
}

// renewTurn is the renewal's part of a turn. When another action holds the lock, it passes:
// nothing is marked, and the next turn tries again.
func (a *Agent) renewTurn(ctx context.Context) {
	// Nothing has passed: the lock is not taken, and the console is not turned away each minute. A
	// state that does not read is the restart's part to say (restartTurn).
	st, err := a.Store.Load()
	if err != nil {
		return
	}
	if renew, look := st.Renewal.next(a.clock()); !renew && !look {
		return
	}
	if !a.act.TryLock() {
		return
	}
	defer a.act.Unlock()
	if st, err = a.Store.Load(); err != nil {
		return
	}
	now := a.clock()
	switch renew, look := st.Renewal.next(now); {
	case renew:
		a.renewOnce(ctx, st, now)
	case look:
		a.lookDrift(ctx, st, now)
	}
}

// lookDrift reads what 443 serves, between two renewals. Another certificate than the agent's
// last is a drift: it is written in the record, then said once; nothing is tried any more. A 443
// that gives no certificate is no drift: the look moves on, and a renewal would count it as a
// failure. The state is written before the line: when the line does not write, the agent is
// stopping, and the record goes back to what it was, for the look of its next start.
func (a *Agent) lookDrift(ctx context.Context, st State, now time.Time) {
	r := st.Renewal
	served := a.Ports.serve(ctx, Port{443, Direct})
	if ctx.Err() != nil {
		return
	}
	prev := *r
	drift := served.Answered() && served.Fingerprint != r.Cert
	if drift {
		r.Drift = &Drift{At: now.UTC(), Cert: served.Fingerprint}
	}
	r.Look = a.nextLook(now)
	if err := a.Store.Save(st); err != nil {
		a.alertIn(&a.saidRenew, ActionRenew, ReasonState, ReasonState, "The automatic renewal's watch does not write "+
			"the state: "+err.Error())
		return
	}
	a.saidRenew = nil
	if !drift {
		return
	}
	e := (&request{id: newEventID(), alone: true}).event(ActionRenew, StepDrift)
	e.Env, e.Names, e.Cert = r.Env, r.Names, r.Cert
	e.result(failed(http.StatusConflict, ReasonDrift, driftError(served.Fingerprint, r.Cert)))
	if a.Trace(e) != nil {
		*r = prev
		_ = a.Store.Save(st)
	}
}

// driftError: what the line and the operation say of a drift. The agent does not know its cause,
// and does not guess it (§ 6.5).
func driftError(served, cert string) error {
	return fmt.Errorf("port 443 serves certificate %s, which is not the agent's latest (%s): the automatic "+
		"renewal is suspended. An administrator chooses to order again, or to leave the certificate to be done by hand",
		served, cert)
}

// renewOnce renews the agent's certificate, alone. The try is counted and written first: a fault in
// the middle does not run it again before its retry, and when the state does not write, nothing
// leaves. A try that the agent's stop cut before the gesture demande is given back, and so is one
// that found a drift: nothing was tried.
func (a *Agent) renewOnce(ctx context.Context, st State, now time.Time) {
	r := st.Renewal
	was := *r
	n := min(r.Failures+1, maxFailures)
	r.Failures, r.Retry = n, now.Add(retryAfter(n)).UTC()
	if err := a.Store.Save(st); err != nil {
		a.alertIn(&a.saidRenew, ActionRenew, ReasonState, ReasonState, "The automatic renewal does not write the state: "+
			"nothing is started: "+err.Error())
		return
	}
	a.saidRenew = nil

	q := &request{id: newEventID(), alone: true}
	rn := &run{q: q, ctx: ctx, action: ActionRenew, env: r.Env, keyBits: r.KeyBits, start: time.Now(),
		mode: ModeAuto, modeBy: r.ModeBy, modeAt: r.ModeAt}
	asked := q.event(ActionRenew, StepAsked)
	asked.Env, asked.Names, asked.Cert = r.Env, r.Names, r.Cert
	asked.Detail = askedText(&was)
	if a.Trace(asked) != nil {
		_ = a.giveBack(&was)
		return
	}
	a.opMu.Lock()
	a.op = &Operation{Command: q.id, Action: ActionRenew, Env: r.Env, Started: rn.start.UTC(), Step: StepDrift, Cert: r.Cert}
	a.opMu.Unlock()

	ie, drifted := a.renewSteps(ctx, rn, &was, now)
	done := q.event(ActionRenew, StepDone)
	done.Env, done.Names, done.Cert, done.Detail = rn.env, rn.names, rn.cert, rn.detail
	counted := false
	switch {
	case ie == nil:
	case rn.kept:
		done.Detail = "the new certificate is deployed and recorded, its failures at zero"
	case drifted:
		done.Detail = "the drift is written: the attempt is not counted"
	case !rn.tried && a.stopping(ctx):
		done.Detail = "the demande gesture did not leave: the attempt is not counted"
		if err := a.giveBack(&was); err != nil {
			done.Detail = "the demande gesture did not leave, and the state is not written: the attempt stays counted: " + err.Error()
		}
	default:
		counted = true
		done.Detail = fmt.Sprintf("failure %d, retry on %s", n, day(r.Retry.Local()))
	}
	a.finish(done, rn.start, ie)
	if end := a.clock(); counted && r.NotAfter.Sub(end) < alertBefore {
		e := q.event(ActionRenew, StepAlert)
		e.Env, e.Cert, e.Result, e.Code = r.Env, r.Cert, ResultError, ReasonExpiry
		e.Detail = fmt.Sprintf("the agent's certificate ends on %s, in less than 7 days, and its automatic "+
			"renewal failed (failure %d): retry on %s", day(r.NotAfter.Local()), n, day(r.Retry.Local()))
		_ = a.Trace(e)
	}
}

// stopping: the timer or the agent is stopping.
func (a *Agent) stopping(ctx context.Context) bool {
	return ctx.Err() != nil || a.stopped.Load() || (a.Base != nil && a.Base.Err() != nil)
}

// renewSteps: the drift, the controls, the choice of the names and the limit, then the steps of an
// order. was is the record before its try was counted. drifted: 443 serves another certificate;
// the drift is said, then written with the try given back.
func (a *Agent) renewSteps(ctx context.Context, rn *run, was *Renewal, now time.Time) (*issueError, bool) {
	line := func(step string, start time.Time, names []string, cert, detail string, ie *issueError) *issueError {
		e := rn.q.event(ActionRenew, step)
		e.Env, e.Names, e.Cert, e.Detail, e.Result = rn.env, names, cert, detail, ResultOK
		e.DurationMS = time.Since(start).Milliseconds()
		if ie != nil {
			e.result(ie)
		}
		if a.Trace(e) != nil {
			return errUnwritten
		}
		return ie
	}

	// The line first, then the state: the try is counted, and a state that does not write says the
	// drift again at its retry only.
	start := time.Now()
	served := a.Ports.serve(ctx, Port{443, Direct})
	switch {
	case ctx.Err() != nil:
		return line(StepDrift, start, nil, was.Cert, "", failed(http.StatusServiceUnavailable, ReasonStop,
			errors.New("the agent is stopping: the step under way is cut, and nothing follows"))), false
	case !served.Answered():
		return line(StepDrift, start, nil, was.Cert, "", failed(http.StatusBadGateway, ReasonSilent, fmt.Errorf("port 443 "+
			"gives no certificate (%s): nothing is ordered without knowing what it serves", served.Error))), false
	case served.Fingerprint != was.Cert:
		ie := line(StepDrift, start, nil, was.Cert, "", failed(http.StatusConflict, ReasonDrift,
			driftError(served.Fingerprint, was.Cert)))
		if ie == errUnwritten {
			return ie, false
		}
		if err := a.driftSeen(was, served.Fingerprint, now); err != nil {
			return failed(http.StatusInternalServerError, ReasonState, fmt.Errorf("%v; but the drift is not written in "+
				"the state: the attempt stays counted, and its retry will say it again: %w", ie.err, err)), false
		}
		return ie, true
	}
	if ie := line(StepDrift, start, nil, was.Cert, "port 443 serves the agent's latest certificate", nil); ie != nil {
		return ie, false
	}

	a.step(StepDomains)
	cctx, cancel := context.WithTimeout(ctx, controlsTimeout)
	defer cancel()
	extra := was.Typed
	if !was.TakenOver.IsZero() {
		// Taken over from version 1: the names of the certificate are candidates, and the typed and
		// the unchecked are set against what the controls propose (§ 3.2).
		extra = was.Names
	}
	sum, ie := a.runControls(cctx, rn.q, ActionRenew, rn.env, rn.keyBits, extra)
	if ie != nil {
		return ie, false
	}
	// These controls replace those a summary waiting for "Obtenir" was made of.
	a.summary = nil

	a.step(StepChoice)
	start = time.Now()
	typed, unchecked := was.Typed, was.Unchecked
	if !was.TakenOver.IsZero() {
		typed, unchecked = establish(was.Names, sum)
	}
	names, detail := autoChoice(sum, was, typed, unchecked)
	rn.names, rn.typed, rn.unchecked, rn.servedUntil = names, typed, unchecked, sum.ServedUntil
	a.update(func(op *Operation) { op.Names = names })
	if rn.env == EnvProduction {
		st, err := a.Store.Load()
		if err == nil {
			_, err = CheckSameSet(st.Issued, names, time.Now())
			if err != nil {
				ie = failed(http.StatusConflict, ReasonLimit, err)
			}
		} else {
			ie = failed(http.StatusInternalServerError, ReasonState, err)
		}
	}
	if ie := line(StepChoice, start, names, "", detail, ie); ie != nil {
		return ie, false
	}
	return a.steps(rn), false
}

// driftSeen writes the drift in the record, and gives its try back: nothing was tried.
func (a *Agent) driftSeen(was *Renewal, fp string, now time.Time) error {
	st, err := a.Store.Load()
	if err != nil {
		return err
	}
	r := st.Renewal
	if r == nil || r.Cert != was.Cert {
		return errors.New("the record of the agent's certificate changed")
	}
	r.Failures, r.Retry = was.Failures, was.Retry
	r.Drift = &Drift{At: now.UTC(), Cert: fp}
	return a.Store.Save(st)
}

// giveBack gives back the try a turn counted, when nothing was tried: the record gets its failures
// and its retry of before. A record replaced in between is left as it is.
func (a *Agent) giveBack(was *Renewal) error {
	st, err := a.Store.Load()
	if err != nil {
		return err
	}
	r := st.Renewal
	if r == nil || r.Cert != was.Cert {
		return nil
	}
	r.Failures, r.Retry = was.Failures, was.Retry
	return a.Store.Save(st)
}

// askedText: the asked line of a renewal alone, a decision of the agent (§ 7).
func askedText(r *Renewal) string {
	by := "the agent, when the state went to version 2,"
	if r.ModeBy != nil {
		by = r.ModeBy.Name
	}
	s := fmt.Sprintf("decision taken alone (§ 7): due on %s, automatic mode chosen by %s on %s",
		day(r.Due.Local()), by, day(r.ModeAt.Local()))
	if r.Failures > 0 {
		s += fmt.Sprintf("; resumed after %d failure", r.Failures)
		if r.Failures > 1 {
			s += "s"
		}
	}
	return s
}

// establish sets the typed and the unchecked names of a record taken over from version 1 (§ 3.2),
// against the names the controls of its first renewal propose among the server's and the
// domains': the unchecked are those proposed that the certificate does not carry; the typed, the
// names of the certificate that are not proposed so. A name that has come to point since the last
// order is then unchecked: nothing changes silently.
func establish(certNames []string, sum *Summary) (typed, unchecked []string) {
	proposed := map[string]bool{}
	for i, n := range sum.Names {
		if i == 0 || !n.Proposed || !slices.Contains(sum.own, n.Name) {
			continue
		}
		proposed[n.Name] = true
		if !slices.Contains(certNames, n.Name) {
			unchecked = append(unchecked, n.Name)
		}
	}
	for i, n := range certNames {
		if len(sum.Names) > 0 && n == sum.Names[0].Name || i > 0 && slices.Contains(certNames[:i], n) {
			continue
		}
		if !proposed[n] {
			typed = append(typed, n)
		}
	}
	return typed, unchecked
}

// autoChoice: the names of an automatic renewal (§ 6.5), and the line that tells them. The server's
// name always goes. The others go when proposed, concluded by the public view, and not unchecked;
// none does when the public view did not conclude for the server's name. The public probe tells,
// and leaves nothing out.
func autoChoice(sum *Summary, was *Renewal, typed, unchecked []string) ([]string, string) {
	var names, internal, out, probe []string
	public := len(sum.Names) > 0 && sum.Names[0].View == ViewPublic
	for i, n := range sum.Names {
		switch {
		case i == 0:
		case !n.Proposed:
			continue
		case slices.Contains(unchecked, n.Name):
			out = append(out, n.Name)
			continue
		case !public || n.View != ViewPublic:
			internal = append(internal, n.Name)
			continue
		}
		names = append(names, n.Name)
		if p := n.PublicProbe; p != nil && !p.OK {
			probe = append(probe, n.Name)
		}
	}
	parts := []string{"names chosen: " + strings.Join(names, ", ")}
	add := func(what string, list []string) {
		if len(list) > 0 {
			parts = append(parts, what+": "+strings.Join(list, ", "))
		}
	}
	add("come in, compared with the agent's certificate", minus(names, was.Names))
	add("go out", minus(was.Names, names))
	add("unchecked by an administrator, they stay out", out)
	add("seen without the public view, left out in automatic mode", internal)
	add("public probe failed, with no effect on the choice", probe)
	if !was.TakenOver.IsZero() {
		parts = append(parts, "certificate taken from the version 1 state: typed names established: "+listOrNone(typed)+
			"; unchecked names established: "+listOrNone(unchecked))
	}
	return names, strings.Join(parts, "; ")
}

// minus: the names of a that b does not hold.
func minus(a, b []string) []string {
	var out []string
	for _, n := range a {
		if !slices.Contains(b, n) {
			out = append(out, n)
		}
	}
	return out
}

func listOrNone(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}
