// Copyright (C) 2026 Christophe BAILLON <cb@eyona.com> and <dev@fluid-ng.com>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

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

type trustCA struct {
	cert *x509.Certificate
	key  crypto.Signer
}

func signed(t *testing.T, tmpl *x509.Certificate, by *trustCA) ([]byte, crypto.Signer) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl.SerialNumber = big.NewInt(1)
	tmpl.NotBefore, tmpl.NotAfter = time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	parent, signer := tmpl, crypto.Signer(key)
	if by != nil {
		parent, signer = by.cert, by.key
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, signer)
	if err != nil {
		t.Fatal(err)
	}
	return der, key
}

func newTrustCA(t *testing.T, name string) *trustCA {
	t.Helper()
	der, key := signed(t, &x509.Certificate{Subject: pkix.Name{CommonName: name}, IsCA: true,
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}, nil)
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &trustCA{cert, key}
}

// With ca_file naming Zimbra's authority, a certificate a public authority issued is trusted too, for the
// configured name alone; an authority neither the system nor ca_file knows stays refused.
func TestTLSToTrustsTheSystemAndCAFile(t *testing.T) {
	public, zimbraCA, unknown := newTrustCA(t, "public"), newTrustCA(t, "zimbra"), newTrustCA(t, "unknown")
	was := systemRoots
	t.Cleanup(func() { systemRoots = was })
	systemRoots = func() *x509.CertPool {
		pool := x509.NewCertPool()
		pool.AddCert(public.cert)
		return pool
	}
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: zimbraCA.cert.Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	c := config{ServerName: "mail.example.org", CAFile: caFile}
	dial := func(by *trustCA, name string) error {
		der, key := signed(t, &x509.Certificate{DNSNames: []string{name}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}, by)
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
		srv.StartTLS()
		defer srv.Close()
		tc, err := c.tlsTo(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		conn, err := tls.Dial("tcp", srv.Listener.Addr().String(), tc)
		if err == nil {
			conn.Close()
		}
		return err
	}
	for who, ca := range map[string]*trustCA{"public": public, "zimbra": zimbraCA} {
		if err := dial(ca, "mail.example.org"); err != nil {
			t.Errorf("%s: %v", who, err)
		}
		var name x509.HostnameError
		if err := dial(ca, "other.example.org"); !errors.As(err, &name) {
			t.Errorf("%s, another name: %v", who, err)
		}
	}
	var authority x509.UnknownAuthorityError
	if err := dial(unknown, "mail.example.org"); !errors.As(err, &authority) {
		t.Errorf("unknown authority: %v", err)
	}
}
