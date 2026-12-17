// SPDX-License-Identifier: AGPL-3.0-or-later

// Package acmetest is a fake ACME server (RFC 8555) for the tests of the agent, in TLS on a loopback
// address: the directory, the nonces, the accounts, and the orders with their authorizations,
// HTTP-01 challenges, finalization and certificate. It checks what a CA checks of a request (the JWS
// signature, the nonce, the URL, the account), so that a test sees the agent sign with the account's
// key. A challenge is validated by a function the test gives, in the process: no network. The
// certificates are issued by an intermediate of a root of the server's own. Only the tests import it.
package acmetest

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Registration is one request to newAccount, as the server read it.
type Registration struct {
	Key         string // the account key, its coordinates in base64url
	Contact     []string
	TermsAgreed bool
	Existing    bool // onlyReturnExisting
	Status      int  // what the server answered
	UserAgent   string
}

// Order is one order, as the server holds it.
type Order struct {
	Account     string   // the account's URL
	Names       []string // its identifiers, in order
	CSRNames    []string // the names of the CSR it was finalized with
	Status      string
	Certificate []byte // the leaf issued, in DER
}

type authz struct {
	order  int
	name   string
	token  string
	status string
	detail string // why it is invalid
	polls  int    // answers "pending" this many times more after the challenge
}

// Server is the fake CA.
type Server struct {
	*httptest.Server

	mu       sync.Mutex
	terms    string
	accounts map[string]string // key → account URL
	keys     map[string]string // account URL → key
	nonces   map[string]bool
	next     int
	regs     []Registration
	gets     map[string]int // requests by path
	fail     map[string]problem
	newAcct  string // the newAccount URL the directory gives, when set
	hook     func(path string)

	orders   []*Order
	authzs   map[string]*authz // "<order>-<i>" → authorization
	valid    map[string]bool   // names whose authorization is already valid
	noHTTP   map[string]bool   // names offered dns-01 only
	rename   map[string]string // name → the name its authorization claims
	polls    int
	validate func(name, token string) (string, error)
	leaf     func(*x509.Certificate) crypto.PublicKey
	withRoot bool

	root, inter *x509.Certificate
	interKey    *ecdsa.PrivateKey
}

type problem struct {
	status       int
	kind, detail string
}

// TermsURL is the terms the server starts with.
const TermsURL = "https://ca.example/conditions-v1.pdf"

// New starts a server, closed at the test's end.
func New(t interface {
	Helper()
	Cleanup(func())
	Fatal(...any)
}) *Server {
	t.Helper()
	s := &Server{terms: TermsURL, accounts: map[string]string{}, keys: map[string]string{}, nonces: map[string]bool{},
		gets: map[string]int{}, fail: map[string]problem{}, authzs: map[string]*authz{}, valid: map[string]bool{},
		noHTTP: map[string]bool{}, rename: map[string]string{}}
	if err := s.issuers(); err != nil {
		t.Fatal(err)
	}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

// issuers makes the root and the intermediate that issue the certificates.
func (s *Server) issuers() error {
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	s.interKey, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	now := time.Now()
	ca := func(serial int64, cn string) *x509.Certificate {
		return &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: cn},
			NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true,
			KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	}
	rootT := ca(1, "acmetest root")
	der, err := x509.CreateCertificate(rand.Reader, rootT, rootT, rootKey.Public(), rootKey)
	if err != nil {
		return err
	}
	if s.root, err = x509.ParseCertificate(der); err != nil {
		return err
	}
	der, err = x509.CreateCertificate(rand.Reader, ca(2, "acmetest intermediate"), s.root, s.interKey.Public(), rootKey)
	if err != nil {
		return err
	}
	s.inter, err = x509.ParseCertificate(der)
	return err
}

// Directory is the directory's URL.
func (s *Server) Directory() string { return s.URL + "/dir" }

// Roots: the authority of the server's certificate.
func (s *Server) Roots() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(s.Certificate())
	return p
}

// RootsPEM: the same, in PEM, for a file of extra roots.
func (s *Server) RootsPEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
}

// IssuerRoot is the root of the certificates the server issues, and IssuerRootPEM the same in PEM.
func (s *Server) IssuerRoot() *x509.Certificate { return s.root }

// IssuerRootPEM is IssuerRoot in PEM.
func (s *Server) IssuerRootPEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.root.Raw})
}

// Intermediate is the intermediate that signs the certificates.
func (s *Server) Intermediate() *x509.Certificate { return s.inter }

// SetTerms changes the terms; "" gives none.
func (s *Server) SetTerms(u string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.terms = u
}

// Fail makes path ("/dir", "/nonce", "/new-account", "/new-order", or the path of an order,
// authorization, challenge, finalization or certificate, such as "/finalize/1") answer a problem,
// until Fail(path, 0, "", "").
func (s *Server) Fail(path string, status int, kind, detail string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if status == 0 {
		delete(s.fail, path)
		return
	}
	s.fail[path] = problem{status, kind, detail}
}

// SetNewAccount makes the directory give u as its newAccount URL.
func (s *Server) SetNewAccount(u string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.newAcct = u
}

// SetValidator gives how a challenge is validated: f returns what the name serves under the token.
func (s *Server) SetValidator(f func(name, token string) (string, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.validate = f
}

// SetValid makes the authorization of name valid from the start: no challenge to answer.
func (s *Server) SetValid(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.valid[name] = true
}

// SetNoHTTP01 makes the authorization of name offer dns-01 only.
func (s *Server) SetNoHTTP01(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noHTTP[name] = true
}

// SetAuthzName makes the authorization of name claim other, as a CA that errs would.
func (s *Server) SetAuthzName(name, other string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rename[name] = other
}

// SetPolls makes each authorization answer "pending" n times after its challenge, before its result.
func (s *Server) SetPolls(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.polls = n
}

// SetLeaf lets f change the template of the certificates issued, and give the public key they carry;
// nil keeps that of the CSR.
func (s *Server) SetLeaf(f func(*x509.Certificate) crypto.PublicKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.leaf = f
}

// SetChainWithRoot makes the certificate's chain end with the root, as some CAs do.
func (s *Server) SetChainWithRoot(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.withRoot = on
}

// Registrations: the requests to newAccount, in order.
func (s *Server) Registrations() []Registration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Registration(nil), s.regs...)
}

// Orders: the orders, in order.
func (s *Server) Orders() []Order {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Order, len(s.orders))
	for i, o := range s.orders {
		out[i] = *o
		out[i].Status = s.orderStatus(i + 1)
	}
	return out
}

// Requests: how many requests path received.
func (s *Server) Requests(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gets[path]
}

func (s *Server) nonce() string {
	s.next++
	n := "nonce-" + strconv.Itoa(s.next)
	s.nonces[n] = true
	return n
}

// SetHook makes f called with the path of each request, before its answer.
func (s *Server) SetHook(f func(path string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hook = f
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	hook := s.hook
	s.mu.Unlock()
	if hook != nil {
		hook(r.URL.Path)
	}
	if strings.HasPrefix(r.URL.Path, "/chal/") && r.Method == http.MethodPost {
		// The validation calls the test's function, outside the lock.
		s.challenge(w, r)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.begin(w, r) {
		return
	}
	switch path := r.URL.Path; {
	case path == "/dir" && r.Method == http.MethodGet:
		newAcct := s.newAcct
		if newAcct == "" {
			newAcct = s.URL + "/new-account"
		}
		dir := map[string]any{"newNonce": s.URL + "/nonce", "newAccount": newAcct, "newOrder": s.URL + "/new-order",
			"revokeCert": s.URL + "/revoke", "keyChange": s.URL + "/key-change"}
		if s.terms != "" {
			dir["meta"] = map[string]any{"termsOfService": s.terms}
		}
		writeJSON(w, http.StatusOK, dir)
	case path == "/nonce" && (r.Method == http.MethodHead || r.Method == http.MethodGet):
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
	case path == "/new-account" && r.Method == http.MethodPost:
		s.newAccount(w, r)
	case r.Method != http.MethodPost:
		s.problem(w, http.StatusMethodNotAllowed, "malformed", "POST expected")
	case path == "/new-order":
		s.newOrder(w, r)
	case strings.HasPrefix(path, "/order/"):
		s.getOrder(w, r)
	case strings.HasPrefix(path, "/authz/"):
		s.getAuthz(w, r)
	case strings.HasPrefix(path, "/finalize/"):
		s.finalize(w, r)
	case strings.HasPrefix(path, "/cert/"):
		s.getCert(w, r)
	default:
		s.problem(w, http.StatusNotFound, "malformed", "nothing here")
	}
}

// begin counts the request, gives a nonce, and answers a problem set by Fail. It is false then.
func (s *Server) begin(w http.ResponseWriter, r *http.Request) bool {
	s.gets[r.URL.Path]++
	w.Header().Set("Replay-Nonce", s.nonce())
	if p, ok := s.fail[r.URL.Path]; ok {
		s.problem(w, p.status, p.kind, p.detail)
		return false
	}
	return true
}

func (s *Server) newAccount(w http.ResponseWriter, r *http.Request) {
	key, payload, err := s.verify(r, "")
	if err != nil {
		s.problem(w, http.StatusBadRequest, "malformed", err.Error())
		return
	}
	var req struct {
		TermsAgreed bool     `json:"termsOfServiceAgreed"`
		Contact     []string `json:"contact"`
		Existing    bool     `json:"onlyReturnExisting"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		s.problem(w, http.StatusBadRequest, "malformed", "payload unreadable")
		return
	}
	reg := Registration{Key: key, Contact: req.Contact, TermsAgreed: req.TermsAgreed, Existing: req.Existing,
		UserAgent: r.UserAgent()}
	acct, known := s.accounts[key]
	switch {
	case known:
		reg.Status = http.StatusOK
	case req.Existing:
		reg.Status = http.StatusBadRequest
	case s.terms != "" && !req.TermsAgreed:
		reg.Status = http.StatusForbidden
	default:
		reg.Status = http.StatusCreated
		acct = s.URL + "/acct/" + strconv.Itoa(len(s.accounts)+1)
		s.accounts[key] = acct
		s.keys[acct] = key
	}
	s.regs = append(s.regs, reg)
	switch reg.Status {
	case http.StatusBadRequest:
		s.problem(w, reg.Status, "accountDoesNotExist", "no account for this key")
	case http.StatusForbidden:
		s.problem(w, reg.Status, "userActionRequired", "the terms are not accepted")
	default:
		w.Header().Set("Location", acct)
		writeJSON(w, reg.Status, map[string]any{"status": "valid", "contact": req.Contact, "orders": acct + "/orders"})
	}
}

// account verifies a request signed with an account's kid, and returns the account and the payload.
func (s *Server) account(w http.ResponseWriter, r *http.Request) (string, []byte, bool) {
	acct, payload, err := s.verify(r, "kid")
	if err != nil {
		s.problem(w, http.StatusUnauthorized, "unauthorized", err.Error())
		return "", nil, false
	}
	return acct, payload, true
}

func (s *Server) newOrder(w http.ResponseWriter, r *http.Request) {
	acct, payload, ok := s.account(w, r)
	if !ok {
		return
	}
	var req struct {
		Identifiers []struct{ Type, Value string } `json:"identifiers"`
	}
	if err := json.Unmarshal(payload, &req); err != nil || len(req.Identifiers) == 0 {
		s.problem(w, http.StatusBadRequest, "malformed", "unreadable identifiers")
		return
	}
	o := &Order{Account: acct}
	n := len(s.orders) + 1
	for i, id := range req.Identifiers {
		if id.Type != "dns" {
			s.problem(w, http.StatusBadRequest, "unsupportedIdentifier", "dns only")
			return
		}
		o.Names = append(o.Names, id.Value)
		var tok [32]byte
		if _, err := rand.Read(tok[:]); err != nil {
			s.problem(w, http.StatusInternalServerError, "serverInternal", err.Error())
			return
		}
		a := &authz{order: n, name: id.Value, token: base64.RawURLEncoding.EncodeToString(tok[:]), status: "pending"}
		if s.valid[id.Value] {
			a.status = "valid"
		}
		if other, ok := s.rename[id.Value]; ok {
			a.name = other
		}
		s.authzs[strconv.Itoa(n)+"-"+strconv.Itoa(i)] = a
	}
	s.orders = append(s.orders, o)
	w.Header().Set("Location", s.URL+"/order/"+strconv.Itoa(n))
	writeJSON(w, http.StatusCreated, s.orderJSON(n))
}

// orderOf reads the order's number at the end of the path.
func (s *Server) orderOf(w http.ResponseWriter, r *http.Request, prefix, acct string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, prefix))
	if err != nil || n < 1 || n > len(s.orders) {
		s.problem(w, http.StatusNotFound, "malformed", "no order")
		return 0, false
	}
	if s.orders[n-1].Account != acct {
		s.problem(w, http.StatusUnauthorized, "unauthorized", "order of another account")
		return 0, false
	}
	return n, true
}

func (s *Server) getOrder(w http.ResponseWriter, r *http.Request) {
	acct, _, ok := s.account(w, r)
	if !ok {
		return
	}
	if n, ok := s.orderOf(w, r, "/order/", acct); ok {
		writeJSON(w, http.StatusOK, s.orderJSON(n))
	}
}

func (s *Server) orderAuthzs(n int) []string {
	var ids []string
	for id, a := range s.authzs {
		if a.order == n {
			ids = append(ids, id)
		}
	}
	slices.SortFunc(ids, func(a, b string) int {
		i, _ := strconv.Atoi(a[strings.IndexByte(a, '-')+1:])
		j, _ := strconv.Atoi(b[strings.IndexByte(b, '-')+1:])
		return i - j
	})
	return ids
}

func (s *Server) orderStatus(n int) string {
	if s.orders[n-1].Certificate != nil {
		return "valid"
	}
	ready := true
	for _, id := range s.orderAuthzs(n) {
		switch s.authzs[id].status {
		case "invalid":
			return "invalid"
		case "valid":
		default:
			ready = false
		}
	}
	if ready {
		return "ready"
	}
	return "pending"
}

func (s *Server) orderJSON(n int) map[string]any {
	o := s.orders[n-1]
	var ids []map[string]string
	for _, name := range o.Names {
		ids = append(ids, map[string]string{"type": "dns", "value": name})
	}
	var authzs []string
	for _, id := range s.orderAuthzs(n) {
		authzs = append(authzs, s.URL+"/authz/"+id)
	}
	v := map[string]any{"status": s.orderStatus(n), "identifiers": ids, "authorizations": authzs,
		"finalize": s.URL + "/finalize/" + strconv.Itoa(n), "expires": time.Now().Add(time.Hour).Format(time.RFC3339)}
	if o.Certificate != nil {
		v["certificate"] = s.URL + "/cert/" + strconv.Itoa(n)
	}
	return v
}

// authzOf finds the authorization at the end of the path, of acct's order.
func (s *Server) authzOf(w http.ResponseWriter, r *http.Request, prefix, acct string) (string, *authz, bool) {
	id := strings.TrimPrefix(r.URL.Path, prefix)
	a, ok := s.authzs[id]
	if !ok {
		s.problem(w, http.StatusNotFound, "malformed", "no authorization")
		return "", nil, false
	}
	if s.orders[a.order-1].Account != acct {
		s.problem(w, http.StatusUnauthorized, "unauthorized", "authorization of another account")
		return "", nil, false
	}
	return id, a, true
}

func (s *Server) getAuthz(w http.ResponseWriter, r *http.Request) {
	acct, _, ok := s.account(w, r)
	if !ok {
		return
	}
	id, a, ok := s.authzOf(w, r, "/authz/", acct)
	if !ok {
		return
	}
	status := a.status
	if a.polls > 0 {
		a.polls--
		status = "pending"
		w.Header().Set("Retry-After", "1")
	}
	writeJSON(w, http.StatusOK, s.authzJSON(id, a, status))
}

func (s *Server) authzJSON(id string, a *authz, status string) map[string]any {
	chal := map[string]any{"type": "http-01", "url": s.URL + "/chal/" + id, "token": a.token, "status": status}
	if s.noHTTP[a.name] {
		chal["type"] = "dns-01"
	}
	if status == "invalid" {
		chal["error"] = map[string]any{"type": "urn:ietf:params:acme:error:unauthorized", "detail": a.detail,
			"status": http.StatusForbidden}
	}
	return map[string]any{"status": status, "identifier": map[string]string{"type": "dns", "value": a.name},
		"challenges": []any{chal}, "expires": time.Now().Add(time.Hour).Format(time.RFC3339)}
}

// challenge validates an HTTP-01 challenge by the test's function, which must serve the key
// authorization: the token, a dot, and the thumbprint of the account's key (RFC 8555, § 8.3).
func (s *Server) challenge(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	if !s.begin(w, r) {
		s.mu.Unlock()
		return
	}
	acct, _, ok := s.account(w, r)
	if !ok {
		s.mu.Unlock()
		return
	}
	id, a, ok := s.authzOf(w, r, "/chal/", acct)
	if !ok {
		s.mu.Unlock()
		return
	}
	if s.noHTTP[a.name] {
		s.problem(w, http.StatusBadRequest, "malformed", "no http-01 challenge")
		s.mu.Unlock()
		return
	}
	want := a.token + "." + thumbprint(s.keys[acct])
	validate, name, tok := s.validate, a.name, a.token
	s.mu.Unlock()

	got, err := "", fmt.Errorf("no validator")
	if validate != nil {
		got, err = validate(name, tok)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if a.status == "pending" {
		switch {
		case err != nil:
			a.status, a.detail = "invalid", fmt.Sprintf("%s: %v", name, err)
		case got != want:
			a.status, a.detail = "invalid", fmt.Sprintf("%s: response %q", name, got)
		default:
			a.status = "valid"
		}
		a.polls = s.polls
	}
	writeJSON(w, http.StatusOK, s.authzJSON(id, a, a.status)["challenges"].([]any)[0])
}

func (s *Server) finalize(w http.ResponseWriter, r *http.Request) {
	acct, payload, ok := s.account(w, r)
	if !ok {
		return
	}
	n, ok := s.orderOf(w, r, "/finalize/", acct)
	if !ok {
		return
	}
	o := s.orders[n-1]
	if st := s.orderStatus(n); st != "ready" {
		s.problem(w, http.StatusForbidden, "orderNotReady", "order "+st)
		return
	}
	var req struct{ CSR string }
	der, err := []byte(nil), json.Unmarshal(payload, &req)
	if err == nil {
		der, err = base64.RawURLEncoding.DecodeString(req.CSR)
	}
	csr, err2 := x509.ParseCertificateRequest(der)
	if err != nil || err2 != nil || csr.CheckSignature() != nil {
		s.problem(w, http.StatusBadRequest, "badCSR", "CSR unreadable")
		return
	}
	if !sameNames(csr.DNSNames, o.Names) {
		s.problem(w, http.StatusBadRequest, "badCSR", "the CSR's names are not the order's")
		return
	}
	now := time.Now()
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(int64(1000 + n)), Subject: pkix.Name{CommonName: o.Names[0]},
		DNSNames: csr.DNSNames, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(6 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true}
	pub := csr.PublicKey
	if s.leaf != nil {
		if p := s.leaf(tmpl); p != nil {
			pub = p
		}
	}
	cert, err := x509.CreateCertificate(rand.Reader, tmpl, s.inter, pub, s.interKey)
	if err != nil {
		s.problem(w, http.StatusInternalServerError, "serverInternal", err.Error())
		return
	}
	o.CSRNames, o.Certificate = csr.DNSNames, cert
	w.Header().Set("Location", s.URL+"/order/"+strconv.Itoa(n))
	writeJSON(w, http.StatusOK, s.orderJSON(n))
}

func (s *Server) getCert(w http.ResponseWriter, r *http.Request) {
	acct, _, ok := s.account(w, r)
	if !ok {
		return
	}
	n, ok := s.orderOf(w, r, "/cert/", acct)
	if !ok {
		return
	}
	o := s.orders[n-1]
	if o.Certificate == nil {
		s.problem(w, http.StatusNotFound, "malformed", "no certificate")
		return
	}
	out := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: o.Certificate})
	out = append(out, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.inter.Raw})...)
	if s.withRoot {
		out = append(out, s.IssuerRootPEM()...)
	}
	w.Header().Set("Content-Type", "application/pem-certificate-chain")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}

func sameNames(a, b []string) bool {
	lower := func(n []string) []string {
		out := make([]string, len(n))
		for i, x := range n {
			out[i] = strings.ToLower(x)
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	return slices.Equal(lower(a), lower(b))
}

// thumbprint is the JWK thumbprint of a key given by its coordinates (RFC 7638).
func thumbprint(key string) string {
	x, y, _ := strings.Cut(key, ".")
	sum := sha256.Sum256([]byte(`{"crv":"P-256","kty":"EC","x":"` + x + `","y":"` + y + `"}`))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// verify checks a JWS: ES256, a nonce the server gave, and the URL of the request. With by "", it is
// signed with a JWK, as for newAccount, and verify returns the key; with "kid", with the kid of a
// known account, and verify returns the account's URL. The payload comes with them.
func (s *Server) verify(r *http.Request, by string) (string, []byte, error) {
	if ct := r.Header.Get("Content-Type"); ct != "application/jose+json" {
		return "", nil, fmt.Errorf("Content-Type %q", ct)
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil {
		return "", nil, err
	}
	var jws struct{ Protected, Payload, Signature string }
	if err := json.Unmarshal(b, &jws); err != nil {
		return "", nil, fmt.Errorf("JWS unreadable")
	}
	hb, err1 := base64.RawURLEncoding.DecodeString(jws.Protected)
	payload, err2 := base64.RawURLEncoding.DecodeString(jws.Payload)
	sig, err3 := base64.RawURLEncoding.DecodeString(jws.Signature)
	if err1 != nil || err2 != nil || err3 != nil || len(sig) != 64 {
		return "", nil, fmt.Errorf("JWS badly encoded")
	}
	var h struct {
		Alg, Nonce, URL, KID string
		JWK                  *struct{ Kty, Crv, X, Y string }
	}
	if err := json.Unmarshal(hb, &h); err != nil {
		return "", nil, fmt.Errorf("protected header unreadable")
	}
	var key string
	switch by {
	case "":
		if h.JWK == nil || h.KID != "" {
			return "", nil, fmt.Errorf("protected header without jwk")
		}
		key = h.JWK.X + "." + h.JWK.Y
		if h.JWK.Kty != "EC" || h.JWK.Crv != "P-256" {
			return "", nil, fmt.Errorf("key %s %s", h.JWK.Kty, h.JWK.Crv)
		}
	default:
		if h.JWK != nil || h.KID == "" || s.keys[h.KID] == "" {
			return "", nil, fmt.Errorf("unknown kid %q", h.KID)
		}
		key = s.keys[h.KID]
	}
	if !s.nonces[h.Nonce] {
		return "", nil, fmt.Errorf("nonce %q unknown or already taken", h.Nonce)
	}
	delete(s.nonces, h.Nonce)
	if h.URL != s.URL+r.URL.Path {
		return "", nil, fmt.Errorf("url %q", h.URL)
	}
	xs, ys, _ := strings.Cut(key, ".")
	x, errX := base64.RawURLEncoding.DecodeString(xs)
	y, errY := base64.RawURLEncoding.DecodeString(ys)
	if h.Alg != "ES256" || errX != nil || errY != nil || len(x) != 32 || len(y) != 32 {
		return "", nil, fmt.Errorf("key %s", h.Alg)
	}
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, x...), y...))
	if err != nil {
		return "", nil, err
	}
	digest := sha256.Sum256([]byte(jws.Protected + "." + jws.Payload))
	if !ecdsa.Verify(pub, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		return "", nil, fmt.Errorf("wrong signature")
	}
	if by == "" {
		return key, payload, nil
	}
	return h.KID, payload, nil
}

func (s *Server) problem(w http.ResponseWriter, status int, kind, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "urn:ietf:params:acme:error:" + kind, "detail": detail,
		"status": status})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
