// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"html"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/admin/demo"
)

const leWithdraw = lePage + "/retirer"

var deployedPrint = regexp.MustCompile(`<dt>Déployé</dt><dd><code class="empreinte" title="([0-9a-f]{64})"`)

var (
	leDeployed = strings.Repeat("ad", 32)
	leKept     = strings.Repeat("b1", 32)
	leEnding   = strings.Repeat("c2", 32)
)

// withdrawCerts: a deployed certificate, a previous set revenir takes, one it refuses, and the
// self-signed certificate of the names deployed.
func withdrawCerts(now time.Time) acmeadmin.Certificates {
	names := []string{mainServer, "webmail.exemple.test"}
	return acmeadmin.Certificates{
		Deployed: &acmeadmin.Cert{Fingerprint: leDeployed, Names: names, Issuer: "CN=R11,O=Let's Encrypt,C=US",
			NotBefore: now.AddDate(0, 0, -10), NotAfter: now.AddDate(0, 0, 80)},
		Previous: []acmeadmin.Cert{
			{Fingerprint: leKept, Names: names, OtherNames: 2, Issuer: "CN=Autorité <commerciale>", NotBefore: now.AddDate(-1, 0, 0),
				NotAfter: now.AddDate(0, 0, 60)},
			{Fingerprint: leEnding, Names: []string{mainServer}, Issuer: "CN=Ancienne", NotBefore: now.AddDate(-1, 0, 0),
				NotAfter: now.Add(6 * 24 * time.Hour)},
		},
		Self: acmeadmin.SelfOffer{Names: names},
	}
}

// The page is reached by a button of the Let's Encrypt page, which does not read it; it shows the
// certificate deployed, each previous set with its button or why it has none, and the self-signed
// certificate the withdrawal would put. A reading given is not journaled.
func TestLetsEncryptWithdrawPage(t *testing.T) {
	a := &stubACME{certs: withdrawCerts(time.Now())}
	h := leHarness(t, a)
	_, body := h.get(lePage)
	if !strings.Contains(body, `href="`+leWithdraw+`" id="retirer"`) || a.certReads != 0 {
		t.Fatalf("bouton : %d lectures", a.certReads)
	}
	res, body := h.get(leWithdraw)
	if res.StatusCode != http.StatusOK || a.certReads != 1 {
		t.Fatalf("%d, %d lectures", res.StatusCode, a.certReads)
	}
	prev, self := between(body, `id="precedent"`, `id="auto-signe"`), between(body, `id="auto-signe"`, "Ensuite, le proxy")
	for _, want := range []string{`title="` + leDeployed + `">` + shortPrint(leDeployed), "émis par CN=R11,O=Let&#39;s Encrypt,C=US",
		mainServer + ", webmail.exemple.test"} {
		if !strings.Contains(between(body, "<h2>En service</h2>", `id="precedent"`), want) {
			t.Errorf("déployé : manque %q", want)
		}
	}
	for _, want := range []string{`<input type="hidden" name="vers" value="previous">`,
		`<input type="hidden" name="empreinte" value="` + leKept + `">`, "CN=Autorité &lt;commerciale&gt;", ", et 2 autres",
		"Remettre ce précédent", `title="` + leEnding + `"`, "Il finit dans moins de 7 jours : l&#39;agent refuserait de le remettre."} {
		if !strings.Contains(prev, want) {
			t.Errorf("précédents : manque %q", want)
		}
	}
	if strings.Contains(prev, `value="`+leEnding+`"`) || strings.Count(prev, "Remettre ce précédent") != 1 {
		t.Error("un précédent à moins de 7 jours a son bouton")
	}
	for _, want := range []string{`<input type="hidden" name="vers" value="self-signed">`, "<dd>" + mainServer + ", webmail.exemple.test</dd>",
		`name="jours" min="1" max="3650" value="365"`, `<option value="2048" selected>2048 bits</option>`, "Poser l&#39;auto-signé"} {
		if !strings.Contains(self, want) {
			t.Errorf("auto-signé : manque %q", want)
		}
	}
	if strings.Contains(self, `name="noms"`) {
		t.Error("les noms de l'auto-signé se saisissent")
	}
	// No previous set: the sentence of § 4.4. Names that do not go to a self-signed: no form.
	a.certs.Previous, a.certs.Self = []acmeadmin.Cert{}, acmeadmin.SelfOffer{Message: "« *.exemple.test » n'est pas un nom DNS"}
	_, body = h.get(leWithdraw)
	if !strings.Contains(between(body, `id="precedent"`, `id="auto-signe"`), html.EscapeString(french.T(noPrevious))) ||
		strings.Contains(body, "Remettre ce précédent") {
		t.Error("sans précédent")
	}
	if self := between(body, `id="auto-signe"`, "Ensuite, le proxy"); !strings.Contains(self, "ne vont pas à un auto-signé") ||
		!strings.Contains(self, "« *.exemple.test » n&#39;est pas un nom DNS") || strings.Contains(self, "<form") {
		t.Errorf("auto-signé impossible : %s", self)
	}
	if lines := h.auditOf("certificate.state"); len(lines) != 0 {
		t.Errorf("lecture journalisée : %+v", lines)
	}
}

// The readings the agent refuses: busy and a failed gesture on the page, journaled; a right and a
// session as a whole; the agent gone, nothing asked.
func TestLetsEncryptWithdrawRead(t *testing.T) {
	a := &stubACME{certsErr: &acmeadmin.Error{Status: http.StatusConflict, Reason: acmeadmin.ReasonBusy, Message: "occupé"}}
	h := leHarness(t, a)
	res, body := h.get(leWithdraw)
	if res.StatusCode != http.StatusConflict || !strings.Contains(body, "Une autre action de l&#39;agent") || strings.Contains(body, "<h2>En service</h2>") {
		t.Errorf("occupé : %d", res.StatusCode)
	}
	a.certsErr = &acmeadmin.Error{Status: http.StatusBadGateway, Reason: acmeadmin.ReasonGestures, Message: "etat : délai"}
	if res, body := h.get(leWithdraw); res.StatusCode != http.StatusBadGateway || !strings.Contains(body, "Une commande que l&#39;agent lance sur le serveur a échoué.") ||
		!strings.Contains(body, "etat : délai") {
		t.Errorf("geste : %d", res.StatusCode)
	}
	if lines := h.auditOf("certificate.state"); len(lines) != 2 || lines[0].Code != "acme.busy" || lines[1].Target == nil ||
		lines[1].Target.Name != mainServer {
		t.Errorf("audit : %+v", lines)
	}
	a.certsErr = &acmeadmin.Error{Status: http.StatusForbidden, Reason: acmeadmin.ReasonRight, Right: acmeadmin.RightRead}
	if res, body := h.get(leWithdraw); res.StatusCode != http.StatusForbidden || !strings.Contains(body, "le droit "+acmeadmin.RightRead) ||
		strings.Contains(body, "Retirer le certificat") {
		t.Errorf("droit : %d", res.StatusCode)
	}
	a.certsErr = &acmeadmin.Error{Status: http.StatusUnauthorized, Reason: acmeadmin.ReasonSession}
	if res, _ := h.get(leWithdraw); res.StatusCode != http.StatusSeeOther || !strings.Contains(res.Header.Get("Location"), "/ngadmin/connexion") {
		t.Errorf("session : %d", res.StatusCode)
	}

	h2 := leHarness(t, &stubACME{absent: true})
	if res, body := h2.get(leWithdraw); res.StatusCode != http.StatusOK || !strings.Contains(body, "ne tourne pas sur ce serveur") ||
		strings.Contains(body, `id="precedent"`) {
		t.Errorf("absent : %d", res.StatusCode)
	}
	a2 := &stubACME{absent: true}
	h3 := leHarness(t, a2)
	if res, body := h3.postLE(leWithdraw, url.Values{"vers": {"previous"}, "empreinte": {leKept}}); res.StatusCode != http.StatusOK ||
		!strings.Contains(body, "ne tourne pas sur ce serveur") || a2.certReads != 0 || len(a2.puts) != 0 ||
		len(h3.auditOf(acmeadmin.ActionWithdraw)) != 0 {
		t.Errorf("absent, retrait : %d", res.StatusCode)
	}
}

// The withdrawal: the console reads again what it would put, and refuses in the card what the agent
// would refuse, before the confirmation; then the confirmation says what will serve, the audit, the
// agent; its refusals in the card of the choice, a right as a whole.
func TestLetsEncryptWithdraw(t *testing.T) {
	now := time.Now()
	a := &stubACME{command: leCommand, certs: withdrawCerts(now)}
	h := leHarness(t, a)
	h.later(confirmWindow + time.Minute)
	for _, tc := range []struct {
		form   url.Values
		status int
		card   string
		want   string
	}{
		{url.Values{}, http.StatusBadRequest, "", "Choisissez le précédent ou l&#39;auto-signé."},
		{url.Values{"vers": {"ailleurs"}}, http.StatusBadRequest, "", "Choisissez le précédent"},
		{url.Values{"vers": {"previous"}, "empreinte": {leDeployed}}, http.StatusConflict, "previous", "n&#39;est pas de ceux que l&#39;agent garde"},
		{url.Values{"vers": {"previous"}}, http.StatusConflict, "previous", "n&#39;est pas de ceux que l&#39;agent garde"},
		{url.Values{"vers": {"previous"}, "empreinte": {leEnding}}, http.StatusConflict, "previous", "finit dans moins de 7 jours"},
		{url.Values{"vers": {"self-signed"}, "jours": {"0"}}, http.StatusBadRequest, "self-signed", "va de 1 à 3650 jours"},
		{url.Values{"vers": {"self-signed"}, "taille": {"1024"}}, http.StatusBadRequest, "self-signed", "2048, 3072 ou 4096 bits"},
	} {
		reads := a.certReads
		res, body := h.postLE(leWithdraw, tc.form)
		where := body
		switch tc.card {
		case "precedent":
			where = between(body, `id="precedent"`, `id="auto-signe"`)
		case "auto-signe":
			where = between(body, `id="auto-signe"`, "Ensuite, le proxy")
		}
		if res.StatusCode != tc.status || !strings.Contains(where, tc.want) || strings.Contains(body, "Confirmer votre identité") ||
			a.certReads != reads+1 || !strings.Contains(body, "<h2>En service</h2>") {
			t.Errorf("%v : %d, %q manque", tc.form, res.StatusCode, tc.want)
		}
	}
	// The size refused stays in the form.
	if _, body := h.postLE(leWithdraw, url.Values{"vers": {"self-signed"}, "jours": {"30"}, "taille": {"1024"}}); !strings.Contains(body,
		`max="3650" value="30"`) {
		t.Error("durée perdue")
	}
	a.certs.Self = acmeadmin.SelfOffer{Message: "« *.exemple.test » n'est pas un nom DNS"}
	res, body := h.postLE(leWithdraw, url.Values{"vers": {"self-signed"}})
	if card := between(body, `id="auto-signe"`, "Ensuite, le proxy"); res.StatusCode != http.StatusConflict ||
		!strings.Contains(card, "Les noms du certificat déployé ne vont pas à un auto-signé : rien n&#39;est fait.") {
		t.Errorf("noms : %d %s", res.StatusCode, card)
	}
	if card := between(body, `id="precedent"`, `id="auto-signe"`); !strings.Contains(card, "Le précédent revient avec sa clé "+
		"et ses noms. Le certificat déployé est gardé comme précédent à sa place.") {
		t.Errorf("carte du précédent : %s", card)
	}
	a.certs = withdrawCerts(now)
	if len(a.puts) != 0 || len(h.auditOf(acmeadmin.ActionWithdraw)) != 0 {
		t.Fatal("refusé, et demandé ou journalisé")
	}

	// Back to the previous set.
	kept := a.certs.Previous[0]
	form := url.Values{"vers": {"previous"}, "empreinte": {leKept}}
	res, body = h.postLE(leWithdraw, form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") ||
		!strings.Contains(body, "Remettre en service sur "+mainServer+" le précédent "+shortPrint(leKept)+", émis par CN=Autorité "+
			"&lt;commerciale&gt;, jusqu&#39;au "+kept.NotAfter.Local().Format("02/01/2006 15:04")+", noms (2) : "+mainServer+
			", webmail.exemple.test. Il remplace le certificat déployé, "+shortPrint(leDeployed)+", gardé comme précédent.") ||
		!strings.Contains(body, "Le certificat retiré n&#39;est pas révoqué.") {
		t.Fatalf("confirmation : %d %s", res.StatusCode, body)
	}
	carried := carriedBy(body)
	if !reflect.DeepEqual(carried, form) || len(a.puts) != 0 {
		t.Fatalf("champs portés : %v", carried)
	}
	res, _ = h.postLE(leWithdraw, confirmWith(carried, "x-essai", demo.Code))
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != lePage {
		t.Fatalf("retrait : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	want := stubPut{acmeadmin.ActionWithdraw, acmeadmin.PutRequest{To: acmeadmin.ToPrevious, Fingerprint: leKept}}
	if len(a.puts) != 1 || !reflect.DeepEqual(a.puts[0], want) {
		t.Fatalf("demandes : %+v", a.puts)
	}
	in, out := h.phases(acmeadmin.ActionWithdraw)
	if !reflect.DeepEqual(in.Before, map[string]any{"vers": "previous", "empreinte": leKept}) || in.Target == nil ||
		in.Target.Name != mainServer || in.Target.Type != "server" || out.Result != "ok" ||
		!reflect.DeepEqual(out.After, map[string]any{"commande": leCommand}) {
		t.Errorf("audit : %+v\n%+v", in, out)
	}
	if _, body := h.get(lePage); !strings.Contains(body, "Retrait lancé. L&#39;agent relit d&#39;abord ce qui est en service, et décide") {
		t.Error("message de fin")
	}

	// To a self-signed certificate of the names deployed: no names typed, its life and its size.
	h.later(2 * (confirmWindow + time.Minute))
	a.puts = nil
	form = url.Values{"vers": {"self-signed"}, "jours": {"30"}, "taille": {"3072"}}
	res, body = h.postLE(leWithdraw, form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Poser sur "+mainServer+" un certificat auto-signé neuf, signé "+
		"par l&#39;autorité de Zimbra, aux noms du certificat déployé (2) : "+mainServer+", webmail.exemple.test ; pour 30 jours, "+
		"clé RSA de 3072 bits. Il remplace le certificat déployé, "+shortPrint(leDeployed)+", gardé comme précédent.") {
		t.Fatalf("confirmation : %d %s", res.StatusCode, body)
	}
	carried = carriedBy(body)
	if !reflect.DeepEqual(carried, form) {
		t.Fatalf("champs portés : %v", carried)
	}
	if res, _ := h.postLE(leWithdraw, confirmWith(carried, "x-essai", demo.Code)); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("retrait : %d", res.StatusCode)
	}
	want = stubPut{acmeadmin.ActionWithdraw, acmeadmin.PutRequest{To: acmeadmin.ToSelf, Days: 30, KeyBits: 3072}}
	if len(a.puts) != 1 || !reflect.DeepEqual(a.puts[0], want) {
		t.Fatalf("demandes : %+v", a.puts)
	}
	if lines := h.auditOf(acmeadmin.ActionWithdraw); len(lines) != 4 ||
		!reflect.DeepEqual(lines[2].Before, map[string]any{"vers": "self-signed", "jours": "30", "taille": "3072"}) {
		t.Errorf("audit : %+v", lines)
	}

	// The agent's refusals: in the card of the choice, journaled; a right as a whole.
	h.later(0)
	for _, tc := range []struct {
		err  *acmeadmin.Error
		form url.Values
		card string
		want string
	}{
		{&acmeadmin.Error{Status: http.StatusConflict, Reason: acmeadmin.ReasonPrevious, Message: "inconnu"},
			url.Values{"vers": {"previous"}, "empreinte": {leKept}}, "precedent", "Ce précédent n&#39;est pas de ceux que l&#39;agent garde : rien n&#39;est fait."},
		{&acmeadmin.Error{Status: http.StatusConflict, Reason: acmeadmin.ReasonNames, Message: "joker"},
			url.Values{"vers": {"self-signed"}}, "auto-signe", "Les noms du certificat déployé ne vont pas à un auto-signé"},
		{&acmeadmin.Error{Status: http.StatusConflict, Reason: acmeadmin.ReasonBusy, Message: "occupé"},
			url.Values{"vers": {"self-signed"}}, "auto-signe", "Une autre action"},
		{&acmeadmin.Error{Status: http.StatusBadGateway, Reason: acmeadmin.ReasonGestures, Message: "revenir : moins de 7 jours"},
			url.Values{"vers": {"previous"}, "empreinte": {leKept}}, "precedent", "revenir : moins de 7 jours"},
	} {
		a.putErr = tc.err
		res, body := h.postLE(leWithdraw, tc.form)
		card := between(body, `id="precedent"`, `id="auto-signe"`)
		other := between(body, `id="auto-signe"`, "Ensuite, le proxy")
		if tc.card == "auto-signe" {
			card, other = other, card
		}
		if res.StatusCode != tc.err.Status || !strings.Contains(card, tc.want) || strings.Contains(other, `class="message erreur"`) {
			t.Errorf("%s : %d %s", tc.err.Reason, res.StatusCode, card)
		}
	}
	lines := h.auditOf(acmeadmin.ActionWithdraw)
	var results []string
	for i := 5; i < len(lines); i += 2 {
		results = append(results, lines[i].Result+" "+lines[i].Code)
	}
	if want := []string{"refuse acme.previous", "refuse acme.names", "refuse acme.busy", "erreur acme.actions"}; len(lines) != 12 ||
		!reflect.DeepEqual(results, want) {
		t.Errorf("audit des refus : %d lignes, %v", len(lines), results)
	}
	a.putErr = &acmeadmin.Error{Status: http.StatusForbidden, Reason: acmeadmin.ReasonRight, Right: "installCertificate"}
	if res, body := h.postLE(leWithdraw, url.Values{"vers": {"self-signed"}}); res.StatusCode != http.StatusForbidden ||
		!strings.Contains(body, "le droit installCertificate") || strings.Contains(body, `id="auto-signe"`) {
		t.Errorf("droit : %d", res.StatusCode)
	}
}

// The demo, both ways: the first previous set ends in less than 7 days, without a button; the
// withdrawal to a self-signed certificate keeps the Let's Encrypt set as the previous one, the
// page follows it; then back to it, and no previous set is kept.
func TestLetsEncryptDemoWithdraw(t *testing.T) {
	h := newHarness(t).inFrench()
	h.server.HostedOn(mainServer)
	d := h.withACME()
	var clock atomic.Int64
	clock.Store(time.Now().UnixNano())
	d.SetClock(func() time.Time { return time.Unix(0, clock.Load()) })
	h.signIn("admin@exemple.test")
	_, body := h.get(leWithdraw)
	prev := between(body, `id="precedent"`, `id="auto-signe"`)
	if !strings.Contains(prev, "Il finit dans moins de 7 jours") || strings.Contains(prev, "Remettre ce précédent") ||
		!strings.Contains(body, "<dd>"+mainServer+", autodiscover.exemple.test, webmail.exemple.test</dd>") {
		t.Fatalf("début : %s", body)
	}
	m := deployedPrint.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("déployé : %s", body)
	}
	le := m[1]
	if res, _ := h.postLE(leWithdraw, url.Values{"vers": {"self-signed"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("vers l'auto-signé : %d", res.StatusCode)
	}
	if _, body = h.get(lePage); !strings.Contains(body, `hx-trigger="every 2s"`) || !strings.Contains(body, "<dd>retrait</dd>") {
		t.Errorf("vers l'auto-signé : pas suivi")
	}
	if res, _ := h.get(leWithdraw); res.StatusCode != http.StatusConflict {
		t.Errorf("pendant le retrait : %d", res.StatusCode)
	}
	clock.Add(int64(30 * time.Second))
	_, body = h.get(leWithdraw)
	prev = between(body, `id="precedent"`, `id="auto-signe"`)
	if !strings.Contains(prev, `<input type="hidden" name="empreinte" value="`+le+`">`) ||
		!strings.Contains(between(body, "<h2>En service</h2>", `id="precedent"`), "OU=Zimbra Collaboration Server") {
		t.Fatalf("après l'auto-signé : %s", body)
	}
	if res, _ := h.postLE(leWithdraw, url.Values{"vers": {"previous"}, "empreinte": {le}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("vers le précédent : %d", res.StatusCode)
	}
	clock.Add(int64(30 * time.Second))
	_, body = h.get(leWithdraw)
	if !strings.Contains(body, html.EscapeString(french.T(noPrevious))) || !strings.Contains(body, `title="`+le+`"`) ||
		!strings.Contains(body, "Let&#39;s Encrypt,C=US") {
		t.Errorf("revenu : %s", body)
	}
}
