// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

// GET /certificats: what a withdrawal would put in service (docs/admin/certificats.md, § 3.7 and
// § 6.7). It runs the gesture state alone, under the lock of the actions, since state reads the files
// an operation writes. A reading that succeeds writes nothing, as GET /etat.

import (
	"errors"
	"net/http"

	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

// CertificatesAnswer is the answer of GET /certificats: the certificate deployed, the previous
// sets the gestures keep, the most recent first, and the self-signed certificate a withdrawal
// would put instead.
type CertificatesAnswer struct {
	Deployed *acmegestes.CertInfo  `json:"deployed,omitempty" former:"deploye"`
	Previous []acmegestes.CertInfo `json:"previous" former:"precedents"`
	Self     SelfChoice            `json:"self_signed" former:"autosigne"`
}

// SelfChoice: the names of that self-signed certificate, the server's first; or, when the names
// deployed do not go to one, why, in Message.
type SelfChoice struct {
	Names   []string `json:"names,omitempty" former:"noms"`
	Message string   `json:"message,omitempty"`
}

// readCertificates: GET /certificats.
func (a *Agent) readCertificates(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.begin(w, r, ActionRead, ReadRights); !ok {
		return
	}
	if !a.act.TryLock() {
		refuse(w, http.StatusConflict, ReasonBusy, "", errBusy)
		return
	}
	defer a.act.Unlock()
	resp, ie := a.gesture(r.Context(), acmegestes.GestureState)
	if ie == nil && resp.State == nil {
		ie = failed(http.StatusBadGateway, ReasonGestures, errors.New("the state gesture returned nothing"))
	}
	if ie != nil {
		refuse(w, ie.status, ie.reason, "", ie.err)
		return
	}
	st := resp.State
	answer := CertificatesAnswer{Deployed: st.Deployed, Previous: st.Previous}
	if answer.Previous == nil {
		answer.Previous = []acmegestes.CertInfo{}
	}
	if names, ie := withdrawSelf(st.Deployed, a.Rights.Server); ie != nil {
		answer.Self.Message = ie.Error()
	} else {
		answer.Self.Names = names
	}
	writeJSON(w, http.StatusOK, answer)
}
