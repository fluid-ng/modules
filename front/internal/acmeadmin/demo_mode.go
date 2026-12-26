// SPDX-License-Identifier: AGPL-3.0-or-later

package acmeadmin

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"
)

// demoDue: the due date of a certificate of the demo, 2/3 of its life, and the delay the agent
// draws, here 13 h.
func demoDue(c Cert) time.Time {
	return c.NotBefore.Add(c.NotAfter.Sub(c.NotBefore)/3*2 + 13*time.Hour)
}

// demoRecord: the record of a certificate the demo's agent deployed in mode, at.
func (d *Demo) demoRecord(c Cert, env, mode string, typed, unchecked []string, at time.Time) *Renewal {
	return &Renewal{Cert: c.Fingerprint, Env: env, KeyBits: 2048, Names: slices.Clone(c.Names), Typed: typed,
		Unchecked: unchecked, NotBefore: c.NotBefore, NotAfter: c.NotAfter, Mode: mode, ModeBy: ptr(*d.admin), ModeAt: at,
		Due: demoDue(c), Look: at.Add(11 * time.Hour)}
}

// cloneRenewal: a copy the caller may change.
func cloneRenewal(r *Renewal) *Renewal {
	if r == nil {
		return nil
	}
	cp := *r
	cp.Names, cp.Typed, cp.Unchecked = slices.Clone(r.Names), slices.Clone(r.Typed), slices.Clone(r.Unchecked)
	if r.ModeBy != nil {
		cp.ModeBy = ptr(*r.ModeBy)
	}
	if r.Drift != nil {
		cp.Drift = ptr(*r.Drift)
	}
	return &cp
}

// ChangeRenewal changes the demo's record, for the tests of the page: a drift, failures, a
// withdrawal. With no record, f gets nil, and may return one.
func (d *Demo) ChangeRenewal(f func(r *Renewal) *Renewal) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.renewal = f(cloneRenewal(d.renewal))
}

// SetMode sets the mode of the demo's record, with the agent's checks, and writes its two lines.
func (d *Demo) SetMode(ctx context.Context, c Caller, mode string) (Renewal, string, error) {
	command := demoCommand()
	if err := d.judge(ctx, c, RightsAct...); err != nil {
		return Renewal{}, command, err
	}
	if mode != ModeAuto && mode != ModeManual {
		return Renewal{}, command, demoRequest("le mode %.40q : automatique ou manuel", mode)
	}
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.settle(now)
	if d.order.running(now) {
		return Renewal{}, command, demoBusy()
	}
	r := d.renewal
	var refused string
	switch {
	case r == nil:
		refused = "aucun certificat de l'agent n'est enregistré : le mode se choisit à la commande"
	case mode == ModeAuto && r.Drift != nil:
		refused = "le certificat que sert le port 443 (" + r.Drift.Cert + ") n'est pas le dernier de l'agent : il faut commander " +
			"de nouveau"
	case mode == ModeAuto && !r.Withdrawn.IsZero():
		refused = "le certificat de l'agent est retiré depuis le " + r.Withdrawn.Local().Format("2006-01-02 à 15:04") +
			" : il faut commander de nouveau"
	}
	at := now.UTC().Truncate(time.Millisecond)
	line := func(step, result, detail string) Event {
		e := Event{T: at, ID: fmt.Sprintf("%s-%02d", command, len(d.events)), Command: command, Admin: d.admin,
			Action: ActionMode, Step: step, Result: result, Detail: detail}
		if step != "request" && r != nil {
			e.Env, e.Names, e.Cert = r.Env, slices.Clone(r.Names), r.Cert
		}
		return e
	}
	asked := line("request", "", "mode demandé : "+mode)
	if refused != "" {
		done := line("end", "refused", refused)
		done.Code = ReasonMode
		d.events = append([]Event{done, asked}, d.events...)[:min(len(d.events)+2, demoEvents)]
		return Renewal{}, command, &Error{Status: http.StatusConflict, Reason: ReasonMode, Message: refused}
	}
	before := r.Mode
	r.Mode, r.ModeBy, r.ModeAt = mode, ptr(*d.admin), at
	due := "à la main : à renouveler à partir du "
	if mode == ModeAuto {
		due = "renouvellement prévu le "
	}
	detail := fmt.Sprintf("de %s à %s ; %s%s", before, mode, due, r.Due.Local().Format("2006-01-02 à 15:04"))
	if mode == ModeAuto && !r.Due.After(now) {
		detail += " : l'échéance est passée, le renouvellement part au tour suivant de la minuterie"
	}
	d.events = append([]Event{line("end", "ok", detail), asked}, d.events...)[:min(len(d.events)+2, demoEvents)]
	return *cloneRenewal(r), command, nil
}
