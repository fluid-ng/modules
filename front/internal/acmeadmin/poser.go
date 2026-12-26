// SPDX-License-Identifier: AGPL-3.0-or-later

package acmeadmin

// The other actions of the page (docs/admin/certificats.md, § 6.8 to § 6.10): the window of the
// restarts, the restart now, the reload of the proxy and the MTA, and the self-signed certificate.
// The window answers 200 with itself; the three others answer 202 with the operation the agent runs
// in the background, as an order.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// Paths of these actions.
const (
	WindowPath  = "/window"
	RestartPath = "/restart"
	ReloadPath  = "/reload"
	SelfPath    = "/self-signed"
)

// The actions, as the agent and the console's audit name them.
const (
	ActionWindow  = "certificate.window"
	ActionRestart = "certificate.restart"
	ActionReload  = "certificate.reload"
	ActionSelf    = "certificate.self_signed"
)

// putPaths: the route of each action run in the background.
var putPaths = map[string]string{ActionRestart: RestartPath, ActionReload: ReloadPath, ActionSelf: SelfPath,
	ActionWithdraw: WithdrawPath}

// The bounds the agent puts on a window (§ 6.10) and on a self-signed certificate (§ 6.8).
const (
	MaxWindowHours = 4
	SelfDays       = 365
	MaxSelfDays    = 3650
)

// Check tells whether the agent takes the window.
func (w Window) Check() error {
	if w.Hour < 0 || w.Hour > 23 || w.Hours < 1 || w.Hours > MaxWindowHours {
		return fmt.Errorf("window of %d h for %d h: the start goes from 0 to 23 h, the duration from 1 to %d h", w.Hour, w.Hours,
			MaxWindowHours)
	}
	return nil
}

// PutRequest is the body of an action run in the background: empty for the restart and the
// reload; the other names, the life in days and the key size of a self-signed certificate, the
// server's name being always the first; for a withdrawal, where it goes, and the fingerprint of the
// previous set or the life and the key size of the self-signed certificate.
type PutRequest struct {
	To          string   `json:"to,omitempty" former:"vers" vocab:"to"`
	Fingerprint string   `json:"fingerprint,omitempty" former:"empreinte"`
	Names       []string `json:"names,omitempty" former:"noms"`
	Days        int      `json:"days,omitempty" former:"jours"`
	KeyBits     int      `json:"key_bits,omitempty" former:"taille"`
}

// check refuses, without sending, a body the agent does not take for action.
func (r PutRequest) check(action string) error {
	sized := r.Days != 0 || r.KeyBits != 0
	switch {
	case action == ActionSelf && r.To == "" && r.Fingerprint == "":
		return nil
	case action == ActionWithdraw && r.To == ToPrevious && len(r.Names) == 0 && !sized:
		if !fingerprintHex.MatchString(r.Fingerprint) {
			return &Error{Reason: ReasonRequest, Message: "to the previous one: its fingerprint, 64 lowercase hexadecimal digits"}
		}
		return nil
	case action == ActionWithdraw && r.To == ToSelf && len(r.Names) == 0 && r.Fingerprint == "":
		return nil
	case action != ActionSelf && action != ActionWithdraw && r.To == "" && r.Fingerprint == "" && len(r.Names) == 0 && !sized:
		return nil
	}
	return &Error{Reason: ReasonRequest, Message: "request the agent does not take for " + clip(action, 64)}
}

// Fits tells whether the request is one the agent reads, before anything is written or sent.
func (r PutRequest) Fits() error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if len(b) > maxRequest {
		return fmt.Errorf("the names make %d bytes with the request, and the agent reads only %d: fewer names", len(b), maxRequest)
	}
	return nil
}

func (c *Client) SetWindow(ctx context.Context, caller Caller, w Window) (Window, string, error) {
	var st State
	command, err := c.do(ctx, c.read, http.MethodPut, WindowPath, caller, w, &st)
	if err != nil {
		return Window{}, command, err
	}
	if st.Window != w {
		return Window{}, command, &Error{Status: http.StatusOK, Reason: ReasonAnswer}
	}
	return st.Window, command, nil
}

func (c *Client) Put(ctx context.Context, caller Caller, action string, r PutRequest) (Operation, string, error) {
	path, ok := putPaths[action]
	if !ok {
		return Operation{}, "", &Error{Reason: ReasonRequest, Message: "unknown action: " + clip(action, 64)}
	}
	if err := r.check(action); err != nil {
		return Operation{}, "", err
	}
	var op Operation
	command, err := c.exchange(ctx, c.read, http.StatusAccepted, http.MethodPost, path, caller, r, &op)
	if err != nil {
		return Operation{}, command, err
	}
	if ActionOf(op.Action) != action || action == ActionSelf && len(op.Names) == 0 {
		return Operation{}, command, &Error{Status: http.StatusAccepted, Reason: ReasonAnswer}
	}
	op.shown()
	return op, command, nil
}
