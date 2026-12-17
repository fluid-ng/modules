// SPDX-License-Identifier: AGPL-3.0-or-later

package acmegestes

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// keySizes: the RSA sizes of the commercial flow. 2048 is the default.
var keySizes = []int{2048, 3072, 4096}

// maxCN is the longest common name X.509 allows (ub-common-name); a longer server name is carried
// by the names only.
const maxCN = 64

// request makes the key of an order and its request (docs/admin/certificats.md, § 4.1). Nothing of
// Zimbra changes: the key waits in the store, in 0600, until its certificate is deployed or 24 h
// have passed. It never leaves the store; the request does.
func (s *Store) request(ctx context.Context, names []string, bits int) (id, csrPEM string, err error) {
	if err := CheckNames(names); err != nil {
		return "", "", err
	}
	bits, err = KeyBits(bits)
	if err != nil {
		return "", "", err
	}
	switch n, err := s.pending(); {
	case err != nil:
		return "", "", err
	case n >= maxPending:
		return "", "", &Refusal{Message: fmt.Sprintf("%d keys already wait for their certificate: no more can wait.", n)}
	}
	key, err := generateRSA(ctx, bits)
	if err != nil {
		return "", "", err
	}
	tmpl := &x509.CertificateRequest{DNSNames: names, SignatureAlgorithm: x509.SHA256WithRSA}
	if len(names[0]) <= maxCN {
		tmpl.Subject = pkix.Name{CommonName: names[0]}
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, tmpl, key)
	if err != nil {
		return "", "", fmt.Errorf("Certificate request: %w", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", "", fmt.Errorf("Key: %w", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	defer clear(keyPEM)
	defer clear(keyDER)
	if id, err = newID(); err != nil {
		return "", "", err
	}
	csr := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER})
	dir := filepath.Join(s.Dir, pendingDir)
	if err := writeNew(dir, id+".key", keyPEM); err != nil {
		return "", "", err
	}
	if err := writeNew(dir, id+".csr", csr); err != nil {
		os.Remove(filepath.Join(dir, id+".key"))
		return "", "", err
	}
	return id, string(csr), nil
}

// KeyBits reads a key size: 0 is 2048. The agent checks it too, before any gesture.
func KeyBits(bits int) (int, error) {
	if bits == 0 {
		bits = 2048
	}
	if !slices.Contains(keySizes, bits) {
		return 0, &Refusal{Message: fmt.Sprintf("Key size %d: 2048, 3072 or 4096 only.", bits)}
	}
	return bits, nil
}

// generateRSA makes a key within the gesture's bound. A key that comes too late is dropped:
// nothing is written.
func generateRSA(ctx context.Context, bits int) (*rsa.PrivateKey, error) {
	type result struct {
		key *rsa.PrivateKey
		err error
	}
	done := make(chan result, 1)
	go func() {
		k, err := rsa.GenerateKey(rand.Reader, bits)
		done <- result{k, err}
	}()
	select {
	case <-ctx.Done():
		return nil, &Refusal{Message: "The key was not made in time."}
	case r := <-done:
		if r.err != nil {
			return nil, fmt.Errorf("Key: %w", r.err)
		}
		return r.key, nil
	}
}
