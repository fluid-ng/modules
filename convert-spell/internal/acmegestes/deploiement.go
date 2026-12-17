// SPDX-License-Identifier: AGPL-3.0-or-later

package acmegestes

import (
	"bytes"
	"context"
	"crypto"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	// zimbraCommercial holds Zimbra's commercial set: commercial.crt (the certificate, then its
	// chain), commercial_ca.crt (the chain) and commercial.key, zimbra:zimbra 0640 (V2).
	zimbraCommercial = "/opt/zimbra/ssl/zimbra/commercial"
	// zimbraDeployed is the proxy's copy of the certificate deployed: deploycrt writes it, and
	// nginx serves it after a reload (V2). Its first certificate tells which set is in service.
	zimbraDeployed = "/opt/zimbra/conf/nginx.crt"

	commercialCert  = "commercial.crt"
	commercialChain = "commercial_ca.crt"
	commercialKey   = "commercial.key"

	// keyMode: the mode of a commercial.key the gestures create, as Zimbra's other keys (V2).
	keyMode = 0o640
	// maxFile bounds what is read of a file of Zimbra's or of the store.
	maxFile = 1 << 20

	// RollbackBound: once a deployment has failed, how long going back may take, beyond the bound
	// of the gesture: a deploycrt killed at the bound leaves a set half in place. The agent adds it
	// to the bound of deployer, of revenir and of auto-signe.
	RollbackBound = 300 * time.Second
)

var (
	pendingID          = regexp.MustCompile(`^[0-9a-f]{32}$`)
	fingerprintPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// certSet is a commercial set: a certificate, its chain up to a root that signs itself, and its
// key, in PEM.
type certSet struct {
	leaf  *x509.Certificate
	chain []*x509.Certificate
	key   []byte
}

func (s *certSet) clear() {
	if s != nil {
		clear(s.key)
	}
}

// Fingerprint is the SHA-256 of a certificate, in lower case hex: the name of a previous set.
func Fingerprint(c *x509.Certificate) string {
	sum := sha256.Sum256(c.Raw)
	return hex.EncodeToString(sum[:])
}

func (g *Gestures) commercial() string {
	if g.Commercial != "" {
		return g.Commercial
	}
	return zimbraCommercial
}

func (g *Gestures) deployedPath() string {
	if g.Deployed != "" {
		return g.Deployed
	}
	return zimbraDeployed
}

// readLimited reads a regular file of maxFile bytes at most.
func readLimited(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a file", filepath.Base(path))
	}
	b, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxFile {
		return nil, fmt.Errorf("%s exceeds %d bytes", filepath.Base(path), maxFile)
	}
	return b, nil
}

// readCerts reads a file of certificates that Zimbra wrote: the text between blocks is let pass,
// as openssl writes some, but every block must be a CERTIFICATE.
func readCerts(path string) ([]*x509.Certificate, error) {
	data, err := readLimited(path)
	if err != nil {
		return nil, err
	}
	var certs []*x509.Certificate
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			return nil, fmt.Errorf("%s holds a %.40q block", filepath.Base(path), block.Type)
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%s: %v", filepath.Base(path), err)
		}
		if certs = append(certs, c); len(certs) > maxChainCerts {
			return nil, fmt.Errorf("%s holds more than %d certificates", filepath.Base(path), maxChainCerts)
		}
	}
	if len(certs) == 0 {
		return nil, fmt.Errorf("%s holds no certificate", filepath.Base(path))
	}
	return certs, nil
}

// parseKey reads a key file: PKCS #8, or the RSA and EC forms openssl writes. EC parameters
// before the key are let pass.
func parseKey(data []byte) (crypto.Signer, error) {
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			return nil, errors.New("no key")
		}
		var k any
		var err error
		switch block.Type {
		case "EC PARAMETERS":
			continue
		case "PRIVATE KEY":
			k, err = x509.ParsePKCS8PrivateKey(block.Bytes)
		case "RSA PRIVATE KEY":
			k, err = x509.ParsePKCS1PrivateKey(block.Bytes)
		case "EC PRIVATE KEY":
			k, err = x509.ParseECPrivateKey(block.Bytes)
		default:
			return nil, fmt.Errorf("a block %.40q", block.Type)
		}
		clear(block.Bytes)
		if err != nil {
			return nil, err
		}
		s, ok := k.(crypto.Signer)
		if !ok {
			return nil, errors.New("a key of an unknown type")
		}
		return s, nil
	}
}

// keyMatches: the key is the one of the certificate.
func keyMatches(key []byte, c *x509.Certificate) bool {
	s, err := parseKey(key)
	if err != nil {
		return false
	}
	pub, ok := c.PublicKey.(interface{ Equal(crypto.PublicKey) bool })
	return ok && pub.Equal(s.Public())
}

// chainOrder: each certificate is signed by the next, which is an authority, and the last signs
// itself (§ 4.3): the form Zimbra wants.
func chainOrder(certs []*x509.Certificate) error {
	if len(certs) < 2 {
		return &Refusal{Message: "The chain is empty: the root is needed at least."}
	}
	for i, c := range certs[:len(certs)-1] {
		next := certs[i+1]
		if !next.BasicConstraintsValid || !next.IsCA {
			return &Refusal{Message: fmt.Sprintf("\"%s\" is not an authority.", next.Subject)}
		}
		if err := c.CheckSignatureFrom(next); err != nil {
			return &Refusal{Message: fmt.Sprintf("\"%s\" is not signed by \"%s\".", c.Subject, next.Subject)}
		}
	}
	if last := certs[len(certs)-1]; !selfSigned(last) {
		return &Refusal{Message: fmt.Sprintf("The chain does not end with a root: \"%s\" does not sign itself.", last.Subject)}
	}
	return nil
}

// checkSet: a set Zimbra can serve now. The chain is in order up to its root, every certificate is
// valid now, and the certificate is made for a server and carries the set's key.
func checkSet(s *certSet, now time.Time) error {
	if err := chainOrder(append([]*x509.Certificate{s.leaf}, s.chain...)); err != nil {
		return err
	}
	if s.leaf.IsCA {
		return &Refusal{Message: "The certificate is an authority's."}
	}
	if !slices.Contains(s.leaf.ExtKeyUsage, x509.ExtKeyUsageServerAuth) {
		return &Refusal{Message: "The certificate is not made for a server (serverAuth)."}
	}
	roots := x509.NewCertPool()
	roots.AddCert(s.chain[len(s.chain)-1])
	inter := x509.NewCertPool()
	for _, c := range s.chain[:len(s.chain)-1] {
		inter.AddCert(c)
	}
	opts := x509.VerifyOptions{Roots: roots, Intermediates: inter, CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if _, err := s.leaf.Verify(opts); err != nil {
		return &Refusal{Message: fmt.Sprintf("The chain is not valid now: %v", err)}
	}
	if !keyMatches(s.key, s.leaf) {
		return &Refusal{Message: "The key does not go with the certificate."}
	}
	return nil
}

// current is what Zimbra holds: its commercial set, and the certificate deployed.
type current struct {
	// leaf: the first certificate of commercial.crt; nil when there is none.
	leaf *x509.Certificate
	// set: the commercial set, when it can be copied as a previous one and redeployed.
	set *certSet
	// keyMatches: commercial.key goes with commercial.crt. When not, a commercial request waits
	// for an authority (GenCSR), and a deployment loses it (§ 4.2).
	keyMatches bool
	// inService: the certificate of commercial.crt is the one deployed.
	inService bool
	// reason: why the commercial set cannot be copied.
	reason string
	// deployed: the first certificate of the proxy's copy; nil when it cannot be read.
	deployed *x509.Certificate
}

// current reads Zimbra's commercial set and the certificate deployed, and says whether the set is
// in service and can be copied (§ 4.2): its certificate is the one deployed, its key goes with
// it, and Zimbra can serve it now. What Zimbra's files lack is said in reason.
func (g *Gestures) current(now time.Time) current {
	var cur current
	if d, err := readCerts(g.deployedPath()); err == nil {
		cur.deployed = d[0]
	}
	dir := g.commercial()
	certs, err := readCerts(filepath.Join(dir, commercialCert))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		cur.reason = "No commercial set."
		return cur
	case err != nil:
		cur.reason = fmt.Sprintf("The commercial set is unreadable: %v.", err)
		return cur
	}
	cur.leaf = certs[0]
	key, err := readLimited(filepath.Join(dir, commercialKey))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		cur.reason = fmt.Sprintf("commercial.key is unreadable: %v.", err)
		return cur
	}
	cur.keyMatches = err == nil && keyMatches(key, cur.leaf)
	cur.inService = cur.deployed != nil && bytes.Equal(cur.deployed.Raw, cur.leaf.Raw)
	switch {
	case !cur.keyMatches:
		cur.reason = "commercial.key does not go with commercial.crt: a commercial request waits for an authority's answer."
	case !cur.inService:
		cur.reason = "The commercial certificate is not the one in service."
	}
	if cur.reason != "" {
		clear(key)
		return cur
	}
	chain, err := readCerts(filepath.Join(dir, commercialChain))
	if err != nil {
		clear(key)
		cur.reason = fmt.Sprintf("The commercial set's chain is unreadable: %v.", err)
		return cur
	}
	s := &certSet{leaf: cur.leaf, chain: chain, key: key}
	if err := checkSet(s, now); err != nil {
		s.clear()
		cur.reason = err.Error()
		return cur
	}
	cur.set = s
	return cur
}

// deploy is the gesture deployer (§ 4.2). The certificate is checked against the waiting key and
// its request first; then the set in service is copied as a previous one, when it can be; then the
// key goes to commercial.key and the set is deployed, going back on a failure. The waiting key is
// removed once deployed.
func (g *Gestures) deploy(ctx context.Context, req Request, now time.Time) Response {
	if !pendingID.MatchString(req.ID) {
		return failure(&Refusal{Message: "Unknown pending key."})
	}
	dir := filepath.Join(g.Store.Dir, pendingDir)
	key, err := readLimited(filepath.Join(dir, req.ID+".key"))
	if errors.Is(err, fs.ErrNotExist) {
		return failure(&Refusal{Message: "No key waits under this id: it was used, or its 24 h are over."})
	}
	if err != nil {
		return failure(fmt.Errorf("Gestures store: %w", err))
	}
	csrPEM, err := readLimited(filepath.Join(dir, req.ID+".csr"))
	if err != nil {
		clear(key)
		return failure(fmt.Errorf("Gestures store: this key's request: %w", err))
	}
	block, _ := pem.Decode(csrPEM)
	if block == nil || block.Type != "CERTIFICATE REQUEST" {
		clear(key)
		return failure(errors.New("Gestures store: this key's request is unreadable."))
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		clear(key)
		return failure(fmt.Errorf("Gestures store: this key's request: %w", err))
	}
	s := &certSet{key: key}
	defer s.clear()
	leaf, err := ParseCertificates([]byte(req.Certificate))
	if err != nil {
		return failure(err)
	}
	if len(leaf) != 1 {
		return failure(&Refusal{Message: "The certificate must come alone: its chain goes apart."})
	}
	if s.chain, err = ParseCertificates([]byte(req.Chain)); err != nil {
		return failure(err)
	}
	s.leaf = leaf[0]
	if !keyMatches(key, s.leaf) {
		return failure(&Refusal{Message: "The certificate does not carry this request's key."})
	}
	if err := checkNames(s.leaf, csr.DNSNames); err != nil {
		return failure(err)
	}
	if err := checkSet(s, now); err != nil {
		return failure(err)
	}
	cur := g.current(now)
	defer cur.set.clear()
	var previous string
	if cur.set != nil {
		if err := g.Store.keep(cur.set, now); err != nil {
			return failure(fmt.Errorf("Copying the set in service failed, and nothing is deployed: %w", err))
		}
		previous = Fingerprint(cur.set.leaf)
	}
	resp := g.install(ctx, s, cur.set)
	resp.Previous = previous
	if resp.OK {
		// Best effort: a key left there goes with the purge, 24 h at most.
		os.Remove(filepath.Join(dir, req.ID+".key"))
		os.Remove(filepath.Join(dir, req.ID+".csr"))
	}
	return resp
}

// checkNames: the certificate carries the names of its request, and no other name.
func checkNames(c *x509.Certificate, want []string) error {
	if len(c.IPAddresses)+len(c.EmailAddresses)+len(c.URIs) > 0 {
		return &Refusal{Message: "The certificate carries names other than DNS names."}
	}
	got := slices.Sorted(slices.Values(c.DNSNames))
	want = slices.Sorted(slices.Values(want))
	if !slices.Equal(got, want) {
		return &Refusal{Message: fmt.Sprintf("The certificate's names (%.300s) are not the request's (%.300s).", strings.Join(got, " "), strings.Join(want, " "))}
	}
	return nil
}

// revert is the gesture revenir (§ 4.4): a previous set goes back in service, if it is still valid
// 7 days and is not the certificate deployed. The set in service is copied as a previous one
// first, as deployer does, and the same going back follows a failure.
func (g *Gestures) revert(ctx context.Context, req Request, now time.Time) Response {
	if !fingerprintPattern.MatchString(req.Fingerprint) {
		return failure(&Refusal{Message: "Unreadable fingerprint: 64 lowercase hexadecimal digits."})
	}
	p, err := g.Store.loadPrevious(req.Fingerprint)
	if err != nil {
		return failure(err)
	}
	defer p.clear()
	if err := checkSet(p, now); err != nil {
		return failure(err)
	}
	if now.Add(revertMargin).After(p.leaf.NotAfter) {
		return failure(&Refusal{Message: fmt.Sprintf("The previous one expires on %s: within 7 days, it does not come back.", p.leaf.NotAfter.UTC().Format("2006-01-02 15:04 UTC"))})
	}
	cur := g.current(now)
	defer cur.set.clear()
	if cur.deployed != nil && Fingerprint(cur.deployed) == req.Fingerprint {
		return failure(&Refusal{Message: "This previous one is already the certificate in service: nothing is restored."})
	}
	var previous string
	if cur.set != nil {
		if err := g.Store.keepBut(cur.set, now, req.Fingerprint); err != nil {
			return failure(fmt.Errorf("Copying the set in service failed, and nothing is restored: %w", err))
		}
		previous = Fingerprint(cur.set.leaf)
	}
	resp := g.install(ctx, p, cur.set)
	resp.Previous = previous
	return resp
}

// install puts a set in service: its key in commercial.key, then `zmcertmgr deploycrt comm` with
// its certificate and its chain, always with their files (§ 4.2). On a failure it goes back,
// within RollbackBound: first the key commercial.key held, then the set that was in service when
// there is one, else the self-signed certificate in place (V5).
func (g *Gestures) install(ctx context.Context, s, back *certSet) Response {
	keyPath := filepath.Join(g.commercial(), commercialKey)
	old, mode, had, err := readKeyFile(keyPath)
	if err != nil {
		return failure(fmt.Errorf("commercial.key: %w; nothing is deployed.", err))
	}
	defer clear(old)
	if !had {
		mode = keyMode
	}
	tmp, err := os.MkdirTemp("", "gestes-")
	if err != nil {
		return failure(fmt.Errorf("Temporary directory: %w; nothing is deployed.", err))
	}
	defer os.RemoveAll(tmp)
	if err := replaceFile(keyPath, s.key, mode); err != nil {
		return failure(fmt.Errorf("commercial.key: %w; nothing is deployed.", err))
	}
	step := g.deploycrt(ctx, tmp, "a", s)
	if step.ok() {
		return Response{OK: true, Fingerprint: Fingerprint(s.leaf), Steps: []Step{step}}
	}
	resp := Response{Steps: []Step{step}, Rollback: &Rollback{To: RollbackSelf}}
	msg := fmt.Sprintf("The deployment failed (\"zmcertmgr deploycrt comm\", code %d).", step.Code)
	if back != nil {
		resp.Rollback = &Rollback{To: RollbackPrevious, Fingerprint: Fingerprint(back.leaf)}
	}
	if err := restoreKey(keyPath, old, mode, had); err != nil {
		resp.Error = msg + fmt.Sprintf(" commercial.key could not be put back (%v): nothing is restored.", err)
		return resp
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), RollbackBound)
	defer cancel()
	var b Step
	if back != nil {
		b = g.deploycrt(rctx, tmp, "b", back)
	} else {
		b = g.run(rctx, maxOutput, "zmcertmgr", "deploycrt", "self")
	}
	resp.Steps = append(resp.Steps, b)
	resp.Rollback.OK = b.ok()
	switch {
	case !b.ok():
		resp.Error = msg + fmt.Sprintf(" The return to the previous set failed too (\"%s\", code %d).", b.Command, b.Code)
	case back != nil:
		resp.Error = msg + " The set that was in service before is back."
	default:
		resp.Error = msg + " The self-signed certificate in place is back."
	}
	return resp
}

// deploycrt writes a set's certificate and chain to the gestures' private temporary directory,
// then runs `zmcertmgr deploycrt comm <certificate> <chain>`. The key is already in commercial.key.
func (g *Gestures) deploycrt(ctx context.Context, tmp, tag string, s *certSet) Step {
	cert := filepath.Join(tmp, tag+"-certificat.pem")
	chain := filepath.Join(tmp, tag+"-chaine.pem")
	err := os.WriteFile(cert, pemCerts(s.leaf), 0o600)
	if err == nil {
		err = os.WriteFile(chain, pemCerts(s.chain...), 0o600)
	}
	if err != nil {
		return Step{Command: "zmcertmgr deploycrt comm " + cert + " " + chain, Code: -1, Output: cleanOutput(note(nil, "not started: "+err.Error()), maxOutput)}
	}
	return g.run(ctx, maxOutput, "zmcertmgr", "deploycrt", "comm", cert, chain)
}

func pemCerts(certs ...*x509.Certificate) []byte {
	var b []byte
	for _, c := range certs {
		b = append(b, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})...)
	}
	return b
}

// readKeyFile reads commercial.key and its mode; had is false when there is none.
func readKeyFile(path string) (data []byte, mode fs.FileMode, had bool, err error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, false, nil
	}
	if err != nil {
		return nil, 0, false, err
	}
	if !fi.Mode().IsRegular() {
		return nil, 0, false, errors.New("it is not a file")
	}
	data, err = readLimited(path)
	return data, fi.Mode().Perm(), true, err
}

// replaceFile writes a file whole or not at all, in its mode: a temporary file beside it, synced,
// then renamed over it, then the directory synced.
func replaceFile(path string, data []byte, mode fs.FileMode) error {
	suffix, err := newID()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp := filepath.Join(dir, "."+filepath.Base(path)+"."+suffix)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return syncDir(dir)
}

// restoreKey puts back what commercial.key held, or removes it when there was none.
func restoreKey(path string, old []byte, mode fs.FileMode, had bool) error {
	if had {
		return replaceFile(path, old, mode)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return syncDir(filepath.Dir(path))
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
