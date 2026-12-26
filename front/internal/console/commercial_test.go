// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/admin/demo"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// --- A small authority for the tests ---

type testCert struct {
	cert *x509.Certificate
	key  crypto.Signer
}

func (c testCert) pem() string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.cert.Raw}))
}

var serialSeq struct {
	sync.Mutex
	n int64
}

func newKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// issue signs tmpl for pub with parent (itself when parent is nil).
func issue(t *testing.T, tmpl *x509.Certificate, pub crypto.PublicKey, key crypto.Signer, parent *testCert) testCert {
	t.Helper()
	serialSeq.Lock()
	serialSeq.n++
	tmpl.SerialNumber = big.NewInt(serialSeq.n)
	serialSeq.Unlock()
	signer, issuer := key, tmpl
	if parent != nil {
		signer, issuer = parent.key, parent.cert
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, issuer, pub, signer)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return testCert{cert: c, key: key}
}

func authority(t *testing.T, cn string, parent *testCert) testCert {
	k := newKey(t)
	now := time.Now()
	return issue(t, &x509.Certificate{Subject: pkix.Name{CommonName: cn}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(3650 * 24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}, &k.PublicKey, k, parent)
}

type testPKI struct {
	root, inter testCert
	csrKey      *ecdsa.PrivateKey
	csrPEM      string
}

func newPKI(t *testing.T) *testPKI {
	root := authority(t, "Racine d'essai", nil)
	inter := authority(t, "Intermédiaire d'essai", &root)
	k := newKey(t)
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "mail.essai.test"},
		DNSNames: []string{"mail.essai.test"}}, k)
	if err != nil {
		t.Fatal(err)
	}
	return &testPKI{root: root, inter: inter, csrKey: k, csrPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))}
}

// leaf signs the request's key for names, valid from-to, with these extended usages.
func (p *testPKI) leaf(t *testing.T, names []string, from, to time.Time, eku ...x509.ExtKeyUsage) testCert {
	if eku == nil {
		eku = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	}
	return issue(t, &x509.Certificate{Subject: pkix.Name{CommonName: names[0]}, DNSNames: names, NotBefore: from, NotAfter: to,
		ExtKeyUsage: eku, KeyUsage: x509.KeyUsageDigitalSignature}, &p.csrKey.PublicKey, nil, &p.inter)
}

func (p *testPKI) good(t *testing.T) testCert {
	return p.goodAt(t, time.Now())
}

// goodAt: a good certificate for 90 calendar days from now, in the console's zone.
func (p *testPKI) goodAt(t *testing.T, now time.Time) testCert {
	return p.leaf(t, []string{"mail.essai.test", "webmail.essai.test"}, now.Add(-time.Hour), now.In(time.Local).AddDate(0, 0, 90))
}

const privateKeyBlock = "-----BEGIN PRIVATE KEY-----\nMIGHAgEAMBMGByqGSM49AgEGCCqGSM49AwEHBG0wawIBAQQg\n-----END PRIVATE KEY-----\n"

func TestCheckChain(t *testing.T) {
	p := newPKI(t)
	now := time.Now()
	leaf := p.good(t)
	// Any order: the chain is made from the signatures.
	chk, err := checkChain(p.root.pem()+"\n"+leaf.pem()+p.inter.pem(), p.csrPEM, "mail.essai.test", now)
	if err != nil {
		t.Fatal(err)
	}
	if chk.Chain.Cert != leaf.pem() || !slices.Equal(chk.Chain.Intermediates, []string{p.inter.pem()}) || chk.Chain.Root != p.root.pem() ||
		chk.Leaf.SHA256 != fingerprint(leaf.cert.Raw) || chk.Root.Subject != "CN=Racine d'essai" || chk.Days != 90 ||
		!slices.Equal(chk.Leaf.Names, []string{"mail.essai.test", "webmail.essai.test"}) {
		t.Errorf("chaîne = %+v", chk)
	}
	if _, err := checkChain(leaf.pem()+p.inter.pem()+p.root.pem(), p.csrPEM, "MAIL.essai.test", now); err != nil {
		t.Errorf("nom du serveur en capitales : %v", err)
	}

	other := newPKI(t)
	selfKey := newKey(t)
	self := issue(t, &x509.Certificate{Subject: pkix.Name{CommonName: "mail.essai.test"}, DNSNames: []string{"mail.essai.test"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour)}, &selfKey.PublicKey, selfKey, nil)
	notCA := issue(t, &x509.Certificate{Subject: pkix.Name{CommonName: "Intermédiaire d'essai"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		BasicConstraintsValid: true}, &p.inter.key.(*ecdsa.PrivateKey).PublicKey, nil, &p.root)
	csrBlock := strings.ReplaceAll(strings.ReplaceAll(p.csrPEM, "BEGIN CERTIFICATE REQUEST", "BEGIN X509 CRL"), "END CERTIFICATE REQUEST", "END X509 CRL")
	withHeader := strings.Replace(leaf.pem(), "-----BEGIN CERTIFICATE-----\n", "-----BEGIN CERTIFICATE-----\nProc-Type: 4,ENCRYPTED\n\n", 1)
	var many strings.Builder
	for range maxChainCerts + 1 {
		many.WriteString(authority(t, "Autre", nil).pem())
	}
	chain := p.inter.pem() + p.root.pem()
	for _, c := range []struct {
		name, text, server, want string
		is                       error
	}{
		{"clé privée seule", privateKeyBlock, "mail.essai.test", "", errPrivateKey},
		{"clé privée au milieu", leaf.pem() + privateKeyBlock + chain, "mail.essai.test", "", errPrivateKey},
		{"clé RSA", leaf.pem() + "-----BEGIN RSA PRIVATE KEY-----\nAAAA\n-----END RSA PRIVATE KEY-----\n" + chain, "mail.essai.test", "", errPrivateKey},
		{"trop long", leaf.pem() + chain + strings.Repeat("\n", maxChainPEM), "mail.essai.test", "", errTooLong},
		{"texte autour", "subject=CN = mail.essai.test\n" + leaf.pem() + chain, "mail.essai.test", "hors d'un bloc PEM", nil},
		{"autre bloc", leaf.pem() + csrBlock + chain, "mail.essai.test", "« X509 CRL » : seuls des blocs CERTIFICATE", nil},
		{"en-têtes", withHeader + chain, "mail.essai.test", "porte des en-têtes", nil},
		{"bloc tronqué", leaf.pem()[:200], "mail.essai.test", "incomplet ou illisible", nil},
		{"rien", "  \n", "mail.essai.test", "Aucun certificat collé", nil},
		{"deux fois", leaf.pem() + leaf.pem() + chain, "mail.essai.test", "collé deux fois", nil},
		{"trop de certificats", many.String(), "mail.essai.test", "Plus de 8 certificats", nil},
		{"racine manquante", leaf.pem() + p.inter.pem(), "mail.essai.test", "La chaîne s'arrête à « CN=Intermédiaire d'essai », émis par « CN=Racine d'essai »", nil},
		{"intermédiaire manquant", leaf.pem() + p.root.pem(), "mail.essai.test", "émis par « CN=Intermédiaire d'essai », qui n'a pas été collé", nil},
		{"certificat en trop", leaf.pem() + chain + other.root.pem(), "mail.essai.test", "« CN=Racine d'essai » ne fait pas partie", nil},
		{"autre clé", other.good(t).pem() + other.inter.pem() + other.root.pem(), "mail.essai.test", "n'a la clé de la demande", nil},
		{"autre nom", leaf.pem() + chain, "autre.essai.test", "ne nomme pas autre.essai.test", nil},
		{"expiré", p.leaf(t, []string{"mail.essai.test"}, now.Add(-48*time.Hour), now.Add(-time.Hour)).pem() + chain, "mail.essai.test", "a expiré le", nil},
		{"pas encore", p.leaf(t, []string{"mail.essai.test"}, now.Add(time.Hour), now.Add(48*time.Hour)).pem() + chain, "mail.essai.test", "pas encore valable", nil},
		{"pas pour un serveur", p.leaf(t, []string{"mail.essai.test"}, now.Add(-time.Hour), now.Add(time.Hour), x509.ExtKeyUsageClientAuth).pem() + chain,
			"mail.essai.test", "serverAuth", nil},
		{"intermédiaire sans autorité", leaf.pem() + notCA.pem() + p.root.pem(), "mail.essai.test", "sans être une autorité", nil},
		// Same names, another authority: the subjects match, the signature does not.
		{"mauvaise signature", leaf.pem() + other.inter.pem() + other.root.pem(), "mail.essai.test", "ne se vérifie pas", nil},
	} {
		_, err := checkChain(c.text, p.csrPEM, c.server, now)
		switch {
		case err == nil:
			t.Errorf("%s : accepté", c.name)
		case c.is != nil && !errors.Is(err, c.is):
			t.Errorf("%s : %v", c.name, err)
		case c.want != "" && !strings.Contains(i18n.In(french, err), c.want):
			t.Errorf("%s : %v", c.name, err)
		}
	}
	// A self-signed certificate for the request's key: refused as such.
	selfForKey := issue(t, &x509.Certificate{Subject: pkix.Name{CommonName: "mail.essai.test"}, DNSNames: []string{"mail.essai.test"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour)}, &p.csrKey.PublicKey, p.csrKey, nil)
	if _, err := checkChain(selfForKey.pem(), p.csrPEM, "mail.essai.test", now); err == nil || !strings.Contains(i18n.In(french, err), "auto-signé") {
		t.Errorf("auto-signé : %v", err)
	}
	if _, err := checkChain(self.pem(), p.csrPEM, "mail.essai.test", now); err == nil {
		t.Error("auto-signé d'une autre clé : accepté")
	}
}

func TestCSRInputCheck(t *testing.T) {
	ok := csrInput{CN: "Mail.Essai.Test", O: "Exemple SA", OU: "Informatique", L: "Lyon", ST: "Rhone", C: "fr",
		Names: "webmail.essai.test\nmail.essai.test, webmail.essai.test", KeySize: "3072", Digest: "sha384"}
	req, err := ok.check("mail.essai.test")
	if err != nil {
		t.Fatal(err)
	}
	if req.CN != "mail.essai.test" || req.C != "FR" || req.KeySize != 3072 || req.Digest != "sha384" ||
		!slices.Equal(req.Names, []string{"mail.essai.test", "webmail.essai.test"}) || req.O != "Exemple SA" {
		t.Errorf("demande = %+v", req)
	}
	for name, mod := range map[string]func(*csrInput){
		"nom commun pas un nom DNS":  func(c *csrInput) { c.CN = "mail essai" },
		"guillemet":                  func(c *csrInput) { c.O = `Exemple "SA"` },
		"apostrophe":                 func(c *csrInput) { c.L = "L'Isle" },
		"parenthèses":                func(c *csrInput) { c.OU = "Service (Lyon)" },
		"barre oblique":              func(c *csrInput) { c.ST = "a/b" },
		"accent":                     func(c *csrInput) { c.ST = "Rhône" },
		"trop long":                  func(c *csrInput) { c.O = strings.Repeat("a", 65) },
		"pays à chiffre":             func(c *csrInput) { c.C = "F1" },
		"pays trop long":             func(c *csrInput) { c.C = "FRA" },
		"joker":                      func(c *csrInput) { c.Names = "*.essai.test" },
		"adresse IP":                 func(c *csrInput) { c.Names = "192.0.2.1" },
		"sans le serveur":            func(c *csrInput) { c.CN, c.Names = "webmail.essai.test", "webmail.essai.test" },
		"clé de 1024":                func(c *csrInput) { c.KeySize = "1024" },
		"md5":                        func(c *csrInput) { c.Digest = "md5" },
		"trop de noms":               func(c *csrInput) { c.Names = strings.Repeat("a.essai.test\n", 1) + manyNames(maxCSRNames) },
		"nom avec un souligné":       func(c *csrInput) { c.Names = "mail_1.essai.test" },
		"nom commun avec une espace": func(c *csrInput) { c.CN = "mail.essai.test x" },
	} {
		in := ok
		mod(&in)
		if _, err := in.check("mail.essai.test"); err == nil {
			t.Errorf("%s : accepté", name)
		}
	}
}

func manyNames(n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString("n" + string(rune('a'+i%26)) + string(rune('a'+i/26)) + ".essai.test\n")
	}
	return b.String()
}

// --- Through the console, against the demo ---

func (h *harness) demoDir() *demo.Directory { return h.spy.Directory.(*demo.Directory) }

func (h *harness) deployCalls() int {
	h.spy.mu.Lock()
	defer h.spy.mu.Unlock()
	return h.spy.deployCalls
}

func TestCommercialOnOwnServerOnly(t *testing.T) {
	h := newHarness(t).inFrench()
	h.signIn("admin@exemple.test")
	_, body := h.get("/ngadmin/certificats")
	if strings.Contains(body, "/commercial") {
		t.Error("lien sans savoir quel serveur est le sien")
	}
	h.server.HostedOn(mainServer)
	_, body = h.get("/ngadmin/certificats")
	if !strings.Contains(body, "/ngadmin/certificats/"+mainServer+"/commercial") || strings.Contains(body, archiveServer+"/commercial") {
		t.Errorf("lien : %s", body)
	}
	if res, body := h.get("/ngadmin/certificats/" + archiveServer + "/commercial"); res.StatusCode != http.StatusConflict ||
		!strings.Contains(body, "ne déploie un certificat que sur "+mainServer+" : Zimbra") {
		t.Errorf("autre serveur : %d", res.StatusCode)
	}
	if res, _ := h.get("/ngadmin/certificats/" + mainServer + "/commercial"); res.StatusCode != http.StatusOK {
		t.Errorf("son serveur : %d", res.StatusCode)
	}
}

func TestCommercialRequestThenDeploy(t *testing.T) {
	h := newHarness(t).inFrench()
	h.server.HostedOn(mainServer)
	h.signIn("admin@exemple.test")
	page := "/ngadmin/certificats/" + mainServer + "/commercial"
	_, body := h.get(page)
	if !strings.Contains(body, "Aucune demande en cours") || strings.Contains(body, `name="pem"`) {
		t.Fatal("sans demande, rien à déployer")
	}
	// Without the agent, the words of the console before it.
	if !strings.Contains(body, "La clé ne quitte jamais le serveur, et la console ne redémarre rien.</p>") || strings.Contains(body, "/letsencrypt") {
		t.Error("sans agent : le texte de la page")
	}
	// The request: refused characters first, then the summary, then the confirmation.
	h.later(confirmWindow + time.Minute)
	form := url.Values{"cn": {mainServer}, "noms": {mainServer + "\nwebmail.exemple.test"}, "o": {"Exemple"}, "c": {"FR"},
		"taille": {"2048"}, "digest": {"sha256"}}
	post := func(path string, f url.Values) (*http.Response, string) {
		f.Set("csrf", h.csrf(page))
		return h.post(path, f)
	}
	bad := url.Values{}
	for k, v := range form {
		bad[k] = slices.Clone(v)
	}
	bad.Set("o", `Exemple "SA"`)
	if res, body := post("/ngadmin/certificats/"+mainServer+"/demande", bad); res.StatusCode != http.StatusBadRequest ||
		!strings.Contains(body, "lettres sans accent") {
		t.Fatalf("caractères refusés : %d", res.StatusCode)
	}
	res, body := post("/ngadmin/certificats/"+mainServer+"/demande", form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Vérifier la demande") || !strings.Contains(body, "webmail.exemple.test") {
		t.Fatalf("récapitulatif : %d", res.StatusCode)
	}
	sure := url.Values{}
	for k, v := range form {
		sure[k] = slices.Clone(v)
	}
	sure.Set("certain", "1")
	res, body = post("/ngadmin/certificats/"+mainServer+"/demande", sure)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || !strings.Contains(body, "une nouvelle clé y remplace") {
		t.Fatalf("confirmation : %d", res.StatusCode)
	}
	if res, _ = post("/ngadmin/certificats/"+mainServer+"/demande", confirmWith(sure, "x-essai", "123456")); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("demande : %d", res.StatusCode)
	}
	lines := h.auditLines()
	if !strings.Contains(lines, `"action":"certificate.csr","soap":["GenCSR"]`) || !strings.Contains(lines, `"noms":["`+mainServer+`","webmail.exemple.test"]`) ||
		!strings.Contains(lines, `"cle_publique_sha256":"`) || !strings.Contains(lines, `"o":"Exemple"`) || strings.Contains(lines, `"ou":""`) {
		t.Errorf("journal : %s", lines)
	}
	_, body = h.get(page)
	if !strings.Contains(body, "BEGIN CERTIFICATE REQUEST") || !strings.Contains(body, "RSA 2048 bits") || !strings.Contains(body, `name="pem"`) {
		t.Fatal("la demande n'est pas montrée")
	}
	if res, body := h.get("/ngadmin/certificats/" + mainServer + "/demande.csr"); res.StatusCode != http.StatusOK ||
		res.Header.Get("Content-Type") != "application/pkcs10" || !strings.HasPrefix(body, "-----BEGIN CERTIFICATE REQUEST-----") {
		t.Errorf("téléchargement : %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}

	// The chain the demo's authority signs for that request.
	chain, err := h.demoDir().DemoChain(admin.WithToken(context.Background(), h.demoToken()), demoServerID(t, h))
	if err != nil || strings.Count(chain, "BEGIN CERTIFICATE") != 3 {
		t.Fatalf("chaîne de la démo : %v", err)
	}
	deploy := "/ngadmin/certificats/" + mainServer + "/deployer"
	calls := h.deployCalls()

	// A private key is refused, and not shown again.
	res, body = post(deploy, url.Values{"pem": {chain + privateKeyBlock}})
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "Une clé privée a été collée") || strings.Contains(body, "MIGHAgEAMBMG") ||
		h.deployCalls() != calls {
		t.Fatalf("clé privée : %d", res.StatusCode)
	}
	// Sent as a file: refused.
	if res := h.multipart(deploy, page, chain); res.StatusCode != http.StatusUnsupportedMediaType || h.deployCalls() != calls {
		t.Fatalf("envoi de fichier : %d", res.StatusCode)
	}
	// Without the root: said, the chain shown again.
	firstTwo := chain[:strings.LastIndex(chain, "-----BEGIN CERTIFICATE-----")]
	res, body = post(deploy, url.Values{"pem": {firstTwo}})
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "Racine de démonstration") || !strings.Contains(body, "BEGIN CERTIFICATE") {
		t.Fatalf("racine manquante : %d", res.StatusCode)
	}
	res, body = post(deploy, url.Values{"pem": {chain}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Vérifier le certificat") || !strings.Contains(body, "Intermédiaire de démonstration") ||
		!strings.Contains(body, "Il prend le certificat au redémarrage de ses services (zmcontrol restart, sur "+mainServer+") : la console ne redémarre rien.") ||
		h.deployCalls() != calls {
		t.Fatalf("récapitulatif : %d", res.StatusCode)
	}
	h.later(2*confirmWindow + time.Minute)
	res, body = post(deploy, url.Values{"pem": {chain}, "certain": {"1"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || !strings.Contains(body, "SHA-256") || h.deployCalls() != calls {
		t.Fatalf("confirmation : %d", res.StatusCode)
	}
	if res, _ = post(deploy, confirmWith(url.Values{"pem": {chain}, "certain": {"1"}}, "x-essai", "000000")); res.StatusCode != http.StatusUnauthorized ||
		h.deployCalls() != calls {
		t.Fatalf("mauvais code : %d", res.StatusCode)
	}
	res, _ = post(deploy, confirmWith(url.Values{"pem": {chain}, "certain": {"1"}}, "x-essai", "123456"))
	if res.StatusCode != http.StatusSeeOther || h.deployCalls() != calls+1 || res.Header.Get("Location") != "/ngadmin/certificats" {
		t.Fatalf("déployé : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	lines = h.auditLines()
	if !strings.Contains(lines, `"action":"certificate.deploy","soap":["upload","InstallCert"]`) || !strings.Contains(lines, `"empreinte_sha256":"`) ||
		!strings.Contains(lines, `"chaine_sha256":["`) {
		t.Errorf("journal : %s", lines)
	}
	// The result waits in the session until a page shows it: when the proxy restarts and cuts the
	// page that follows the deploy, the next page the administrator opens still says it.
	_, body = h.get("/ngadmin/domaines")
	if !strings.Contains(body, "Certificat déployé sur "+mainServer+". Zimbra le prend au redémarrage de ses services : zmcontrol restart, en zimbra, sur "+
		mainServer+". La console ne redémarre rien.") {
		t.Errorf("le résultat n'attend pas la page suivante : %s", body)
	}
	_, body = h.get("/ngadmin/certificats")
	if !strings.Contains(body, "O=Démo Fluid-NG") && !strings.Contains(body, "Intermédiaire de démonstration") {
		t.Errorf("certificats après le déploiement : %s", body)
	}
	if strings.Contains(body, "Certificat déployé sur") {
		t.Errorf("résultat montré deux fois")
	}
}

// With the agent, the page, the summary and the result point to the page of the agent, which
// reloads the proxy and the MTA and restarts LDAP and mailboxd; nothing says zmcontrol.
func TestCommercialWithAgent(t *testing.T) {
	h := newHarness(t).inFrench()
	h.server.HostedOn(mainServer)
	a := &stubACME{absent: true}
	h.server.UseACME(a)
	h.signIn("admin@exemple.test")
	page := "/ngadmin/certificats/" + mainServer + "/commercial"
	post := func(path string, f url.Values) (*http.Response, string) {
		f.Set("csrf", h.csrf(page))
		return h.post(path, f)
	}
	// The agent named, but its socket not there: the words without the agent.
	_, body := h.get(page)
	if !strings.Contains(body, "et la console ne redémarre rien.</p>") || strings.Contains(body, "/letsencrypt\"") {
		t.Error("agent absent : le texte de la page")
	}
	a.absent = false
	_, body = h.get(page)
	if !strings.Contains(body, "La clé ne quitte jamais le serveur ; le rechargement et le redémarrage qui le mettent en service sont offerts "+
		`par la page <a href="`+lePage+`">Let&#39;s Encrypt</a>.</p>`) || strings.Contains(body, "ne redémarre rien") {
		t.Errorf("la page : %s", body)
	}
	if res, _ := post("/ngadmin/certificats/"+mainServer+"/demande", url.Values{"cn": {mainServer}, "noms": {mainServer}, "taille": {"2048"},
		"digest": {"sha256"}, "certain": {"1"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("demande : %d", res.StatusCode)
	}
	chain, err := h.demoDir().DemoChain(admin.WithToken(context.Background(), h.demoToken()), demoServerID(t, h))
	if err != nil {
		t.Fatal(err)
	}
	deploy := "/ngadmin/certificats/" + mainServer + "/deployer"
	res, body := post(deploy, url.Values{"pem": {chain}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Le proxy et le MTA prennent le certificat à leur rechargement, LDAP et "+
		"mailboxd à leur redémarrage : la page Let&#39;s Encrypt offre les deux, après le déploiement.") || strings.Contains(body, "zmcontrol") {
		t.Fatalf("récapitulatif : %d", res.StatusCode)
	}
	res, _ = post(deploy, url.Values{"pem": {chain}, "certain": {"1"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != lePage {
		t.Fatalf("déployé : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if _, body := h.get(lePage); !strings.Contains(body, "Certificat déployé sur "+mainServer+". Le proxy et le MTA le prennent à leur "+
		"rechargement, LDAP et mailboxd à leur redémarrage : la page Let&#39;s Encrypt offre les deux.") || strings.Contains(body, "zmcontrol") {
		t.Errorf("le résultat : %s", body)
	}
}

// demoToken signs in to the demo directory directly, for calls the console does not make.
func (h *harness) demoToken() string {
	h.t.Helper()
	ctx := context.Background()
	_, err := h.demoDir().Login(ctx, "admin@exemple.test", "x-essai")
	var second *admin.SecondFactor
	if !errors.As(err, &second) {
		h.t.Fatal(err)
	}
	tok, err := h.demoDir().LoginCode(ctx, "admin@exemple.test", second.Token, demo.Code)
	if err != nil {
		h.t.Fatal(err)
	}
	return tok
}

func demoServerID(t *testing.T, h *harness) string {
	sv, err := h.demoDir().Server(admin.WithToken(context.Background(), h.demoToken()), mainServer)
	if err != nil {
		t.Fatal(err)
	}
	return sv.ID
}

// multipart posts the chain as a file, with the session's CSRF token in the form.
func (h *harness) multipart(path, from, chain string) *http.Response {
	h.t.Helper()
	tok := h.csrf(from)
	body := "--x\r\nContent-Disposition: form-data; name=\"csrf\"\r\n\r\n" + tok + "\r\n" +
		"--x\r\nContent-Disposition: form-data; name=\"pem\"; filename=\"chaine.pem\"\r\nContent-Type: application/x-pem-file\r\n\r\n" + chain + "\r\n--x--\r\n"
	req, _ := http.NewRequest(http.MethodPost, h.srv.URL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	res, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	res.Body.Close()
	return res
}
