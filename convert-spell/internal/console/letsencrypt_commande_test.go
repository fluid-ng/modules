// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"html"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/admin/demo"
)

const leOrder = lePage + "/commande"

// leOrderSummary: three names proposed and one not, a certificate of Let's Encrypt deployed, a
// commercial request waiting.
func leOrderSummary() acmeadmin.Summary {
	s := leSummary()
	s.Names = []acmeadmin.SummaryName{
		{Name: mainServer, Proposed: true}, {Name: "webmail.exemple.test", Proposed: true},
		{Name: "autodiscover.filiale.test", Reason: "ne pointe pas ici"}, {Name: "autodiscover.exemple.test", Proposed: true},
	}
	s.Installed = &acmeadmin.Installed{
		Deployed: &acmeadmin.Cert{Fingerprint: strings.Repeat("ab", 32), Issuer: "CN=R11,O=Let's Encrypt,C=US",
			Names: []string{mainServer, "Ancien.exemple.test"}},
		Commercial: &acmeadmin.Commercial{Cert: acmeadmin.Cert{Fingerprint: strings.Repeat("cd", 32)}},
	}
	return s
}

// controlled runs the controls, which keep the summary in the session.
func (h *harness) controlled() string {
	h.t.Helper()
	res, body := h.post(leControls, url.Values{"csrf": {h.csrf(lePage)}, "environnement": {"production"}, "taille": {"3072"}})
	if res.StatusCode != http.StatusOK {
		h.t.Fatalf("contrôles : %d %s", res.StatusCode, body)
	}
	return body
}

// postOrder sends the form of the order, with a fresh token.
func (h *harness) postOrder(form url.Values) (*http.Response, string) {
	h.t.Helper()
	c := url.Values{}
	for k, v := range form {
		c[k] = slices.Clone(v)
	}
	c.Set("csrf", h.csrf(lePage))
	return h.post(leOrder, c)
}

var checkbox = regexp.MustCompile(`<input type="checkbox"[^>]*>`)

// The form of the order, on the summary: a box for each name proposed, the server's always;
// « Renouveler » in place of « Obtenir » on a certificate of Let's Encrypt of the same environment.
func TestLetsEncryptRecapOrder(t *testing.T) {
	a := &stubACME{summary: leOrderSummary(), command: leCommand}
	h := leHarness(t, a)
	body := h.controlled()
	if !strings.Contains(body, `<td class="mot">`) {
		t.Error("colonne Vue : mots coupés")
	}
	boxes := checkbox.FindAllString(body, -1)
	want := []string{`<input type="checkbox" checked disabled>`, `<input type="checkbox" name="noms" value="webmail.exemple.test" checked>`,
		`<input type="checkbox" name="noms" value="autodiscover.exemple.test" checked>`}
	if !slices.Equal(boxes, want) || !strings.Contains(body, mainServer+` <span class="sous">: toujours dans le certificat</span>`) {
		t.Errorf("cases : %q", boxes)
	}
	for _, s := range []string{`action="` + leOrder + `"`, `<input type="hidden" name="recapitulatif" value="` + leCommand + `">`,
		`<button type="submit" name="action" value="essai">Essayer d&#39;abord</button>`,
		`<button type="submit" name="action" value="renouveler" class="principal-btn">Renouveler</button>`,
		"Le certificat déployé est de Let&#39;s Encrypt"} {
		if !strings.Contains(body, s) {
			t.Errorf("manque %q", s)
		}
	}
	if strings.Contains(body, `value="obtenir"`) || strings.Contains(body, "n'est reconnu par aucun navigateur") {
		t.Error("Obtenir offert sur un certificat de Let's Encrypt")
	}
	for _, tc := range []struct{ issuer, env string }{
		{"CN=R11", "production"},
		{"CN=(STAGING) Pseudo Plum E5,O=(STAGING) Let's Encrypt,C=US", "production"},
		{"CN=R11,O=Let's Encrypt,C=US", "essai"},
	} {
		s := leOrderSummary()
		s.Installed.Deployed.Issuer, s.Env = tc.issuer, tc.env
		a.summary = s
		body := h.controlled()
		if !strings.Contains(body, `value="obtenir" class="principal-btn">Obtenir</button>`) || strings.Contains(body, `value="renouveler"`) ||
			strings.Contains(body, "Le certificat déployé est de Let&#39;s Encrypt") {
			t.Errorf("%s en %s : Obtenir attendu", tc.issuer, tc.env)
		}
		if strings.Contains(body, "n&#39;est reconnu par aucun navigateur : il est pourtant déployé") != (tc.env == "essai") {
			t.Errorf("%s : l'avertissement de l'essai", tc.env)
		}
	}
	// Without a certificate deployed, « Obtenir ».
	s := leOrderSummary()
	s.Installed.Deployed = nil
	a.summary = s
	if body := h.controlled(); !strings.Contains(body, `value="obtenir"`) {
		t.Error("sans déployé : Obtenir attendu")
	}
	// Nothing proposed: nothing to order.
	s = leOrderSummary()
	s.Names = s.Names[2:3]
	a.summary = s
	if body := h.controlled(); strings.Contains(body, `action="`+leOrder+`"`) || !strings.Contains(body, "ne proposent aucun nom") {
		t.Error("sans nom proposé : formulaire offert")
	}
}

// The organization of an issuer, read with its escapes.
func TestIssuerEnv(t *testing.T) {
	for dn, want := range map[string]string{
		"CN=R11,O=Let's Encrypt,C=US":                                "production",
		"CN=(STAGING) Pseudo Plum E5,O=(STAGING) Let's Encrypt,C=US": "essai",
		"CN=x+O=Let's Encrypt":                                       "production",
		`CN=a\\,O=Let's Encrypt`:                                     "production",
		"CN=Pebble Intermediate CA 1a2b3c":                           "",
		`CN=x\,O=Let's Encrypt,O=Autre`:                              "",
		`CN=x\+O=Let's Encrypt`:                                      "",
		`O=Let's Encrypt\, Inc.`:                                     "",
		`O=Let's Encrypt\`:                                           "",
		"O=let's encrypt":                                            "",
		"OU=Let's Encrypt":                                           "",
		"":                                                           "",
		"CN=R11,O=Let's Encrypt,C=US" + strings.Repeat(",OU=x", 3):      "production",
		"CN=(STAGING) Ersatz Edamame E1,O=(STAGING) Let's Encrypt,C=US": "essai",
	} {
		if got := issuerEnv(dn); got != want {
			t.Errorf("%q : %q, attendu %q", dn, got, want)
		}
	}
}

// The order: what the console refuses, it refuses before the agent and the audit; then the second
// confirmation, from the summary kept, carrying each name checked; the audit; the summary taken by
// « Renouveler » and « Obtenir », left by the dry run.
func TestLetsEncryptOrder(t *testing.T) {
	a := &stubACME{summary: leOrderSummary(), command: leCommand}
	h := leHarness(t, a)
	h.later(confirmWindow + time.Minute)
	h.controlled()
	form := url.Values{"action": {"renouveler"}, "recapitulatif": {leCommand},
		"noms": {"webmail.exemple.test", "AUTODISCOVER.exemple.test"}, "mode": {"automatique"}}
	with := func(k string, v ...string) url.Values {
		c := url.Values{}
		for k, v := range form {
			c[k] = slices.Clone(v)
		}
		c[k] = v
		return c
	}
	for _, tc := range []struct {
		form   url.Values
		status int
		want   string
	}{
		{with("action", "retirer"), http.StatusBadRequest, "Action inconnue"},
		{with("action"), http.StatusBadRequest, "Action inconnue"},
		{with("recapitulatif", "0123456789abcdef02"), http.StatusConflict, "n&#39;est plus gardé"},
		{with("recapitulatif"), http.StatusConflict, "n&#39;est plus gardé"},
		{with("noms", "www.ailleurs.test"), http.StatusBadRequest, "« www.ailleurs.test » n&#39;est pas un nom que les contrôles proposent"},
		{with("noms", "autodiscover.filiale.test"), http.StatusBadRequest, "n&#39;est pas un nom que les contrôles proposent"},
		{with("noms", ""), http.StatusBadRequest, "n&#39;est pas un nom que les contrôles proposent"},
		{with("mode"), http.StatusBadRequest, "automatique ou à la main : choisissez l&#39;un des deux"},
		{with("mode", "parfois"), http.StatusBadRequest, "automatique ou à la main : choisissez l&#39;un des deux"},
	} {
		res, body := h.postOrder(tc.form)
		if res.StatusCode != tc.status || !strings.Contains(body, tc.want) || strings.Contains(body, "Confirmer votre identité") {
			t.Errorf("%v : %d, %q manque", tc.form, res.StatusCode, tc.want)
		}
	}
	// A name refused shows the summary again, its boxes as they were sent.
	if _, body := h.postOrder(with("noms", "www.ailleurs.test")); !strings.Contains(body, "<h2>Commander</h2>") ||
		strings.Contains(body, `value="webmail.exemple.test" checked>`) || !strings.Contains(body, `value="automatique" checked>`) {
		t.Error("récapitulatif après un nom refusé")
	}
	// And its mode as it was sent.
	manual := with("mode", "manuel")
	manual["noms"] = []string{"www.ailleurs.test"}
	if _, body := h.postOrder(manual); !strings.Contains(body, `value="manuel" checked>`) || strings.Contains(body, `value="automatique" checked>`) {
		t.Error("mode après un nom refusé")
	}
	if len(a.orders) != 0 || len(h.auditOf(acmeadmin.ActionRenew)) != 0 {
		t.Fatal("refusé, et demandé ou journalisé")
	}

	// The second confirmation says what the summary proposed, and carries every name checked.
	res, body := h.postOrder(form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") {
		t.Fatalf("confirmation : %d %s", res.StatusCode, body)
	}
	for _, want := range []string{
		"Renouveler un certificat de Let&#39;s Encrypt (production) pour " + mainServer + ", clé RSA de 3072 bits, noms (3) : " +
			mainServer + ", webmail.exemple.test, autodiscover.exemple.test.",
		"Il remplace le certificat déployé, abababababababab…, gardé comme précédent.",
		"Noms qui entrent : webmail.exemple.test, autodiscover.exemple.test ; qui sortent : ancien.exemple.test.",
		"Une demande commerciale attend une autorité : le déploiement la perd.",
		"LDAP et mailboxd à leur redémarrage, dans la fenêtre (chaque jour de 03:00 à 04:00, à l&#39;heure du serveur).",
		"leur redémarrage sera proposé tout de suite.",
		"Renouvellement automatique : l&#39;agent le renouvellera seul, à partir des 2/3 de sa durée de vie, aux noms que la " +
			"règle garde ce jour-là, sans les noms décochés ici.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("confirmation : manque %q", want)
		}
	}
	carried := url.Values{}
	for _, m := range hiddenField.FindAllStringSubmatch(body, -1) {
		if m[1] != "csrf" && m[1] != "confirmer" {
			carried.Add(m[1], html.UnescapeString(m[2]))
		}
	}
	if !reflect.DeepEqual(carried, form) {
		t.Fatalf("champs portés par la confirmation : %v", carried)
	}
	if len(a.orders) != 0 {
		t.Fatal("commandé avant la confirmation")
	}
	res, _ = h.postOrder(confirmWith(carried, "x-essai", demo.Code))
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != lePage {
		t.Fatalf("commande : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	names := []string{mainServer, "webmail.exemple.test", "autodiscover.exemple.test"}
	if len(a.orders) != 1 || a.orders[0].Action != acmeadmin.ActionRenew || a.orders[0].Summary != leCommand ||
		!slices.Equal(a.orders[0].Names, names) || a.orders[0].Mode != acmeadmin.ModeAuto || a.tokens[len(a.tokens)-1] == "" {
		t.Fatalf("demande : %+v", a.orders)
	}
	in, out := h.phases(acmeadmin.ActionRenew)
	if !reflect.DeepEqual(in.Before, map[string]any{"environnement": "production", "taille": "3072", "recapitulatif": leCommand,
		"noms": []any{mainServer, "webmail.exemple.test", "autodiscover.exemple.test"}, "empreinte_avant": strings.Repeat("ab", 32),
		"mode": "automatique"}) ||
		in.Target == nil ||
		in.Target.Name != mainServer || in.Target.Type != "server" || out.Result != "ok" ||
		!reflect.DeepEqual(out.After, map[string]any{"commande": leCommand}) {
		t.Errorf("audit : %+v\n%+v", in, out)
	}
	if _, body := h.get(lePage); !strings.Contains(body, "Renouvellement lancé. La dernière opération, plus bas, dit où il en est.") {
		t.Error("message de fin")
	}
	// « Renouveler » took the summary.
	if res, _ := h.postOrder(form); res.StatusCode != http.StatusConflict || len(a.orders) != 1 {
		t.Errorf("récapitulatif servi deux fois : %d", res.StatusCode)
	}

	// The dry run leaves it to « Obtenir », in the environment of the tests; the code is fresh now.
	h.controlled()
	if res, _ := h.postOrder(with("action", "essai")); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("essai : %d", res.StatusCode)
	}
	if res, _ := h.postOrder(with("action", "obtenir")); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("obtenir après l'essai : %d", res.StatusCode)
	}
	if len(a.orders) != 3 || a.orders[1].Action != acmeadmin.ActionTry || a.orders[2].Action != acmeadmin.ActionObtain {
		t.Fatalf("demandes : %+v", a.orders)
	}
	// The dry run deploys nothing: it takes no mode. « Obtenir » is in automatic.
	if a.orders[1].Mode != "" || a.orders[2].Mode != acmeadmin.ModeAuto {
		t.Errorf("modes : %q, %q", a.orders[1].Mode, a.orders[2].Mode)
	}
	if in, _ := h.phases(acmeadmin.ActionTry); in.Before["environnement"] != "essai" || in.Before["empreinte_avant"] != nil ||
		in.Before["mode"] != nil {
		t.Errorf("audit de l'essai : %+v", in.Before)
	}
	if res, _ := h.postOrder(with("action", "obtenir")); res.StatusCode != http.StatusConflict || len(a.orders) != 3 {
		t.Errorf("obtenir deux fois : %d", res.StatusCode)
	}
}

// The refusals of the agent: the summary again, with the link to the account it lacks, or the
// controls again when the agent no longer has the summary; a right is the page's.
func TestLetsEncryptOrderRefused(t *testing.T) {
	a := &stubACME{summary: leOrderSummary(), command: leCommand}
	h := leHarness(t, a)
	h.controlled()
	try := url.Values{"action": {"essai"}, "recapitulatif": {leCommand}}
	a.orderErr = &acmeadmin.Error{Status: http.StatusConflict, Reason: acmeadmin.ReasonNoAccount, Message: "aucun compte"}
	res, body := h.postOrder(try)
	if res.StatusCode != http.StatusConflict || !strings.Contains(body, `href="`+leAccount+`?environnement=essai">Le compte d&#39;essai</a>`) ||
		!strings.Contains(body, "<h2>Commander</h2>") {
		t.Errorf("sans compte : %d %s", res.StatusCode, body)
	}
	if lines := h.auditOf(acmeadmin.ActionTry); len(lines) != 2 || lines[1].Result != "refuse" || lines[1].Code != "acme.compte" ||
		!reflect.DeepEqual(lines[1].After, map[string]any{"commande": leCommand}) {
		t.Errorf("audit du refus : %+v", lines)
	}
	a.orderErr = &acmeadmin.Error{Status: http.StatusConflict, Reason: acmeadmin.ReasonBusy, Message: "occupé <b>ici</b>"}
	res, body = h.postOrder(url.Values{"action": {"renouveler"}, "recapitulatif": {leCommand}, "mode": {"automatique"}})
	if res.StatusCode != http.StatusConflict || !strings.Contains(body, "Une autre action") || !strings.Contains(body, "occupé &lt;b&gt;ici") ||
		!strings.Contains(body, "<h2>Commander</h2>") || strings.Contains(body, "Le compte d'essai") {
		t.Errorf("occupé : %d", res.StatusCode)
	}
	// The summary the agent no longer has is forgotten: the controls again.
	a.orderErr = &acmeadmin.Error{Status: http.StatusConflict, Reason: acmeadmin.ReasonSummary, Message: "échu"}
	res, body = h.postOrder(try)
	if res.StatusCode != http.StatusConflict || !strings.Contains(body, "n&#39;est plus dans l&#39;agent") ||
		!strings.Contains(body, `action="`+leControls+`"`) || !strings.Contains(body, `<option value="3072" selected>`) {
		t.Errorf("récapitulatif échu : %d %s", res.StatusCode, body)
	}
	asked := len(a.orders)
	if res, body := h.postOrder(try); res.StatusCode != http.StatusConflict || !strings.Contains(body, "n&#39;est plus gardé") ||
		len(a.orders) != asked {
		t.Errorf("oublié : %d", res.StatusCode)
	}
	// A right missing is the page's; a session the agent refuses, the sign-in.
	h.controlled()
	a.orderErr = &acmeadmin.Error{Status: http.StatusForbidden, Reason: acmeadmin.ReasonRight, Right: "installCertificate"}
	if res, body := h.postOrder(try); res.StatusCode != http.StatusForbidden || !strings.Contains(body, "le droit installCertificate") ||
		strings.Contains(body, "<h2>Commander</h2>") {
		t.Errorf("droit : %d", res.StatusCode)
	}
	a.orderErr = &acmeadmin.Error{Status: http.StatusUnauthorized, Reason: acmeadmin.ReasonSession}
	if res, _ := h.postOrder(try); res.StatusCode != http.StatusSeeOther || !strings.Contains(res.Header.Get("Location"), "/ngadmin/connexion") {
		t.Errorf("session : %d", res.StatusCode)
	}
}

// What the console refuses besides: « Renouveler » where it is not offered, a summary expired, too
// many names for the agent; the agent absent.
func TestLetsEncryptOrderBounds(t *testing.T) {
	s := leOrderSummary()
	s.Installed.Deployed.Issuer = "CN=R11"
	a := &stubACME{summary: s, command: leCommand}
	h := leHarness(t, a)
	h.controlled()
	res, body := h.postOrder(url.Values{"action": {"renouveler"}, "recapitulatif": {leCommand}, "mode": {"automatique"}})
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "« Renouveler » ne vaut que pour un certificat de Let&#39;s Encrypt") {
		t.Errorf("renouveler sans Let's Encrypt : %d", res.StatusCode)
	}
	h.later(11 * time.Minute)
	if res, body := h.postOrder(url.Values{"action": {"obtenir"}, "recapitulatif": {leCommand}, "mode": {"automatique"}}); res.StatusCode != http.StatusConflict ||
		!strings.Contains(body, "n&#39;est plus gardé") {
		t.Errorf("échu : %d", res.StatusCode)
	}
	h.later(0)
	var many []string
	s.Names = s.Names[:1]
	for i := range acmeadmin.MaxNames - 1 {
		n := strings.Repeat("n", 40) + string(rune('a'+i%26)) + string(rune('a'+i/26)) + ".exemple.test"
		s.Names, many = append(s.Names, acmeadmin.SummaryName{Name: n, Proposed: true}), append(many, n)
	}
	a.summary = s
	h.controlled()
	if res, body := h.postOrder(url.Values{"action": {"obtenir"}, "recapitulatif": {leCommand}, "noms": many, "mode": {"automatique"}}); res.StatusCode != http.StatusBadRequest ||
		!strings.Contains(body, "Trop de noms choisis") {
		t.Errorf("trop de noms : %d", res.StatusCode)
	}
	if res, _ := h.postOrder(url.Values{"action": {"obtenir"}, "recapitulatif": {leCommand}, "noms": many[:30], "mode": {"automatique"}}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("30 noms : %d", res.StatusCode)
	}
	if len(a.orders) != 1 || len(a.orders[0].Names) != 31 {
		t.Errorf("demandes : %d", len(a.orders))
	}
	// The agent gone: nothing asked.
	h.controlled()
	a.absent = true
	if res, body := h.postOrder(url.Values{"action": {"obtenir"}, "recapitulatif": {leCommand}, "mode": {"automatique"}}); res.StatusCode != http.StatusOK ||
		!strings.Contains(body, "ne tourne pas sur ce serveur") || len(a.orders) != 1 {
		t.Errorf("absent : %d", res.StatusCode)
	}
}

// The page follows an operation without an end: htmx reads it again every 2 s, and stops with the
// answer that says it ended.
func TestLetsEncryptFollow(t *testing.T) {
	a := &stubACME{state: acmeadmin.State{Window: acmeadmin.Window{Hour: 3, Hours: 1},
		Operation: &acmeadmin.Operation{Command: leCommand, Action: acmeadmin.ActionObtain, Names: []string{mainServer},
			Started: time.Now(), Step: "defi"}}}
	h := leHarness(t, a)
	follow := `<div id="suivi" class="pile" hx-get="` + lePage + `" hx-trigger="every 2s" hx-select="#suivi" hx-target="#suivi" hx-swap="outerHTML">`
	_, body := h.get(lePage)
	if !strings.Contains(body, follow) || !strings.Contains(body, "toutes les 2 s, jusqu&#39;à la fin") || !strings.Contains(body, opRunning) {
		t.Errorf("en cours : %s", body)
	}
	a.state.Operation.Ended, a.state.Operation.Result = time.Now(), "ok"
	_, body = h.get(lePage)
	if strings.Contains(body, "hx-trigger") || !strings.Contains(body, `<div id="suivi" class="pile">`) || strings.Contains(body, "toutes les 2 s") {
		t.Errorf("fini : %s", body)
	}
	a.state.Operation = nil
	if _, body := h.get(lePage); strings.Contains(body, "hx-trigger") {
		t.Error("suivi sans opération")
	}
	// A reading refused: no follow-up either.
	a.stErr = &acmeadmin.Error{Status: http.StatusInternalServerError, Reason: acmeadmin.ReasonState}
	if _, body := h.get(lePage); strings.Contains(body, "hx-trigger") {
		t.Error("suivi sans état")
	}
}

// The demo, from the controls to the end of « Renouveler »: the page follows the order as the demo's
// clock moves, then shows the certificate expected by the restart.
func TestLetsEncryptDemoOrder(t *testing.T) {
	h := newHarness(t).inFrench()
	h.server.HostedOn(mainServer)
	d := h.withACME()
	var clock atomic.Int64
	clock.Store(time.Now().UnixNano())
	d.SetClock(func() time.Time { return time.Unix(0, clock.Load()) })
	h.signIn("admin@exemple.test")
	res, body := h.post(leControls, url.Values{"csrf": {h.csrf(lePage)}, "environnement": {"production"}, "taille": {"2048"},
		"noms": {"webmail.exemple.test"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `value="renouveler"`) {
		t.Fatalf("contrôles : %d %s", res.StatusCode, body)
	}
	id := hiddenField.FindAllStringSubmatch(body[strings.Index(body, `id="commande"`):], -1)
	if len(id) < 2 || id[1][1] != "recapitulatif" {
		t.Fatalf("formulaire : %v", id)
	}
	res, _ = h.postOrder(url.Values{"action": {"renouveler"}, "recapitulatif": {id[1][2]}, "noms": {"webmail.exemple.test"},
		"mode": {"manuel"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("renouveler : %d", res.StatusCode)
	}
	_, body = h.get(lePage)
	if !strings.Contains(body, `hx-trigger="every 2s"`) || !strings.Contains(body, "renouveler") || !strings.Contains(body, opRunning) {
		t.Errorf("en cours : %s", body)
	}
	clock.Add(int64(30 * time.Second))
	_, body = h.get(lePage)
	if strings.Contains(body, "hx-trigger") || !strings.Contains(body, "rechargé et servi sur les ports du rechargement") {
		t.Errorf("fini : %s", body)
	}
	if card := renewalCard(body); !strings.Contains(card, "<dt>Mode</dt><dd>à la main, choisi par admin@exemple.test") ||
		!strings.Contains(card, "à renouveler à partir du") || !strings.Contains(card, ">Passer en automatique</button>") ||
		!strings.Contains(card, "<dt>Saisis</dt><dd>webmail.exemple.test") {
		t.Errorf("carte : %s", card)
	}
	_, out := h.phases(acmeadmin.ActionRenew)
	if c, _ := out.After["commande"].(string); len(c) != 18 || !strings.Contains(body, c[:16]) {
		t.Errorf("commande : %+v", out.After)
	}
}

const leRecap = lePage + "/recapitulatif"

// The summary kept, offered again from the page: after the controls and after the dry run, all its
// boxes checked, without asking the agent; not once « Renouveler » took it, nor once it expired.
func TestLetsEncryptRecapKept(t *testing.T) {
	a := &stubACME{summary: leOrderSummary(), command: leCommand}
	h := leHarness(t, a)
	link := `<a href="` + leRecap + `">Reprendre le récapitulatif</a>`
	if _, body := h.get(lePage); strings.Contains(body, link) {
		t.Error("reprise sans contrôles")
	}
	if res, body := h.get(leRecap); res.StatusCode != http.StatusConflict || !strings.Contains(body, "n&#39;est plus gardé") ||
		!strings.Contains(body, `action="`+leControls+`"`) {
		t.Errorf("sans récapitulatif : %d", res.StatusCode)
	}
	h.controlled()
	if _, body := h.get(lePage); !strings.Contains(body, link) ||
		!strings.Contains(body, "Les contrôles de production ont laissé un récapitulatif, gardé jusqu&#39;au") {
		t.Errorf("reprise après les contrôles : %s", body)
	}
	asked := len(a.controls)
	res, body := h.get(leRecap)
	want := []string{`<input type="checkbox" checked disabled>`, `<input type="checkbox" name="noms" value="webmail.exemple.test" checked>`,
		`<input type="checkbox" name="noms" value="autodiscover.exemple.test" checked>`}
	if res.StatusCode != http.StatusOK || !slices.Equal(checkbox.FindAllString(body, -1), want) ||
		!strings.Contains(body, `<input type="hidden" name="recapitulatif" value="`+leCommand+`">`) ||
		!strings.Contains(body, `<input type="radio" name="mode" value="automatique" checked>`) ||
		!strings.Contains(body, `<input type="radio" name="mode" value="manuel">`) {
		t.Errorf("récapitulatif repris : %d %s", res.StatusCode, body)
	}
	// The dry run leaves it, and the page offers it again.
	if res, _ := h.postOrder(url.Values{"action": {"essai"}, "recapitulatif": {leCommand}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("essai : %d", res.StatusCode)
	}
	if _, body := h.get(lePage); !strings.Contains(body, link) {
		t.Error("reprise après l'essai à blanc")
	}
	if res, body := h.get(leRecap); res.StatusCode != http.StatusOK || !strings.Contains(body, `value="renouveler"`) {
		t.Errorf("repris après l'essai : %d", res.StatusCode)
	}
	// « Renouveler » takes it.
	if res, _ := h.postOrder(url.Values{"action": {"renouveler"}, "recapitulatif": {leCommand}, "mode": {"automatique"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("renouveler : %d", res.StatusCode)
	}
	if _, body := h.get(lePage); strings.Contains(body, link) {
		t.Error("reprise d'un récapitulatif servi")
	}
	if res, _ := h.get(leRecap); res.StatusCode != http.StatusConflict {
		t.Errorf("récapitulatif servi repris : %d", res.StatusCode)
	}
	// Expired.
	h.controlled()
	h.later(11 * time.Minute)
	if _, body := h.get(lePage); strings.Contains(body, link) {
		t.Error("reprise d'un récapitulatif échu")
	}
	if res, _ := h.get(leRecap); res.StatusCode != http.StatusConflict {
		t.Errorf("récapitulatif échu repris : %d", res.StatusCode)
	}
	if len(a.controls) != asked+1 {
		t.Errorf("contrôles demandés à l'agent : %d, %d attendus", len(a.controls), asked+1)
	}
}

// Forgetting a summary leaves the one other controls kept since.
func TestForgetSummary(t *testing.T) {
	h := leHarness(t, &stubACME{})
	se := &session{}
	kept := leOrderSummary()
	kept.ID = "0123456789abcdef02"
	h.server.keepSummary(se, kept)
	h.server.forgetSummary(se, leCommand)
	if k := h.server.keptSummary(se); k == nil || k.ID != kept.ID {
		t.Fatalf("gardé : %+v", k)
	}
	h.server.forgetSummary(se, kept.ID)
	if h.server.keptSummary(se) != nil {
		t.Error("non oublié")
	}
}

// The second confirmation in the environment of the tests: « Obtenir » says that the certificate
// is recognized by no browser, and names no names in or out; « Renouveler » says that the one
// deployed carries other names, and, by hand, that no one but an administrator renews it.
func TestLetsEncryptOrderTexts(t *testing.T) {
	s := leOrderSummary()
	s.Env = acmeadmin.EnvTry
	a := &stubACME{summary: s, command: leCommand}
	h := leHarness(t, a)
	h.later(confirmWindow + time.Minute)
	h.controlled()
	if _, body := h.get(lePage); !strings.Contains(body, "Les contrôles d&#39;essai ont laissé un récapitulatif") {
		t.Error("reprise d'un récapitulatif d'essai")
	}
	_, body := h.postOrder(url.Values{"action": {"obtenir"}, "recapitulatif": {leCommand}, "mode": {"automatique"}})
	if !strings.Contains(body, "Confirmer votre identité") || !strings.Contains(body, "Obtenir un certificat de Let&#39;s Encrypt (essai) pour ") ||
		!strings.Contains(body, "Un certificat d&#39;essai n&#39;est reconnu par aucun navigateur : il est pourtant déployé.") ||
		strings.Contains(body, "Noms qui entrent") {
		t.Errorf("obtenir en essai : %s", body)
	}
	s = leOrderSummary()
	s.Installed.Deployed.OtherNames = 2
	a.summary = s
	h.controlled()
	_, body = h.postOrder(url.Values{"action": {"renouveler"}, "recapitulatif": {leCommand}, "mode": {"manuel"}})
	if !strings.Contains(body, "Le certificat déployé porte d&#39;autres noms, que l&#39;agent ne liste pas.") ||
		strings.Contains(body, "n&#39;est reconnu par aucun navigateur") ||
		!strings.Contains(body, "Renouvellement à la main : l&#39;agent ne le renouvellera pas ; un administrateur le fera, "+
			"par les contrôles puis « Renouveler ».") || strings.Contains(body, "Renouvellement automatique") {
		t.Errorf("renouveler : %s", body)
	}
}
