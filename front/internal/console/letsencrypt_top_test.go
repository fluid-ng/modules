// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
)

// ended is an order that ended without success a minute ago.
func ended(action, step, reason string) *acmeadmin.Operation {
	now := time.Now()
	return &acmeadmin.Operation{Command: leCommand, Action: action, Env: "production", Names: []string{mainServer},
		Started: now.Add(-2 * time.Minute), Ended: now.Add(-time.Minute), Step: step, Result: "error", Reason: reason,
		Message: "le message de l'agent"}
}

// top is the part of the page under its title.
func top(body string) string {
	return between(body, `<div id="suivi-haut" class="pile">`, `id="en-service"`)
}

// What the agent is doing, or how it ended, stands under the title, before the cards of the page,
// and the follow of the page brings it too.
func TestLetsEncryptTopOfPage(t *testing.T) {
	a := &stubACME{state: acmeadmin.State{Operation: &acmeadmin.Operation{Command: leCommand, Action: acmeadmin.ActionObtain,
		Started: time.Now(), Step: "challenge"}},
		events: acmeadmin.Events{List: []acmeadmin.Event{
			{Command: leCommand, Action: acmeadmin.ActionObtain, Step: "order", Result: "ok", Detail: "deuxième ligne"},
			{Command: leCommand, Action: acmeadmin.ActionObtain, Step: "key", Result: "ok", Detail: "première ligne"},
			{Command: "autre", Action: acmeadmin.ActionObtain, Step: "key", Detail: "ligne d'avant"},
		}}}
	h := leHarness(t, a)
	_, body := h.get(lePage)
	part := top(body)
	for _, want := range []string{`id="operation-en-cours"`, "<h2>Opération en cours</h2>", "défi", "première ligne", "deuxième ligne", "toutes les 2 s"} {
		if !strings.Contains(part, want) {
			t.Errorf("en cours : manque %q en haut : %s", want, part)
		}
	}
	if strings.Contains(part, "ligne d&#39;avant") || strings.Index(part, "première ligne") > strings.Index(part, "deuxième ligne") {
		t.Error("les étapes en cours : d'une autre commande, ou dans le désordre")
	}
	if strings.Index(body, `id="suivi-haut"`) > strings.Index(body, `class="sous"`) || !strings.Contains(body, `hx-select-oob="#suivi-haut"`) {
		t.Error("le haut n'est pas sous le titre, ou le suivi ne le reprend pas")
	}
	if _, fol := h.getFollow(lePage); !strings.Contains(fol, `id="operation-en-cours"`) {
		t.Error("le suivi ne rend pas le haut")
	}
	// Ended: the card of the end takes its place.
	op := ended(acmeadmin.ActionObtain, "end", "")
	op.Result, op.Message = "ok", ""
	a.state.Operation = op
	_, body = h.get(lePage)
	if part := top(body); !strings.Contains(part, `id="commande-finie"`) || strings.Contains(part, `id="operation-en-cours"`) ||
		strings.Count(body, `id="commande-finie"`) != 1 {
		t.Errorf("fin : %s", part)
	}
	// Another action that ended: said for a while.
	a.state.Operation = ended(acmeadmin.ActionTry, "challenge", acmeadmin.ReasonACME)
	_, body = h.get(lePage)
	if part := top(body); !strings.Contains(part, "<h2>Opération en échec</h2>") || !strings.Contains(part, "le message de l&#39;agent") {
		t.Errorf("essai en échec : %s", part)
	}
	h.later(otherEndShown)
	if _, body := h.get(lePage); strings.Contains(body, `id="operation-finie"`) {
		t.Error("la fin d'une action reste en haut")
	}
}

// A failed « Obtain » or « Renew » is said at the top, with what became of the certificate in
// service; a reload that failed after the deployment keeps the card of the certificate in place.
func TestLetsEncryptOrderFailedCard(t *testing.T) {
	a := &stubACME{}
	h := leHarness(t, a)
	card := func(op *acmeadmin.Operation, id string) string {
		t.Helper()
		a.state.Operation = op
		_, body := h.get(lePage)
		for _, other := range []string{"commande-echec", "commande-finie"} {
			if n := strings.Count(body, `id="`+other+`"`); n != map[bool]int{true: 1}[other == id] {
				t.Errorf("%s : %d fois (attendu %s)", other, n, id)
			}
		}
		return top(body)
	}
	const unchanged = "Le certificat en service n&#39;a pas changé."
	c := card(ended(acmeadmin.ActionObtain, "challenge", acmeadmin.ReasonACME), "commande-echec")
	for _, want := range []string{"<h2>Le certificat n&#39;a pas été obtenu</h2>", "défi", "le message de l&#39;agent", unchanged,
		`href="#controles">Refaire les contrôles</a>`} {
		if !strings.Contains(c, want) {
			t.Errorf("échec : manque %q : %s", want, c)
		}
	}
	if c := card(ended(acmeadmin.ActionRenew, "key", acmeadmin.ReasonGestures), "commande-echec"); !strings.Contains(c, "n&#39;a pas été renouvelé") {
		t.Errorf("renouvellement : %s", c)
	}
	for _, back := range []struct {
		to    string
		ok    bool
		words string
	}{
		{"previous", true, "le certificat qui était en service a été remis"},
		{"previous", false, "la remise du certificat qui était en service aussi"},
		{"self-signed", true, "un certificat auto-signé a été mis à la place"},
		{"self-signed", false, "la mise en place d&#39;un certificat auto-signé aussi"},
	} {
		op := ended(acmeadmin.ActionObtain, "deployment", acmeadmin.ReasonGestures)
		op.Cert, op.Rollback = "ab12", &acmeadmin.Rollback{To: back.to, OK: back.ok}
		if c := card(op, "commande-echec"); !strings.Contains(c, back.words) || strings.Contains(c, unchanged) {
			t.Errorf("retour %s %v : %s", back.to, back.ok, c)
		}
	}
	// A certificate obtained, not deployed: nothing is claimed.
	op := ended(acmeadmin.ActionObtain, "deployment", acmeadmin.ReasonGestures)
	op.Cert = "ab12"
	if c := card(op, "commande-echec"); strings.Contains(c, unchanged) || !strings.Contains(c, "avait été obtenu avant l&#39;échec") {
		t.Errorf("obtenu, non déployé : %s", c)
	}
	// The reload failed: the certificate is in place, no port was checked and none is accused.
	op = ended(acmeadmin.ActionObtain, "reload", acmeadmin.ReasonGestures)
	op.Cert, op.Message = "ab12", "zmpostfix reload : 1"
	c = card(op, "commande-finie")
	for _, want := range []string{"<h2>Certificat en place, le rechargement n&#39;est pas allé au bout</h2>", "zmpostfix reload : 1",
		`class="principal-btn">Recharger le proxy et le MTA</button>`} {
		if !strings.Contains(c, want) {
			t.Errorf("rechargement refusé : manque %q : %s", want, c)
		}
	}
	if strings.Contains(c, "pas présenté partout") || strings.Contains(c, "Ne le présentent pas") {
		t.Errorf("un port mis en cause sans vérification : %s", c)
	}
}
