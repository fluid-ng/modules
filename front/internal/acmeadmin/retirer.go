// SPDX-License-Identifier: AGPL-3.0-or-later

package acmeadmin

// The withdrawal (docs/admin/certificats.md, § 6.7): what it would put in service, read by GET
// /certificats, which runs the gesture state; then POST /retirer, run in the background as the other
// actions.

import (
	"context"
	"net/http"
	"regexp"
	"time"
)

const (
	CertificatesPath = "/certificates"
	WithdrawPath     = "/withdraw"
	// ActionWithdraw: the withdrawal, as the agent and the console's audit name it.
	ActionWithdraw = "certificate.acme.withdraw"
)

// Where a withdrawal goes.
const (
	ToPrevious = "previous"
	ToSelf     = "self-signed"
)

const (
	// RevertMargin: the gesture revert puts back only a previous set valid that long more (§ 4.4).
	// The gesture decides; the console says it before.
	RevertMargin = 7 * 24 * time.Hour
	// certificatesTimeout: the gesture state, 10 s and the agent's margin of 15 s, after the rights.
	certificatesTimeout = 25*time.Second + requestTimeout
)

// fingerprintHex: a fingerprint as the agent takes it, 64 hexadecimal digits in lower case.
var fingerprintHex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Certificates is GET /certificats: the certificate deployed, the previous sets the gestures keep,
// the most recent first, and the self-signed certificate a withdrawal would put instead.
type Certificates struct {
	Deployed *Cert     `json:"deployed,omitempty" former:"deploye"`
	Previous []Cert    `json:"previous" former:"precedents"`
	Self     SelfOffer `json:"self_signed" former:"autosigne"`
}

// SelfOffer: the names of that self-signed certificate, the server's first; or, when the names
// deployed do not go to one, the agent's message.
type SelfOffer struct {
	Names   []string `json:"names,omitempty" former:"noms"`
	Message string   `json:"message,omitempty"`
}

// Revertible tells whether the gesture revert takes p at now: valid RevertMargin more.
func Revertible(p Cert, now time.Time) bool {
	return !now.Add(RevertMargin).After(p.NotAfter)
}

// Certificates reads GET /certificats, bounded as the gesture state. It writes nothing in the
// agent's journal, unless the rights refuse.
func (c *Client) Certificates(ctx context.Context, caller Caller) (Certificates, error) {
	var cs Certificates
	if _, err := c.do(ctx, c.certificates, http.MethodGet, CertificatesPath, caller, nil, &cs); err != nil {
		return Certificates{}, err
	}
	// The agent always gives the list, and either names or a message.
	if cs.Previous == nil || (len(cs.Self.Names) == 0) == (cs.Self.Message == "") {
		return Certificates{}, &Error{Status: http.StatusOK, Reason: ReasonAnswer}
	}
	return cs.shown(), nil
}

// shown keeps what the console shows: printable and bounded.
func (cs Certificates) shown() Certificates {
	if cs.Deployed != nil {
		d := cs.Deployed.shown()
		cs.Deployed = &d
	}
	for i := range cs.Previous {
		cs.Previous[i] = cs.Previous[i].shown()
	}
	for i, n := range cs.Self.Names {
		cs.Self.Names[i] = clip(n, maxShown)
	}
	cs.Self.Message = message(cs.Self.Message)
	return cs
}
