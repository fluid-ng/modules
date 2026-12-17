// SPDX-License-Identifier: AGPL-3.0-or-later

package acmegestes

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"time"
)

// maxChainCerts: a certificate, its intermediates and a root; no chain needs more.
const maxChainCerts = 8

// ParseCertificates reads PEM strictly (docs/admin/certificats.md, § 3.3): CERTIFICATE blocks only,
// without headers, nothing else but blank space, no certificate twice.
func ParseCertificates(text []byte) ([]*x509.Certificate, error) {
	var certs []*x509.Certificate
	rest := text
	for {
		rest = bytes.TrimSpace(rest)
		if len(rest) == 0 {
			break
		}
		if !bytes.HasPrefix(rest, []byte("-----BEGIN CERTIFICATE-----")) {
			return nil, &Refusal{Message: "Unreadable chain: something other than a CERTIFICATE block."}
		}
		block, after := pem.Decode(rest)
		if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) > 0 {
			return nil, &Refusal{Message: "Unreadable chain: a CERTIFICATE block that is incomplete or has headers."}
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, &Refusal{Message: fmt.Sprintf("A certificate is unreadable: %v", err)}
		}
		for _, x := range certs {
			if bytes.Equal(x.Raw, c.Raw) {
				return nil, &Refusal{Message: fmt.Sprintf("\"%s\" is given twice.", c.Subject)}
			}
		}
		if certs = append(certs, c); len(certs) > maxChainCerts {
			return nil, &Refusal{Message: fmt.Sprintf("More than %d certificates: no chain has so many.", maxChainCerts)}
		}
		rest = after
	}
	if len(certs) == 0 {
		return nil, &Refusal{Message: "No certificate."}
	}
	return certs, nil
}

// ReadRoots reads a file of authorities, such as the system's bundle, and keeps those that sign
// themselves. Blocks it cannot read are skipped: a bundle is not ours to judge.
func ReadRoots(path string) ([]*x509.Certificate, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var roots []*x509.Certificate
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err == nil && selfSigned(c) {
			roots = append(roots, c)
		}
	}
	return roots, nil
}

// selfSigned: issued by itself, and signed by its own key.
func selfSigned(c *x509.Certificate) bool {
	return bytes.Equal(c.RawIssuer, c.RawSubject) && c.CheckSignature(c.SignatureAlgorithm, c.RawTBSCertificate, c.Signature) == nil
}

// CompleteChain takes what ACME returns, the certificate first and then its intermediates, each
// signed by the next, and adds the root that signs the last one (docs/admin/certificats.md, § 4.3):
// Zimbra wants the chain up to a root that signs itself. The root is taken from roots, never from
// the chain given; when the chain already ends with it, it is not added twice. A root that is not
// valid now does not count. No root: refused.
func CompleteChain(chain, roots []*x509.Certificate, now time.Time) ([]*x509.Certificate, error) {
	if len(chain) == 0 {
		return nil, &Refusal{Message: "No certificate."}
	}
	for i, c := range chain[:len(chain)-1] {
		next := chain[i+1]
		if !next.BasicConstraintsValid || !next.IsCA {
			return nil, &Refusal{Message: fmt.Sprintf("\"%s\" is not an authority.", next.Subject)}
		}
		if err := c.CheckSignatureFrom(next); err != nil {
			return nil, &Refusal{Message: fmt.Sprintf("\"%s\" is not signed by \"%s\".", c.Subject, next.Subject)}
		}
	}
	valid := func(c *x509.Certificate) bool { return !now.Before(c.NotBefore) && !now.After(c.NotAfter) }
	last := chain[len(chain)-1]
	if len(chain) > 1 && selfSigned(last) {
		for _, r := range roots {
			if bytes.Equal(r.Raw, last.Raw) && valid(r) {
				return chain, nil
			}
		}
		return nil, &Refusal{Message: fmt.Sprintf("The chain's root \"%s\" is not a known root.", last.Subject)}
	}
	for _, r := range roots {
		if bytes.Equal(last.RawIssuer, r.RawSubject) && valid(r) && last.CheckSignatureFrom(r) == nil {
			out := append(chain[:len(chain):len(chain)], r)
			return out, nil
		}
	}
	return nil, &Refusal{Message: fmt.Sprintf("No known root signs \"%s\": nothing is deployed.", last.Subject)}
}
