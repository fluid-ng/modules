// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

// The passage of the state from version 1 to version 2 (docs/admin/certificats.md, § 3.2). A state
// of version 1 does not say which certificate is the agent's: it keeps only the names and the date
// of those of 7 days. While the state reads in version 1, each turn of the timer reads the
// certificate 443 serves; it is the agent's when the journal holds a deployment of it that went
// through, by "Obtenir" or "Renouveler". Only a fingerprint the agent wrote when deploying proves
// that: an issuer of Let's Encrypt would take the certificate of another ACME client for its own,
// and renew it without anyone having chosen to.

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"fmt"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

// ReasonSilent: the code of an alert when 443 gives no certificate.
const ReasonSilent = "silent"

// passageTurn takes the state over from version 1, under the lock of the actions. The agent's
// certificate gets its record, in automatic, and the state goes to version 2; another certificate,
// or one whose line left the journal, leaves the state in version 2 without a record. A 443 that
// gives no certificate, or a journal that does not read: nothing is concluded, the state stays in
// version 1, and the next turn tries again; the failure is said once. The state is written first,
// as the mark of a restart, then the lines: when they do not write, the agent is stopping, and the
// state goes back to version 1 for its next start. A state that does not read is the restart's
// part to say (restartTurn): the passage acts only on a state it read in version 1.
func (a *Agent) passageTurn(ctx context.Context) {
	// In version 2, the lock is not taken: the console is not turned away each minute.
	if st, err := a.Store.Load(); err != nil || st.Version != oldStateVersion {
		if err == nil {
			a.saidPassage = nil
		}
		return
	}
	if !a.act.TryLock() {
		return
	}
	defer a.act.Unlock()
	st, err := a.Store.Load()
	if err != nil || st.Version != oldStateVersion {
		return
	}
	served, leaf := a.Ports.leaf(ctx, Port{443, Direct})
	if ctx.Err() != nil {
		return
	}
	if !served.Answered() || leaf == nil {
		a.alertIn(&a.saidPassage, ActionMode, ReasonSilent, ReasonSilent, "The move of the state to version 2 waits: port 443 "+
			"gives no certificate ("+served.Error+"). It is retried every minute.")
		return
	}
	found, ok, err := a.Journal.Deployed(served.Fingerprint)
	if err != nil {
		a.alertIn(&a.saidPassage, ActionMode, ReasonRead, ReasonRead, "The move of the state to version 2 waits: the journal of "+
			"the agent cannot be read: "+err.Error()+". It is retried every minute.")
		return
	}
	now := a.clock()
	r, why := a.takeOver(served.Fingerprint, leaf, found, ok, now)
	before := st
	st.Version, st.Renewal = stateVersion, r
	if err := a.Store.Save(st); err != nil {
		a.alertIn(&a.saidPassage, ActionMode, ReasonState, ReasonState, "The move of the state to version 2 does not write the state: "+
			err.Error())
		return
	}
	a.saidPassage = nil

	q := &request{id: newEventID(), alone: true}
	asked := q.event(ActionMode, StepAsked)
	asked.Cert = served.Fingerprint
	asked.Detail = "move of the state to version 2, decision taken alone (§ 7): is the certificate port 443 serves " +
		"the agent's?"
	done := q.event(ActionMode, StepDone)
	done.Cert, done.Result, done.Detail = served.Fingerprint, ResultOK, why
	if r != nil {
		done.Env, done.Names = r.Env, r.Names
	}
	if a.Trace(asked) != nil || a.Trace(done) != nil {
		_ = a.Store.Save(before)
	}
}

// takeOver makes the record of leaf, of fingerprint fp, the certificate 443 serves, from what it
// carries and from found, the line of its deployment, when ok. It is nil when the certificate is not
// the agent's, or not one the agent would have ordered. why tells it, for the line.
func (a *Agent) takeOver(fp string, leaf *x509.Certificate, found Event, ok bool, now time.Time) (*Renewal, string) {
	none := "no certificate of the agent is in service: nothing is renewed, and an order must be placed again"
	if !ok {
		return nil, "no successful deployment line of \"Obtain\" or \"Renew\" carries this fingerprint in the " +
			"agent's journal, rotated files included: " + none
	}
	pk, rsaKey := leaf.PublicKey.(*rsa.PublicKey)
	if !rsaKey {
		return nil, "its key is not an RSA key, the only one the agent makes: " + none
	}
	bits := pk.N.BitLen()
	if b, err := acmegestes.KeyBits(bits); err != nil || b != bits {
		return nil, fmt.Sprintf("its %d-bit key is not a size the agent makes: %s", bits, none)
	}
	names := make([]string, 0, len(leaf.DNSNames))
	for _, n := range leaf.DNSNames {
		names = append(names, strings.ToLower(n))
	}
	if err := acmegestes.CheckNames(names); err != nil {
		return nil, "its names are not those of an order of the agent (" + err.Error() + "): " + none
	}
	if _, err := (Directories{}).URL(found.Env); err != nil {
		return nil, "the line of its deployment does not say its environment: " + none
	}
	if !leaf.NotAfter.After(leaf.NotBefore) {
		return nil, "it ends before it begins: " + none
	}
	r := &Renewal{
		Cert: fp, Env: found.Env, KeyBits: bits, Names: names,
		NotBefore: leaf.NotBefore.UTC(), NotAfter: leaf.NotAfter.UTC(),
		Mode: ModeAuto, ModeAt: now.UTC(), TakenOver: now.UTC(), Look: a.nextLook(now),
	}
	due, again := a.passageDue(a.dueOf(leaf.NotBefore, leaf.NotAfter), leaf.NotAfter, now)
	r.Due = due
	why := fmt.Sprintf("the agent deployed it (order %s, on %s): it goes to automatic, the default rule; %s",
		found.Command, found.T, dueText(r))
	if again {
		why += ": the 2/3 deadline fell less than an hour after the move, it is drawn again"
	}
	if !leaf.NotAfter.After(now) {
		why += fmt.Sprintf("; this certificate expired on %s", day(leaf.NotAfter.Local()))
	}
	why += "; the typed and unchecked names are established at the first renewal"
	return r, why
}
