// SPDX-License-Identifier: AGPL-3.0-or-later

package acmeadmin

// The orders on a summary of the controls (docs/admin/certificats.md, § 6.2 to § 6.4): the dry
// run, "Obtenir" and "Renouveler". The agent checks the summary, the names, the account and the
// limit, answers 202 with the operation, and runs the order in the background; GET /etat follows it.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// The actions of an order, as the agent and the console's audit name them.
const (
	ActionTry    = "certificate.acme.try"
	ActionObtain = "certificate.acme.obtain"
	ActionRenew  = "certificate.acme.renew"
)

// The modes of the agent's certificate (§ 6.5).
const (
	ModeAuto   = "automatic"
	ModeManual = "manual"
)

// orderPaths: the route of each action.
var orderPaths = map[string]string{ActionTry: TryPath, ActionObtain: ObtainPath, ActionRenew: RenewPath}

// OrderRequest is the body of an order: the id of the summary, and the names chosen among those it
// proposes. Mode is that of the certificate "Obtenir" and "Renouveler" deploy, which the agent
// requires of them; the dry run has none, and the agent refuses one.
type OrderRequest struct {
	Summary string   `json:"summary" former:"recapitulatif"`
	Names   []string `json:"names" former:"noms"`
	Mode    string   `json:"mode,omitempty" vocab:"mode"`
}

// Fits tells whether the request is one the agent reads, before anything is written or sent.
func (r OrderRequest) Fits() error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if len(b) > maxRequest {
		return fmt.Errorf("the chosen names make %d bytes with the request, and the agent reads only %d: fewer names",
			len(b), maxRequest)
	}
	return nil
}

func (c *Client) Order(ctx context.Context, caller Caller, action string, r OrderRequest) (Operation, string, error) {
	path, ok := orderPaths[action]
	if !ok {
		return Operation{}, "", &Error{Reason: ReasonRequest, Message: "unknown action: " + clip(action, 64)}
	}
	var op Operation
	command, err := c.exchange(ctx, c.read, http.StatusAccepted, http.MethodPost, path, caller, r, &op)
	if err != nil {
		return Operation{}, command, err
	}
	if ActionOf(op.Action) != action || len(op.Names) == 0 {
		return Operation{}, command, &Error{Status: http.StatusAccepted, Reason: ReasonAnswer}
	}
	op.shown()
	return op, command, nil
}
