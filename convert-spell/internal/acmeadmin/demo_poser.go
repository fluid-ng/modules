// SPDX-License-Identifier: AGPL-3.0-or-later

package acmeadmin

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

// demoName: a DNS name in lower case, without a joker, as the gestures take it.
var demoName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

// SetWindow sets the demo's window, with the agent's checks, and writes its two lines.
func (d *Demo) SetWindow(ctx context.Context, c Caller, w Window) (Window, string, error) {
	command := demoCommand()
	if err := d.judge(ctx, c, RightsAct...); err != nil {
		return Window{}, command, err
	}
	if err := w.Check(); err != nil {
		return Window{}, command, demoRequest("%s", err)
	}
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.settle(now)
	if d.order.running(now) {
		return Window{}, command, demoBusy()
	}
	before := d.state.Window
	d.state.Window = w
	t := now.UTC().Truncate(time.Millisecond)
	text := func(w Window) string { return fmt.Sprintf("%02d:00 pour %d h", w.Hour, w.Hours) }
	asked := Event{T: t, ID: command + "-00", Command: command, Admin: d.admin, Action: ActionWindow, Step: "demande",
		Detail: "fenêtre demandée : " + text(w)}
	done := asked
	done.ID, done.Step, done.Result, done.Detail = command+"-01", "fin", "ok", "de "+text(before)+" à "+text(w)
	d.events = append([]Event{done, asked}, d.events...)
	d.events = d.events[:min(len(d.events), demoEvents)]
	return w, command, nil
}

// Put starts the restart now, the reload, a self-signed certificate or the withdrawal in the demo,
// with the agent's checks of the body and one action at a time. What the agent's etat decides for a
// withdrawal, after its 202, the demo refuses at once.
func (d *Demo) Put(ctx context.Context, c Caller, action string, r PutRequest) (Operation, string, error) {
	if _, ok := putPaths[action]; !ok {
		return Operation{}, "", &Error{Reason: ReasonRequest, Message: "action inconnue : " + clip(action, 64)}
	}
	command := demoCommand()
	if err := d.judge(ctx, c, RightsAct...); err != nil {
		return Operation{}, command, err
	}
	var names []string
	days, bits := r.Days, r.KeyBits
	sized := func() error {
		days, bits = cmp0(days, SelfDays), cmp0(bits, 2048)
		if days < 1 || days > MaxSelfDays {
			return demoRequest("durée de %d jours : de 1 à %d", days, MaxSelfDays)
		}
		if !slices.Contains(KeySizes, bits) {
			return demoRequest("taille de clé %d : 2048, 3072 ou 4096 seulement", bits)
		}
		return nil
	}
	switch {
	case action == ActionSelf && r.To == "" && r.Fingerprint == "":
		var err error
		if names, err = demoSelfNames(d.server, r.Names); err != nil {
			return Operation{}, command, demoRequest("%s", err)
		}
		if err := sized(); err != nil {
			return Operation{}, command, err
		}
	case action == ActionWithdraw && r.To == ToPrevious && len(r.Names) == 0 && r.Days == 0 && r.KeyBits == 0 &&
		fingerprintHex.MatchString(r.Fingerprint):
	case action == ActionWithdraw && r.To == ToSelf && len(r.Names) == 0 && r.Fingerprint == "":
		if err := sized(); err != nil {
			return Operation{}, command, err
		}
	case action != ActionSelf && action != ActionWithdraw:
		if r.To != "" || r.Fingerprint != "" || len(r.Names) > 0 || r.Days != 0 || r.KeyBits != 0 {
			return Operation{}, command, demoRequest("demande illisible : un objet vide attendu")
		}
	default:
		return Operation{}, command, demoRequest("demande illisible pour %s", action)
	}
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.settle(now)
	if d.order.running(now) {
		return Operation{}, command, demoBusy()
	}
	if action == ActionWithdraw {
		var err error
		if names, err = d.withdrawn(r, now); err != nil {
			return Operation{}, command, err
		}
	}
	d.order = d.newPut(command, action, r.To, names, days, bits, now)
	return d.order.operation(now), command, nil
}

// withdrawn: the names a withdrawal puts, or the refusal the agent's etat would give. Under d.mu.
func (d *Demo) withdrawn(r PutRequest, now time.Time) ([]string, error) {
	if r.To == ToSelf {
		names, err := demoSelfNames(d.server, d.deployed.Names)
		if err != nil {
			return nil, &Error{Status: http.StatusConflict, Reason: ReasonNames, Message: "les noms du certificat déployé ne " +
				"vont pas à un auto-signé : " + err.Error() + " ; rien n'est fait"}
		}
		return names, nil
	}
	if d.previous.Fingerprint == "" || r.Fingerprint != d.previous.Fingerprint {
		return nil, &Error{Status: http.StatusConflict, Reason: ReasonPrevious, Message: r.Fingerprint + " n'est pas un " +
			"précédent que les gestes gardent : rien n'est fait"}
	}
	if !Revertible(d.previous, now) {
		return nil, &Error{Status: http.StatusBadGateway, Reason: ReasonGestures, Message: "revenir : le précédent finit " +
			"dans moins de 7 jours"}
	}
	return slices.Clone(d.previous.Names), nil
}

// cmp0: v, or def when v is 0.
func cmp0(v, def int) int {
	if v == 0 {
		return def
	}
	return v
}

// demoSelfNames: the server's name first, then the others, without case, each once.
func demoSelfNames(server string, asked []string) ([]string, error) {
	names := []string{strings.ToLower(server)}
	for _, n := range asked {
		n = strings.ToLower(n)
		if n == names[0] {
			continue
		}
		if !demoName.MatchString(n) || len(n) > 253 {
			return nil, fmt.Errorf("« %.80s » n'est pas un nom DNS en minuscules, sans joker", n)
		}
		if slices.Contains(names, n) {
			return nil, fmt.Errorf("« %s » est donné deux fois", n)
		}
		names = append(names, n)
	}
	if len(names) > MaxNames {
		return nil, fmt.Errorf("plus de %d noms", MaxNames)
	}
	return names, nil
}

// selfIssuer: the issuer of the demo's self-signed certificates, Zimbra's authority.
func (d *Demo) selfIssuer() string { return "CN=" + d.server + ",OU=Zimbra Collaboration Server" }

// newPut dates the lines of an action run in the background from now, as the agent writes them
// (§ 6.7 to § 6.10). to is where a withdrawal goes.
func (d *Demo) newPut(command, action, to string, names []string, days, bits int, now time.Time) *demoOrder {
	o := &demoOrder{command: command, action: action, names: names, previous: d.deployed, cert: d.deployed}
	start := now.UTC().Truncate(time.Millisecond)
	switch {
	case action == ActionWithdraw && to == ToPrevious:
		// revenir copies the set it replaces, as deployer does, but not a self-signed certificate:
		// the commercial set that deploycrt self replaced is out of service (§ 4.2, § 4.4).
		o.cert = cloneCert(d.previous)
		if d.deployed.Issuer == d.selfIssuer() {
			o.previous = Cert{}
		}
	case action == ActionSelf || action == ActionWithdraw:
		o.cert = Cert{Fingerprint: strings.Repeat(command[:16], 4), Names: slices.Clone(names), Issuer: d.selfIssuer(),
			NotBefore: start, NotAfter: start.AddDate(0, 0, days)}
	}
	t := start
	line := func(step, result, detail string, after time.Duration) {
		t = t.Add(after)
		e := Event{T: t, ID: fmt.Sprintf("%s-%02d", command, len(o.lines)), Command: command, Admin: d.admin, Action: action,
			Step: step, Result: result, Detail: detail, Names: names}
		if action == ActionWithdraw && step == "demande" {
			// The agent knows the names of a withdrawal only after etat.
			e.Names = nil
		}
		if step == "autosigne" || step == "retrait" || step == "attente" || step == "rechargement" || step == "verification" ||
			step == "fin" {
			e.Cert = o.cert.Fingerprint
		}
		o.lines = append(o.lines, e)
	}
	served := func(ports []int, fp string) string {
		var parts []string
		for _, p := range ports {
			parts = append(parts, fmt.Sprintf("%d %s", p, fp))
		}
		return strings.Join(parts, " ; ")
	}
	checked := func(ports []int) string {
		var parts []string
		for _, p := range ports {
			parts = append(parts, fmt.Sprintf("%d ok", p))
		}
		return strings.Join(parts, " ; ")
	}
	reload := []int{443, 993, 995, 465, 143, 110, 25, 587}
	switch action {
	case ActionRestart:
		o.ports = []int{389, 636, 7071, 7073, 8443, 7993, 7995, 7143, 7110}
		old := d.previous.Fingerprint
		if d.state.Restart == nil || old == "" {
			old = d.deployed.Fingerprint
		}
		line("demande", "", "« Maintenant », à la demande de la console", 0)
		line("avant", "ok", served(o.ports[:3], old), 500*time.Millisecond)
		line("redemarrage", "ok", "ldap restart : 0 ; zmmailboxdctl restart : 0", 5*time.Second)
		line("verification", "ok", checked(o.ports), time.Second)
		line("fin", "ok", "LDAP et mailboxd redémarrés : ils servent le certificat déployé", 100*time.Millisecond)
	case ActionReload:
		o.ports = reload
		line("demande", "", "le proxy et le MTA, sur le certificat déployé", 0)
		line("etat", "ok", "déployé "+d.deployed.Fingerprint, time.Second)
		line("avant", "ok", served(reload[:2], d.deployed.Fingerprint), 500*time.Millisecond)
		line("rechargement", "ok", "zmproxyctl reload : 0 ; postfix reload : 0", time.Second)
		line("verification", "ok", checked(reload), time.Second)
		pending := "LDAP et mailboxd servent déjà le déployé : rien n'attend la fenêtre"
		if d.state.Restart != nil {
			pending = "le redémarrage de LDAP et de mailboxd attend déjà la fenêtre"
		}
		line("attente", "ok", pending, 500*time.Millisecond)
		line("fin", "ok", "rechargé et servi sur les ports du rechargement", 100*time.Millisecond)
	case ActionWithdraw:
		o.ports = reload
		asked := "vers le précédent " + o.cert.Fingerprint
		done := "le précédent est remis en service ; aucun jeu en service à garder comme précédent"
		if o.previous.Fingerprint != "" {
			done = "le précédent est remis en service ; le jeu qu'il remplace est gardé comme précédent : " + o.previous.Fingerprint
		}
		if to == ToSelf {
			asked = fmt.Sprintf("vers un auto-signé aux noms du déployé ; %d jours ; clé de %d bits", days, bits)
			done = "posé ; le jeu en service est gardé comme précédent : " + d.deployed.Fingerprint
		}
		line("demande", "", asked, 0)
		line("etat", "ok", "déployé "+d.deployed.Fingerprint, time.Second)
		line("avant", "ok", served(reload[:2], d.deployed.Fingerprint), 500*time.Millisecond)
		line("retrait", "ok", done, 3*time.Second)
		line("attente", "ok", "redémarrage de LDAP et de mailboxd laissé à la fenêtre", 100*time.Millisecond)
		line("rechargement", "ok", "zmproxyctl reload : 0 ; postfix reload : 0", time.Second)
		line("verification", "ok", checked(reload), time.Second)
		line("fin", "ok", "en service, rechargé et servi sur les ports du rechargement ; LDAP et mailboxd attendent la "+
			"fenêtre", 500*time.Millisecond)
	default:
		o.ports = reload
		line("demande", "", fmt.Sprintf("%d noms ; %d jours ; clé de %d bits", len(names), days, bits), 0)
		line("etat", "ok", "déployé "+d.deployed.Fingerprint, time.Second)
		line("avant", "ok", served(reload[:2], d.deployed.Fingerprint), 500*time.Millisecond)
		line("autosigne", "ok", "posé ; le jeu en service est gardé comme précédent : "+d.deployed.Fingerprint, 3*time.Second)
		line("attente", "ok", "redémarrage de LDAP et de mailboxd laissé à la fenêtre", 100*time.Millisecond)
		line("rechargement", "ok", "zmproxyctl reload : 0 ; postfix reload : 0", time.Second)
		line("verification", "ok", checked(reload), time.Second)
		line("fin", "ok", "posé, rechargé et servi sur les ports du rechargement ; LDAP et mailboxd attendent la fenêtre",
			500*time.Millisecond)
	}
	return o
}
