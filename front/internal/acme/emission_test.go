// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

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
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	xacme "golang.org/x/crypto/acme"

	"github.com/fluid-ng/modules/front/internal/acme/acmetest"
	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

const obtain = "certificate.acme.obtain"

var orderNames = []string{"mail.example.org", "autodiscover.example.org"}

// orderAgent is an agent with its staging account registered, and the staging CA validating the
// challenges against the agent's challenge server. The root of the CA is in the system's store.
type orderAgent struct {
	*testAgent
	ca, prod  *acmetest.Server
	mu        sync.Mutex
	tokens    []string        // the tokens the CA asked for
	ttls      []time.Duration // how long each was still to be served, when the CA asked
	wrongHost []string        // a name a token was served for, though it is not the token's
}

func newOrderAgent(t *testing.T) *orderAgent {
	t.Helper()
	m := newMailboxd(t, granting(infoOK, nil))
	ta, prod, staging := accountAgent(t, m)
	ta.Challenges = NewChallenges()
	oa := &orderAgent{testAgent: ta, ca: staging, prod: prod}
	if w := ta.do("POST", "/account", "jeton", registerBody(EnvStaging, acmetest.TermsURL, "")); w.Code != http.StatusOK {
		t.Fatalf("compte : %d %s", w.Code, w.Body)
	}
	staging.SetValidator(oa.validate)
	ta.CA.SystemStore = pemFile(t, "systeme.pem", staging.IssuerRootPEM())
	return oa
}

// validate is the CA's look at the challenge: what the agent serves for the name, as nginx relays it.
// It also notes the token, how long it is served, and whether another name gets it too.
func (oa *orderAgent) validate(name, tok string) (string, error) {
	oa.mu.Lock()
	oa.tokens = append(oa.tokens, tok)
	oa.Challenges.mu.Lock()
	if ch, ok := oa.Challenges.tokens[tok]; ok {
		oa.ttls = append(oa.ttls, time.Until(ch.expires))
	}
	oa.Challenges.mu.Unlock()
	for _, n := range orderNames {
		if _, err := oa.serve(n, tok); n != name && err == nil {
			oa.wrongHost = append(oa.wrongHost, n)
		}
	}
	oa.mu.Unlock()
	return oa.serve(name, tok)
}

func (oa *orderAgent) serve(name, tok string) (string, error) {
	r := httptest.NewRequest("GET", "http://"+name+ChallengePrefix+tok, nil)
	w := httptest.NewRecorder()
	oa.Challenges.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", w.Code)
	}
	return w.Body.String(), nil
}

// left: how many tokens the challenge server still holds.
func (oa *orderAgent) left() int {
	oa.Challenges.mu.Lock()
	defer oa.Challenges.mu.Unlock()
	return len(oa.Challenges.tokens)
}

func (oa *orderAgent) issue(t *testing.T, names []string, csr string) (*issued, error) {
	t.Helper()
	return oa.Agent.issue(context.Background(), orderRequest(), obtain, EnvStaging, names, csr)
}

// orderLines: the lines of the order, after those of the registration.
func (oa *orderAgent) orderLines(t *testing.T) []Event {
	t.Helper()
	var out []Event
	for _, e := range oa.lines(t) {
		if e.Action == obtain {
			out = append(out, e)
		}
	}
	return out
}

func pemFile(t *testing.T, name string, b []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// csrFor is a CSR as demande makes it, for names.
func csrFor(t *testing.T, names ...string) (string, crypto.PublicKey) {
	t.Helper()
	der, pub := csrOf(t, &x509.CertificateRequest{Subject: pkix.Name{CommonName: names[0]}, DNSNames: names})
	return csrPEM(der), pub
}

func csrOf(t *testing.T, tmpl *x509.CertificateRequest) ([]byte, crypto.PublicKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, tmpl, key)
	if err != nil {
		t.Fatal(err)
	}
	return der, key.Public()
}

func csrPEM(der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))
}

func orderRequest() *request {
	return &request{id: "c-essai", admin: Admin{Name: "admin@example.org", ID: adminID}}
}

func reasonOf(err error) string {
	var ie *issueError
	if errors.As(err, &ie) {
		return fmt.Sprintf("%d %s", ie.status, ie.reason)
	}
	return "?"
}

// An order from its creation to the chain, with each step at the journal and nothing left served.
func TestIssue(t *testing.T) {
	oa := newOrderAgent(t)
	accounts := oa.ca.Requests("/new-account")
	csr, pub := csrFor(t, orderNames...)
	got, err := oa.issue(t, orderNames, csr)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Cert.PublicKey.(interface{ Equal(crypto.PublicKey) bool }).Equal(pub) || sameSet(got.Cert.DNSNames) != sameSet(orderNames) {
		t.Errorf("certificat : %v", got.Cert.DNSNames)
	}
	if len(got.Chain) != 2 || !got.Chain[0].Equal(oa.ca.Intermediate()) || !got.Chain[1].Equal(oa.ca.IssuerRoot()) {
		t.Errorf("chaîne de %d certificats", len(got.Chain))
	}
	if got.Fingerprint != acmegestes.Fingerprint(got.Cert) {
		t.Error("empreinte")
	}
	if certs, err := acmegestes.ParseCertificates([]byte(got.CertPEM())); err != nil || len(certs) != 1 || !certs[0].Equal(got.Cert) {
		t.Errorf("CertPEM : %v", err)
	}
	if certs, err := acmegestes.ParseCertificates([]byte(got.ChainPEM())); err != nil || len(certs) != 2 || !certs[0].Equal(got.Chain[0]) {
		t.Errorf("ChainPEM : %v", err)
	}

	orders := oa.ca.Orders()
	if len(orders) != 1 || !slices.Equal(orders[0].Names, orderNames) || sameSet(orders[0].CSRNames) != sameSet(orderNames) ||
		orders[0].Status != "valid" {
		t.Fatalf("%+v", orders)
	}
	// The account's URL is the kid: no lookup of the account, and nothing of the production.
	if n := oa.ca.Requests("/new-account"); n != accounts {
		t.Errorf("le compte est recherché : %d demandes", n-accounts)
	}
	if n := oa.prod.Requests("/dir") + oa.prod.Requests("/new-order"); n != 0 {
		t.Errorf("la production reçoit %d demandes", n)
	}
	if len(oa.tokens) != 2 || oa.left() != 0 || len(oa.wrongHost) != 0 {
		t.Errorf("jetons demandés %d, encore servis %d, servis pour un autre nom %v", len(oa.tokens), oa.left(), oa.wrongHost)
	}

	lines := oa.orderLines(t)
	var steps []string
	for _, e := range lines {
		steps = append(steps, e.Step)
		if e.Result != ResultOK || e.Env != EnvStaging || e.Command != "c-essai" || e.Admin == nil || e.Admin.ID != adminID {
			t.Errorf("ligne %+v", e)
		}
	}
	if !slices.Equal(steps, []string{StepOrder, StepChallenge, StepChallenge, StepFinalize, StepChain}) {
		t.Fatalf("étapes %v", steps)
	}
	if lines[0].Detail != "order "+oa.ca.URL+"/order/1" || !slices.Equal(lines[0].Names, orderNames) || lines[0].Cert != "" {
		t.Errorf("commande : %+v", lines[0])
	}
	for i, n := range orderNames {
		if l := lines[1+i]; !slices.Equal(l.Names, []string{n}) || l.Detail != n+": validated" || l.Cert != "" {
			t.Errorf("défi : %+v", l)
		}
	}
	until := got.Cert.NotAfter.UTC().Format(time.DateOnly)
	if l := lines[3]; l.Cert != got.Fingerprint || l.Detail != "certificate "+oa.ca.URL+"/cert/1, valid until "+until ||
		!slices.Equal(l.Names, orderNames) {
		t.Errorf("finalisation : %+v", l)
	}
	if l := lines[4]; l.Cert != got.Fingerprint || l.Detail != "3 certificates, root \"CN=acmetest root\"" {
		t.Errorf("chaîne : %+v", l)
	}
}

// The tokens are served for the order's time, and no longer than its context allows.
func TestIssueDeadline(t *testing.T) {
	for _, c := range []struct{ within, most time.Duration }{{time.Hour, issueTimeout}, {2 * time.Minute, 2 * time.Minute}} {
		oa := newOrderAgent(t)
		ctx, cancel := context.WithTimeout(context.Background(), c.within)
		csr, _ := csrFor(t, orderNames...)
		_, err := oa.Agent.issue(ctx, orderRequest(), obtain, EnvStaging, orderNames, csr)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range oa.ttls {
			if d > c.most || d < c.most-time.Minute {
				t.Errorf("dans %s : servi encore %s", c.within, d)
			}
		}
		if len(oa.ttls) != 2 {
			t.Errorf("%d durées", len(oa.ttls))
		}
	}
}

// No account: nothing is asked, and no account key is made.
func TestIssueNoAccount(t *testing.T) {
	m := newMailboxd(t, granting(infoOK, nil))
	ta, _, staging := accountAgent(t, m)
	ta.Challenges = NewChallenges()
	csr, _ := csrFor(t, orderNames...)
	_, err := ta.issue(context.Background(), orderRequest(), obtain, EnvStaging, orderNames, csr)
	if reasonOf(err) != "409 account" || !strings.Contains(err.Error(), "the terms must be accepted") {
		t.Fatalf("%s : %v", reasonOf(err), err)
	}
	if staging.Requests("/dir")+staging.Requests("/new-order") != 0 {
		t.Error("l'autorité est jointe")
	}
	if _, err := os.Stat(filepath.Join(ta.state, keyFile(EnvStaging))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("une clé de compte est faite : %v", err)
	}

	// The account is in the state, its key is gone: an error of the state, and still no key made.
	oa := newOrderAgent(t)
	if err := os.Remove(filepath.Join(oa.state, keyFile(EnvStaging))); err != nil {
		t.Fatal(err)
	}
	_, err = oa.issue(t, orderNames, csr)
	if reasonOf(err) != "500 state" || !strings.Contains(err.Error(), "its key cannot be read") {
		t.Fatalf("%s : %v", reasonOf(err), err)
	}
	if _, err := os.Stat(filepath.Join(oa.state, keyFile(EnvStaging))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("une clé de compte est refaite : %v", err)
	}

	// The state does not read.
	if err := os.WriteFile(filepath.Join(oa.state, stateFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = oa.issue(t, orderNames, csr); reasonOf(err) != "500 state" {
		t.Errorf("%s : %v", reasonOf(err), err)
	}
	if oa.ca.Requests("/new-order") != 0 || len(oa.orderLines(t)) != 0 {
		t.Error("une commande part")
	}
}

// accountKeyOf reads the key of a known environment, from a state directory of the agent alone.
func TestAccountKeyOf(t *testing.T) {
	oa := newOrderAgent(t)
	if _, err := oa.Store.accountKeyOf(EnvStaging); err != nil {
		t.Fatal(err)
	}
	// An environment the agent does not know is refused, even when a key file bears its name.
	key, err := os.ReadFile(filepath.Join(oa.state, keyFile(EnvStaging)))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oa.state, keyFile("autre")), key, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, env := range []string{"autre", "../essai"} {
		if _, err := oa.Store.accountKeyOf(env); err == nil {
			t.Errorf("environnement %q accepté", env)
		}
	}
	if err := os.Chmod(oa.state, 0o755); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(oa.state, 0o700)
	if _, err := oa.Store.accountKeyOf(EnvStaging); err == nil || !strings.Contains(err.Error(), "open to others") {
		t.Errorf("répertoire ouvert accepté : %v", err)
	}
}

// The CSR of the gestures must be one, signed, for exactly the names: otherwise nothing is ordered.
func TestIssueBadCSR(t *testing.T) {
	oa := newOrderAgent(t)
	other, _ := csrFor(t, "mail.example.org")
	extra, _ := csrFor(t, "mail.example.org", "autodiscover.example.org", "www.example.org")
	same, _ := csrFor(t, "AUTODISCOVER.example.org", "mail.example.org", "mail.example.org")
	withIP, _ := csrOf(t, &x509.CertificateRequest{DNSNames: orderNames, IPAddresses: []net.IP{net.IPv4(192, 0, 2, 1)}})
	signed, _ := csrOf(t, &x509.CertificateRequest{DNSNames: orderNames})
	signed[len(signed)-1] ^= 1
	for _, csr := range []string{"", "pas une CSR", other, extra, same + same, csrPEM(withIP), csrPEM(signed),
		strings.Replace(same, "CERTIFICATE REQUEST", "CERTIFICATE", 2)} {
		_, err := oa.issue(t, orderNames, csr)
		if reasonOf(err) != "502 actions" {
			t.Errorf("%.40q : %s %v", csr, reasonOf(err), err)
		}
	}
	if oa.ca.Requests("/new-order") != 0 || len(oa.orderLines(t)) != 0 {
		t.Error("une commande part")
	}
	// Without case, order or repetition, the names are the same.
	if _, err := oa.issue(t, orderNames, same); err != nil {
		t.Fatal(err)
	}
}

// A challenge the CA refuses: the reason is said, clipped, nothing is finalized, and the tokens are
// taken back.
func TestIssueChallengeRefused(t *testing.T) {
	for _, why := range []string{"la connexion est refusée", strings.Repeat("é", 400)} {
		oa := newOrderAgent(t)
		oa.ca.SetValidator(func(name, tok string) (string, error) {
			got, err := oa.validate(name, tok)
			if name == "autodiscover.example.org" {
				return "", errors.New(why)
			}
			return got, err
		})
		csr, _ := csrFor(t, orderNames...)
		_, err := oa.issue(t, orderNames, csr)
		// What the CA reports is clipped at 300 bytes.
		want := "the authority refuses the challenge of autodiscover.example.org: " + clipText("autodiscover.example.org: "+why, 300)
		if reasonOf(err) != "502 acme" || err.Error() != want || (len(why) > 300) != strings.HasSuffix(want, " […]") {
			t.Fatalf("%s : %v", reasonOf(err), err)
		}
		if oa.ca.Requests("/finalize/1") != 0 || oa.left() != 0 {
			t.Errorf("finalisée %d, encore servis %d", oa.ca.Requests("/finalize/1"), oa.left())
		}
		lines := oa.orderLines(t)
		last := lines[len(lines)-1]
		if last.Step != StepChallenge || last.Result != ResultError || last.Code != ReasonACME ||
			!slices.Equal(last.Names, []string{"autodiscover.example.org"}) || last.Detail != "autodiscover.example.org: "+want {
			t.Errorf("%+v", last)
		}
	}
}

// An authorization already valid needs no challenge; one that waits is waited for.
func TestIssueAuthorizations(t *testing.T) {
	oa := newOrderAgent(t)
	oa.ca.SetValid("mail.example.org")
	oa.ca.SetPolls(1)
	csr, _ := csrFor(t, orderNames...)
	if _, err := oa.issue(t, orderNames, csr); err != nil {
		t.Fatal(err)
	}
	if oa.ca.Requests("/chal/1-0") != 0 || oa.ca.Requests("/chal/1-1") != 1 || oa.ca.Requests("/authz/1-1") < 3 {
		t.Errorf("défis %d et %d, lectures %d", oa.ca.Requests("/chal/1-0"), oa.ca.Requests("/chal/1-1"), oa.ca.Requests("/authz/1-1"))
	}
	lines := oa.orderLines(t)
	if lines[1].Detail != "mail.example.org: already validated" || lines[2].Detail != "autodiscover.example.org: validated" {
		t.Errorf("%+v", lines[1:3])
	}
	// The wait is in the line's duration: the CA asks for a second.
	if lines[2].DurationMS < 900 {
		t.Errorf("durée %d ms", lines[2].DurationMS)
	}
}

// What an order refuses of the CA, or the CA of an order: each says what, and takes back its tokens.
func TestIssueCARefusals(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(*acmetest.Server)
		want string
	}{
		{"sans http-01", func(s *acmetest.Server) { s.SetNoHTTP01("autodiscover.example.org") },
			"the authority offers no http-01 challenge for autodiscover.example.org"},
		{"autre nom", func(s *acmetest.Server) { s.SetAuthzName("autodiscover.example.org", "www.example.org") },
			"the authority asks for an authorization for \"www.example.org\", which is not a name of the order"},
		{"même nom deux fois", func(s *acmetest.Server) { s.SetAuthzName("autodiscover.example.org", "MAIL.example.org") },
			"the authority asks for an authorization for \"MAIL.example.org\", which is not a name of the order"},
		{"commande refusée", func(s *acmetest.Server) {
			s.Fail("/new-order", http.StatusForbidden, "rejectedIdentifier", "nom interdit")
		}, "the authority refuses (403 urn:ietf:params:acme:error:rejectedIdentifier): nom interdit"},
		{"autorisation illisible", func(s *acmetest.Server) { s.Fail("/authz/1-1", http.StatusNotFound, "malformed", "perdue") },
			"the authority refuses (404 urn:ietf:params:acme:error:malformed): perdue"},
		{"défi refusé", func(s *acmetest.Server) { s.Fail("/chal/1-0", http.StatusBadRequest, "malformed", "défi fermé") },
			"the authority refuses (400 urn:ietf:params:acme:error:malformed): défi fermé"},
		{"commande perdue", func(s *acmetest.Server) { s.Fail("/order/1", http.StatusNotFound, "malformed", "commande perdue") },
			"the authority refuses (404 urn:ietf:params:acme:error:malformed): commande perdue"},
		{"finalisation refusée", func(s *acmetest.Server) {
			s.Fail("/finalize/1", http.StatusBadRequest, "badCSR", "clé trop courte")
		}, "the authority refuses (400 urn:ietf:params:acme:error:badCSR): clé trop courte"},
		{"autorité muette", func(s *acmetest.Server) { s.Fail("/new-order", http.StatusServiceUnavailable, "serverInternal", "") },
			"the authority refuses (503 urn:ietf:params:acme:error:serverInternal): "},
	} {
		oa := newOrderAgent(t)
		c.set(oa.ca)
		csr, _ := csrFor(t, orderNames...)
		_, err := oa.issue(t, orderNames, csr)
		if reasonOf(err) != "502 acme" || err.Error() != c.want {
			t.Errorf("%s: %s %v", c.name, reasonOf(err), err)
			continue
		}
		if c.name == "autorité muette" && oa.ca.Requests("/new-order") != 1+maxRetries {
			t.Errorf("%s : %d essais", c.name, oa.ca.Requests("/new-order"))
		}
		if oa.left() != 0 || oa.ca.Requests("/cert/1") != 0 {
			t.Errorf("%s : encore servis %d, certificat lu %d", c.name, oa.left(), oa.ca.Requests("/cert/1"))
		}
		lines := oa.orderLines(t)
		if last := lines[len(lines)-1]; last.Result != ResultError || last.Code != ReasonACME || !strings.HasSuffix(last.Detail, c.want) {
			t.Errorf("%s : %+v", c.name, last)
		}
	}
}

// What authorize refuses before it serves anything.
func TestAuthorize(t *testing.T) {
	o := &order{a: &Agent{Challenges: NewChallenges()}, names: orderNames}
	for _, c := range []struct {
		z    xacme.Authorization
		want string
	}{
		{xacme.Authorization{Identifier: xacme.AuthzID{Type: "ip", Value: "mail.example.org"}, Status: xacme.StatusPending},
			"the authority asks for an authorization for \"mail.example.org\", which is not a name of the order"},
		{xacme.Authorization{Identifier: xacme.AuthzID{Type: "dns", Value: "mail.example.org"}, Status: xacme.StatusInvalid},
			"the authorization of mail.example.org is invalid"},
		{xacme.Authorization{Identifier: xacme.AuthzID{Type: "dns", Value: "Mail.example.org"}, Status: xacme.StatusDeactivated},
			"the authorization of mail.example.org is deactivated"},
	} {
		var served []string
		err := o.authorize(context.Background(), nil, &c.z, time.Minute, map[string]bool{}, &served)
		if reasonOf(err) != "502 acme" || err.Error() != c.want || len(served) != 0 {
			t.Errorf("%+v : %v", c.z, err)
		}
	}
}

// A certificate that is not what was asked is refused, and so is a chain without a known root.
func TestIssueCertificateRefused(t *testing.T) {
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	for _, c := range []struct {
		name string
		leaf func(*x509.Certificate) crypto.PublicKey
		want string
	}{
		{"autre clé", func(*x509.Certificate) crypto.PublicKey { return other.Public() }, "does not carry the request's key"},
		{"autres noms", func(c *x509.Certificate) crypto.PublicKey { c.DNSNames = c.DNSNames[:1]; return nil },
			"carries mail.example.org, not the order's names"},
		{"un nom de plus", func(c *x509.Certificate) crypto.PublicKey {
			c.DNSNames = append(c.DNSNames, "x.example.org")
			return nil
		}, "not the order's names"},
		{"une adresse", func(c *x509.Certificate) crypto.PublicKey {
			c.EmailAddresses = []string{"a@example.org"}
			return nil
		}, "not the order's names"},
		{"échu", func(c *x509.Certificate) crypto.PublicKey {
			c.NotBefore, c.NotAfter = time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour)
			return nil
		}, "is not valid now"},
		{"pas encore", func(c *x509.Certificate) crypto.PublicKey { c.NotBefore = time.Now().Add(time.Hour); return nil },
			"is not valid now"},
		{"pour un client", func(c *x509.Certificate) crypto.PublicKey {
			c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
			return nil
		}, "serverAuth"},
	} {
		oa := newOrderAgent(t)
		oa.ca.SetLeaf(c.leaf)
		csr, _ := csrFor(t, orderNames...)
		_, err := oa.issue(t, orderNames, csr)
		if reasonOf(err) != "502 chain" || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %s %v", c.name, reasonOf(err), err)
			continue
		}
		lines := oa.orderLines(t)
		if last := lines[len(lines)-1]; last.Step != StepFinalize || last.Result != ResultError || last.Code != ReasonChain || last.Cert == "" {
			t.Errorf("%s : %+v", c.name, last)
		}
	}

	// No known root: the system's store does not have the CA's, and no extra roots.
	oa := newOrderAgent(t)
	oa.CA.SystemStore = pemFile(t, "vide.pem", nil)
	csr, _ := csrFor(t, orderNames...)
	_, err := oa.issue(t, orderNames, csr)
	if reasonOf(err) != "502 chain" || !strings.Contains(err.Error(), "No known root") {
		t.Fatalf("%s %v", reasonOf(err), err)
	}
	lines := oa.orderLines(t)
	if last := lines[len(lines)-1]; last.Step != StepChain || last.Result != ResultError || last.Code != ReasonChain {
		t.Errorf("%+v", last)
	}
	// The system's store does not read: an error of the state.
	oa.CA.SystemStore = filepath.Join(t.TempDir(), "absent.pem")
	if _, err := oa.issue(t, orderNames, csr); reasonOf(err) != "500 state" || !strings.Contains(err.Error(), "authorities store") {
		t.Errorf("%s %v", reasonOf(err), err)
	}
}

// The root may come from the file of extra roots; a chain that ends with it does not get it twice.
func TestIssueRoots(t *testing.T) {
	oa := newOrderAgent(t)
	oa.CA.SystemStore = pemFile(t, "vide.pem", nil)
	oa.CA.Dirs.RootsFile = pemFile(t, "racines.pem", oa.ca.IssuerRootPEM())
	oa.ca.SetChainWithRoot(true)
	csr, _ := csrFor(t, orderNames...)
	got, err := oa.issue(t, orderNames, csr)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Chain) != 2 || !got.Chain[1].Equal(oa.ca.IssuerRoot()) {
		t.Errorf("chaîne de %d certificats", len(got.Chain))
	}
	oa.CA.Dirs.RootsFile = filepath.Join(t.TempDir(), "absent.pem")
	if _, err := oa.issue(t, orderNames, csr); reasonOf(err) != "500 state" || !strings.Contains(err.Error(), "extra roots") {
		t.Errorf("%s %v", reasonOf(err), err)
	}
}

// closeAfter is the process log of a journal: after the k-th line of action (the order's when
// empty), it closes the journal, so that the next line cannot be written.
type closeAfter struct {
	k, n   int
	action string
	j      *Journal
}

func (c *closeAfter) Enabled(context.Context, slog.Level) bool { return true }
func (c *closeAfter) WithAttrs([]slog.Attr) slog.Handler       { return c }
func (c *closeAfter) WithGroup(string) slog.Handler            { return c }
func (c *closeAfter) Handle(_ context.Context, r slog.Record) error {
	r.Attrs(func(a slog.Attr) bool {
		action := c.action
		if action == "" {
			action = obtain
		}
		if a.Key == "ligne" && strings.Contains(a.Value.String(), `"action":"`+action+`"`) {
			if c.n++; c.n == c.k {
				c.j.Close()
			}
		}
		return true
	})
	return nil
}

// A step's line that cannot be written stops the order there: nothing after it, and the agent stops.
func TestIssueJournalFails(t *testing.T) {
	// What must not be asked of the CA when the line after the k-th fails.
	after := []string{"/authz/1-0", "/finalize/1", "/finalize/1", "", ""}
	for k := range after {
		oa := newOrderAgent(t)
		oa.Journal.Close()
		h := &closeAfter{k: k}
		j, err := OpenJournal(oa.journal, slog.New(h), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { j.Close() })
		h.j, oa.Journal = j, j
		if k == 0 {
			j.Close()
		}
		csr, _ := csrFor(t, orderNames...)
		got, err := oa.issue(t, orderNames, csr)
		if got != nil || !errors.Is(err, errUnwritten) || reasonOf(err) != "503 journal" || len(oa.stopCalls()) != 1 {
			t.Errorf("%d : %s %v, arrêts %d", k, reasonOf(err), err, len(oa.stopCalls()))
		}
		if n := len(oa.orderLines(t)); n != k {
			t.Errorf("%d : %d lignes", k, n)
		}
		if p := after[k]; p != "" && oa.ca.Requests(p) != 0 {
			t.Errorf("%d : %s demandé après l'échec", k, p)
		}
		if oa.left() != 0 {
			t.Errorf("%d : encore servis %d", k, oa.left())
		}
	}

	// The line of an authorization already valid: nothing is asked after it. The line of a refused
	// authorization: the journal's failure is what the order says.
	for _, c := range []struct {
		name string
		set  func(*acmetest.Server)
	}{
		{"déjà validé", func(s *acmetest.Server) { s.SetValid("mail.example.org") }},
		{"refusée", func(s *acmetest.Server) { s.SetNoHTTP01("mail.example.org") }},
	} {
		oa := newOrderAgent(t)
		c.set(oa.ca)
		oa.Journal.Close()
		h := &closeAfter{k: 1}
		j, err := OpenJournal(oa.journal, slog.New(h), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { j.Close() })
		h.j, oa.Journal = j, j
		csr, _ := csrFor(t, orderNames...)
		if _, err := oa.issue(t, orderNames, csr); !errors.Is(err, errUnwritten) || oa.ca.Requests("/authz/1-1") != 0 {
			t.Errorf("%s : %v, %d lectures", c.name, err, oa.ca.Requests("/authz/1-1"))
		}
	}
}

// The challenge server full: the order says so, and takes back what it served, nothing else.
func TestIssueChallengesFull(t *testing.T) {
	oa := newOrderAgent(t)
	// Room for the first token only.
	for i := 0; i < maxChallenges-1; i++ {
		if !oa.Challenges.Put(fmt.Sprintf("plein-%016d", i), "v", []string{"x.example.org"}, time.Hour) {
			t.Fatal(i)
		}
	}
	csr, _ := csrFor(t, orderNames...)
	_, err := oa.issue(t, orderNames, csr)
	if reasonOf(err) != "503 challenges" || !strings.Contains(err.Error(), "the challenge of autodiscover.example.org cannot be served") {
		t.Fatalf("%s %v", reasonOf(err), err)
	}
	if len(oa.tokens) != 1 || oa.left() != maxChallenges-1 {
		t.Errorf("demandés %d, encore servis %d", len(oa.tokens), oa.left())
	}
	if _, err := oa.serve("x.example.org", fmt.Sprintf("plein-%016d", 0)); err != nil {
		t.Errorf("un jeton d'avant est retiré : %v", err)
	}
}

func TestCheckIssued(t *testing.T) {
	csrText, _ := csrFor(t, orderNames...)
	csr, err := readCSR(csrText, orderNames)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	cert := &x509.Certificate{PublicKey: csr.PublicKey, DNSNames: []string{"Mail.example.org", "autodiscover.example.org"},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if err := checkIssued(cert, csr, orderNames, now); err != nil {
		t.Fatal(err)
	}
	for _, at := range []time.Time{cert.NotBefore, cert.NotAfter} {
		if err := checkIssued(cert, csr, orderNames, at); err != nil {
			t.Errorf("à %s : %v", at, err)
		}
	}
	for _, at := range []time.Time{cert.NotBefore.Add(-time.Second), cert.NotAfter.Add(time.Second)} {
		if err := checkIssued(cert, csr, orderNames, at); err == nil {
			t.Errorf("à %s : accepté", at)
		}
	}
	c := *cert
	c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}
	if err := checkIssued(&c, csr, orderNames, now); err != nil {
		t.Errorf("serverAuth parmi d'autres : %v", err)
	}
	c = *cert
	c.PublicKey = "pas une clé"
	if err := checkIssued(&c, csr, orderNames, now); err == nil {
		t.Error("clé illisible acceptée")
	}
}
