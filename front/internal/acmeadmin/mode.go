// SPDX-License-Identifier: AGPL-3.0-or-later

package acmeadmin

// The renewal of the agent's certificate (docs/admin/certificats.md, § 6.5): its record, in GET
// /etat, and its mode. In automatic, the agent renews it alone at its due date; by hand, an
// administrator does. PUT /mode changes the mode, under the lock of the actions, with its two lines
// and the administrator.

import (
	"context"
	"net/http"
	"time"
)

const (
	ModePath = "/mode"
	// ActionMode: the change of the mode, as the agent and the console's audit name it.
	ActionMode = "certificate.acme.mode"
	// AlertBefore: under this before the end of the agent's certificate, each failure of its
	// automatic renewal is an alert (§ 6.5).
	AlertBefore = 7 * 24 * time.Hour
)

// Renewal is the record of the agent's last certificate.
type Renewal struct {
	// Cert is its fingerprint; Env, KeyBits and Names, what its order asked.
	Cert    string   `json:"certificate" former:"certificat"`
	Env     string   `json:"environment" former:"environnement" vocab:"env"`
	KeyBits int      `json:"key_bits" former:"taille"`
	Names   []string `json:"names" former:"noms"`
	// Typed: the names typed at the controls, candidates again at each renewal. Unchecked: the names
	// proposed that an administrator left out, which stay out in automatic.
	Typed     []string  `json:"typed,omitempty" former:"saisis"`
	Unchecked []string  `json:"unchecked,omitempty" former:"decoches"`
	NotBefore time.Time `json:"not_before" former:"debut"`
	NotAfter  time.Time `json:"not_after" former:"fin"`
	// Mode, who chose it (nil for the agent, at the passage of its state to version 2) and when.
	Mode   string    `json:"mode" vocab:"mode"`
	ModeBy *Admin    `json:"mode_by,omitempty" former:"mode_par"`
	ModeAt time.Time `json:"mode_at" former:"mode_le"`
	// Due: from when it is renewed. Look: the next look at the drift.
	Due  time.Time `json:"due" former:"echeance"`
	Look time.Time `json:"watch" former:"veille"`
	// Failures: the automatic renewals failed in a row; Retry, when the next leaves.
	Failures int       `json:"failures,omitempty" former:"echecs"`
	Retry    time.Time `json:"retry,omitzero" former:"reprise"`
	// Drift: port 443 served another certificate; nothing is tried any more.
	Drift *Drift `json:"drift,omitempty" former:"derive"`
	// Withdrawn: a withdrawal or a self-signed certificate replaced it; nothing is tried any more.
	Withdrawn time.Time `json:"withdrawn,omitzero" former:"retire"`
	// TakenOver: the record was made when the agent's state passed from version 1 to version 2; its
	// typed and unchecked names are set at its first renewal.
	TakenOver time.Time `json:"taken_over,omitzero" former:"repris"`
}

// Drift is what port 443 served instead of the agent's certificate, and when it was read.
type Drift struct {
	At   time.Time `json:"at" former:"le"`
	Cert string    `json:"fingerprint" former:"empreinte"`
}

// Stopped: nothing renews the certificate any more, whatever its mode: a drift, or a withdrawal.
func (r *Renewal) Stopped() bool { return r.Drift != nil || !r.Withdrawn.IsZero() }

// Alert: in automatic, its renewal failed, and the certificate ends within AlertBefore of now.
func (r *Renewal) Alert(now time.Time) bool {
	return r.Mode == ModeAuto && !r.Stopped() && r.Failures > 0 && r.NotAfter.Sub(now) < AlertBefore
}

// shown keeps of a record what the console shows: printable and bounded.
func (r *Renewal) shown() {
	for _, l := range [][]string{r.Names, r.Typed, r.Unchecked} {
		for i, n := range l {
			l[i] = clip(n, maxShown)
		}
	}
	if r.ModeBy != nil {
		r.ModeBy.Name = clip(r.ModeBy.Name, 256)
	}
	r.Cert = clip(r.Cert, 128)
	if r.Drift != nil {
		r.Drift.Cert = clip(r.Drift.Cert, 128)
	}
}

// modeBody is the body of PUT /mode.
type modeBody struct {
	Mode string `json:"mode" vocab:"mode"`
}

// SetMode sets the mode of the agent's certificate, and returns its record as the agent kept it,
// with its id of the request.
func (c *Client) SetMode(ctx context.Context, caller Caller, mode string) (Renewal, string, error) {
	if mode != ModeAuto && mode != ModeManual {
		return Renewal{}, "", &Error{Reason: ReasonRequest, Message: "unknown mode: " + clip(mode, 64)}
	}
	var st State
	command, err := c.do(ctx, c.read, http.MethodPut, ModePath, caller, modeBody{Mode: mode}, &st)
	if err != nil {
		return Renewal{}, command, err
	}
	if st.Renewal == nil || st.Renewal.Mode != mode {
		return Renewal{}, command, &Error{Status: http.StatusOK, Reason: ReasonAnswer}
	}
	st.Renewal.shown()
	return *st.Renewal, command, nil
}
