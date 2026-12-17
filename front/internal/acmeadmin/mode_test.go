// SPDX-License-Identifier: AGPL-3.0-or-later

package acmeadmin

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acme"
)

// The mode goes by PUT, with the agent's body; 200 is its success, and the record answered must be
// in the mode asked. An unknown mode is refused before anything is sent.
func TestSetMode(t *testing.T) {
	f, c, _ := serve(t, nil)
	ctx := context.Background()
	answer := func(mode string) map[string]any {
		return map[string]any{"fenetre": acme.Window{Hour: 3, Hours: 1}, "renouvellement": &acme.Renewal{Cert: "aa",
			Env: "production", KeyBits: 2048, Names: []string{"mail.exemple.test", "b\x00"}, Mode: mode,
			ModeBy: &acme.Admin{Name: "admin@exemple.test\n", ID: "u1"}, ModeAt: at("2026-11-30T12:00:00Z")}}
	}
	f.set(withCommand(command, replyJSON(t, http.StatusOK, answer(ModeManual))))
	r, id, err := c.SetMode(ctx, caller, ModeManual)
	if err != nil || r.Mode != ModeManual || id != command || r.Names[1] != "b" || r.ModeBy.Name != "admin@exemple.test" {
		t.Fatalf("%+v, %q, %v", r, id, err)
	}
	var sent struct {
		Mode string `json:"mode"`
	}
	strictly(t, f.bodies[0], &sent)
	if q := f.seen[0]; q.Method != http.MethodPut || q.URL.Path != ModePath || q.Header.Get(TokenHeader) != token ||
		sent.Mode != ModeManual {
		t.Errorf("%s %s, %s", q.Method, q.URL.Path, f.bodies[0])
	}
	for name, a := range map[string]func(http.ResponseWriter, *http.Request){
		"202":                 replyJSON(t, http.StatusAccepted, answer(ModeManual)),
		"autre mode":          replyJSON(t, http.StatusOK, answer(ModeAuto)),
		"sans enregistrement": replyJSON(t, http.StatusOK, map[string]any{"fenetre": acme.Window{Hour: 3, Hours: 1}}),
		"pas un objet":        reply(http.StatusOK, "[]"),
	} {
		f.set(a)
		if _, _, err := c.SetMode(ctx, caller, ModeManual); ReasonOf(err) != ReasonAnswer {
			t.Errorf("%s : %v", name, err)
		}
	}
	f.set(withCommand(command, replyJSON(t, http.StatusConflict, map[string]string{"raison": "mode",
		"message": "il faut commander de nouveau"})))
	var refused *Error
	if _, id, err := c.SetMode(ctx, caller, ModeAuto); !errors.As(err, &refused) || refused.Reason != ReasonMode ||
		refused.Message != "il faut commander de nouveau" || id != command {
		t.Errorf("refusé : %q, %v", id, err)
	}
	sentBefore := len(f.seen)
	if _, _, err := c.SetMode(ctx, caller, "parfois"); ReasonOf(err) != ReasonRequest || len(f.seen) != sentBefore {
		t.Errorf("unknown mode: %v, %d requêtes", err, len(f.seen)-sentBefore)
	}
}

// The alert: in automatic, a failure, within 7 days of the end, and nothing stopped.
func TestRenewalAlert(t *testing.T) {
	now := at("2027-02-20T00:00:00Z")
	r := Renewal{Mode: ModeAuto, Failures: 1, NotAfter: at("2027-02-26T01:10:00Z")}
	if !r.Alert(now) {
		t.Error("pas d'alerte")
	}
	for name, change := range map[string]func(r *Renewal){
		"à la main":    func(r *Renewal) { r.Mode = ModeManual },
		"sans échec":   func(r *Renewal) { r.Failures = 0 },
		"à sept jours": func(r *Renewal) { r.NotAfter = now.Add(AlertBefore) },
		"en dérive":    func(r *Renewal) { r.Drift = &Drift{At: now, Cert: "bb"} },
		"retiré":       func(r *Renewal) { r.Withdrawn = now },
	} {
		cp := r
		change(&cp)
		if cp.Alert(now) {
			t.Errorf("%s : alerte", name)
		}
	}
}

// The demo's mode, with the agent's checks and lines: to the hand always, automatic only on a
// record neither drifted nor withdrawn, nothing without a record, one action at a time.
func TestDemoMode(t *testing.T) {
	clock := at("2026-11-30T12:00:00Z")
	d, rights := demoAt(t, &clock)
	ctx := context.Background()
	st, _ := d.State(ctx, caller)
	first := st.Renewal
	if first == nil || first.Mode != ModeAuto || first.Cert == "" || !slices.Equal(first.Typed, []string{"webmail.exemple.test"}) ||
		first.Unchecked != nil || !first.Due.After(first.NotBefore) || !first.Due.Before(first.NotAfter) || first.ModeBy == nil {
		t.Fatalf("enregistrement : %+v", first)
	}
	if _, _, err := d.SetMode(ctx, caller, "parfois"); ReasonOf(err) != ReasonRequest {
		t.Errorf("unknown mode: %v", err)
	}
	rights["installCertificate"] = false
	if _, _, err := d.SetMode(ctx, caller, ModeManual); ReasonOf(err) != ReasonRight {
		t.Errorf("sans droit : %v", err)
	}
	rights["installCertificate"] = true

	r, id, err := d.SetMode(ctx, caller, ModeManual)
	if err != nil || r.Mode != ModeManual || r.Cert != first.Cert || !r.ModeAt.Equal(clock) || len(id) != 18 {
		t.Fatalf("à la main : %+v, %q, %v", r, id, err)
	}
	ev, _ := d.Events(ctx, caller)
	if e := ev.List[0]; e.Step != "fin" || e.Result != "ok" || e.Command != id || e.Action != ActionMode || e.Cert != first.Cert ||
		!strings.HasPrefix(e.Detail, "de automatique à manuel ; à la main : à renouveler à partir du ") {
		t.Errorf("fin : %+v", e)
	}
	if e := ev.List[1]; e.Step != "demande" || e.Detail != "mode demandé : manuel" || e.Command != id || e.Cert != "" {
		t.Errorf("demande : %+v", e)
	}
	// What it gives is a copy; the state says the mode.
	r.Names[0] = "x"
	if st, _ := d.State(ctx, caller); st.Renewal.Mode != ModeManual || st.Renewal.Names[0] == "x" {
		t.Errorf("état : %+v", st.Renewal)
	}

	// Back to automatic past the due date: the renewal leaves at the next turn of the timer.
	d.ChangeRenewal(func(r *Renewal) *Renewal { r.Due = clock.Add(-time.Hour); return r })
	if _, _, err := d.SetMode(ctx, caller, ModeAuto); err != nil {
		t.Fatal(err)
	}
	if ev, _ := d.Events(ctx, caller); !strings.Contains(ev.List[0].Detail, "de manuel à automatique ; renouvellement prévu le ") ||
		!strings.HasSuffix(ev.List[0].Detail, " : l'échéance est passée, le renouvellement part au tour suivant de la minuterie") {
		t.Errorf("échéance passée : %s", ev.List[0].Detail)
	}

	// Drifted, then withdrawn: automatic refused, with its two lines; to the hand taken.
	for name, change := range map[string]func(r *Renewal){
		"dérive": func(r *Renewal) { r.Drift = &Drift{At: clock, Cert: "bb"} },
		"retiré": func(r *Renewal) { r.Drift, r.Withdrawn = nil, clock },
	} {
		d.ChangeRenewal(func(r *Renewal) *Renewal { change(r); r.Mode = ModeAuto; return r })
		var refused *Error
		_, id, err := d.SetMode(ctx, caller, ModeAuto)
		if !errors.As(err, &refused) || refused.Status != http.StatusConflict || refused.Reason != ReasonMode ||
			!strings.HasSuffix(refused.Message, "il faut commander de nouveau") {
			t.Errorf("%s : %v", name, err)
		}
		ev, _ := d.Events(ctx, caller)
		if e := ev.List[0]; e.Command != id || e.Step != "fin" || e.Result != "refuse" || e.Code != ReasonMode || e.Detail != refused.Message {
			t.Errorf("%s : %+v", name, e)
		}
		if r, _, err := d.SetMode(ctx, caller, ModeManual); err != nil || r.Mode != ModeManual {
			t.Errorf("%s, à la main : %+v, %v", name, r, err)
		}
	}

	// No record: nothing to choose.
	d.ChangeRenewal(func(*Renewal) *Renewal { return nil })
	if _, _, err := d.SetMode(ctx, caller, ModeManual); ReasonOf(err) != ReasonMode {
		t.Errorf("sans enregistrement : %v", err)
	}
	if st, _ := d.State(ctx, caller); st.Renewal != nil {
		t.Errorf("enregistrement : %+v", st.Renewal)
	}

	// "Obtenir" leaves a record in its mode, with its typed and unchecked names.
	s, _, err := d.Controls(ctx, caller, ControlsRequest{Env: EnvProduction, Names: []string{"webmail.exemple.test"}})
	if err != nil {
		t.Fatal(err)
	}
	chosen := []string{"mail.exemple.test", "webmail.exemple.test"}
	var unchecked []string
	for _, n := range s.Names {
		if n.Proposed && !slices.Contains(chosen, n.Name) {
			unchecked = append(unchecked, n.Name)
		}
	}
	if len(unchecked) == 0 {
		t.Fatalf("rien de décoché : %+v", s.Names)
	}
	if _, _, err := d.Order(ctx, caller, ActionObtain, OrderRequest{Summary: s.ID, Names: chosen, Mode: ModeManual}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.SetMode(ctx, caller, ModeAuto); ReasonOf(err) != ReasonBusy {
		t.Errorf("pendant la commande : %v", err)
	}
	clock = clock.Add(time.Minute)
	st, _ = d.State(ctx, caller)
	if r := st.Renewal; r == nil || r.Mode != ModeManual || r.Cert != st.Operation.Cert || !slices.Equal(r.Names, chosen) ||
		!slices.Equal(r.Typed, []string{"webmail.exemple.test"}) || !slices.Equal(r.Unchecked, unchecked) || r.Stopped() ||
		r.Env != EnvProduction {
		t.Fatalf("après « Obtenir » : %+v", st.Renewal)
	}

	// A self-signed certificate withdraws it.
	if _, _, err := d.Put(ctx, caller, ActionSelf, PutRequest{Days: 30}); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(10 * time.Second)
	if st, _ := d.State(ctx, caller); st.Renewal == nil || !st.Renewal.Withdrawn.Equal(st.Operation.Ended) {
		t.Errorf("après l'autosigné : %+v", st.Renewal)
	}
	if _, _, err := d.SetMode(ctx, caller, ModeAuto); ReasonOf(err) != ReasonMode {
		t.Errorf("retiré, automatique : %v", err)
	}
}
