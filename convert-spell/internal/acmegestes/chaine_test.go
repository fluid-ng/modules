// SPDX-License-Identifier: AGPL-3.0-or-later

package acmegestes

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

var serial int64

// issue makes a certificate signed by parent, or by itself when parent is nil.
func issue(t *testing.T, cn string, ca bool, parent *testCA, notAfter time.Time) *testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return issueWithKey(t, cn, ca, parent, notAfter, key)
}

// issueWithKey is issue with a key given, to make a second root with the same key.
func issueWithKey(t *testing.T, cn string, ca bool, parent *testCA, notAfter time.Time, key *ecdsa.PrivateKey) *testCA {
	t.Helper()
	serial++
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(serial),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             testNow.Add(-time.Hour),
		NotAfter:              notAfter,
		BasicConstraintsValid: true,
		IsCA:                  ca,
	}
	if !ca {
		tmpl.DNSNames = []string{cn}
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	} else {
		tmpl.KeyUsage = x509.KeyUsageCertSign
	}
	signer, signerKey := tmpl, key
	if parent != nil {
		signer, signerKey = parent.cert, parent.key
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, signer, &key.PublicKey, signerKey)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &testCA{cert: c, key: key}
}

func pemOf(certs ...*x509.Certificate) []byte {
	var out []byte
	for _, c := range certs {
		out = append(out, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})...)
	}
	return out
}

func TestCompleteChain(t *testing.T) {
	year := testNow.AddDate(1, 0, 0)
	root := issue(t, "Racine d'essai", true, nil, year)
	inter := issue(t, "Intermédiaire d'essai", true, root, year)
	leaf := issue(t, "mail.example.org", false, inter, testNow.AddDate(0, 3, 0))
	other := issue(t, "Autre racine", true, nil, year)
	// The same root, same name and key, but expired: it signs the intermediate, and must not count.
	oldRoot := issueWithKey(t, "Racine d'essai", true, nil, testNow.Add(-time.Minute), root.key)
	if err := inter.cert.CheckSignatureFrom(oldRoot.cert); err != nil {
		t.Fatal(err)
	}
	notCA := issue(t, "pas-autorite.example.org", false, root, year)
	underNotCA := issue(t, "sous.example.org", false, notCA, year)

	got, err := CompleteChain([]*x509.Certificate{leaf.cert, inter.cert}, []*x509.Certificate{other.cert, root.cert}, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[2] != root.cert {
		t.Fatalf("%d certificats, la racine n'est pas ajoutée", len(got))
	}
	if got, err := CompleteChain([]*x509.Certificate{leaf.cert, inter.cert, root.cert}, []*x509.Certificate{root.cert}, testNow); err != nil || len(got) != 3 {
		t.Fatalf("chaîne déjà complète : %d, %v", len(got), err)
	}
	refused := map[string]struct {
		chain, roots []*x509.Certificate
	}{
		"aucune racine":          {[]*x509.Certificate{leaf.cert, inter.cert}, nil},
		"autre racine":           {[]*x509.Certificate{leaf.cert, inter.cert}, []*x509.Certificate{other.cert}},
		"racine de la chaîne":    {[]*x509.Certificate{leaf.cert, inter.cert, root.cert}, []*x509.Certificate{other.cert}},
		"intermédiaire manquant": {[]*x509.Certificate{leaf.cert}, []*x509.Certificate{root.cert}},
		"dans le désordre":       {[]*x509.Certificate{inter.cert, leaf.cert}, []*x509.Certificate{root.cert}},
		"pas une autorité":       {[]*x509.Certificate{underNotCA.cert, notCA.cert}, []*x509.Certificate{root.cert}},
		"racine expirée":         {[]*x509.Certificate{leaf.cert, inter.cert}, []*x509.Certificate{oldRoot.cert}},
		"vide":                   {nil, []*x509.Certificate{root.cert}},
	}
	for what, k := range refused {
		var r *Refusal
		if _, err := CompleteChain(k.chain, k.roots, testNow); !errors.As(err, &r) {
			t.Errorf("%s: %v, attendu un refus", what, err)
		}
	}
	// The chain is not changed in place: the caller's slice keeps its length.
	chain := make([]*x509.Certificate, 2, 4)
	chain[0], chain[1] = leaf.cert, inter.cert
	if _, err := CompleteChain(chain, []*x509.Certificate{root.cert}, testNow); err != nil || len(chain) != 2 {
		t.Fatal(err)
	}
	if spare := chain[:3]; spare[2] != nil {
		t.Fatal("la racine est écrite dans le tableau de l'appelant")
	}
}

func TestParseCertificates(t *testing.T) {
	year := testNow.AddDate(1, 0, 0)
	root := issue(t, "Racine", true, nil, year)
	leaf := issue(t, "mail.example.org", false, root, year)
	certs, err := ParseCertificates(append(pemOf(leaf.cert), append([]byte("\n\n"), pemOf(root.cert)...)...))
	if err != nil || len(certs) != 2 {
		t.Fatalf("%d, %v", len(certs), err)
	}
	key := "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"
	header := "-----BEGIN CERTIFICATE-----\nProc-Type: 4,ENCRYPTED\n\n" +
		strings.SplitN(string(pemOf(leaf.cert)), "\n", 2)[1]
	var nine []byte
	for range 9 {
		nine = append(nine, pemOf(issue(t, "x.example.org", false, root, year).cert)...)
	}
	bad := map[string][]byte{
		"clé":       append(pemOf(leaf.cert), key...),
		"texte":     append([]byte("bonjour\n"), pemOf(leaf.cert)...),
		"en-têtes":  []byte(header),
		"deux fois": append(pemOf(leaf.cert), pemOf(leaf.cert)...),
		"neuf":      nine,
		"vide":      []byte("  \n"),
		"incomplet": pemOf(leaf.cert)[:100],
	}
	for what, text := range bad {
		var r *Refusal
		if _, err := ParseCertificates(text); !errors.As(err, &r) {
			t.Errorf("%s: %v, attendu un refus", what, err)
		}
	}
}

func TestReadRoots(t *testing.T) {
	year := testNow.AddDate(1, 0, 0)
	root := issue(t, "Racine", true, nil, year)
	inter := issue(t, "Intermédiaire", true, root, year)
	p := filepath.Join(t.TempDir(), "racines.pem")
	data := append(pemOf(root.cert), pemOf(inter.cert)...)
	data = append(data, "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"...)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	roots, err := ReadRoots(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 1 || roots[0].Subject.CommonName != "Racine" {
		t.Fatalf("%d racines", len(roots))
	}
}
