// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io/fs"
	"net/http"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/acme/acmetest"
)

func writeFile(t *testing.T, p, s string, mode os.FileMode) string {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadConfig(t *testing.T) {
	dir := t.TempDir()
	ca := acmetest.New(t)
	roots := writeFile(t, filepath.Join(dir, "racines.pem"), string(ca.RootsPEM()), 0o600)
	p := writeFile(t, filepath.Join(dir, "acme.conf"), "# annuaires\n\n  annuaire_production = https://acme.example/dir  # la vraie\n"+
		"annuaire_essai=https://127.0.0.1:14000/dir\nracines = "+roots+"\n", 0o600)
	d, err := ReadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(ca.RootsPEM())
	if d.Production != "https://acme.example/dir" || d.Staging != "https://127.0.0.1:14000/dir" || d.RootsFile != roots ||
		d.RootsHash != hex.EncodeToString(sum[:]) {
		t.Errorf("%+v", d)
	}
	if _, err := ca.Certificate().Verify(x509.VerifyOptions{Roots: d.Roots, DNSName: "example.com"}); err != nil {
		t.Errorf("les racines en plus manquent : %v", err)
	}
	if u, err := d.URL(EnvStaging); err != nil || u != d.Staging {
		t.Errorf("essai : %q %v", u, err)
	}
	if u, err := d.URL(EnvProduction); err != nil || u != d.Production {
		t.Errorf("production : %q %v", u, err)
	}
	if _, err := d.URL("prod"); err == nil {
		t.Error("prod accepté")
	}

	// Without extra roots: the system's alone, and no hash.
	d, err = ReadConfig(writeFile(t, filepath.Join(dir, "sans.conf"), "annuaire_production = https://a.example/d\nannuaire_essai = https://b.example/d\n", 0o600))
	if err != nil || d.RootsFile != "" || d.RootsHash != "" || d.Roots == nil {
		t.Errorf("sans racines : %+v %v", d, err)
	}
	if _, err := ca.Certificate().Verify(x509.VerifyOptions{Roots: d.Roots, DNSName: "example.com"}); err == nil {
		t.Error("le certificat d'essai passe sans les racines en plus")
	}
	if sys, err := x509.SystemCertPool(); err != nil || !d.Roots.Equal(sys) {
		t.Errorf("les autorités du système manquent : %v", err)
	}

	// The keys under their present names are the same.
	if d, err := ReadConfig(writeFile(t, filepath.Join(dir, "neuf.conf"), "directory_production = https://a.example/d\ndirectory_staging = https://b.example/d\n", 0o600)); err != nil ||
		d.Production != "https://a.example/d" || d.Staging != "https://b.example/d" {
		t.Errorf("clés d'aujourd'hui : %+v %v", d, err)
	}

	both := "annuaire_production = https://a.example/d\nannuaire_essai = https://b.example/d\n"
	junk := writeFile(t, filepath.Join(dir, "rien.pem"), "rien\n", 0o600)
	for _, c := range []struct{ conf, says string }{
		{both + "annuaire_ci = https://c.example/d\n", `unknown key "annuaire_ci"`},
		{both + "annuaire_essai = https://c.example/d\n", "directory_staging given twice"},
		{both + "directory_staging = https://c.example/d\n", "directory_staging given twice"},
		{both + "racines\n", "line 3: \"key = value\" expected"},
		{both + "racines =\n", "line 3: \"key = value\" expected"},
		{"annuaire_production = https://a.example/d\n", "are required"},
		{"annuaire_essai = https://b.example/d\n", "are required"},
		{"annuaire_production = http://a.example/d\nannuaire_essai = https://b.example/d\n", "https://"},
		{"annuaire_production = https://a.example/d\nannuaire_essai = https://u:p@b.example/d\n", "without credentials"},
		{both + "racines = " + filepath.Join(dir, "absent.pem") + "\n", "roots: open"},
		{both + "racines = " + junk + "\n", "no PEM certificate"},
		{both + "# " + strings.Repeat("x", maxConfig) + "\n", "more than"},
		// A line longer than the scanner takes: the lines after it would go unread.
		{"annuaire_production = https://a.example/d\n# " + strings.Repeat("x", 70<<10) + "\nannuaire_essai = https://b.example/d\n", "token too long"},
	} {
		if _, err := ReadConfig(writeFile(t, filepath.Join(dir, "c.conf"), c.conf, 0o600)); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%.60q : %v", c.conf, err)
		}
	}
	if _, err := ReadConfig(filepath.Join(dir, "absent.conf")); err == nil || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("absent : %v", err)
	}
}

func TestAccountKey(t *testing.T) {
	s := &StateStore{Dir: filepath.Join(t.TempDir(), "state")}
	if err := os.Mkdir(s.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	k1, created, err := s.AccountKey(EnvStaging)
	if err != nil || !created || k1.Curve != elliptic.P256() {
		t.Fatalf("première : %v %v", created, err)
	}
	p := filepath.Join(s.Dir, "compte-essai.key")
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", fi, err)
	}
	b, _ := os.ReadFile(p)
	if block, _ := pem.Decode(b); block == nil || block.Type != "EC PRIVATE KEY" {
		t.Errorf("fichier : %.40q", b)
	}
	k2, created, err := s.AccountKey(EnvStaging)
	if err != nil || created || !k2.Equal(k1) {
		t.Errorf("seconde : %v %v", created, err)
	}
	k3, created, err := s.AccountKey(EnvProduction)
	if err != nil || !created || k3.Equal(k1) {
		t.Errorf("production : %v %v", created, err)
	}
	if _, _, err := s.AccountKey("prod"); err == nil {
		t.Error("prod accepté")
	}
	ents, _ := os.ReadDir(s.Dir)
	if len(ents) != 2 {
		t.Errorf("restes : %v", ents)
	}

	// What is not the account's key is refused, never replaced: a new key would be a new account.
	p384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	der384, _ := x509.MarshalECPrivateKey(p384)
	good := string(b)
	for _, c := range []struct {
		name, body string
		mode       os.FileMode
		says       string
	}{
		{"ouverte", good, 0o640, "0600"},
		{"vide", "", 0o600, "a single EC key"},
		{"autre bloc", strings.Replace(good, "EC PRIVATE KEY", "PRIVATE KEY", 2), 0o600, "a single EC key"},
		{"deux blocs", good + good, 0o600, "a single EC key"},
		{"P-384", string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der384})), 0o600, "P-256"},
		{"illisible", "-----BEGIN EC PRIVATE KEY-----\nAAAA\n-----END EC PRIVATE KEY-----\n", 0o600, "P-256"},
		{"trop grande", good + strings.Repeat("\n", maxKeyFile), 0o600, "a single EC key"},
	} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		writeFile(t, p, c.body, 0o600)
		if err := os.Chmod(p, c.mode); err != nil {
			t.Fatal(err)
		}
		_, _, err := s.AccountKey(EnvStaging)
		if err == nil || !strings.Contains(err.Error(), c.says) || strings.Contains(err.Error(), "BEGIN") {
			t.Errorf("%s : %v", c.name, err)
		}
		if got, _ := os.ReadFile(p); string(got) != c.body {
			t.Errorf("%s : le fichier est changé", c.name)
		}
	}
	// A link is not followed.
	_ = os.Remove(p)
	other := writeFile(t, filepath.Join(t.TempDir(), "k"), good, 0o600)
	if err := os.Symlink(other, p); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AccountKey(EnvStaging); err == nil {
		t.Error("lien suivi")
	}
	// The state directory open to others: nothing is read or made.
	_ = os.Remove(p)
	if err := os.Chmod(s.Dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AccountKey(EnvStaging); err == nil || !strings.Contains(err.Error(), "0700") {
		t.Errorf("répertoire ouvert : %v", err)
	}
	if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("clé faite dans un répertoire ouvert : %v", err)
	}
}

// writeNew never replaces a file, and leaves no temporary one behind.
func TestWriteNew(t *testing.T) {
	s := &StateStore{Dir: t.TempDir()}
	p := writeFile(t, filepath.Join(s.Dir, "k"), "before", 0o600)
	if err := s.writeNew(p, []byte("après")); !errors.Is(err, fs.ErrExist) {
		t.Errorf("%v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "before" {
		t.Errorf("remplacé : %s", b)
	}
	q := filepath.Join(s.Dir, "neuf")
	if err := s.writeNew(q, []byte("neuf")); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(q); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", fi, err)
	}
	if ents, _ := os.ReadDir(s.Dir); len(ents) != 2 {
		t.Errorf("restes : %v", ents)
	}
}

func TestContactURI(t *testing.T) {
	if c, err := contactURI(""); err != nil || c != nil {
		t.Errorf("vide : %v %v", c, err)
	}
	if c, err := contactURI("cert@example.org"); err != nil || len(c) != 1 || c[0] != "mailto:cert@example.org" {
		t.Errorf("%v %v", c, err)
	}
	long := strings.Repeat("a", 64) + "@" + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 63) + ".org"
	for _, a := range []string{"Certificats <cert@example.org>", "<cert@example.org>", "cert@example.org, autre@example.org",
		"cert", "cert@example.org?cc=autre@example.org", " cert@example.org", "\"a b\"@example.org", long,
		// net/mail takes these: ? and & would make a query of the mailto URI, and the quoted local part,
		// or the tab after the address, are not the address it returns.
		"a?cc=b@example.org", "a&b@example.org", "\"ab\"@example.org", "cert@example.org\t"} {
		if _, err := mail.ParseAddress(a); a == "a?cc=b@example.org" && err != nil {
			t.Fatalf("net/mail refuse %q : l'essai ne vérifie plus les caractères", a)
		}
		if _, err := contactURI(a); err == nil {
			t.Errorf("%q accepté", a)
		}
	}
}

func TestRetryDelay(t *testing.T) {
	ms := time.Millisecond
	after := func(s string) *http.Response { return &http.Response{Header: http.Header{"Retry-After": {s}}} }
	for _, c := range []struct {
		n    int
		res  *http.Response
		want time.Duration
	}{
		{0, nil, 0}, {1, nil, ms}, {2, nil, 2 * ms}, {3, nil, 4 * ms}, {4, nil, 0},
		{1, after("5"), 5 * ms}, {2, after("3600"), 10 * ms}, {1, after("0"), ms}, {1, after("demain"), ms},
		{4, after("1"), 0},
	} {
		if got := retryDelay(c.n, c.res, ms); got != c.want {
			t.Errorf("n=%d : %v, attendu %v", c.n, got, c.want)
		}
	}
}

// The client's defaults, as the agent runs: a second for the retries, acmeTimeout, its name.
func TestAuthorityClient(t *testing.T) {
	au := &Authority{Dirs: Directories{Production: "https://a.example/d", Staging: "https://b.example:8443/d"}}
	c, err := au.Client(EnvStaging, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.DirectoryURL != "https://b.example:8443/d" || c.UserAgent != userAgent || c.HTTPClient.Timeout != acmeTimeout {
		t.Errorf("%s %q %v", c.DirectoryURL, c.UserAgent, c.HTTPClient.Timeout)
	}
	for n, want := range map[int]time.Duration{1: time.Second, 2: 2 * time.Second, 3: 4 * time.Second, 4: 0} {
		if got := c.RetryBackoff(n, nil, nil); got != want {
			t.Errorf("reprise %d : %v", n, got)
		}
	}
	au.Timeout = time.Second
	if c, _ := au.Client(EnvProduction, nil); c.DirectoryURL != "https://a.example/d" || c.HTTPClient.Timeout != time.Second {
		t.Errorf("%s %v", c.DirectoryURL, c.HTTPClient.Timeout)
	}
	if _, err := au.Client("prod", nil); err == nil {
		t.Error("prod accepté")
	}
}

func TestClipText(t *testing.T) {
	if got := clipText("court", 300); got != "court" {
		t.Error(got)
	}
	if got := clipText(strings.Repeat("a", 400), 300); got != strings.Repeat("a", 300)+" […]" {
		t.Error(len(got))
	}
	// Cut on a character, never inside one.
	s := strings.Repeat("a", 299) + strings.Repeat("é", 10)
	if got := clipText(s, 300); !utf8.ValidString(got) || got != strings.Repeat("a", 299)+" […]" {
		t.Errorf("%q", got[290:])
	}
}

// accountAgent: a test agent whose production and staging are two fake CAs.
func accountAgent(t *testing.T, m *mailboxd) (ta *testAgent, prod, staging *acmetest.Server) {
	t.Helper()
	ta = newTestAgent(t, m)
	prod, staging = acmetest.New(t), acmetest.New(t)
	roots := x509.NewCertPool()
	roots.AddCert(prod.Certificate())
	roots.AddCert(staging.Certificate())
	ta.CA = &Authority{Dirs: Directories{Production: prod.Directory(), Staging: staging.Directory(), Roots: roots},
		retryUnit: time.Millisecond}
	return ta, prod, staging
}

func registerBody(env, terms, contact string) string {
	b, _ := json.Marshal(AccountRequest{Env: env, Terms: terms, Contact: contact})
	return string(b)
}

func answerOf(t *testing.T, w interface{ Result() *http.Response }) AccountAnswer {
	t.Helper()
	var a AccountAnswer
	if err := json.NewDecoder(w.Result().Body).Decode(&a); err != nil {
		t.Fatal(err)
	}
	return a
}

// The account, from its first display to its registration, then again with the same key.
func TestAgentAccount(t *testing.T) {
	m := newMailboxd(t, granting(infoOK, nil))
	ta, prod, staging := accountAgent(t, m)

	w := ta.do("GET", "/account?environnement=essai", "jeton", "")
	if a := answerOf(t, w); w.Code != http.StatusOK || a.Registered || a.TermsNow != acmetest.TermsURL || a.Env != EnvStaging {
		t.Fatalf("%d %+v", w.Code, a)
	}
	if len(ta.lines(t)) != 0 {
		t.Error("une lecture écrit au journal")
	}

	w = ta.do("POST", "/account", "jeton", registerBody(EnvStaging, acmetest.TermsURL, "cert@example.org"))
	a := answerOf(t, w)
	if w.Code != http.StatusOK || !a.Registered || a.Terms != acmetest.TermsURL || a.Contact != "cert@example.org" ||
		a.By != "admin@example.org" || a.At.IsZero() || !commandID.MatchString(w.Header().Get(CommandHeader)) {
		t.Fatalf("%d %+v", w.Code, a)
	}
	regs := staging.Registrations()
	if len(regs) != 1 || regs[0].Status != http.StatusCreated || !regs[0].TermsAgreed || regs[0].Existing ||
		len(regs[0].Contact) != 1 || regs[0].Contact[0] != "mailto:cert@example.org" ||
		!strings.Contains(regs[0].UserAgent, "fluid-ng-admin-acme") {
		t.Fatalf("%+v", regs)
	}
	if n := prod.Requests("/dir") + prod.Requests("/new-account"); n != 0 {
		t.Errorf("la production reçoit %d demandes", n)
	}
	// The key that signed is the one kept.
	key, created, err := ta.Store.AccountKey(EnvStaging)
	if err != nil || created {
		t.Fatal(created, err)
	}
	pub, err := key.PublicKey.Bytes() // 04 || X || Y
	if err != nil || regs[0].Key != base64.RawURLEncoding.EncodeToString(pub[1:33])+"."+base64.RawURLEncoding.EncodeToString(pub[33:]) {
		t.Error("la clé gardée n'est pas celle qui a signé")
	}
	st, err := ta.Store.Load()
	acct := st.Accounts[EnvStaging]
	if err != nil || len(st.Accounts) != 1 || !strings.HasPrefix(acct.URL, staging.URL+"/acct/") || acct.Terms != acmetest.TermsURL ||
		acct.By.ID != adminID || acct.Contact != "cert@example.org" {
		t.Fatalf("état : %+v %v", st.Accounts, err)
	}
	lines := ta.lines(t)
	if len(lines) != 2 {
		t.Fatalf("%d lignes", len(lines))
	}
	asked, done := lines[0], lines[1]
	if asked.Action != ActionAccount || asked.Step != StepAsked || asked.Env != EnvStaging || asked.Command != w.Header().Get(CommandHeader) ||
		asked.Detail != "conditions "+acmetest.TermsURL+", contact cert@example.org" || asked.Admin == nil || asked.Admin.ID != adminID {
		t.Errorf("demande : %+v", asked)
	}
	if done.Step != StepDone || done.Result != ResultOK || done.Env != EnvStaging || done.Command != asked.Command ||
		done.Detail != "account "+acct.URL+", new key" {
		t.Errorf("fin : %+v", done)
	}

	// Shown from the state: the directory is not asked again.
	before := staging.Requests("/dir")
	w = ta.do("GET", "/account?environnement=essai", "jeton", "")
	if a := answerOf(t, w); w.Code != http.StatusOK || !a.Registered || a.Terms != acmetest.TermsURL || a.By != "admin@example.org" ||
		a.TermsNow != "" {
		t.Errorf("%d %+v", w.Code, a)
	}
	if staging.Requests("/dir") != before {
		t.Error("l'annuaire est relu pour un compte enregistré")
	}

	// Again, with the same key: the CA knows it, and the agent takes the account it has.
	w = ta.do("POST", "/account", "jeton", registerBody(EnvStaging, acmetest.TermsURL, ""))
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	regs = staging.Registrations()
	if len(regs) != 3 || regs[1].Status != http.StatusOK || regs[2].Status != http.StatusOK || !regs[2].Existing {
		t.Errorf("%+v", regs)
	}
	lines = ta.lines(t)
	if len(lines) != 4 || lines[2].Detail != "conditions "+acmetest.TermsURL+", contact none" ||
		lines[3].Detail != "account "+acct.URL+", key reused, account already registered" {
		t.Errorf("%+v", lines[2:])
	}
	if st, _ := ta.Store.Load(); st.Accounts[EnvStaging].URL != acct.URL || st.Accounts[EnvStaging].Contact != "" {
		t.Errorf("%+v", st.Accounts)
	}
}

// The terms changed between their display and the registration: nothing is registered, nothing is
// made, and the console gets the new ones.
func TestAgentAccountTermsChanged(t *testing.T) {
	m := newMailboxd(t, granting(infoOK, nil))
	ta, _, staging := accountAgent(t, m)
	staging.SetTerms("https://ca.example/conditions-v2.pdf")
	w := ta.do("POST", "/account", "jeton", registerBody(EnvStaging, acmetest.TermsURL, ""))
	r := refusalOf(t, w)
	if w.Code != http.StatusConflict || r.Reason != ReasonTerms || r.Terms != "https://ca.example/conditions-v2.pdf" ||
		!strings.Contains(r.Message, "conditions-v2") {
		t.Fatalf("%d %+v", w.Code, r)
	}
	if len(staging.Registrations()) != 0 || ta.stateWritten(t) {
		t.Error("quelque chose est enregistré")
	}
	if _, err := os.Lstat(filepath.Join(ta.state, "compte-essai.key")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("une clé est faite : %v", err)
	}
	lines := ta.lines(t)
	if len(lines) != 2 || lines[1].Result != ResultRefused || lines[1].Code != ReasonTerms {
		t.Errorf("%+v", lines)
	}

	// A directory without terms: nothing to accept, nothing registered.
	staging.SetTerms("")
	w = ta.do("POST", "/account", "jeton", registerBody(EnvStaging, acmetest.TermsURL, ""))
	if r := refusalOf(t, w); w.Code != http.StatusBadGateway || r.Reason != ReasonACME || !strings.Contains(r.Message, "termsOfService") {
		t.Errorf("%d %+v", w.Code, r)
	}
	if len(staging.Registrations()) != 0 {
		t.Error("enregistré sans conditions")
	}
}

// What the CA refuses, or does not answer, comes back as such; nothing is kept of it.
func TestAgentAccountCAFails(t *testing.T) {
	m := newMailboxd(t, granting(infoOK, nil))
	ta, _, staging := accountAgent(t, m)

	staging.Fail("/new-account", http.StatusBadRequest, "invalidContact", "domaine sans MX")
	w := ta.do("POST", "/account", "jeton", registerBody(EnvStaging, acmetest.TermsURL, "cert@example.org"))
	r := refusalOf(t, w)
	if w.Code != http.StatusBadGateway || r.Reason != ReasonACME || !strings.Contains(r.Message, "(400 urn:ietf:params:acme:error:invalidContact): domaine sans MX") ||
		!strings.Contains(r.Message, "new key") {
		t.Errorf("%d %+v", w.Code, r)
	}
	if lines := ta.lines(t); len(lines) != 2 || lines[1].Result != ResultError || lines[1].Code != ReasonACME || lines[1].Detail != r.Message {
		t.Errorf("%+v", lines)
	}
	if ta.stateWritten(t) {
		t.Error("état écrit")
	}
	staging.Fail("/new-account", 0, "", "")

	// The directory: a 4xx is not retried; a 5xx is, maxRetries times, then given up.
	for _, c := range []struct{ status, tries int }{{http.StatusNotFound, 1}, {http.StatusServiceUnavailable, 1 + maxRetries}} {
		staging.Fail("/dir", c.status, "serverInternal", "en panne")
		before := staging.Requests("/dir")
		w = ta.do("GET", "/account?environnement=essai", "jeton", "")
		if r := refusalOf(t, w); w.Code != http.StatusBadGateway || r.Reason != ReasonACME {
			t.Errorf("%d : %d %+v", c.status, w.Code, r)
		}
		if n := staging.Requests("/dir") - before; n != c.tries {
			t.Errorf("%d : %d demandes, attendu %d", c.status, n, c.tries)
		}
		w = ta.do("POST", "/account", "jeton", registerBody(EnvStaging, acmetest.TermsURL, ""))
		if r := refusalOf(t, w); w.Code != http.StatusBadGateway || r.Reason != ReasonACME || !strings.Contains(r.Message, "en panne") {
			t.Errorf("%d : %d %+v", c.status, w.Code, r)
		}
	}
	staging.Fail("/dir", 0, "", "")
	if len(staging.Registrations()) != 0 {
		t.Errorf("%+v", staging.Registrations())
	}
}

// The directory sends the agent elsewhere: the client does not go.
func TestAgentAccountDestination(t *testing.T) {
	m := newMailboxd(t, granting(infoOK, nil))
	ta, _, staging := accountAgent(t, m)
	other := acmetest.New(t)
	staging.SetNewAccount(other.URL + "/new-account")
	w := ta.do("POST", "/account", "jeton", registerBody(EnvStaging, acmetest.TermsURL, ""))
	if r := refusalOf(t, w); w.Code != http.StatusBadGateway || !strings.Contains(r.Message, ErrDestination.Error()) {
		t.Errorf("%d %+v", w.Code, r)
	}
	if n := other.Requests("/new-account") + other.Requests("/nonce"); n != 0 {
		t.Errorf("l'autre serveur reçoit %d demandes", n)
	}
}

// What the agent refuses before anything: nothing is written, the CA is not asked.
func TestAgentAccountBadRequest(t *testing.T) {
	m := newMailboxd(t, granting(infoOK, nil))
	ta, prod, staging := accountAgent(t, m)
	for _, body := range []string{
		registerBody("prod", acmetest.TermsURL, ""),
		registerBody(EnvStaging, "", ""),
		registerBody(EnvStaging, acmetest.TermsURL, "Certificats <cert@example.org>"),
		`{"environnement":"essai","conditions":"` + acmetest.TermsURL + `","cle":"x"}`,
		`{"environnement":"essai"} {}`,
	} {
		if w := ta.do("POST", "/account", "jeton", body); w.Code != http.StatusBadRequest || refusalOf(t, w).Reason != ReasonRequest {
			t.Errorf("%s : %d %s", body, w.Code, w.Body)
		}
	}
	for _, q := range []string{"", "?environnement=prod", "?environnement=Essai"} {
		if w := ta.do("GET", "/account"+q, "jeton", ""); w.Code != http.StatusBadRequest {
			t.Errorf("%q : %d", q, w.Code)
		}
	}
	if len(ta.lines(t)) != 0 || ta.stateWritten(t) {
		t.Error("écrit")
	}
	if n := prod.Requests("/dir") + staging.Requests("/dir"); n != 0 {
		t.Errorf("%d demandes à l'autorité", n)
	}
	// Busy: the second action does not wait.
	ta.act.Lock()
	w := ta.do("POST", "/account", "jeton", registerBody(EnvStaging, acmetest.TermsURL, ""))
	ta.act.Unlock()
	if w.Code != http.StatusConflict || refusalOf(t, w).Reason != ReasonBusy || staging.Requests("/dir") != 0 {
		t.Errorf("occupé : %d", w.Code)
	}
}

// The rights: reading the account wants the right to read, registering it the rights to act.
func TestAgentAccountRights(t *testing.T) {
	m := newMailboxd(t, granting(infoOK, map[string]string{RightCSR: `{"Body":{"CheckRightResponse":{"allow":false}}}`}))
	ta, _, staging := accountAgent(t, m)
	w := ta.do("POST", "/account", "jeton", registerBody(EnvStaging, acmetest.TermsURL, ""))
	if r := refusalOf(t, w); w.Code != http.StatusForbidden || r.Right != RightCSR {
		t.Errorf("%d %+v", w.Code, r)
	}
	if lines := ta.lines(t); len(lines) != 1 || lines[0].Action != ActionAccount || lines[0].Result != ResultRefused {
		t.Errorf("%+v", lines)
	}
	if w := ta.do("GET", "/account?environnement=essai", "jeton", ""); w.Code != http.StatusOK {
		t.Errorf("lecture : %d", w.Code)
	}
	m2 := newMailboxd(t, granting(infoOK, map[string]string{RightRead: `{"Body":{"CheckRightResponse":{"allow":false}}}`}))
	ta2, _, _ := accountAgent(t, m2)
	if w := ta2.do("GET", "/account?environnement=essai", "jeton", ""); w.Code != http.StatusForbidden || refusalOf(t, w).Right != RightRead {
		t.Errorf("lecture refusée : %d", w.Code)
	}
	if w := ta.do("POST", "/account", "", registerBody(EnvStaging, acmetest.TermsURL, "")); w.Code != http.StatusUnauthorized {
		t.Errorf("sans jeton : %d", w.Code)
	}
	if len(staging.Registrations()) != 0 {
		t.Error("enregistré")
	}
}

// Nothing without a trace: the asked line fails, nothing is asked of the CA; the done line fails,
// the console hears whether it was done.
func TestAgentAccountJournalFails(t *testing.T) {
	m := newMailboxd(t, granting(infoOK, nil))
	ta, _, staging := accountAgent(t, m)
	ta.Journal.Close()
	w := ta.do("POST", "/account", "jeton", registerBody(EnvStaging, acmetest.TermsURL, ""))
	if r := refusalOf(t, w); w.Code != http.StatusServiceUnavailable || r.Message != errNothingDone.Error() {
		t.Errorf("%d %+v", w.Code, r)
	}
	if staging.Requests("/dir") != 0 || len(ta.stopCalls()) != 1 {
		t.Errorf("annuaire %d, arrêts %d", staging.Requests("/dir"), len(ta.stopCalls()))
	}

	for _, c := range []struct {
		fail bool
		says error
	}{{false, errDoneUntraced}, {true, errStopped}} {
		ta, _, staging := accountAgent(t, m)
		if c.fail {
			staging.Fail("/new-account", http.StatusForbidden, "unauthorized", "non")
		}
		// The journal closes while the CA answers: the done line cannot be written.
		staging.SetHook(func(path string) {
			if path == "/new-account" {
				ta.Journal.Close()
			}
		})
		w := ta.do("POST", "/account", "jeton", registerBody(EnvStaging, acmetest.TermsURL, ""))
		if r := refusalOf(t, w); w.Code != http.StatusServiceUnavailable || r.Message != c.says.Error() {
			t.Errorf("%v : %d %+v", c.fail, w.Code, r)
		}
		if n := len(ta.lines(t)); n != 1 {
			t.Errorf("%v : %d lignes", c.fail, n)
		}
		if ta.stateWritten(t) == c.fail {
			t.Errorf("%v : état écrit %v", c.fail, !c.fail)
		}
		if w := ta.do("GET", "/account?environnement=essai", "jeton", ""); w.Code != http.StatusServiceUnavailable {
			t.Errorf("%v : après l'échec, %d", c.fail, w.Code)
		}
	}
}

// A state the agent cannot read: the account is neither shown nor registered, and the CA is not
// asked anything.
func TestAgentAccountStateFails(t *testing.T) {
	m := newMailboxd(t, granting(infoOK, nil))
	ta, _, staging := accountAgent(t, m)
	writeFile(t, filepath.Join(ta.state, stateFile), `{"version": 99}`, 0o600)
	if w := ta.do("GET", "/account?environnement=essai", "jeton", ""); w.Code != http.StatusInternalServerError || refusalOf(t, w).Reason != ReasonState {
		t.Errorf("lecture : %d %s", w.Code, w.Body)
	}
	w := ta.do("POST", "/account", "jeton", registerBody(EnvStaging, acmetest.TermsURL, ""))
	if w.Code != http.StatusInternalServerError || refusalOf(t, w).Reason != ReasonState {
		t.Errorf("enregistrement : %d %s", w.Code, w.Body)
	}
	if n := staging.Requests("/dir"); n != 0 {
		t.Errorf("%d demandes à l'autorité", n)
	}
	if lines := ta.lines(t); len(lines) != 2 || lines[1].Result != ResultError || lines[1].Code != ReasonState {
		t.Errorf("%+v", lines)
	}
}

// A state that holds an account it cannot use is refused whole.
func TestStateAccounts(t *testing.T) {
	at := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	ok := Account{URL: "https://ca.example/acct/1", At: at, By: Admin{Name: "admin@example.org", ID: adminID}}
	for _, c := range []struct {
		name string
		accs map[string]Account
		good bool
	}{
		{"bon", map[string]Account{EnvStaging: ok, EnvProduction: ok}, true},
		{"environnement", map[string]Account{"prod": ok}, false},
		{"adresse", map[string]Account{EnvStaging: {URL: "http://ca.example/acct/1", At: at, By: ok.By}}, false},
		{"date", map[string]Account{EnvStaging: {URL: ok.URL, By: ok.By}}, false},
		{"administrateur", map[string]Account{EnvStaging: {URL: ok.URL, At: at}}, false},
	} {
		st := NewState()
		st.Accounts = c.accs
		if err := st.check(); (err == nil) != c.good {
			t.Errorf("%s : %v", c.name, err)
		}
	}
	s := &StateStore{Dir: filepath.Join(t.TempDir(), "state")}
	if err := os.Mkdir(s.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st := NewState()
	st.Accounts = map[string]Account{EnvStaging: ok}
	if err := s.Save(st); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil || got.Accounts[EnvStaging].URL != ok.URL || !got.Accounts[EnvStaging].At.Equal(at) {
		t.Errorf("%+v %v", got.Accounts, err)
	}
	b, _ := os.ReadFile(filepath.Join(s.Dir, stateFile))
	if !strings.Contains(string(b), `"accounts"`) || strings.Contains(string(b), "PRIVATE") {
		t.Errorf("%s", b)
	}
}
