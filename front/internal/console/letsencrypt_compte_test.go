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
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/admin/demo"
)

const (
	leCommand  = "0123456789abcdef01"
	leTerms    = "https://acme.exemple.test/conditions-2025-02.pdf"
	leAccount  = lePage + "/compte"
	leControls = lePage + "/controles"
)

var hiddenField = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`)

// phases returns the intention and the result of the one action of the audit for action.
func (h *harness) phases(action string) (Event, Event) {
	h.t.Helper()
	lines := h.auditOf(action)
	if len(lines) != 2 || lines[0].Phase != "intention" || lines[1].Phase != "resultat" {
		h.t.Fatalf("audit de %s : %+v", action, lines)
	}
	return lines[0], lines[1]
}

func leHarness(t *testing.T, a *stubACME) *harness {
	h := newHarness(t).inFrench()
	h.server.HostedOn(mainServer)
	h.server.UseACME(a)
	h.signIn("admin@exemple.test")
	return h
}

// The account of an environment: its terms, and no contact proposed, when it is not registered,
// what it is when it is; a reading given is not journaled.
func TestLetsEncryptAccount(t *testing.T) {
	a := &stubACME{account: acmeadmin.Account{TermsNow: leTerms}}
	h := leHarness(t, a)
	res, body := h.get(leAccount + "?environnement=staging")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d : %s", res.StatusCode, body)
	}
	for _, want := range []string{`<span class="etiquette admin">essai</span>`, `name="conditions" value="` + leTerms + `"`,
		`href="` + leTerms + `" target="_blank" rel="noopener noreferrer"`, `name="accepte" value="1">`,
		`name="contact" value=""`, `name="environnement" value="staging"`,
		"rien ne vous sera redemandé pendant encore"} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %q", want)
		}
	}
	if lines := h.auditOf("certificate.state"); len(lines) != 0 {
		t.Errorf("lecture journalisée : %+v", lines)
	}

	// Registered: what it is, and no form.
	a.account = acmeadmin.Account{Registered: true, Contact: "cert@exemple.test", Terms: leTerms, At: time.Now().Add(-time.Hour),
		By: "admin@exemple.test"}
	_, body = h.get(leAccount + "?environnement=production")
	if !strings.Contains(body, "par admin@exemple.test") || !strings.Contains(body, `<a href="`+leTerms+`"`) ||
		strings.Contains(body, `name="accepte"`) || !strings.Contains(body, "production</span>") {
		t.Errorf("enregistré : %s", body)
	}
	// Not registered, and the directory gives no terms the console takes.
	a.account = acmeadmin.Account{}
	if _, body = h.get(leAccount + "?environnement=staging"); !strings.Contains(body, "ne donne pas de conditions") ||
		strings.Contains(body, `name="accepte"`) {
		t.Errorf("sans conditions : %s", body)
	}
	// An environment the agent does not know is not asked.
	before := a.asked()
	if res, body := h.get(leAccount + "?environnement=testing"); res.StatusCode != http.StatusBadRequest ||
		!strings.Contains(body, "Environnement inconnu") || a.asked() != before {
		t.Errorf("environnement inconnu : %d", res.StatusCode)
	}
	// A refused reading is journaled.
	a.accErr = &acmeadmin.Error{Status: http.StatusForbidden, Reason: acmeadmin.ReasonRight, Right: acmeadmin.RightRead}
	if res, body := h.get(leAccount + "?environnement=staging"); res.StatusCode != http.StatusForbidden ||
		!strings.Contains(body, "le droit getCertificateInfo") {
		t.Errorf("refus : %d", res.StatusCode)
	}
	if lines := h.auditOf("certificate.state"); len(lines) != 1 || lines[0].Code != "acme.right" {
		t.Errorf("audit : %+v", lines)
	}
	// An agent that fails: the page, with its problem.
	a.accErr = &acmeadmin.Error{Reason: acmeadmin.ReasonUnreachable}
	if res, body := h.get(leAccount + "?environnement=staging"); res.StatusCode != http.StatusServiceUnavailable ||
		!strings.Contains(body, "systemctl status fluid-ng-admin-acme") || !strings.Contains(body, "n&#39;a pas pu être lu") {
		t.Errorf("injoignable : %d", res.StatusCode)
	}

	// Absent: nothing asked.
	b := &stubACME{absent: true}
	h2 := leHarness(t, b)
	if res, body := h2.get(leAccount + "?environnement=staging"); res.StatusCode != http.StatusOK ||
		!strings.Contains(body, "ne tourne pas sur ce serveur") || b.asked() != 0 {
		t.Errorf("absent : %d", res.StatusCode)
	}
	if res, _ := h2.post(leAccount, url.Values{"csrf": {h2.csrf(lePage)}, "environnement": {"staging"}, "conditions": {leTerms},
		"accepte": {"1"}}); res.StatusCode != http.StatusOK || len(b.registered) != 0 {
		t.Errorf("absent, enregistrement : %d", res.StatusCode)
	}
}

// Registering: the box, the terms and the contact checked before anything, the second confirmation,
// then the agent asked once, and the audit with the agent's id of the request.
func TestLetsEncryptRegister(t *testing.T) {
	a := &stubACME{account: acmeadmin.Account{TermsNow: leTerms}, command: leCommand}
	h := leHarness(t, a)
	h.later(confirmWindow + time.Minute)
	form := url.Values{"environnement": {"staging"}, "conditions": {leTerms}, "contact": {"cert@exemple.test"}, "accepte": {"1"}}
	post := func(f url.Values) (*http.Response, string) {
		c := url.Values{}
		for k, v := range f {
			c[k] = slices.Clone(v)
		}
		c.Set("csrf", h.csrf(lePage))
		return h.post(leAccount, c)
	}
	with := func(k, v string) url.Values {
		c := url.Values{}
		for k, v := range form {
			c[k] = slices.Clone(v)
		}
		if v == "" {
			c.Del(k)
		} else {
			c.Set(k, v)
		}
		return c
	}
	for _, tc := range []struct {
		form url.Values
		want string
	}{
		{with("accepte", ""), "Cochez la case"},
		{with("conditions", "http://acme.exemple.test/c.pdf"), "pas une adresse https"},
		{with("conditions", `https://acme.exemple.test/"onclick`), "pas une adresse https"},
		{with("contact", "Certificats <cert@exemple.test>"), "une seule adresse, sans nom"},
		{with("contact", "a@exemple.test, b@exemple.test"), "une seule adresse, sans nom"},
		{with("contact", "cert?x=1@exemple.test"), "une seule adresse, sans nom"},
		{with("conditions", "https://acme.exemple.test/\xff"), "pas une adresse https"},
		{with("environnement", "testing"), "Environnement inconnu"},
	} {
		res, body := post(tc.form)
		if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, tc.want) || strings.Contains(body, "Confirmer votre identité") {
			t.Errorf("%v : %d, %q manque", tc.form, res.StatusCode, tc.want)
		}
	}
	// A refused contact keeps the box ticked.
	if _, body := post(with("contact", "x y@exemple.test")); !strings.Contains(body, `name="accepte" value="1" checked>`) {
		t.Error("case décochée")
	}
	if len(a.registered) != 0 || len(h.auditOf("certificate.acme.account")) != 0 {
		t.Fatal("refusé, et demandé ou journalisé")
	}

	// The second confirmation, with what is registered.
	res, body := post(form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") ||
		!strings.Contains(body, "Enregistrer un compte Let&#39;s Encrypt (essai) pour "+mainServer+", aux conditions "+leTerms+
			", contact : cert@exemple.test.") {
		t.Fatalf("confirmation : %d %s", res.StatusCode, body)
	}
	if len(a.registered) != 0 {
		t.Fatal("enregistré avant la confirmation")
	}
	// As a browser does: the fields the confirmation page carries, and only those.
	carried := url.Values{}
	for _, m := range hiddenField.FindAllStringSubmatch(body, -1) {
		if m[1] != "csrf" && m[1] != "confirmer" {
			carried.Add(m[1], html.UnescapeString(m[2]))
		}
	}
	if !reflect.DeepEqual(carried, form) {
		t.Fatalf("champs portés par la confirmation : %v", carried)
	}
	res, _ = post(confirmWith(carried, "x-essai", demo.Code))
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != leAccount+"?environnement=staging" {
		t.Fatalf("enregistrement : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if want := (acmeadmin.Registration{Env: "staging", Terms: leTerms, Contact: "cert@exemple.test"}); len(a.registered) != 1 ||
		a.registered[0] != want || a.tokens[len(a.tokens)-1] == "" {
		t.Fatalf("demande : %+v", a.registered)
	}
	in, out := h.phases("certificate.acme.account")
	if !reflect.DeepEqual(in.Before, map[string]any{"environnement": "staging", "conditions": leTerms, "contact": "cert@exemple.test"}) ||
		in.Target == nil || in.Target.Name != mainServer || in.Target.Type != "server" || in.Admin == nil ||
		out.Result != "ok" || !reflect.DeepEqual(out.After, map[string]any{"commande": leCommand}) {
		t.Errorf("audit : %+v\n%+v", in, out)
	}
	if _, body := h.get(leAccount + "?environnement=staging"); !strings.Contains(body, "Compte Let&#39;s Encrypt (essai) enregistré pour "+mainServer) {
		t.Error("message de fin")
	}

	// The terms changed: those of the moment, to read, the box not ticked; the code is fresh.
	a.regErr = &acmeadmin.Error{Status: http.StatusConflict, Reason: acmeadmin.ReasonTerms, Terms: leTerms + "?v=2",
		Message: "elles ont changé"}
	res, body = post(form)
	if res.StatusCode != http.StatusConflict || !strings.Contains(body, `name="conditions" value="`+leTerms+`?v=2"`) ||
		!strings.Contains(body, "ont changé depuis leur affichage") || strings.Contains(body, " checked>") {
		t.Errorf("conditions : %d %s", res.StatusCode, body)
	}
	if lines := h.auditOf("certificate.acme.account"); len(lines) != 4 || lines[3].Result != "refuse" || lines[3].Code != "acme.terms" ||
		lines[3].After["commande"] != leCommand {
		t.Errorf("audit du refus : %+v", lines)
	}
	// Terms the console does not take are not offered: those the agent reads again are.
	a.regErr = &acmeadmin.Error{Status: http.StatusConflict, Reason: acmeadmin.ReasonTerms}
	if _, body = post(form); !strings.Contains(body, `name="conditions" value="`+leTerms+`"`) {
		t.Errorf("conditions relues : %s", body)
	}
	// A right missing is the page's.
	a.regErr = &acmeadmin.Error{Status: http.StatusForbidden, Reason: acmeadmin.ReasonRight, Right: "installCertificate"}
	if res, body := post(form); res.StatusCode != http.StatusForbidden || !strings.Contains(body, "le droit installCertificate") {
		t.Errorf("droit : %d", res.StatusCode)
	}
	// The session the agent no longer takes.
	a.regErr = &acmeadmin.Error{Status: http.StatusUnauthorized, Reason: acmeadmin.ReasonSession}
	if res, _ := post(form); res.StatusCode != http.StatusSeeOther || !strings.Contains(res.Header.Get("Location"), "/ngadmin/connexion") {
		t.Errorf("session : %d", res.StatusCode)
	}
}

// leSummary is a summary as the agent gives it.
func leSummary() acmeadmin.Summary {
	now := time.Now()
	return acmeadmin.Summary{ID: leCommand, Expires: now.Add(10 * time.Minute), Env: "production", KeyBits: 3072,
		Names: []acmeadmin.SummaryName{
			{Name: mainServer, Proposed: true, View: "public", Public: &acmeadmin.SeenView{Addrs: []string{"192.0.2.10"}},
				LocalProbe: &acmeadmin.Routed{OK: true}, PublicProbe: &acmeadmin.Routed{OK: true, Redirected: true}},
			{Name: "autodiscover.filiale.test", View: "public", Reason: "ne pointe pas <b>ici</b>",
				Public: &acmeadmin.SeenView{Addrs: []string{"198.51.100.7"}}}},
		Notes: []string{"Une note de la règle."}, Skipped: 2,
		Installed: &acmeadmin.Installed{Deployed: &acmeadmin.Cert{Fingerprint: strings.Repeat("ab", 32), Issuer: "CN=R11",
			NotAfter: now.Add(20 * 24 * time.Hour), Names: []string{mainServer}}},
		Window: acmeadmin.Window{Hour: 3, Hours: 1}, NextWindow: now.Add(12 * time.Hour), ServedUntil: now.Add(6 * time.Hour),
		NowFirst: true, Changes: &acmeadmin.Changes{Out: []string{"ancien.exemple.test"}}}
}

// The controls: the names typed read, sent once without a second confirmation, the summary shown
// escaped, and the audit with the summary's id and the names proposed.
func TestLetsEncryptControls(t *testing.T) {
	a := &stubACME{summary: leSummary(), command: leCommand}
	h := leHarness(t, a)
	h.later(confirmWindow + time.Minute)
	post := func(env, bits, names string) (*http.Response, string) {
		return h.post(leControls, url.Values{"csrf": {h.csrf(lePage)}, "environnement": {env}, "taille": {bits}, "noms": {names}})
	}
	_, body := h.get(lePage)
	if !strings.Contains(body, `action="`+leControls+`"`) || !strings.Contains(body, `<option value="2048" selected>`) ||
		!strings.Contains(body, `href="`+leAccount+`?environnement=staging"`) {
		t.Errorf("formulaire : %s", body)
	}
	res, body := post("production", "3072", " Webmail.Exemple.test.\nwebmail.exemple.test, autre.exemple.test;\n\n")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d : %s", res.StatusCode, body)
	}
	for _, want := range []string{"Récapitulatif", "1 nom proposé sur 2", "RSA de 3072 bits", "ne pointe pas &lt;b&gt;ici&lt;/b&gt;",
		"par 443", "Une note de la règle.", "écartées : 2.", "<dt>Sortent</dt><dd>ancien.exemple.test</dd>", "émis par CN=R11",
		"chaque jour de 03:00 à 04:00", "leur redémarrage sera proposé tout de suite", "le service est coupé une minute environ"} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %q", want)
		}
	}
	if strings.Contains(body, "<b>ici") || strings.Contains(body, "Confirmer votre identité") {
		t.Error("non échappé, ou confirmation demandée")
	}
	want := acmeadmin.ControlsRequest{Env: "production", Names: []string{"webmail.exemple.test", "autre.exemple.test"}, KeyBits: 3072}
	if len(a.controls) != 1 || !reflect.DeepEqual(a.controls[0], want) {
		t.Fatalf("demande : %+v", a.controls)
	}
	in, out := h.phases("certificate.acme.checks")
	if !reflect.DeepEqual(in.Before, map[string]any{"environnement": "production", "taille": "3072",
		"noms": []any{"webmail.exemple.test", "autre.exemple.test"}}) || in.Target == nil || in.Target.Name != mainServer ||
		out.Result != "ok" || !reflect.DeepEqual(out.After, map[string]any{"recapitulatif": leCommand,
		"noms_proposes": []any{mainServer}, "commande": leCommand}) {
		t.Errorf("audit : %+v\n%+v", in, out)
	}

	// What the console refuses is not sent, nor journaled.
	long := strings.Repeat(strings.Repeat("a", 60)+".", 4) + "test"
	var many, longs []string
	for i := range acmeadmin.MaxNames + 1 {
		many = append(many, "n"+strings.Repeat("x", i%10)+string(rune('a'+i%26))+string(rune('a'+i/26))+".exemple.test")
		longs = append(longs, string(rune('a'+i%26))+string(rune('a'+i/26))+long)
	}
	for _, tc := range []struct{ env, bits, names, want string }{
		{"testing", "2048", "", "Environnement inconnu"},
		{"staging", "1024", "", "Taille de clé : 2048, 3072 ou 4096."},
		{"staging", "", "", "Taille de clé"},
		{"staging", "2048", "café.exemple.test", "forme xn--"},
		{"staging", "2048", strings.Repeat("a", 254), "au plus 253 caractères"},
		{"staging", "2048", strings.Join(many, "\n"), "Au plus 100 noms"},
		{"staging", "2048", strings.Join(longs[:acmeadmin.MaxNames], "\n"), "Trop de noms, ou trop longs"},
	} {
		res, body := post(tc.env, tc.bits, tc.names)
		if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, tc.want) {
			t.Errorf("%s %s : %d, %q manque", tc.env, tc.bits, res.StatusCode, tc.want)
		}
	}
	if len(a.controls) != 1 || len(h.auditOf("certificate.acme.checks")) != 2 {
		t.Fatalf("refusé, et demandé ou journalisé : %d", len(a.controls))
	}

	// No account: the problem links to it, and the form keeps what was typed.
	a.sumErr = &acmeadmin.Error{Status: http.StatusConflict, Reason: acmeadmin.ReasonNoAccount, Message: "aucun compte"}
	res, body = post("staging", "4096", "webmail.exemple.test")
	if res.StatusCode != http.StatusConflict || !strings.Contains(body, `Aucun compte Let&#39;s Encrypt`) ||
		!strings.Contains(body, `href="`+leAccount+`?environnement=staging">Le compte</a>`) ||
		!strings.Contains(body, `<option value="staging" selected>`) || !strings.Contains(body, `<option value="4096" selected>`) ||
		!strings.Contains(body, ">webmail.exemple.test</textarea>") || !strings.Contains(body, "Redémarrages") {
		t.Errorf("sans compte : %d %s", res.StatusCode, body)
	}
	if lines := h.auditOf("certificate.acme.checks"); len(lines) != 4 || lines[3].Code != "acme.account" ||
		!reflect.DeepEqual(lines[3].After, map[string]any{"commande": leCommand}) {
		t.Errorf("audit du refus : %+v", lines)
	}
	// A right missing is the page's.
	a.sumErr = &acmeadmin.Error{Status: http.StatusForbidden, Reason: acmeadmin.ReasonRight, Right: "generateCSR"}
	if res, body := post("staging", "2048", ""); res.StatusCode != http.StatusForbidden || !strings.Contains(body, "le droit generateCSR") ||
		strings.Contains(body, "Redémarrages") {
		t.Errorf("droit : %d", res.StatusCode)
	}
	// A late agent: the form, with its problem.
	a.sumErr = &acmeadmin.Error{Status: http.StatusBadGateway, Reason: acmeadmin.ReasonACME, Message: "l'annuaire <i>tarde</i>"}
	if res, body := post("staging", "2048", ""); res.StatusCode != http.StatusBadGateway || !strings.Contains(body, "&lt;i&gt;tarde") {
		t.Errorf("annuaire : %d", res.StatusCode)
	}

	// Absent: nothing asked.
	b := &stubACME{absent: true}
	h2 := leHarness(t, b)
	if res, body := h2.post(leControls, url.Values{"csrf": {h2.csrf(lePage)}, "environnement": {"staging"}, "taille": {"2048"}}); res.StatusCode != http.StatusOK ||
		!strings.Contains(body, "ne tourne pas sur ce serveur") || len(b.controls) != 0 {
		t.Errorf("absent : %d", res.StatusCode)
	}
}

// The demo's agent: the account of production registered, the one of essai to register, then the
// controls of essai with the names it proposes and those it does not.
func TestLetsEncryptDemoAccount(t *testing.T) {
	h := newHarness(t).inFrench()
	h.server.HostedOn(mainServer)
	h.withACME()
	h.signIn("admin@exemple.test")
	if _, body := h.get(leAccount + "?environnement=production"); !strings.Contains(body, "cert@exemple.test") ||
		!strings.Contains(body, "par admin@exemple.test") {
		t.Errorf("production : %s", body)
	}
	controls := func() (*http.Response, string) {
		return h.post(leControls, url.Values{"csrf": {h.csrf(lePage)}, "environnement": {"staging"}, "taille": {"2048"},
			"noms": {"webmail.exemple.test\nwww.ailleurs.test"}})
	}
	if res, body := controls(); res.StatusCode != http.StatusConflict || !strings.Contains(body, "Le compte</a>") {
		t.Errorf("essai sans compte : %d", res.StatusCode)
	}
	_, body := h.get(leAccount + "?environnement=staging")
	if !strings.Contains(body, `name="conditions" value="`+acmeadmin.DemoTerms+`"`) {
		t.Fatalf("conditions de la démo : %s", body)
	}
	res, _ := h.post(leAccount, url.Values{"csrf": {h.csrf(lePage)}, "environnement": {"staging"}, "conditions": {acmeadmin.DemoTerms},
		"contact": {"cert@exemple.test"}, "accepte": {"1"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("enregistrement : %d", res.StatusCode)
	}
	if _, body := h.get(leAccount + "?environnement=staging"); strings.Contains(body, `name="accepte"`) || !strings.Contains(body, "cert@exemple.test") {
		t.Errorf("essai enregistré : %s", body)
	}
	res, body = controls()
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "4 noms proposés sur 7") ||
		!strings.Contains(body, "ne pointe pas sur ce serveur") || !strings.Contains(body, "<dt>Entrent</dt><dd>autoconfig.exemple.test</dd>") {
		t.Errorf("contrôles : %d %s", res.StatusCode, body)
	}
	lines := h.auditOf("certificate.acme.checks")
	if len(lines) != 4 || lines[1].Code != "acme.account" || lines[3].Result != "ok" {
		t.Fatalf("audit : %+v", lines)
	}
	if id, _ := lines[3].After["commande"].(string); len(id) != 18 || lines[3].After["recapitulatif"] != id {
		t.Errorf("commande de la démo : %+v", lines[3].After)
	}
}
