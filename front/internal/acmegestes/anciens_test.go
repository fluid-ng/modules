// SPDX-License-Identifier: AGPL-3.0-or-later

package acmegestes

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/dialect"
)

// An agent that was not restarted since the update still sends the former names, and reads the answer in them.
func TestAnswerSpeaksTheLanguageOfTheRequest(t *testing.T) {
	g := &Gestures{Set: SetGestures}
	_, out := serve(t, g, `{"geste":"shell"}`)
	if !strings.Contains(out, `"erreur"`) || strings.Contains(out, `"error"`) {
		t.Errorf("a former request is answered in the former names: %s", out)
	}
	_, out = serve(t, g, `{"gesture":"shell"}`)
	if !strings.Contains(out, `"error"`) || strings.Contains(out, `"erreur"`) {
		t.Errorf("a present request in the present names: %s", out)
	}
	// The relaunch reads only the name of the gesture, in either language.
	rl := &Gestures{Set: SetRelance}
	if _, out = serve(t, rl, `{"geste":"shell"}`); !strings.Contains(out, `"erreur"`) {
		t.Errorf("%s", out)
	}
	if _, out = serve(t, rl, `{"gesture":"shell"}`); !strings.Contains(out, `"error"`) {
		t.Errorf("%s", out)
	}
	if _, out = serve(t, rl, `{"gesture":"reload","names":[]}`); !strings.Contains(out, "Unreadable request") {
		t.Errorf("another field is still refused: %s", out)
	}
}

// Every gesture of before is read as the one that took its place, with its fields.
func TestFormerGesturesAreRead(t *testing.T) {
	for former, present := range map[string]string{"demande": GestureRequest, "deployer": GestureDeploy, "revenir": GestureRevert, "etat": GestureState,
		"auto-signe": GestureSelf, "domaines": GestureDomains, "recharger": GestureReload, "redemarrer": GestureRestart} {
		var req Request
		if err := dialect.Unmarshal([]byte(`{"geste":"`+former+`","noms":["a.example.org"],"taille":3072,"jours":30,"certificat":"c","chaine":"x","empreinte":"f"}`),
			&req, dialect.Both, true); err != nil || req.Gesture != present || req.KeyBits != 3072 || req.Days != 30 || req.Certificate != "c" ||
			req.Chain != "x" || req.Fingerprint != "f" || len(req.Names) != 1 {
			t.Errorf("%s : %+v %v", former, req, err)
		}
	}
}

// The answer of before, read by the agent that was updated: what a deployment put back keeps its former words.
func TestFormerAnswerIsRead(t *testing.T) {
	var resp Response
	err := dialect.Unmarshal([]byte(`{"ok":false,"erreur":"x","retour":{"vers":"auto-signe","empreinte":"f","ok":true},"etapes":[{"commande":"zmcertmgr","code":1,"sortie":"o"}],`+
		`"etat":{"deploye":{"empreinte":"f","noms":["a"],"autres_noms":2,"emetteur":"i","debut":"2026-01-02T03:04:05Z","fin":"2027-01-02T03:04:05Z"},"precedents":[]}}`), &resp, dialect.Both, true)
	if err != nil || resp.Error != "x" || resp.Rollback == nil || resp.Rollback.To != RollbackSelf || resp.Steps[0].Command != "zmcertmgr" ||
		resp.State.Deployed.OtherNames != 2 || resp.State.Deployed.NotAfter.Year() != 2027 || resp.State.Previous == nil {
		t.Errorf("%+v %v", resp, err)
	}
}

// The whole answer, every field filled, is given in the names of before when the request spoke them: read
// strictly with those names alone, it comes back the same, and no name of now is left in it.
func TestWholeAnswerInTheFormerNames(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	ci := CertInfo{Fingerprint: "f", Names: []string{"a"}, OtherNames: 2, Issuer: "i", NotBefore: at, NotAfter: at.AddDate(1, 0, 0)}
	in := Response{OK: true, Error: "e", ID: "id", CSR: "csr",
		Steps:   []Step{{Command: "c", Code: 1, Output: "o"}},
		Daemons: []Daemon{{Name: "ldap", Running: true}}, Fingerprint: "f", Previous: "p",
		Rollback: &Rollback{To: RollbackSelf, Fingerprint: "f", OK: true},
		State:    &State{Commercial: &CommercialInfo{CertInfo: ci, KeyMatches: true, InService: true, Copyable: true, Reason: "r"}, Deployed: &ci, Previous: []CertInfo{ci}},
		Domains:  []string{"d"}, Skipped: 3}
	b, err := dialect.Marshal(in, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, now := range []string{`"error"`, `"steps"`, `"daemons"`, `"fingerprint"`, `"previous"`, `"rollback"`, `"state"`, `"domains"`,
		`"skipped"`, `"deployed"`, `"other_names"`, `"issuer"`, `"not_before"`, `"not_after"`, `"names"`, `"output"`, `"command"`, `"running"`, `"to"`, `"key_matches"`, `"in_service"`, `"copyable"`, `"reason"`} {
		if strings.Contains(string(b), now+":") {
			t.Errorf("%s left in the former answer: %s", now, b)
		}
	}
	var out Response
	if err := dialect.Unmarshal(b, &out, dialect.Former, true); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	if !reflect.DeepEqual(in, out) {
		t.Errorf("in  %+v\nout %+v\n%s", in, out, b)
	}
}
