// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// NewAdminClient must reach mailboxd whether its certificate is signed by Zimbra's own ca.pem or by
// a public authority (Let's Encrypt), and must keep reaching it when the certificate changes between
// the two. The trust pool is the union of the system's authorities and caFile; these cases cover
// each source alone, an authority known to neither, and — the counterpart of the union — the name
// staying pinned when the issuer is trusted but the certificate carries another name. systemRoots
// stands in for the system store, which a test cannot write to.
func TestNewAdminClientTrust(t *testing.T) {
	ca, caKey := testCA(t, "Autorité système de test")
	other, _ := testCA(t, "Autorité inconnue de test") // neither the issuer nor in the system store

	saved := systemRoots
	t.Cleanup(func() { systemRoots = saved })

	// connect starts a TLS server presenting leaf, builds a client that pins name and adds caFile,
	// and returns the error of one request.
	connect := func(t *testing.T, leaf tls.Certificate, name, caFile string) error {
		t.Helper()
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		srv.TLS = &tls.Config{Certificates: []tls.Certificate{leaf}}
		srv.StartTLS()
		t.Cleanup(srv.Close)
		c, err := NewAdminClient(srv.URL, name, caFile)
		if err != nil {
			return err
		}
		resp, err := c.HTTP.Get(srv.URL)
		if err == nil {
			resp.Body.Close()
		}
		return err
	}

	// 1. ca.pem alone, the injected system store empty: a certificate signed by Zimbra's authority is
	// trusted.
	t.Run("ca.pem seul, système vide", func(t *testing.T) {
		systemRoots = func() *x509.CertPool { return x509.NewCertPool() }
		leaf := testLeaf(t, ca, caKey, "mail.exemple.test")
		if err := connect(t, leaf, "mail.exemple.test", caPEMFile(t, ca)); err != nil {
			t.Errorf("certificat signé par ca.pem refusé : %v", err)
		}
	})

	// 2. The issuer is only among the system authorities (a public one), and caFile is an unrelated
	// authority: the union still trusts the certificate. This is the Let's Encrypt case that broke.
	t.Run("racine côté système seul", func(t *testing.T) {
		systemRoots = func() *x509.CertPool { return poolOf(ca) }
		leaf := testLeaf(t, ca, caKey, "mail.exemple.test")
		if err := connect(t, leaf, "mail.exemple.test", caPEMFile(t, other)); err != nil {
			t.Errorf("certificat chaîné à une racine du système refusé : %v", err)
		}
	})

	// 3. The issuer is known to neither the system store nor caFile: refused as an unknown authority.
	t.Run("autorité inconnue : refus", func(t *testing.T) {
		systemRoots = func() *x509.CertPool { return x509.NewCertPool() }
		leaf := testLeaf(t, ca, caKey, "mail.exemple.test")
		err := connect(t, leaf, "mail.exemple.test", caPEMFile(t, other))
		var unknown x509.UnknownAuthorityError
		if !errors.As(err, &unknown) {
			t.Errorf("UnknownAuthorityError attendue, eu : %v", err)
		}
	})

	// 4. The issuer is trusted (system side) but the certificate carries another name: refused on the
	// name. The union widened the issuers trusted, so the pinned name is what still rejects a valid
	// certificate issued for a different host.
	t.Run("nom faux, autorité du système", func(t *testing.T) {
		systemRoots = func() *x509.CertPool { return poolOf(ca) }
		leaf := testLeaf(t, ca, caKey, "autre.exemple.test")
		err := connect(t, leaf, "mail.exemple.test", caPEMFile(t, other))
		var hostname x509.HostnameError
		if !errors.As(err, &hostname) {
			t.Errorf("HostnameError attendue, eu : %v", err)
		}
	})

	// 5. Same, with the issuer trusted through ca.pem: the name still rejects.
	t.Run("nom faux, autorité de ca.pem", func(t *testing.T) {
		systemRoots = func() *x509.CertPool { return x509.NewCertPool() }
		leaf := testLeaf(t, ca, caKey, "autre.exemple.test")
		err := connect(t, leaf, "mail.exemple.test", caPEMFile(t, ca))
		var hostname x509.HostnameError
		if !errors.As(err, &hostname) {
			t.Errorf("HostnameError attendue, eu : %v", err)
		}
	})

	// 6. Adding caFile must not mutate the pool SystemCertPool hands back (it returns a copy).
	t.Run("pool système non modifié", func(t *testing.T) {
		systemRoots = saved
		before := systemRoots()
		if _, err := NewAdminClient("https://127.0.0.1:1", "x", caPEMFile(t, ca)); err != nil {
			t.Fatal(err)
		}
		if after := systemRoots(); !before.Equal(after) {
			t.Error("NewAdminClient a modifié le pool rendu par SystemCertPool")
		}
	})
}

func testCA(t *testing.T, cn string) (*x509.Certificate, crypto.Signer) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert, key
}

func testLeaf(t *testing.T, ca *x509.Certificate, caKey crypto.Signer, name string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: name},
		DNSNames:     []string{name},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func caPEMFile(t *testing.T, ca *x509.Certificate) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ca.pem")
	block := &pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw}
	if err := os.WriteFile(p, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func poolOf(certs ...*x509.Certificate) *x509.CertPool {
	pool := x509.NewCertPool()
	for _, c := range certs {
		pool.AddCert(c)
	}
	return pool
}
