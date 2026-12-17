// SPDX-License-Identifier: AGPL-3.0-or-later

package acmeadmin

import (
	"context"
)

// Certificates gives what the demo's etat reads: the certificate deployed, its previous set, and the
// names of a self-signed certificate of the names deployed. Busy while an action runs, as the agent,
// which runs etat under the lock of the actions.
func (d *Demo) Certificates(ctx context.Context, c Caller) (Certificates, error) {
	if err := d.judge(ctx, c); err != nil {
		return Certificates{}, err
	}
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.settle(now)
	if d.order.running(now) {
		return Certificates{}, demoBusy()
	}
	cs := Certificates{Deployed: ptr(cloneCert(d.deployed)), Previous: d.previousSets()}
	if names, err := demoSelfNames(d.server, d.deployed.Names); err != nil {
		cs.Self.Message = "les noms du certificat déployé ne vont pas à un auto-signé : " + err.Error() + " ; rien n'est fait"
	} else {
		cs.Self.Names = names
	}
	return cs, nil
}

// previousSets: the demo's previous set, when there is one. Under d.mu.
func (d *Demo) previousSets() []Cert {
	if d.previous.Fingerprint == "" {
		return []Cert{}
	}
	return []Cert{cloneCert(d.previous)}
}
