// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

// "Obtenir" and the dry run (docs/admin/certificats.md, § 6.2 and § 6.3), on the summary of the
// controls and the names the administrator kept. The request comes back at once (202). The order
// runs in the background and holds the lock of the actions to its end; GET /etat follows it. Each
// step waits for the line of the one before: when a line cannot be written, the order stops there,
// and so does the agent.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

// The actions of an order, and their steps besides those of the order itself (emission.go).
const (
	ActionObtain = "certificate.acme.obtain"
	ActionTry    = "certificate.acme.try"
	// ActionRenew: the manual renewal (§ 6.4), the path of "Obtenir" under its own name.
	ActionRenew = "certificate.acme.renew"

	StepKey     = "key"
	StepHistory = "history"
	StepBefore  = "before"
	StepDeploy  = "deployment"
	StepPending = "pending"
	StepReload  = "reload"
	StepCheck   = "verification"
)

// The reasons of an order, besides those of agent.go, emission.go and controles.go.
const (
	ReasonSummary = "summary"      // no summary of that id in the agent: the controls again
	ReasonLimit   = "limit"        // the limit of § 6.4 is reached for the names chosen
	ReasonCheck   = "verification" // a port still serves the old certificate after the second reload
)

// checkEvery and checkFor: after a reload, the ports are read every checkEvery while one of them
// does not serve the certificate wanted, a new reading starting at most checkFor after the first
// (§ 6.11). A reading takes at most probeTimeout per port. TestStopBound holds the worst case of a
// deployment, two reloads and their checks included, to what the agent's unit says and waits for.
const (
	checkEvery = 2 * time.Second
	checkFor   = 15 * time.Second
)

// keyID: the id of a waiting key, as the gestures make it.
var keyID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ObtainBody is the body of POST /obtenir, POST /essai and POST /renouveler. Mode, automatique or
// manuel, is that of the certificate an order deploys (§ 6.5): "Obtenir" and "Renouveler" require
// it, the dry run refuses it.
type ObtainBody struct {
	Summary string   `json:"summary" former:"recapitulatif"`
	Names   []string `json:"names" former:"noms"`
	Mode    string   `json:"mode,omitempty" vocab:"mode"`
}

// Operation is the last order of the agent, as GET /etat gives it. It lives in memory, until the
// next one.
type Operation struct {
	Command string `json:"command" former:"commande"`
	Action  string `json:"action"`
	// Env and Names are those of an order; a restart has neither.
	Env     string    `json:"environment,omitempty" former:"environnement" vocab:"env"`
	Names   []string  `json:"names,omitempty" former:"noms"`
	Started time.Time `json:"started" former:"debut"`
	// Step is the step under way, then the last one.
	Step  string    `json:"step" former:"etape" vocab:"step"`
	Ended time.Time `json:"ended,omitzero" former:"fin"`
	// Result, once ended: ok or erreur, with the reason and the message of a failure.
	Result  string `json:"result,omitempty" former:"resultat" vocab:"result"`
	Reason  string `json:"reason,omitempty" former:"raison" vocab:"reason"`
	Message string `json:"message,omitempty"`
	// Cert is the fingerprint of the certificate obtained. Previous is the set a deployment kept as
	// the previous one; Rollback, what a failed deployment put back.
	Cert     string               `json:"certificate,omitempty" former:"certificat"`
	Previous string               `json:"previous,omitempty" former:"precedent"`
	Rollback *acmegestes.Rollback `json:"rollback,omitempty" former:"retour"`
	// Ports: the last check of the ports (§ 6.11).
	Ports []Checked `json:"ports,omitempty"`
}

// run is one order: what the summary and the request gave, then what the steps found. The
// background alone reads and writes it once the request has answered.
type run struct {
	q *request
	// ctx: that of the timer, for the automatic renewal; nil is the agent's Base.
	ctx         context.Context
	action      string
	env         string
	names       []string
	keyBits     int
	servedUntil time.Time
	start       time.Time
	// mode, who chose it and when, and the typed and unchecked names: for the record of the
	// certificate deployed (§ 6.5).
	mode      string
	modeBy    *Admin
	modeAt    time.Time
	typed     []string
	unchecked []string
	// tried: the gesture request left, or the gestures answered it. kept: the record of the
	// certificate deployed is written. For the automatic renewal, which counts its tries (§ 6.5).
	tried, kept bool
	// cert and detail are for the fin line.
	cert, detail string
}

func (a *Agent) obtain(w http.ResponseWriter, r *http.Request) { a.order(w, r, ActionObtain) }

func (a *Agent) try(w http.ResponseWriter, r *http.Request) { a.order(w, r, ActionTry) }

func (a *Agent) renew(w http.ResponseWriter, r *http.Request) { a.order(w, r, ActionRenew) }

// order: POST /obtenir, POST /essai and POST /renouveler. What can be refused is refused before the
// background starts, each refusal with its fin line.
func (a *Agent) order(w http.ResponseWriter, r *http.Request, action string) {
	q, ok := a.begin(w, r, action, ActRights)
	if !ok {
		return
	}
	var req ObtainBody
	if err := readRequest(w, r, &req); err != nil {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", err)
		return
	}
	if len(req.Names) == 0 || len(req.Names) > acmegestes.MaxNames {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", fmt.Errorf("%d names chosen: from 1 to %d", len(req.Names), acmegestes.MaxNames))
		return
	}
	switch {
	case action == ActionTry && req.Mode != "":
		refuse(w, http.StatusBadRequest, ReasonRequest, "", errors.New("the dry run takes no mode: nothing is deployed"))
		return
	case action != ActionTry && req.Mode != ModeAuto && req.Mode != ModeManual:
		refuse(w, http.StatusBadRequest, ReasonRequest, "", fmt.Errorf("the mode %.40q: automatic or manual", req.Mode))
		return
	}
	if !a.act.TryLock() {
		refuse(w, http.StatusConflict, ReasonBusy, "", errBusy)
		return
	}
	handed := false
	defer func() {
		if !handed {
			a.act.Unlock()
		}
	}()

	rn := &run{q: q, action: action, start: time.Now(), mode: req.Mode}
	rn.modeAt = rn.start
	admin := q.admin
	rn.modeBy = &admin
	asked := q.event(action, StepAsked)
	asked.Detail = fmt.Sprintf("summary %.40q; %d names chosen", req.Summary, len(req.Names))
	if req.Mode != "" {
		asked.Detail += "; mode " + req.Mode
	}
	if a.Trace(asked) != nil {
		refuse(w, http.StatusServiceUnavailable, ReasonJournal, "", errNothingDone)
		return
	}
	if ie := a.prepare(rn, req, time.Now()); ie != nil {
		done := q.event(action, StepDone)
		done.Env, done.Names = rn.env, rn.names
		done.DurationMS = time.Since(rn.start).Milliseconds()
		done.result(ie)
		if a.Trace(done) != nil {
			refuse(w, http.StatusServiceUnavailable, ReasonJournal, "", errNothingDone)
			return
		}
		refuse(w, ie.status, ie.reason, "", ie.err)
		return
	}
	// The summary serves one order; the dry run leaves it for the order that follows.
	if action != ActionTry {
		a.summary = nil
	}
	a.opMu.Lock()
	a.op = &Operation{Command: q.id, Action: action, Env: rn.env, Names: rn.names, Started: rn.start.UTC(), Step: StepKey}
	a.opMu.Unlock()
	a.orders.Add(1)
	handed = true
	accepted := a.lastOperation() // before the order runs on: the answer says it as it was accepted
	go a.background(rn)
	writeJSON(w, http.StatusAccepted, accepted)
}

// prepare reads the summary, the names chosen, the state and the account, and counts the limit of
// a production order. It fills rn as it goes, for the fin line of a refusal.
func (a *Agent) prepare(rn *run, req ObtainBody, now time.Time) *issueError {
	s := a.summary
	if s == nil || s.id != req.Summary || !now.Before(s.expires) {
		return failed(http.StatusConflict, ReasonSummary, errors.New("this summary is not in the agent: expired, replaced "+
			"by other checks, already used, or lost at a restart. The checks must be done again"))
	}
	rn.env, rn.keyBits, rn.servedUntil = s.env, s.keyBits, s.servedUntil
	if rn.action == ActionTry {
		rn.env = EnvStaging
	}
	names, err := chosen(s.names, req.Names)
	if err != nil {
		return failed(http.StatusBadRequest, ReasonRequest, err)
	}
	rn.names, rn.typed, rn.unchecked = names, s.typed, unchecked(s.names, names)
	st, err := a.Store.Load()
	if err != nil {
		return failed(http.StatusInternalServerError, ReasonState, err)
	}
	if _, ok := st.Accounts[rn.env]; !ok {
		return failed(http.StatusConflict, ReasonNoAccount,
			fmt.Errorf("no account is registered for the %s environment: the terms must be accepted first", rn.env))
	}
	if rn.action != ActionTry && rn.env == EnvProduction {
		if _, err := CheckSameSet(st.Issued, names, now); err != nil {
			return failed(http.StatusConflict, ReasonLimit, err)
		}
	}
	return nil
}

// chosen: the names asked, in the order of the summary. Each must be one it proposed, once, and
// the server's, its first, must be among them.
func chosen(proposed, asked []string) ([]string, error) {
	if len(proposed) == 0 {
		return nil, errors.New("the checks offer no name")
	}
	want := map[string]bool{}
	for _, n := range asked {
		k := strings.ToLower(n)
		if want[k] {
			return nil, fmt.Errorf("\"%.100s\" is chosen twice", n)
		}
		if !slices.Contains(proposed, k) {
			return nil, fmt.Errorf("\"%.100s\" is not a name the checks offer", n)
		}
		want[k] = true
	}
	if !want[proposed[0]] {
		return nil, fmt.Errorf("the server's name, %s, is still in the certificate (§ 5.1)", proposed[0])
	}
	var out []string
	for _, n := range proposed {
		if want[n] {
			out = append(out, n)
		}
	}
	return out, nil
}

// background runs the order, writes its fin line, and gives the lock back.
func (a *Agent) background(rn *run) {
	defer a.orders.Done()
	defer a.act.Unlock()
	ie := a.steps(rn)
	done := rn.q.event(rn.action, StepDone)
	done.Env, done.Names, done.Cert, done.Detail = rn.env, rn.names, rn.cert, rn.detail
	a.finish(done, rn.start, ie)
}

// finish writes the fin line of an operation in the background, and ends the operation.
func (a *Agent) finish(done Event, start time.Time, ie *issueError) {
	if ie != nil {
		if stop, ok := a.cut(ie); ok {
			ie = stop
		}
	}
	done.DurationMS = time.Since(start).Milliseconds()
	done.Result = ResultOK
	if ie != nil {
		done.result(ie)
	}
	// After errUnwritten the agent is stopping: the fin line does not pass either.
	if ie != errUnwritten && a.Trace(done) != nil {
		if ie == nil {
			ie = failed(http.StatusServiceUnavailable, ReasonJournal, errDoneUntraced)
		} else {
			ie = failed(http.StatusServiceUnavailable, ReasonJournal, fmt.Errorf("%w. Before that: %v", errStopped, ie.err))
		}
	}
	a.update(func(op *Operation) {
		op.Ended, op.Result = time.Now().UTC(), ResultOK
		if ie != nil {
			op.Result, op.Reason, op.Message = ResultError, ie.reason, ie.Error()
		}
	})
}

// steps are the steps of the order, from the key to the check of the ports.
func (a *Agent) steps(rn *run) *issueError {
	ctx := rn.ctx
	if ctx == nil {
		ctx = a.Base
	}
	if ctx == nil {
		ctx = context.Background()
	}
	o := &order{a: a, q: rn.q, action: rn.action, env: rn.env, names: rn.names}
	line := func(step string, start time.Time, cert, detail string, ie *issueError) *issueError {
		var err error
		if ie != nil {
			err = ie
		}
		if o.line(step, start, rn.names, cert, detail, err) != nil {
			return errUnwritten
		}
		return ie
	}

	start := time.Now()
	resp, err := a.Gestures.Do(ctx, acmegestes.Request{Gesture: acmegestes.GestureRequest, Names: rn.names, KeyBits: rn.keyBits})
	var notSent *NotSent
	rn.tried = !errors.As(err, &notSent)
	var ie *issueError
	detail := ""
	switch {
	case err != nil:
		ie = failed(http.StatusBadGateway, ReasonGestures, err)
	case !keyID.MatchString(resp.ID) || resp.CSR == "":
		ie = failed(http.StatusBadGateway, ReasonGestures, errors.New("the request gesture returned neither the id of a pending key, nor its CSR"))
	default:
		detail = "pending key " + resp.ID
	}
	if ie := line(StepKey, start, "", detail, ie); ie != nil {
		return ie
	}
	key := resp.ID

	a.step(StepOrder)
	cert, err := a.issue(ctx, rn.q, rn.action, rn.env, rn.names, resp.CSR)
	if err != nil {
		if errors.As(err, &ie) {
			return ie
		}
		return failed(http.StatusBadGateway, ReasonACME, err)
	}
	rn.cert = cert.Fingerprint
	a.update(func(op *Operation) { op.Cert = cert.Fingerprint })
	if rn.action == ActionTry {
		rn.detail = "dry run: the certificate is thrown away; its key waits 24 h in the gestures' store, then goes"
		return nil
	}

	if rn.env == EnvProduction {
		a.step(StepHistory)
		start = time.Now()
		st, err := a.Store.Load()
		if err == nil {
			st.Record(rn.names, time.Now())
			err = a.Store.Save(st)
		}
		ie, detail = nil, "counted against the limit of § 6.4"
		if err != nil {
			ie = failed(http.StatusInternalServerError, ReasonState,
				fmt.Errorf("the certificate is obtained, but the limit's history is not written: nothing is deployed: %w", err))
			detail = ""
		}
		if ie := line(StepHistory, start, cert.Fingerprint, detail, ie); ie != nil {
			return ie
		}
	}

	a.step(StepBefore)
	start = time.Now()
	before := a.Ports.Probe(ctx, AfterReload)
	if ie := line(StepBefore, start, "", servedText(before), nil); ie != nil {
		return ie
	}

	a.step(StepDeploy)
	start = time.Now()
	resp, err = a.Gestures.Do(ctx, acmegestes.Request{Gesture: acmegestes.GestureDeploy, ID: key,
		Certificate: cert.CertPEM(), Chain: cert.ChainPEM()})
	a.update(func(op *Operation) { op.Previous, op.Rollback = resp.Previous, resp.Rollback })
	ie, detail = nil, ""
	switch {
	case err != nil:
		if back := rollbackText(resp.Rollback); back != "" {
			err = fmt.Errorf("%w; %s", err, back)
		}
		ie = failed(http.StatusBadGateway, ReasonGestures, err)
	case resp.Fingerprint != cert.Fingerprint:
		ie = failed(http.StatusBadGateway, ReasonGestures,
			fmt.Errorf("the deploy gesture says it deployed %.64q, not the certificate obtained", resp.Fingerprint))
	case resp.Previous != "":
		detail = "deployed; the set in service is kept as the previous one: " + resp.Previous
	default:
		detail = "deployed; no set in service to keep as the previous one"
	}
	// The record of the certificate deployed, before its line: the line says when it does not write.
	// The certificate serves all the same; only its renewal is missing.
	var rec *Renewal
	var recErr *issueError
	if ie == nil {
		if rec, err = a.keep(rn, cert, time.Now()); err != nil {
			detail += "; the record of its renewal is not written: " + err.Error()
			recErr = failed(http.StatusInternalServerError, ReasonState, fmt.Errorf("the certificate is deployed and in service, but "+
				"the record of its renewal is not written: nothing will renew it: %w", err))
		} else {
			rn.kept = true
			detail += "; recorded for its renewal, mode " + rec.Mode
		}
	}
	if ie := line(StepDeploy, start, cert.Fingerprint, detail, ie); ie != nil {
		return ie
	}
	// deployer is sent: the reload and the check go to their end, even when the agent stops.
	ctx = context.WithoutCancel(ctx)

	a.step(StepPending)
	start = time.Now()
	detail, err = a.pending(rn, cert, start)
	var stateErr *issueError
	if err != nil {
		stateErr = failed(http.StatusInternalServerError, ReasonState, fmt.Errorf("the pending restart of LDAP and mailboxd "+
			"is not written, and the window will not do it: they must be restarted by hand: %w", err))
	}
	if ie := line(StepPending, start, cert.Fingerprint, detail, stateErr); ie == errUnwritten {
		return ie
	}

	if ie := a.reloadCheck(ctx, line, cert.Fingerprint, before); ie != nil {
		return ie
	}
	switch {
	case recErr != nil && stateErr != nil:
		return failed(http.StatusInternalServerError, ReasonState, fmt.Errorf("%v; and %v", recErr.err, stateErr.err))
	case recErr != nil:
		return recErr
	case stateErr == nil:
		rn.detail = "deployed, reloaded and served on the reload's ports; LDAP and mailboxd wait for the window; " +
			dueText(rec)
	}
	return stateErr
}

// pending leaves the restart of LDAP and mailboxd to the window (§ 6.10), for the certificate an
// order deployed.
func (a *Agent) pending(rn *run, cert *issued, now time.Time) (string, error) {
	return a.leave(cert.Fingerprint, rn.servedUntil, cert.Cert.NotAfter, now)
}

// leave leaves the restart of LDAP and mailboxd to the window (§ 6.10), expecting fp after it.
// servedUntil is the end of the certificate they still serve; when it is not known, fallback is
// kept, and the guard of the expiry does not play. One that waits already keeps its date and its
// end, since they still serve the certificate it knows the end of; it only expects fp now.
func (a *Agent) leave(fp string, servedUntil, fallback, now time.Time) (string, error) {
	st, err := a.Store.Load()
	if err != nil {
		return "", err
	}
	if r := st.Restart; r != nil {
		r.Cert = fp
		if err := a.Store.Save(st); err != nil {
			return "", err
		}
		return fmt.Sprintf("a restart is already waiting for the window, since %s: it now waits for this certificate; "+
			"the one LDAP and mailboxd still serve ends on %s", day(r.Since.Local()), day(r.Expires.Local())), nil
	}
	r := &Restart{Since: now.UTC(), Expires: servedUntil.UTC(), Cert: fp}
	detail := fmt.Sprintf("the certificate LDAP and mailboxd still serve ends on %s", day(r.Expires.Local()))
	if servedUntil.IsZero() {
		// Unknown: the window restarts them all the same; the guard of the expiry does not play.
		r.Expires = fallback.UTC()
		detail = "the end of the certificate LDAP and mailboxd still serve is not known: the new one's is " +
			"kept, and the expiry guard does not apply"
	}
	st.Restart = r
	if err := a.Store.Save(st); err != nil {
		return "", err
	}
	return fmt.Sprintf("restart of LDAP and mailboxd left to the window of %s; %s",
		day(st.Window.Next(now).Local()), detail), nil
}

// lineFunc writes a step's line, and gives ie back; it is errUnwritten when the line cannot be
// written.
type lineFunc func(step string, start time.Time, cert, detail string, ie *issueError) *issueError

// reloadCheck reloads the proxy and the MTA, then checks the ports of the reload against fp, read
// before as before gives them, again and again for a while (checkAgain). A port that still serves
// another certificate has a second reload (§ 6.11); after it, the check's error is the result.
func (a *Agent) reloadCheck(ctx context.Context, line lineFunc, fp string, before []Served) *issueError {
	every, within := a.checkTimes()
	for second := false; ; second = true {
		a.step(StepReload)
		start := time.Now()
		resp, err := a.Gestures.Do(ctx, acmegestes.Request{Gesture: acmegestes.GestureReload})
		var ie *issueError
		if err != nil {
			ie = failed(http.StatusBadGateway, ReasonGestures, err)
		}
		if ie := line(StepReload, start, fp, stepsText(resp.Steps), ie); ie != nil {
			return ie
		}

		a.step(StepCheck)
		start = time.Now()
		checked, reads := a.checkAgain(ctx, fp, before, start, every, within)
		stale := Stale(checked)
		ie = nil
		if len(stale) > 0 {
			ie = failed(http.StatusBadGateway, ReasonCheck, fmt.Errorf("ports %s do not serve the new certificate after "+
				"%d s: second reload", portList(stale), int(within/time.Second)))
			if second {
				ie = failed(http.StatusBadGateway, ReasonCheck, fmt.Errorf("ports %s still do not serve the new "+
					"certificate, after a second reload. The new one is deployed and valid: nothing is rolled back",
					portList(stale)))
			}
		}
		detail := checkedText(checked)
		if reads > 1 {
			detail += fmt.Sprintf("; ports read %d times", reads)
		}
		if ie := line(StepCheck, start, fp, detail, ie); ie != nil && (second || ie == errUnwritten) {
			return ie
		}
		if len(stale) == 0 {
			return nil
		}
	}
}

// checkAgain reads the ports of the reload until they all serve fp, every every, a new reading
// starting at most within after start. It gives the last reading, and how many there were.
func (a *Agent) checkAgain(ctx context.Context, fp string, before []Served, start time.Time, every, within time.Duration) ([]Checked, int) {
	for n := 1; ; n++ {
		checked := a.Ports.Check(ctx, AfterReload, fp, before)
		a.update(func(op *Operation) { op.Ports = checked })
		if len(Stale(checked)) == 0 || time.Since(start)+every > within {
			return checked, n
		}
		time.Sleep(every)
	}
}

// checkTimes gives the pace and the length of the check after a reload.
func (a *Agent) checkTimes() (every, within time.Duration) {
	every, within = checkEvery, checkFor
	if a.checkPace > 0 {
		every = a.checkPace
	}
	if a.checkSpan > 0 {
		within = a.checkSpan
	}
	return every, within
}

// step sets the step under way.
func (a *Agent) step(name string) { a.update(func(op *Operation) { op.Step = name }) }

// update changes the operation under way, under opMu.
func (a *Agent) update(f func(*Operation)) {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	if a.op != nil {
		f(a.op)
	}
}

// lastOperation is a copy of the last operation, or nil.
func (a *Agent) lastOperation() *Operation {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	if a.op == nil {
		return nil
	}
	op := *a.op
	op.Names, op.Ports = slices.Clone(op.Names), slices.Clone(op.Ports)
	if op.Rollback != nil {
		r := *op.Rollback
		op.Rollback = &r
	}
	return &op
}

// servedText: what each port served, for the line.
func servedText(served []Served) string {
	var parts []string
	for _, s := range served {
		if s.Answered() {
			parts = append(parts, fmt.Sprintf("%d %s", s.Port, s.Fingerprint))
		} else {
			parts = append(parts, fmt.Sprintf("%d without a certificate (%s)", s.Port, s.Error))
		}
	}
	return strings.Join(parts, "; ")
}

// checkedText: each port after the gesture, for the line.
func checkedText(checked []Checked) string {
	var parts []string
	for _, c := range checked {
		switch {
		case c.Skipped:
			parts = append(parts, fmt.Sprintf("%d skipped", c.Port))
		case c.OK:
			parts = append(parts, fmt.Sprintf("%d ok", c.Port))
		case c.Answered():
			parts = append(parts, fmt.Sprintf("%d serves %s", c.Port, c.Fingerprint))
		default:
			parts = append(parts, fmt.Sprintf("%d without a certificate (%s)", c.Port, c.Error))
		}
	}
	return strings.Join(parts, "; ")
}

// stepsText: the commands of a gesture and their codes.
func stepsText(steps []acmegestes.Step) string {
	var parts []string
	for _, s := range steps {
		parts = append(parts, fmt.Sprintf("%s: %d", s.Command, s.Code))
	}
	return strings.Join(parts, "; ")
}

// rollbackText: what a failed deployment put back.
func rollbackText(r *acmegestes.Rollback) string {
	switch {
	case r == nil:
		return ""
	case r.To == acmegestes.RollbackSelf && r.OK:
		return "restored: the self-signed one"
	case r.To == acmegestes.RollbackSelf:
		return "the return to the self-signed one failed"
	case r.OK:
		return "restored: the set that was in service"
	}
	return "the return to the set that was in service failed"
}

func portList(ports []int) string {
	var parts []string
	for _, p := range ports {
		parts = append(parts, strconv.Itoa(p))
	}
	return strings.Join(parts, ", ")
}
