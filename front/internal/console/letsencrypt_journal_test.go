// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
)

// One row per operation: the lines of a request are grouped, the oldest first, and the outcome is that of the end line.
func TestJournalGroupsByOperation(t *testing.T) {
	v := acmeView{Events: []acmeadmin.Event{ // as the agent gives them: the latest first
		{ID: "6", Command: "b", Action: acmeadmin.ActionObtain, Step: "end", Result: "ok"},
		{ID: "5", Command: "b", Action: acmeadmin.ActionObtain, Step: "verification", Result: "ok"},
		{ID: "4", Command: "b", Action: acmeadmin.ActionObtain, Step: "verification", Result: "error", Code: acmeadmin.ReasonCheck},
		{ID: "3", Action: "agent.start"},
		{ID: "2", Command: "a", Action: acmeadmin.ActionObtain, Step: "end", Result: "error", Code: acmeadmin.ReasonGestures},
		{ID: "1", Command: "a", Action: acmeadmin.ActionObtain, Step: "reload", Result: "error", Code: acmeadmin.ReasonGestures},
		{ID: "0b", Command: "a", Action: acmeadmin.ActionObtain, Step: "deployment", Result: "ok"},
		{ID: "0a", Command: "a", Action: acmeadmin.ActionObtain, Step: "request"},
	}}
	ops := v.Journal()
	if len(ops) != 3 {
		t.Fatalf("%d opérations", len(ops))
	}
	if o := ops[0]; o.Result != "ok" || o.Placed != "" || len(o.Steps) != 3 || o.First.ID != "4" {
		t.Errorf("une reprise qui a abouti : %+v", o)
	}
	if o := ops[1]; o.First.ID != "3" || o.Result != "" || len(o.Steps) != 1 {
		t.Errorf("une ligne sans commande : %+v", o)
	}
	if o := ops[2]; o.Result != "error" || o.First.Step != "request" || o.Retry ||
		o.Placed != "The certificate was deployed; the reload of the proxy or the MTA had failed." {
		t.Errorf("certificat posé, rechargement refusé : %+v", o)
	}
}

// A certificate deployed whose reload failed is said in place, with the reload offered on its row; the agent's text
// stays behind « détails ».
func TestJournalOffersTheReloadLeft(t *testing.T) {
	op := ended(acmeadmin.ActionObtain, "reload", acmeadmin.ReasonGestures)
	op.Cert, op.Rollback = strings.Repeat("ab", 32), nil
	a := &stubACME{command: leCommand, state: acmeadmin.State{Operation: op},
		events: acmeadmin.Events{List: []acmeadmin.Event{
			{Command: op.Command, Action: acmeadmin.ActionObtain, Step: "end", Result: "error", Code: acmeadmin.ReasonGestures},
			{Command: op.Command, Action: acmeadmin.ActionObtain, Step: "reload", Result: "error", Code: acmeadmin.ReasonGestures, Detail: "zmpostfix reload : 1"},
			{Command: op.Command, Action: acmeadmin.ActionObtain, Step: "deployment", Result: "ok"},
		}}}
	h := leHarness(t, a)
	_, body := h.get(lePage)
	_, journal, found := strings.Cut(body, `<table class="droits empile journal">`)
	if !found {
		t.Fatal("pas de journal")
	}
	journal, _, _ = strings.Cut(journal, "</table>")
	if n := strings.Count(journal, "<tr>"); n != 2 {
		t.Errorf("%d rangées, en-tête compris", n)
	}
	for _, want := range []string{"Le certificat est en place ; reste à recharger le proxy ou le MTA.", "Étapes : 3",
		"/letsencrypt/recharger", "Recharger le proxy et le MTA"} {
		if !strings.Contains(journal, want) {
			t.Errorf("manque %q : %s", want, journal)
		}
	}
	if !regexp.MustCompile(`<details><summary>détails</summary><p>zmpostfix reload : 1</p>`).MatchString(journal) {
		t.Errorf("le texte de l'agent : %s", journal)
	}
}

// A command writes an end line: without it, its steps say no success. A refusal and a failure are said.
func TestJournalWithoutAnEndLine(t *testing.T) {
	ev := func(cmd, step, result string) acmeadmin.Event {
		return acmeadmin.Event{ID: cmd + step, Command: cmd, Action: acmeadmin.ActionObtain, Step: step, Result: result}
	}
	cut := []acmeadmin.Event{ev("a", "key", "ok"), ev("a", "request", "")}
	running := ended(acmeadmin.ActionObtain, "key", "")
	running.Command, running.Ended = "a", time.Time{}
	for _, c := range []struct {
		name    string
		v       acmeView
		result  string
		cut     bool
		running bool
	}{
		{name: "request then key ok", v: acmeView{Events: cut}, cut: true},
		{name: "the same, the state read", v: acmeView{Events: cut, State: &acmeadmin.State{}}, cut: true},
		{name: "under way", v: acmeView{Events: cut, State: &acmeadmin.State{Operation: running}}, running: true},
		{name: "request alone", v: acmeView{Events: cut[1:]}, cut: true},
		{name: "a step alone", v: acmeView{Events: cut[:1]}, cut: true},
		{name: "refused", v: acmeView{Events: []acmeadmin.Event{ev("a", "request", "refused")}}, result: "refused"},
		{name: "a failed step", v: acmeView{Events: []acmeadmin.Event{ev("a", "order", "error"), ev("a", "request", "")}}, result: "error"},
		{name: "a drift alone", v: acmeView{Events: []acmeadmin.Event{ev("a", "drift", "ok")}}, result: "ok"},
		{name: "the agent's start", v: acmeView{Events: []acmeadmin.Event{{ID: "s", Action: "agent.start"}}}},
		{name: "a new file", v: acmeView{Events: []acmeadmin.Event{{ID: "j", Action: "journal.join"}}}},
	} {
		ops := c.v.Journal()
		if len(ops) != 1 || ops[0].Result != c.result || ops[0].Cut != c.cut || ops[0].Running != c.running {
			t.Errorf("%s : %+v", c.name, ops)
		}
	}
	// On the page, a command cut short has no green label.
	a := &stubACME{command: leCommand, events: acmeadmin.Events{List: cut}}
	h := leHarness(t, a)
	_, body := h.get(lePage)
	_, journal, _ := strings.Cut(body, `<table class="droits empile journal">`)
	journal, _, _ = strings.Cut(journal, "</table>")
	if !strings.Contains(journal, "interrompue, résultat inconnu") || strings.Contains(journal, `etiquette actif`) {
		t.Errorf("commande coupée : %s", journal)
	}
}
