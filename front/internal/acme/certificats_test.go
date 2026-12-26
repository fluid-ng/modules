// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

// lockFree fails when the lock of the actions is still held.
func lockFree(t *testing.T, a *Agent) {
	t.Helper()
	if !a.act.TryLock() {
		t.Fatal("verrou gardé")
	}
	a.act.Unlock()
}

// GET /certificats runs etat alone and gives what a withdrawal would put: the previous sets, and
// the names of the self-signed certificate, by the rule of POST /retirer. A reading writes nothing,
// and gives the lock back.
func TestReadCertificates(t *testing.T) {
	pa := newPutAgent(t, func(pa *putAgent) { pa.etat.Deployed.Names = []string{"autre.example.org", "Example.com"} })
	w := pa.do("GET", "/certificates", "jeton-essai", "")
	if w.Code != http.StatusOK || w.Header().Get(CommandHeader) == "" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for _, field := range []string{`"deployed":{`, `"previous":[{`, `"self_signed":{"names":[`, `"fingerprint":"` + pa.prevFP + `"`} {
		if !strings.Contains(w.Body.String(), field) {
			t.Errorf("%s absent : %s", field, w.Body)
		}
	}
	var ans CertificatesAnswer
	if err := json.Unmarshal(w.Body.Bytes(), &ans); err != nil {
		t.Fatal(err)
	}
	if d := ans.Deployed; d == nil || d.Fingerprint != pa.oldFP || !d.NotAfter.Equal(deployedEnd) {
		t.Errorf("déployé : %+v", d)
	}
	if p := ans.Previous; len(p) != 1 || p[0].Fingerprint != pa.prevFP || !slices.Equal(p[0].Names, []string{"example.com"}) ||
		!p[0].NotAfter.Equal(deployedEnd.AddDate(0, 1, 0)) {
		t.Errorf("précédents : %+v", p)
	}
	if s := ans.Self; !slices.Equal(s.Names, []string{"example.com", "autre.example.org"}) || s.Message != "" {
		t.Errorf("auto-signé : %+v", s)
	}
	if g := pa.gestures(); !slices.Equal(g, []string{acmegestes.GestureState}) {
		t.Errorf("gestes : %v", g)
	}
	if n := len(pa.lines(t)); n != 0 {
		t.Errorf("lecture écrite : %d lignes", n)
	}
	lockFree(t, pa.Agent)

	// Names that do not go to a self-signed certificate: no names, and the message that POST
	// /retirer would give.
	for name, change := range map[string]func(*putAgent){
		"sans déployé":   func(pa *putAgent) { pa.etat.Deployed = nil },
		"noms comptés":   func(pa *putAgent) { pa.etat.Deployed.OtherNames = 3 },
		"un seul compté": func(pa *putAgent) { pa.etat.Deployed.OtherNames = 1 },
		"sans noms":      func(pa *putAgent) { pa.etat.Deployed.Names = nil },
		"joker":          func(pa *putAgent) { pa.etat.Deployed.Names = []string{"*.example.org"} },
	} {
		pa := newPutAgent(t, change)
		w := pa.do("GET", "/certificates", "jeton-essai", "")
		var ans CertificatesAnswer
		if err := json.Unmarshal(w.Body.Bytes(), &ans); w.Code != http.StatusOK || err != nil {
			t.Fatalf("%s : %d %s", name, w.Code, w.Body)
		}
		_, ie := withdrawSelf(pa.etat.Deployed, pa.Rights.Server)
		if ans.Self.Names != nil || ie == nil || ans.Self.Message != ie.Error() || !strings.HasSuffix(ans.Self.Message, "nothing is done") {
			t.Errorf("%s : %+v", name, ans.Self)
		}
		if len(ans.Previous) != 1 {
			t.Errorf("%s : précédents %+v", name, ans.Previous)
		}
	}

	// No previous set: an empty list, not null.
	pa = newPutAgent(t, func(pa *putAgent) { pa.etat.Previous = nil })
	if w := pa.do("GET", "/certificates", "jeton-essai", ""); !strings.Contains(w.Body.String(), `"previous":[]`) {
		t.Errorf("sans précédent : %s", w.Body)
	}
}

func TestReadCertificatesRefusals(t *testing.T) {
	// Another action holds the lock: occupe, and no gesture.
	pa := newPutAgent(t, nil)
	pa.act.Lock()
	w := pa.do("GET", "/certificates", "jeton-essai", "")
	pa.act.Unlock()
	if rf := refusalOf(t, w); w.Code != http.StatusConflict || rf.Reason != ReasonBusy || len(pa.gestures()) != 0 {
		t.Errorf("occupé : %d %s %v", w.Code, w.Body, pa.gestures())
	}

	// etat fails, or gives nothing: 502 gestes, nothing written, the lock given back.
	for name, change := range map[string]func(*putAgent){
		"échec": func(pa *putAgent) { pa.etat = nil },
		"vide":  func(pa *putAgent) { pa.answers[acmegestes.GestureState] = `{"ok":true}` },
	} {
		pa := newPutAgent(t, change)
		w := pa.do("GET", "/certificates", "jeton-essai", "")
		rf := refusalOf(t, w)
		if w.Code != http.StatusBadGateway || rf.Reason != ReasonGestures || len(pa.lines(t)) != 0 {
			t.Errorf("%s : %d %s", name, w.Code, w.Body)
		}
		if name == "échec" && !strings.Contains(rf.Message, "zmcertmgr ne répond pas") ||
			name == "vide" && !strings.Contains(rf.Message, "returned nothing") {
			t.Errorf("%s : %q", name, rf.Message)
		}
		lockFree(t, pa.Agent)
	}

	// Without a token, or by another method: nothing runs.
	pa = newPutAgent(t, nil)
	if w := pa.do("GET", "/certificates", "", ""); w.Code != http.StatusUnauthorized || refusalOf(t, w).Reason != ReasonSession {
		t.Errorf("sans jeton : %d %s", w.Code, w.Body)
	}
	if w := pa.do("POST", "/certificates", "jeton-essai", "{}"); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST : %d", w.Code)
	}
	if len(pa.gestures()) != 0 {
		t.Errorf("gestes : %v", pa.gestures())
	}

	// The right to read: refused, written, and no gesture (the agent has none to send).
	m := newMailboxd(t, granting(infoOK, map[string]string{RightRead: `{"Body":{"CheckRightResponse":{"allow":false}}}`}))
	ta := newTestAgent(t, m)
	w = ta.do("GET", "/certificates", "jeton-essai", "")
	if rf := refusalOf(t, w); w.Code != http.StatusForbidden || rf.Reason != ReasonRight || rf.Right != RightRead {
		t.Fatalf("droit : %d %s", w.Code, w.Body)
	}
	lines := ta.lines(t)
	if e := lines[len(lines)-1]; e.Action != ActionRead || e.Result != ResultRefused || e.Admin == nil {
		t.Errorf("refus : %+v", e)
	}
}
