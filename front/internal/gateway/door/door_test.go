// SPDX-License-Identifier: AGPL-3.0-or-later

package door

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/fakecore"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/mcp"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
	"github.com/fluid-ng/modules/front/internal/mail"
)

const (
	accountA = "account-a"
	addressA = "essai-a@example.test"
	accountB = "account-b"
	addressB = "essai-b@example.test"
	// appPassword is the synthetic application password of the test account.
	appPassword = "mdp-application-de-synthese"
)

var clientA = netip.MustParseAddr("203.0.113.7")

// fakeCore plays the authentication port and mailboxd over fakecore's mailboxes. Its Zimbra
// tokens are "zt-<n>"; it keeps the passwords it was given, to see that they were cleared.
type fakeCore struct {
	mail *fakecore.Core

	mu     sync.Mutex
	n      int
	live   map[string]bool
	opened map[string]bool // the tokens mailboxd answered a first request with
	logins int
	given  [][]byte // the password slices Login received
	// secretNames are the names LoginSecret was asked under, and secretLogins how many of them opened.
	secretNames  []string
	secretLogins int
	clientIPs    []string
	ended        []string
	// What goes wrong.
	refuse      bool   // the authentication port refuses the application password or its account
	refuseCode  string // the account fault it refuses with; "": account.AUTH_FAILED
	unusable    bool   // the account cannot be used, refused at the session: mailboxd refuses every new token
	loginErr    error  // Login fails with this
	wrongAcct   bool   // the token opens another account
	openErr     error  // Open fails with this
	endErr      error  // EndSession fails with this
	endHangs    bool   // EndSession never answers
	loc         *time.Location
	pwDate      string // the date of the account's last password change GetInfo gives; "": none
	checks      int    // the calls mailboxd answered or refused
	holds       []hold // the next calls stop in mailboxd, in order
	arrived     chan struct{}
	killFresh   bool  // every new token is ended by mailboxd as soon as it is used
	failNext    error // the next call to mailboxd fails with this, its session alive
	loginStarts chan struct{}
	loginWaits  chan struct{}
	// The account's application passwords, by name, with their creation date (dc), for Retire;
	// retires are its calls, "token name", in order. listErr fails the list, revokeErr the
	// revocation; kept leaves the password in the list after its revocation.
	asps      map[string]time.Time
	retires   []string
	listErr   error
	revokeErr error
	kept      bool
	cut       bool // the list read again is refused to the session, which Retire says Unverified
}

func newFakeCore(c *fakecore.Core) *fakeCore {
	return &fakeCore{mail: c, live: map[string]bool{}, arrived: make(chan struct{})}
}

// hold stops one call in mailboxd until ch is closed: before mailboxd looks at the token, or after
// with after. pass lets the call through.
type hold struct {
	pass, after bool
	ch          chan struct{}
}

// LoginSecret is Login for an MCP secret: the secret is the one the fixture seals, and the name it was made under is kept.
func (f *fakeCore) LoginSecret(ctx context.Context, address, name string, secret []byte) (string, error) {
	f.mu.Lock()
	f.secretNames = append(f.secretNames, name)
	f.mu.Unlock()
	tok, err := f.Login(ctx, address, secret)
	if err != nil {
		return "", err
	}
	f.mu.Lock()
	f.secretLogins++
	f.mu.Unlock()
	return tok, nil
}

func (f *fakeCore) Login(ctx context.Context, address string, password []byte) (string, error) {
	f.mu.Lock()
	f.logins++
	f.given = append(f.given, password)
	f.clientIPs = append(f.clientIPs, mail.ClientIP(ctx))
	starts, waits := f.loginStarts, f.loginWaits
	f.mu.Unlock()
	if starts != nil {
		starts <- struct{}{}
		<-waits
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case f.loginErr != nil:
		return "", f.loginErr
	case f.refuse || address != addressA && address != addressB || string(password) != appPassword:
		code := f.refuseCode
		if code == "" {
			code = "account.AUTH_FAILED"
		}
		return "", fmt.Errorf("%w (%s)", core.ErrLoginRefused, code)
	}
	f.n++
	tok := "zt-" + strconv.Itoa(f.n)
	f.live[tok] = !f.unusable
	if ctx.Err() != nil { // made, but the answer is lost with the request
		return "", ctx.Err()
	}
	return tok, nil
}

func (f *fakeCore) Logout(ctx context.Context, token string) error {
	f.mu.Lock()
	hangs := f.endHangs
	f.mu.Unlock()
	if hangs {
		<-ctx.Done()
		return ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ended = append(f.ended, token)
	if f.endErr != nil {
		return f.endErr
	}
	delete(f.live, token)
	return nil
}

func (f *fakeCore) Open(ctx context.Context, token, accountID string) (Mailbox, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case f.openErr != nil:
		return nil, f.openErr
	case !f.live[token]:
		return nil, core.ErrSession
	case f.wrongAcct:
		return nil, core.ErrWrongAccount
	case ctx.Err() != nil:
		return nil, ctx.Err()
	}
	inner, err := f.mail.Open(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if f.opened == nil {
		f.opened = map[string]bool{}
	}
	f.opened[token] = true
	return &fakeMailbox{Mailbox: inner, core: f, token: token, kill: f.killFresh, pwDate: f.pwDate}, nil
}

// setPasswordDate is what GetInfo gives from now on of the account's last password change.
func (f *fakeCore) setPasswordDate(date string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pwDate = date
}

// errStillListed is a core's refusal of a credential still listed after its removal.
var errStillListed = errors.New("the application password is still in the account's list")

// Retire plays soapcore's: the list, the revocation by name, the list again, with a live token.
func (f *fakeCore) Retire(_ context.Context, token, name string) (core.Retirement, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retires = append(f.retires, token+" "+name)
	var r core.Retirement
	switch {
	case !f.live[token]:
		return r, core.ErrSession
	case f.listErr != nil:
		return r, f.listErr
	}
	if r.Created, r.Listed = f.asps[name]; !r.Listed {
		return r, nil
	}
	if f.revokeErr != nil {
		return r, f.revokeErr
	}
	if f.kept {
		return r, errStillListed
	}
	delete(f.asps, name)
	r.Unverified = f.cut
	return r, nil
}

// end makes mailboxd forget a token, as an expiry or a password change does.
func (f *fakeCore) end(token string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.live, token)
}

func (f *fakeCore) state() (logins int, live, ended []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for t := range f.live {
		live = append(live, t)
	}
	slices.Sort(live)
	return f.logins, live, slices.Clone(f.ended)
}

// fakeMailbox answers as soapcore does when mailboxd refuses its token: ErrSession, and lost.
type fakeMailbox struct {
	core.Mailbox
	core   *fakeCore
	token  string
	kill   bool
	pwDate string // as GetInfo gave it when the mailbox opened
	mu     sync.Mutex
	lost   bool
}

func (m *fakeMailbox) PasswordChanged() string { return m.pwDate }

func (m *fakeMailbox) Location() *time.Location {
	m.core.mu.Lock()
	defer m.core.mu.Unlock()
	if m.core.loc != nil {
		return m.core.loc
	}
	return time.UTC
}

func (m *fakeMailbox) SessionLost() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lost
}

func (m *fakeMailbox) check(ctx context.Context) error {
	c := m.core
	c.mu.Lock()
	c.checks++
	var h hold
	if len(c.holds) > 0 {
		h, c.holds = c.holds[0], c.holds[1:]
	}
	held := h.ch != nil && !h.pass
	c.mu.Unlock()
	if held && !h.after {
		c.arrived <- struct{}{}
		if err := waitOrDone(ctx, h.ch); err != nil {
			return err
		}
	}
	if m.kill {
		c.end(m.token)
	}
	c.mu.Lock()
	live := c.live[m.token]
	fail := c.failNext
	c.failNext = nil
	c.mu.Unlock()
	if held && h.after {
		c.arrived <- struct{}{}
		if err := waitOrDone(ctx, h.ch); err != nil {
			return err
		}
	}
	if !live {
		m.mu.Lock()
		m.lost = true
		m.mu.Unlock()
		return core.ErrSession
	}
	return fail
}

func (m *fakeMailbox) Folders(ctx context.Context) ([]core.Folder, error) {
	if err := m.check(ctx); err != nil {
		return nil, err
	}
	return m.Mailbox.Folders(ctx)
}

func (m *fakeMailbox) Search(ctx context.Context, q core.Query) (core.Page, error) {
	if err := m.check(ctx); err != nil {
		return core.Page{}, err
	}
	return m.Mailbox.Search(ctx, q)
}

func (m *fakeMailbox) Message(ctx context.Context, id string) (core.Message, error) {
	if err := m.check(ctx); err != nil {
		return core.Message{}, err
	}
	return m.Mailbox.Message(ctx, id)
}

// waitOrDone waits for ch to close, or for the call's deadline, as mailboxd's client would.
func waitOrDone(ctx context.Context, ch <-chan struct{}) error {
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("%w: %w", core.ErrUnavailable, ctx.Err())
	}
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// lockedBuffer is a log both the door and the test write and read.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// fixture is a door over a real grant store and a fake core, with one grant on account a.
type fixture struct {
	t      *testing.T
	dir    string
	store  *grant.Store
	core   *fakeCore
	door   *Door
	ids    *opaque.Sealer
	clock  *clock
	logs   *lockedBuffer
	seed   fakecore.Seeded
	grant  *grant.Grant
	bearer string
	audit  *audit.Log
	trail  string // the audit log's file
	// onGo: the door is the Go core's, through gocore over fakecore's GoSocket (newGoFixture); its
	// accounts are uuids, and the grant holds a gateway secret.
	onGo bool
}

func newFixture(t *testing.T, scopes ...tools.Scope) *fixture {
	t.Helper()
	return newFixtureOn(t, false, scopes...)
}

// newFixtureOn is newFixture on Zimbra's side, or on the Go core's when onGo.
func newFixtureOn(t *testing.T, onGo bool, scopes ...tools.Scope) *fixture {
	t.Helper()
	a, b := accountA, accountB
	if onGo {
		a, b = goAccountA, goAccountB
	}
	if len(scopes) == 0 {
		scopes = []tools.Scope{tools.ScopeSearch, tools.ScopeRead}
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := grant.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.OpenDomain("example.test", grant.DefaultPolicy()); err != nil {
		t.Fatal(err)
	}
	for id, address := range map[string]string{a: addressA, b: addressB} {
		if err := store.Activate(id, address); err != nil {
			t.Fatal(err)
		}
	}
	clk := &clock{t: time.Now().UTC().Truncate(time.Second)}
	mail := fakecore.New()
	mail.AddAccount(a, addressA)
	mail.AddAccount(b, addressB)
	f := &fixture{t: t, dir: dir, store: store, core: newFakeCore(mail), clock: clk, logs: &lockedBuffer{}, onGo: onGo}
	f.seed = fakecore.Seed(mail, a, addressA, clk.now())
	f.ids, err = opaque.New(bytes.Repeat([]byte{9}, opaque.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	terms := grant.Terms{Account: a, Address: addressA, Name: "Essai", Scopes: scopes, Caps: grant.DefaultCaps}
	credential := appPassword
	var dc Core = f.core
	if onGo {
		terms.Credential, credential = grant.CredentialCore, goSecret
		dc = goSocketCore(t, mail)
	}
	tok, g, err := store.Create(terms, []byte(credential), grant.Span(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	f.grant, f.bearer = g, tok.Reveal()
	f.trail = filepath.Join(t.TempDir(), "audit.jsonl")
	if f.audit, err = audit.Open(f.trail, "fluid-ng-gateway", nil); err != nil {
		t.Fatal(err)
	}
	f.door, err = New(Config{Store: store, Core: dc, OnCore: onGo, IDs: f.ids, Extract: tools.ModelText, Audit: f.audit,
		Log: slog.New(slog.NewJSONHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelDebug})), Now: clk.now})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.checkLogs)
	return f
}

// checkLogs: no token, no password, no Zimbra token and no mail content ever reaches the log.
func (f *fixture) checkLogs() {
	trail, err := os.ReadFile(f.trail)
	if err != nil && !os.IsNotExist(err) {
		f.t.Error(err)
	}
	logs := f.logs.String() + string(trail)
	_, secret, _ := strings.Cut(strings.TrimPrefix(f.bearer, grant.Prefix), "_")
	secrets := []string{f.bearer, secret, appPassword, "zt-"}
	if f.onGo {
		secrets = append(secrets, goSecret, "gt-")
	}
	for _, s := range append(secrets, append(f.seed.Canaries, f.seed.HiddenOrders...)...) {
		if strings.Contains(logs, s) {
			f.t.Errorf("the log carries %q:\n%s", s, logs)
		}
	}
}

// call authenticates the fixture's token from client a, runs one tool, and closes the session.
func (f *fixture) call(name string, args any) (tools.Outcome, *tools.Problem) {
	f.t.Helper()
	sess, err := f.door.Authenticate(context.Background(), f.bearer, clientA)
	if err != nil {
		f.t.Fatalf("authenticate: %v", err)
	}
	defer sess.Close()
	raw, _ := json.Marshal(args)
	return sess.Call(context.Background(), name, raw)
}

func (f *fixture) mustCall(name string, args any) any {
	f.t.Helper()
	out, p := f.call(name, args)
	if p != nil {
		f.t.Fatalf("%s: %+v", name, p)
	}
	return out.Value
}

func (f *fixture) read(id string) string {
	f.t.Helper()
	v := f.mustCall(tools.NameRead, map[string]any{"id": f.ids.Seal(opaque.Message, f.grant.Account, f.cid(id))})
	raw, _ := json.Marshal(v)
	return string(raw)
}

func (f *fixture) state() (int, []string, []string) { return f.core.state() }

// refusal is the reason of a refused token, or "" when it was accepted.
func refusal(t *testing.T, err error) grant.Reason {
	t.Helper()
	var r *grant.Refusal
	if err == nil {
		return ""
	}
	if !errors.As(err, &r) {
		t.Fatalf("not a refusal: %v", err)
	}
	return r.Reason
}

func TestNewNeedsItsParts(t *testing.T) {
	f := newFixture(t)
	full := Config{Store: f.store, Core: f.core, IDs: f.ids, Extract: tools.ModelText, Audit: f.audit}
	if _, err := New(full); err != nil {
		t.Fatal(err)
	}
	for _, drop := range []func(*Config){
		func(c *Config) { c.Store = nil }, func(c *Config) { c.Core = nil },
		func(c *Config) { c.IDs = nil }, func(c *Config) { c.Extract = nil }, func(c *Config) { c.Audit = nil },
	} {
		c := full
		drop(&c)
		if _, err := New(c); err == nil {
			t.Error("built without a part")
		}
	}
}

// The three tools reach the mailbox through the grant, and the hidden orders of the synthetic
// mailbox reach no answer; the Zimbra token is reused from one request to the next.
func TestCallsReadTheMailbox(t *testing.T) {
	f := newFixture(t)
	sess, err := f.door.Authenticate(context.Background(), f.bearer, clientA)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sess.Scopes(), f.grant.Scopes) || !sess.Expires().Equal(f.grant.Expires) {
		t.Fatalf("scopes %v expires %v", sess.Scopes(), sess.Expires())
	}
	sess.Close()
	folders, _ := json.Marshal(f.mustCall(tools.NameFolders, struct{}{}))
	if !strings.Contains(string(folders), "Clients") || strings.Contains(string(folders), "Partagé par Paul") {
		t.Fatalf("folders: %s", folders)
	}
	found, _ := json.Marshal(f.mustCall(tools.NameSearch, map[string]any{"text": "Réunion"}))
	if !strings.Contains(string(found), "Réunion de lundi") {
		t.Fatalf("search: %s", found)
	}
	for _, id := range append([]string{f.seed.Ordinary, f.seed.External}, f.seed.Hidden...) {
		text := f.read(id)
		for _, order := range f.seed.HiddenOrders {
			if strings.Contains(text, order) {
				t.Fatalf("a hidden order reached the answer: %s", text)
			}
		}
	}
	if _, p := f.call(tools.NameRead, map[string]any{"id": f.ids.Seal(opaque.Message, accountA, f.seed.Junk)}); p == nil || p.Code != tools.CodeNotFound {
		t.Fatalf("junk: %+v", p)
	}
	if logins, live, _ := f.state(); logins != 1 || len(live) != 1 {
		t.Fatalf("logins %d live %v", logins, live)
	}
}

// The password Login received was cleared, and the session's token is cleared at Close.
func TestSecretsAreCleared(t *testing.T) {
	f := newFixture(t)
	sess, err := f.door.Authenticate(context.Background(), f.bearer, clientA)
	if err != nil {
		t.Fatal(err)
	}
	if _, p := sess.Call(context.Background(), tools.NameFolders, nil); p != nil {
		t.Fatal(p)
	}
	tok := sess.(*session).tok
	if tok.Reveal() != f.bearer {
		t.Fatal("the token changed during the call")
	}
	sess.Close()
	if tok.Reveal() == f.bearer {
		t.Fatal("the token's secret outlived the request")
	}
	f.core.mu.Lock()
	defer f.core.mu.Unlock()
	if len(f.core.given) != 1 {
		t.Fatalf("%d logins", len(f.core.given))
	}
	for _, p := range f.core.given {
		if len(p) != len(appPassword) || !bytes.Equal(p, make([]byte, len(p))) {
			t.Fatalf("the application password was not cleared: %q", p)
		}
	}
}

// A grant made with an MCP secret opens its account with McpAuth, under the name it was made under, and
// never with an application password; the one made with an application password does the opposite.
func TestSecretGrantOpensByMcpAuth(t *testing.T) {
	f := newFixture(t)
	tok, g, err := f.store.Create(grant.Terms{Account: accountA, Address: addressA, Name: "Secret", Scopes: []tools.Scope{tools.ScopeSearch, tools.ScopeRead},
		Caps: grant.DefaultCaps, Credential: grant.CredentialSecret}, []byte(appPassword), grant.Span(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	sess, err := f.door.Authenticate(context.Background(), tok.Reveal(), clientA)
	if err != nil {
		t.Fatal(err)
	}
	if _, p := sess.Call(context.Background(), tools.NameFolders, nil); p != nil {
		t.Fatal(p)
	}
	sess.Close()
	f.core.mu.Lock()
	names, opened, logins := slices.Clone(f.core.secretNames), f.core.secretLogins, f.core.logins
	f.core.mu.Unlock()
	if len(names) != 1 || names[0] != grant.AppPasswordPrefix+"Secret" || opened != 1 || logins != 1 {
		t.Fatalf("names %q, %d opened, %d logins of the fake core (the grant %s)", names, opened, logins, g.ID)
	}
	// The grant of the fixture, with an application password, goes the other way.
	sess, err = f.door.Authenticate(context.Background(), f.bearer, clientA)
	if err != nil {
		t.Fatal(err)
	}
	if _, p := sess.Call(context.Background(), tools.NameFolders, nil); p != nil {
		t.Fatal(p)
	}
	sess.Close()
	f.core.mu.Lock()
	defer f.core.mu.Unlock()
	if len(f.core.secretNames) != 1 {
		t.Fatalf("the application-password grant asked for McpAuth: %q", f.core.secretNames)
	}
}

// A door opens the grants of its own core alone: a grant of the Go core on a door of Zimbra, or the
// reverse, is unavailable, with an alarm, and nothing reaches the core; the grant lives on. On the
// Go core's door, a grant of that core logs in with its secret.
func TestGrantsOpenOnTheirOwnCore(t *testing.T) {
	f := newFixture(t)
	tok, g, err := f.store.Create(grant.Terms{Account: accountA, Address: addressA, Name: "Coeur", Scopes: []tools.Scope{tools.ScopeSearch, tools.ScopeRead},
		Caps: grant.DefaultCaps, Credential: grant.CredentialCore}, []byte(appPassword), grant.Span(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	onCore, err := New(Config{Store: f.store, Core: f.core, IDs: f.ids, Extract: tools.ModelText, Audit: f.audit,
		Log: slog.New(slog.NewJSONHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelDebug})), Now: f.clock.now, OnCore: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		door   *Door
		bearer string
	}{{f.door, tok.Reveal()}, {onCore, f.bearer}} {
		sess, err := c.door.Authenticate(context.Background(), c.bearer, clientA)
		if err != nil {
			t.Fatal(err)
		}
		if _, p := sess.Call(context.Background(), tools.NameFolders, nil); p == nil || p.Code != tools.CodeUnavailable {
			t.Fatalf("a grant of the other core: %+v", p)
		}
		sess.Close()
		if _, _, err := f.store.Check(c.bearer, clientA); err != nil {
			t.Fatalf("the grant of the other core was harmed: %v", err)
		}
	}
	if logins, _, _ := f.state(); logins != 0 {
		t.Fatalf("%d logins for grants of the other core", logins)
	}
	if strings.Count(f.logs.String(), `"alarm":"other_core"`) != 2 {
		t.Fatalf("not two alarms: %s", f.logs)
	}
	sess, err := onCore.Authenticate(context.Background(), tok.Reveal(), clientA)
	if err != nil {
		t.Fatal(err)
	}
	if _, p := sess.Call(context.Background(), tools.NameFolders, nil); p != nil {
		t.Fatal(p)
	}
	sess.Close()
	onCore.Close()
	f.core.mu.Lock()
	defer f.core.mu.Unlock()
	if len(f.core.secretNames) != 1 || f.core.secretNames[0] != grant.AppPasswordPrefix+"Coeur" || f.core.secretLogins != 1 {
		t.Fatalf("names %q, %d opened by secret (the grant %s)", f.core.secretNames, f.core.secretLogins, g.ID)
	}
}

// A Zimbra token serves five minutes at most, then a new login replaces it and it is ended.
func TestZimbraTokenLivesFiveMinutes(t *testing.T) {
	f := newFixture(t)
	f.mustCall(tools.NameFolders, nil)
	f.clock.add(TokenLife - time.Second)
	f.mustCall(tools.NameFolders, nil)
	if logins, _, _ := f.state(); logins != 1 {
		t.Fatalf("logged in again before five minutes: %d", logins)
	}
	f.clock.add(time.Second)
	f.mustCall(tools.NameFolders, nil)
	f.door.end(context.Background())
	if logins, live, ended := f.state(); logins != 2 || !slices.Equal(live, []string{"zt-2"}) || !slices.Equal(ended, []string{"zt-1"}) {
		t.Fatalf("at five minutes: logins %d live %v ended %v", logins, live, ended)
	}
	// A token left unused is ended by the sweep once it is too old, never before.
	f.clock.add(TokenLife - time.Second)
	f.door.sweep()
	f.door.end(context.Background())
	if _, live, _ := f.state(); len(live) != 1 {
		t.Fatal("ended too soon")
	}
	f.clock.add(time.Second)
	f.door.sweep()
	f.door.end(context.Background())
	if _, live, ended := f.state(); len(live) != 0 || !slices.Equal(ended, []string{"zt-1", "zt-2"}) {
		t.Fatalf("idle: live %v ended %v", live, ended)
	}
	// A clock that goes back does not keep a token alive.
	f.mustCall(tools.NameFolders, nil)
	f.clock.add(-time.Second)
	f.mustCall(tools.NameFolders, nil)
	if logins, _, _ := f.state(); logins != 4 {
		t.Fatalf("a token born in the future was used: %d logins", logins)
	}
}

// Nothing is kept of a grant from one request to the next: a revocation, a closed door or a death
// refuses the very next request, and forgets and ends the Zimbra token.
func TestEveryRequestIsJudged(t *testing.T) {
	for name, c := range map[string]struct {
		do   func(f *fixture)
		want grant.Reason
	}{
		"revoked": {func(f *fixture) { f.store.Revoke(f.grant.ID) }, grant.ReasonUnknown},
		// A door of the first format that opened the account alone: read, it opens nothing.
		"door closed": {func(f *fixture) {
			os.WriteFile(filepath.Join(f.dir, "door.json"), []byte(`{"accounts_by_id":[{"id":"`+accountA+`","address":"`+addressA+`"}]}`), 0o600)
		}, grant.ReasonDoor},
		// A closure revokes as well.
		"account closed": {func(f *fixture) { f.store.CloseAccount(accountA, addressA) }, grant.ReasonUnknown},
		"domain closed":  {func(f *fixture) { f.store.CloseDomain("example.test") }, grant.ReasonUnknown},
		"deactivated":    {func(f *fixture) { f.store.Deactivate(accountA, grant.RevokedDeactivated) }, grant.ReasonUnknown},
		"dead":           {func(f *fixture) { f.store.MarkDead(f.grant.ID, "test") }, grant.ReasonDead},
		// Its file left, the account activated again: the grant is of no activation.
		"of an earlier activation": {func(f *fixture) {
			os.WriteFile(filepath.Join(f.dir, "door.json"), []byte(`{"domains":["example.test"]}`), 0o600)
			f.store.Activate(accountA, addressA)
		}, grant.ReasonBeforeActivation},
		"edited": {func(f *fixture) {
			path := filepath.Join(f.dir, "grants", f.grant.ID+".json")
			raw, _ := os.ReadFile(path)
			raw = bytes.Replace(raw, []byte(`"Essai"`), []byte(`"Essaj"`), 1)
			os.WriteFile(path, raw, 0o600)
		}, grant.ReasonTampered},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.mustCall(tools.NameFolders, nil)
			c.do(f)
			_, err := f.door.Authenticate(context.Background(), f.bearer, clientA)
			if got := refusal(t, err); got != c.want {
				t.Fatalf("%v, want %s", err, c.want)
			}
			if errors.Is(err, mcp.ErrUnavailable) {
				t.Fatal("a refusal is not a 503")
			}
			f.door.end(context.Background())
			if _, live, ended := f.state(); len(live) != 0 || !slices.Equal(ended, []string{"zt-1"}) {
				t.Fatalf("live %v ended %v", live, ended)
			}
		})
	}
}

// A door, or an activation, that cannot be read refuses the call as an error, and forgets nothing:
// the grant is not judged, and its Zimbra token stays for the next call, when the file reads again.
func TestUnreadableDoorKeepsTheToken(t *testing.T) {
	f := newFixture(t)
	f.mustCall(tools.NameFolders, nil)
	good, err := os.ReadFile(filepath.Join(f.dir, "door.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, "door.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = f.door.Authenticate(context.Background(), f.bearer, clientA)
	var r *grant.Refusal
	if !errors.Is(err, grant.ErrCorrupt) || errors.As(err, &r) {
		t.Fatalf("%v, want an error of a corrupt file, and no refusal", err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, "door.json"), good, 0o600); err != nil {
		t.Fatal(err)
	}
	f.mustCall(tools.NameFolders, nil)
	f.door.end(context.Background())
	if logins, live, ended := f.state(); logins != 1 || !slices.Equal(live, []string{"zt-1"}) || len(ended) != 0 {
		t.Fatalf("logins %d live %v ended %v: the token was not kept", logins, live, ended)
	}
}

// A grant reaching the shares its domain no longer offers, met between the reading of its file and
// of the door, is refused at the next request, and its Zimbra token forgotten and ended. (The
// policy's change revokes it too, as the store's tests show.)
func TestSharesWithdrawnForgetTheToken(t *testing.T) {
	f := newFixture(t)
	if _, _, _, err := f.store.ChangePolicy("example.test", func(p grant.Policy) grant.Policy { p.Shares = true; return p }); err != nil {
		t.Fatal(err)
	}
	tok, g, err := f.store.Create(grant.Terms{Account: accountA, Address: addressA, Name: "Partages", Scopes: f.grant.Scopes,
		Caps: grant.DefaultCaps, Shares: true}, []byte(appPassword), grant.Span(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	f.grant, f.bearer = g, tok.Reveal()
	f.mustCall(tools.NameFolders, nil)
	if err := os.WriteFile(filepath.Join(f.dir, "door.json"), []byte(`{"version":2,"domains":[{"name":"example.test","max_days":365}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = f.door.Authenticate(context.Background(), f.bearer, clientA)
	if got := refusal(t, err); got != grant.ReasonDomainPolicy {
		t.Fatalf("%v", err)
	}
	f.door.end(context.Background())
	if _, live, ended := f.state(); len(live) != 0 || !slices.Equal(ended, []string{"zt-1"}) {
		t.Fatalf("live %v ended %v", live, ended)
	}
}

// A wrong secret, or a client outside the allowed network, does not make the door forget the
// grant's token: only the holder of the secret reaches the refusals that do.
func TestRefusalsOthersCauseKeepTheToken(t *testing.T) {
	f := newFixture(t)
	f.mustCall(tools.NameFolders, nil)
	id, _, _ := strings.Cut(strings.TrimPrefix(f.bearer, grant.Prefix), "_")
	other := grant.NewToken().Reveal()
	_, otherSecret, _ := strings.Cut(strings.TrimPrefix(other, grant.Prefix), "_")
	for _, bearer := range []string{grant.Prefix + id + "_" + otherSecret, other, "zcsng_mcp_garbage", ""} {
		_, err := f.door.Authenticate(context.Background(), bearer, clientA)
		if refusal(t, err) == "" {
			t.Fatalf("%q accepted", bearer)
		}
	}
	f.door.end(context.Background())
	if _, live, ended := f.state(); len(live) != 1 || len(ended) != 0 {
		t.Fatalf("live %v ended %v", live, ended)
	}
	f.mustCall(tools.NameFolders, nil)
	if logins, _, _ := f.state(); logins != 1 {
		t.Fatalf("%d logins", logins)
	}
}

// A refusal for the address keeps the token too; the address reaches Check as the door got it.
func TestAllowedNetwork(t *testing.T) {
	f := newFixture(t)
	tok, _, err := f.store.Create(grant.Terms{Account: accountA, Address: addressA, Name: "Réseau",
		Scopes: []tools.Scope{tools.ScopeSearch}, Caps: grant.DefaultCaps, AllowedFrom: "203.0.113.0/24"}, []byte(appPassword), grant.Span(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	callFrom := func(from netip.Addr) {
		t.Helper()
		sess, err := f.door.Authenticate(context.Background(), tok.Reveal(), from)
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()
		if _, p := sess.Call(context.Background(), tools.NameFolders, nil); p != nil {
			t.Fatalf("%+v", p)
		}
	}
	callFrom(clientA)
	for _, from := range []netip.Addr{netip.MustParseAddr("198.51.100.1"), {}} {
		if _, err := f.door.Authenticate(context.Background(), tok.Reveal(), from); refusal(t, err) != grant.ReasonAddress {
			t.Fatalf("%v: %v", from, err)
		}
	}
	f.door.end(context.Background())
	callFrom(clientA)
	if logins, live, ended := f.state(); logins != 1 || len(live) != 1 || len(ended) != 0 {
		t.Fatalf("logins %d live %v ended %v", logins, live, ended)
	}
	if !strings.Contains(f.logs.String(), `"from":"-"`) || !strings.Contains(f.logs.String(), `"from":"198.51.100.1"`) {
		t.Fatalf("%s", f.logs)
	}
}

// The authentication port refuses the application password or its account, by each account fault
// soapcore reads as a refusal, maintenance included: the grant dies, the call is the same 401 as
// any refusal, and the door never presents the password again.
func TestLoginRefusedKillsTheGrant(t *testing.T) {
	for _, code := range []string{"account.AUTH_FAILED", "account.MAINTENANCE_MODE"} {
		t.Run(code, func(t *testing.T) {
			f := newFixture(t)
			f.core.refuse, f.core.refuseCode = true, code
			_, p := f.call(tools.NameFolders, nil)
			if p == nil || p.Code != tools.CodeUnauthenticated {
				t.Fatalf("%+v", p)
			}
			_, err := f.door.Authenticate(context.Background(), f.bearer, clientA)
			if refusal(t, err) != grant.ReasonDead {
				t.Fatalf("%v", err)
			}
			if logins, _, _ := f.state(); logins != 1 {
				t.Fatalf("%d logins", logins)
			}
			if !strings.Contains(f.logs.String(), "grant dead") {
				t.Fatalf("not logged: %s", f.logs)
			}
			f.deadFor(grant.DeadRefused)
		})
	}
}

// An account that cannot be used ends the grant, whatever step refuses it. Here mailboxd refuses
// the session in use, then the next one at its first request: the grant dies at that call, and the
// new session is ended.
func TestUnusableAccountKillsTheGrantAtTheSession(t *testing.T) {
	f := newFixture(t)
	f.mustCall(tools.NameFolders, nil)
	f.core.mu.Lock()
	f.core.unusable, f.core.live["zt-1"] = true, false
	f.core.mu.Unlock()
	if _, p := f.call(tools.NameFolders, nil); p == nil || p.Code != tools.CodeUnauthenticated {
		t.Fatalf("%+v", p)
	}
	if _, err := f.door.Authenticate(context.Background(), f.bearer, clientA); refusal(t, err) != grant.ReasonDead {
		t.Fatalf("%v", err)
	}
	f.deadFor(grant.DeadInactive)
	f.door.end(context.Background())
	if logins, live, ended := f.state(); logins != 2 || len(live) != 0 || !slices.Contains(ended, "zt-2") {
		t.Fatalf("%d logins, live %v, ended %v", logins, live, ended)
	}
}

// Each login compares the date of the account's last password change with the one sealed when the
// grant was made, byte for byte. The same date lets the grant live, login after login. Another date,
// the same instant written to the second, or no date at all kills it at the login that reads it: the
// call is the same 401 as any refusal, and the new session is ended.
func TestPasswordChangedKillsTheGrant(t *testing.T) {
	const sealed = "20261114095501.042Z"
	for name, read := range map[string]string{
		"another date":                   "20261120134354.566Z",
		"the same instant to the second": "20261114095501Z",
		"no date":                        "",
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.sealed(sealed)
			f.core.setPasswordDate(sealed)
			f.mustCall(tools.NameFolders, nil)
			f.clock.add(TokenLife)
			f.mustCall(tools.NameFolders, nil)
			f.core.setPasswordDate(read)
			f.clock.add(TokenLife)
			if _, p := f.call(tools.NameFolders, nil); p == nil || p.Code != tools.CodeUnauthenticated {
				t.Fatalf("%+v", p)
			}
			if _, err := f.door.Authenticate(context.Background(), f.bearer, clientA); refusal(t, err) != grant.ReasonDead {
				t.Fatalf("%v", err)
			}
			f.deadFor(grant.DeadPasswordChanged)
			f.door.end(context.Background())
			if logins, live, ended := f.state(); logins != 3 || len(live) != 0 || !slices.Contains(ended, "zt-3") {
				t.Fatalf("%d logins, live %v, ended %v", logins, live, ended)
			}
		})
	}
}

// A grant killed because the account's password changed has its application password removed from
// the account: by the grant's own name, with the session that password just opened, before that
// session is ended. Another application password of the account stays. The audit has one line, with
// the name and the creation date the list gave.
func TestPasswordChangedRetiresTheAppPassword(t *testing.T) {
	f := newFixture(t)
	f.sealed("20261114095501.042Z")
	made := time.Date(2026, 11, 14, 9, 55, 2, 7e6, time.UTC)
	f.core.asps = map[string]time.Time{"MCP — Essai": made, "MCP — Autre": made.Add(time.Hour)}
	f.core.setPasswordDate("20261114095501.042Z")
	f.mustCall(tools.NameFolders, nil)
	f.core.setPasswordDate("20261120134354.566Z")
	f.clock.add(TokenLife)
	if _, p := f.call(tools.NameFolders, nil); p == nil || p.Code != tools.CodeUnauthenticated {
		t.Fatalf("%+v", p)
	}
	f.deadFor(grant.DeadPasswordChanged)
	f.door.end(context.Background())
	f.core.mu.Lock()
	retires, asps, ended := slices.Clone(f.core.retires), maps.Clone(f.core.asps), slices.Clone(f.core.ended)
	f.core.mu.Unlock()
	if !slices.Equal(retires, []string{"zt-2 MCP — Essai"}) || len(asps) != 1 || asps["MCP — Autre"].IsZero() || !slices.Contains(ended, "zt-2") {
		t.Fatalf("retires %v, left %v, ended %v", retires, asps, ended)
	}
	line := f.retireLine()
	if line.Result != audit.ResultOK || line.Detail != "created on 2026-11-14T09:55:02.007Z; removed from the account, absent from the list read again" {
		t.Fatalf("%+v", line)
	}
}

// A retirement that fails leaves the grant dead all the same, and its line in the audit: the name
// with the creation date the list gave, or, when the list could not be read, the bound it was created
// before, the grant's death. A password the list does not have has nothing to retire: said so.
func TestRetirementFailures(t *testing.T) {
	made := time.Date(2026, 11, 14, 9, 55, 2, 7e6, time.UTC)
	for name, c := range map[string]struct {
		set    func(*fakeCore)
		result string
		detail string // {death} stands for the grant's death
	}{
		"list refused": {func(f *fakeCore) { f.listErr = errors.New("soapcore: service.PERM_DENIED") }, audit.ResultError,
			"created before {death}, the grant's death; not removed: soapcore: service.PERM_DENIED"},
		"revocation refused": {func(f *fakeCore) { f.revokeErr = errors.New("soapcore: service.FAILURE") }, audit.ResultError,
			"created on 2026-11-14T09:55:02.007Z; not removed: soapcore: service.FAILURE"},
		"still listed": {func(f *fakeCore) { f.kept = true }, audit.ResultError,
			"created on 2026-11-14T09:55:02.007Z; not removed: " + errStillListed.Error()},
		"removed, not verified": {func(f *fakeCore) { f.cut = true }, audit.ResultOK,
			"created on 2026-11-14T09:55:02.007Z; removed from the account, not verified: the list read again was refused to the session"},
		"not listed": {func(f *fakeCore) { delete(f.asps, "MCP — Essai") }, audit.ResultOK,
			"not in the account's list: nothing to remove"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.sealed("20261114095501.042Z")
			f.core.asps = map[string]time.Time{"MCP — Essai": made}
			c.set(f.core)
			f.core.setPasswordDate("20261120134354.566Z")
			death := f.clock.now().UTC().Format("2006-01-02T15:04:05.000Z")
			if _, p := f.call(tools.NameFolders, nil); p == nil || p.Code != tools.CodeUnauthenticated {
				t.Fatalf("%+v", p)
			}
			if _, err := f.door.Authenticate(context.Background(), f.bearer, clientA); refusal(t, err) != grant.ReasonDead {
				t.Fatalf("%v", err)
			}
			f.deadFor(grant.DeadPasswordChanged)
			line := f.retireLine()
			if line.Result != c.result || line.Detail != strings.ReplaceAll(c.detail, "{death}", death) {
				t.Fatalf("%+v", line)
			}
		})
	}
}

// Only a grant killed because the account's password changed has its application password retired
// by the door: the other deaths have no session of the grant's account to do it with.
func TestOtherDeathsRetireNothing(t *testing.T) {
	for name, set := range map[string]func(*fakeCore){
		"login refused":    func(f *fakeCore) { f.refuse = true },
		"account unusable": func(f *fakeCore) { f.unusable = true },
		"another account":  func(f *fakeCore) { f.wrongAcct = true },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.sealed("20261114095501.042Z")
			f.core.asps = map[string]time.Time{"MCP — Essai": time.Now()}
			set(f.core)
			if _, p := f.call(tools.NameFolders, nil); p == nil || p.Code != tools.CodeUnauthenticated {
				t.Fatalf("%+v", p)
			}
			f.core.mu.Lock()
			defer f.core.mu.Unlock()
			if len(f.core.retires) != 0 || len(f.core.asps) != 1 {
				t.Fatalf("retires %v", f.core.retires)
			}
		})
	}
}

// retireLine is the audit log's one retirement line, about the fixture's grant and its password.
func (f *fixture) retireLine() audit.Event {
	f.t.Helper()
	var found []audit.Event
	for _, e := range f.lines() {
		if e.Action == audit.ActionRetire {
			found = append(found, e)
		}
	}
	if len(found) != 1 {
		f.t.Fatalf("retirement lines: %+v", found)
	}
	e := found[0]
	if e.Grant == nil || e.Grant.ID != f.grant.ID || e.Account == nil || e.Account.ID != accountA || e.Code != RetireCausePasswordChanged ||
		e.Target == nil || *e.Target != (audit.Target{Type: Retiring, Name: "MCP — Essai"}) {
		f.t.Fatalf("%+v", e)
	}
	return e
}

// A grant that sealed no date, its account giving none when it was made, lives while the account
// gives none; once it gives one, in either form, the password was set or changed since, and the
// grant dies of it.
func TestNoSealedPasswordDate(t *testing.T) {
	t.Run("none read", func(t *testing.T) {
		f := newFixture(t)
		for range 3 {
			f.core.setPasswordDate("")
			f.clock.add(TokenLife)
			f.mustCall(tools.NameFolders, nil)
		}
		if logins, _, _ := f.state(); logins != 3 {
			t.Fatalf("%d logins", logins)
		}
	})
	for _, date := range []string{"20261120134354.566Z", "20261114095501Z"} {
		t.Run("a date read "+date, func(t *testing.T) {
			f := newFixture(t)
			f.core.setPasswordDate("")
			f.mustCall(tools.NameFolders, nil)
			f.core.setPasswordDate(date)
			f.clock.add(TokenLife)
			if _, p := f.call(tools.NameFolders, nil); p == nil || p.Code != tools.CodeUnauthenticated {
				t.Fatalf("%+v", p)
			}
			f.deadFor(grant.DeadPasswordChanged)
		})
	}
}

// sealed makes the fixture's grant one whose terms sealed this password change date.
func (f *fixture) sealed(date string) {
	f.t.Helper()
	if _, err := f.store.Revoke(f.grant.ID); err != nil {
		f.t.Fatal(err)
	}
	tok, g, err := f.store.Create(grant.Terms{Account: accountA, Address: addressA, Name: "Essai", Scopes: f.grant.Scopes,
		Caps: grant.DefaultCaps, PasswordChanged: date}, []byte(appPassword), grant.Span(24*time.Hour))
	if err != nil {
		f.t.Fatal(err)
	}
	f.grant, f.bearer = g, tok.Reveal()
}

// deadFor: the fixture's grant is dead for that cause, the one the webmail is told by name.
func (f *fixture) deadFor(why string) {
	f.t.Helper()
	all, _, err := f.store.List()
	if err != nil || len(all) != 1 || all[0].Dead != why {
		f.t.Fatalf("%v %+v", err, all)
	}
}

// A login that fails for another reason than the password or its account (mailboxd away, a fault
// of the service) leaves the grant alive, and the next request logs in again.
func TestLoginUnavailableKeepsTheGrant(t *testing.T) {
	f := newFixture(t)
	f.core.loginErr = fmt.Errorf("%w: AuthRequest: service.FAILURE", core.ErrUnavailable)
	if _, p := f.call(tools.NameFolders, nil); p == nil || p.Code != tools.CodeUnavailable {
		t.Fatalf("%+v", p)
	}
	f.core.loginErr = nil
	f.mustCall(tools.NameFolders, nil)
	if logins, _, _ := f.state(); logins != 2 {
		t.Fatalf("%d logins", logins)
	}
}

// The token opened another account: an alarm, the grant dies, the token is ended.
func TestWrongAccount(t *testing.T) {
	f := newFixture(t)
	f.core.wrongAcct = true
	if _, p := f.call(tools.NameFolders, nil); p == nil || p.Code != tools.CodeUnauthenticated {
		t.Fatalf("%+v", p)
	}
	f.door.end(context.Background())
	if _, live, ended := f.state(); len(live) != 0 || !slices.Equal(ended, []string{"zt-1"}) {
		t.Fatalf("live %v ended %v", live, ended)
	}
	if _, err := f.door.Authenticate(context.Background(), f.bearer, clientA); refusal(t, err) != grant.ReasonDead {
		t.Fatalf("%v", err)
	}
	if !strings.Contains(f.logs.String(), `"alarm":"wrong_account"`) {
		t.Fatalf("no alarm: %s", f.logs)
	}
	f.deadFor(grant.DeadOtherAccount)
}

// Forget, as a revocation by the grant's user asks it, ends that grant's Zimbra token at once, and
// leaves the others'. A grant without a token is nothing to forget.
func TestForget(t *testing.T) {
	f := newFixture(t)
	tok, b, err := f.store.Create(grant.Terms{Account: accountB, Address: addressB, Name: "Essai B",
		Scopes: []tools.Scope{tools.ScopeSearch}, Caps: grant.DefaultCaps}, []byte(appPassword), grant.Span(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	f.mustCall(tools.NameFolders, nil)
	sess, err := f.door.Authenticate(context.Background(), tok.Reveal(), clientA)
	if err != nil {
		t.Fatal(err)
	}
	if _, p := sess.Call(context.Background(), tools.NameFolders, nil); p != nil {
		t.Fatalf("%+v", p)
	}
	sess.Close()
	f.door.Forget(grant.NewToken().ID) // no such grant
	f.door.end(context.Background())
	if _, live, ended := f.state(); len(live) != 2 || len(ended) != 0 {
		t.Fatalf("live %v ended %v", live, ended)
	}
	f.door.Forget(f.grant.ID)
	f.door.end(context.Background())
	if _, live, ended := f.state(); !slices.Equal(live, []string{"zt-2"}) || !slices.Equal(ended, []string{"zt-1"}) {
		t.Fatalf("live %v ended %v", live, ended)
	}
	f.door.Forget(f.grant.ID)
	f.door.end(context.Background())
	if _, live, ended := f.state(); len(live) != 1 || !slices.Equal(ended, []string{"zt-1"}) {
		t.Fatalf("again: live %v ended %v", live, ended)
	}
	// The grant b still logs in with its token: Forget forgot nothing of it.
	sess, err = f.door.Authenticate(context.Background(), tok.Reveal(), clientA)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if _, p := sess.Call(context.Background(), tools.NameFolders, nil); p != nil {
		t.Fatalf("%+v", p)
	}
	if logins, _, _ := f.state(); logins != 2 {
		t.Fatalf("%d logins, b %s", logins, b.ID)
	}
}

// Open fails otherwise: the token is ended, the grant lives.
func TestOpenFails(t *testing.T) {
	f := newFixture(t)
	f.core.openErr = fmt.Errorf("%w: GetInfo", core.ErrUnavailable)
	if _, p := f.call(tools.NameFolders, nil); p == nil || p.Code != tools.CodeUnavailable {
		t.Fatalf("%+v", p)
	}
	f.door.end(context.Background())
	if _, live, ended := f.state(); len(live) != 0 || !slices.Equal(ended, []string{"zt-1"}) {
		t.Fatalf("live %v ended %v", live, ended)
	}
	f.core.openErr = nil
	f.mustCall(tools.NameFolders, nil)
}

// mailboxd ended the Zimbra session: the token is forgotten, and the call played again once.
func TestLostSessionIsPlayedAgainOnce(t *testing.T) {
	f := newFixture(t)
	f.mustCall(tools.NameFolders, nil)
	f.core.end("zt-1")
	f.mustCall(tools.NameFolders, nil)
	f.door.end(context.Background())
	if logins, live, ended := f.state(); logins != 2 || !slices.Equal(live, []string{"zt-2"}) || !slices.Equal(ended, []string{"zt-1"}) {
		t.Fatalf("logins %d live %v ended %v", logins, live, ended)
	}
	// Every new token is lost as soon as it is used: one more login, then the call gives up.
	f.core.killFresh = true
	f.core.end("zt-2")
	if _, p := f.call(tools.NameFolders, nil); p == nil || p.Code != tools.CodeUnavailable {
		t.Fatalf("%+v", p)
	}
	if logins, _, _ := f.state(); logins != 3 {
		t.Fatalf("%d logins", logins)
	}
}

// A call that succeeds on a token another call saw lost is kept, not played again.
func TestSuccessIsNotPlayedAgain(t *testing.T) {
	f := newFixture(t)
	sess, err := f.door.Authenticate(context.Background(), f.bearer, clientA)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	e, p := f.door.acquire(context.Background(), f.grant, sess.(*session).tok)
	if p != nil {
		t.Fatal(p)
	}
	e.mailbox.(*fakeMailbox).mu.Lock()
	e.mailbox.(*fakeMailbox).lost = true // seen by another call, after ours was handed out
	e.mailbox.(*fakeMailbox).mu.Unlock()
	f.door.release(e)
	f.core.mu.Lock()
	f.core.live["zt-1"] = true
	f.core.mu.Unlock()
	if logins, _, _ := f.state(); logins != 1 {
		t.Fatalf("%d logins", logins)
	}
	// The lost token is forgotten all the same: the next call logs in.
	f.mustCall(tools.NameFolders, nil)
	if logins, _, _ := f.state(); logins != 2 {
		t.Fatalf("%d logins", logins)
	}
}

// A tool the grant does not have is refused before any login, with the answer of tools.Call.
func TestScopeRefusedBeforeLogin(t *testing.T) {
	f := newFixture(t, tools.ScopeSearch)
	out, p := f.call(tools.NameRead, map[string]any{"id": "msg_x"})
	if p == nil || p.Code != tools.CodeScopeNotGranted || out.Value != nil {
		t.Fatalf("%+v %+v", out, p)
	}
	want := tools.NewProblem(tools.CodeScopeNotGranted, "this connection does not have mail.read")
	if *p != *want {
		t.Fatalf("%+v, want %+v", p, want)
	}
	if logins, _, _ := f.state(); logins != 0 {
		t.Fatalf("%d logins", logins)
	}
	f.mustCall(tools.NameSearch, map[string]any{"text": "x"})
	if logins, _, _ := f.state(); logins != 1 {
		t.Fatalf("%d logins", logins)
	}
}

// An EndSession that fails is logged, the token stays forgotten, and the client never hears of it.
func TestEndSessionFailure(t *testing.T) {
	f := newFixture(t)
	f.mustCall(tools.NameFolders, nil)
	f.core.endErr = fmt.Errorf("%w: EndSession", core.ErrUnavailable)
	f.store.Revoke(f.grant.ID)
	f.door.Authenticate(context.Background(), f.bearer, clientA)
	f.door.end(context.Background())
	if !strings.Contains(f.logs.String(), "Zimbra session not ended") {
		t.Fatalf("not logged: %s", f.logs)
	}
	f.door.mu.Lock()
	n, pending := len(f.door.tokens), len(f.door.pending)
	f.door.mu.Unlock()
	if n != 0 || pending != 0 {
		t.Fatalf("still held: %d %d", n, pending)
	}
	// The same on a token too old: the call that replaces it succeeds.
	g := newFixture(t)
	g.mustCall(tools.NameFolders, nil)
	g.core.endErr = errors.New("EndSession refused")
	g.clock.add(TokenLife)
	g.mustCall(tools.NameFolders, nil)
	g.door.end(context.Background())
	if logins, live, ended := g.state(); logins != 2 || len(live) != 2 || !slices.Equal(ended, []string{"zt-1"}) {
		t.Fatalf("logins %d live %v ended %v", logins, live, ended)
	}
	g.mustCall(tools.NameFolders, nil)
	if logins, _, _ := g.state(); logins != 2 {
		t.Fatal("the forgotten token came back, or the new one was lost")
	}
}

// Close ends every token, refuses new logins, and a call still running ends its own on return.
func TestClose(t *testing.T) {
	f := newFixture(t)
	f.mustCall(tools.NameFolders, nil)
	sess, err := f.door.Authenticate(context.Background(), f.bearer, clientA)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	running, p := f.door.acquire(context.Background(), f.grant, sess.(*session).tok)
	if p != nil {
		t.Fatal(p)
	}
	f.door.Close()
	if _, live, _ := f.state(); len(live) != 1 {
		t.Fatalf("a token in use was ended under its call: %v", live)
	}
	f.door.release(running)
	if _, live, ended := f.state(); len(live) != 0 || !slices.Equal(ended, []string{"zt-1"}) {
		t.Fatalf("live %v ended %v", live, ended)
	}
	if _, p := sess.Call(context.Background(), tools.NameFolders, nil); p == nil || p.Code != tools.CodeUnavailable {
		t.Fatalf("after Close: %+v", p)
	}
	if logins, _, _ := f.state(); logins != 1 {
		t.Fatalf("logged in after Close: %d", logins)
	}
}

// The door closes while a login is under way: the token it brings is ended by that call.
func TestCloseDuringLogin(t *testing.T) {
	f := newFixture(t)
	f.core.loginStarts, f.core.loginWaits = make(chan struct{}), make(chan struct{})
	done := make(chan *tools.Problem)
	go func() {
		_, p := f.call(tools.NameFolders, nil)
		done <- p
	}()
	select {
	case <-f.core.loginStarts:
	case <-time.After(10 * time.Second):
		t.Fatal("no login")
	}
	f.door.Close()
	close(f.core.loginWaits)
	if p := result(t, done); p == nil || p.Code != tools.CodeUnavailable {
		t.Fatalf("%+v", p)
	}
	if _, live, ended := f.state(); len(live) != 0 || !slices.Equal(ended, []string{"zt-1"}) {
		t.Fatalf("live %v ended %v", live, ended)
	}
}

// The grant is revoked, and forgotten, while a call logs in: the call,
// authenticated before, is served, and the token it brought is ended as soon as it returns, never
// kept for the next call. The door keeps nothing of the login after it.
func TestRevokeDuringLogin(t *testing.T) {
	f := newFixture(t)
	f.core.loginStarts, f.core.loginWaits = make(chan struct{}), make(chan struct{})
	done := make(chan *tools.Problem)
	go func() {
		_, p := f.call(tools.NameFolders, nil) // Check passes here, before the revocation
		done <- p
	}()
	wait(t, "a login", f.core.loginStarts)
	if _, err := f.store.RevokeOf(f.grant.ID, accountA); err != nil {
		t.Fatal(err)
	}
	f.door.Forget(f.grant.ID)
	close(f.core.loginWaits)
	if p := result(t, done); p != nil {
		t.Fatalf("the call under way: %+v", p)
	}
	f.core.loginStarts = nil
	f.door.end(context.Background())
	f.door.mu.Lock()
	_, cached := f.door.tokens[f.grant.ID]
	left := len(f.door.logins) + len(f.door.forgotten)
	f.door.mu.Unlock()
	if _, live, ended := f.state(); cached || len(live) != 0 || !slices.Equal(ended, []string{"zt-1"}) || left != 0 {
		t.Fatalf("cached %v, live %v, ended %v, %d login(s) left in the door", cached, live, ended, left)
	}
}

// The grant is revoked between Check and the login: no login is under way
// for Forget to mark. The login reads the grant again, finds it gone, and is refused before it
// reaches Zimbra: no session to end, nothing kept.
func TestRevokeBetweenCheckAndLogin(t *testing.T) {
	f := newFixture(t)
	sess, err := f.door.Authenticate(context.Background(), f.bearer, clientA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.RevokeOf(f.grant.ID, accountA); err != nil {
		t.Fatal(err)
	}
	f.door.Forget(f.grant.ID)
	if _, p := sess.Call(context.Background(), tools.NameFolders, nil); p == nil || p.Code != tools.CodeUnauthenticated {
		t.Fatalf("the call after the revocation: %+v", p)
	}
	sess.Close()
	f.door.end(context.Background())
	f.door.mu.Lock()
	_, cached := f.door.tokens[f.grant.ID]
	left := len(f.door.logins) + len(f.door.forgotten)
	f.door.mu.Unlock()
	if logins, live, _ := f.state(); logins != 0 || len(live) != 0 || cached || left != 0 {
		t.Fatalf("logins %d, live %v, cached %v, %d left", logins, live, cached, left)
	}
	// A grant marked dead meanwhile is refused the same way.
	f = newFixture(t)
	sess, err = f.door.Authenticate(context.Background(), f.bearer, clientA)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.MarkDead(f.grant.ID, grant.DeadRefused); err != nil {
		t.Fatal(err)
	}
	if _, p := sess.Call(context.Background(), tools.NameFolders, nil); p == nil || p.Code != tools.CodeUnauthenticated {
		t.Fatalf("the call after the grant died: %+v", p)
	}
	sess.Close()
	if logins, _, _ := f.state(); logins != 0 {
		t.Fatalf("logged in for a dead grant: %d", logins)
	}
}

// A grant forgotten with no login under way leaves nothing behind: the next login keeps its token.
func TestForgetWithoutLogin(t *testing.T) {
	f := newFixture(t)
	f.door.Forget(f.grant.ID)
	if _, p := f.call(tools.NameFolders, nil); p != nil {
		t.Fatal(p)
	}
	f.door.mu.Lock()
	_, cached := f.door.tokens[f.grant.ID]
	left := len(f.door.logins) + len(f.door.forgotten)
	f.door.mu.Unlock()
	if !cached || left != 0 {
		t.Fatalf("cached %v, %d left", cached, left)
	}
}

// Two calls log in together: the second token replaces the first, which is ended once unused.
func TestLoginsRace(t *testing.T) {
	f := newFixture(t)
	f.core.loginStarts, f.core.loginWaits = make(chan struct{}, 2), make(chan struct{})
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, p := f.call(tools.NameFolders, nil); p != nil {
				t.Error(p)
			}
		}()
	}
	wait(t, "a login", f.core.loginStarts)
	wait(t, "a login", f.core.loginStarts)
	close(f.core.loginWaits)
	wait(t, "the calls", waitGroup(&wg))
	f.core.loginStarts = nil
	f.door.end(context.Background())
	if logins, live, ended := f.state(); logins != 2 || len(live) != 1 || len(ended) != 1 {
		t.Fatalf("logins %d live %v ended %v", logins, live, ended)
	}
	f.door.Close()
	if _, live, _ := f.state(); len(live) != 0 {
		t.Fatalf("left alive: %v", live)
	}
}

// Many calls at once, under -race: every token the door had is ended when it closes.
func TestConcurrentCalls(t *testing.T) {
	f := newFixture(t)
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if i%5 == 0 {
				f.clock.add(TokenLife / 4)
			}
			if i%7 == 0 {
				// Mailboxd loses sessions it has answered already: a token lost between its login
				// and its first request is another case, a grant ended as inactive.
				f.core.mu.Lock()
				for t := range f.core.live {
					if f.core.opened[t] {
						delete(f.core.live, t)
					}
				}
				f.core.mu.Unlock()
			}
			sess, err := f.door.Authenticate(context.Background(), f.bearer, clientA)
			if err != nil {
				t.Error(err)
				return
			}
			defer sess.Close()
			sess.Call(context.Background(), tools.NameFolders, nil)
		}()
	}
	wait(t, "the calls", waitGroup(&wg))
	f.door.Close()
	f.core.mu.Lock()
	defer f.core.mu.Unlock()
	for i := 1; i <= f.core.n; i++ {
		if tok := "zt-" + strconv.Itoa(i); !slices.Contains(f.core.ended, tok) && f.core.live[tok] {
			t.Errorf("%s neither ended nor lost", tok)
		}
	}
}

// Run ends the tokens the door forgets, without waiting for its sweep, and stops with its context.
func TestRunEndsForgottenTokens(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		f.door.Run(ctx)
		close(stopped)
	}()
	f.mustCall(tools.NameFolders, nil)
	f.store.Revoke(f.grant.ID)
	f.door.Authenticate(context.Background(), f.bearer, clientA)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, _, ended := f.state(); slices.Equal(ended, []string{"zt-1"}) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("not ended")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	wait(t, "Run", stopped)
}

// A client gone during the login leaves no Zimbra token the door does not know of.
func TestClientGoneDuringLogin(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	sess, err := f.door.Authenticate(ctx, f.bearer, clientA)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	sess.Call(ctx, tools.NameFolders, nil)
	sess.Close()
	f.mustCall(tools.NameFolders, nil) // the token the gone client made serves the next call
	if logins, live, _ := f.state(); logins != 1 || len(live) != 1 {
		t.Fatalf("%d logins, live %q", logins, live)
	}
	f.door.Close()
	if _, live, _ := f.state(); len(live) != 0 {
		t.Fatalf("a Zimbra token nobody ends: %q", live)
	}
}

// An EndSession that never answers is given up after endTime and logged; Run goes on, and Close
// returns.
func TestEndSessionIsBounded(t *testing.T) {
	f := newFixture(t)
	was := endTime
	endTime = 20 * time.Millisecond
	t.Cleanup(func() { endTime = was })
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		f.door.Run(ctx)
		close(stopped)
	}()
	defer func() {
		cancel()
		wait(t, "Run", stopped)
	}()
	f.mustCall(tools.NameFolders, nil)
	f.core.mu.Lock()
	f.core.endHangs = true
	f.core.mu.Unlock()
	f.store.Revoke(f.grant.ID)
	f.door.Authenticate(context.Background(), f.bearer, clientA)
	notEnded := func() int { return strings.Count(f.logs.String(), "Zimbra session not ended") }
	deadline := time.Now().Add(5 * time.Second)
	for notEnded() != 1 {
		if time.Now().After(deadline) {
			t.Fatal("Run waits for an EndSession that never answers")
		}
		time.Sleep(time.Millisecond)
	}
	if !strings.Contains(f.logs.String(), "deadline exceeded") {
		t.Fatalf("%s", f.logs)
	}
	// Another grant's token, then Close: bounded as well.
	tok, _, err := f.store.Create(grant.Terms{Account: accountA, Address: addressA, Name: "Autre",
		Scopes: []tools.Scope{tools.ScopeSearch}, Caps: grant.DefaultCaps}, []byte(appPassword), grant.Span(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	sess, err := f.door.Authenticate(context.Background(), tok.Reveal(), clientA)
	if err != nil {
		t.Fatal(err)
	}
	if _, p := sess.Call(context.Background(), tools.NameFolders, nil); p != nil {
		t.Fatalf("%+v", p)
	}
	sess.Close()
	cancel() // as serve does: Run stops first, so that Close ends the token itself
	wait(t, "Run", stopped)
	start := time.Now()
	f.door.Close()
	if time.Since(start) > 2*time.Second || notEnded() != 2 {
		t.Fatalf("Close: %v, %d failures logged", time.Since(start), notEnded())
	}
}

// held starts a call that stops in mailboxd, at its mailbox access number skip+1: before mailboxd
// looks at the token, or after it with after. It returns once the call is there, with what lets
// it go and what it returns.
func (f *fixture) held(skip int, after bool, name string, args any) (release func(), done <-chan *tools.Problem) {
	return f.heldAs(f.bearer, skip, after, name, args)
}

// heldAs is held with another grant's token.
func (f *fixture) heldAs(bearer string, skip int, after bool, name string, args any) (release func(), done <-chan *tools.Problem) {
	ch := make(chan struct{})
	f.core.mu.Lock()
	for range skip {
		f.core.holds = append(f.core.holds, hold{pass: true, ch: ch})
	}
	f.core.holds = append(f.core.holds, hold{after: after, ch: ch})
	f.core.mu.Unlock()
	out := make(chan *tools.Problem, 1)
	go func() {
		sess, err := f.door.Authenticate(context.Background(), bearer, clientA)
		if err != nil {
			out <- tools.NewProblem(tools.CodeUnauthenticated, "")
			return
		}
		defer sess.Close()
		raw, _ := json.Marshal(args)
		_, p := sess.Call(context.Background(), name, raw)
		out <- p
	}()
	select {
	case <-f.core.arrived:
	case p := <-out:
		f.t.Fatalf("the call did not reach mailboxd: %+v", p)
	case <-time.After(10 * time.Second):
		f.t.Fatal("the call did not reach mailboxd")
	}
	return func() { close(ch) }, out
}

// wait waits for ch to give a value or to close, and fails the test after 10 s: a mutant that keeps
// a call from coming fails the test instead of hanging it.
func wait[T any](t *testing.T, what string, ch <-chan T) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("waited 10 s for %s", what)
	}
}

// waitGroup closes the channel it returns when wg is done.
func waitGroup(wg *sync.WaitGroup) <-chan struct{} {
	ch := make(chan struct{})
	go func() {
		wg.Wait()
		close(ch)
	}()
	return ch
}

// result waits for a call held earlier.
func result(t *testing.T, done <-chan *tools.Problem) *tools.Problem {
	t.Helper()
	select {
	case p := <-done:
		return p
	case <-time.After(10 * time.Second):
		t.Fatal("the call did not return")
		return nil
	}
}

func (f *fixture) checks() int {
	f.core.mu.Lock()
	defer f.core.mu.Unlock()
	return f.core.checks
}

// A token forgotten while two calls use it is ended once the last returns, not before.
func TestTokenForgottenInUse(t *testing.T) {
	f := newFixture(t)
	releaseA, doneA := f.held(0, false, tools.NameFolders, nil)
	releaseB, doneB := f.held(0, false, tools.NameFolders, nil)
	f.door.forget(f.grant.ID)
	releaseA()
	if p := result(t, doneA); p != nil {
		t.Fatalf("A: %+v", p)
	}
	f.door.end(context.Background())
	if _, _, ended := f.state(); len(ended) != 0 {
		t.Fatalf("ended while a call uses it: %v", ended)
	}
	releaseB()
	if p := result(t, doneB); p != nil {
		t.Fatalf("B: %+v", p)
	}
	f.door.end(context.Background())
	if logins, live, ended := f.state(); logins != 1 || len(live) != 0 || !slices.Equal(ended, []string{"zt-1"}) {
		t.Fatalf("logins %d live %v ended %v", logins, live, ended)
	}
}

// Two calls lose the same session: the first logs in again, the second takes the new token, and
// the lost one is ended once.
func TestSessionLostUnderTwoCalls(t *testing.T) {
	f := newFixture(t)
	releaseA, doneA := f.held(0, false, tools.NameFolders, nil)
	releaseB, doneB := f.held(0, false, tools.NameFolders, nil)
	f.core.end("zt-1")
	releaseA()
	if p := result(t, doneA); p != nil {
		t.Fatalf("A: %+v", p)
	}
	releaseB()
	if p := result(t, doneB); p != nil {
		t.Fatalf("B: %+v", p)
	}
	if logins, _, _ := f.state(); logins != 2 {
		t.Fatalf("%d logins: the second call did not take the new token", logins)
	}
	f.door.Close()
	if _, live, ended := f.state(); len(live) != 0 || !slices.Equal(ended, []string{"zt-1", "zt-2"}) {
		t.Fatalf("live %v ended %v", live, ended)
	}
}

// Only a call that failed for the lost session is played again: not one that succeeded, nor one
// that failed for itself, though another call saw the session lost meanwhile.
func TestOnlyALostCallIsPlayedAgain(t *testing.T) {
	for name, c := range map[string]struct {
		tool   string
		skip   int
		code   string
		checks int
	}{
		"success":   {tools.NameFolders, 0, "", 3},
		"not found": {tools.NameRead, 1, tools.CodeNotFound, 4},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			var args any
			if c.tool == tools.NameRead {
				args = map[string]any{"id": f.ids.Seal(opaque.Message, accountA, "99999")}
			}
			releaseA, doneA := f.held(c.skip, true, c.tool, args) // past mailboxd's check
			releaseB, doneB := f.held(0, false, tools.NameFolders, nil)
			f.core.end("zt-1")
			releaseB()
			if p := result(t, doneB); p != nil {
				t.Fatalf("B: %+v", p)
			}
			releaseA()
			p := result(t, doneA)
			if (c.code == "" && p != nil) || (c.code != "" && (p == nil || p.Code != c.code)) {
				t.Fatalf("A: %+v", p)
			}
			if n := f.checks(); n != c.checks {
				t.Fatalf("%d calls to mailboxd, want %d: A was played again", n, c.checks)
			}
		})
	}
}

// A request the client gave up is not played again.
func TestCancelledCallIsNotPlayedAgain(t *testing.T) {
	f := newFixture(t)
	f.mustCall(tools.NameFolders, nil)
	f.core.end("zt-1")
	sess, err := f.door.Authenticate(context.Background(), f.bearer, clientA)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, p := sess.Call(ctx, tools.NameFolders, nil); p == nil {
		t.Fatal("served")
	}
	if logins, _, _ := f.state(); logins != 1 {
		t.Fatalf("%d logins", logins)
	}
}

// A grant that dies while another call holds its fresh token: the token is forgotten and ended.
func TestDeadDuringAnotherLogin(t *testing.T) {
	f := newFixture(t)
	f.core.loginStarts, f.core.loginWaits = make(chan struct{}, 2), make(chan struct{})
	results := make(chan *tools.Problem, 2)
	for range 2 {
		go func() {
			sess, err := f.door.Authenticate(context.Background(), f.bearer, clientA)
			if err != nil {
				results <- tools.NewProblem(tools.CodeUnauthenticated, "")
				return
			}
			defer sess.Close()
			_, p := sess.Call(context.Background(), tools.NameFolders, nil)
			results <- p
		}()
	}
	for range 2 {
		select {
		case <-f.core.loginStarts:
		case <-time.After(10 * time.Second):
			t.Fatal("no login")
		}
	}
	f.core.loginWaits <- struct{}{}
	if p := result(t, results); p != nil {
		t.Fatalf("first: %+v", p)
	}
	f.core.mu.Lock()
	f.core.refuse = true
	f.core.mu.Unlock()
	f.core.loginWaits <- struct{}{}
	if p := result(t, results); p == nil || p.Code != tools.CodeUnauthenticated {
		t.Fatalf("second: %+v", p)
	}
	f.door.mu.Lock()
	kept := len(f.door.tokens)
	f.door.mu.Unlock()
	f.door.end(context.Background())
	if _, live, _ := f.state(); kept != 0 || len(live) != 0 {
		t.Fatalf("the dead grant's token is kept: %d, live %v", kept, live)
	}
}

// A token too old for a call is ended even when the new login fails.
func TestOldTokenEndedWhenLoginFails(t *testing.T) {
	f := newFixture(t)
	f.mustCall(tools.NameFolders, nil)
	f.clock.add(TokenLife)
	f.core.loginErr = fmt.Errorf("%w: AuthRequest: service.FAILURE", core.ErrUnavailable)
	if _, p := f.call(tools.NameFolders, nil); p == nil || p.Code != tools.CodeUnavailable {
		t.Fatalf("%+v", p)
	}
	f.door.end(context.Background())
	if _, live, ended := f.state(); len(live) != 0 || !slices.Equal(ended, []string{"zt-1"}) {
		t.Fatalf("live %v ended %v", live, ended)
	}
}

// A grant past its end forgets and ends its Zimbra token at the next request.
func TestExpiredGrantEndsItsToken(t *testing.T) {
	f := newFixture(t)
	tok, g, err := f.store.Create(grant.Terms{Account: accountA, Address: addressA, Name: "Bref",
		Scopes: []tools.Scope{tools.ScopeSearch}, Caps: grant.DefaultCaps}, []byte(appPassword), grant.Span(2*time.Second)) // dated to the second
	if err != nil {
		t.Fatal(err)
	}
	sess, err := f.door.Authenticate(context.Background(), tok.Reveal(), clientA)
	if err != nil {
		t.Fatal(err)
	}
	if _, p := sess.Call(context.Background(), tools.NameFolders, nil); p != nil {
		t.Fatalf("%+v", p)
	}
	sess.Close()
	time.Sleep(time.Until(g.Expires) + 10*time.Millisecond)
	if _, err := f.door.Authenticate(context.Background(), tok.Reveal(), clientA); refusal(t, err) != grant.ReasonExpired {
		t.Fatalf("%v", err)
	}
	f.door.end(context.Background())
	if _, live, ended := f.state(); len(live) != 0 || !slices.Equal(ended, []string{"zt-1"}) {
		t.Fatalf("live %v ended %v", live, ended)
	}
}

// The tools get the account's time zone and the door's clock.
func TestZoneAndClockReachTheTools(t *testing.T) {
	f := newFixture(t)
	f.core.loc = time.FixedZone("UTC+2", 2*3600)
	raw, _ := json.Marshal(f.mustCall(tools.NameSearch, map[string]any{"limit": 5}))
	if !strings.Contains(string(raw), "+02:00") || strings.Contains(string(raw), `Z"`) {
		t.Fatalf("dates not in the account's zone: %s", raw)
	}
	f.clock.add(1000 * 24 * time.Hour)
	v := f.mustCall(tools.NameSearch, map[string]any{"within_days": 30})
	if raw, _ := json.Marshal(v); strings.Contains(string(raw), `"id"`) {
		t.Fatalf("the tools did not read the door's clock: %s", raw)
	}
}

// Run also finds the tokens grown old while no call used them, and ends them.
func TestRunSweepsOldTokens(t *testing.T) {
	f := newFixture(t)
	was := sweepEvery
	sweepEvery = 5 * time.Millisecond
	t.Cleanup(func() { sweepEvery = was })
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		f.door.Run(ctx)
		close(stopped)
	}()
	defer func() {
		cancel()
		wait(t, "Run", stopped)
	}()
	f.mustCall(tools.NameFolders, nil)
	time.Sleep(50 * time.Millisecond) // a few sweeps: the token is young, it stays
	if _, live, ended := f.state(); len(live) != 1 || len(ended) != 0 {
		t.Fatalf("live %q ended %q", live, ended)
	}
	f.clock.add(TokenLife)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, live, ended := f.state(); len(live) == 0 && slices.Equal(ended, []string{"zt-1"}) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("not swept")
		}
		time.Sleep(time.Millisecond)
	}
}

// What the tools find wrong with mailboxd reaches the log as an alarm, with the grant and no content.
func TestAlarm(t *testing.T) {
	f := newFixture(t)
	f.core.mail.SetTrap(true)
	f.mustCall(tools.NameSearch, map[string]any{"limit": 50})
	var n int
	for _, line := range strings.Split(f.logs.String(), "\n") {
		if strings.Contains(line, `"alarm":"`+tools.AlarmOutOfPerimeter+`"`) {
			n++
			if !strings.Contains(line, `"level":"ERROR"`) || !strings.Contains(line, `"grant":"`+f.grant.ID+`"`) {
				t.Errorf("%s", line)
			}
		}
	}
	if n == 0 {
		t.Fatalf("no alarm: %s", f.logs)
	}
}

// A grant that cannot be marked dead is logged so; the token is forgotten all the same.
func TestMarkDeadFails(t *testing.T) {
	f := newFixture(t)
	d, _ := New(Config{Store: failingStore{Store: f.store, markDead: errors.New("disk full")}, Core: f.core, IDs: f.ids, Audit: f.audit,
		Extract: tools.ModelText, Log: slog.New(slog.NewJSONHandler(f.logs, nil)), Now: f.clock.now})
	sess, err := d.Authenticate(context.Background(), f.bearer, clientA)
	if err != nil {
		t.Fatal(err)
	}
	if _, p := sess.Call(context.Background(), tools.NameFolders, nil); p != nil {
		t.Fatalf("%+v", p)
	}
	f.clock.add(TokenLife) // the next call logs in again, and is refused
	f.core.refuse = true
	_, p := sess.Call(context.Background(), tools.NameFolders, nil)
	sess.Close()
	if p == nil || p.Code != tools.CodeUnauthenticated {
		t.Fatalf("%+v", p)
	}
	logs := f.logs.String()
	if !strings.Contains(logs, "grant not marked dead") || !strings.Contains(logs, "disk full") || !strings.Contains(logs, "grant dead") {
		t.Fatalf("%s", logs)
	}
	d.Close()
	if _, live, _ := f.state(); len(live) != 0 {
		t.Fatalf("live %q", live)
	}
}

// An error reaches the log as valid UTF-8, and bounded.
func TestLogged(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"court", "court"},
		{"a\xffb", "a?b"},
		{strings.Repeat("é", 200), strings.Repeat("é", maxLogged/2) + "…"},
		{strings.Repeat("x", maxLogged-1) + "é", strings.Repeat("x", maxLogged-1) + "…"},
		{strings.Repeat("x", maxLogged), strings.Repeat("x", maxLogged)},
	} {
		if got := logged(errors.New(c.in)); got != c.want {
			t.Errorf("%.20q: %.20q… (%d bytes)", c.in, got, len(got))
		}
	}
}

// A store that cannot be read is a 503; a grant file that cannot be read is a 401.
func TestStoreErrors(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(f.dir, "grants", f.grant.ID+".json")
	os.WriteFile(path, []byte("{"), 0o600)
	_, err := f.door.Authenticate(context.Background(), f.bearer, clientA)
	if err == nil || errors.Is(err, mcp.ErrUnavailable) || !errors.Is(err, grant.ErrCorrupt) {
		t.Fatalf("corrupt: %v", err)
	}
	broken := failingStore{Store: f.store, check: errors.New("input/output error")}
	d, _ := New(Config{Store: broken, Core: f.core, IDs: f.ids, Extract: tools.ModelText, Audit: f.audit})
	if _, err := d.Authenticate(context.Background(), f.bearer, clientA); !errors.Is(err, mcp.ErrUnavailable) {
		t.Fatalf("unreadable: %v", err)
	}
}

type failingStore struct {
	*grant.Store
	check, touch, password, markDead error
	partial                          []byte // what Password gives with its error
}

func (s failingStore) MarkDead(id, why string) error {
	if s.markDead != nil {
		return s.markDead
	}
	return s.Store.MarkDead(id, why)
}

func (s failingStore) Check(presented string, from netip.Addr) (*grant.Grant, grant.Token, error) {
	if s.check != nil {
		return nil, grant.Token{}, s.check
	}
	return s.Store.Check(presented, from)
}

func (s failingStore) Touch(id string, from netip.Addr) error {
	if s.touch != nil {
		return s.touch
	}
	return s.Store.Touch(id, from)
}

func (s failingStore) Password(g *grant.Grant, tok grant.Token) ([]byte, error) {
	if s.password != nil {
		return s.partial, s.password
	}
	return s.Store.Password(g, tok)
}

// Each request notes its use and its address; a note that cannot be written does not stop it.
func TestTouch(t *testing.T) {
	f := newFixture(t)
	f.mustCall(tools.NameFolders, nil)
	all, _, _ := f.store.List()
	if len(all) != 1 || all[0].LastFrom != clientA.String() || all[0].LastUsed.IsZero() {
		t.Fatalf("%+v", all)
	}
	d, _ := New(Config{Store: failingStore{Store: f.store, touch: errors.New("disk full")}, Core: f.core, IDs: f.ids, Audit: f.audit,
		Extract: tools.ModelText, Log: slog.New(slog.NewJSONHandler(f.logs, nil))})
	sess, err := d.Authenticate(context.Background(), f.bearer, clientA)
	if err != nil {
		t.Fatal(err)
	}
	sess.Close()
	if !strings.Contains(f.logs.String(), "last use not written") {
		t.Fatal("not logged")
	}
}

// A password that does not unseal after Check accepted the token: the same 401, nothing sent.
func TestPasswordThatDoesNotUnseal(t *testing.T) {
	f := newFixture(t)
	partial := []byte("partial")
	d, _ := New(Config{Store: failingStore{Store: f.store, password: errors.New("tampered"), partial: partial}, Core: f.core, Audit: f.audit,
		IDs: f.ids, Extract: tools.ModelText, Log: slog.New(slog.NewJSONHandler(f.logs, nil))})
	sess, err := d.Authenticate(context.Background(), f.bearer, clientA)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	defer func() {
		if !bytes.Equal(partial, make([]byte, len(partial))) {
			t.Error("what Password gave with its error is not cleared")
		}
	}()
	if _, p := sess.Call(context.Background(), tools.NameFolders, nil); p == nil || p.Code != tools.CodeUnauthenticated {
		t.Fatalf("%+v", p)
	}
	if logins, _, _ := f.state(); logins != 0 {
		t.Fatal("sent")
	}
}

// mailboxd learns the client's address, as from the webmail; a loopback one stays out.
func TestClientAddressReachesMailboxd(t *testing.T) {
	f := newFixture(t)
	f.mustCall(tools.NameFolders, nil)
	sess, _ := f.door.Authenticate(context.Background(), f.bearer, netip.MustParseAddr("127.0.0.1"))
	f.clock.add(TokenLife) // the token grown old: the call logs in again, from the loopback
	sess.Call(context.Background(), tools.NameFolders, nil)
	sess.Close()
	f.core.mu.Lock()
	defer f.core.mu.Unlock()
	if !slices.Equal(f.core.clientIPs, []string{clientA.String(), ""}) {
		t.Fatalf("%q", f.core.clientIPs)
	}
}

func TestClientAddr(t *testing.T) {
	for _, c := range []struct {
		values []string
		want   string
	}{
		{nil, ""},
		{[]string{"203.0.113.5"}, "203.0.113.5"},
		{[]string{" 203.0.113.5 "}, "203.0.113.5"},
		{[]string{"198.51.100.9, 203.0.113.5"}, "203.0.113.5"},
		{[]string{"198.51.100.9", "203.0.113.5"}, "203.0.113.5"},
		{[]string{"203.0.113.5", "garbage"}, ""},
		{[]string{"garbage, 203.0.113.5"}, "203.0.113.5"},
		{[]string{"192.0.2.1, 198.51.100.9, 203.0.113.5"}, "203.0.113.5"},
		{[]string{"203.0.113.5,"}, ""},
		{[]string{""}, ""},
		{[]string{"203.0.113.5:443"}, ""},
		{[]string{"::ffff:203.0.113.5"}, "203.0.113.5"},
		{[]string{"2001:db8::1"}, "2001:db8::1"},
		{[]string{"fe80::1%eth0"}, "fe80::1"},
	} {
		r := httptest.NewRequest("POST", "/mcp", nil)
		for _, v := range c.values {
			r.Header.Add("X-Forwarded-For", v)
		}
		got := ClientAddr(r)
		if (c.want == "" && got.IsValid()) || (c.want != "" && got.String() != c.want) {
			t.Errorf("%q: %v, want %q", c.values, got, c.want)
		}
	}
}

// Through the MCP server: an authenticated answer carries the end date, a refusal does not, and
// a grant found dead during the call gives the same 401 as a wrong token.
func TestThroughTheServer(t *testing.T) {
	f := newFixture(t)
	srv, err := mcp.New(mcp.Config{Auth: f.door, ClientAddr: ClientAddr})
	if err != nil {
		t.Fatal(err)
	}
	post := func(bearer string) *httptest.ResponseRecorder {
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"mail_folders","_meta":{` +
			`"io.modelcontextprotocol/protocolVersion":"` + mcp.Version + `","io.modelcontextprotocol/clientCapabilities":{}}}}`
		r := httptest.NewRequest("POST", mcp.Path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+bearer)
		r.Header.Set("Mcp-Method", "tools/call")
		r.Header.Set("Mcp-Name", "mail_folders")
		r.Header.Set("MCP-Protocol-Version", mcp.Version)
		r.Header.Set("X-Forwarded-For", clientA.String())
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w
	}
	w := post(f.bearer)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Clients") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := w.Header().Get(mcp.HeaderExpires); got != f.grant.Expires.UTC().Format("Mon, 02 Jan 2006 15:04:05 GMT") {
		t.Fatalf("expires %q", got)
	}
	wrong := post(grant.NewToken().Reveal())
	f.core.refuse = true
	f.clock.add(TokenLife)
	dead := post(f.bearer)
	for _, w := range []*httptest.ResponseRecorder{wrong, dead} {
		if w.Code != 401 || w.Body.Len() != 0 || w.Header().Get(mcp.HeaderExpires) != "" {
			t.Fatalf("%d %v %q", w.Code, w.Header(), w.Body)
		}
	}
	if fmt.Sprint(wrong.Header()) != fmt.Sprint(dead.Header()) {
		t.Fatalf("two 401s:\n%v\n%v", wrong.Header(), dead.Header())
	}
	for _, w := range []*httptest.ResponseRecorder{w, wrong, dead} {
		if strings.Contains(w.Body.String(), "zt-") || strings.Contains(w.Body.String(), appPassword) {
			t.Fatal("a secret in the answer")
		}
	}
}
