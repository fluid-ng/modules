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
	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/admin/demo"
)

const leStart = lePage + "/obtenir"

// selfSignedCerts: what zmcertmgr gives for a fresh server, as the demo models it: the proxy's
// certificate is the one Zimbra made for itself.
func selfSignedCerts() []admin.Certificate {
	now := time.Now()
	c := func(service string) admin.Certificate {
		return admin.Certificate{Server: mainServer, Service: service, Subject: "OU = Zimbra Collaboration Server, CN = " + mainServer,
			Issuer: "O = CA, OU = Zimbra Collaboration Server, CN = " + mainServer, Names: []string{mainServer},
			NotBefore: now.AddDate(0, 0, -5), Expiry: now.AddDate(0, 0, 360)}
	}
	return []admin.Certificate{c("mailboxd"), c("mta"), c("proxy"), c("ldap")}
}

// postStart sends the form of the first screen, with a fresh CSRF field.
func (h *harness) postStart(form url.Values) (*http.Response, string) {
	h.t.Helper()
	c := url.Values{}
	for k, v := range form {
		c[k] = slices.Clone(v)
	}
	c.Set("csrf", h.csrf(lePage))
	return h.post(leStart, c)
}

// startForm: the first screen as a browser sends it, the terms of a fresh account accepted.
func startForm() url.Values {
	return url.Values{"environnement": {"production"}, "taille": {"2048"}, "noms": {""}, "contact": {""},
		"conditions": {leTerms}, "accepte": {"1"}}
}

// startAtRecap goes through the path as far as the summary, for an administrator whose last code is old:
// the one confirmation of the path is given at « Continue ».
func startAtRecap(t *testing.T) (*harness, *stubACME) {
	t.Helper()
	s := leOrderSummary()
	s.Installed.Deployed = nil
	s.Expires = time.Now().Add(30 * time.Minute)
	a := &stubACME{account: acmeadmin.Account{TermsNow: leTerms}, summary: s, command: leCommand}
	h := leHarness(t, a)
	h.later(confirmWindow + time.Minute)
	res, body := h.postStart(startForm())
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") {
		t.Fatalf("confirmation : %d %s", res.StatusCode, body)
	}
	res, body = h.postStart(confirmWith(carriedBy(body), "x-essai", demo.Code))
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `action="`+leOrder+`"`) {
		t.Fatalf("récapitulatif : %d %s", res.StatusCode, body)
	}
	return h, a
}

// The first screen: the terms to accept when there is no account, a contact empty by default, the
// rest in « Options », folded.
func TestLetsEncryptStartScreen(t *testing.T) {
	a := &stubACME{account: acmeadmin.Account{TermsNow: leTerms}}
	h := leHarness(t, a)
	res, body := h.get(leStart)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d : %s", res.StatusCode, body)
	}
	for _, want := range []string{`<h1>Obtenir un certificat</h1>`, `action="` + leStart + `"`, `name="conditions" value="` + leTerms + `"`,
		`name="accepte" value="1">`, `<details><summary>Options</summary>`, `name="contact" value=""`,
		`<option value="2048" selected>`, `class="principal-btn">Continuer</button>`, `<a class="bouton" href="` + lePage + `">Annuler</a>`,
		"rien ne vous sera redemandé pendant encore"} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %q", want)
		}
	}
	if strings.Contains(body, "cert@") {
		t.Error("une adresse de contact proposée")
	}
	// The options hold the environment, the key size and the other names, and are folded.
	opts := between(body, "<details", "</details>")
	for _, want := range []string{`name="environnement"`, `name="taille"`, `name="noms"`, `name="contact"`} {
		if !strings.Contains(opts, want) {
			t.Errorf("hors des options : %s", want)
		}
	}
	if strings.Contains(between(body, "<details", ">"), " open") || strings.Contains(opts, `name="accepte"`) {
		t.Error("options ouvertes, ou case des conditions repliée")
	}
	// An account registered: no terms to accept.
	a.account = acmeadmin.Account{Registered: true, TermsNow: leTerms}
	if _, body := h.get(leStart); strings.Contains(body, `name="accepte"`) || strings.Contains(body, `name="conditions"`) {
		t.Error("conditions proposées à un compte enregistré")
	}
	if lines := h.auditOf("certificate.state"); len(lines) != 0 {
		t.Errorf("lecture journalisée : %+v", lines)
	}
	// Without the agent, it says so; on another server, the page is not there.
	b := &stubACME{absent: true}
	h2 := leHarness(t, b)
	if _, body := h2.get(leStart); !strings.Contains(body, "ne tourne pas sur ce serveur") || strings.Contains(body, `id="obtenir"`) {
		t.Error("agent absent")
	}
	if res, _ := h.get("/ngadmin/certificats/" + archiveServer + "/letsencrypt/obtenir"); res.StatusCode != http.StatusConflict {
		t.Errorf("autre serveur : %d", res.StatusCode)
	}
}

// The whole path with one password: « Continue » asks for it, then the account, the checks and the
// summary follow, and the order needs no new password. Each gesture has its audit lines.
func TestLetsEncryptStartPath(t *testing.T) {
	h, a := startAtRecap(t)
	// The account, with no contact, then the checks, each asked once, with the administrator's own access.
	if want := (acmeadmin.Registration{Env: "production", Terms: leTerms}); len(a.registered) != 1 || a.registered[0] != want {
		t.Fatalf("compte : %+v", a.registered)
	}
	if want := (acmeadmin.ControlsRequest{Env: "production", KeyBits: 2048}); len(a.controls) != 1 || !reflect.DeepEqual(a.controls[0], want) {
		t.Fatalf("contrôles : %+v", a.controls)
	}
	if len(a.tokens) == 0 || slices.Contains(a.tokens, "") {
		t.Errorf("accès : %q", a.tokens)
	}
	in, out := h.phases("certificate.acme.account")
	if !reflect.DeepEqual(in.Before, map[string]any{"environnement": "production", "conditions": leTerms, "contact": ""}) ||
		in.Target == nil || in.Target.Type != "server" || in.Target.Name != mainServer || in.Admin == nil ||
		out.Result != "ok" || !reflect.DeepEqual(out.After, map[string]any{"commande": leCommand}) {
		t.Errorf("audit du compte : %+v\n%+v", in, out)
	}
	in, out = h.phases("certificate.acme.checks")
	if in.Before["environnement"] != "production" || in.Before["taille"] != "2048" || in.Target == nil || in.Target.Name != mainServer ||
		out.Result != "ok" || out.After["recapitulatif"] != leCommand {
		t.Errorf("audit des contrôles : %+v\n%+v", in, out)
	}
	// The summary says the password is not asked again for a while.
	_, body := h.get(leRecap)
	if !strings.Contains(body, `id="confirmation-commande"`) || !strings.Contains(body, "Votre mot de passe vient d&#39;être confirmé") ||
		!strings.Contains(body, "Au-delà, elle le redemande.") {
		t.Error("le récapitulatif ne dit pas la fenêtre du mot de passe")
	}
	// The order, within the window: no new password.
	form := url.Values{"action": {"obtenir"}, "recapitulatif": {leCommand}, "noms": {"webmail.exemple.test"}, "mode": {"automatic"}}
	res, body := h.postOrder(form)
	if res.StatusCode != http.StatusSeeOther || strings.Contains(body, "Confirmer votre identité") {
		t.Fatalf("commande : %d %s", res.StatusCode, body)
	}
	if len(a.orders) != 1 || a.orders[0].Action != acmeadmin.ActionObtain || a.orders[0].Summary != leCommand {
		t.Fatalf("commande : %+v", a.orders)
	}
	in, out = h.phases(acmeadmin.ActionObtain)
	if in.Before["recapitulatif"] != leCommand || out.Result != "ok" {
		t.Errorf("audit de la commande : %+v\n%+v", in, out)
	}
}

// What the one confirmation says, and what it carries.
func TestLetsEncryptStartConfirmation(t *testing.T) {
	a := &stubACME{account: acmeadmin.Account{TermsNow: leTerms}, summary: leOrderSummary(), command: leCommand}
	h := leHarness(t, a)
	h.later(confirmWindow + time.Minute)
	form := startForm()
	form.Set("contact", "cert@exemple.test")
	form.Set("noms", "Webmail.exemple.test")
	res, body := h.postStart(form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	for _, want := range []string{
		"Obtenir un certificat Let&#39;s Encrypt (production) pour " + mainServer + ", webmail.exemple.test : la console contrôle les noms",
		"Un compte Let&#39;s Encrypt est d&#39;abord enregistré, aux conditions " + leTerms + ", contact : cert@exemple.test."} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %q", want)
		}
	}
	if !reflect.DeepEqual(carriedBy(body), form) {
		t.Errorf("champs portés : %v", carriedBy(body))
	}
	if len(a.registered)+len(a.controls) != 0 || len(h.auditOf("certificate.acme.account"))+len(h.auditOf("certificate.acme.checks")) != 0 {
		t.Fatal("demandé ou journalisé avant la confirmation")
	}
	// The contact reaches the agent, and the names typed the checks.
	if res, _ := h.postStart(confirmWith(carriedBy(body), "x-essai", demo.Code)); res.StatusCode != http.StatusOK {
		t.Fatalf("confirmé : %d", res.StatusCode)
	}
	if want := (acmeadmin.Registration{Env: "production", Terms: leTerms, Contact: "cert@exemple.test"}); len(a.registered) != 1 || a.registered[0] != want {
		t.Errorf("compte : %+v", a.registered)
	}
	if len(a.controls) != 1 || !slices.Equal(a.controls[0].Names, []string{"webmail.exemple.test"}) {
		t.Errorf("contrôles : %+v", a.controls)
	}
}

// Past the window, the order asks for the password again, and the summary said so.
func TestLetsEncryptStartLate(t *testing.T) {
	h, a := startAtRecap(t)
	h.later(2*confirmWindow + 3*time.Minute)
	_, body := h.get(leRecap)
	if !strings.Contains(body, "La commande demande votre mot de passe.") {
		t.Error("le récapitulatif en retard ne dit pas que le mot de passe sera demandé")
	}
	form := url.Values{"action": {"obtenir"}, "recapitulatif": {leCommand}, "noms": {"webmail.exemple.test"}, "mode": {"automatic"}}
	res, body := h.postOrder(form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || len(a.orders) != 0 {
		t.Fatalf("après la fenêtre : %d, %d commandes", res.StatusCode, len(a.orders))
	}
	if res, _ := h.postOrder(confirmWith(carriedBy(body), "x-essai", demo.Code)); res.StatusCode != http.StatusSeeOther || len(a.orders) != 1 {
		t.Errorf("confirmée : %d, %d commandes", res.StatusCode, len(a.orders))
	}
	// The path itself did not ask twice: one account, one set of checks.
	if len(a.registered) != 1 || len(a.controls) != 1 {
		t.Errorf("%d comptes, %d contrôles", len(a.registered), len(a.controls))
	}
}

// The code of the sign-in is fresh: the path then asks for nothing, and the audit is still written.
func TestLetsEncryptStartFresh(t *testing.T) {
	a := &stubACME{account: acmeadmin.Account{TermsNow: leTerms}, summary: leOrderSummary(), command: leCommand}
	h := leHarness(t, a)
	_, body := h.get(leStart)
	if !strings.Contains(body, "moins de 5 minutes") {
		t.Error("le premier écran ne dit pas que rien ne sera redemandé")
	}
	res, body := h.postStart(startForm())
	if res.StatusCode != http.StatusOK || strings.Contains(body, "Confirmer votre identité") || !strings.Contains(body, `action="`+leOrder+`"`) {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	h.phases("certificate.acme.account")
	h.phases("certificate.acme.checks")
}

// What the first screen refuses, before the agent, the confirmation and the audit.
func TestLetsEncryptStartRefused(t *testing.T) {
	a := &stubACME{account: acmeadmin.Account{TermsNow: leTerms}, summary: leOrderSummary(), command: leCommand}
	h := leHarness(t, a)
	h.later(confirmWindow + time.Minute)
	with := func(k, v string) url.Values {
		c := startForm()
		if v == "" {
			c.Del(k)
		} else {
			c.Set(k, v)
		}
		return c
	}
	for _, tc := range []struct {
		form   url.Values
		status int
		want   string
	}{
		{with("environnement", "testing"), http.StatusBadRequest, "Environnement inconnu"},
		{with("taille", "1024"), http.StatusBadRequest, "Taille de clé"},
		{with("contact", "Certificats <cert@exemple.test>"), http.StatusBadRequest, "une seule adresse, sans nom"},
		{with("noms", "mail.exemple.test é"), http.StatusBadRequest, "Un nom fait au plus"},
		{with("accepte", ""), http.StatusBadRequest, "Cochez la case"},
		{with("conditions", leTerms+"?v=2"), http.StatusConflict, "ont changé depuis leur affichage"},
	} {
		res, body := h.postStart(tc.form)
		if res.StatusCode != tc.status || !strings.Contains(body, tc.want) || strings.Contains(body, "Confirmer votre identité") {
			t.Errorf("%v : %d, %q manque", tc.form, res.StatusCode, tc.want)
		}
	}
	// The terms of the moment are shown again, the box not ticked.
	if _, body := h.postStart(with("accepte", "")); !strings.Contains(body, `name="conditions" value="`+leTerms+`"`) || strings.Contains(body, ` checked>`) {
		t.Error("conditions du moment, case décochée")
	}
	// Terms never seen, nothing ticked: the terms, to read, without a complaint.
	first := startForm()
	first.Del("accepte")
	first.Del("conditions")
	if res, body := h.postStart(first); res.StatusCode != http.StatusOK || strings.Contains(body, `role="alert"`) || !strings.Contains(body, `name="accepte"`) {
		t.Errorf("premières conditions : %d", res.StatusCode)
	}
	// A directory that gives no terms registers nothing.
	a.account = acmeadmin.Account{}
	if res, body := h.postStart(startForm()); res.StatusCode != http.StatusConflict || !strings.Contains(body, "ne donne pas de conditions") {
		t.Errorf("sans conditions : %d", res.StatusCode)
	}
	if len(a.registered)+len(a.controls) != 0 || len(h.auditOf("certificate.acme.account"))+len(h.auditOf("certificate.acme.checks")) != 0 {
		t.Fatal("refusé, et demandé ou journalisé")
	}
}

// An account that exists is not registered again, in the environment chosen in the options.
func TestLetsEncryptStartKnownAccount(t *testing.T) {
	a := &stubACME{account: acmeadmin.Account{Registered: true, TermsNow: leTerms}, summary: leOrderSummary(), command: leCommand}
	h := leHarness(t, a)
	h.later(confirmWindow + time.Minute)
	form := url.Values{"environnement": {"staging"}, "taille": {"4096"}, "noms": {"a.exemple.test\nb.exemple.test"}}
	res, body := h.postStart(form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || strings.Contains(body, "est d&#39;abord enregistré") ||
		!strings.Contains(body, "Obtenir un certificat Let&#39;s Encrypt (essai) pour "+mainServer+", a.exemple.test, b.exemple.test") {
		t.Fatalf("confirmation : %d %s", res.StatusCode, body)
	}
	if res, _ := h.postStart(confirmWith(carriedBy(body), "x-essai", demo.Code)); res.StatusCode != http.StatusOK {
		t.Fatalf("confirmé : %d", res.StatusCode)
	}
	if len(a.registered) != 0 || len(h.auditOf("certificate.acme.account")) != 0 {
		t.Error("un compte enregistré déjà l'est de nouveau")
	}
	if want := (acmeadmin.ControlsRequest{Env: "staging", Names: []string{"a.exemple.test", "b.exemple.test"}, KeyBits: 4096}); len(a.controls) != 1 ||
		!reflect.DeepEqual(a.controls[0], want) {
		t.Errorf("contrôles : %+v", a.controls)
	}
}

// What the agent refuses stays on the first screen, and is journaled; the right and the sign-in are
// the page's.
func TestLetsEncryptStartAgentRefuses(t *testing.T) {
	a := &stubACME{account: acmeadmin.Account{TermsNow: leTerms}, summary: leOrderSummary(), command: leCommand}
	h := leHarness(t, a)
	h.later(confirmWindow + time.Minute)
	a.regErr = &acmeadmin.Error{Status: http.StatusConflict, Reason: acmeadmin.ReasonTerms, Terms: leTerms + "?v=2", Message: "elles ont changé"}
	res, body := h.postStart(confirmWith(startForm(), "x-essai", demo.Code))
	if res.StatusCode != http.StatusConflict || !strings.Contains(body, `name="conditions" value="`+leTerms+`?v=2"`) ||
		!strings.Contains(body, "ont changé depuis leur affichage") || strings.Contains(body, ` checked>`) || len(a.controls) != 0 {
		t.Fatalf("conditions changées : %d %s", res.StatusCode, body)
	}
	if lines := h.auditOf("certificate.acme.account"); len(lines) != 2 || lines[1].Result != "refuse" || lines[1].Code != "acme.terms" {
		t.Errorf("audit : %+v", lines)
	}
	a.regErr = nil
	a.sumErr = &acmeadmin.Error{Status: http.StatusConflict, Reason: acmeadmin.ReasonRoute, Message: "la sonde locale échoue"}
	res, body = h.postStart(confirmWith(startForm(), "x-essai", demo.Code))
	if res.StatusCode != http.StatusConflict || !strings.Contains(body, "La route des défis manque") || strings.Contains(body, `action="`+leOrder+`"`) {
		t.Fatalf("contrôles refusés : %d %s", res.StatusCode, body)
	}
	if lines := h.auditOf("certificate.acme.checks"); len(lines) != 2 || lines[1].Result != "refuse" || lines[1].Code != "acme.route" {
		t.Errorf("audit des contrôles : %+v", lines)
	}
	a.sumErr = &acmeadmin.Error{Status: http.StatusForbidden, Reason: acmeadmin.ReasonRight, Right: "installCertificate"}
	if res, body := h.postStart(confirmWith(startForm(), "x-essai", demo.Code)); res.StatusCode != http.StatusForbidden || !strings.Contains(body, "le droit installCertificate") {
		t.Errorf("droit : %d", res.StatusCode)
	}
	a.sumErr = &acmeadmin.Error{Status: http.StatusUnauthorized, Reason: acmeadmin.ReasonSession}
	if res, _ := h.postStart(confirmWith(startForm(), "x-essai", demo.Code)); res.StatusCode != http.StatusSeeOther {
		t.Errorf("connexion perdue : %d", res.StatusCode)
	}
}

// The proxy in https mode: no path, as the controls are not offered.
func TestLetsEncryptStartProxyHTTPS(t *testing.T) {
	a := &stubACME{account: acmeadmin.Account{TermsNow: leTerms}}
	h := leHarness(t, a)
	h.setProxyMode("https", "https")
	_, body := h.get(leStart)
	if !strings.Contains(body, proxyHTTPS) || strings.Contains(body, `id="obtenir"`) {
		t.Error("écran offert avec le proxy en https")
	}
	if res, _ := h.postStart(startForm()); res.StatusCode != http.StatusBadRequest || len(a.controls) != 0 {
		t.Errorf("parcours avec le proxy en https : %d", res.StatusCode)
	}
}

// The button of the page, while the certificate served is self-signed, and not otherwise.
func TestLetsEncryptObtainButton(t *testing.T) {
	a := &stubACME{}
	h := leHarness(t, a)
	const button = `id="obtenir-lien"`
	// The demo's server serves a certificate of Let's Encrypt on the proxy.
	if _, body := h.get(lePage); strings.Contains(body, button) {
		t.Error("bouton sur un certificat de Let's Encrypt")
	}
	h.spy.mu.Lock()
	h.spy.certs = selfSignedCerts()
	h.spy.mu.Unlock()
	_, body := h.get(lePage)
	card := between(body, `id="obtenir-un-certificat"`, "</div>\n")
	for _, want := range []string{"est auto-signé", "<h2>Obtenir un certificat</h2>", `href="` + leStart + `"`, "Votre mot de passe n&#39;est demandé qu&#39;une fois",
		`class="bouton principal-btn"`} {
		if !strings.Contains(card, want) {
			t.Errorf("carte : manque %q", want)
		}
	}
	// It comes first, before what is in service.
	if strings.Index(body, `id="obtenir-un-certificat"`) > strings.Index(body, `id="en-service"`) {
		t.Error("le bouton n'est pas en haut")
	}
	// The follow of the page does not read the certificates, nor offers the card.
	if _, fol := h.getFollow(lePage); strings.Contains(fol, button) {
		t.Error("bouton dans le suivi")
	}
	// A commercial certificate on the proxy, the LDAP still its own: what browsers see counts.
	certs := selfSignedCerts()
	certs[2].Subject, certs[2].Issuer = "CN = "+mainServer, "CN = Autorité commerciale"
	h.spy.mu.Lock()
	h.spy.certs = certs
	h.spy.mu.Unlock()
	if _, body := h.get(lePage); strings.Contains(body, button) {
		t.Error("bouton sur un certificat commercial servi par le proxy")
	}
	// Subject and issuer alike, a certificate that signs itself.
	certs = selfSignedCerts()
	for i := range certs {
		certs[i].Subject, certs[i].Issuer = "CN = "+mainServer, "CN="+mainServer
	}
	h.spy.mu.Lock()
	h.spy.certs = certs
	h.spy.mu.Unlock()
	if _, body := h.get(lePage); !strings.Contains(body, button) {
		t.Error("pas de bouton sur un certificat qui se signe lui-même")
	}
	// The proxy in https mode: nothing can be ordered, no button.
	h.setProxyMode("https", "https")
	if _, body := h.get(lePage); strings.Contains(body, button) {
		t.Error("bouton avec le proxy en https")
	}
	// A reading that fails claims nothing, and keeps a plain link to the path.
	h.setProxyMode("redirect", "redirect")
	h.spy.mu.Lock()
	h.spy.certsErr = http.ErrAbortHandler
	h.spy.mu.Unlock()
	if _, body := h.get(lePage); strings.Contains(body, `id="obtenir-un-certificat"`) || !strings.Contains(body, button) {
		t.Error("sans lecture des certificats : la carte, ou pas de lien")
	}
}

// selfSignedServed, as the page reads it.
func TestSelfSignedServed(t *testing.T) {
	own := admin.Certificate{Service: "proxy", Subject: "CN = a", Issuer: "CN = a"}
	zimbra := admin.Certificate{Service: "proxy", Subject: "OU = Zimbra Collaboration Server, CN = a", Issuer: "O = CA, OU = Zimbra Collaboration Server, CN = a"}
	le := admin.Certificate{Service: "proxy", Subject: "CN = a", Issuer: "C = US, O = Let's Encrypt, CN = R13"}
	ldap := func(c admin.Certificate) admin.Certificate { c.Service = "ldap"; return c }
	for name, tc := range map[string]struct {
		certs []admin.Certificate
		want  bool
	}{
		"rien":                               {nil, false},
		"le sien":                            {[]admin.Certificate{own}, true},
		"l'autorité de Zimbra":               {[]admin.Certificate{zimbra}, true},
		"Let's Encrypt":                      {[]admin.Certificate{le}, false},
		"proxy de Let's Encrypt, LDAP à lui": {[]admin.Certificate{le, ldap(zimbra)}, false},
		"proxy à lui, LDAP autre":            {[]admin.Certificate{zimbra, ldap(le)}, true},
		"sans proxy, tous à lui":             {[]admin.Certificate{ldap(zimbra), ldap(own)}, true},
		"sans proxy, un autre":               {[]admin.Certificate{ldap(zimbra), ldap(le)}, false},
		"espaces et casse":                   {[]admin.Certificate{{Service: "proxy", Subject: "cn=A", Issuer: "CN  =  a"}}, true},
		"sujet vide":                         {[]admin.Certificate{{Service: "proxy"}}, false},
	} {
		if got := selfSignedServed(tc.certs); got != tc.want {
			t.Errorf("%s : %v, attendu %v", name, got, tc.want)
		}
	}
}

// The domains page, which the console opens on, says discreetly that the certificate is self-signed,
// with the link; it reads it once in a while, and only with the agent.
func TestSelfSignedNoticeOnHome(t *testing.T) {
	const notice = `id="certificat-autosigne"`
	h := newHarness(t).inFrench()
	h.server.HostedOn(mainServer)
	h.signIn("admin@exemple.test")
	h.spy.mu.Lock()
	h.spy.certs = selfSignedCerts()
	h.spy.mu.Unlock()
	// Without the agent, no link to offer.
	if _, body := h.get("/ngadmin/domaines"); strings.Contains(body, notice) || h.certReads() != 0 {
		t.Error("signalement sans l'agent")
	}
	h.server.UseACME(&stubACME{})
	reads := h.certReads()
	res, body := h.get("/ngadmin/domaines")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	line := between(body, notice, "</p>")
	for _, want := range []string{"Le certificat que " + mainServer + " présente est auto-signé", `href="` + lePage + `"`, "Obtenir un certificat"} {
		if !strings.Contains(line, want) {
			t.Errorf("signalement : manque %q dans %q", want, line)
		}
	}
	if !strings.Contains(body, `<p class="aide" `+notice+`>`) {
		t.Error("signalement non discret")
	}
	// Kept for a few minutes: one reading for several visits.
	h.get("/ngadmin/domaines")
	if n := h.certReads() - reads; n != 1 {
		t.Errorf("%d lectures des certificats pour deux visites", n)
	}
	// Read again later; a certificate that is no longer self-signed ends the notice.
	h.spy.mu.Lock()
	h.spy.certs = nil
	h.spy.mu.Unlock()
	h.later(selfSignedTTL + time.Minute)
	if _, body := h.get("/ngadmin/domaines"); strings.Contains(body, notice) {
		t.Error("signalement d'un certificat de Let's Encrypt")
	}
	// A reading that fails says nothing.
	h.spy.mu.Lock()
	h.spy.certs, h.spy.certsErr = selfSignedCerts(), http.ErrAbortHandler
	h.spy.mu.Unlock()
	h.later(2 * selfSignedTTL)
	if res, body := h.get("/ngadmin/domaines"); res.StatusCode != http.StatusOK || strings.Contains(body, notice) {
		t.Errorf("lecture en échec : %d", res.StatusCode)
	}
	// The agent not running: nothing to offer.
	h2 := newHarness(t).inFrench()
	h2.server.HostedOn(mainServer)
	h2.server.UseACME(&stubACME{absent: true})
	h2.signIn("admin@exemple.test")
	h2.spy.mu.Lock()
	h2.spy.certs = selfSignedCerts()
	h2.spy.mu.Unlock()
	if _, body := h2.get("/ngadmin/domaines"); strings.Contains(body, notice) {
		t.Error("signalement avec l'agent absent")
	}
}

// The end of an order that went well: what serves the certificate now, what will at the restart, and
// the buttons that restart or reload at once. Not for a dry run, a failure, or another action.
func TestLetsEncryptOrderDoneCard(t *testing.T) {
	now := time.Now()
	op := func(action, result string) *acmeadmin.Operation {
		return &acmeadmin.Operation{Command: leCommand, Action: action, Env: "production", Names: []string{mainServer},
			Started: now.Add(-time.Minute), Ended: now.Add(-10 * time.Second), Result: result, Step: "deploiement",
			Ports: []acmeadmin.Checked{{Port: 443, OK: true}, {Port: 25, OK: true}, {Port: 993, Skipped: true}, {Port: 7071, Error: "refusé"}}}
	}
	a := &stubACME{state: acmeadmin.State{Window: acmeadmin.Window{Hour: 3, Hours: 1}, Operation: op(acmeadmin.ActionObtain, "ok"),
		Restart: &acmeadmin.Restart{Since: now.Add(-time.Minute), Expires: now.Add(30 * 24 * time.Hour)}}}
	h := leHarness(t, a)
	_, body := h.get(lePage)
	card := between(body, `id="commande-finie"`, `id="en-service"`)
	for _, want := range []string{"<h2>Certificat obtenu</h2>", "Vérifié, il présente le nouveau certificat sur les ports : 443, 25.", "Ne le présentent pas", "7071 (refusé)",
		"LDAP et mailboxd présentent encore l&#39;ancien certificat", "chaque jour de 03:00 à 04:00",
		`action="` + lePage + `/redemarrer"`, `id="fin-redemarrer"`, `action="` + lePage + `/recharger"`, `id="fin-recharger"`,
		`class="principal-btn">Redémarrer maintenant</button>`} {
		if !strings.Contains(card, want) {
			t.Errorf("carte : manque %q", want)
		}
	}
	if strings.Contains(card, "993") || strings.Contains(card, "Le proxy et le MTA :") {
		t.Error("un port écarté cité, ou une affirmation sans les ports")
	}
	// No port seen serving it: the card does not say it is served.
	none := op(acmeadmin.ActionObtain, "ok")
	none.Ports = nil
	a.state.Operation = none
	_, body = h.get(lePage)
	if c := between(body, `id="commande-finie"`, `id="en-service"`); !strings.Contains(c, "Aucun port n&#39;a été vu présenter le nouveau certificat.") {
		t.Error("carte sans port vérifié : affirme un service")
	}
	// The certificate in place, a port still on the old one: the failure, the ports, the reload redone.
	bad := op(acmeadmin.ActionObtain, "erreur")
	bad.Reason, bad.Cert = acmeadmin.ReasonCheck, "ab12"
	bad.Ports = []acmeadmin.Checked{{Port: 443, OK: true}, {Port: 25, Error: "ancien certificat"}}
	a.state.Operation = bad
	_, body = h.get(lePage)
	c := between(body, `id="commande-finie"`, `id="en-service"`)
	for _, want := range []string{"<h2>Certificat en place, pas présenté partout</h2>", "25 (ancien certificat)", "n&#39;est pas allé au bout",
		`id="fin-recharger"`, `class="principal-btn">Recharger le proxy et le MTA</button>`} {
		if !strings.Contains(c, want) {
			t.Errorf("carte du certificat non servi : manque %q", want)
		}
	}
	a.state.Operation = op(acmeadmin.ActionObtain, "ok")
	// It is part of the follow of the page: it shows when the operation ends.
	if _, fol := h.getFollow(lePage); !strings.Contains(fol, `id="commande-finie"`) {
		t.Error("carte absente du suivi")
	}
	// A renewal says so; without a restart waiting, no button to restart.
	a.state.Operation, a.state.Restart = op(acmeadmin.ActionRenew, "ok"), nil
	_, body = h.get(lePage)
	if !strings.Contains(body, "<h2>Certificat renouvelé</h2>") || !strings.Contains(body, "Aucun redémarrage n&#39;est en attente.") ||
		strings.Contains(body, `id="fin-redemarrer"`) || !strings.Contains(body, `id="fin-recharger"`) {
		t.Error("renouvellement sans redémarrage en attente")
	}
	for name, o := range map[string]*acmeadmin.Operation{
		"essai": op(acmeadmin.ActionTry, "ok"), "échec": op(acmeadmin.ActionObtain, "erreur"), "redémarrage": op(acmeadmin.ActionRestart, "ok"),
		"en cours": {Command: leCommand, Action: acmeadmin.ActionObtain, Started: now, Step: "defi"},
	} {
		a.state.Operation = o
		if _, body := h.get(lePage); strings.Contains(body, `id="commande-finie"`) {
			t.Errorf("carte de fin pour %s", name)
		}
	}
	a.state.Operation = nil
	if _, body := h.get(lePage); strings.Contains(body, `id="commande-finie"`) {
		t.Error("carte de fin sans opération")
	}
}

// The restart and the reload of the card are the gestures of the page: the same routes, the same
// confirmation and audit.
func TestLetsEncryptOrderDoneButtons(t *testing.T) {
	a := &stubACME{command: leCommand, state: acmeadmin.State{Window: acmeadmin.Window{Hour: 3, Hours: 1}}}
	h := leHarness(t, a)
	for path, action := range map[string]string{"/redemarrer": acmeadmin.ActionRestart, "/recharger": acmeadmin.ActionReload} {
		res, _ := h.post(lePage+path, url.Values{"csrf": {h.csrf(lePage)}})
		if res.StatusCode != http.StatusSeeOther || !slices.ContainsFunc(a.puts, func(p stubPut) bool { return p.Action == action }) {
			t.Errorf("%s : %d, %+v", path, res.StatusCode, a.puts)
		}
		h.phases(action)
	}
}

// The options of the page: the window and the checks' settings are folded, and open when a refusal
// concerns them.
func TestLetsEncryptPageOptions(t *testing.T) {
	a := &stubACME{}
	h := leHarness(t, a)
	_, body := h.get(lePage)
	for _, id := range []string{"controles", "fenetre"} {
		_, inner := formOf(body, id)
		if d := between(inner, "<details", "</details>"); !strings.Contains(d, ">Options</summary>") || strings.Contains(between(d, "<details", ">"), " open") {
			t.Errorf("%s : options absentes ou ouvertes : %q", id, d)
		}
	}
	_, inner := formOf(body, "controles")
	if d := between(inner, "<details", "</details>"); !strings.Contains(d, `name="environnement"`) || !strings.Contains(d, `name="taille"`) || !strings.Contains(d, `name="noms"`) {
		t.Error("les réglages des contrôles ne sont pas dans les options")
	}
	if strings.Contains(between(inner, "</details>", "</form>"), `name="environnement"`) || !strings.Contains(inner, `class="principal-btn">Contrôler</button>`) {
		t.Error("bouton hors du formulaire, ou réglages hors des options")
	}
	if _, inner := formOf(body, "fenetre"); !strings.Contains(between(inner, "<details", "</details>"), `name="heure"`) {
		t.Error("fenêtre hors des options")
	}
	// A refusal of the window opens its options; names typed and a test environment open the checks'.
	if _, body := h.post(lePage+"/fenetre", url.Values{"csrf": {h.csrf(lePage)}, "heure": {"25"}, "duree": {"1"}}); !strings.Contains(between(body, `id="fenetre"`, "</form>"), "<details open>") {
		t.Error("options de la fenêtre fermées devant un refus")
	}
	res, body := h.post(leControls, url.Values{"csrf": {h.csrf(lePage)}, "environnement": {"staging"}, "taille": {"1024"}, "noms": {"a.exemple.test"}})
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(between(body, `id="controles"`, "</form>"), "<details open>") {
		t.Errorf("options des contrôles fermées : %d", res.StatusCode)
	}
}
