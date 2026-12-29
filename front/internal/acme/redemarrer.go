// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

// The restart of LDAP and mailboxd (docs/admin/certificats.md, § 6.10 and § 6.11): the timer of
// the window, and "Maintenant", POST /redemarrer. Both go the one way: the ports of AfterRestart
// read before, the gesture restart, then the check, each step after the line of the one before.
// After a gesture that went to its end, the check reads the ports again while one of them gives no
// certificate: mailboxd listens some seconds after `zmmailboxdctl status` says it runs (V3).
// The restart a deployment left waiting is cleared once the gesture went to its end and no port
// counted serves anything but the certificate expected. It is cleared too when a port answers with
// another certificate: a new restart would not change what it serves. Otherwise, after a gesture
// that failed or a port that still gives no certificate, the next window takes it again, and the
// guard of the expiry still watches it.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

// The action of a restart, and its steps besides those of an order.
const (
	ActionRestart = "certificate.restart"

	StepRestart = "restart"
	StepAlert   = "alert"
)

// ReasonExpiry: the code of the alert of a window missed near the expiry of the old certificate.
const ReasonExpiry = "expiry"

// tickEvery: the timer reads the state each minute. A change of the window counts at the next.
const tickEvery = time.Minute

// restartFor: after a restart, the ports are read every checkEvery while one of them gives no
// certificate, a new reading starting at most restartFor after the first (§ 6.11). V3 saw mailboxd
// back 40 s after the start of its restart. TestRestartStopBound holds the gesture, restartFor and
// a last reading to what the agent's unit waits for at its stop.
const restartFor = 180 * time.Second

// portLDAP: the port the restart is for first (V4).
const portLDAP = 389

// fingerprintHex: a SHA-256 in lowercase hexadecimal, as the gestures give it.
var fingerprintHex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// restart is one restart under way. The goroutine that runs it alone reads and writes it.
type restart struct {
	q     *request
	start time.Time
	// waiting: a restart waited for the window when this one began.
	waiting bool
	// cert is the fingerprint expected after the gesture: the one the waiting restart holds, or
	// else what 443 served before it.
	cert string
	// tried: the gesture left, or the gestures answered it; false when it never left.
	tried bool
	// detail is for the fin line.
	detail string
}

// Watch starts the timer of the window: it reads the state at once, then each minute, until ctx
// ends. It counts among the orders in the background: Wait returns once it has stopped, after the
// restart it may be running.
func (a *Agent) Watch(ctx context.Context) {
	a.orders.Add(1)
	go func() {
		defer a.orders.Done()
		t := time.NewTicker(a.every())
		defer t.Stop()
		for {
			a.wake(ctx)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

// wake is one turn of the timer: the passage of the state from version 1 while it lasts
// (passage.go), then the restart that waits for the window, then the automatic renewal and the
// look at the drift (automatique.go). Each takes the lock apart, and passes its turn when another
// action holds it.
func (a *Agent) wake(ctx context.Context) {
	for _, turn := range []func(context.Context){a.passageTurn, a.restartTurn, a.renewTurn} {
		if a.stopped.Load() || ctx.Err() != nil {
			return
		}
		turn(ctx)
	}
}

// restartTurn is the restart's part of a turn. When another action holds the lock, it passes:
// nothing is marked, and the next turn tries again within the same window.
func (a *Agent) restartTurn(ctx context.Context) {
	// Without a restart waiting, the lock is not taken: the console is not turned away each minute.
	if st, err := a.Store.Load(); err == nil && st.Restart == nil {
		a.said = nil
		return
	}
	if !a.act.TryLock() {
		return
	}
	defer a.act.Unlock()
	st, err := a.Store.Load()
	if err != nil {
		a.alert(ReasonState, ReasonState, "The restart timer does not read the state: "+err.Error())
		return
	}
	p := st.Restart
	if p == nil {
		a.said = nil
		return
	}
	before := *p
	now := a.clock()
	due, start, missed := p.Step(st.Window, now)
	if missed == "" && due == DueNot {
		a.said = nil
		return
	}
	// The alert first: when its line does not write, nothing is marked, and it is said after.
	if missed != "" && !a.alert(missed, ReasonExpiry, missed) {
		return
	}
	// Marked and written before the gesture: a fault in the middle does not run it twice. When the
	// state does not write, nothing runs.
	p.Mark(due, start)
	if err := a.Store.Save(st); err != nil {
		a.alert(ReasonState, ReasonState, "The restart timer does not write the state: nothing is started: "+err.Error())
		return
	}
	a.said = nil
	if due == DueNot {
		return
	}

	rs := &restart{q: &request{id: newEventID(), alone: true}, start: time.Now(), waiting: true, cert: p.Cert}
	asked := rs.q.event(ActionRestart, StepAsked)
	asked.Detail = fmt.Sprintf("in the window of %s; the certificate LDAP and mailboxd still serve ends on %s",
		day(start), day(p.Expires.In(now.Location())))
	if due == DueForced {
		asked.Detail = fmt.Sprintf("outside the window, decision taken alone (§ 7): the certificate LDAP and mailboxd "+
			"still serve ends on %s, in less than 24 h", day(p.Expires.In(now.Location())))
	}
	if a.Trace(asked) != nil {
		_ = a.unmark(before)
		return
	}
	a.begun(rs)
	ie := a.restartSteps(ctx, rs)
	if !rs.tried {
		rs.detail = "the gesture did not leave: the attempt is not counted"
		if err := a.unmark(before); err != nil {
			rs.detail = "the gesture did not leave, and the state is not written: the attempt stays counted: " + err.Error()
		}
	}
	a.restartEnd(rs, ie)
}

// unmark gives back the try a turn marked, when the gesture did not leave: the agent is stopping,
// and the window or the guard keeps its try.
func (a *Agent) unmark(was Restart) error {
	st, err := a.Store.Load()
	if err != nil || st.Restart == nil {
		return err
	}
	st.Restart.Tried, st.Restart.Forced = was.Tried, was.Forced
	return a.Store.Save(st)
}

// alert writes an alert of the restart's timer, once while it lasts: an alert of the same key is
// not written again before a turn that reads and writes the state cleanly. It is false when the
// line does not write: the agent is stopping.
func (a *Agent) alert(key, code, text string) bool {
	return a.alertIn(&a.said, ActionRestart, key, code, text)
}

// alertIn writes an alert of the timer under action, once while it lasts by its key in said.
func (a *Agent) alertIn(said *map[string]bool, action, key, code, text string) bool {
	if (*said)[key] {
		return true
	}
	e := Event{Command: newEventID(), Action: action, Step: StepAlert, Result: ResultError, Code: code, Detail: text}
	if a.Trace(e) != nil {
		return false
	}
	if *said == nil {
		*said = map[string]bool{}
	}
	(*said)[key] = true
	return true
}

// restartNow: POST /redemarrer, "Maintenant", with {}. It runs whether a restart waits or not, and
// marks neither the try of the window nor that of the guard. It answers 202 at once, as "Obtenir".
func (a *Agent) restartNow(w http.ResponseWriter, r *http.Request) {
	q, ok := a.begin(w, r, ActionRestart, ActRights)
	if !ok {
		return
	}
	if err := readRequest(w, r, &struct{}{}); err != nil {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", err)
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

	rs := &restart{q: q, start: time.Now()}
	asked := q.event(ActionRestart, StepAsked)
	asked.Detail = "\"Now\", at the console's request"
	if a.Trace(asked) != nil {
		refuse(w, http.StatusServiceUnavailable, ReasonJournal, "", errNothingDone)
		return
	}
	st, err := a.Store.Load()
	if err != nil {
		ie := failed(http.StatusInternalServerError, ReasonState, err)
		done := q.event(ActionRestart, StepDone)
		done.DurationMS = time.Since(rs.start).Milliseconds()
		done.result(ie)
		if a.Trace(done) != nil {
			refuse(w, http.StatusServiceUnavailable, ReasonJournal, "", errNothingDone)
			return
		}
		refuse(w, ie.status, ie.reason, "", ie.err)
		return
	}
	if p := st.Restart; p != nil {
		rs.waiting, rs.cert = true, p.Cert
	}
	a.begun(rs)
	ctx := a.Base
	if ctx == nil {
		ctx = context.Background()
	}
	a.orders.Add(1)
	handed = true
	accepted := a.lastOperation() // before the order runs on: the answer says it as it was accepted
	go func() {
		defer a.orders.Done()
		defer a.act.Unlock()
		a.restartEnd(rs, a.restartSteps(ctx, rs))
	}()
	writeJSON(w, http.StatusAccepted, accepted)
}

// begun makes rs the operation GET /etat follows.
func (a *Agent) begun(rs *restart) {
	a.opMu.Lock()
	a.op = &Operation{Command: rs.q.id, Action: ActionRestart, Started: rs.start.UTC(), Step: StepBefore, Cert: rs.cert}
	a.opMu.Unlock()
}

// restartEnd writes the fin line of rs and ends its operation.
func (a *Agent) restartEnd(rs *restart, ie *issueError) {
	done := rs.q.event(ActionRestart, StepDone)
	done.Cert, done.Detail = rs.cert, rs.detail
	a.finish(done, rs.start, ie)
}

// restartSteps reads the ports, sends redemarrer, checks the ports, and clears the restart that
// waited when nothing is left to try again.
func (a *Agent) restartSteps(ctx context.Context, rs *restart) *issueError {
	o := &order{a: a, q: rs.q, action: ActionRestart}
	// line writes a step's line; it is errUnwritten when it cannot.
	line := func(step string, start time.Time, detail string, ie *issueError) *issueError {
		var err error
		if ie != nil {
			err = ie
		}
		if o.line(step, start, nil, rs.cert, detail, err) != nil {
			return errUnwritten
		}
		return ie
	}

	start := time.Now()
	ports, localErr := a.restartProber()
	before := ports.Probe(ctx, AfterRestart)
	detail := servedText(before)
	if rs.cert == "" {
		// No certificate known: what the proxy serves, reloaded at each deployment.
		if s := ports.Probe(ctx, []Port{{443, Direct}})[0]; s.Answered() {
			rs.cert = s.Fingerprint
			detail += "; expected: what 443 serves"
		} else {
			detail += fmt.Sprintf("; 443 serves no certificate (%s): nothing will be compared", s.Error)
		}
	}
	if localErr != nil {
		detail += "; the machine's addresses cannot be read, LDAP is not read: " + localErr.Error()
	}
	a.update(func(op *Operation) { op.Cert = rs.cert })
	if ie := line(StepBefore, start, detail, nil); ie != nil {
		return ie
	}

	a.step(StepRestart)
	start = time.Now()
	resp, err := a.Gestures.Do(ctx, acmegestes.Request{Gesture: acmegestes.GestureRestart})
	var notSent *NotSent
	rs.tried = !errors.As(err, &notSent)
	var gestErr *issueError
	if err != nil {
		if d := daemonsText(resp.Daemons); d != "" {
			err = fmt.Errorf("%w; %s", err, d)
		}
		gestErr = failed(http.StatusBadGateway, ReasonGestures, err)
	}
	if ie := line(StepRestart, start, stepsText(resp.Steps), gestErr); ie == errUnwritten || !rs.tried {
		return ie
	}
	// The gesture left: the check and the fin line go to their end, even when the agent stops.
	ctx = context.WithoutCancel(ctx)

	a.step(StepCheck)
	start = time.Now()
	checked, reads := a.restartCheck(ctx, ports, rs.cert, before, start, gestErr == nil)
	stale := Stale(checked)
	// Ports that answer with another certificate keep it after a new restart: they do not keep the
	// restart waiting.
	others := otherCertificate(checked)
	// LDAP not read, before as after: no address of the machine, or no certificate given. Trying
	// again would cut mailboxd again without reading LDAP better: it does not keep the restart.
	ldapUnread := slices.ContainsFunc(checked, func(c Checked) bool { return c.Port == portLDAP && c.Skipped && !c.OK })
	var problems []string
	switch {
	case rs.cert == "":
		problems = append(problems, "nothing is compared: 443 served no certificate before the restart")
	case len(stale) > 0:
		problems = append(problems, fmt.Sprintf("ports %s do not serve the expected certificate", portList(stale)))
	}
	if ldapUnread {
		problems = append(problems, "LDAP is not checked: 389 gave no certificate before the restart")
	}
	var checkErr *issueError
	if len(problems) > 0 {
		checkErr = failed(http.StatusBadGateway, ReasonCheck, errors.New(strings.Join(problems, "; ")))
	}
	readText := checkedText(checked)
	if reads > 1 {
		readText += fmt.Sprintf("; ports read %d times", reads)
	}
	if ie := line(StepCheck, start, readText, checkErr); ie == errUnwritten {
		return ie
	}

	ie := gestErr
	if ie == nil {
		ie = checkErr
	}
	switch {
	case !rs.waiting:
		if ie == nil {
			rs.detail = "LDAP and mailboxd serve the expected certificate"
		}
		return ie
	case gestErr != nil || rs.cert == "" || len(stale) > 0 && len(others) == 0:
		rs.detail = "the restart stays pending: the next window takes it up"
		return ie
	}
	st, err := a.Store.Load()
	if err == nil {
		st.Restart = nil
		err = a.Store.Save(st)
	}
	if err != nil {
		return failed(http.StatusInternalServerError, ReasonState, fmt.Errorf("the restart is done, but the state is not "+
			"written: it stays pending, and the next window will do it again: %w", err))
	}
	switch {
	case len(others) > 0:
		rs.detail = fmt.Sprintf("the pending restart is cleared: ports %s serve another certificate than the "+
			"deployed one, and a new restart would change nothing", portList(others))
	case ie != nil:
		rs.detail = "the pending restart is cleared: a new attempt would cut mailboxd without reading LDAP better"
	default:
		rs.detail = "LDAP and mailboxd serve the expected certificate; the pending restart is cleared"
	}
	return ie
}

// restartCheck reads the ports of the restart against fp. After a gesture that went to its end
// (again), it reads them again every every while a port counted gives no certificate, a new reading
// starting at most within after start; the comparison is that of the last reading, and none starts
// after within. A gesture that failed has one reading: mailboxd may not run. It gives the last
// reading, and how many there were.
func (a *Agent) restartCheck(ctx context.Context, ports *Prober, fp string, before []Served, start time.Time, again bool) ([]Checked, int) {
	every, within := a.restartTimes()
	for n := 1; ; n++ {
		checked := ports.Check(ctx, AfterRestart, fp, before)
		a.update(func(op *Operation) { op.Ports = checked })
		if !again || len(unanswered(checked)) == 0 || time.Since(start)+every > within {
			return checked, n
		}
		time.Sleep(every)
	}
}

// restartTimes gives the pace and the length of the check after a restart.
func (a *Agent) restartTimes() (every, within time.Duration) {
	every, within = checkEvery, restartFor
	if a.checkPace > 0 {
		every = a.checkPace
	}
	if a.checkSpan > 0 {
		within = a.checkSpan
	}
	return every, within
}

// unanswered: the ports counted that gave no certificate.
func unanswered(checked []Checked) []int {
	var out []int
	for _, c := range checked {
		if !c.Skipped && !c.Answered() {
			out = append(out, c.Port)
		}
	}
	return out
}

// otherCertificate: the ports counted that serve another certificate than the one wanted.
func otherCertificate(checked []Checked) []int {
	var out []int
	for _, c := range checked {
		if !c.Skipped && c.Answered() && !c.OK {
			out = append(out, c.Port)
		}
	}
	return out
}

// daemonsText: the state of each daemon after a restart that stopped.
func daemonsText(daemons []acmegestes.Daemon) string {
	var parts []string
	for _, d := range daemons {
		state := "not running"
		if d.Running {
			state = "running"
		}
		parts = append(parts, d.Name+" "+state)
	}
	return strings.Join(parts, "; ")
}

// restartProber is a copy of the agent's Prober, with the machine's addresses where LDAP is tried.
// They are read at each restart, not once at the start: the night of the restart may come days
// after it, and an address may have changed. When they cannot be read, LDAP is not dialled.
func (a *Agent) restartProber() (*Prober, error) {
	ports := *a.Ports
	addrs, err := a.localAddrs()
	ports.Local = addrs
	if err != nil {
		ports.Local = nil
	}
	return &ports, err
}

// clock is the timer's clock, in the server's local time.
func (a *Agent) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

func (a *Agent) every() time.Duration {
	if a.tick > 0 {
		return a.tick
	}
	return tickEvery
}

func (a *Agent) localAddrs() ([]netip.Addr, error) {
	if a.locals != nil {
		return a.locals()
	}
	return LocalAddrs()
}
