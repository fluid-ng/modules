// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

// The commercial certificate in the demo: a real RSA key and request per server, made on demand, as
// zmcertmgr createcsr comm does; an authority of the demo signs the request so that the page has
// a chain to offer (DemoChain); deploying it checks the chain and the key as zmcertmgr would, and
// changes the certificates the demo shows.

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
)

type demoCSR struct {
	csr   *x509.CertificateRequest
	pem   string
	chain string // signed by the demo's authority, once asked
}

type demoAuthority struct {
	root, inter       *x509.Certificate
	rootKey, interKey crypto.Signer
}

// certServer checks the right as the certificate manager does: the global administrator's only,
// in the demo.
func (d *Directory) certServer(ctx context.Context, serverID, right string) (*admin.Server, error) {
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	s := d.serverBy(serverID, true)
	if s == nil {
		return nil, &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "Server with id " + serverID + " could not be found"}
	}
	if !global(me) {
		return nil, refused(right, "server", s.Name)
	}
	return s, nil
}

func (d *Directory) CSR(ctx context.Context, serverID string) (*admin.CSR, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, err := d.certServer(ctx, serverID, "getCSR"); err != nil {
		return nil, err
	}
	c := d.csrs[serverID]
	if c == nil {
		return nil, nil
	}
	return &admin.CSR{PEM: c.pem}, nil
}

func (d *Directory) GenerateCSR(ctx context.Context, serverID string, req admin.CSRRequest) error {
	d.mu.Lock()
	_, err := d.certServer(ctx, serverID, "generateCSR")
	d.mu.Unlock()
	if err != nil {
		return err
	}
	if req.KeySize < 2048 {
		return &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "Minimum allowed key size is 2048"}
	}
	key, err := rsa.GenerateKey(rand.Reader, req.KeySize) // outside the lock: 4096 bits take a while
	if err != nil {
		return err
	}
	name := pkix.Name{CommonName: req.CN}
	for _, f := range []struct {
		v  string
		to *[]string
	}{{req.C, &name.Country}, {req.ST, &name.Province}, {req.L, &name.Locality}, {req.O, &name.Organization}, {req.OU, &name.OrganizationalUnit}} {
		if f.v != "" {
			*f.to = []string{f.v}
		}
	}
	algo := map[string]x509.SignatureAlgorithm{"sha384": x509.SHA384WithRSA, "sha512": x509.SHA512WithRSA}[req.Digest]
	if algo == 0 {
		algo = x509.SHA256WithRSA
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: name, DNSNames: req.Names, SignatureAlgorithm: algo}, key)
	if err != nil {
		return err
	}
	csr, err := x509.ParseCertificateRequest(der)
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.csrs == nil {
		d.csrs = map[string]*demoCSR{}
	}
	d.csrs[serverID] = &demoCSR{csr: csr, pem: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))}
	return nil
}

// DemoChain: the waiting request of a server signed by the demo's authority, with its intermediate
// and its root, for the page to offer. "" when no request waits.
func (d *Directory) DemoChain(ctx context.Context, serverID string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, err := d.certServer(ctx, serverID, "getCSR"); err != nil {
		return "", err
	}
	c := d.csrs[serverID]
	if c == nil {
		return "", nil
	}
	if c.chain != "" {
		return c.chain, nil
	}
	if d.ca == nil {
		ca, err := newDemoAuthority()
		if err != nil {
			return "", err
		}
		d.ca = ca
	}
	now := time.Now()
	leaf := &x509.Certificate{SerialNumber: serial(), Subject: c.csr.Subject, DNSNames: c.csr.DNSNames,
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(90 * 24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, leaf, d.ca.inter, c.csr.PublicKey, d.ca.interKey)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, raw := range [][]byte{der, d.ca.inter.Raw, d.ca.root.Raw} {
		b.Write(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}))
	}
	c.chain = b.String()
	return c.chain, nil
}

func serial() *big.Int {
	n, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	return n.Add(n, big.NewInt(1))
}

func newDemoAuthority() (*demoAuthority, error) {
	now := time.Now()
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	interKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	rootT := &x509.Certificate{SerialNumber: serial(), Subject: pkix.Name{Organization: []string{"Démo Fluid-NG"}, CommonName: "Racine de démonstration"},
		NotBefore: now.Add(-24 * time.Hour), NotAfter: now.Add(10 * 365 * 24 * time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootT, rootT, &rootKey.PublicKey, rootKey)
	if err != nil {
		return nil, err
	}
	root, err := x509.ParseCertificate(rootDER)
	if err != nil {
		return nil, err
	}
	interT := &x509.Certificate{SerialNumber: serial(), Subject: pkix.Name{Organization: []string{"Démo Fluid-NG"}, CommonName: "Intermédiaire de démonstration"},
		NotBefore: now.Add(-24 * time.Hour), NotAfter: now.Add(5 * 365 * 24 * time.Hour), IsCA: true, BasicConstraintsValid: true,
		MaxPathLenZero: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	interDER, err := x509.CreateCertificate(rand.Reader, interT, root, &interKey.PublicKey, rootKey)
	if err != nil {
		return nil, err
	}
	inter, err := x509.ParseCertificate(interDER)
	if err != nil {
		return nil, err
	}
	return &demoAuthority{root: root, inter: inter, rootKey: rootKey, interKey: interKey}, nil
}

// DeployCommercial checks what zmcertmgr would (the chain up to the root given, and the key of the
// waiting request), then shows the certificate for every service of the server.
func (d *Directory) DeployCommercial(ctx context.Context, serverID string, chain admin.CertChain) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	s, err := d.certServer(ctx, serverID, "installCertificate")
	if err != nil {
		return err
	}
	c := d.csrs[serverID]
	failure := func(why string) error { return &admin.Invalid{Code: "service.FAILURE", Reason: "XXXXX ERROR: " + why} }
	if c == nil {
		return failure("zimbraSSLPrivateKey is not present.")
	}
	parse := func(p string) (*x509.Certificate, error) {
		b, _ := pem.Decode([]byte(p))
		if b == nil {
			return nil, errors.New("unable to load certificate")
		}
		return x509.ParseCertificate(b.Bytes)
	}
	leaf, err := parse(chain.Cert)
	if err != nil {
		return failure(err.Error())
	}
	roots, inters := x509.NewCertPool(), x509.NewCertPool()
	root, err := parse(chain.Root)
	if err != nil {
		return failure(err.Error())
	}
	roots.AddCert(root)
	for _, p := range chain.Intermediates {
		x, err := parse(p)
		if err != nil {
			return failure(err.Error())
		}
		inters.AddCert(x)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: inters, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
		return failure("Unable to validate certificate chain: " + err.Error())
	}
	if !bytes.Equal(leaf.RawSubjectPublicKeyInfo, c.csr.RawSubjectPublicKeyInfo) {
		return failure("Unmatching certificate and private key")
	}
	for i := range d.certs {
		if d.certs[i].Server != s.Name {
			continue
		}
		d.certs[i].Subject, d.certs[i].Issuer = opensslName(leaf.Subject), opensslName(leaf.Issuer)
		d.certs[i].Names = slices.Clone(leaf.DNSNames)
		d.certs[i].NotBefore, d.certs[i].Expiry = leaf.NotBefore.UTC().Truncate(time.Second), leaf.NotAfter.UTC().Truncate(time.Second)
	}
	return nil
}

// opensslName writes a name as openssl x509 -subject does: « C = FR, O = Exemple, CN = mail ».
func opensslName(n pkix.Name) string {
	var parts []string
	add := func(k string, v []string) {
		for _, x := range v {
			parts = append(parts, k+" = "+x)
		}
	}
	add("C", n.Country)
	add("ST", n.Province)
	add("L", n.Locality)
	add("O", n.Organization)
	add("OU", n.OrganizationalUnit)
	if n.CommonName != "" {
		add("CN", []string{n.CommonName})
	}
	return strings.Join(parts, ", ")
}
