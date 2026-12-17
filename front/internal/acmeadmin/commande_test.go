// SPDX-License-Identifier: AGPL-3.0-or-later

package acmeadmin

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acme"
)

// agentOperation is the answer of an order, made of the agent's own type.
func agentOperation(action string, names ...string) acme.Operation {
	return acme.Operation{Command: command, Action: action, Env: "production", Names: names, Started: at("2026-11-30T12:00:00Z"),
		Step: "cle", Message: "en cours\x07"}
}

// Each action goes to its route, with the body the agent reads; 202 alone is a success, and the
// answer must be the operation of that action.
func TestOrder(t *testing.T) {
	f, c, _ := serve(t, nil)
	ctx := context.Background()
	req := OrderRequest{Summary: command, Names: []string{"mail.exemple.test", "webmail.exemple.test"}}
	for i, tc := range []struct{ action, path string }{
		{ActionTry, "/essai"}, {ActionObtain, "/obtenir"}, {ActionRenew, "/renouveler"},
	} {
		f.set(withCommand(command, replyJSON(t, http.StatusAccepted, agentOperation(tc.action, req.Names...))))
		op, id, err := c.Order(ctx, caller, tc.action, req)
		if err != nil || id != command || op.Action != tc.action || op.Command != command || !slices.Equal(op.Names, req.Names) ||
			op.Message != "en cours" || op.Step != "cle" {
			t.Fatalf("%s : %+v, %q, %v", tc.action, op, id, err)
		}
		var sent acme.ObtainBody
		strictly(t, f.bodies[i], &sent)
		if r := f.seen[i]; r.Method != http.MethodPost || r.URL.Path != tc.path || r.Header.Get(TokenHeader) != token ||
			r.Header.Get("Content-Type") != "application/json" || sent.Summary != command || !slices.Equal(sent.Names, req.Names) {
			t.Errorf("%s : %s %s, %s", tc.action, r.Method, r.URL.Path, f.bodies[i])
		}
	}
	for name, answer := range map[string]func(http.ResponseWriter, *http.Request){
		"200":           replyJSON(t, http.StatusOK, agentOperation(ActionObtain, "mail.exemple.test")),
		"autre action":  replyJSON(t, http.StatusAccepted, agentOperation(ActionTry, "mail.exemple.test")),
		"sans noms":     replyJSON(t, http.StatusAccepted, agentOperation(ActionObtain)),
		"pas un objet":  reply(http.StatusAccepted, "[]"),
		"corps tronqué": reply(http.StatusAccepted, `{"commande":`),
	} {
		f.set(answer)
		if _, _, err := c.Order(ctx, caller, ActionObtain, req); ReasonOf(err) != ReasonAnswer {
			t.Errorf("%s : %v", name, err)
		}
	}
	// A refusal keeps the agent's id of the request, for the audit.
	f.set(withCommand(command, replyJSON(t, http.StatusConflict, map[string]string{"raison": "recapitulatif", "message": "échu"})))
	if _, id, err := c.Order(ctx, caller, ActionObtain, req); ReasonOf(err) != ReasonSummary || id != command ||
		MessageOf(err) != "échu" {
		t.Errorf("refus : %q, %v", id, err)
	}
	// The other routes keep 200 as their success.
	f.set(replyJSON(t, http.StatusAccepted, agentState("")))
	if _, err := c.State(ctx, caller); ReasonOf(err) != ReasonAnswer {
		t.Errorf("état en 202 : %v", err)
	}
	// An action the console does not know, or a body the agent would not read, is not sent.
	sent := len(f.seen)
	if _, id, err := c.Order(ctx, caller, "certificate.acme.withdraw", req); ReasonOf(err) != ReasonRequest || id != "" {
		t.Errorf("unknown action: %q, %v", id, err)
	}
	long := OrderRequest{Summary: command}
	for i := range MaxNames {
		long.Names = append(long.Names, strings.Repeat("n", 40)+string(rune('a'+i%26))+".exemple.test")
	}
	if long.Fits() == nil || (OrderRequest{Summary: command, Names: long.Names[:50]}).Fits() != nil {
		t.Errorf("Fits : %v", long.Fits())
	}
	if _, _, err := c.Order(ctx, caller, ActionObtain, long); ReasonOf(err) != ReasonRequest {
		t.Errorf("trop long : %v", err)
	}
	if len(f.seen) != sent {
		t.Errorf("%d demandes envoyées en trop", len(f.seen)-sent)
	}
}

// An order is answered before it runs: the bound of a reading.
func TestOrderBound(t *testing.T) {
	f, c, _ := serve(t, nil)
	f.set(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		replyJSON(t, http.StatusAccepted, agentOperation(ActionObtain, "mail.exemple.test"))(w, r)
	})
	c.read, c.account, c.controls = 50*time.Millisecond, 5*time.Second, 5*time.Second
	req := OrderRequest{Summary: command, Names: []string{"mail.exemple.test"}}
	if _, _, err := c.Order(context.Background(), caller, ActionObtain, req); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("borne : %v", err)
	}
	c.read = 5 * time.Second
	if _, _, err := c.Order(context.Background(), caller, ActionObtain, req); err != nil {
		t.Errorf("dans sa borne : %v", err)
	}
}

// The body of an order has the agent's names.
func TestSameNamesOrder(t *testing.T) {
	if a, c := jsonNames(reflect.TypeOf(acme.ObtainBody{})), jsonNames(reflect.TypeOf(OrderRequest{})); !slices.Equal(a, c) {
		t.Errorf("agent %v, console %v", a, c)
	}
	if ActionTry != acme.ActionTry || ActionObtain != acme.ActionObtain || ActionRenew != acme.ActionRenew {
		t.Error("les actions diffèrent de celles de l'agent")
	}
}

// demoAt: the demo, at a clock the test moves, with every right.
func demoAt(t *testing.T, clock *time.Time) (*Demo, map[string]bool) {
	t.Helper()
	rights := map[string]bool{RightRead: true, "generateCSR": true, "installCertificate": true}
	d := NewDemo(*clock, func(_ context.Context, tok, right string) (bool, error) {
		if tok != token {
			return false, errors.New("jeton inconnu")
		}
		return rights[right], nil
	}, "mail.exemple.test")
	d.SetClock(func() time.Time { return *clock })
	return d, rights
}

// The demo's orders check what the agent checks, and move with the clock: the dry run stops after
// the chain and leaves the summary; "Obtenir" takes it, deploys, and the restart waits.
func TestDemoOrder(t *testing.T) {
	clock := at("2026-11-30T12:00:00Z")
	d, rights := demoAt(t, &clock)
	ctx := context.Background()
	before, err := d.State(ctx, caller)
	if err != nil {
		t.Fatal(err)
	}
	oldCert := before.Restart.Cert
	ev0, _ := d.Events(ctx, caller)
	s, _, err := d.Controls(ctx, caller, ControlsRequest{Env: EnvProduction, Names: []string{"webmail.exemple.test"}})
	if err != nil {
		t.Fatal(err)
	}
	ask := OrderRequest{Summary: s.ID, Names: []string{"mail.exemple.test", "WEBMAIL.exemple.test"}}
	obtain := ask
	obtain.Mode = ModeAuto
	// Refused before anything starts.
	for name, tc := range map[string]struct {
		action string
		r      OrderRequest
		reason string
	}{
		"action":          {"certificate.acme.withdraw", obtain, ReasonRequest},
		"sans noms":       {ActionObtain, OrderRequest{Summary: s.ID, Mode: ModeAuto}, ReasonRequest},
		"autre id":        {ActionObtain, OrderRequest{Summary: "r-2", Names: ask.Names, Mode: ModeAuto}, ReasonSummary},
		"non proposé":     {ActionObtain, OrderRequest{Summary: s.ID, Names: []string{"mail.exemple.test", "www.ailleurs.test"}, Mode: ModeAuto}, ReasonRequest},
		"deux fois":       {ActionObtain, OrderRequest{Summary: s.ID, Names: []string{"mail.exemple.test", "MAIL.exemple.test"}, Mode: ModeAuto}, ReasonRequest},
		"sans le serveur": {ActionObtain, OrderRequest{Summary: s.ID, Names: []string{"webmail.exemple.test"}, Mode: ModeAuto}, ReasonRequest},
		"sans mode":       {ActionObtain, ask, ReasonRequest},
		"mode inconnu":    {ActionRenew, OrderRequest{Summary: s.ID, Names: ask.Names, Mode: "parfois"}, ReasonRequest},
		"essai en mode":   {ActionTry, obtain, ReasonRequest},
		"compte d'essai":  {ActionTry, ask, ReasonNoAccount},
	} {
		if _, _, err := d.Order(ctx, caller, tc.action, tc.r); ReasonOf(err) != tc.reason {
			t.Errorf("%s : %v", name, err)
		}
	}
	rights["installCertificate"] = false
	if _, _, err := d.Order(ctx, caller, ActionObtain, obtain); RightOf(err) != "installCertificate" {
		t.Errorf("sans le droit : %v", err)
	}
	rights["installCertificate"] = true
	if st, _ := d.State(ctx, caller); st.Operation.Command != before.Operation.Command {
		t.Fatalf("une commande refusée a commencé : %+v", st.Operation)
	}

	// The dry run: the account of the tests, then the steps as the clock moves, the chain last.
	if _, _, err := d.Register(ctx, caller, Registration{Env: EnvTry, Terms: DemoTerms}); err != nil {
		t.Fatal(err)
	}
	op, id, err := d.Order(ctx, caller, ActionTry, ask)
	if err != nil || op.Command != id || op.Action != ActionTry || op.Env != EnvTry || op.Step != "cle" || !op.Ended.IsZero() ||
		!slices.Equal(op.Names, []string{"mail.exemple.test", "webmail.exemple.test"}) {
		t.Fatalf("essai : %+v, %v", op, err)
	}
	if _, _, err := d.Order(ctx, caller, ActionObtain, obtain); ReasonOf(err) != ReasonBusy {
		t.Errorf("pendant l'essai : %v", err)
	}
	if _, _, err := d.Controls(ctx, caller, ControlsRequest{Env: EnvProduction}); ReasonOf(err) != ReasonBusy {
		t.Errorf("contrôles pendant l'essai : %v", err)
	}
	clock = clock.Add(2500 * time.Millisecond)
	st, _ := d.State(ctx, caller)
	ev, _ := d.Events(ctx, caller)
	if st.Operation.Step != "defi" || !st.Operation.Ended.IsZero() || ev.List[0].Step != "commande" || ev.List[0].Command != id ||
		ev.List[2].Step != "demande" || len(ev.List) > demoEvents {
		t.Errorf("en cours : %+v ; %+v", st.Operation, ev.List[:3])
	}
	clock = clock.Add(10 * time.Second)
	st, _ = d.State(ctx, caller)
	ev, _ = d.Events(ctx, caller)
	if st.Operation.Result != "ok" || st.Operation.Ended.IsZero() || st.Operation.Step != "chaine" || st.Operation.Cert != "" ||
		ev.List[0].Step != "fin" || ev.List[1].Step != "chaine" || st.Restart.Cert != oldCert {
		t.Errorf("essai fini : %+v ; %+v", st.Operation, ev.List[:2])
	}

	// "Obtenir", on the summary the dry run left: it takes it, and deploys at its end.
	op, id, err = d.Order(ctx, caller, ActionObtain, obtain)
	if err != nil || op.Env != EnvProduction {
		t.Fatalf("obtenir : %+v, %v", op, err)
	}
	if _, _, err := d.Order(ctx, caller, ActionRenew, obtain); ReasonOf(err) != ReasonBusy {
		t.Errorf("pendant la commande : %v", err)
	}
	clock = clock.Add(time.Minute)
	if _, _, err := d.Order(ctx, caller, ActionRenew, obtain); ReasonOf(err) != ReasonSummary {
		t.Errorf("récapitulatif servi deux fois : %v", err)
	}
	st, _ = d.State(ctx, caller)
	ev, _ = d.Events(ctx, caller)
	if st.Operation.Command != id || st.Operation.Result != "ok" || st.Operation.Step != "verification" || st.Operation.Cert == "" ||
		st.Operation.Cert == oldCert || len(st.Operation.Ports) == 0 || st.Restart.Cert != st.Operation.Cert ||
		!st.Restart.Since.Equal(before.Restart.Since) || ev.List[0].Step != "fin" || ev.List[0].Cert != st.Operation.Cert {
		t.Errorf("obtenu : %+v ; %+v ; %+v", st.Operation, st.Restart, ev.List[0])
	}
	// Both orders are in the journal, once each.
	fins := 0
	for _, e := range ev.List {
		if e.Step == "fin" && (e.Command == id || e.Action == ActionTry) {
			fins++
		}
	}
	// The dry run writes 8 lines for two names, "Obtenir" 14 in production.
	if fins != 2 || len(ev.List) != min(len(ev0.List)+8+14, demoEvents) {
		t.Errorf("journal : %d fins, %d lignes", fins, len(ev.List))
	}
	// The next controls see the new certificate deployed, the old one as the previous.
	s, _, err = d.Controls(ctx, caller, ControlsRequest{Env: EnvProduction})
	if err != nil || s.Installed.Deployed.Fingerprint != st.Operation.Cert || s.Installed.Previous[0].Fingerprint != oldCert ||
		!strings.Contains(s.Installed.Deployed.Issuer, "O=Let's Encrypt") ||
		!slices.Equal(s.Installed.Deployed.Names, []string{"mail.exemple.test", "webmail.exemple.test"}) {
		t.Errorf("après : %+v, %v", s.Installed, err)
	}
	// What the state gives is a copy.
	st.Operation.Names[0] = "x"
	if st2, _ := d.State(ctx, caller); st2.Operation.Names[0] != "mail.exemple.test" {
		t.Error("l'opération de la démo changée par la page")
	}
	// A summary expires.
	clock = clock.Add(11 * time.Minute)
	if _, _, err := d.Order(ctx, caller, ActionRenew, OrderRequest{Summary: s.ID, Names: []string{"mail.exemple.test"}, Mode: ModeAuto}); ReasonOf(err) != ReasonSummary {
		t.Errorf("récapitulatif échu : %v", err)
	}
}

// The effects of the demo's orders, the state first to see them: "Obtenir" in the environment of the
// tests deploys a certificate of the tests, without the line of the history; with no restart
// waiting, the one it leaves expires with the certificate it replaced; the journal keeps 50 lines,
// while an order runs as after.
func TestDemoOrderEffects(t *testing.T) {
	clock := at("2026-11-30T12:00:00Z")
	d, _ := demoAt(t, &clock)
	ctx := context.Background()
	if _, _, err := d.Register(ctx, caller, Registration{Env: EnvTry, Terms: DemoTerms}); err != nil {
		t.Fatal(err)
	}
	s, _, err := d.Controls(ctx, caller, ControlsRequest{Env: EnvTry})
	if err != nil {
		t.Fatal(err)
	}
	var refused *Error
	if _, _, err := d.Order(ctx, caller, ActionObtain, OrderRequest{Summary: s.ID, Mode: ModeAuto}); !errors.As(err, &refused) ||
		refused.Reason != ReasonRequest || !strings.Contains(refused.Message, "0 noms choisis : de 1 à") {
		t.Errorf("sans noms : %v", err)
	}
	// LDAP and mailboxd serve the previous certificate until their restart, then the one deployed.
	if !s.ServedUntil.Equal(d.state.Restart.Expires) {
		t.Errorf("servi jusqu'au %v pendant l'attente", s.ServedUntil)
	}
	replaced := d.deployed
	d.state.Restart = nil
	if s, _, err = d.Controls(ctx, caller, ControlsRequest{Env: EnvTry}); err != nil || !s.ServedUntil.Equal(replaced.NotAfter) {
		t.Fatalf("sans redémarrage en attente : %v, %v", s.ServedUntil, err)
	}
	op, id, err := d.Order(ctx, caller, ActionObtain, OrderRequest{Summary: s.ID, Names: []string{"mail.exemple.test"}, Mode: ModeManual})
	if err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(time.Minute)
	st, _ := d.State(ctx, caller)
	if r := st.Restart; r == nil || r.Cert != st.Operation.Cert || !r.Expires.Equal(replaced.NotAfter) || r.Since.Before(op.Started) {
		t.Errorf("redémarrage : %+v", st.Restart)
	}
	ev, _ := d.Events(ctx, caller)
	for _, e := range ev.List {
		if e.Command == id && e.Step == "historique" {
			t.Error("historique en essai")
		}
	}
	s, _, err = d.Controls(ctx, caller, ControlsRequest{Env: EnvTry})
	if err != nil || s.Installed.Deployed.Issuer != "CN=(STAGING) Pseudo Plum E5,O=(STAGING) Let's Encrypt,C=US" ||
		s.Installed.Previous[0].Fingerprint != replaced.Fingerprint || !s.ServedUntil.Equal(replaced.NotAfter) {
		t.Fatalf("après : %+v, %v", s.Installed, err)
	}
	// Orders of 12 lines each, until the journal passes 50.
	for range 4 {
		if _, _, err := d.Order(ctx, caller, ActionObtain, OrderRequest{Summary: s.ID, Names: []string{"mail.exemple.test"}, Mode: ModeAuto}); err != nil {
			t.Fatal(err)
		}
		clock = clock.Add(9200 * time.Millisecond)
		ev, _ := d.Events(ctx, caller)
		if st, _ := d.State(ctx, caller); !st.Operation.Ended.IsZero() || len(ev.List) > demoEvents || ev.List[0].Step != "verification" {
			t.Fatalf("en cours : %d lignes, %+v", len(ev.List), ev.List[0])
		}
		clock = clock.Add(time.Second)
		ev, _ = d.Events(ctx, caller)
		if len(ev.List) > demoEvents || len(d.events) > demoEvents || ev.List[0].Step != "fin" {
			t.Fatalf("fini : %d lignes, %d gardées", len(ev.List), len(d.events))
		}
		if s, _, err = d.Controls(ctx, caller, ControlsRequest{Env: EnvTry}); err != nil {
			t.Fatal(err)
		}
	}
	if len(d.events) != demoEvents {
		t.Errorf("journal : %d lignes", len(d.events))
	}
}
