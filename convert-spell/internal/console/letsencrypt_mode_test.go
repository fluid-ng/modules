// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/admin/demo"
)

const leMode = lePage + "/mode"

// renewalCard: the card of the renewal, in a page.
func renewalCard(body string) string {
	return between(body, `id="renouvellement"`, "<h2>Contrôler avant une commande</h2>")
}

// leRenewal: the record of a certificate of the agent in automatic, chosen by an administrator,
// renewed in 30 days, ending in 60.
func leRenewal(now time.Time) *acmeadmin.Renewal {
	return &acmeadmin.Renewal{Cert: strings.Repeat("ef", 32), Env: acmeadmin.EnvProduction, KeyBits: 2048,
		Names: []string{mainServer, "webmail.exemple.test"}, Typed: []string{"webmail.exemple.test"},
		Unchecked: []string{"autodiscover.exemple.test"}, NotBefore: now.Add(-30 * 24 * time.Hour),
		NotAfter: now.Add(60 * 24 * time.Hour), Mode: acmeadmin.ModeAuto,
		ModeBy: &acmeadmin.Admin{Name: "admin@exemple.test", ID: "u1"}, ModeAt: now.Add(-30 * 24 * time.Hour),
		Due: now.Add(30 * 24 * time.Hour), Look: now.Add(6 * time.Hour)}
}

// The card of the renewal, in each of its states: none, automatic, taken over, by hand, failing,
// expired, drifted, withdrawn; its forms stand outside the part the page reads again.
func TestLetsEncryptRenewalCard(t *testing.T) {
	now := time.Now()
	a := &stubACME{state: acmeadmin.State{Window: acmeadmin.Window{Hour: 3, Hours: 1}}}
	h := leHarness(t, a)
	page := func(change func(r *acmeadmin.Renewal)) (string, string) {
		t.Helper()
		if change != nil {
			r := leRenewal(now)
			change(r)
			a.state.Renewal = r
		}
		_, body := h.get(lePage)
		return body, renewalCard(body)
	}
	check := func(name, card string, want, not []string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(card, w) {
				t.Errorf("%s : manque %q\n%s", name, w, card)
			}
		}
		for _, w := range not {
			if strings.Contains(card, w) {
				t.Errorf("%s : %q de trop\n%s", name, w, card)
			}
		}
	}
	r := leRenewal(now)
	alert := `id="alerte-renouvellement"`

	_, card := page(nil)
	check("sans enregistrement", card, []string{"Aucun certificat de l&#39;agent n&#39;est enregistré pour son renouvellement."},
		[]string{"<form", "<dl"})

	body, card := page(func(*acmeadmin.Renewal) {})
	check("automatique", card, []string{
		`<code class="empreinte" title="` + r.Cert + `">efefefefefefefef…</code> (production), jusqu&#39;au ` + dateHour(r.NotAfter),
		`<span class="sous">` + mainServer + `, webmail.exemple.test</span>`,
		"<dt>Mode</dt><dd>automatique, choisi par admin@exemple.test, le " + dateHour(r.ModeAt) + "</dd>",
		"<dt>Échéance</dt><dd>renouvellement prévu le " + dateHour(r.Due) + "</dd>",
		"<dt>Saisis</dt><dd>webmail.exemple.test<br>", "<dt>Décochés</dt><dd>autodiscover.exemple.test<br>",
		`action="` + leMode + `"`, `<input type="hidden" name="mode" value="manuel">`, ">Passer à la main</button>",
	}, []string{"<dt>Repris</dt>", "<dt>Échecs</dt>", "Passer en automatique", "Commander de nouveau", "expiré"})
	if strings.Contains(body, alert) {
		t.Error("alerte sans échec")
	}
	if i, suivi := strings.Index(body, `id="mode"`), strings.Index(body, `<div id="suivi"`); i < 0 || i > suivi {
		t.Errorf("formulaire du mode : %d, suivi à %d", i, suivi)
	}

	_, card = page(func(r *acmeadmin.Renewal) {
		r.ModeBy, r.TakenOver, r.Typed, r.Unchecked, r.Due = nil, now.Add(-time.Hour), nil, nil, now.Add(-time.Minute)
	})
	check("repris", card, []string{"<dt>Mode</dt><dd>automatique, choisi par l&#39;agent, le ", "<dt>Repris</dt><dd>le ",
		"l&#39;échéance est passée, il part au tour suivant de la minuterie", "jusqu&#39;à ce qu&#39;une nouvelle commande le recoche"},
		[]string{"<dt>Saisis</dt>", "<dt>Décochés</dt>"})

	_, card = page(func(r *acmeadmin.Renewal) { r.Mode = acmeadmin.ModeManual })
	check("à la main", card, []string{"<dt>Mode</dt><dd>à la main, choisi par admin@exemple.test",
		"<dt>Échéance</dt><dd>à renouveler à partir du " + dateHour(r.Due) + "</dd>",
		`<input type="hidden" name="mode" value="automatique">`, ">Passer en automatique</button>"},
		[]string{"Passer à la main", "renouvellement prévu", "qui est passée"})
	_, card = page(func(r *acmeadmin.Renewal) { r.Mode, r.Due = acmeadmin.ModeManual, now.Add(-time.Minute) })
	check("à la main, échéance passée", card, []string{"à partir de l&#39;échéance, qui est passée : dans la minute"}, nil)

	// Failures within 7 days of the end: the top of the page says it, the card says why.
	a.state.Operation = &acmeadmin.Operation{Command: leCommand, Action: acmeadmin.ActionRenew, Started: now.Add(-2 * time.Hour),
		Ended: now.Add(-time.Hour), Result: "erreur", Message: "le port 443 ne répond pas <b>"}
	retry := now.Add(2 * time.Hour)
	body, card = page(func(r *acmeadmin.Renewal) { r.Failures, r.Retry, r.NotAfter = 2, retry, now.Add(3*24*time.Hour) })
	check("échecs", card, []string{"<dt>Échecs</dt><dd>2 de suite ; prochain essai le " + dateHour(retry) +
		`<br><span class="sous">le port 443 ne répond pas &lt;b&gt;</span>`}, nil)
	if top := between(body, alert, "</div>"); !strings.Contains(top, "(2 échecs de suite), et il expire le "+dateHour(now.Add(3*24*time.Hour))) ||
		!strings.Contains(top, `<a href="#renouvellement">`) || strings.Index(body, alert) > strings.Index(body, `id="renouvellement"`) {
		t.Errorf("alerte : %s", top)
	}
	// The reason from the agent's lines, when the last operation is another.
	a.state.Operation = nil
	a.events = acmeadmin.Events{List: []acmeadmin.Event{
		{Action: acmeadmin.ActionWindow, Step: "fin", Result: "ok"},
		{Action: acmeadmin.ActionRenew, Step: "fin", Result: "erreur", Detail: "la limite est atteinte"},
		{Action: acmeadmin.ActionRenew, Step: "fin", Result: "erreur", Detail: "un échec plus ancien"},
	}}
	body, card = page(func(r *acmeadmin.Renewal) { r.Failures, r.Retry = 1, retry })
	check("échec loin de la fin", card, []string{"<dt>Échecs</dt><dd>1 de suite", "la limite est atteinte"},
		[]string{"un échec plus ancien"})
	if strings.Contains(body, alert) {
		t.Error("alerte à 60 jours de la fin")
	}
	a.events = acmeadmin.Events{}

	body, card = page(func(r *acmeadmin.Renewal) { r.Failures, r.NotAfter = 1, now.Add(-time.Hour) })
	check("expiré", card, []string{"(production), <strong>expiré</strong> le " + dateHour(now.Add(-time.Hour))}, nil)
	if !strings.Contains(between(body, alert, "</div>"), "(1 échec de suite), et il a expiré le") {
		t.Error("alerte d'un certificat expiré")
	}

	// Drifted: nothing more is tried; « Commander de nouveau », or « Laisser » it by hand.
	drift := &acmeadmin.Drift{At: now.Add(-time.Hour), Cert: strings.Repeat("cd", 32)}
	body, card = page(func(r *acmeadmin.Renewal) { r.Drift, r.Failures = drift, 3 })
	check("dérive", card, []string{"Le certificat que sert le port 443 n&#39;est pas le dernier de l&#39;agent (<code class=\"empreinte\" title=\"" +
		drift.Cert + "\">cdcdcdcdcdcdcdcd…</code>, lu le " + dateHour(drift.At) + ")", "<dt>Échéance</dt><dd>suspendue par la dérive</dd>",
		`<a class="bouton" href="#controles">Commander de nouveau</a>`, `id="laisser"`,
		`<input type="hidden" name="mode" value="manuel"><button type="submit">Laisser</button>`},
		[]string{`id="mode"`, "Passer à la main", "renouvellement prévu"})
	if strings.Contains(body, alert) {
		t.Error("alerte d'un certificat en dérive")
	}
	if i, suivi := strings.Index(body, `id="laisser"`), strings.Index(body, `<div id="suivi"`); i > suivi {
		t.Error("« Laisser » dans le suivi")
	}
	_, card = page(func(r *acmeadmin.Renewal) { r.Drift, r.Mode = drift, acmeadmin.ModeManual })
	check("dérive laissée", card, []string{"Commander de nouveau", "<dt>Mode</dt><dd>à la main"}, []string{"<form", "Laisser"})

	_, card = page(func(r *acmeadmin.Renewal) { r.Withdrawn = now.Add(-time.Hour) })
	check("retiré", card, []string{"<dt>Retiré</dt><dd>le " + dateHour(now.Add(-time.Hour)) + " : un retrait ou un auto-signé",
		"Commander de nouveau"}, []string{"<form", "<dt>Échéance</dt>"})

	a.stErr = &acmeadmin.Error{Status: http.StatusInternalServerError, Reason: acmeadmin.ReasonState}
	_, card = page(nil)
	check("état illisible", card, []string{"L&#39;agent Let&#39;s Encrypt ne lit pas son état."}, []string{"<form", "<dl"})
}

// The mode: what the console refuses, it refuses in the card, before the agent and the audit; then
// the second confirmation, which says what changes, the audit with the mode before and after, and
// the agent; its refusals in the card, journaled; a right and a session as a whole.
func TestLetsEncryptMode(t *testing.T) {
	now := time.Now()
	a := &stubACME{command: leCommand, state: acmeadmin.State{Window: acmeadmin.Window{Hour: 3, Hours: 1}}}
	h := leHarness(t, a)
	h.later(confirmWindow + time.Minute)
	manual, auto := url.Values{"mode": {"manuel"}}, url.Values{"mode": {"automatique"}}
	for _, tc := range []struct {
		name   string
		form   url.Values
		change func(r *acmeadmin.Renewal)
		status int
		want   string
	}{
		{"mode inconnu", url.Values{"mode": {"parfois"}}, func(*acmeadmin.Renewal) {}, http.StatusBadRequest,
			"Le renouvellement est automatique ou à la main."},
		{"sans mode", url.Values{}, func(*acmeadmin.Renewal) {}, http.StatusBadRequest, "Le renouvellement est automatique"},
		{"sans enregistrement", manual, nil, http.StatusConflict,
			"Aucun certificat de l&#39;agent n&#39;est enregistré : le mode se choisit à la commande."},
		{"déjà", auto, func(*acmeadmin.Renewal) {}, http.StatusConflict,
			"Le renouvellement du certificat de l&#39;agent est déjà automatique."},
		{"déjà à la main", manual, func(r *acmeadmin.Renewal) { r.Mode = acmeadmin.ModeManual }, http.StatusConflict, "est déjà à la main."},
		{"dérive", auto, func(r *acmeadmin.Renewal) {
			r.Mode, r.Drift = acmeadmin.ModeManual, &acmeadmin.Drift{At: now, Cert: strings.Repeat("cd", 32)}
		}, http.StatusConflict, "Ce certificat ne se renouvelle plus : le port 443 en sert un autre, ou il est retiré."},
		{"retiré", auto, func(r *acmeadmin.Renewal) { r.Mode, r.Withdrawn = acmeadmin.ModeManual, now }, http.StatusConflict,
			"Il faut commander de nouveau."},
	} {
		a.state.Renewal = nil
		if tc.change != nil {
			r := leRenewal(now)
			tc.change(r)
			a.state.Renewal = r
		}
		res, body := h.postLE(leMode, tc.form)
		if card := renewalCard(body); res.StatusCode != tc.status || !strings.Contains(card, tc.want) ||
			strings.Contains(body, "Confirmer votre identité") {
			t.Errorf("%s : %d, %q manque\n%s", tc.name, res.StatusCode, tc.want, card)
		}
	}
	if len(a.modes) != 0 || len(h.auditOf(acmeadmin.ActionMode)) != 0 {
		t.Fatal("refusé, et demandé ou journalisé")
	}

	// « Passer à la main »: the confirmation says it, carries the mode alone.
	r := leRenewal(now)
	a.state.Renewal = r
	res, body := h.postLE(leMode, manual)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") ||
		!strings.Contains(body, "Passer à la main le renouvellement du certificat de l&#39;agent sur "+mainServer+", efefefefefefefef…, "+
			"qui expire le "+dateHour(r.NotAfter)+". L&#39;agent ne le renouvellera plus : un administrateur le fera, par les "+
			"contrôles puis « Renouveler », à partir du "+dateHour(r.Due)+".") {
		t.Fatalf("confirmation : %d %s", res.StatusCode, body)
	}
	carried := carriedBy(body)
	if !reflect.DeepEqual(carried, manual) || len(a.modes) != 0 {
		t.Fatalf("champs portés : %v", carried)
	}
	res, _ = h.postLE(leMode, confirmWith(carried, "x-essai", demo.Code))
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != lePage {
		t.Fatalf("mode : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if !slices.Equal(a.modes, []string{acmeadmin.ModeManual}) || a.tokens[len(a.tokens)-1] == "" {
		t.Fatalf("demandes : %v", a.modes)
	}
	in, out := h.phases(acmeadmin.ActionMode)
	if !reflect.DeepEqual(in.Before, map[string]any{"mode": "automatique", "empreinte": r.Cert}) || in.Target == nil ||
		in.Target.Name != mainServer || in.Target.Type != "server" || out.Result != "ok" ||
		!reflect.DeepEqual(out.After, map[string]any{"commande": leCommand, "mode": "manuel"}) {
		t.Errorf("audit : %+v\n%+v", in, out)
	}
	if _, body := h.get(lePage); !strings.Contains(body, "Renouvellement à la main.") ||
		!strings.Contains(renewalCard(body), ">Passer en automatique</button>") {
		t.Error("message de fin")
	}

	// « Passer en automatique » past the due date: the renewal leaves within the minute. The code
	// ages past its window, the session not past its idle time.
	h.later(2 * (confirmWindow + time.Minute))
	a.state.Renewal.Due = now.Add(-time.Minute)
	res, body = h.postLE(leMode, auto)
	if !strings.Contains(body, "Passer en automatique le renouvellement du certificat de l&#39;agent sur "+mainServer) ||
		!strings.Contains(body, "aux noms que la règle garde ce jour-là, sans les noms décochés ; LDAP et mailboxd redémarreront dans la fenêtre. "+
			"L&#39;échéance est passée : le renouvellement part dans la minute.") {
		t.Fatalf("confirmation : %d %s", res.StatusCode, body)
	}
	if res, _ := h.postLE(leMode, confirmWith(carriedBy(body), "x-essai", demo.Code)); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("automatique : %d", res.StatusCode)
	}
	if _, body := h.get(lePage); !strings.Contains(body, "Renouvellement automatique : l&#39;échéance est passée, il part dans la minute.") {
		t.Error("message de fin, échéance passée")
	}

	// « Laisser », in a drift: said as such.
	h.later(3 * (confirmWindow + time.Minute))
	a.state.Renewal.Drift = &acmeadmin.Drift{At: now, Cert: strings.Repeat("cd", 32)}
	if _, body := h.postLE(leMode, manual); !strings.Contains(body, "Laisser le certificat de l&#39;agent sur "+mainServer+
		", efefefefefefefef…, qui expire le "+dateHour(r.NotAfter)+" : le port 443 en sert un autre, cdcdcdcdcdcdcdcd…") {
		t.Errorf("laisser : %s", body)
	}
	// An expired certificate is said so.
	a.state.Renewal.Drift, a.state.Renewal.NotAfter = nil, now.Add(-time.Hour)
	if _, body := h.postLE(leMode, manual); !strings.Contains(body, ", efefefefefefefef…, expiré le "+dateHour(now.Add(-time.Hour))+".") {
		t.Errorf("expiré : %s", body)
	}

	// The agent's refusals: in the card, journaled; a right and a session as a whole.
	h.later(0)
	a.state.Renewal = leRenewal(now)
	a.modeErr = &acmeadmin.Error{Status: http.StatusConflict, Reason: acmeadmin.ReasonMode, Message: "il faut commander <b>de nouveau</b>"}
	res, body = h.postLE(leMode, manual)
	if card := renewalCard(body); res.StatusCode != http.StatusConflict ||
		!strings.Contains(card, "L&#39;agent Let&#39;s Encrypt ne pose pas ce mode sur son certificat.") ||
		!strings.Contains(card, "il faut commander &lt;b&gt;de nouveau") {
		t.Errorf("refus : %d\n%s", res.StatusCode, card)
	}
	if lines := h.auditOf(acmeadmin.ActionMode); len(lines) != 6 || lines[5].Result != "refuse" || lines[5].Code != "acme.mode" ||
		!reflect.DeepEqual(lines[5].After, map[string]any{"commande": leCommand}) {
		t.Errorf("audit du refus : %+v", lines)
	}
	a.modeErr = &acmeadmin.Error{Status: http.StatusForbidden, Reason: acmeadmin.ReasonRight, Right: "installCertificate"}
	if res, body := h.postLE(leMode, manual); res.StatusCode != http.StatusForbidden || !strings.Contains(body, "le droit installCertificate") ||
		strings.Contains(body, `id="renouvellement"`) {
		t.Errorf("droit : %d", res.StatusCode)
	}
	a.modeErr = &acmeadmin.Error{Status: http.StatusUnauthorized, Reason: acmeadmin.ReasonSession}
	if res, _ := h.postLE(leMode, manual); res.StatusCode != http.StatusSeeOther || !strings.Contains(res.Header.Get("Location"), "/ngadmin/connexion") {
		t.Errorf("session : %d", res.StatusCode)
	}
}

// The reading before the mode: refused as a whole, journaled once and the page's; failed, in the
// card, and nothing asked.
func TestLetsEncryptModeReading(t *testing.T) {
	a := &stubACME{command: leCommand, state: acmeadmin.State{Renewal: leRenewal(time.Now())}}
	h := leHarness(t, a)
	// The token first: the page read for it would journal the refusal too.
	tok := h.csrf(lePage)
	a.stErr = &acmeadmin.Error{Status: http.StatusForbidden, Reason: acmeadmin.ReasonRight, Right: "getCertificateInfo"}
	if res, body := h.post(leMode, url.Values{"csrf": {tok}, "mode": {"manuel"}}); res.StatusCode != http.StatusForbidden ||
		!strings.Contains(body, "le droit getCertificateInfo") {
		t.Errorf("droit : %d", res.StatusCode)
	}
	if lines := h.auditOf("certificate.state"); len(lines) != 1 || lines[0].Code != "acme.droit" {
		t.Errorf("lecture refusée : %+v", lines)
	}
	a.stErr = &acmeadmin.Error{Status: http.StatusInternalServerError, Reason: acmeadmin.ReasonState}
	if res, body := h.postLE(leMode, url.Values{"mode": {"manuel"}}); res.StatusCode != http.StatusInternalServerError ||
		!strings.Contains(renewalCard(body), "L&#39;agent Let&#39;s Encrypt ne lit pas son état.") {
		t.Errorf("état illisible : %d", res.StatusCode)
	}
	if len(a.modes) != 0 || len(h.auditOf(acmeadmin.ActionMode)) != 0 {
		t.Error("demandé sans l'état")
	}
	// The agent gone: nothing read, nothing asked.
	a.stErr, a.absent = nil, true
	readings := a.asked()
	if res, body := h.postLE(leMode, url.Values{"mode": {"manuel"}}); res.StatusCode != http.StatusOK ||
		!strings.Contains(body, "ne tourne pas sur ce serveur") || a.asked() != readings || len(a.modes) != 0 {
		t.Errorf("absent : %d", res.StatusCode)
	}
}

// The demo: its certificate in automatic, by hand after « Passer à la main », with its two lines;
// a drift, then « Laisser ».
func TestLetsEncryptDemoMode(t *testing.T) {
	h := newHarness(t).inFrench()
	h.server.HostedOn(mainServer)
	d := h.withACME()
	h.signIn("admin@exemple.test")
	_, body := h.get(lePage)
	if card := renewalCard(body); !strings.Contains(card, "<dt>Mode</dt><dd>automatique, choisi par admin@exemple.test") ||
		!strings.Contains(card, ">Passer à la main</button>") || !strings.Contains(card, "<dt>Saisis</dt><dd>webmail.exemple.test") {
		t.Fatalf("carte : %s", card)
	}
	if res, _ := h.postLE(leMode, url.Values{"mode": {"manuel"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("à la main : %d", res.StatusCode)
	}
	_, body = h.get(lePage)
	if card := renewalCard(body); !strings.Contains(card, "<dt>Mode</dt><dd>à la main, choisi par admin@exemple.test") ||
		!strings.Contains(card, "à renouveler à partir du") || !strings.Contains(body, "mode demandé : manuel") ||
		!strings.Contains(body, "de automatique à manuel ; à la main : à renouveler à partir du ") {
		t.Errorf("à la main : %s", card)
	}
	d.ChangeRenewal(func(r *acmeadmin.Renewal) *acmeadmin.Renewal {
		r.Mode, r.Drift = acmeadmin.ModeAuto, &acmeadmin.Drift{At: time.Now(), Cert: strings.Repeat("cd", 32)}
		return r
	})
	_, body = h.get(lePage)
	if card := renewalCard(body); !strings.Contains(card, `id="laisser"`) || !strings.Contains(card, "n&#39;est pas le dernier de l&#39;agent") {
		t.Fatalf("dérive : %s", card)
	}
	if res, _ := h.postLE(leMode, url.Values{"mode": {"manuel"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("laisser : %d", res.StatusCode)
	}
	_, body = h.get(lePage)
	if card := renewalCard(body); strings.Contains(card, `id="laisser"`) || !strings.Contains(card, "<dt>Mode</dt><dd>à la main") ||
		!strings.Contains(card, "Commander de nouveau") {
		t.Errorf("laissé : %s", card)
	}
}
