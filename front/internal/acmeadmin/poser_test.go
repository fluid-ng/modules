// SPDX-License-Identifier: AGPL-3.0-or-later

package acmeadmin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acme"
)

// The window goes by PUT, with the agent's body; 200 is its success, and the window answered must
// be the one asked.
func TestSetWindow(t *testing.T) {
	f, c, _ := serve(t, nil)
	ctx := context.Background()
	want := Window{Hour: 22, Hours: 2}
	f.set(withCommand(command, replyJSON(t, http.StatusOK, map[string]any{"fenetre": acme.Window{Hour: 22, Hours: 2}})))
	got, id, err := c.SetWindow(ctx, caller, want)
	if err != nil || got != want || id != command {
		t.Fatalf("%+v, %q, %v", got, id, err)
	}
	var sent acme.Window
	strictly(t, f.bodies[0], &sent)
	if r := f.seen[0]; r.Method != http.MethodPut || r.URL.Path != WindowPath || r.Header.Get(TokenHeader) != token ||
		sent != (acme.Window{Hour: 22, Hours: 2}) {
		t.Errorf("%s %s, %s", r.Method, r.URL.Path, f.bodies[0])
	}
	for name, answer := range map[string]func(http.ResponseWriter, *http.Request){
		"202":           replyJSON(t, http.StatusAccepted, map[string]any{"fenetre": acme.Window{Hour: 22, Hours: 2}}),
		"autre fenêtre": replyJSON(t, http.StatusOK, map[string]any{"fenetre": acme.Window{Hour: 22, Hours: 1}}),
		"sans fenêtre":  reply(http.StatusOK, `{}`),
		"pas un objet":  reply(http.StatusOK, "[]"),
	} {
		f.set(answer)
		if _, _, err := c.SetWindow(ctx, caller, want); ReasonOf(err) != ReasonAnswer {
			t.Errorf("%s : %v", name, err)
		}
	}
	f.set(withCommand(command, replyJSON(t, http.StatusConflict, map[string]string{"raison": "occupe", "message": "occupé"})))
	if _, id, err := c.SetWindow(ctx, caller, want); ReasonOf(err) != ReasonBusy || id != command {
		t.Errorf("occupé : %q, %v", id, err)
	}
	for _, w := range []Window{{-1, 1}, {24, 1}, {3, 0}, {3, 5}} {
		if w.Check() == nil {
			t.Errorf("%+v acceptée", w)
		}
	}
	for _, w := range []Window{{0, 1}, {23, 4}} {
		if err := w.Check(); err != nil {
			t.Errorf("%+v : %v", w, err)
		}
	}
}

// The actions run in the background: each to its route, an empty object for the restart and the
// reload, the names, life and size of the self-signed; 202 alone is a success, and the operation
// must be of the action asked.
func TestPut(t *testing.T) {
	f, c, _ := serve(t, nil)
	ctx := context.Background()
	self := PutRequest{Names: []string{"mail.exemple.test", "webmail.exemple.test"}, Days: 30, KeyBits: 3072}
	for i, tc := range []struct {
		action, path string
		req          PutRequest
		body         string
	}{
		{ActionRestart, "/redemarrer", PutRequest{}, `{}`},
		{ActionReload, "/recharger", PutRequest{}, `{}`},
		{ActionSelf, "/autosigne", self, `{"noms":["mail.exemple.test","webmail.exemple.test"],"jours":30,"taille":3072}`},
	} {
		f.set(withCommand(command, replyJSON(t, http.StatusAccepted, agentOperation(tc.action, self.Names...))))
		op, id, err := c.Put(ctx, caller, tc.action, tc.req)
		if err != nil || id != command || op.Action != tc.action || op.Message != "en cours" {
			t.Fatalf("%s : %+v, %q, %v", tc.action, op, id, err)
		}
		if r := f.seen[i]; r.Method != http.MethodPost || r.URL.Path != tc.path || r.Header.Get(TokenHeader) != token ||
			strings.TrimSpace(f.bodies[i]) != tc.body {
			t.Errorf("%s : %s %s, %s", tc.action, r.Method, r.URL.Path, f.bodies[i])
		}
	}
	for name, answer := range map[string]func(http.ResponseWriter, *http.Request){
		"200":          replyJSON(t, http.StatusOK, agentOperation(ActionSelf, "mail.exemple.test")),
		"autre action": replyJSON(t, http.StatusAccepted, agentOperation(ActionReload, "mail.exemple.test")),
		"sans noms":    replyJSON(t, http.StatusAccepted, agentOperation(ActionSelf)),
		"pas un objet": reply(http.StatusAccepted, "[]"),
	} {
		f.set(answer)
		if _, _, err := c.Put(ctx, caller, ActionSelf, self); ReasonOf(err) != ReasonAnswer {
			t.Errorf("%s : %v", name, err)
		}
	}
	// The restart and the reload carry no names: an operation without them is theirs.
	f.set(replyJSON(t, http.StatusAccepted, agentOperation(ActionRestart)))
	if _, _, err := c.Put(ctx, caller, ActionRestart, PutRequest{}); err != nil {
		t.Errorf("redémarrage sans noms : %v", err)
	}
	f.set(withCommand(command, replyJSON(t, http.StatusConflict, map[string]string{"raison": "occupe", "message": "occupé"})))
	if _, id, err := c.Put(ctx, caller, ActionReload, PutRequest{}); ReasonOf(err) != ReasonBusy || id != command {
		t.Errorf("occupé : %q, %v", id, err)
	}
	// An action the console does not know, a body the agent would not read: nothing is sent.
	sent := len(f.seen)
	for _, tc := range []struct {
		action string
		req    PutRequest
	}{
		{ActionWindow, PutRequest{}}, {"certificate.acme.withdraw", PutRequest{}}, {ActionObtain, PutRequest{}},
		{ActionRestart, PutRequest{Names: []string{"mail.exemple.test"}}}, {ActionReload, PutRequest{Days: 30}},
		{ActionRestart, PutRequest{KeyBits: 2048}},
	} {
		if _, id, err := c.Put(ctx, caller, tc.action, tc.req); ReasonOf(err) != ReasonRequest || id != "" {
			t.Errorf("%s %+v : %q, %v", tc.action, tc.req, id, err)
		}
	}
	if len(f.seen) != sent {
		t.Errorf("%d demandes envoyées en trop", len(f.seen)-sent)
	}
	long := PutRequest{}
	for i := range MaxNames {
		long.Names = append(long.Names, strings.Repeat("n", 40)+string(rune('a'+i%26))+string(rune('a'+i/26))+".exemple.test")
	}
	if long.Fits() == nil || (PutRequest{Names: long.Names[:50], Days: MaxSelfDays, KeyBits: 4096}).Fits() != nil {
		t.Errorf("Fits : %v", long.Fits())
	}
}

// These actions are answered before they run: the bound of a reading.
func TestPutBound(t *testing.T) {
	f, c, _ := serve(t, nil)
	f.set(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		if r.Method == http.MethodPut {
			replyJSON(t, http.StatusOK, map[string]any{"fenetre": acme.Window{Hour: 3, Hours: 1}})(w, r)
			return
		}
		replyJSON(t, http.StatusAccepted, agentOperation(ActionReload))(w, r)
	})
	c.read, c.account, c.controls = 50*time.Millisecond, 5*time.Second, 5*time.Second
	ctx := context.Background()
	if _, _, err := c.SetWindow(ctx, caller, Window{Hour: 3, Hours: 1}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("fenêtre : %v", err)
	}
	if _, _, err := c.Put(ctx, caller, ActionReload, PutRequest{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("rechargement : %v", err)
	}
	c.read = 5 * time.Second
	if _, _, err := c.SetWindow(ctx, caller, Window{Hour: 3, Hours: 1}); err != nil {
		t.Errorf("fenêtre dans sa borne : %v", err)
	}
	if _, _, err := c.Put(ctx, caller, ActionReload, PutRequest{}); err != nil {
		t.Errorf("rechargement dans sa borne : %v", err)
	}
}

// The body of these actions has the agent's names, and the actions are the agent's.
func TestSamePutNames(t *testing.T) {
	if got := jsonNames(reflect.TypeOf(PutRequest{})); !slices.Equal(got, []string{"empreinte", "jours", "noms", "taille", "vers"}) {
		t.Errorf("corps : %v", got)
	}
	if a, c := jsonNames(reflect.TypeOf(acme.Window{})), jsonNames(reflect.TypeOf(Window{})); !slices.Equal(a, c) {
		t.Errorf("fenêtre : agent %v, console %v", a, c)
	}
	if ActionWindow != acme.ActionWindow || ActionRestart != acme.ActionRestart || ActionReload != acme.ActionReload ||
		ActionSelf != acme.ActionSelf || ActionWithdraw != acme.ActionWithdraw || ToPrevious != acme.ToPrevious ||
		ToSelf != acme.ToSelf {
		t.Error("les actions diffèrent de celles de l'agent")
	}
}

// The demo's window: the agent's bounds, its right, one action at a time, and its two lines.
func TestDemoWindow(t *testing.T) {
	clock := at("2026-11-30T12:00:00Z")
	d, rights := demoAt(t, &clock)
	ctx := context.Background()
	if _, _, err := d.SetWindow(ctx, caller, Window{Hour: 24, Hours: 1}); ReasonOf(err) != ReasonRequest {
		t.Errorf("hors bornes : %v", err)
	}
	rights["installCertificate"] = false
	if _, _, err := d.SetWindow(ctx, caller, Window{Hour: 22, Hours: 2}); ReasonOf(err) != ReasonRight {
		t.Errorf("sans droit : %v", err)
	}
	rights["installCertificate"] = true
	w, id, err := d.SetWindow(ctx, caller, Window{Hour: 22, Hours: 2})
	if err != nil || w != (Window{Hour: 22, Hours: 2}) || len(id) != 18 {
		t.Fatalf("%+v, %q, %v", w, id, err)
	}
	st, _ := d.State(ctx, caller)
	ev, _ := d.Events(ctx, caller)
	if st.Window != w || len(ev.List) < 2 || ev.List[0].Step != "fin" || ev.List[0].Detail != "de 03:00 pour 1 h à 22:00 pour 2 h" ||
		ev.List[1].Step != "demande" || ev.List[1].Detail != "fenêtre demandée : 22:00 pour 2 h" || ev.List[0].Command != id ||
		ev.List[0].Action != ActionWindow {
		t.Errorf("état %+v, journal %+v", st.Window, ev.List[:2])
	}
	// Two lines a window: the journal keeps its bound.
	for i := range 30 {
		if _, _, err := d.SetWindow(ctx, caller, Window{Hour: i % 24, Hours: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if ev, _ := d.Events(ctx, caller); len(d.events) != demoEvents || len(ev.List) != demoEvents {
		t.Errorf("journal : %d lignes", len(d.events))
	}
	if _, _, err := d.Put(ctx, caller, ActionReload, PutRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.SetWindow(ctx, caller, Window{Hour: 1, Hours: 1}); ReasonOf(err) != ReasonBusy {
		t.Errorf("pendant une action : %v", err)
	}
}

// The demo's other actions check what the agent checks; the self-signed deploys, signed by the
// authority of Zimbra, and its restart waits; « Maintenant » clears that wait; the reload changes
// neither.
func TestDemoPut(t *testing.T) {
	clock := at("2026-11-30T12:00:00Z")
	d, rights := demoAt(t, &clock)
	ctx := context.Background()
	var many []string
	for i := range MaxNames {
		many = append(many, fmt.Sprintf("n%d.exemple.test", i))
	}
	for _, tc := range []struct {
		action string
		req    PutRequest
		want   string
	}{
		{ActionSelf, PutRequest{Names: many}, "plus de 100 noms"},
		{ActionObtain, PutRequest{}, "action inconnue"},
		{ActionRestart, PutRequest{Days: 30}, "un objet vide"},
		{ActionSelf, PutRequest{Names: []string{"*.exemple.test"}}, "sans joker"},
		{ActionSelf, PutRequest{Names: []string{"webmail.exemple.test", "WEBMAIL.exemple.test"}}, "deux fois"},
		{ActionSelf, PutRequest{Days: MaxSelfDays + 1}, "de 1 à 3650"},
		{ActionSelf, PutRequest{Days: -1}, "de 1 à 3650"},
		{ActionSelf, PutRequest{KeyBits: 1024}, "2048, 3072 ou 4096"},
	} {
		var refused *Error
		if _, _, err := d.Put(ctx, caller, tc.action, tc.req); !errors.As(err, &refused) || refused.Reason != ReasonRequest ||
			!strings.Contains(refused.Message, tc.want) {
			t.Errorf("%s %+v : %v", tc.action, tc.req, err)
		}
	}
	rights["installCertificate"] = false
	if _, _, err := d.Put(ctx, caller, ActionReload, PutRequest{}); ReasonOf(err) != ReasonRight {
		t.Errorf("sans droit : %v", err)
	}
	rights["installCertificate"] = true
	if _, _, err := d.Put(ctx, caller, ActionSelf, PutRequest{Names: many[:99]}); err != nil {
		t.Errorf("99 noms et le serveur : %v", err)
	}
	clock = clock.Add(10 * time.Second)
	d.State(ctx, caller) // the effects of the one before
	before := d.deployed
	op, id, err := d.Put(ctx, caller, ActionSelf, PutRequest{Names: []string{"Webmail.exemple.test", "MAIL.exemple.test"}, Days: 30})
	if err != nil || op.Action != ActionSelf || !slices.Equal(op.Names, []string{"mail.exemple.test", "webmail.exemple.test"}) ||
		!op.Ended.IsZero() || op.Step == "fin" {
		t.Fatalf("%+v, %v", op, err)
	}
	if _, _, err := d.Put(ctx, caller, ActionRestart, PutRequest{}); ReasonOf(err) != ReasonBusy {
		t.Errorf("deux actions : %v", err)
	}
	clock = clock.Add(10 * time.Second)
	st, _ := d.State(ctx, caller)
	o := st.Operation
	if o == nil || o.Command != id || o.Result != "ok" || o.Step != "verification" || o.Previous != before.Fingerprint || o.Cert == before.Fingerprint ||
		len(o.Ports) != 8 || o.Ports[0].Port != 443 {
		t.Fatalf("fini : %+v", o)
	}
	if d.deployed.Issuer != "CN=mail.exemple.test,OU=Zimbra Collaboration Server" || !d.deployed.NotAfter.Equal(op.Started.AddDate(0, 0, 30)) ||
		d.previous.Fingerprint != before.Fingerprint {
		t.Errorf("déployé : %+v", d.deployed)
	}
	if r := st.Restart; r == nil || r.Cert != o.Cert {
		t.Fatalf("redémarrage : %+v", st.Restart)
	}
	ev, _ := d.Events(ctx, caller)
	var steps []string
	for _, e := range slices.Backward(ev.List) {
		if e.Command == id {
			steps = append(steps, e.Step)
			if e.Step == "fin" && e.Cert != o.Cert || e.Step == "etat" && e.Cert != "" {
				t.Errorf("ligne %s : certificat %q", e.Step, e.Cert)
			}
		}
	}
	if !slices.Equal(steps, []string{"demande", "etat", "avant", "autosigne", "attente", "rechargement", "verification", "fin"}) {
		t.Errorf("lignes : %v", steps)
	}
	// The reload leaves the restart waiting, and deploys nothing.
	deployed := d.deployed.Fingerprint
	if _, _, err := d.Put(ctx, caller, ActionReload, PutRequest{}); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(10 * time.Second)
	st, _ = d.State(ctx, caller)
	if st.Restart == nil || st.Operation.Action != ActionReload || st.Operation.Previous != "" || d.deployed.Fingerprint != deployed ||
		!strings.Contains(st.Operation.Message+lastDetail(ctx, d), "attend déjà la fenêtre") {
		t.Errorf("rechargement : %+v, %+v", st.Operation, st.Restart)
	}
	// « Maintenant » ends the wait; before, LDAP and mailboxd serve the certificate replaced.
	_, now, err := d.Put(ctx, caller, ActionRestart, PutRequest{})
	if err != nil {
		t.Fatal(err)
	}
	st, _ = d.State(ctx, caller)
	if st.Restart == nil || !st.Operation.Ended.IsZero() {
		t.Errorf("pendant le redémarrage : %+v", st.Restart)
	}
	clock = clock.Add(10 * time.Second)
	ev, _ = d.Events(ctx, caller)
	for _, e := range ev.List {
		if e.Command == now && e.Step == "avant" && !strings.Contains(e.Detail, "389 "+before.Fingerprint) {
			t.Errorf("avant : %s", e.Detail)
		}
	}
	st, _ = d.State(ctx, caller)
	if st.Restart != nil || st.Operation.Result != "ok" || st.Operation.Previous != "" || len(st.Operation.Ports) != 9 ||
		st.Operation.Ports[0].Port != 389 || d.deployed.Fingerprint != deployed {
		t.Errorf("redémarré : %+v, %+v", st.Operation, st.Restart)
	}
}

// lastDetail: the details of the lines of the last operation, joined.
func lastDetail(ctx context.Context, d *Demo) string {
	ev, _ := d.Events(ctx, caller)
	if len(ev.List) == 0 {
		return ""
	}
	var out []string
	for _, e := range ev.List {
		if e.Command == ev.List[0].Command {
			out = append(out, e.Detail)
		}
	}
	return strings.Join(out, " ; ")
}
