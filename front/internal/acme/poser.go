// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

// The self-signed certificate, the withdrawal and the reload (docs/admin/certificats.md, § 6.7,
// § 6.8 and § 6.9). Only the body is refused before the answer: each answers 202 with the
// operation, and runs in the background under the lock of the actions, as "Obtenir". The state of
// the gestures comes first, then the ports, the gesture, what is left to the window, the reload and
// the check; the reload checks before it leaves anything to the window.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

// The actions, and the steps of their gestures.
const (
	ActionSelf     = "certificate.self_signed"
	ActionWithdraw = "certificate.acme.withdraw"
	ActionReload   = "certificate.reload"

	StepSelf     = "self-signed"
	StepWithdraw = "withdrawal"
)

// ReasonPrevious: the fingerprint is not a previous set the gestures keep.
const ReasonPrevious = "previous"

// Where a withdrawal goes (§ 6.7).
const (
	ToPrevious = "previous"
	ToSelf     = "self-signed"
)

// The life of a self-signed certificate, in days, as the gesture self-signed bounds it.
const (
	selfDays    = 365
	maxSelfDays = 3650
)

// selfBody is the body of POST /autosigne.
type selfBody struct {
	Names   []string `json:"names" former:"noms"`
	Days    int      `json:"days" former:"jours"`
	KeyBits int      `json:"key_bits" former:"taille"`
}

// withdrawBody is the body of POST /retirer: to the previous set of that fingerprint, or to a
// self-signed certificate of the names deployed.
type withdrawBody struct {
	To          string `json:"to" former:"vers" vocab:"to"`
	Fingerprint string `json:"fingerprint" former:"empreinte"`
	Days        int    `json:"days" former:"jours"`
	KeyBits     int    `json:"key_bits" former:"taille"`
}

// put is one of these actions: what the request gave, then what the steps found.
type put struct {
	q      *request
	action string
	start  time.Time
	// names: those of a self-signed certificate, once known.
	names []string
	days  int
	bits  int
	// to and fp: where a withdrawal goes, and the previous set it puts back.
	to, fp string
	// cert and detail are for the fin line.
	cert, detail string
}

// gesture: the step and the gesture of an action that puts a certificate in service.
func (p *put) gesture() (string, acmegestes.Request) {
	if p.action == ActionWithdraw && p.to == ToPrevious {
		return StepWithdraw, acmegestes.Request{Gesture: acmegestes.GestureRevert, Fingerprint: p.fp}
	}
	step := StepSelf
	if p.action == ActionWithdraw {
		step = StepWithdraw
	}
	return step, acmegestes.Request{Gesture: acmegestes.GestureSelf, Names: p.names, Days: p.days, KeyBits: p.bits}
}

// selfSigned: POST /autosigne.
func (a *Agent) selfSigned(w http.ResponseWriter, r *http.Request) {
	q, ok := a.begin(w, r, ActionSelf, ActRights)
	if !ok {
		return
	}
	var req selfBody
	if err := readRequest(w, r, &req); err != nil {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", err)
		return
	}
	names, err := selfNames(a.Rights.Server, req.Names)
	if err != nil {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", err)
		return
	}
	days, bits, err := selfSize(req.Days, req.KeyBits)
	if err != nil {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", err)
		return
	}
	a.launch(w, &put{q: q, action: ActionSelf, names: names, days: days, bits: bits},
		fmt.Sprintf("%d names; %d days; key of %d bits", len(names), days, bits))
}

// withdraw: POST /retirer.
func (a *Agent) withdraw(w http.ResponseWriter, r *http.Request) {
	q, ok := a.begin(w, r, ActionWithdraw, ActRights)
	if !ok {
		return
	}
	var req withdrawBody
	if err := readRequest(w, r, &req); err != nil {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", err)
		return
	}
	p := &put{q: q, action: ActionWithdraw, to: req.To}
	var detail string
	switch req.To {
	case ToPrevious:
		if !fingerprintHex.MatchString(req.Fingerprint) || req.Days != 0 || req.KeyBits != 0 {
			refuse(w, http.StatusBadRequest, ReasonRequest, "", errors.New("to the previous one: its fingerprint, 64 lowercase "+
				"hexadecimal digits, and neither a duration nor a key size"))
			return
		}
		p.fp = req.Fingerprint
		detail = "to the previous one " + p.fp
	case ToSelf:
		days, bits, err := selfSize(req.Days, req.KeyBits)
		if err == nil && req.Fingerprint != "" {
			err = errors.New("to a self-signed one: no fingerprint")
		}
		if err != nil {
			refuse(w, http.StatusBadRequest, ReasonRequest, "", err)
			return
		}
		p.days, p.bits = days, bits
		detail = fmt.Sprintf("to a self-signed one with the deployed one's names; %d days; key of %d bits", days, bits)
	default:
		refuse(w, http.StatusBadRequest, ReasonRequest, "", fmt.Errorf("to %.40q: %s or %s", req.To, ToPrevious, ToSelf))
		return
	}
	a.launch(w, p, detail)
}

// reload: POST /recharger.
func (a *Agent) reload(w http.ResponseWriter, r *http.Request) {
	q, ok := a.begin(w, r, ActionReload, ActRights)
	if !ok {
		return
	}
	if err := readRequest(w, r, &struct{}{}); err != nil {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", err)
		return
	}
	a.launch(w, &put{q: q, action: ActionReload}, "the proxy and the MTA, on the deployed certificate")
}

// selfNames: the server's name first, then the others asked, without case. CheckNames refuses a
// name given twice.
func selfNames(server string, asked []string) ([]string, error) {
	names := []string{strings.ToLower(server)}
	for _, n := range asked {
		n = strings.ToLower(n)
		if n == names[0] {
			continue
		}
		names = append(names, n)
	}
	if err := acmegestes.CheckNames(names); err != nil {
		return nil, err
	}
	return names, nil
}

// selfSize: the life and the key size of a self-signed certificate, 0 being the defaults.
func selfSize(days, bits int) (int, int, error) {
	if days == 0 {
		days = selfDays
	}
	if days < 1 || days > maxSelfDays {
		return 0, 0, fmt.Errorf("duration of %d days: from 1 to %d", days, maxSelfDays)
	}
	bits, err := acmegestes.KeyBits(bits)
	if err != nil {
		return 0, 0, err
	}
	return days, bits, nil
}

// launch takes the lock, writes the demande line, and runs p in the background, which gives the
// lock back.
func (a *Agent) launch(w http.ResponseWriter, p *put, detail string) {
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
	p.start = time.Now()
	asked := p.q.event(p.action, StepAsked)
	asked.Names, asked.Detail = p.names, detail
	if a.Trace(asked) != nil {
		refuse(w, http.StatusServiceUnavailable, ReasonJournal, "", errNothingDone)
		return
	}
	a.opMu.Lock()
	a.op = &Operation{Command: p.q.id, Action: p.action, Names: p.names, Started: p.start.UTC(), Step: StepState}
	a.opMu.Unlock()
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
		ie := a.putSteps(ctx, p)
		done := p.q.event(p.action, StepDone)
		done.Names, done.Cert, done.Detail = p.names, p.cert, p.detail
		a.finish(done, p.start, ie)
	}()
	writeJSON(w, http.StatusAccepted, accepted)
}

// putSteps are the steps of p. Each waits for the line of the one before.
func (a *Agent) putSteps(ctx context.Context, p *put) *issueError {
	o := &order{a: a, q: p.q, action: p.action}
	line := func(step string, start time.Time, cert, detail string, ie *issueError) *issueError {
		var err error
		if ie != nil {
			err = ie
		}
		if o.line(step, start, p.names, cert, detail, err) != nil {
			return errUnwritten
		}
		return ie
	}

	start := time.Now()
	resp, ie := a.gesture(ctx, acmegestes.GestureState)
	if ie == nil && resp.State == nil {
		ie = failed(http.StatusBadGateway, ReasonGestures, errors.New("the state gesture returned nothing"))
	}
	cert, detail := "", ""
	var deployed *acmegestes.CertInfo
	var fallback time.Time
	if ie == nil {
		cert, detail = stateText(resp.State)
		deployed = resp.State.Deployed
		fallback, ie = p.choose(resp.State, a.Rights.Server, start)
	}
	if ie := line(StepState, start, cert, detail, ie); ie != nil {
		return ie
	}
	a.update(func(op *Operation) { op.Names = p.names })
	var servedUntil time.Time
	if deployed != nil {
		servedUntil = deployed.NotAfter
	}

	a.step(StepBefore)
	start = time.Now()
	before := a.Ports.Probe(ctx, AfterReload)
	if ie := line(StepBefore, start, "", servedText(before), nil); ie != nil {
		return ie
	}

	if p.action == ActionReload {
		p.cert = deployed.Fingerprint
		a.update(func(op *Operation) { op.Cert = p.cert })
		// A reload is short and cuts nothing: begun, it goes to its end, with the check and what is
		// left to the window, even when the agent stops.
		ctx = context.WithoutCancel(ctx)
		ie := a.reloadCheck(ctx, line, p.cert, before)
		if ie == errUnwritten {
			return ie
		}
		// What LDAP and mailboxd serve does not hang on the reload: it is read even after a reload
		// that failed, and what they still serve is left to the window all the same.
		left, pie := a.reloadPending(ctx, p, line, fallback)
		if ie == nil || pie == errUnwritten {
			ie = pie
		}
		if ie == nil {
			p.detail = "reloaded and served on the reload's ports; " + left
		}
		return ie
	}

	step, req := p.gesture()
	a.step(step)
	start = time.Now()
	resp, err := a.Gestures.Do(ctx, req)
	a.update(func(op *Operation) { op.Previous, op.Rollback = resp.Previous, resp.Rollback })
	ie, detail = nil, ""
	switch {
	case err != nil:
		if back := rollbackText(resp.Rollback); back != "" {
			err = fmt.Errorf("%w; %s", err, back)
		}
		ie = failed(http.StatusBadGateway, ReasonGestures, err)
	case !fingerprintHex.MatchString(resp.Fingerprint):
		ie = failed(http.StatusBadGateway, ReasonGestures, fmt.Errorf("the %s gesture did not return the fingerprint of the certificate "+
			"it put in service: nothing is reloaded, \"Reload\" will do it", req.Gesture))
	case req.Gesture == acmegestes.GestureRevert && resp.Fingerprint != p.fp:
		ie = failed(http.StatusBadGateway, ReasonGestures, fmt.Errorf("the revert gesture says it put back %.64q, not the "+
			"chosen previous one", resp.Fingerprint))
	case req.Gesture == acmegestes.GestureRevert && resp.Previous != "":
		detail = "the previous one is back in service; the set it replaces is kept as the previous one: " + resp.Previous
	case req.Gesture == acmegestes.GestureRevert:
		detail = "the previous one is back in service; no set in service to keep as the previous one"
	case resp.Previous != "":
		detail = "deployed; the set in service is kept as the previous one: " + resp.Previous
	default:
		detail = "deployed; no set in service to keep as the previous one"
	}
	// Another certificate serves: the agent's no longer renews (§ 6.7). The gesture's line says
	// when that does not write; the drift would stop the renewal all the same.
	var recErr *issueError
	if ie == nil {
		if done, err := a.withdrawn(time.Now()); err != nil {
			detail += "; the stop of the renewal of the agent's certificate is not written: " + err.Error()
			recErr = failed(http.StatusInternalServerError, ReasonState, fmt.Errorf("the certificate is in service, but the stop "+
				"of the renewal of the agent's one is not written: %w", err))
		} else if done != "" {
			detail += "; " + done
		}
	}
	if ie := line(step, start, resp.Fingerprint, detail, ie); ie != nil {
		return ie
	}
	p.cert = resp.Fingerprint
	a.update(func(op *Operation) { op.Cert = p.cert })
	// The gesture is sent: the reload and the check go to their end, even when the agent stops.
	ctx = context.WithoutCancel(ctx)

	a.step(StepPending)
	start = time.Now()
	detail, err = a.leave(p.cert, servedUntil, fallback, start)
	var stateErr *issueError
	if err != nil {
		stateErr = failed(http.StatusInternalServerError, ReasonState, fmt.Errorf("the pending restart of LDAP and mailboxd "+
			"is not written, and the window will not do it: they must be restarted by hand: %w", err))
	}
	if ie := line(StepPending, start, p.cert, detail, stateErr); ie == errUnwritten {
		return ie
	}
	if ie := a.reloadCheck(ctx, line, p.cert, before); ie != nil {
		return ie
	}
	switch {
	case recErr != nil && stateErr != nil:
		return failed(http.StatusInternalServerError, ReasonState, fmt.Errorf("%v; and %v", recErr.err, stateErr.err))
	case recErr != nil:
		return recErr
	case stateErr == nil:
		p.detail = "in service, reloaded and served on the reload's ports; LDAP and mailboxd wait for the window"
	}
	return stateErr
}

// choose reads what the state of the gestures decides for p: the certificate a reload expects, the
// previous set a withdrawal puts back, the names of a self-signed certificate that replaces the one
// deployed, the server's name first. It gives the end kept for the restart when the end of what
// LDAP and mailboxd serve is not known.
func (p *put) choose(st *acmegestes.State, server string, now time.Time) (time.Time, *issueError) {
	d := st.Deployed
	switch {
	case p.action == ActionReload:
		if d == nil {
			return time.Time{}, failed(http.StatusBadGateway, ReasonGestures, errors.New("the state gesture does not read the "+
				"deployed certificate: nothing is reloaded, since nothing would compare"))
		}
		return d.NotAfter, nil
	case p.action == ActionWithdraw && p.to == ToPrevious:
		i := slices.IndexFunc(st.Previous, func(c acmegestes.CertInfo) bool { return c.Fingerprint == p.fp })
		if i < 0 {
			return time.Time{}, failed(http.StatusConflict, ReasonPrevious, fmt.Errorf("%s is not a previous one that the "+
				"gestures keep: nothing is done", p.fp))
		}
		p.names = st.Previous[i].Names
		return st.Previous[i].NotAfter, nil
	case p.action == ActionWithdraw:
		names, ie := withdrawSelf(d, server)
		if ie != nil {
			return time.Time{}, ie
		}
		p.names = names
	}
	return now.AddDate(0, 0, p.days), nil
}

// withdrawSelf gives the names of the self-signed certificate that a withdrawal puts in place of
// d, the certificate deployed: its names, the server's first. GET /certificats shows them, and
// POST /retirer puts them, by this one rule.
func withdrawSelf(d *acmegestes.CertInfo, server string) ([]string, *issueError) {
	if d == nil || len(d.Names) == 0 || d.OtherNames > 0 {
		return nil, failed(http.StatusConflict, ReasonNames, errors.New("the state gesture does not give all the names of the "+
			"deployed certificate: the self-signed one would not have the same, nothing is done"))
	}
	names, err := selfNames(server, d.Names)
	if err != nil {
		return nil, failed(http.StatusConflict, ReasonNames, fmt.Errorf("the names of the deployed certificate do not go to "+
			"a self-signed one: %w; nothing is done", err))
	}
	return names, nil
}

// reloadPending reads the ports of the restart after a reload: when one serves another
// certificate, or LDAP cannot be read, the restart of LDAP and mailboxd is left to the window
// (§ 6.9). deployedEnd is the end kept when the end of what they serve is not known. It says what
// waits, for the fin line.
func (a *Agent) reloadPending(ctx context.Context, p *put, line lineFunc, deployedEnd time.Time) (string, *issueError) {
	a.step(StepPending)
	start := time.Now()
	ports, localErr := a.restartProber()
	served := ports.Probe(ctx, AfterRestart)
	var other []int
	var until time.Time
	ldapRead := false
	for _, s := range served {
		if !s.Answered() {
			continue
		}
		if s.Port == portLDAP {
			ldapRead = true
		}
		if s.Fingerprint != p.cert {
			other = append(other, s.Port)
			if until.IsZero() || s.NotAfter.Before(until) {
				until = s.NotAfter
			}
		}
	}
	detail := servedText(served)
	if localErr != nil {
		detail += "; the machine's addresses cannot be read: " + localErr.Error()
	}
	if len(other) == 0 && ldapRead {
		const none = "LDAP and mailboxd already serve this certificate: nothing waits for the window"
		return none, line(StepPending, start, p.cert, detail+"; "+none, nil)
	}
	if len(other) > 0 {
		detail += "; ports " + portList(other) + " serve another certificate"
	}
	if !ldapRead {
		detail += "; LDAP is not read: the restart is left to the window, for want of knowing what it serves"
	}
	left, err := a.leave(p.cert, until, deployedEnd, start)
	var ie *issueError
	if err != nil {
		ie = failed(http.StatusInternalServerError, ReasonState, fmt.Errorf("the pending restart of LDAP and mailboxd "+
			"is not written, and the window will not do it: they must be restarted by hand: %w", err))
	} else {
		detail += "; " + left
	}
	return "LDAP and mailboxd wait for the window", line(StepPending, start, p.cert, detail, ie)
}
