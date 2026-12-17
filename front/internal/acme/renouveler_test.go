// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// The manual renewal: the path of "Obtenir" under its own action. The dry run leaves the summary
// for it; the renewal spends it, for itself and for "Obtenir". Nothing is written under "Obtenir".
func TestRenew(t *testing.T) {
	ob := newObtainAgent(t, nil)
	if w, op := ob.start(t, "/essai", tryBody(summaryID, "example.com")); w.Code != http.StatusAccepted || op.Action != ActionTry {
		t.Fatalf("essai : %d %s", w.Code, w.Body)
	}
	if ob.summary == nil || ob.summary.id != summaryID {
		t.Fatalf("récapitulatif après l'essai : %+v", ob.summary)
	}
	chosenNames := []string{"example.com", "webmail.example.com"}
	w, op := ob.start(t, "/renouveler", orderBody(summaryID, "webmail.example.com", "example.com"))
	if w.Code != http.StatusAccepted || op.Action != ActionRenew || op.Env != EnvStaging || !slices.Equal(op.Names, chosenNames) ||
		op.Command != w.Header().Get(CommandHeader) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if ob.summary != nil {
		t.Errorf("récapitulatif encore là : %+v", ob.summary)
	}
	if !ob.act.TryLock() {
		t.Fatal("verrou gardé après la fin")
	}
	ob.act.Unlock()
	if d := ob.deployed(); len(d) != 1 || len(ob.relance.requests()) != 1 {
		t.Fatalf("deployer %d, recharger %d", len(d), len(ob.relance.requests()))
	}

	st := ob.status(t)
	if e := st.Operation; e == nil || e.Command != op.Command || e.Action != ActionRenew || e.Result != ResultOK ||
		e.Step != StepCheck || e.Cert == "" || e.Previous != fpDeployed {
		t.Fatalf("opération : %+v", e)
	}
	if r := st.Restart; r == nil || !r.Expires.Equal(servedEnd) {
		t.Errorf("redémarrage : %+v", r)
	}
	lines := ob.actionLines(t, ActionRenew)
	want := append(slices.Clone(orderSteps), StepBefore, StepDeploy, StepPending, StepReload, StepCheck, StepDone)
	if got := steps(lines); !slices.Equal(got, want) {
		t.Fatalf("étapes : %v", got)
	}
	for i, e := range lines {
		if e.Command != op.Command || e.Admin == nil || e.Admin.ID != adminID || (i > 0 && e.Result != ResultOK) ||
			(i > 0 && e.Env != EnvStaging) {
			t.Errorf("ligne %d : %+v", i, e)
		}
	}
	if e := lines[0]; e.Detail != `summary "r-essai"; 2 names chosen; mode automatique` {
		t.Errorf("demande : %+v", e)
	}
	if e := lines[len(lines)-1]; e.Cert != st.Operation.Cert ||
		!strings.HasPrefix(e.Detail, "deployed, reloaded and served on the reload's ports; LDAP and mailboxd wait for the window; ") {
		t.Errorf("fin : %+v", e)
	}
	if got := ob.actionLines(t, ActionObtain); len(got) != 0 {
		t.Errorf("lignes d'« Obtenir » : %+v", got)
	}

	// The summary is spent: a second renewal, or "Obtenir" after it, is refused with its fin line.
	for _, c := range []struct{ path, action string }{{"/renouveler", ActionRenew}, {"/obtenir", ActionObtain}} {
		before := len(ob.actionLines(t, c.action))
		w := ob.do("POST", c.path, "jeton-essai", orderBody(summaryID, "example.com"))
		ob.Wait()
		if rf := refusalOf(t, w); w.Code != http.StatusConflict || rf.Reason != ReasonSummary {
			t.Errorf("%s : %d %s", c.path, w.Code, w.Body)
		}
		lines := ob.actionLines(t, c.action)[before:]
		if !slices.Equal(steps(lines), []string{StepAsked, StepDone}) || lines[1].Result != ResultRefused ||
			lines[1].Code != ReasonSummary {
			t.Errorf("%s : %+v", c.path, lines)
		}
	}
	if len(ob.deployed()) != 1 {
		t.Errorf("deployer : %d", len(ob.deployed()))
	}
}

// In production, the renewal is counted for the limit of § 6.4, and refused at it, like "Obtenir":
// the summary is not spent.
func TestRenewProduction(t *testing.T) {
	ob := newObtainAgent(t, nil)
	ob.production(t)
	set := []string{"example.com", "webmail.example.com"}
	st := ob.loadState(t)
	for i := range SameSetMax - 1 {
		st.Issued = append(st.Issued, Issued{Names: slices.Clone(set), At: time.Now().Add(-time.Duration(i+1) * time.Hour)})
	}
	if err := ob.Store.Save(st); err != nil {
		t.Fatal(err)
	}
	before := time.Now()
	if w, _ := ob.start(t, "/renouveler", orderBody(summaryID, "webmail.example.com", "example.com")); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	lines := ob.actionLines(t, ActionRenew)
	want := append(slices.Clone(orderSteps), StepHistory, StepBefore, StepDeploy, StepPending, StepReload, StepCheck, StepDone)
	if got := steps(lines); !slices.Equal(got, want) {
		t.Fatalf("étapes : %v", got)
	}
	if e := lines[7]; e.Env != EnvProduction || e.Result != ResultOK || e.Detail != "counted against the limit of § 6.4" {
		t.Errorf("historique : %+v", e)
	}
	issued := ob.loadState(t).Issued
	if len(issued) != SameSetMax {
		t.Fatalf("historique : %+v", issued)
	}
	if last := issued[len(issued)-1]; !slices.Equal(last.Names, set) || last.At.Before(before) || last.At.After(time.Now()) {
		t.Errorf("renouvelé : %+v", last)
	}
	if len(ob.prod.Orders()) != 1 || len(ob.ca.Orders()) != 0 {
		t.Errorf("commandes : production %d, essai %d", len(ob.prod.Orders()), len(ob.ca.Orders()))
	}

	ob.summary = &summary{id: "r-2", expires: time.Now().Add(time.Minute), env: EnvProduction, keyBits: 2048,
		names: slices.Clone(summaryNames), servedUntil: servedEnd}
	w := ob.do("POST", "/renouveler", "jeton-essai", orderBody("r-2", "EXAMPLE.com", "webmail.example.com"))
	ob.Wait()
	if rf := refusalOf(t, w); w.Code != http.StatusConflict || rf.Reason != ReasonLimit ||
		!strings.HasPrefix(rf.Message, "Already 4 certificates for these names in 7 days") {
		t.Errorf("limite : %d %s", w.Code, w.Body)
	}
	if ob.summary == nil || ob.summary.id != "r-2" || len(ob.prod.Orders()) != 1 {
		t.Errorf("récapitulatif %+v, commandes %d", ob.summary, len(ob.prod.Orders()))
	}
	lines = ob.actionLines(t, ActionRenew)
	if e := lines[len(lines)-1]; e.Step != StepDone || e.Result != ResultRefused || e.Code != ReasonLimit || e.Env != EnvProduction ||
		!slices.Equal(e.Names, set) {
		t.Errorf("fin : %+v", e)
	}
}

// What refuses a renewal is what refuses "Obtenir", written under its own action; and the rights
// to act. Nothing is asked of the gestures, and the summary stays.
func TestRenewRefusals(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(*obtainAgent)
		body   string
		code   int
		reason string
		lines  bool // the demande and fin lines are written
	}{
		{"corps illisible", nil, `{"recapitulatif":1}`, 400, ReasonRequest, false},
		{"aucun nom", nil, orderBody(summaryID), 400, ReasonRequest, false},
		{"occupé", func(ob *obtainAgent) { ob.act.Lock() }, orderBody(summaryID, "example.com"), 409, ReasonBusy, false},
		{"autre récapitulatif", nil, orderBody("r-autre", "example.com"), 409, ReasonSummary, true},
		{"nom non proposé", nil, orderBody(summaryID, "example.com", "autre.example.com"), 400, ReasonRequest, true},
		{"sans le serveur", nil, orderBody(summaryID, "webmail.example.com"), 400, ReasonRequest, true},
		{"sans compte", func(ob *obtainAgent) { ob.summary.env = EnvProduction }, orderBody(summaryID, "example.com"), 409,
			ReasonNoAccount, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			ob := newObtainAgent(t, nil)
			if c.change != nil {
				c.change(ob)
			}
			kept := ob.summary
			w := ob.do("POST", "/renouveler", "jeton-essai", c.body)
			ob.Wait()
			if rf := refusalOf(t, w); w.Code != c.code || rf.Reason != c.reason {
				t.Errorf("%d %s", w.Code, w.Body)
			}
			lines := ob.actionLines(t, ActionRenew)
			switch {
			case !c.lines && len(lines) != 0:
				t.Errorf("lignes : %+v", lines)
			case c.lines && (!slices.Equal(steps(lines), []string{StepAsked, StepDone}) || lines[1].Code != c.reason ||
				lines[1].Result != map[bool]string{true: ResultRefused, false: ResultError}[c.code == 409]):
				t.Errorf("lignes : %+v", lines)
			}
			if len(ob.gestes.requests()) != 0 || ob.summary != kept || ob.lastOperation() != nil {
				t.Errorf("gestes, récapitulatif %+v, opération %+v", ob.summary, ob.lastOperation())
			}
		})
	}
	t.Run("droits", func(t *testing.T) {
		ob := newObtainAgent(t, nil)
		m := newMailboxd(t, granting(infoOK, map[string]string{RightInstall: `{"Body":{"CheckRightResponse":{"allow":false}}}`}))
		ob.Rights = m.rights(t)
		w := ob.do("POST", "/renouveler", "jeton-essai", orderBody(summaryID, "example.com"))
		ob.Wait()
		if rf := refusalOf(t, w); w.Code != http.StatusForbidden || rf.Reason != ReasonRight || rf.Right != RightInstall {
			t.Errorf("%d %s", w.Code, w.Body)
		}
		if len(ob.gestes.requests()) != 0 || ob.lastOperation() != nil || ob.summary == nil {
			t.Errorf("gestes, opération %+v", ob.lastOperation())
		}
	})
}
