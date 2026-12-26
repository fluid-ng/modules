// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/admin/demo"
)

// spy wraps the demo directory and counts what reaches it.
type spy struct {
	admin.Directory
	aliases       map[string]string // addresses Account answers for another account, as Zimbra does for an alias
	passwordErr   error             // what SetPassword answers instead of the demo
	mu            sync.Mutex
	logouts       []string
	writes        int
	tokens        []string
	logins        []string              // accounts given to Login
	locale        string                // zimbraPrefLocale that Whoami tells, when set
	unreadSystem  bool                  // Whoami could not read zimbraIsSystemAccount: SystemRead is false, System too
	grantCalls    int                   // GrantRight and RevokeRight that reached the directory
	groupCalls    int                   // CreateGroup, AddGroupMembers and RemoveGroupMembers that reached it
	listGone      int                   // RenameGroup and DeleteGroup that reached the directory
	dynamic       string                // a group GroupMembers returns as a dynamic one
	failRight     string                // a right GrantRight refuses, as the server would
	leak          []admin.Account       // accounts a search of the whole directory gets besides its answer
	searchMore    bool                  // a search of the whole directory says there are more
	searches      int                   // searches of the whole directory that reached the directory
	holderCalls   int                   // COSHolders that reached the directory
	holdersEmpty  bool                  // COSHolders counts nothing, as a token that lists little would
	holdersFlipAt int                   // the count that finds the class held, since the last one (0: none)
	afterGroup    func()                // called once CreateGroup has created the group
	servicesErr   error                 // what ServiceStatus answers instead of the demo
	services      []admin.ServiceState  // what ServiceStatus answers instead of the demo, when set
	unlisted      []string              // servers Servers leaves out although Server finds them (no listServer on them)
	serversErr    error                 // what Servers answers instead of the list
	serverErr     error                 // what Server answers instead of the server
	queueErr      error                 // what QueueCounts answers instead of the demo
	queueCalls    int                   // QueueAction and QueueFlush that reached the directory
	noOwnCOS      string                // an account Account returns without zimbraCOSId, as one created without a class
	domainCOS     string                // the default class of service Domain returns, when set
	deniedAttr    string                // an attribute Server and GlobalConfig return as the server would not show it (pd)
	cosCalls      int                   // ModifyCOS that reached the directory
	certs         []admin.Certificate   // what Certificates answers instead of the demo, when set
	certsErr      error                 // what Certificates answers instead of the demo, when set
	certCalls     int                   // Certificates calls that reached the directory
	certsGate     chan struct{}         // when set, Certificates answers only once it is closed
	cosErr        error                 // what AllCOS answers instead of the demo
	deployCalls   int                   // DeployCommercial that reached the directory
	scanning      bool                  // Queue answers as the server does while it reads the queue again: empty, scan
	scanFlag      bool                  // Queue answers the demo's messages, the server still reading
	scannedAt     time.Time             // when set, the time of the server's last reading Queue answers
	queueScans    []bool                // the scan asked of each Queue call
	imapd         string                // a server Servers returns with imapd among its services
	deleteHook    func(id string) error // called by DeleteAccount first: an error stands for the server's
	aliasErr      error                 // what AddAlias answers instead of the demo
	passwords     []string              // what SetPassword received, in order
	rights        *admin.Rights         // what Rights answers instead of the demo, when set
	codeErr       error                 // what LoginCode answers instead of the demo, when set
	loginErr      error                 // what Login answers instead of the demo, when set
	loginHook     func()                // called by Login first, outside the lock
	reach         *admin.Reach          // what Reach answers instead of the demo, when set
	reachErr      error                 // what Reach answers instead of the demo, when set
	reachCalls    int                   // Reach calls that reached the directory
	admins        []admin.Account       // what Admins answers instead of the demo, when set
	adminsErr     error                 // what Admins answers instead of the demo, when set
	adminsCalls   int                   // Admins calls that reached the directory
	// openGlobal: Grants on the global grant answers an empty list to anyone, as the server does to a
	// delegated administrator who holds viewGrants there.
	openGlobal bool
	// proxyMode: when set, zimbraReverseProxyMailMode as Server answers it, the server's own value then
	// the global one ("" for none). The effective value is the server's own, else the global one, as
	// applyConfig gives it.
	proxyMode *[2]string

	catalogErr   error // what RightCatalog answers instead of the demo, when set
	catalogCalls int   // RightCatalog calls that reached the directory

	unmarked string // a group Group returns without zimbraIsAdminGroup, as one unmarked after its grants
	// roleKept: a list GroupMembers returns with zimbraIsAdminGroup kept back (pd), as the server
	// answers an administrator who may not read it.
	roleKept string
	// what reached the directory for lists.
	listCreated []admin.Attrs // CreateGroup's attributes, in order
	listMods    []admin.Attrs // ModifyGroup's attributes, in order
	listAliases int           // AddGroupAlias and RemoveGroupAlias calls

	// described: a domain Domain answers to anyone, by its name alone, and whose accounts Accounts
	// answers as none, where the demo would refuse them.
	described string

	// grantsErr, what Grants answers for a target, by its name ("" for the global grants),
	// instead of the demo; membershipsErr, what GroupMemberships answers instead of the demo.
	grantsErr      map[string]error
	membershipsErr error
	// accountErr, what Account answers for an account, by its name, instead of the demo.
	accountErr map[string]error
}

func (s *spy) Whoami(ctx context.Context) (admin.Identity, error) {
	id, err := s.Directory.Whoami(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.locale != "" {
		id.Locale = s.locale
	}
	if s.unreadSystem {
		id.SystemRead, id.System = false, false
	}
	return id, err
}

func (s *spy) Admins(ctx context.Context) ([]admin.Account, error) {
	s.mu.Lock()
	s.adminsCalls++
	list, err := s.admins, s.adminsErr
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if list != nil {
		return list, nil
	}
	return s.Directory.Admins(ctx)
}

func (s *spy) RightCatalog(ctx context.Context, targetType string) ([]admin.RightInfo, error) {
	s.mu.Lock()
	s.catalogCalls++
	err := s.catalogErr
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return s.Directory.RightCatalog(ctx, targetType)
}

func (s *spy) Grants(ctx context.Context, targetType, target string) ([]admin.Grant, error) {
	s.mu.Lock()
	open := s.openGlobal
	err, failing := s.grantsErr[strings.ToLower(target)]
	s.mu.Unlock()
	if failing {
		return nil, err
	}
	if open && targetType == admin.TargetGlobal {
		return nil, nil
	}
	return s.Directory.Grants(ctx, targetType, target)
}

func (s *spy) Reach(ctx context.Context) (admin.Reach, error) {
	s.mu.Lock()
	s.reachCalls++
	r, err := s.reach, s.reachErr
	s.mu.Unlock()
	if err != nil {
		return admin.Reach{}, err
	}
	if r != nil {
		return *r, nil
	}
	return s.Directory.Reach(ctx)
}

func (s *spy) Rights(ctx context.Context, targetType, target string) (admin.Rights, error) {
	s.mu.Lock()
	r := s.rights
	s.mu.Unlock()
	if r != nil {
		return *r, nil
	}
	return s.Directory.Rights(ctx, targetType, target)
}

func (s *spy) Queue(ctx context.Context, server, queue string, scan bool, f admin.QueueFilter, offset, limit int) (admin.QueuePage, error) {
	s.mu.Lock()
	scanning := s.scanning
	s.queueScans = append(s.queueScans, scan)
	s.mu.Unlock()
	if scanning {
		// As Zimbra: while it reads, the time of its reading is the current time (getScanTime).
		return admin.QueuePage{Scanning: true, ScannedAt: time.Now(), Summary: map[string][]admin.QueueTerm{}}, nil
	}
	p, err := s.Directory.Queue(ctx, server, queue, scan, f, offset, limit)
	s.mu.Lock()
	p.Scanning = p.Scanning || s.scanFlag
	if !s.scannedAt.IsZero() {
		p.ScannedAt = s.scannedAt
	}
	s.mu.Unlock()
	return p, err
}

func (s *spy) Servers(ctx context.Context) ([]admin.Server, error) {
	out, err := s.Directory.Servers(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.serversErr != nil {
		return nil, s.serversErr
	}
	out = slices.DeleteFunc(out, func(x admin.Server) bool { return slices.Contains(s.unlisted, x.Name) })
	for i := range out {
		if out[i].Name == s.imapd {
			out[i].Attrs = out[i].Attrs.Clone()
			out[i].Attrs["zimbraServiceEnabled"] = append(out[i].Attrs["zimbraServiceEnabled"], "imapd")
		}
	}
	return out, err
}

func (s *spy) DeployCommercial(ctx context.Context, serverID string, chain admin.CertChain) error {
	s.mu.Lock()
	s.deployCalls++
	s.mu.Unlock()
	return s.Directory.DeployCommercial(ctx, serverID, chain)
}

func (s *spy) Domain(ctx context.Context, name string) (*admin.Domain, error) {
	d, err := s.Directory.Domain(ctx, name)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil && s.described != "" && strings.EqualFold(name, s.described) {
		d, err = &admin.Domain{ID: "id-" + s.described, Name: s.described, Attrs: admin.Attrs{}}, nil
	}
	if d != nil && s.domainCOS != "" {
		d.Attrs.Set("zimbraDomainDefaultCOSId", s.domainCOS)
	}
	return d, err
}

func (s *spy) COSHolders(ctx context.Context, id string, limit int) (admin.COSHolders, error) {
	s.mu.Lock()
	s.holderCalls++
	empty, flip := s.holdersEmpty, s.holderCalls == s.holdersFlipAt
	s.mu.Unlock()
	if flip { // a class given to an account since the last count
		return admin.COSHolders{Accounts: 1}, nil
	}
	if empty { // what a token that lists little would get: nothing counted, whoever holds the class
		return admin.COSHolders{}, nil
	}
	return s.Directory.COSHolders(ctx, id, limit)
}

func (s *spy) Accounts(ctx context.Context, domain, query string, offset, limit int) (admin.AccountPage, error) {
	s.mu.Lock()
	described := s.described != "" && strings.EqualFold(domain, s.described)
	s.mu.Unlock()
	if described {
		return admin.AccountPage{}, nil
	}
	p, err := s.Directory.Accounts(ctx, domain, query, offset, limit)
	s.mu.Lock()
	defer s.mu.Unlock()
	if domain == "" {
		s.searches++
	}
	if domain == "" { // a search of the whole directory, which a server that answers too much would fill
		p.Accounts = append(p.Accounts, s.leak...)
		p.More = p.More || s.searchMore
	}
	return p, err
}

func (s *spy) Account(ctx context.Context, name string) (*admin.Account, error) {
	s.mu.Lock()
	if to, ok := s.aliases[strings.ToLower(name)]; ok {
		name = to
	}
	failing, refused := s.accountErr[strings.ToLower(name)]
	s.mu.Unlock()
	if refused {
		return nil, failing
	}
	a, err := s.Directory.Account(ctx, name)
	s.mu.Lock()
	defer s.mu.Unlock()
	if a != nil && strings.EqualFold(a.Name, s.noOwnCOS) {
		delete(a.Attrs, "zimbraCOSId")
	}
	return a, err
}

func (s *spy) Group(ctx context.Context, name string) (*admin.Group, error) {
	g, err := s.Directory.Group(ctx, name)
	s.mu.Lock()
	defer s.mu.Unlock()
	if g != nil && strings.EqualFold(g.Name, s.unmarked) {
		delete(g.Attrs, "zimbraIsAdminGroup")
	}
	return g, err
}

func (s *spy) AllCOS(ctx context.Context) ([]admin.COS, error) {
	s.mu.Lock()
	err := s.cosErr
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return s.Directory.AllCOS(ctx)
}

func (s *spy) QueueCounts(ctx context.Context, server string) ([]admin.QueueCount, error) {
	s.mu.Lock()
	err := s.queueErr
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return s.Directory.QueueCounts(ctx, server)
}

func (s *spy) QueueAction(ctx context.Context, server, queue, op string, ids []string) error {
	s.mu.Lock()
	s.queueCalls++
	s.mu.Unlock()
	return s.Directory.QueueAction(ctx, server, queue, op, ids)
}

func (s *spy) QueueFlush(ctx context.Context, server string) error {
	s.mu.Lock()
	s.queueCalls++
	s.mu.Unlock()
	return s.Directory.QueueFlush(ctx, server)
}

func (s *spy) ServiceStatus(ctx context.Context) ([]admin.ServiceState, error) {
	s.mu.Lock()
	err, rows := s.servicesErr, s.services
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if rows != nil {
		return rows, nil
	}
	return s.Directory.ServiceStatus(ctx)
}

func (s *spy) Logout(ctx context.Context, token string) error {
	s.mu.Lock()
	s.logouts = append(s.logouts, token)
	s.mu.Unlock()
	return s.Directory.Logout(ctx, token)
}

func (s *spy) LoginCode(ctx context.Context, account, provisional, code string) (string, error) {
	s.mu.Lock()
	codeErr := s.codeErr
	s.mu.Unlock()
	if codeErr != nil {
		return "", codeErr
	}
	t, err := s.Directory.LoginCode(ctx, account, provisional, code)
	if err == nil {
		s.mu.Lock()
		s.tokens = append(s.tokens, t, provisional)
		s.mu.Unlock()
	}
	return t, err
}

func (s *spy) Login(ctx context.Context, account, password string) (string, error) {
	s.mu.Lock()
	s.logins = append(s.logins, account)
	loginErr, hook := s.loginErr, s.loginHook
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	if loginErr != nil {
		return "", loginErr
	}
	return s.Directory.Login(ctx, account, password)
}

func (s *spy) GrantRight(ctx context.Context, g admin.Grant) error {
	s.mu.Lock()
	s.grantCalls++
	fail := s.failRight != "" && g.Right == s.failRight
	s.mu.Unlock()
	if fail {
		return &admin.Invalid{Code: "account.NO_SUCH_RIGHT", Reason: "no such right: " + g.Right}
	}
	return s.Directory.GrantRight(ctx, g)
}

func (s *spy) CreateGroup(ctx context.Context, name string, attrs admin.Attrs) (*admin.Group, error) {
	s.mu.Lock()
	s.groupCalls++
	s.listCreated = append(s.listCreated, attrs.Clone())
	after := s.afterGroup
	s.mu.Unlock()
	g, err := s.Directory.CreateGroup(ctx, name, attrs)
	if err == nil && after != nil {
		after()
	}
	return g, err
}

func (s *spy) AddGroupMembers(ctx context.Context, id string, members []string) error {
	s.mu.Lock()
	s.groupCalls++
	s.mu.Unlock()
	return s.Directory.AddGroupMembers(ctx, id, members)
}

func (s *spy) RemoveGroupMembers(ctx context.Context, id string, members []string) error {
	s.mu.Lock()
	s.groupCalls++
	s.mu.Unlock()
	return s.Directory.RemoveGroupMembers(ctx, id, members)
}

func (s *spy) RevokeRight(ctx context.Context, g admin.Grant) error {
	s.mu.Lock()
	s.grantCalls++
	s.mu.Unlock()
	return s.Directory.RevokeRight(ctx, g)
}

func (s *spy) Server(ctx context.Context, name string) (*admin.Server, error) {
	sv, err := s.Directory.Server(ctx, name)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.serverErr != nil {
		return nil, s.serverErr
	}
	if sv != nil && s.proxyMode != nil {
		const mode = "zimbraReverseProxyMailMode"
		own, global := s.proxyMode[0], s.proxyMode[1]
		delete(sv.Attrs, mode)
		delete(sv.Effective, mode)
		if own != "" {
			sv.Attrs[mode] = []string{own}
		}
		if eff := cmp.Or(own, global); eff != "" {
			sv.Effective[mode] = []string{eff}
		}
	}
	if sv != nil && s.deniedAttr != "" {
		delete(sv.Attrs, s.deniedAttr)
		delete(sv.Effective, s.deniedAttr)
		sv.Denied = append(sv.Denied, s.deniedAttr)
	}
	return sv, err
}

func (s *spy) Certificates(ctx context.Context, serverID string) ([]admin.Certificate, error) {
	s.mu.Lock()
	s.certCalls++
	certs, certsErr, gate := s.certs, s.certsErr, s.certsGate
	s.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if certsErr != nil {
		return nil, certsErr
	}
	if certs != nil {
		return certs, nil
	}
	return s.Directory.Certificates(ctx, serverID)
}

func (s *spy) ModifyCOS(ctx context.Context, id string, attrs admin.Attrs) (*admin.COS, error) {
	s.mu.Lock()
	s.cosCalls++
	s.mu.Unlock()
	return s.Directory.ModifyCOS(ctx, id, attrs)
}

func (h *harness) cosWrites() int {
	h.spy.mu.Lock()
	defer h.spy.mu.Unlock()
	return h.spy.cosCalls
}

func (s *spy) GlobalConfig(ctx context.Context) (*admin.Config, error) {
	c, err := s.Directory.GlobalConfig(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if c != nil && s.deniedAttr != "" {
		delete(c.Attrs, s.deniedAttr)
		c.Denied = append(c.Denied, s.deniedAttr)
	}
	return c, err
}

func (s *spy) ModifyConfig(ctx context.Context, attrs admin.Attrs) (*admin.Config, error) {
	s.mu.Lock()
	s.writes++
	s.mu.Unlock()
	return s.Directory.ModifyConfig(ctx, attrs)
}

func (s *spy) ModifyServer(ctx context.Context, id string, attrs admin.Attrs) (*admin.Server, error) {
	s.mu.Lock()
	s.writes++
	s.mu.Unlock()
	return s.Directory.ModifyServer(ctx, id, attrs)
}

func (s *spy) SetPassword(ctx context.Context, id, password string) error {
	s.mu.Lock()
	s.passwords = append(s.passwords, password)
	failing := s.passwordErr
	s.mu.Unlock()
	if failing != nil {
		return failing
	}
	return s.Directory.SetPassword(ctx, id, password)
}

func (s *spy) ModifyAccount(ctx context.Context, id string, attrs admin.Attrs) (*admin.Account, error) {
	s.mu.Lock()
	s.writes++
	s.mu.Unlock()
	return s.Directory.ModifyAccount(ctx, id, attrs)
}

type harness struct {
	t      *testing.T
	srv    *httptest.Server
	client *http.Client
	spy    *spy
	audit  string
	server *Server
	// accept is the Accept-Language the harness's requests carry; "" is none, and then the language TestMain
	// gives the console (French).
	accept string
}

// acceptLanguage gives each request of a harness its language.
type acceptLanguage struct{ h *harness }

func (a acceptLanguage) RoundTrip(r *http.Request) (*http.Response, error) {
	if a.h.accept != "" && r.Header.Get("Accept-Language") == "" {
		r = r.Clone(r.Context())
		r.Header.Set("Accept-Language", a.h.accept)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// inFrench makes the pages of the harness the French ones: the tests that read a page's words in French.
func (h *harness) inFrench() *harness {
	h.accept = "fr"
	return h
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	return newHarnessAt(t, time.Time{})
}

// newHarnessAt: given a time, the demo is seeded at that time and the console's clock stays on it.
func newHarnessAt(t *testing.T, at time.Time) *harness {
	t.Helper()
	seed := at
	if seed.IsZero() {
		seed = time.Now()
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.jsonl")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	a, err := OpenAudit(path, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	sp := &spy{Directory: demo.New(seed)}
	s, err := New(sp, "/ngadmin", a, log, true)
	if err != nil {
		t.Fatal(err)
	}
	if !at.IsZero() {
		s.now = func() time.Time { return at }
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	h := &harness{t: t, srv: srv, client: c, spy: sp, audit: path, server: s}
	c.Transport = acceptLanguage{h}
	return h
}

func (h *harness) get(path string) (*http.Response, string) {
	h.t.Helper()
	res, err := h.client.Get(h.srv.URL + path)
	if err != nil {
		h.t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	return res, string(b)
}

var csrfField = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// csrf reads the token from a page of the console.
func (h *harness) csrf(path string) string {
	_, body := h.get(path)
	m := csrfField.FindStringSubmatch(body)
	if m == nil {
		h.t.Fatalf("pas de jeton CSRF dans %s", path)
	}
	return m[1]
}

// post sends a form as a browser does from a page of the console: same-origin.
func (h *harness) post(path string, form url.Values) (*http.Response, string) {
	h.t.Helper()
	req, err := http.NewRequest(http.MethodPost, h.srv.URL+path, strings.NewReader(form.Encode()))
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	res, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	return res, string(b)
}

// signIn signs in to the demo directory with the code.
func (h *harness) signIn(account string) {
	h.t.Helper()
	tok := h.csrf("/ngadmin/connexion")
	res, body := h.post("/ngadmin/connexion", url.Values{"csrf": {tok}, "compte": {account}, "motdepasse": {"demo"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `name="code"`) {
		h.t.Fatalf("pas de demande de code : %d", res.StatusCode)
	}
	res, _ = h.post("/ngadmin/connexion/code", url.Values{"csrf": {tok}, "code": {demo.Code}})
	if res.StatusCode != http.StatusSeeOther {
		h.t.Fatalf("code refusé : %d", res.StatusCode)
	}
}

func (h *harness) auditLines() string {
	b, err := os.ReadFile(h.audit)
	if err != nil {
		h.t.Fatal(err)
	}
	return string(b)
}

func TestSignInRefusedWithoutSecondFactor(t *testing.T) {
	h := newHarness(t)
	h.server.RequireSecondFactor(true)
	tok := h.csrf("/ngadmin/connexion")
	res, body := h.post("/ngadmin/connexion", url.Values{"csrf": {tok}, "compte": {"sans2fa@exemple.test"}, "motdepasse": {"demo"}})
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body, "exige la double authentification") {
		t.Fatalf("attendu un refus, eu %d", res.StatusCode)
	}
	if len(h.spy.logouts) != 1 {
		t.Errorf("le jeton ouvert sur le seul mot de passe doit être révoqué : %d révocation(s)", len(h.spy.logouts))
	}
	for _, c := range res.Cookies() {
		if c.Name == cookieSession && c.Value != "" {
			t.Error("aucune session ne doit s'ouvrir")
		}
	}
	if !strings.Contains(h.auditLines(), `"detail":"without a second factor"`) {
		t.Error("le refus doit être au journal")
	}
	// Témoin : la même page, pour le compte qui a un second facteur, demande le code.
	_, body = h.post("/ngadmin/connexion", url.Values{"csrf": {tok}, "compte": {"admin@exemple.test"}, "motdepasse": {"demo"}})
	if !strings.Contains(body, `name="code"`) {
		t.Error("témoin : le compte avec second facteur doit recevoir la demande de code")
	}
}

// A code whose request may have reached Zimbra counts, even when it fails on its way: a client
// that cut each connection would otherwise try codes for free. Only a connection that could not
// be opened gives the attempt back.
func TestCodeAttemptKeptUnlessNeverSent(t *testing.T) {
	for _, c := range []struct {
		name    string
		err     error
		limited bool
	}{
		{"requête abandonnée par le client", context.Canceled, true},
		{"délai dépassé en chemin", context.DeadlineExceeded, true},
		{"connexion impossible", &url.Error{Op: "Post", URL: "https://zimbra:7071/service/admin/soap", Err: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			tok := h.csrf("/ngadmin/connexion")
			_, body := h.post("/ngadmin/connexion", url.Values{"csrf": {tok}, "compte": {"admin@exemple.test"}, "motdepasse": {"demo"}})
			if !strings.Contains(body, `name="code"`) {
				t.Fatal("pas de demande de code")
			}
			h.spy.mu.Lock()
			h.spy.codeErr = c.err
			h.spy.mu.Unlock()
			for i := 0; i < loginRules.Pair.Limit; i++ {
				if res, _ := h.post("/ngadmin/connexion/code", url.Values{"csrf": {tok}, "code": {"000000"}}); res.StatusCode != http.StatusBadGateway {
					t.Fatalf("essai %d : %d, attendu 502", i+1, res.StatusCode)
				}
			}
			h.spy.mu.Lock()
			h.spy.codeErr = nil
			h.spy.mu.Unlock()
			res, _ := h.post("/ngadmin/connexion/code", url.Values{"csrf": {tok}, "code": {demo.Code}})
			if limited := res.StatusCode == http.StatusTooManyRequests; limited != c.limited {
				t.Errorf("après %d échecs en chemin, le bon code : %d (limité attendu : %v)", loginRules.Pair.Limit, res.StatusCode, c.limited)
			}
		})
		// The password, the same way.
		t.Run(c.name+", mot de passe", func(t *testing.T) {
			h := newHarness(t)
			tok := h.csrf("/ngadmin/connexion")
			h.spy.mu.Lock()
			h.spy.loginErr = c.err
			h.spy.mu.Unlock()
			for i := 0; i < loginRules.Pair.Limit; i++ {
				if res, _ := h.post("/ngadmin/connexion", url.Values{"csrf": {tok}, "compte": {"admin@exemple.test"}, "motdepasse": {"x"}}); res.StatusCode != http.StatusBadGateway {
					t.Fatalf("essai %d : %d, attendu 502", i+1, res.StatusCode)
				}
			}
			h.spy.mu.Lock()
			h.spy.loginErr = nil
			h.spy.mu.Unlock()
			res, _ := h.post("/ngadmin/connexion", url.Values{"csrf": {tok}, "compte": {"admin@exemple.test"}, "motdepasse": {"demo"}})
			if limited := res.StatusCode == http.StatusTooManyRequests; limited != c.limited {
				t.Errorf("après %d échecs en chemin, le bon mot de passe : %d (limité attendu : %v)", loginRules.Pair.Limit, res.StatusCode, c.limited)
			}
		})
	}
}

func TestSystemAccountRefused(t *testing.T) {
	h := newHarness(t)
	tok := h.csrf("/ngadmin/connexion")
	res, body := h.post("/ngadmin/connexion", url.Values{"csrf": {tok}, "compte": {"zcs-ng-exporter@exemple.test"}, "motdepasse": {"demo"}})
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body, "compte technique") {
		t.Fatalf("le compte de l'exporteur doit être refusé comme compte technique : %d", res.StatusCode)
	}
	if len(h.spy.logouts) != 1 {
		t.Errorf("son jeton doit être révoqué : %d", len(h.spy.logouts))
	}
}

func TestTokenNeverReachesBrowser(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	u, _ := url.Parse(h.srv.URL + "/ngadmin/")
	if len(h.spy.tokens) != 2 {
		t.Fatalf("jetons vus : %d", len(h.spy.tokens))
	}
	for _, c := range h.client.Jar.Cookies(u) {
		for _, tok := range h.spy.tokens {
			if strings.Contains(c.Value, tok) {
				t.Errorf("le cookie %s porte un jeton Zimbra", c.Name)
			}
		}
	}
	_, body := h.get("/ngadmin/domaines")
	for _, tok := range h.spy.tokens {
		if strings.Contains(body, tok) {
			t.Error("la page contient un jeton Zimbra")
		}
	}
	if !strings.Contains(body, "exemple.test") {
		t.Error("témoin : la page des domaines doit lister les domaines")
	}
}

func TestWrongCodeThenExpiredRequest(t *testing.T) {
	h := newHarness(t)
	tok := h.csrf("/ngadmin/connexion")
	h.post("/ngadmin/connexion", url.Values{"csrf": {tok}, "compte": {"admin@exemple.test"}, "motdepasse": {"demo"}})
	res, _ := h.post("/ngadmin/connexion/code", url.Values{"csrf": {tok}, "code": {"000000"}})
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("mauvais code : %d", res.StatusCode)
	}
	h.server.now = func() time.Time { return time.Now().Add(pendingAge + time.Minute) }
	res, body := h.post("/ngadmin/connexion/code", url.Values{"csrf": {tok}, "code": {demo.Code}})
	if res.StatusCode != http.StatusUnauthorized || !strings.Contains(body, "expiré") {
		t.Errorf("une demande de code trop vieille doit expirer : %d", res.StatusCode)
	}
}

func TestCSRFRequired(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	before := h.spy.writes
	res, _ := h.post("/ngadmin/comptes/admin@exemple.test", url.Values{"champs": {"nomaffiche"}, "nomaffiche": {"X"}})
	if res.StatusCode != http.StatusForbidden || h.spy.writes != before {
		t.Errorf("sans jeton CSRF : %d, %d écriture(s)", res.StatusCode, h.spy.writes-before)
	}
	tok := h.csrf("/ngadmin/comptes/admin@exemple.test")
	res, _ = h.post("/ngadmin/comptes/admin@exemple.test", url.Values{"csrf": {tok}, "champs": {"nomaffiche"}, "nomaffiche": {"X"}})
	if res.StatusCode != http.StatusSeeOther || h.spy.writes != before+1 {
		t.Errorf("témoin, avec le jeton : %d, %d écriture(s)", res.StatusCode, h.spy.writes-before)
	}
}

func TestAuditIntentionBeforeActAndNoSecret(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/comptes/camille.bernard@exemple.test")
	secret := "Un-Secret-Tres-Long-2026"
	res, _ := h.post("/ngadmin/comptes/camille.bernard@exemple.test/motdepasse",
		url.Values{"csrf": {tok}, "motdepasse": {secret}, "confirmation": {secret}, "doitchanger": {"on"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("changement de mot de passe : %d", res.StatusCode)
	}
	log := h.auditLines()
	if strings.Contains(log, secret) {
		t.Fatal("le mot de passe est dans le journal")
	}
	i := strings.Index(log, `"phase":"intention","admin"`)
	j := strings.Index(log, `"phase":"resultat"`)
	if i < 0 || j < 0 || i > j || !strings.Contains(log, `"motdepasse":"changed"`) {
		t.Errorf("intention puis résultat attendus :\n%s", log)
	}
	if n, err := VerifyAudit([]string{h.audit}); err != nil || n < 3 {
		t.Errorf("chaîne : %d, %v", n, err)
	}
}

func TestAuditDownMeansNoAct(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/comptes/camille.bernard@exemple.test")
	h.server.audit.Close()
	before := h.spy.writes
	res, body := h.post("/ngadmin/comptes/camille.bernard@exemple.test", url.Values{"csrf": {tok}, "champs": {"nomaffiche"}, "nomaffiche": {"Autre"}})
	if res.StatusCode != http.StatusServiceUnavailable || h.spy.writes != before || !strings.Contains(body, "sans trace") {
		t.Errorf("journal fermé : %d, %d écriture(s)", res.StatusCode, h.spy.writes-before)
	}
}

func TestVerifyAuditDetectsTampering(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.get("/ngadmin/comptes/camille.bernard@exemple.test")
	h.get("/ngadmin/comptes/louis.moreau@exemple.test")
	if _, err := VerifyAudit([]string{h.audit}); err != nil {
		t.Fatalf("témoin : la chaîne d'origine doit être intacte : %v", err)
	}
	b, _ := os.ReadFile(h.audit)
	tampered := bytes.Replace(b, []byte("camille.bernard"), []byte("camille.bernarX"), 1)
	if bytes.Equal(b, tampered) {
		t.Fatal("rien à altérer")
	}
	os.WriteFile(h.audit, tampered, 0o600)
	if _, err := VerifyAudit([]string{h.audit}); err == nil || !strings.Contains(err.Error(), "broken") {
		t.Errorf("une ligne modifiée doit rompre la chaîne : %v", err)
	}
}

func TestUncheckedBoxOverUnsetWritesNothing(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/comptes/louis.moreau@exemple.test")
	_, body := h.get("/ngadmin/comptes/louis.moreau@exemple.test")
	champs := regexp.MustCompile(`name="champs" value="([^"]+)"`).FindStringSubmatch(body)[1]
	form := url.Values{"csrf": {tok}, "champs": {champs}}
	for _, f := range regexp.MustCompile(`name="(nomaffiche|prenom|nom|description|quota)" value="([^"]*)"`).FindAllStringSubmatch(body, -1) {
		form.Set(f[1], f[2])
	}
	form.Set("etat", regexp.MustCompile(`name="etat"[^>]*>(?s:.*?)<option value="([a-z]+)" selected`).FindStringSubmatch(body)[1])
	if m := regexp.MustCompile(`<option value="([0-9a-f-]+)" selected`).FindStringSubmatch(body); m != nil {
		form.Set("cos", m[1])
	}
	before := h.spy.writes
	res, _ := h.post("/ngadmin/comptes/louis.moreau@exemple.test", form)
	if res.StatusCode != http.StatusSeeOther || h.spy.writes != before {
		t.Errorf("le formulaire renvoyé tel quel ne doit rien écrire : %d, %d écriture(s)", res.StatusCode, h.spy.writes-before)
	}
}

func TestDelegatedAdminRefusals(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	_, body := h.get("/ngadmin/domaines")
	if strings.Contains(body, `href="/ngadmin/domaines/exemple.test"`) || !strings.Contains(body, "filiale.test") {
		t.Error("l'admin délégué ne voit que son domaine")
	}
	res, body := h.get("/ngadmin/comptes/camille.bernard@exemple.test")
	if res.StatusCode != http.StatusNotFound || strings.Contains(body, "need right") {
		t.Errorf("compte hors de son domaine (répond comme un compte absent) : %d", res.StatusCode)
	}
	tok := h.csrf("/ngadmin/comptes/hugo.lambert@filiale.test")
	res, body = h.post("/ngadmin/comptes/hugo.lambert@filiale.test", url.Values{"csrf": {tok}, "champs": {"quota"}, "quota": {"500"}})
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body, "zimbraDomainAdminMaxMailQuota") {
		t.Errorf("quota au-delà du plafond : %d", res.StatusCode)
	}
	res, _ = h.post("/ngadmin/comptes/hugo.lambert@filiale.test", url.Values{"csrf": {tok}, "champs": {"quota"}, "quota": {"80"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Errorf("témoin, sous le plafond : %d", res.StatusCode)
	}
	if !strings.Contains(h.auditLines(), `"resultat":"refuse","code":"service.PERM_DENIED"`) {
		t.Error("le refus du serveur doit être au journal")
	}
}

func TestSessionIdleExpiry(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	if res, _ := h.get("/ngadmin/domaines"); res.StatusCode != http.StatusOK {
		t.Fatalf("témoin : %d", res.StatusCode)
	}
	h.server.now = func() time.Time { return time.Now().Add(idleTimeout + time.Minute) }
	res, _ := h.get("/ngadmin/domaines")
	if res.StatusCode != http.StatusSeeOther || !strings.Contains(res.Header.Get("Location"), "/ngadmin/connexion") {
		t.Errorf("session inactive : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
}

func TestSecurityHeaders(t *testing.T) {
	h := newHarness(t)
	res, _ := h.get("/ngadmin/connexion")
	csp := res.Header.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'self'", "script-src 'self'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP sans %q : %s", want, csp)
		}
	}
	if res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("X-Frame-Options") != "DENY" {
		t.Error("no-store et DENY attendus")
	}
}

// The CSP forbids inline styles and scripts: the templates must not rely on them.
func TestTemplatesHaveNoInlineCode(t *testing.T) {
	names, err := fs.Glob(templatesFS, "templates/*.html")
	if err != nil || len(names) < 2 {
		t.Fatalf("gabarits : %v %v", names, err)
	}
	for _, name := range names {
		b, err := templatesFS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, re := range []*regexp.Regexp{regexp.MustCompile(`\sstyle=`), regexp.MustCompile(`<script>`), regexp.MustCompile(`\son[a-z]+=`)} {
			if loc := re.FindIndex(b); loc != nil {
				t.Errorf("%s : code en ligne : %q", name, b[loc[0]:min(len(b), loc[1]+20)])
			}
		}
	}
}

// The templates share one namespace: a second {{define}} of a name silently replaces the first,
// in whichever file it comes.
func TestTemplateNamesUnique(t *testing.T) {
	names, err := fs.Glob(templatesFS, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	define := regexp.MustCompile(`\{\{-?\s*define\s+"([^"]+)"`)
	for _, name := range names {
		b, err := templatesFS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range define.FindAllSubmatch(b, -1) {
			if first, ok := seen[string(m[1])]; ok {
				t.Errorf("gabarit %q défini deux fois : %s et %s", m[1], first, name)
			}
			seen[string(m[1])] = name
		}
	}
	if len(seen) < 10 {
		t.Errorf("trop peu de gabarits lus : %d", len(seen))
	}
}

// What the rights allow must show: a global administrator holds them all (the « * » of AllRights),
// a delegated one only those of his domain.
func TestActionsFollowRights(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	_, body := h.get("/ngadmin/comptes/camille.bernard@exemple.test")
	for _, want := range []string{"/motdepasse\"", "name=\"alias\" placeholder"} {
		if !strings.Contains(body, want) {
			t.Errorf("admin global, fiche de compte : %s attendu", want)
		}
	}
	if _, body = h.get("/ngadmin/domaines/filiale.test"); !strings.Contains(body, "Nouveau compte") {
		t.Error("admin global : « Nouveau compte » attendu")
	}
	if _, body = h.get("/ngadmin/cos"); !strings.Contains(body, "Nouvelle classe, par copie") {
		t.Error("admin global : la copie de classe attendue")
	}
	if _, body = h.get("/ngadmin/domaines"); !strings.Contains(body, "Nouveau domaine") {
		t.Error("admin global : « Nouveau domaine » attendu")
	}

	d := newHarness(t)
	d.signIn("domaine@filiale.test")
	if _, body = d.get("/ngadmin/comptes/hugo.lambert@filiale.test"); !strings.Contains(body, "/motdepasse\"") {
		t.Error("admin délégué, compte de son domaine : le mot de passe attendu")
	}
	if _, body = d.get("/ngadmin/cos"); strings.Contains(body, "Nouvelle classe, par copie") {
		t.Error("admin délégué : pas de copie de classe")
	}
	// An account outside its rights answers as an account that is not there: same status, same page.
	res404, body404 := d.get("/ngadmin/comptes/n-existe-pas@exemple.test")
	res403, body403 := d.get("/ngadmin/comptes/camille.bernard@exemple.test")
	if res403.StatusCode != http.StatusNotFound || res404.StatusCode != http.StatusNotFound ||
		strings.ReplaceAll(body403, "camille.bernard", "x") != strings.ReplaceAll(body404, "n-existe-pas", "x") {
		t.Errorf("compte hors de ses droits : %d, absent : %d, pages différentes : %v", res403.StatusCode, res404.StatusCode,
			strings.ReplaceAll(body403, "camille.bernard", "x") != strings.ReplaceAll(body404, "n-existe-pas", "x"))
	}
	if _, body = d.get("/ngadmin/domaines"); strings.Contains(body, "Nouveau domaine") {
		t.Error("admin délégué : pas de « Nouveau domaine »")
	}
}

// After a refusal, the form keeps what was typed, and the address stays that of the page.
func TestRefusalKeepsInput(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	tok := h.csrf("/ngadmin/comptes/hugo.lambert@filiale.test")
	res, body := h.post("/ngadmin/comptes/hugo.lambert@filiale.test", url.Values{"csrf": {tok}, "champs": {"quota nomaffiche"}, "quota": {"500"}, "nomaffiche": {"Hugo L."}})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("refus attendu : %d", res.StatusCode)
	}
	if !strings.Contains(body, `name="quota" value="500"`) || !strings.Contains(body, `value="Hugo L."`) {
		t.Error("la saisie refusée doit rester dans le formulaire")
	}
	if res.Header.Get("HX-Push-Url") != "false" {
		t.Error("HX-Push-Url: false attendu sur un formulaire montré à nouveau")
	}
	res, body = h.get("/ngadmin/comptes/camille.bernard@exemple.test")
	if res.StatusCode != http.StatusNotFound || strings.Contains(body, "Accès refusé") {
		t.Errorf("un compte hors des droits répond comme un compte absent : %d", res.StatusCode)
	}
}

// htmx must not keep copies of the console's pages: they hold personal data, and its history cache
// lives in sessionStorage. Without hx-history="false", htmx also clones the page before each
// navigation, and WebKit reports the inline styles of its form controls as CSP violations.
func TestNoHistoryCache(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	_, body := h.get("/ngadmin/domaines")
	if !strings.Contains(body, `hx-history="false"`) {
		t.Error(`hx-history="false" attendu sur les pages de la console`)
	}
}

// htmx is copied from the front; both copies must stay the same, so that an update cannot miss one.
func TestHtmxSameAsFront(t *testing.T) {
	front, err := os.ReadFile("../web/static/htmx.min.js")
	if err != nil {
		t.Fatal(err)
	}
	ours, err := staticFS.ReadFile("static/htmx.min.js")
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(front) != sha256.Sum256(ours) {
		t.Error("internal/console/static/htmx.min.js diffère de internal/web/static/htmx.min.js")
	}
}

// ostringAttrs: every attribute of type ostring (octet string) in zimbra-attrs.xml of zm-mailbox
// 10.1.20 (store/conf/attrs). That type is what Zimbra gives its keys, secrets and password
// history: each one is masked. The list is copied, not read: at each new version of zm-mailbox,
// the watch compares it with
//
//	grep -o 'name="[A-Za-z0-9]*" type="ostring"' store/conf/attrs/zimbra-attrs.xml
var ostringAttrs = []string{"zimbraAPNSCertificatePassword", "zimbraAppSpecificPassword", "zimbraAuthTokenKey",
	"zimbraCsrfTokenKey", "zimbraExternalAccountProvisioningKey", "zimbraOAuthAccessor", "zimbraOAuthConsumerCredentials",
	"zimbraPasswordHistory", "zimbraPreAuthKey", "zimbraTwoFactorAuthScratchCodes", "zimbraTwoFactorAuthSecret",
	"zimbraTwoFactorAuthTrustedDeviceTokenKey", "zimbraXMPPServerDialbackKey"}

func TestOctetStringAttributesMasked(t *testing.T) {
	for _, n := range ostringAttrs {
		if !sensitive(n) {
			t.Errorf("%s (ostring) doit être masqué", n)
		}
	}
}

func TestSensitiveAttributes(t *testing.T) {
	for _, n := range []string{"userPassword", "zimbraPasswordHistory", "zimbraTwoFactorAuthSecret", "zimbraAuthTokenKey", "zimbraTwoFactorAuthScratchCodes", "zimbraAuthTokens", "zimbraCsrfTokenData",
		"zimbraTwoFactorAuthTrustedDevices", "zimbraTwoFactorAuthSecretKey", "zimbraTwoFactorCodeForEmail",
		"zimbraTwoFactorAuthTemporaryData", "zimbraDataSourcePassword", "zimbraDataSourceOAuthClientSecret",
		"zimbraDataSourceOAuthRefreshToken", "zimbraGalLdapBindPassword"} {
		if !sensitive(n) {
			t.Errorf("%s doit être masqué", n)
		}
	}
	for _, n := range []string{"zimbraPasswordMustChange", "zimbraPasswordMinLength", "displayName", "zimbraMailQuota",
		"zimbraAuthTokenValidityValue", "zimbraTwoFactorAuthSecretLength", "zimbraTwoFactorScratchCodeLength",
		"zimbraTwoFactorAuthSecretEncoding", "zimbraTwoFactorAuthHashAlgorithm", "zimbraTwoFactorCodeLength",
		"zimbraTwoFactorCodeEmailSubject", "zimbraTwoFactorAuthEnabled"} {
		if sensitive(n) {
			t.Errorf("%s ne doit pas être masqué", n)
		}
	}
}

// accountsCalls is how many searches of the whole directory reached the directory.
func (s *spy) accountsCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.searches
}

// The console does not require a second factor unless it is told to: the password opens the session of an administrator
// who has none, the journal says so, and an account that has one is still asked for its code.
func TestSignInOnThePasswordWhenTheSecondFactorIsNotRequired(t *testing.T) {
	h := newHarness(t)
	tok := h.csrf("/ngadmin/connexion")
	res, _ := h.post("/ngadmin/connexion", url.Values{"csrf": {tok}, "compte": {"sans2fa@exemple.test"}, "motdepasse": {"demo"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("attendu l'entrée, eu %d", res.StatusCode)
	}
	opened := false
	for _, c := range res.Cookies() {
		opened = opened || c.Name == cookieSession && c.Value != ""
	}
	if !opened {
		t.Error("la session doit s'ouvrir")
	}
	if len(h.spy.logouts) != 0 {
		t.Errorf("le jeton ouvert est la session : %d révocation(s)", len(h.spy.logouts))
	}
	if !strings.Contains(h.auditLines(), `"action":"sign_in"`) || !strings.Contains(h.auditLines(), `"detail":"without a second factor"`) {
		t.Error("l'entrée sans second facteur doit être au journal, dite")
	}
	if res, _ := h.get("/ngadmin/domaines"); res.StatusCode != http.StatusOK {
		t.Errorf("la session ouverte sert les pages : %d", res.StatusCode)
	}
	// Témoin : un compte qui a un second facteur le garde.
	h2 := newHarness(t)
	tok = h2.csrf("/ngadmin/connexion")
	_, body := h2.post("/ngadmin/connexion", url.Values{"csrf": {tok}, "compte": {"admin@exemple.test"}, "motdepasse": {"demo"}})
	if !strings.Contains(body, `name="code"`) {
		t.Error("témoin : le compte avec second facteur doit recevoir la demande de code")
	}
}

// An administrator whose second factor is required at the server is told, when the console does not require one, how
// it is taken away: the account's own page.
func TestAdminSheetSaysHowTheServerRequirementGoes(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.setAccount("sans2fa@exemple.test", admin.Attrs{"zimbraFeatureTwoFactorAuthRequired": {"TRUE"}})
	_, body := h.get("/ngadmin/administrateurs/sans2fa@exemple.test")
	if !strings.Contains(body, "continue de l’exiger tant qu’on ne le retire pas") {
		t.Error("la fiche ne dit pas comment l'exigence du serveur se retire")
	}
	h.server.RequireSecondFactor(true)
	_, body = h.get("/ngadmin/administrateurs/sans2fa@exemple.test")
	if strings.Contains(body, "continue de l’exiger") {
		t.Error("exigé par la console : rien à dire de plus")
	}
}

// An administrator that cannot read its own zimbraIsSystemAccount may be a technical account: without a second factor,
// the console does not take false for an answer, and refuses it as it did before the setting; once it is read and
// false, it enters.
func TestSignInOnThePasswordNeedsTheSystemAttributeRead(t *testing.T) {
	h := newHarness(t)
	h.spy.unreadSystem = true
	tok := h.csrf("/ngadmin/connexion")
	res, body := h.post("/ngadmin/connexion", url.Values{"csrf": {tok}, "compte": {"sans2fa@exemple.test"}, "motdepasse": {"demo"}})
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body, "lire son propre attribut zimbraIsSystemAccount") {
		t.Fatalf("attendu un refus, eu %d", res.StatusCode)
	}
	if len(h.spy.logouts) != 1 {
		t.Errorf("le jeton doit être révoqué : %d", len(h.spy.logouts))
	}
	for _, c := range res.Cookies() {
		if c.Name == cookieSession && c.Value != "" {
			t.Error("aucune session ne doit s'ouvrir")
		}
	}
	h.spy.unreadSystem = false
	if res, _ = h.post("/ngadmin/connexion", url.Values{"csrf": {tok}, "compte": {"sans2fa@exemple.test"}, "motdepasse": {"demo"}}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("témoin : lisible et faux, il entre : %d", res.StatusCode)
	}
}

func TestConfirmationOnThePasswordNeedsTheSystemAttributeRead(t *testing.T) {
	h := newHarness(t)
	h.withEAS()
	tok := h.csrf("/ngadmin/connexion")
	if res, _ := h.post("/ngadmin/connexion", url.Values{"csrf": {tok}, "compte": {"sans2fa@exemple.test"}, "motdepasse": {"demo"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("entrée : %d", res.StatusCode)
	}
	h.setAccount(syncName, admin.Attrs{"zimbraCOSId": {h.cosID("default")}})
	h.later(confirmWindow + time.Minute)
	h.spy.unreadSystem = true
	res, body := h.syncPost(syncName, "TRUE", url.Values{"confirmer": {"1"}, "motdepasse": {"x-essai"}})
	if res.StatusCode != http.StatusForbidden || h.fwdAttrs(syncName).Get(mobileSync) == "TRUE" {
		t.Fatalf("attribut illisible : %d, %q", res.StatusCode, h.fwdAttrs(syncName).Get(mobileSync))
	}
	// The refusal says what is wrong, and does not speak of a second factor that the console does not require.
	if !strings.Contains(body, "lire son propre attribut zimbraIsSystemAccount") || strings.Contains(body, "double authentification") {
		t.Errorf("le refus ne dit pas l'attribut illisible : %.300s", body)
	}
}

// Without the setting, naming an administrator requires nothing of their second factor unless asked; with it, as before.
func TestNamingAdministratorsRequiresNothingByDefault(t *testing.T) {
	for _, required := range []bool{false, true} {
		h := newHarness(t)
		h.server.RequireSecondFactor(required)
		h.signIn("admin@exemple.test")
		for _, path := range []string{"/ngadmin/administrateurs", "/ngadmin/administrateurs/nouveau"} {
			_, body := h.get(path)
			boxes := regexp.MustCompile(`<input type="checkbox" name="exiger_2fa"([^>]*)>`).FindAllStringSubmatch(body, -1)
			for _, b := range boxes {
				if checked := strings.Contains(b[1], "checked"); checked != required {
					t.Errorf("%s, exigé %v : case cochée %v", path, required, checked)
				}
			}
			if !required && strings.Contains(body, "la console lui refusera") {
				t.Errorf("%s : une note fausse", path)
			}
		}
	}
}

// The sign-in page says the second factor is required only when the console requires it: it is off by default.
func TestSignInPageSaysTheSecondFactorOnlyWhenRequired(t *testing.T) {
	const required = "La double authentification est exigée."
	for _, on := range []bool{false, true} {
		h := newHarness(t)
		h.server.RequireSecondFactor(on)
		_, body := h.get("/ngadmin/connexion")
		if got := strings.Contains(body, required); got != on {
			t.Errorf("option %v : la page dit l'exigence = %v", on, got)
		}
		if !on && !strings.Contains(body, "Console d&#39;administration du service de courrier.") {
			t.Errorf("option %v : la phrase de la console manque : %.300s", on, body)
		}
	}
}

// The form that names a delegated administrator says what the console does with a second factor, not what it once did:
// with the option off, the account enters with its password, and its code if it has a second factor; with it on, it needs
// an active second factor.
func TestDelegateFormFollowsTheSecondFactorOption(t *testing.T) {
	for _, on := range []bool{false, true} {
		h := newHarness(t)
		h.server.RequireSecondFactor(on)
		h.signIn("admin@exemple.test")
		_, body := h.get("/ngadmin/administrateurs")
		alone, needs := "avec son mot de passe, et son code", "second facteur actif pour entrer"
		if strings.Contains(body, alone) != !on || strings.Contains(body, needs) != on {
			t.Errorf("option %v : seul mot de passe %v, second facteur actif %v", on, strings.Contains(body, alone), strings.Contains(body, needs))
		}
	}
}
