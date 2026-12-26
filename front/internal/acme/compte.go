// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

// The ACME account, one per environment (docs/admin/certificats.md, § 6.1): its key, made by the
// agent and kept in its state, never written to the journal; its registration, with the terms of
// the moment only; and the directories, from acme.conf.

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/mail"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	xacme "golang.org/x/crypto/acme"

	"github.com/fluid-ng/modules/front/internal/dialect"
)

// The environments: Let's Encrypt's production, and its staging for the dry run.
const (
	EnvProduction = "production"
	EnvStaging    = "staging"
)

const (
	// ConfigPath is acme.conf, which the package installs.
	ConfigPath = "/etc/fluid-ng-admin/acme.conf"
	// maxConfig bounds acme.conf and the file of extra roots.
	maxConfig = 1 << 20
	// acmeTimeout bounds each request to a directory.
	acmeTimeout = 30 * time.Second
	// accountTimeout bounds a request of the console on the account, retries included.
	accountTimeout = 2 * time.Minute
	// maxRetries: the retries of a request the CA answers 5xx or 429.
	maxRetries = 3
	// maxKeyFile bounds a key file of an account.
	maxKeyFile = 4 << 10
	// maxContact bounds the contact address.
	maxContact = 254
	// userAgent names the agent at the CA.
	userAgent = "fluid-ng-admin-acme"
)

// Directories: the ACME directories, and the authorities trusted for them.
type Directories struct {
	Production, Staging string
	// Roots: the system's authorities, and those of the file of extra roots (a test CA).
	Roots *x509.CertPool
	// RootsFile and RootsHash: that file and its SHA-256, for the journal; empty without one.
	RootsFile, RootsHash string
}

// URL is the directory of env.
func (d Directories) URL(env string) (string, error) {
	switch env {
	case EnvProduction:
		return d.Production, nil
	case EnvStaging:
		return d.Staging, nil
	}
	return "", fmt.Errorf("environment %q: production or staging", env)
}

// confKeys are the keys of acme.conf, each under its name and the one it had (annuaire_production, annuaire_essai,
// racines): the canonical name of each, and "" for the keys that are not.
var confKeys = map[string]string{
	"directory_production": "directory_production", "annuaire_production": "directory_production",
	"directory_staging": "directory_staging", "annuaire_essai": "directory_staging",
	"roots": "roots", "racines": "roots",
}

// ReadConfig reads acme.conf: lines « key = value », and comments after #.
//
//	directory_production = https://acme-v02.api.letsencrypt.org/directory
//	directory_staging = https://acme-staging-v02.api.letsencrypt.org/directory
//	roots = /etc/fluid-ng-admin/acme-roots.pem    (tests only: Pebble's root, or staging's)
//
// The keys annuaire_production, annuaire_essai and racines, which the file of an administrator may still say, are
// read as those. Both directories are required, as https:// addresses (DirectoryDestinations). A key is given at
// most once, under either name, and no other is taken.
func ReadConfig(path string) (Directories, error) {
	b, err := readBounded(path)
	if err != nil {
		return Directories{}, fmt.Errorf("acme.conf: %w", err)
	}
	seen := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for n := 1; sc.Scan(); n++ {
		line, _, _ := strings.Cut(sc.Text(), "#")
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		// The file is the administrator's, never rewritten: a key may be written under the name it had.
		k = confKeys[k]
		switch {
		case !ok || v == "":
			return Directories{}, fmt.Errorf("acme.conf, line %d: \"key = value\" expected", n)
		case k == "":
			return Directories{}, fmt.Errorf("acme.conf, line %d: unknown key %q", n, strings.TrimSpace(strings.SplitN(line, "=", 2)[0]))
		case seen[k] != "":
			return Directories{}, fmt.Errorf("acme.conf, line %d: %s given twice", n, k)
		}
		seen[k] = v
	}
	if err := sc.Err(); err != nil {
		// A line too long for the scanner: what follows it is not read, so nothing is taken.
		return Directories{}, fmt.Errorf("acme.conf: %w", err)
	}
	d := Directories{Production: seen["directory_production"], Staging: seen["directory_staging"], RootsFile: seen["roots"]}
	for _, u := range []string{d.Production, d.Staging} {
		if u == "" {
			return Directories{}, errors.New("acme.conf: directory_production and directory_staging are required")
		}
		if _, err := DirectoryDestinations(u); err != nil {
			return Directories{}, fmt.Errorf("acme.conf: %w", err)
		}
	}
	if d.Roots, err = x509.SystemCertPool(); err != nil {
		d.Roots = x509.NewCertPool()
	}
	if d.RootsFile != "" {
		pemRoots, err := readBounded(d.RootsFile)
		if err != nil {
			return Directories{}, fmt.Errorf("acme.conf, roots: %w", err)
		}
		if !d.Roots.AppendCertsFromPEM(pemRoots) {
			return Directories{}, fmt.Errorf("acme.conf, roots: no PEM certificate in %s", d.RootsFile)
		}
		sum := sha256.Sum256(pemRoots)
		d.RootsHash = hex.EncodeToString(sum[:])
	}
	return d, nil
}

func readBounded(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxConfig+1))
	if err == nil && len(b) > maxConfig {
		err = fmt.Errorf("%s: more than %d bytes", path, maxConfig)
	}
	return b, err
}

// Authority makes the agent's ACME clients.
type Authority struct {
	Dirs Directories
	// Timeout bounds each request; 0 is acmeTimeout.
	Timeout time.Duration
	// SystemStore is the file of the system's authorities that complete a chain; "" is SystemRoots.
	SystemStore string
	// retryUnit: the unit of retryDelay, a second; shorter in the tests.
	retryUnit time.Duration
}

// Client is a client of env's directory, signing with key. Its network reaches the directory's host
// and port only.
func (au *Authority) Client(env string, key crypto.Signer) (*xacme.Client, error) {
	u, err := au.Dirs.URL(env)
	if err != nil {
		return nil, err
	}
	dests, err := DirectoryDestinations(u)
	if err != nil {
		return nil, err
	}
	dests.RootCAs = au.Dirs.Roots
	timeout := au.Timeout
	if timeout == 0 {
		timeout = acmeTimeout
	}
	unit := au.retryUnit
	if unit == 0 {
		unit = time.Second
	}
	return &xacme.Client{Key: key, DirectoryURL: u, HTTPClient: dests.Client(timeout), UserAgent: userAgent,
		RetryBackoff: func(n int, _ *http.Request, res *http.Response) time.Duration { return retryDelay(n, res, unit) }}, nil
}

// retryDelay bounds the retries of the ACME client, which, left to itself, retries a 5xx or a 429
// until its context ends: maxRetries of them, 1, 2 then 4 units apart, or after what Retry-After
// says, up to 10 units; then the error.
func retryDelay(n int, res *http.Response, unit time.Duration) time.Duration {
	if n < 1 || n > maxRetries {
		return 0
	}
	d := time.Duration(1<<(n-1)) * unit
	if res != nil {
		if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && s > 0 {
			d = min(time.Duration(s)*unit, 10*unit)
		}
	}
	return d
}

// Account is the registration of an environment, in the state.
type Account struct {
	URL     string    `json:"url"`
	Contact string    `json:"contact,omitempty"`
	Terms   string    `json:"terms,omitempty" former:"conditions"` // the terms accepted, as the directory gave them
	At      time.Time `json:"at" former:"le"`
	By      Admin     `json:"by" former:"par"`
}

func (a Account) check() error {
	if !strings.HasPrefix(a.URL, "https://") || a.At.IsZero() || a.By.ID == "" {
		return errors.New("an account without its https:// address, its date or its administrator")
	}
	return nil
}

// keyFile is the key of env's account, in the state.
// keyFile is the file of the key of the account of env, in the state directory. It keeps the name it had when
// the environment of the staging was called essai: the key of an account already registered is there.
func keyFile(env string) string { return "compte-" + dialect.FormerWord("env", env) + ".key" }

// AccountKey returns the key of env's account, made the first time: EC P-256, 0600, in the state.
// created says it was made now. A key file that is not a key of this kind, or is open to others,
// is an error: a new key would be a new account.
func (s *StateStore) AccountKey(env string) (key *ecdsa.PrivateKey, created bool, err error) {
	if _, err := (Directories{}).URL(env); err != nil {
		return nil, false, err
	}
	if err := stateDir(s.Dir); err != nil {
		return nil, false, err
	}
	p := filepath.Join(s.Dir, keyFile(env))
	key, err = readKey(p)
	if !errors.Is(err, fs.ErrNotExist) {
		return key, false, err
	}
	key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, false, err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, false, err
	}
	if err := s.writeNew(p, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})); err != nil {
		if errors.Is(err, fs.ErrExist) {
			// Made meanwhile: that one is the account's.
			key, err = readKey(p)
			return key, false, err
		}
		return nil, false, err
	}
	return key, true, nil
}

// readKey reads a key file. Its errors never quote the file.
func readKey(p string) (*ecdsa.PrivateKey, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		return nil, fmt.Errorf("account key: %w", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("account key: %w", err)
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("account key: %s must be a regular file with mode 0600", p)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxKeyFile+1))
	if err != nil {
		return nil, fmt.Errorf("account key: %w", err)
	}
	block, rest := pem.Decode(b)
	if len(b) > maxKeyFile || block == nil || block.Type != "EC PRIVATE KEY" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, fmt.Errorf("account key: %s does not hold a single EC key in PEM", p)
	}
	key, err := x509.ParseECPrivateKey(block.Bytes)
	if err != nil || key.Curve != elliptic.P256() {
		return nil, fmt.Errorf("account key: %s does not hold an EC P-256 key", p)
	}
	return key, nil
}

// writeNew writes b to p, which must not exist: a temporary file, synced, then linked to p, which
// fails if p appeared meanwhile.
func (s *StateStore) writeNew(p string, b []byte) error {
	var suffix [16]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return err
	}
	tmp := filepath.Join(s.Dir, "."+filepath.Base(p)+"."+hex.EncodeToString(suffix[:]))
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("account key: %w", err)
	}
	defer os.Remove(tmp)
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Link(tmp, p)
	}
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return err
		}
		return fmt.Errorf("account key: %w", err)
	}
	d, err := os.Open(s.Dir)
	if err != nil {
		return fmt.Errorf("account key: %w", err)
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("account key: %w", err)
	}
	return nil
}

// contactURI checks the contact address, optional: one address, without a name or a list.
func contactURI(addr string) ([]string, error) {
	if addr == "" {
		return nil, nil
	}
	a, err := mail.ParseAddress(addr)
	if err != nil || a.Name != "" || a.Address != addr || len(addr) > maxContact || strings.ContainsAny(addr, " ,;<>?&") {
		return nil, fmt.Errorf("contact %q: a single address, without a name", addr)
	}
	return []string{"mailto:" + addr}, nil
}

// The reasons of a refusal of the account routes, besides those of agent.go.
const (
	ReasonTerms = "terms" // the terms accepted are not those of the moment, given in "conditions"
	ReasonACME  = "acme"  // the directory did not answer, or refused
)

// AccountRequest: POST /compte.
type AccountRequest struct {
	Env     string `json:"environment" former:"environnement" vocab:"env"`
	Terms   string `json:"terms" former:"conditions"`
	Contact string `json:"contact"`
}

// AccountAnswer: what the console shows of an account.
type AccountAnswer struct {
	Env        string    `json:"environment" former:"environnement" vocab:"env"`
	Registered bool      `json:"registered" former:"enregistre"`
	Contact    string    `json:"contact,omitempty"`
	Terms      string    `json:"terms,omitempty" former:"conditions"`               // accepted
	TermsNow   string    `json:"terms_now,omitempty" former:"conditions_du_moment"` // the directory's, to accept
	At         time.Time `json:"at,omitzero" former:"le"`
	By         string    `json:"by,omitempty" former:"par"`
}

// readAccount: GET /compte?environment=production. An account not registered yet is shown with
// the terms of the moment, read in the directory.
func (a *Agent) readAccount(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.begin(w, r, ActionRead, ReadRights); !ok {
		return
	}
	// The query of a console that was not restarted since the update still says environnement and essai.
	q := r.URL.Query()
	env := dialect.PresentWord("env", cmp.Or(q.Get("environment"), q.Get("environnement")))
	if _, err := a.CA.Dirs.URL(env); err != nil {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", err)
		return
	}
	st, err := a.Store.Load()
	if err != nil {
		refuse(w, http.StatusInternalServerError, ReasonState, "", err)
		return
	}
	if acct, ok := st.Accounts[env]; ok {
		writeJSON(w, http.StatusOK, AccountAnswer{Env: env, Registered: true, Contact: acct.Contact, Terms: acct.Terms,
			At: acct.At, By: acct.By.Name})
		return
	}
	// Without a key: a directory is read without signing anything.
	ctx, cancel := context.WithTimeout(r.Context(), accountTimeout)
	defer cancel()
	c, err := a.CA.Client(env, nil)
	if err == nil {
		var dir xacme.Directory
		if dir, err = c.Discover(ctx); err == nil {
			writeJSON(w, http.StatusOK, AccountAnswer{Env: env, TermsNow: dir.Terms})
			return
		}
	}
	refuse(w, http.StatusBadGateway, ReasonACME, "", acmeError(err))
}

// register: POST /compte. The terms accepted must be the directory's at the time of the
// registration; otherwise nothing is registered, and the console shows the new ones.
func (a *Agent) register(w http.ResponseWriter, r *http.Request) {
	q, ok := a.begin(w, r, ActionAccount, ActRights)
	if !ok {
		return
	}
	var req AccountRequest
	if err := readRequest(w, r, &req); err != nil {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", err)
		return
	}
	if _, err := a.CA.Dirs.URL(req.Env); err != nil {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", err)
		return
	}
	contact, err := contactURI(req.Contact)
	if err != nil {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", err)
		return
	}
	if req.Terms == "" {
		refuse(w, http.StatusBadRequest, ReasonRequest, "", errors.New("terms: the address of the accepted terms is missing"))
		return
	}
	if !a.act.TryLock() {
		refuse(w, http.StatusConflict, ReasonBusy, "", errBusy)
		return
	}
	defer a.act.Unlock()

	start := time.Now()
	asked := q.event(ActionAccount, StepAsked)
	asked.Env = req.Env
	asked.Detail = "conditions " + req.Terms + ", contact " + orNone(req.Contact)
	if a.Trace(asked) != nil {
		refuse(w, http.StatusServiceUnavailable, ReasonJournal, "", errNothingDone)
		return
	}
	done := q.event(ActionAccount, StepDone)
	done.Env = req.Env
	ctx, cancel := context.WithTimeout(r.Context(), accountTimeout)
	defer cancel()
	acct, code, reason, err := a.registerAccount(ctx, q, req, contact, &done)
	done.DurationMS = time.Since(start).Milliseconds()
	if err != nil {
		done.Result, done.Code, done.Detail = ResultError, reason, err.Error()
		if reason == ReasonTerms {
			done.Result = ResultRefused
		}
	} else {
		done.Result = ResultOK
	}
	if a.Trace(done) != nil {
		// Done or not, the console must not take it for nothing: a failure may follow a registration.
		untraced := errDoneUntraced
		if err != nil {
			untraced = errStopped
		}
		refuse(w, http.StatusServiceUnavailable, ReasonJournal, "", untraced)
		return
	}
	if err != nil {
		var tc *termsChanged
		if errors.As(err, &tc) {
			writeJSON(w, code, refusal{Reason: reason, Message: err.Error(), Terms: tc.now})
			return
		}
		refuse(w, code, reason, "", err)
		return
	}
	writeJSON(w, http.StatusOK, AccountAnswer{Env: req.Env, Registered: true, Contact: acct.Contact, Terms: acct.Terms,
		At: acct.At, By: acct.By.Name})
}

// termsChanged: the terms accepted are no longer the directory's.
type termsChanged struct{ now string }

func (e *termsChanged) Error() string {
	return "the terms changed since they were shown: the current ones must be accepted, " + e.now
}

// registerAccount does the registration, and sets done's detail. It returns the HTTP code and the
// reason of a failure.
func (a *Agent) registerAccount(ctx context.Context, q *request, req AccountRequest, contact []string, done *Event) (Account, int, string, error) {
	// A state this agent can write, before the CA is asked anything.
	if _, err := a.Store.Load(); err != nil {
		return Account{}, http.StatusInternalServerError, ReasonState, err
	}
	// The terms first, without a key: when they changed, nothing is made.
	c, err := a.CA.Client(req.Env, nil)
	if err != nil {
		return Account{}, http.StatusInternalServerError, ReasonState, err
	}
	dir, err := c.Discover(ctx)
	if err != nil {
		return Account{}, http.StatusBadGateway, ReasonACME, acmeError(err)
	}
	if dir.Terms == "" {
		// Nothing to accept: the agent registers only on terms an administrator has seen.
		return Account{}, http.StatusBadGateway, ReasonACME, errors.New("the directory gives no terms (meta.termsOfService): nothing is registered")
	}
	if dir.Terms != req.Terms {
		return Account{}, http.StatusConflict, ReasonTerms, &termsChanged{now: dir.Terms}
	}
	key, created, err := a.Store.AccountKey(req.Env)
	if err != nil {
		return Account{}, http.StatusInternalServerError, ReasonState, err
	}
	keyNote := "key reused"
	if created {
		keyNote = "new key"
	}
	c.Key = key
	// Register reads the same directory again from c's cache: the terms are those just compared.
	reg, err := c.Register(ctx, &xacme.Account{Contact: contact}, func(tos string) bool { return tos == req.Terms })
	if errors.Is(err, xacme.ErrAccountAlreadyExists) {
		keyNote += ", account already registered"
		reg, err = c.GetReg(ctx, "")
	}
	if err != nil {
		return Account{}, http.StatusBadGateway, ReasonACME, fmt.Errorf("%s; %w", keyNote, acmeError(err))
	}
	acct := Account{URL: reg.URI, Contact: req.Contact, Terms: req.Terms, At: time.Now().UTC(), By: q.admin}
	st, err := a.Store.Load()
	if err == nil {
		if st.Accounts == nil {
			st.Accounts = map[string]Account{}
		}
		st.Accounts[req.Env] = acct
		err = a.Store.Save(st)
	}
	if err != nil {
		return Account{}, http.StatusInternalServerError, ReasonState, fmt.Errorf("account %s registered, state not written: %w", reg.URI, err)
	}
	done.Detail = "account " + reg.URI + ", " + keyNote
	return acct, http.StatusOK, "", nil
}

// acmeError says what the CA answered, in at most a few hundred bytes.
func acmeError(err error) error {
	var e *xacme.Error
	if errors.As(err, &e) {
		return fmt.Errorf("the authority refuses (%d %s): %s", e.StatusCode, e.ProblemType, clipText(e.Detail, 300))
	}
	return fmt.Errorf("the authority does not answer: %w", err)
}

func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n] + " […]"
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
