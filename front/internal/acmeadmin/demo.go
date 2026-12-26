// SPDX-License-Identifier: AGPL-3.0-or-later

package acmeadmin

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// RightRead is the right the agent checks on the server to read its state and its journal (§ 7).
const RightRead = "getCertificateInfo"

// RightsAct are the rights the agent checks on the server before an action, in this order (§ 7).
var RightsAct = []string{"generateCSR", "installCertificate"}

// DemoTerms: the address of the demo's terms of the moment.
const DemoTerms = "https://acme.exemple.test/conditions-2025-02.pdf"

// CheckRight answers as Zimbra's CheckRightRequest would, for the administrator holding token, on
// the server: the demo makes it from its directory.
type CheckRight func(ctx context.Context, token, right string) (bool, error)

// Demo is the agent in memory, for the console's demo: a certificate obtained in production two
// days ago, in automatic, the restart of LDAP and mailboxd that waits for the window, and the lines
// of the journal that tell it. It judges as the agent does: RightRead on the server.
type Demo struct {
	check  CheckRight
	server string
	state  State
	events []Event
	// now is the demo's clock, for the summaries.
	now func() time.Time

	mu       sync.Mutex
	accounts map[string]Account
	// deployed and previous: what etat reads in the demo.
	deployed, previous Cert
	admin              *Admin
	// summary: the last summary of the controls, kept as the agent keeps it, for one order.
	summary *Summary
	// order: the last order, its lines dated from its start; nil before the first.
	order *demoOrder
	// renewal: the record of the agent's last certificate (§ 6.5); nil without one.
	renewal *Renewal
}

// demoAutoconfig are the autoconfig names the demo's agent proposes, one per domain, as the real one does.
var demoAutoconfig = []string{"autoconfig.exemple.test", "autoconfig.filiale.test"}

// NewDemo makes the demo's agent for server, its lines dated from now.
func NewDemo(now time.Time, check CheckRight, server string) *Demo {
	at := now.Add(-50 * time.Hour).UTC().Truncate(time.Second)
	names := []string{server, "autodiscover.exemple.test", "webmail.exemple.test"}
	fp := strings.Repeat("3f9a", 16)
	before := strings.Repeat("b71c", 16)
	admin := &Admin{Name: "admin@exemple.test", ID: "11111111-1111-4111-8111-111111111111"}
	command := "c-demo-1"
	d := &Demo{check: check, server: server, admin: admin}
	var t time.Duration
	line := func(action, step, result, detail string, ms int64) {
		t += time.Duration(ms) * time.Millisecond
		e := Event{T: at.Add(t), ID: fmt.Sprintf("demo-%02d", len(d.events)), Command: command, Admin: admin,
			Action: action, Step: step, Result: result, Detail: detail, DurationMS: ms}
		if action == "certificate.acme.obtain" && step != "request" {
			e.Env, e.Names = "production", names
		}
		if step == "finalization" || step == "deployment" || step == "pending" || step == "reload" ||
			step == "verification" || (step == "end" && action == "certificate.acme.obtain") {
			e.Cert = fp
		}
		d.events = append(d.events, e)
	}
	line("certificate.acme.checks", "request", "", "taille 2048 ; 0 noms saisis", 0)
	line("certificate.acme.checks", "domains", "ok", "2 domaines ; 0 lignes écartées", 180)
	line("certificate.acme.checks", "names", "ok", "3 noms gardés sur 3", 40)
	line("certificate.acme.checks", "probes", "ok", server+" : locale ok, publique ok ; autodiscover.exemple.test : locale ok, "+
		"publique ok ; webmail.exemple.test : locale ok, publique ok", 900)
	line("certificate.acme.checks", "state", "ok", "déployé "+before+", jusqu'au "+at.AddDate(0, 0, 9).Format(time.RFC3339)+
		" ; 2 précédents", 60)
	line("certificate.acme.checks", "end", "ok", "récapitulatif r-demo : 3 noms proposés sur 3 ; par rapport au déployé, noms "+
		"qui entrent : 2, qui sortent : 0", 10)
	command = "c-demo-2"
	t += 90 * time.Second
	line("certificate.acme.obtain", "request", "", `récapitulatif "r-demo" ; 3 noms choisis`, 0)
	line("certificate.acme.obtain", "key", "ok", "clé en attente 6c1e0a9b2d4f4e8a9c3b5d7f1a2c4e6b", 1200)
	line("certificate.acme.obtain", "order", "ok", "", 800)
	for _, n := range names {
		line("certificate.acme.obtain", "challenge", "ok", n+" : http-01 validé", 2500)
	}
	line("certificate.acme.obtain", "finalization", "ok", "", 3100)
	line("certificate.acme.obtain", "chain", "ok", "2 certificats jusqu'à la racine ISRG Root X1", 20)
	line("certificate.acme.obtain", "history", "ok", "compté pour la limite du § 6.4", 10)
	line("certificate.acme.obtain", "before", "ok", "443 "+before+" ; 993 "+before, 300)
	line("certificate.acme.obtain", "deployment", "ok", "déployé ; le jeu en service est gardé comme précédent : "+before, 8200)
	line("certificate.acme.obtain", "pending", "ok", "redémarrage de LDAP et de mailboxd laissé à la fenêtre du "+
		at.Add(24*time.Hour).Format("2006-01-02")+", 03:00 ; le certificat que LDAP et mailboxd servent encore finit le "+
		at.AddDate(0, 0, 9).Format("2006-01-02"), 10)
	line("certificate.acme.obtain", "reload", "ok", "zmproxyctl reload : 0 ; postfix reload : 0", 2100)
	line("certificate.acme.obtain", "verification", "ok", "443 ok ; 9071 écarté ; 993 ok ; 995 ok ; 465 ok ; 143 ok ; 110 ok ; "+
		"25 ok ; 587 ok", 700)
	line("certificate.acme.obtain", "end", "ok", "déployé, rechargé et servi sur les ports du rechargement ; LDAP et mailboxd "+
		"attendent la fenêtre", 10)
	slices.Reverse(d.events)

	var ports []Checked
	for _, p := range []int{443, 9071, 993, 995, 465, 143, 110, 25, 587} {
		c := Checked{Port: p, Fingerprint: fp, NotAfter: at.AddDate(0, 0, 90), OK: true}
		if p == 9071 {
			c = Checked{Port: p, Error: "rien n'écoute", Skipped: true}
		}
		ports = append(ports, c)
	}
	d.state = State{
		Window:  Window{Hour: 3, Hours: 1},
		Restart: &Restart{Since: at.Add(t), Expires: at.AddDate(0, 0, 9), Cert: fp},
		Operation: &Operation{Command: "c-demo-2", Action: "certificate.acme.obtain", Env: "production", Names: names,
			Started: at.Add(t - 22*time.Second), Step: "verification", Ended: at.Add(t), Result: "ok", Cert: fp, Previous: before,
			Ports: ports},
	}
	d.now = time.Now
	// The production account, that obtained the certificate; the account of the tests, not yet.
	d.accounts = map[string]Account{EnvProduction: {Env: EnvProduction, Registered: true, Contact: "cert@exemple.test",
		Terms: DemoTerms, At: at.AddDate(0, 0, -20), By: admin.Name}}
	d.deployed = Cert{Fingerprint: fp, Names: names, Issuer: "CN=R11,O=Let's Encrypt,C=US", NotBefore: at,
		NotAfter: at.AddDate(0, 0, 90)}
	d.previous = Cert{Fingerprint: before, Names: []string{server}, Issuer: "CN=" + server + ",OU=Zimbra Collaboration Server",
		NotBefore: at.AddDate(-1, 0, 9), NotAfter: at.AddDate(0, 0, 9)}
	d.renewal = d.demoRecord(d.deployed, EnvProduction, ModeAuto, []string{"webmail.exemple.test"}, nil, at.Add(t))
	d.renewal.Look = now.Add(7 * time.Hour).UTC().Truncate(time.Second)
	return d
}

// SetClock replaces the demo's clock, for the tests.
func (d *Demo) SetClock(now func() time.Time) { d.now = now }

// Available: the demo's agent is always there.
func (d *Demo) Available() bool { return true }

// judge refuses as the agent does: Zimbra that does not answer, or a right missing, the first in
// the order given; RightRead when none is.
func (d *Demo) judge(ctx context.Context, c Caller, rights ...string) error {
	if len(rights) == 0 {
		rights = []string{RightRead}
	}
	for _, right := range rights {
		ok, err := d.check(ctx, c.Token, right)
		if err != nil {
			return &Error{Status: http.StatusBadGateway, Reason: ReasonZimbra, Message: "le droit " + right +
				" n'a pas pu être vérifié auprès de Zimbra"}
		}
		if !ok {
			return &Error{Status: http.StatusForbidden, Reason: ReasonRight, Right: right,
				Message: "il manque le droit " + right + " sur le serveur " + d.server}
		}
	}
	return nil
}

func (d *Demo) Account(ctx context.Context, c Caller, env string) (Account, error) {
	if err := d.judge(ctx, c); err != nil {
		return Account{}, err
	}
	if !Env(env) {
		return Account{}, demoRequest("environnement %q : production ou essai", env)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if a, ok := d.accounts[env]; ok {
		return a, nil
	}
	return Account{Env: env, TermsNow: DemoTerms}, nil
}

func (d *Demo) Register(ctx context.Context, c Caller, r Registration) (Account, string, error) {
	command := demoCommand()
	if err := d.judge(ctx, c, RightsAct...); err != nil {
		return Account{}, command, err
	}
	if !Env(r.Env) {
		return Account{}, command, demoRequest("environnement %q : production ou essai", r.Env)
	}
	if strings.ContainsAny(r.Contact, " ,;<>") || r.Contact != "" && !strings.Contains(r.Contact, "@") {
		return Account{}, command, demoRequest("contact %q : une seule adresse, sans nom", r.Contact)
	}
	if r.Terms != DemoTerms {
		return Account{}, command, &Error{Status: http.StatusConflict, Reason: ReasonTerms, Terms: DemoTerms,
			Message: "les conditions ont changé depuis leur affichage : il faut accepter celles du moment, " + DemoTerms}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if a, ok := d.accounts[r.Env]; ok {
		return a, command, nil
	}
	a := Account{Env: r.Env, Registered: true, Contact: r.Contact, Terms: r.Terms, At: d.now().UTC().Truncate(time.Second),
		By: "admin@exemple.test"}
	d.accounts[r.Env] = a
	return a, command, nil
}

// Controls gives a summary made of the demo's names and of those typed: a name under exemple.test
// points at the server, any other does not.
func (d *Demo) Controls(ctx context.Context, c Caller, r ControlsRequest) (Summary, string, error) {
	command := demoCommand()
	if err := d.judge(ctx, c, RightsAct...); err != nil {
		return Summary{}, command, err
	}
	if !Env(r.Env) || !slices.Contains(KeySizes, cmp.Or(r.KeyBits, 2048)) || len(r.Names) > MaxNames {
		return Summary{}, command, demoRequest("demande de contrôles hors des bornes de l'agent")
	}
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.settle(now)
	if d.order.running(now) {
		return Summary{}, command, demoBusy()
	}
	_, registered := d.accounts[r.Env]
	deployed := d.deployed
	// LDAP and mailboxd serve the certificate deployed, or the one before it while their restart waits.
	served := deployed.NotAfter
	if r := d.state.Restart; r != nil {
		served = r.Expires
	}
	if !registered {
		return Summary{}, command, &Error{Status: http.StatusConflict, Reason: ReasonNoAccount, Message: "aucun compte n'est " +
			"enregistré pour l'environnement " + r.Env + " : il faut d'abord accepter les conditions"}
	}
	s := Summary{ID: command, Expires: now.Add(10 * time.Minute).UTC().Truncate(time.Second), Env: r.Env,
		KeyBits: cmp.Or(r.KeyBits, 2048), Skipped: 1, Window: d.state.Window, ServedUntil: served}
	s.NextWindow = nextHour(now, d.state.Window.Hour)
	s.NowFirst = s.ServedUntil.Before(s.NextWindow)
	seen := map[string]bool{}
	var proposed []string
	// The order of the agent's candidates: the server, the autodiscover names, the names typed, then the autoconfig names (internal/acme/noms.go).
	for _, n := range slices.Concat([]string{d.server, "autodiscover.exemple.test", "autodiscover.filiale.test"}, r.Names, demoAutoconfig) {
		n = strings.ToLower(n)
		if seen[n] {
			continue
		}
		seen[n] = true
		sn := SummaryName{Name: n}
		if n == d.server || strings.HasSuffix(n, ".exemple.test") {
			sn.Proposed, sn.View = true, "public"
			sn.Public = &SeenView{Addrs: []string{"192.0.2.10"}}
			sn.LocalProbe = &Routed{OK: true, Addr: "127.0.0.1:80"}
			sn.PublicProbe = &Routed{OK: true, Addr: "192.0.2.10:80"}
			proposed = append(proposed, n)
		} else {
			sn.View, sn.Reason = "public", "ne pointe pas sur ce serveur : la vue publique donne 198.51.100.7, le serveur a 192.0.2.10"
			sn.Public = &SeenView{Addrs: []string{"198.51.100.7"}}
		}
		s.Names = append(s.Names, sn)
	}
	s.Notes = []string{"Le nom du serveur, un nom autodiscover et un nom autoconfig par domaine sont proposés d'office.",
		"La ligne de zmprov qui n'est pas un domaine est écartée."}
	s.Installed = &Installed{
		Commercial: &Commercial{Cert: cloneCert(deployed), KeyMatches: true, InService: true, Copyable: true},
		Deployed:   ptr(cloneCert(deployed)),
		Previous:   d.previousSets(),
	}
	s.Changes = &Changes{}
	for _, n := range proposed {
		if !slices.Contains(deployed.Names, n) {
			s.Changes.In = append(s.Changes.In, n)
		}
	}
	for _, n := range deployed.Names {
		if !slices.Contains(proposed, n) {
			s.Changes.Out = append(s.Changes.Out, n)
		}
	}
	kept := s
	kept.Names = slices.Clone(s.Names)
	d.summary = &kept
	return s, command, nil
}

// nextHour: the start of the next window at hour, in the server's time.
func nextHour(now time.Time, hour int) time.Time {
	l := now.Local()
	next := time.Date(l.Year(), l.Month(), l.Day(), hour, 0, 0, 0, l.Location())
	if !next.After(l) {
		next = next.AddDate(0, 0, 1)
	}
	return next.UTC()
}

func cloneCert(c Cert) Cert {
	c.Names = slices.Clone(c.Names)
	return c
}

func ptr[T any](v T) *T { return &v }

func demoRequest(format string, a ...any) *Error {
	return &Error{Status: http.StatusBadRequest, Reason: ReasonRequest, Message: fmt.Sprintf(format, a...)}
}

// demoCommand: an id of request, as the agent's.
func demoCommand() string {
	b := make([]byte, 9)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (d *Demo) State(ctx context.Context, c Caller) (State, error) {
	if err := d.judge(ctx, c); err != nil {
		return State{}, err
	}
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.settle(now)
	st := d.state
	if d.order != nil {
		op := d.order.operation(now)
		st.Operation = &op
	}
	if r := st.Restart; r != nil {
		cp := *r
		st.Restart = &cp
	}
	st.Renewal = cloneRenewal(d.renewal)
	if op := st.Operation; op != nil {
		cp := *op
		cp.Names, cp.Ports = slices.Clone(op.Names), slices.Clone(op.Ports)
		st.Operation = &cp
	}
	return st, nil
}

func (d *Demo) Events(ctx context.Context, c Caller) (Events, error) {
	if err := d.judge(ctx, c); err != nil {
		return Events{}, err
	}
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.settle(now)
	all := d.events
	if o := d.order; o != nil && !o.settled {
		all = append(o.written(now), all...)
	}
	all = all[:min(len(all), demoEvents)]
	out := make([]Event, len(all))
	for i, e := range all {
		e.Names = slices.Clone(e.Names)
		out[i] = e
	}
	return Events{List: out}, nil
}
