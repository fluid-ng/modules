// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

// The order of a certificate (docs/admin/certificats.md, § 6.3): for names and a CSR the gestures
// made, the HTTP-01 challenges served by the challenge server behind defi.sock, the finalization,
// then the chain completed by its root (§ 4.3). Each step writes its line: when one cannot be
// written, the order stops there. Nothing here deploys: the certificate goes to deployer, or is
// thrown away after a dry run.

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	xacme "golang.org/x/crypto/acme"

	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

const (
	// issueTimeout bounds an order, its challenges included; the tokens are served as long.
	issueTimeout = 5 * time.Minute
	// SystemRoots is the system's store of authorities, as Ubuntu and Debian keep it for all, and as
	// Go reads it first. The chain is completed from it, and from the file of extra roots.
	SystemRoots = "/etc/ssl/certs/ca-certificates.crt"
)

// The steps of an order, in its lines.
const (
	StepOrder     = "order"
	StepChallenge = "challenge"
	StepFinalize  = "finalization"
	StepChain     = "chain"
)

// The reasons of a failed order, besides those of agent.go and compte.go.
const (
	ReasonNoAccount = "account"    // no account is registered for the environment
	ReasonGestures  = "actions"    // the gestures gave what the agent does not take
	ReasonChain     = "chain"      // the certificate, or its chain, is not what was asked
	ReasonFull      = "challenges" // the challenge server serves too many tokens already
)

// issued is a certificate the directory issued: the certificate, then its chain up to its root.
type issued struct {
	Cert        *x509.Certificate
	Chain       []*x509.Certificate // the intermediates, then the root
	Fingerprint string
}

// CertPEM and ChainPEM are what deployer takes.
func (c *issued) CertPEM() string { return pemOf([]*x509.Certificate{c.Cert}) }

// ChainPEM: the chain, without the certificate.
func (c *issued) ChainPEM() string { return pemOf(c.Chain) }

func pemOf(certs []*x509.Certificate) string {
	var b bytes.Buffer
	for _, c := range certs {
		_ = pem.Encode(&b, &pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
	}
	return b.String()
}

// issueError is why an order failed: the code and the reason of the console's refusal.
type issueError struct {
	status int
	reason string
	err    error
}

func (e *issueError) Error() string { return e.err.Error() }
func (e *issueError) Unwrap() error { return e.err }

func failed(status int, reason string, err error) *issueError {
	return &issueError{status: status, reason: reason, err: err}
}

// errUnwritten: a step's line could not be written; the order stops, and so does the agent.
var errUnwritten = failed(http.StatusServiceUnavailable, ReasonJournal,
	errors.New("the agent's journal is no longer written: the order stops there, and so does the agent"))

// order is one order under way, for the lines of its steps.
type order struct {
	a      *Agent
	q      *request
	action string
	env    string
	names  []string
}

// line writes a step's line: ok, or the error with its reason. It is errUnwritten when it cannot.
func (o *order) line(step string, start time.Time, names []string, cert, detail string, err error) error {
	e := o.q.event(o.action, step)
	e.Env, e.Names, e.Cert, e.Detail = o.env, names, cert, detail
	e.DurationMS = time.Since(start).Milliseconds()
	e.Result = ResultOK
	if ie, ok := o.a.cut(err); ok {
		err = ie
	}
	if err != nil {
		e.Result, e.Code = ResultError, ReasonACME
		var ie *issueError
		if errors.As(err, &ie) {
			e.Code = ie.reason
		}
		if e.Detail != "" {
			e.Detail += ": "
		}
		e.Detail += err.Error()
	}
	if o.a.Trace(e) != nil {
		return errUnwritten
	}
	return nil
}

// issue orders a certificate for names from env's directory, with the CSR the gesture request made,
// in PEM. The account must be registered: issue never makes an account key. The challenges are
// served by a.Challenges, and taken back at the end, whatever it is. The CSR and the certificate
// must carry exactly names, without case, order or repetition; the certificate, the CSR's key.
func (a *Agent) issue(ctx context.Context, q *request, action, env string, names []string, csrPEM string) (*issued, error) {
	ctx, cancel := context.WithTimeout(ctx, issueTimeout)
	defer cancel()
	o := &order{a: a, q: q, action: action, env: env, names: names}
	csr, err := readCSR(csrPEM, names)
	if err != nil {
		return nil, failed(http.StatusBadGateway, ReasonGestures, err)
	}
	c, err := a.orderClient(env)
	if err != nil {
		return nil, err
	}

	start := time.Now()
	ord, err := c.AuthorizeOrder(ctx, xacme.DomainIDs(names...))
	detail := ""
	if err == nil {
		// An authorization for a name that is not the order's, or twice for one, is refused by
		// authorize: no count to check here.
		detail = "order " + ord.URI
	} else {
		err = failed(http.StatusBadGateway, ReasonACME, acmeError(err))
	}
	if werr := o.line(StepOrder, start, names, "", detail, err); werr != nil {
		return nil, werr
	}
	if err != nil {
		return nil, err
	}

	if err := o.challenges(ctx, c, ord); err != nil {
		return nil, err
	}

	start = time.Now()
	cert, chainGiven, certURL, err := o.finalize(ctx, c, ord, csr)
	fp, detail := "", ""
	if cert != nil {
		fp = acmegestes.Fingerprint(cert)
		detail = fmt.Sprintf("certificate %s, valid until %s", certURL, cert.NotAfter.UTC().Format(time.DateOnly))
	}
	if werr := o.line(StepFinalize, start, names, fp, detail, err); werr != nil {
		return nil, werr
	}
	if err != nil {
		return nil, err
	}

	start = time.Now()
	full, err := a.complete(append([]*x509.Certificate{cert}, chainGiven...))
	detail = ""
	if err == nil {
		detail = fmt.Sprintf("%d certificates, root \"%s\"", len(full), full[len(full)-1].Subject)
	}
	if werr := o.line(StepChain, start, names, fp, detail, err); werr != nil {
		return nil, werr
	}
	if err != nil {
		return nil, err
	}
	return &issued{Cert: cert, Chain: full[1:], Fingerprint: fp}, nil
}

// orderClient is a client of env's directory with the account's key and its URL as kid: no lookup
// of the account at the CA.
func (a *Agent) orderClient(env string) (*xacme.Client, error) {
	st, err := a.Store.Load()
	if err != nil {
		return nil, failed(http.StatusInternalServerError, ReasonState, err)
	}
	acct, ok := st.Accounts[env]
	if !ok {
		return nil, failed(http.StatusConflict, ReasonNoAccount,
			fmt.Errorf("no account is registered for the %s environment: the terms must be accepted first", env))
	}
	key, err := a.Store.accountKeyOf(env)
	if err != nil {
		return nil, failed(http.StatusInternalServerError, ReasonState, err)
	}
	c, err := a.CA.Client(env, key)
	if err != nil {
		return nil, failed(http.StatusInternalServerError, ReasonState, err)
	}
	c.KID = xacme.KeyID(acct.URL)
	return c, nil
}

// accountKeyOf reads env's account key, which must exist: unlike AccountKey, it never makes one.
func (s *StateStore) accountKeyOf(env string) (*ecdsa.PrivateKey, error) {
	if _, err := (Directories{}).URL(env); err != nil {
		return nil, err
	}
	if err := stateDir(s.Dir); err != nil {
		return nil, err
	}
	key, err := readKey(filepath.Join(s.Dir, keyFile(env)))
	if err != nil {
		return nil, fmt.Errorf("account %s is registered, but its key cannot be read: %w", env, err)
	}
	return key, nil
}

// challenges answers the authorizations of ord: a valid one needs nothing; for a pending one, the
// key authorization of its http-01 challenge is served for its name alone, then the challenge is
// accepted. All accepted, each is waited for. The tokens are taken back on return.
func (o *order) challenges(ctx context.Context, c *xacme.Client, ord *xacme.Order) error {
	ttl := issueTimeout
	if d, ok := ctx.Deadline(); ok {
		ttl = time.Until(d)
	}
	var served []string
	defer func() {
		for _, tok := range served {
			o.a.Challenges.Remove(tok)
		}
	}()
	type wait struct {
		name, url string
		start     time.Time
	}
	var waits []wait
	seen := map[string]bool{}
	for _, u := range ord.AuthzURLs {
		start := time.Now()
		z, err := c.GetAuthorization(ctx, u)
		name := ""
		if err != nil {
			err = failed(http.StatusBadGateway, ReasonACME, acmeError(err))
		} else {
			name = strings.ToLower(z.Identifier.Value)
			err = o.authorize(ctx, c, z, ttl, seen, &served)
		}
		switch {
		case err != nil:
			if werr := o.line(StepChallenge, start, nameList(name), "", name, err); werr != nil {
				return werr
			}
			return err
		case z.Status == xacme.StatusValid:
			if werr := o.line(StepChallenge, start, nameList(name), "", name+": already validated", nil); werr != nil {
				return werr
			}
		default:
			waits = append(waits, wait{name: name, url: z.URI, start: start})
		}
	}
	for _, w := range waits {
		_, err := c.WaitAuthorization(ctx, w.url)
		detail := w.name + ": validated"
		if err != nil {
			detail, err = w.name, challengeError(w.name, err)
		}
		if werr := o.line(StepChallenge, w.start, nameList(w.name), "", detail, err); werr != nil {
			return werr
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// authorize checks an authorization, and when it is pending, serves and accepts its http-01
// challenge. Its name must be one of the order's, once.
func (o *order) authorize(ctx context.Context, c *xacme.Client, z *xacme.Authorization, ttl time.Duration,
	seen map[string]bool, served *[]string) error {
	name := strings.ToLower(z.Identifier.Value)
	if z.Identifier.Type != "dns" || seen[name] || !slices.ContainsFunc(o.names, func(n string) bool { return strings.EqualFold(n, name) }) {
		return failed(http.StatusBadGateway, ReasonACME, fmt.Errorf("the authority asks for an authorization for \"%s\", which is not a name of the order", z.Identifier.Value))
	}
	seen[name] = true
	switch z.Status {
	case xacme.StatusValid:
		return nil
	case xacme.StatusPending:
	default:
		return failed(http.StatusBadGateway, ReasonACME, fmt.Errorf("the authorization of %s is %s", name, z.Status))
	}
	i := slices.IndexFunc(z.Challenges, func(ch *xacme.Challenge) bool { return ch.Type == "http-01" })
	if i < 0 {
		return failed(http.StatusBadGateway, ReasonACME, fmt.Errorf("the authority offers no http-01 challenge for %s", name))
	}
	ch := z.Challenges[i]
	value, err := c.HTTP01ChallengeResponse(ch.Token)
	if err != nil {
		return failed(http.StatusInternalServerError, ReasonState, err)
	}
	if !o.a.Challenges.Put(ch.Token, value, []string{name}, ttl) {
		return failed(http.StatusServiceUnavailable, ReasonFull, fmt.Errorf("the challenge of %s cannot be served: unreadable token, or too many challenges under way", name))
	}
	*served = append(*served, ch.Token)
	if _, err := c.Accept(ctx, ch); err != nil {
		return failed(http.StatusBadGateway, ReasonACME, acmeError(err))
	}
	return nil
}

// challengeError says why a challenge failed: what the CA reports, clipped.
func challengeError(name string, err error) error {
	var ae *xacme.AuthorizationError
	if errors.As(err, &ae) {
		var why []string
		for _, e := range ae.Errors {
			var x *xacme.Error
			if errors.As(e, &x) {
				why = append(why, clipText(x.Detail, 300))
			}
		}
		if len(why) == 0 {
			why = []string{"no detail"}
		}
		return failed(http.StatusBadGateway, ReasonACME, fmt.Errorf("the authority refuses the challenge of %s: %s", name, strings.Join(why, "; ")))
	}
	return failed(http.StatusBadGateway, ReasonACME, acmeError(err))
}

// finalize waits for the order to be ready, finalizes it with the CSR, and checks what comes back:
// the CSR's key, the order's names, valid now, made for a server.
func (o *order) finalize(ctx context.Context, c *xacme.Client, ord *xacme.Order, csr *x509.CertificateRequest) (*x509.Certificate, []*x509.Certificate, string, error) {
	// WaitOrder gives the order its URL when the CA's answer has none: CreateCertFromOrder needs it.
	ready, err := c.WaitOrder(ctx, ord.URI)
	if err != nil {
		return nil, nil, "", failed(http.StatusBadGateway, ReasonACME, acmeError(err))
	}
	ders, certURL, err := c.CreateCertFromOrder(ctx, ready, csr.Raw, true)
	if err != nil {
		return nil, nil, "", failed(http.StatusBadGateway, ReasonACME, acmeError(err))
	}
	var certs []*x509.Certificate
	for _, der := range ders {
		x, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, nil, certURL, failed(http.StatusBadGateway, ReasonChain, fmt.Errorf("a certificate returned is unreadable: %w", err))
		}
		certs = append(certs, x)
	}
	if len(certs) == 0 {
		return nil, nil, certURL, failed(http.StatusBadGateway, ReasonChain, errors.New("the authority returns no certificate"))
	}
	cert := certs[0]
	if err := checkIssued(cert, csr, o.names, time.Now()); err != nil {
		return cert, nil, certURL, failed(http.StatusBadGateway, ReasonChain, err)
	}
	return cert, certs[1:], certURL, nil
}

// checkIssued: the certificate carries the CSR's key and exactly names, is valid at now, and is made
// for a server.
func checkIssued(cert *x509.Certificate, csr *x509.CertificateRequest, names []string, now time.Time) error {
	pub, ok := cert.PublicKey.(interface{ Equal(crypto.PublicKey) bool })
	if !ok || !pub.Equal(csr.PublicKey) {
		return errors.New("the certificate returned does not carry the request's key")
	}
	if sameSet(cert.DNSNames) != sameSet(names) || len(cert.IPAddresses)+len(cert.EmailAddresses)+len(cert.URIs) > 0 {
		return fmt.Errorf("the certificate returned carries %s, not the order's names", strings.Join(cert.DNSNames, ", "))
	}
	if now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
		return fmt.Errorf("the certificate returned is not valid now (from %s to %s)",
			cert.NotBefore.UTC().Format(time.RFC3339), cert.NotAfter.UTC().Format(time.RFC3339))
	}
	if !slices.Contains(cert.ExtKeyUsage, x509.ExtKeyUsageServerAuth) {
		return errors.New("the certificate returned is not made for a server (serverAuth)")
	}
	return nil
}

// complete adds the root to what the CA gave, from the system's store and the file of extra roots,
// read now: an update of the store counts without a restart.
func (a *Agent) complete(chain []*x509.Certificate) ([]*x509.Certificate, error) {
	system := a.CA.SystemStore
	if system == "" {
		system = SystemRoots
	}
	roots, err := acmegestes.ReadRoots(system)
	if err != nil {
		return nil, failed(http.StatusInternalServerError, ReasonState, fmt.Errorf("authorities store: %w", err))
	}
	if f := a.CA.Dirs.RootsFile; f != "" {
		more, err := acmegestes.ReadRoots(f)
		if err != nil {
			return nil, failed(http.StatusInternalServerError, ReasonState, fmt.Errorf("extra roots: %w", err))
		}
		roots = append(roots, more...)
	}
	full, err := acmegestes.CompleteChain(chain, roots, time.Now())
	if err != nil {
		return nil, failed(http.StatusBadGateway, ReasonChain, err)
	}
	return full, nil
}

// readCSR reads the CSR of demande: one CERTIFICATE REQUEST block, signed, for exactly names.
func readCSR(text string, names []string) (*x509.CertificateRequest, error) {
	block, rest := pem.Decode([]byte(text))
	if block == nil || block.Type != "CERTIFICATE REQUEST" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("the gestures' request is not a single CSR in PEM")
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil || csr.CheckSignature() != nil {
		return nil, errors.New("the gestures' CSR is unreadable, or its signature is wrong")
	}
	if sameSet(csr.DNSNames) != sameSet(names) || len(csr.IPAddresses)+len(csr.EmailAddresses)+len(csr.URIs) > 0 {
		return nil, fmt.Errorf("the gestures' CSR carries %s, not the order's names", strings.Join(csr.DNSNames, ", "))
	}
	return csr, nil
}

func nameList(name string) []string {
	if name == "" {
		return nil
	}
	return []string{name}
}
