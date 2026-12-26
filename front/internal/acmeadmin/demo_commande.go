// SPDX-License-Identifier: AGPL-3.0-or-later

package acmeadmin

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// demoEvents: the lines of the journal the agent gives, at most.
const demoEvents = 50

// demoOrder is an order of the demo: its lines are dated from the 202, about a step a second, and
// the state and the journal show those that have passed.
type demoOrder struct {
	command, action, env string
	names                []string
	// mode, typed and unchecked: the record "Obtenir" and "Renouveler" leave.
	mode             string
	typed, unchecked []string
	// lines: oldest first, the fin line last.
	lines []Event
	// cert: the certificate the ports serve at the end, the one "Obtenir", "Renouveler" and a
	// self-signed certificate deploy; previous, the one it replaces.
	cert, previous Cert
	// ports: those the last check reads.
	ports []int
	// settled: its fin line has passed and its effects are applied.
	settled bool
}

// running: an order whose fin line has not passed.
func (o *demoOrder) running(now time.Time) bool {
	return o != nil && o.lines[len(o.lines)-1].T.After(now)
}

// written: the lines that have passed, the most recent first.
func (o *demoOrder) written(now time.Time) []Event {
	var out []Event
	for _, e := range o.lines {
		if !e.T.After(now) {
			out = append(out, e)
		}
	}
	slices.Reverse(out)
	return out
}

// operation: the order as GET /etat gives it at now. Step is the step under way, then the last
// one.
func (o *demoOrder) operation(now time.Time) Operation {
	op := Operation{Command: o.command, Action: o.action, Env: o.env, Names: slices.Clone(o.names), Started: o.lines[0].T,
		Step: o.lines[1].Step}
	for _, e := range o.lines[1:] {
		if e.T.After(now) {
			if e.Step != "end" {
				op.Step = e.Step
			}
			break
		}
		if e.Step == "end" {
			op.Ended, op.Result = e.T, "ok"
			if o.action != ActionTry {
				op.Cert = o.cert.Fingerprint
				if o.deploys() {
					op.Previous = o.previous.Fingerprint
				}
				for _, p := range o.ports {
					op.Ports = append(op.Ports, Checked{Port: p, Fingerprint: o.cert.Fingerprint, NotAfter: o.cert.NotAfter, OK: true})
				}
			}
			break
		}
		op.Step = e.Step
	}
	return op
}

// deploys: the action puts another certificate in service.
func (o *demoOrder) deploys() bool {
	return o.action == ActionObtain || o.action == ActionRenew || o.action == ActionSelf || o.action == ActionWithdraw
}

// settle applies the effects of an action whose fin line has passed, once: its lines join the
// journal; "Obtenir", "Renouveler", a self-signed certificate and a withdrawal deploy theirs, the
// restart of LDAP and mailboxd waiting for the window; "Maintenant" ends the restart that waited.
// The set replaced is kept as the previous one, except by a withdrawal to the previous set.
// "Obtenir" and "Renouveler" make a new record; a self-signed certificate and a withdrawal mark the
// record withdrawn.
func (d *Demo) settle(now time.Time) {
	o := d.order
	if o == nil || o.settled || o.running(now) {
		return
	}
	o.settled = true
	d.events = append(o.written(now), d.events...)
	d.events = d.events[:min(len(d.events), demoEvents)]
	if o.action == ActionRestart {
		d.state.Restart = nil
	}
	if !o.deploys() {
		return
	}
	replaced := d.deployed
	d.previous, d.deployed = o.previous, o.cert
	end := o.lines[len(o.lines)-1].T
	switch {
	case o.action == ActionObtain || o.action == ActionRenew:
		d.renewal = d.demoRecord(o.cert, o.env, o.mode, o.typed, o.unchecked, end)
	case d.renewal != nil && d.renewal.Withdrawn.IsZero():
		d.renewal.Withdrawn = end
	}
	if r := d.state.Restart; r != nil {
		// LDAP and mailboxd still serve what they served: only the certificate expected changes.
		cp := *r
		cp.Cert = o.cert.Fingerprint
		d.state.Restart = &cp
	} else {
		d.state.Restart = &Restart{Since: end, Expires: replaced.NotAfter, Cert: o.cert.Fingerprint}
	}
}

func demoBusy() *Error {
	return &Error{Status: http.StatusConflict, Reason: ReasonBusy, Message: "une autre action est en cours"}
}

// Order starts an order of the demo, with the agent's checks: the summary kept, the names among
// those it proposes, the account of the environment (essai for the dry run), and one action at a
// time. "Obtenir" and "Renouveler" take the summary; the dry run leaves it.
func (d *Demo) Order(ctx context.Context, c Caller, action string, r OrderRequest) (Operation, string, error) {
	if _, ok := orderPaths[action]; !ok {
		return Operation{}, "", &Error{Reason: ReasonRequest, Message: "action inconnue : " + clip(action, 64)}
	}
	command := demoCommand()
	if err := d.judge(ctx, c, RightsAct...); err != nil {
		return Operation{}, command, err
	}
	if len(r.Names) == 0 || len(r.Names) > MaxNames {
		return Operation{}, command, demoRequest("%d noms choisis : de 1 à %d", len(r.Names), MaxNames)
	}
	switch {
	case action == ActionTry && r.Mode != "":
		return Operation{}, command, demoRequest("l'essai à blanc ne prend pas de mode : rien n'est déployé")
	case action != ActionTry && r.Mode != ModeAuto && r.Mode != ModeManual:
		return Operation{}, command, demoRequest("le mode %.40q : automatique ou manuel", r.Mode)
	}
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.settle(now)
	if d.order.running(now) {
		return Operation{}, command, demoBusy()
	}
	s := d.summary
	if s == nil || s.ID != r.Summary || !now.Before(s.Expires) {
		return Operation{}, command, &Error{Status: http.StatusConflict, Reason: ReasonSummary, Message: "ce récapitulatif " +
			"n'est pas dans l'agent : échu, remplacé par d'autres contrôles, déjà servi, ou perdu à une relance. Il faut " +
			"refaire les contrôles"}
	}
	var proposed []string
	for _, n := range s.Names {
		if n.Proposed {
			proposed = append(proposed, n.Name)
		}
	}
	names, err := demoChosen(proposed, r.Names)
	if err != nil {
		return Operation{}, command, demoRequest("%s", err)
	}
	env := s.Env
	if action == ActionTry {
		env = EnvTry
	}
	if _, ok := d.accounts[env]; !ok {
		return Operation{}, command, &Error{Status: http.StatusConflict, Reason: ReasonNoAccount, Message: "aucun compte " +
			"n'est enregistré pour l'environnement " + env + " : il faut d'abord accepter les conditions"}
	}
	if action != ActionTry {
		d.summary = nil
	}
	d.order = d.newOrder(command, action, env, s.ID, names, now)
	d.order.mode = r.Mode
	for _, n := range proposed {
		if !slices.Contains(names, n) {
			d.order.unchecked = append(d.order.unchecked, n)
		}
	}
	for _, n := range names {
		if !slices.Contains(slices.Concat([]string{d.server, "autodiscover.exemple.test", "autodiscover.filiale.test"}, demoAutoconfig), n) {
			d.order.typed = append(d.order.typed, n)
		}
	}
	return d.order.operation(now), command, nil
}

// demoChosen: the names asked, in the order of the summary, each proposed and asked once, the
// server's among them.
func demoChosen(proposed, asked []string) ([]string, error) {
	want := map[string]bool{}
	for _, n := range asked {
		k := strings.ToLower(n)
		if want[k] {
			return nil, fmt.Errorf("« %.100s » est choisi deux fois", n)
		}
		if !slices.Contains(proposed, k) {
			return nil, fmt.Errorf("« %.100s » n'est pas un nom que les contrôles proposent", n)
		}
		want[k] = true
	}
	if len(proposed) == 0 || !want[proposed[0]] {
		return nil, fmt.Errorf("le nom du serveur est toujours dans le certificat")
	}
	var out []string
	for _, n := range proposed {
		if want[n] {
			out = append(out, n)
		}
	}
	return out, nil
}

// newOrder dates the lines of an order from now, as the agent writes them.
func (d *Demo) newOrder(command, action, env, summary string, names []string, now time.Time) *demoOrder {
	o := &demoOrder{command: command, action: action, env: env, names: names, previous: d.deployed,
		ports: []int{443, 993, 995, 465, 143, 110, 25, 587}}
	issuer := "CN=R11,O=Let's Encrypt,C=US"
	if env == EnvTry {
		issuer = "CN=(STAGING) Pseudo Plum E5,O=(STAGING) Let's Encrypt,C=US"
	}
	start := now.UTC().Truncate(time.Millisecond)
	o.cert = Cert{Fingerprint: strings.Repeat(command[:16], 4), Names: slices.Clone(names), Issuer: issuer, NotBefore: start,
		NotAfter: start.AddDate(0, 0, 90)}
	t := start
	line := func(step, result, detail string, after time.Duration) {
		t = t.Add(after)
		e := Event{T: t, ID: fmt.Sprintf("%s-%02d", command, len(o.lines)), Command: command, Admin: d.admin, Action: action,
			Step: step, Result: result, Detail: detail}
		if step != "request" {
			e.Env, e.Names = env, names
		}
		if step == "finalization" || step == "deployment" || step == "pending" || step == "reload" ||
			step == "verification" || (step == "end" && action != ActionTry) {
			e.Cert = o.cert.Fingerprint
		}
		o.lines = append(o.lines, e)
	}
	line("request", "", fmt.Sprintf("récapitulatif %q ; %d noms choisis", summary, len(names)), 0)
	line("key", "ok", "clé en attente "+command+strings.Repeat("0", 14), time.Second)
	line("order", "ok", "", time.Second)
	for _, n := range names {
		line("challenge", "ok", n+" : http-01 validé", time.Second)
	}
	line("finalization", "ok", "", time.Second)
	line("chain", "ok", "2 certificats jusqu'à la racine", 500*time.Millisecond)
	if action == ActionTry {
		line("end", "ok", "essai réussi : le certificat d'essai est jeté, sa clé part dans 24 h", 500*time.Millisecond)
		return o
	}
	if env == EnvProduction {
		line("history", "ok", "compté pour la limite du § 6.4", 100*time.Millisecond)
	}
	line("before", "ok", "443 "+o.previous.Fingerprint+" ; 993 "+o.previous.Fingerprint, 500*time.Millisecond)
	line("deployment", "ok", "déployé ; le jeu en service est gardé comme précédent : "+o.previous.Fingerprint, 2*time.Second)
	line("pending", "ok", "redémarrage de LDAP et de mailboxd laissé à la fenêtre", 100*time.Millisecond)
	line("reload", "ok", "zmproxyctl reload : 0 ; postfix reload : 0", time.Second)
	line("verification", "ok", "443 ok ; 993 ok ; 995 ok ; 465 ok ; 143 ok ; 110 ok ; 25 ok ; 587 ok", time.Second)
	line("end", "ok", "déployé, rechargé et servi sur les ports du rechargement ; LDAP et mailboxd attendent la fenêtre",
		500*time.Millisecond)
	return o
}
