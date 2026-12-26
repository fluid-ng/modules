// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

// The record of the agent's certificate (docs/admin/certificats.md, § 6.5): what a renewal takes
// from the last one, the mode and who chose it, and when it is due. An order writes it once its
// certificate is deployed; PUT /mode changes the mode; a withdrawal or a self-signed certificate
// stops it (§ 6.7). There is one, the agent's last certificate's.

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"slices"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

// The modes of the agent's certificate.
const (
	ModeAuto   = "automatic"
	ModeManual = "manual"
)

// ActionMode: a change of mode, by an administrator (PUT /mode), or the agent's own when it takes
// over a certificate of the state of version 1 (§ 3.2).
const ActionMode = "certificate.acme.mode"

// The reasons of a refusal of the renewal.
const (
	// ReasonMode: the mode cannot be set (§ 6.5): no certificate of the agent; or, for automatic,
	// the certificate in service is not the agent's last, or it is withdrawn.
	ReasonMode = "mode"
	// ReasonDrift: 443 does not serve the agent's last certificate; the renewal is suspended.
	ReasonDrift = "drift"
)

const (
	// lookEvery and lookSpread: the drift is looked at every lookEvery, give or take lookSpread.
	lookEvery  = 12 * time.Hour
	lookSpread = time.Hour
	// passageFloor and passageCeil: when the state is taken over from version 1, a due date that
	// falls before passageFloor is drawn again between passageFloor and passageCeil after it, and
	// never past half of what is left of the certificate; never before passageFloor either.
	passageFloor = time.Hour
	passageCeil  = 24 * time.Hour
	// maxFailures bounds the failures counted in a record.
	maxFailures = 1 << 16
	// maxListed bounds the typed and the unchecked names of a record. The unchecked are not bound
	// by the MaxNames of a certificate: the controls propose an autodiscover and an autoconfig name for each domain of
	// Zimbra, whose list is read up to 64 Kio.
	maxListed = 1 << 14
)

// checkListed: names that are each a DNS name the agent orders, once, maxListed at most; none is
// fine.
func checkListed(names []string) error {
	if len(names) > maxListed {
		return fmt.Errorf("%d names, at most %d", len(names), maxListed)
	}
	seen := make(map[string]bool, len(names))
	for _, n := range names {
		if err := acmegestes.CheckNames([]string{n}); err != nil {
			return err
		}
		if seen[n] {
			return fmt.Errorf("\"%s\" is given twice", n)
		}
		seen[n] = true
	}
	return nil
}

// Renewal is the record of the agent's last certificate.
type Renewal struct {
	// Cert is its fingerprint; Env, KeyBits and Names, what its order asked.
	Cert    string   `json:"certificate" former:"certificat"`
	Env     string   `json:"environment" former:"environnement" vocab:"env"`
	KeyBits int      `json:"key_bits" former:"taille"`
	Names   []string `json:"names" former:"noms"`
	// Typed: the names the administrator typed at the controls, candidates again at each renewal.
	// Unchecked: the names proposed that the administrator left out, which stay out (§ 5.2).
	Typed     []string `json:"typed,omitempty" former:"saisis"`
	Unchecked []string `json:"unchecked,omitempty" former:"decoches"`
	// NotBefore and NotAfter: the life of the certificate.
	NotBefore time.Time `json:"not_before" former:"debut"`
	NotAfter  time.Time `json:"not_after" former:"fin"`
	// Mode, who chose it (none for the agent's own choice) and when.
	Mode   string    `json:"mode" vocab:"mode"`
	ModeBy *Admin    `json:"mode_by,omitempty" former:"mode_par"`
	ModeAt time.Time `json:"mode_at" former:"mode_le"`
	// Due: from when it is renewed. Look: the next look at the drift.
	Due  time.Time `json:"due" former:"echeance"`
	Look time.Time `json:"watch" former:"veille"`
	// Failures: the renewals failed since the last that went through; Retry, when the next leaves.
	Failures int       `json:"failures,omitempty" former:"echecs"`
	Retry    time.Time `json:"retry,omitzero" former:"reprise"`
	// Drift: 443 served another certificate; nothing is tried any more.
	Drift *Drift `json:"drift,omitempty" former:"derive"`
	// Withdrawn: a withdrawal or a self-signed certificate replaced it; nothing is tried any more.
	Withdrawn time.Time `json:"withdrawn,omitzero" former:"retire"`
	// TakenOver: the record was made when the state was taken over from version 1 (§ 3.2). Its
	// typed and unchecked names are then set at its first renewal, against the names proposed.
	TakenOver time.Time `json:"taken_over,omitzero" former:"repris"`
}

// Drift is what 443 served instead of the agent's certificate, and when it was read.
type Drift struct {
	At   time.Time `json:"at" former:"le"`
	Cert string    `json:"fingerprint" former:"empreinte"`
}

// check: a record the agent may act on.
func (r *Renewal) check() error {
	if !fingerprintHex.MatchString(r.Cert) {
		return fmt.Errorf("the fingerprint %.80q is not one", r.Cert)
	}
	if _, err := (Directories{}).URL(r.Env); err != nil {
		return err
	}
	if r.Mode != ModeAuto && r.Mode != ModeManual {
		return fmt.Errorf("the mode %.40q is not one", r.Mode)
	}
	if bits, err := acmegestes.KeyBits(r.KeyBits); err != nil || bits != r.KeyBits {
		return fmt.Errorf("key size %d", r.KeyBits)
	}
	if err := acmegestes.CheckNames(r.Names); err != nil {
		return err
	}
	for _, names := range [][]string{r.Typed, r.Unchecked} {
		if err := checkListed(names); err != nil {
			return err
		}
	}
	switch {
	case r.NotBefore.IsZero() || !r.NotAfter.After(r.NotBefore):
		return errors.New("a certificate without a start, or that ends before it begins")
	case r.ModeAt.IsZero() || r.Due.IsZero() || r.Look.IsZero():
		return errors.New("without the mode's date, the deadline or the watch")
	case r.ModeBy != nil && (r.ModeBy.Name == "" || r.ModeBy.ID == ""):
		return errors.New("an administrator without a name or an id")
	case r.Failures < 0 || r.Failures > maxFailures:
		return fmt.Errorf("%d failures", r.Failures)
	case r.Failures > 0 && r.Retry.IsZero():
		return errors.New("failures without a retry")
	case r.Drift != nil && (r.Drift.At.IsZero() || !fingerprintHex.MatchString(r.Drift.Cert)):
		return errors.New("a drift without its date or without the fingerprint read")
	}
	return nil
}

// draw gives a duration between 0 and n, both included. The spread is a spread of load, not a
// secret: math/rand/v2 serves.
func (a *Agent) draw(n time.Duration) time.Duration {
	if n <= 0 {
		return 0
	}
	if a.rnd != nil {
		return min(max(a.rnd(n), 0), n)
	}
	return time.Duration(rand.Int64N(int64(n) + 1))
}

// dueOf: at two thirds of the life of the certificate, plus a delay drawn between 0 and a sixtieth
// of it. For 90 days, between 60 days and 61 and a half.
func (a *Agent) dueOf(notBefore, notAfter time.Time) time.Time {
	life := notAfter.Sub(notBefore)
	return notBefore.Add(life/3*2 + a.draw(life/60)).UTC()
}

// passageDue: when the state is taken over from version 1 at now, a due date that falls less than
// passageFloor after now is drawn again, between passageFloor and passageCeil after now, and never
// past half of what is left of the certificate; when that half is under passageFloor, or the
// certificate has ended, it is now plus passageFloor. The update then starts no order while it is
// under way. It is true when the date was drawn again.
func (a *Agent) passageDue(due, notAfter, now time.Time) (time.Time, bool) {
	floor := now.Add(passageFloor)
	if !due.Before(floor) {
		return due, false
	}
	upper := min(passageCeil, notAfter.Sub(now)/2)
	if upper <= passageFloor {
		return floor.UTC(), true
	}
	return floor.Add(a.draw(upper - passageFloor)).UTC(), true
}

// nextLook: the next look at the drift, lookEvery after now, give or take lookSpread.
func (a *Agent) nextLook(now time.Time) time.Time {
	return now.Add(lookEvery - lookSpread + a.draw(2*lookSpread)).UTC()
}

// dueText: what the page and the lines say of the due date, by mode.
func dueText(r *Renewal) string {
	if r.Mode == ModeAuto {
		return "renewal planned on " + day(r.Due.Local())
	}
	return "by hand: to renew from " + day(r.Due.Local())
}

// keep writes the record of the certificate an order deployed, and the state in version 2: the
// order takes the state over itself (§ 3.2).
func (a *Agent) keep(rn *run, cert *issued, now time.Time) (*Renewal, error) {
	st, err := a.Store.Load()
	if err != nil {
		return nil, err
	}
	r := &Renewal{
		Cert: cert.Fingerprint, Env: rn.env, KeyBits: rn.keyBits, Names: slices.Clone(rn.names),
		Typed: slices.Clone(rn.typed), Unchecked: slices.Clone(rn.unchecked),
		NotBefore: cert.Cert.NotBefore.UTC(), NotAfter: cert.Cert.NotAfter.UTC(),
		Mode: rn.mode, ModeBy: rn.modeBy, ModeAt: rn.modeAt.UTC(),
		Due: a.dueOf(cert.Cert.NotBefore, cert.Cert.NotAfter), Look: a.nextLook(now),
	}
	st.Version, st.Renewal = stateVersion, r
	if err := a.Store.Save(st); err != nil {
		return nil, err
	}
	return r, nil
}

// unchecked: the names proposed that were not chosen.
func unchecked(proposed, chosen []string) []string {
	var out []string
	for _, n := range proposed {
		if !slices.Contains(chosen, n) {
			out = append(out, n)
		}
	}
	return out
}

// modeBody is the body of PUT /mode.
type modeBody struct {
	Mode string `json:"mode" vocab:"mode"`
}

// setMode: PUT /mode, {"mode": "automatique"} or {"mode": "manuel"}. To the hand is always taken
// once there is a record: it stops the agent. Automatic is taken only on the agent's last
// certificate in service, neither drifted nor withdrawn. The asked line comes before the state is
// touched, the done line after.
func (a *Agent) setMode(w http.ResponseWriter, r *http.Request) {
	q, ok := a.begin(w, r, ActionMode, ActRights)
	if !ok {
		return
	}
	var want modeBody
	if err := readRequest(w, r, &want); err != nil {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", err)
		return
	}
	if want.Mode != ModeAuto && want.Mode != ModeManual {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", fmt.Errorf("the mode %.40q: automatic or manual", want.Mode))
		return
	}
	if !a.act.TryLock() {
		refuse(w, http.StatusConflict, ReasonBusy, "", errBusy)
		return
	}
	defer a.act.Unlock()

	start := time.Now()
	asked := q.event(ActionMode, StepAsked)
	asked.Detail = "requested mode: " + want.Mode
	if a.Trace(asked) != nil {
		refuse(w, http.StatusServiceUnavailable, ReasonJournal, "", errNothingDone)
		return
	}
	done := q.event(ActionMode, StepDone)
	st, ie := a.changeMode(&done, q.admin, want.Mode, a.clock())
	done.DurationMS = time.Since(start).Milliseconds()
	if ie != nil {
		done.result(ie)
	} else {
		done.Result = ResultOK
	}
	if a.Trace(done) != nil {
		refuse(w, http.StatusServiceUnavailable, ReasonJournal, "", errDoneUntraced)
		return
	}
	if ie != nil {
		refuse(w, ie.status, ie.reason, "", ie.err)
		return
	}
	writeJSON(w, http.StatusOK, stateAnswer{Window: st.Window, Restart: st.Restart, Renewal: st.Renewal})
}

// changeMode sets the mode of the record for admin, and tells it in done.
func (a *Agent) changeMode(done *Event, admin Admin, mode string, now time.Time) (State, *issueError) {
	st, err := a.Store.Load()
	if err != nil {
		return State{}, failed(http.StatusInternalServerError, ReasonState, err)
	}
	r := st.Renewal
	switch {
	case r == nil:
		return State{}, failed(http.StatusConflict, ReasonMode, errors.New("no certificate of the agent is recorded: "+
			"the mode is chosen when ordering"))
	case mode == ModeAuto && r.Drift != nil:
		return State{}, failed(http.StatusConflict, ReasonMode, fmt.Errorf("the certificate port 443 serves (%s) is "+
			"not the agent's latest: an order must be placed again", r.Drift.Cert))
	case mode == ModeAuto && !r.Withdrawn.IsZero():
		return State{}, failed(http.StatusConflict, ReasonMode, fmt.Errorf("the agent's certificate is withdrawn since %s: "+
			"an order must be placed again", day(r.Withdrawn.Local())))
	}
	done.Env, done.Names, done.Cert = r.Env, r.Names, r.Cert
	before := r.Mode
	r.Mode, r.ModeBy, r.ModeAt = mode, &admin, now.UTC()
	if err := a.Store.Save(st); err != nil {
		return State{}, failed(http.StatusInternalServerError, ReasonState, err)
	}
	done.Detail = fmt.Sprintf("from %s to %s; %s", before, mode, dueText(r))
	if mode == ModeAuto && !r.Due.After(now) {
		done.Detail += ": the deadline has passed, the renewal leaves at the timer's next turn"
	}
	return st, nil
}

// withdrawn stops the renewal of the agent's certificate once another is put in service by a
// withdrawal or a self-signed certificate (§ 6.7). Without a record, or one already withdrawn,
// nothing is written. It tells what it did, for the line of the gesture.
func (a *Agent) withdrawn(now time.Time) (string, error) {
	st, err := a.Store.Load()
	if err != nil {
		return "", err
	}
	r := st.Renewal
	if r == nil || !r.Withdrawn.IsZero() {
		return "", nil
	}
	r.Withdrawn = now.UTC()
	if err := a.Store.Save(st); err != nil {
		return "", err
	}
	return "the agent's certificate, " + r.Cert + ", is withdrawn: nothing renews it", nil
}
