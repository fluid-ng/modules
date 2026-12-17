// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/gocore"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

const (
	goID      = "1b4e28ba-2fa1-41d2-883f-0016d3cca427"
	goName    = "essai@example.org"
	goInbox   = "1a000000-0000-4000-8000-000000000001"
	goSecret  = "abcd-efgh-2345-6789"
	goToken   = "gw-token-1"
	goSockDir = "gwc"
)

// goCoreFake answers on a Unix socket as the Go core's socket for the gateway does, for one
// account: goName, which has a second factor when needsCode. It keeps the paths it was asked, with
// the client's address each request named, and the secrets it made, by name.
type goCoreFake struct {
	mu        sync.Mutex
	needsCode bool
	taken     bool // the account has a secret of the name asked already
	asked     []string
	from      []string // path=X-Real-IP, one a request
	secrets   map[string]string
	retired   []string
}

func (f *goCoreFake) paths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

// reached is what paths gives, each with the client's address its request named.
func (f *goCoreFake) reached() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.from)
}

func (f *goCoreFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, r.URL.Path)
	f.from = append(f.from, r.URL.Path+"="+r.Header.Get("X-Real-IP"))
	refuse := func(status int, kind string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": kind})
	}
	reply := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	bearer := r.Header.Get("Authorization") == "Bearer "+goToken
	switch r.URL.Path {
	case "/gateway/secrets":
		var q struct{ Address, Name, Password, Code string }
		if json.NewDecoder(r.Body).Decode(&q) != nil || q.Address != goName || q.Password != mboxPassword {
			refuse(http.StatusUnauthorized, "invalid")
			return
		}
		if f.needsCode && q.Code != mboxCode {
			refuse(http.StatusUnauthorized, "code")
			return
		}
		if _, there := f.secrets[q.Name]; there || f.taken {
			refuse(http.StatusConflict, "taken")
			return
		}
		f.secrets[q.Name] = goSecret
		reply(map[string]string{"secret": goSecret})
	case "/gateway/auth":
		var q struct{ Address, Secret string }
		if json.NewDecoder(r.Body).Decode(&q) != nil || q.Address != goName || q.Secret != goSecret {
			refuse(http.StatusUnauthorized, "invalid")
			return
		}
		reply(map[string]string{"token": goToken})
	case "/gateway/logout":
		w.WriteHeader(http.StatusNoContent)
	case "/gateway/retire":
		if !bearer {
			refuse(http.StatusUnauthorized, "token")
			return
		}
		for name, v := range f.secrets {
			if v == goSecret {
				delete(f.secrets, name)
				f.retired = append(f.retired, name)
			}
		}
		w.WriteHeader(http.StatusNoContent)
	case "/jmap/session":
		if !bearer {
			refuse(http.StatusUnauthorized, "token")
			return
		}
		reply(map[string]any{"accounts": map[string]any{goID: map[string]any{"name": goName, "isPersonal": true}}, "username": goName})
	case "/jmap/api":
		if !bearer {
			refuse(http.StatusUnauthorized, "token")
			return
		}
		var q struct {
			MethodCalls [][]json.RawMessage `json:"methodCalls"`
		}
		if json.NewDecoder(r.Body).Decode(&q) != nil || len(q.MethodCalls) != 1 {
			refuse(http.StatusBadRequest, "request")
			return
		}
		var name, id string
		_ = json.Unmarshal(q.MethodCalls[0][0], &name)
		_ = json.Unmarshal(q.MethodCalls[0][2], &id)
		if name != "Mailbox/get" {
			reply(map[string]any{"methodResponses": []any{[]any{"error", map[string]string{"type": "unknownMethod"}, id}}})
			return
		}
		list := []map[string]any{{"id": goInbox, "name": "Inbox", "parentId": nil, "role": "inbox", "totalEmails": 2}}
		reply(map[string]any{"methodResponses": []any{[]any{name, map[string]any{"list": list, "notFound": []string{}}, id}}})
	default:
		refuse(http.StatusNotFound, "not-found")
	}
}

// setupGoCore writes a configuration toward a fake Go core, with a private state directory whose
// door is open for example.org; the account is not activated. zmprov is a path that does not
// exist: nothing on the Go core runs it. The command does not run as root, even when the tests do.
func setupGoCore(t *testing.T) (f *goCoreFake, configPath, state string) {
	t.Helper()
	was := asRoot
	asRoot = func() bool { return false }
	t.Cleanup(func() { asRoot = was })
	dir := t.TempDir()
	state = filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	// A socket's path is short: the test's directory may not be.
	sockDir, err := os.MkdirTemp("", goSockDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(sockDir) })
	socket := filepath.Join(sockDir, "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	f = &goCoreFake{secrets: map[string]string{}}
	srv := &http.Server{Handler: f, ReadHeaderTimeout: 5 * time.Second}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	configPath = filepath.Join(dir, "gateway.json")
	writeConfig(t, configPath, config{Core: coreGo, CoreSocket: socket, State: state, Audit: filepath.Join(dir, "audit.jsonl"),
		Zmprov: filepath.Join(dir, "no-zmprov"), ZimbraUser: currentUser()})
	if r := play(t, nil, "mcp", "open", "-config", configPath, "--domain", "example.org"); r.code != exitOK {
		t.Fatalf("open: %d %s", r.code, r.errOut)
	}
	return f, configPath, state
}

// TestGrantOnCore: on the Go core, grant asks the password, then the code the core asks for, and
// the core makes the secret; the token is shown on the terminal alone, the core's token ended,
// the secret kept, and the result line names the account by its identifier.
func TestGrantOnCore(t *testing.T) {
	f, cfg, state := setupGoCore(t)
	f.needsCode = true
	activate(t, state, goID, goName)
	r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "Essai@Example.org", "--name", "Essai")
	if r.code != exitOK {
		t.Fatalf("%d %s", r.code, r.errOut)
	}
	if want := []string{"Mot de passe de essai@example.org : ", "Code de double authentification : "}; !slices.Equal(r.term.asked, want) {
		t.Errorf("asked %q", r.term.asked)
	}
	if !r.term.cleared() {
		t.Error("the password or the code is not cleared")
	}
	gs := grants(t, state)
	if len(gs) != 1 || gs[0].Account != goID || gs[0].Address != goName || !gs[0].OnCore() || gs[0].Perimeter.Folders != nil {
		t.Fatalf("grants %+v", gs)
	}
	if !strings.Contains(r.term.shown.String(), grant.Prefix) || strings.Contains(r.out, grant.Prefix) || strings.Contains(r.errOut, grant.Prefix) {
		t.Errorf("the token: shown %q, out %q", r.term.shown.String(), r.out)
	}
	want := []string{"/gateway/secrets", "/gateway/secrets", "/gateway/auth", "/jmap/session", "/jmap/session", "/jmap/api", "/gateway/logout"}
	if got := f.paths(); !slices.Equal(got, want) {
		t.Errorf("paths %q, want %q", got, want)
	}
	if _, kept := f.secrets["MCP — Essai"]; !kept || len(f.retired) != 0 {
		t.Errorf("secrets %v, retired %q", f.secrets, f.retired)
	}
	acts := actsOf(trailOf(t, state), audit.ActionGrant)
	if len(acts) != 2 || acts[1].Result != audit.ResultOK || acts[1].Account == nil || acts[1].Account.ID != goID {
		t.Fatalf("audit %+v", acts)
	}
	if doors := actsOf(trailOf(t, state), audit.ActionDoor); len(doors) != 2 { // the domain opened, nothing else
		t.Errorf("door lines %+v", doors)
	}
}

// TestGrantOnCoreActivates: an account that has not activated MCP is refused once its secret is
// made, which is retired; --activate activates it, and the audit log says so.
func TestGrantOnCoreActivates(t *testing.T) {
	f, cfg, state := setupGoCore(t)
	r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", goName, "--name", "Essai")
	if r.code != exitRefused || !strings.Contains(r.errOut, "mcp grant --activate") {
		t.Fatalf("%d %s", r.code, r.errOut)
	}
	if !slices.Equal(f.retired, []string{"MCP — Essai"}) || len(grants(t, state)) != 0 {
		t.Fatalf("retired %q", f.retired)
	}
	r = play(t, typing(), "mcp", "grant", "-config", cfg, "--account", goName, "--name", "Essai", "--activate")
	if r.code != exitOK || !strings.Contains(r.out, "le MCP est activé pour "+goName) {
		t.Fatalf("%d %s %s", r.code, r.out, r.errOut)
	}
	s, err := grant.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	if d, err := s.DoorFor(goID); err != nil || !d.OpensFor(goID, goName) {
		t.Errorf("not active: %v", err)
	}
	lines := trailOf(t, state)
	var activated []audit.Event
	for _, e := range actsOf(lines, audit.ActionDoor) {
		if strings.Contains(e.Detail, "MCP activated by mcp grant") {
			activated = append(activated, e)
		}
	}
	if len(activated) != 1 || activated[0].Account == nil || activated[0].Account.ID != goID || activated[0].Result != audit.ResultOK {
		t.Errorf("activation lines %+v", activated)
	}
	if acts := actsOf(lines, audit.ActionGrant); len(acts) != 4 || !strings.Contains(acts[2].Detail, "with the activation of MCP") {
		t.Errorf("grant lines %+v", acts)
	}
}

// TestGrantOnCoreAsksNothingWhileRefused: a domain closed, or a grant of the name at that address,
// is refused before the terminal is asked anything, and before the core is reached.
func TestGrantOnCoreAsksNothingWhileRefused(t *testing.T) {
	f, cfg, state := setupGoCore(t)
	activate(t, state, goID, goName)
	if r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "bob@example.net", "--name", "Essai"); r.code != exitRefused ||
		len(r.term.asked) != 0 {
		t.Errorf("domain closed: %d %q %s", r.code, r.term.asked, r.errOut)
	}
	if r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", goName, "--name", "Essai"); r.code != exitOK {
		t.Fatalf("%d %s", r.code, r.errOut)
	}
	before := len(f.paths())
	if r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", goName, "--name", "Essai"); r.code != exitRefused ||
		len(r.term.asked) != 0 || !strings.Contains(r.errOut, "mcp revoke --id") {
		t.Errorf("name taken: %d %q %s", r.code, r.term.asked, r.errOut)
	}
	if len(f.paths()) != before {
		t.Errorf("the core was asked: %q", f.paths()[before:])
	}
	if r := play(t, nil, "mcp", "grant", "-config", cfg, "--account", goName, "--name", "Autre"); r.code != exitRefused ||
		!strings.Contains(r.errOut, "terminal") || len(f.paths()) != before {
		t.Errorf("no terminal: %d %s", r.code, r.errOut)
	}
}

// TestGrantOnCoreRefusesRoot: the core's socket closes any connection but the gateway user's, so
// grant refuses root before the terminal is asked anything, the core reached, or the audit log
// written.
func TestGrantOnCoreRefusesRoot(t *testing.T) {
	f, cfg, state := setupGoCore(t)
	activate(t, state, goID, goName)
	asRoot = func() bool { return true }
	r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", goName, "--name", "Essai")
	if r.code != exitUsage || len(r.term.asked) != 0 || !strings.Contains(r.errOut, "sous cet utilisateur") {
		t.Errorf("%d %q %s", r.code, r.term.asked, r.errOut)
	}
	if len(f.paths()) != 0 || len(grants(t, state)) != 0 {
		t.Errorf("paths %q, %d grant(s)", f.paths(), len(grants(t, state)))
	}
	if acts := actsOf(trailOf(t, state), audit.ActionGrant); len(acts) != 0 {
		t.Errorf("audit %+v", acts)
	}
}

// TestGrantOnCoreSecretRefused: what the core refuses as it makes the secret is said, and nothing
// is left: neither a grant nor a token.
func TestGrantOnCoreSecretRefused(t *testing.T) {
	f, cfg, state := setupGoCore(t)
	activate(t, state, goID, goName)
	f.needsCode = true
	r := play(t, &fakeTerm{answers: []string{mboxPassword, "000000"}}, "mcp", "grant", "-config", cfg, "--account", goName, "--name", "Essai")
	if r.code != exitRefused || !strings.Contains(r.errOut, "code refusé") || !r.term.cleared() {
		t.Errorf("code: %d %s", r.code, r.errOut)
	}
	r = play(t, &fakeTerm{answers: []string{"faux"}}, "mcp", "grant", "-config", cfg, "--account", goName, "--name", "Essai")
	if r.code != exitRefused || !strings.Contains(r.errOut, "mot de passe refusé pour "+goName) || len(r.term.asked) != 1 {
		t.Errorf("password: %d %q %s", r.code, r.term.asked, r.errOut)
	}
	f.needsCode, f.taken = false, true
	r = play(t, typing(), "mcp", "grant", "-config", cfg, "--account", goName, "--name", "Essai")
	if r.code != exitRefused || !strings.Contains(r.errOut, "choisissez un autre nom") {
		t.Errorf("taken: %d %s", r.code, r.errOut)
	}
	if len(grants(t, state)) != 0 || slices.Contains(f.paths(), "/gateway/auth") {
		t.Errorf("left: %d grant(s), paths %q", len(grants(t, state)), f.paths())
	}
}

// TestRevokeOnCore: on the Go core, revoke --account finds the account in the state directory, and
// says what the secret becomes; --in-account is a usage error.
func TestRevokeOnCore(t *testing.T) {
	_, cfg, state := setupGoCore(t)
	activate(t, state, goID, goName)
	if r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", goName, "--name", "Essai"); r.code != exitOK {
		t.Fatalf("%d %s", r.code, r.errOut)
	}
	if r := play(t, typing(), "mcp", "revoke", "-config", cfg, "--account", goName, "--in-account"); r.code != exitUsage || len(r.term.asked) != 0 {
		t.Errorf("--in-account: %d %s", r.code, r.errOut)
	}
	r := play(t, nil, "mcp", "revoke", "-config", cfg, "--account", goName)
	if r.code != exitOK || !strings.Contains(r.out, "Sur le cœur Go, le prochain changement du mot de passe du compte le retire") {
		t.Fatalf("%d %s %s", r.code, r.out, r.errOut)
	}
	if len(grants(t, state)) != 0 {
		t.Error("the grant is still there")
	}
	if r := play(t, nil, "mcp", "close", "-config", cfg, "--account", goName); r.code != exitOK {
		t.Fatalf("close: %d %s", r.code, r.errOut)
	}
	s, err := grant.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	if d, err := s.Door(); err != nil || d.Admits(goID, goName) || d.AdmitsAddress(goName) {
		t.Errorf("not closed: %v", err)
	}
	if r := play(t, nil, "mcp", "open", "-config", cfg, "--account", goName); r.code != exitOK {
		t.Fatalf("open: %d %s", r.code, r.errOut)
	}
	if r := play(t, nil, "mcp", "close", "-config", cfg, "--account", "autre@example.org"); r.code != exitRefused ||
		!strings.Contains(r.errOut, "le cœur Go n'est pas interrogé") {
		t.Errorf("unknown: %d %s", r.code, r.errOut)
	}
}

// TestStoreAccount: an account is read in the state directory by the address or the identifier
// its grants, its activation or its closure were written with; the activation's address wins.
func TestStoreAccount(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := grant.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenDomain("example.org", grant.DefaultPolicy()); err != nil {
		t.Fatal(err)
	}
	if err := s.Activate("id-a", "old@example.org"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Create(grant.Terms{Account: "id-a", Address: "old@example.org", Name: "x", Scopes: []tools.Scope{tools.ScopeSearch},
		Caps: grant.DefaultCaps, Credential: grant.CredentialCore}, []byte("s"), grant.Span(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.Activate("id-a", "new@example.org"); err != nil { // renamed, then activated again
		t.Fatal(err)
	}
	if _, err := s.CloseAccount("id-b", "closed@example.org"); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]coreAccount{
		"old@example.org":    {id: "id-a", name: "new@example.org"},
		"new@example.org":    {id: "id-a", name: "new@example.org"},
		"id-a":               {id: "id-a", name: "new@example.org"},
		"closed@example.org": {id: "id-b", name: "closed@example.org"},
	} {
		if got, err := storeAccount(s, key); err != nil || got != want {
			t.Errorf("%s: %+v %v", key, got, err)
		}
	}
	if _, err := storeAccount(s, "nobody@example.org"); err == nil {
		t.Error("an account the directory does not know")
	}
	if _, err := storeAccount(s, "-x"); err == nil {
		t.Error("a key that is not one")
	}
	// The address of a closed account, now the activation's of another one: two accounts.
	if err := s.Activate("id-c", "old@example.org"); err != nil {
		t.Fatal(err)
	}
	if _, err := storeAccount(s, "old@example.org"); err == nil || !strings.Contains(err.Error(), "names 2 accounts") {
		t.Errorf("two accounts: %v", err)
	}
}

// secretMakerFunc is a core that makes secrets as its function says.
type secretMakerFunc func(password, code []byte) ([]byte, error)

func (f secretMakerFunc) NewSecret(_ context.Context, _, _ string, password, code []byte) ([]byte, error) {
	defer clear(password)
	defer clear(code)
	return f(password, code)
}

// TestAskSecret: each refusal of the core is said for what it is, and the code is asked only when
// the core asks for it.
func TestAskSecret(t *testing.T) {
	for _, c := range []struct {
		err   error
		asked int
		says  string
	}{
		{core.ErrLoginRefused, 1, "password refused"},
		{gocore.ErrBlocked, 1, "blocked for a while"},
		{gocore.ErrEnrol, 1, "two-factor authentication up first"},
		{gocore.ErrNameTaken, 1, "choose another name"},
		{gocore.ErrName, 1, "does not take"},
		{core.ErrUnavailable, 1, "creation of"},
		{gocore.ErrCode, 2, "code refused"},
	} {
		term := &fakeTerm{answers: []string{mboxPassword, mboxCode}}
		err := c.err
		_, got := askSecret(context.Background(), secretMakerFunc(func([]byte, []byte) ([]byte, error) { return nil, err }),
			term, nil, goName, "MCP — Essai")
		if got == nil || !strings.Contains(got.Error(), c.says) || len(term.asked) != c.asked || !term.cleared() {
			t.Errorf("%v: %v, asked %d", c.err, got, len(term.asked))
		}
	}
	term := &fakeTerm{answers: []string{mboxPassword, mboxCode}}
	secret, err := askSecret(context.Background(), secretMakerFunc(func(password, code []byte) ([]byte, error) {
		switch {
		case string(password) != mboxPassword:
			return nil, core.ErrLoginRefused
		case len(code) == 0:
			return nil, gocore.ErrCode
		case string(code) != mboxCode:
			return nil, errors.New("wrong code")
		}
		return []byte(goSecret), nil
	}), term, nil, goName, "MCP — Essai")
	if err != nil || string(secret) != goSecret || len(term.asked) != 2 || !term.cleared() {
		t.Errorf("%q %v, asked %d", secret, err, len(term.asked))
	}
}

// TestLoadConfigOnCore: the Go core needs its socket, and none of what reaches Zimbra.
func TestLoadConfigOnCore(t *testing.T) {
	dir := t.TempDir()
	write := func(raw string) string {
		p := filepath.Join(dir, "c.json")
		if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	c, err := loadConfig(write(`{"core":"zcsng","core_socket":"/run/zcs-ng/gateway.sock","state":"/s"}`), true)
	if err != nil || !c.goCore() || c.CoreSocket != "/run/zcs-ng/gateway.sock" {
		t.Fatalf("%+v %v", c, err)
	}
	if c, err := loadConfig(write(`{"core":"zimbra","soap":"https://a.b"}`), true); err != nil || c.goCore() {
		t.Fatalf("zimbra: %+v %v", c, err)
	}
	for _, raw := range []string{
		`{"core":"zcsng"}`,
		`{"core":"zcsng","core_socket":"run/gateway.sock"}`,
		`{"core":"zcsng","core_socket":"/run/../gateway.sock"}`,
		`{"core":"zcsng","core_socket":"/run/g.sock","soap":"https://a.b"}`,
		`{"core":"zcsng","core_socket":"/run/g.sock","admin_soap":"https://127.0.0.1:7071"}`,
		`{"core":"zcsng","core_socket":"/run/g.sock","credential":"mcp"}`,
		`{"core":"zcsng","core_socket":"/run/g.sock","ca_file":"/ca.pem"}`,
		`{"core":"zcsng","core_socket":"/run/g.sock","server_name":"mail"}`,
		`{"core_socket":"/run/g.sock"}`,
		`{"core":"go"}`,
	} {
		if _, err := loadConfig(write(raw), true); err == nil {
			t.Errorf("%s accepted", raw)
		}
	}
}

// TestActivateOnZimbra: --activate is a usage error on Zimbra, before anything is read.
func TestActivateOnZimbra(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "gateway.json")
	writeConfig(t, cfg, config{SOAP: "https://mail.example.org", State: filepath.Join(dir, "absent"), Audit: filepath.Join(dir, "a.jsonl"),
		Zmprov: filepath.Join(dir, "no-zmprov"), ZimbraUser: currentUser()})
	r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", goName, "--name", "Essai", "--activate")
	if r.code != exitUsage || len(r.term.asked) != 0 || !strings.Contains(r.errOut, "--activate") {
		t.Errorf("%d %s", r.code, r.errOut)
	}
	if _, err := os.Stat(filepath.Join(dir, "a.jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the audit log is written: %v", err)
	}
}

// TestServeOnCore: on the Go core, serve opens the grant's mailbox through the core's socket with
// the grant's secret, names the client's address to the core, needs nothing of Zimbra, and logs
// the core's token out at the stop.
func TestServeOnCore(t *testing.T) {
	f, cfgPath, state := setupGoCore(t)
	activate(t, state, goID, goName)
	r := play(t, typing(), "mcp", "grant", "-config", cfgPath, "--account", goName, "--name", "Essai")
	token := tokenRE.FindString(r.term.shown.String())
	if r.code != exitOK || token == "" {
		t.Fatalf("grant: %d %s", r.code, r.errOut)
	}
	granted := len(f.reached())
	cfg := readConfig(t, cfgPath)
	s := startServe(t, &cfg)

	ok := s.folders(token, "192.0.2.9")
	if ok.code != 200 || !strings.Contains(ok.body, "Inbox") {
		t.Fatalf("%d %s", ok.code, ok.body)
	}
	if again := s.folders(token, "192.0.2.9"); again.code != 200 {
		t.Fatalf("%d %s", again.code, again.body)
	}
	if err := s.stop(); err != nil {
		t.Fatal(err)
	}
	got := f.reached()[granted:]
	if countOf(got, "/gateway/auth=192.0.2.9") != 1 || countOf(got, "/jmap/api=192.0.2.9") != 2 {
		t.Errorf("one login for two calls, each with the client's address: %q", got)
	}
	if len(got) == 0 || !strings.HasPrefix(got[len(got)-1], "/gateway/logout=") {
		t.Errorf("the core's token not logged out at the stop: %q", got)
	}
	logs := s.logs.String()
	if !strings.Contains(logs, `"msg":"mcp: serving"`) || !strings.Contains(logs, `"core":"`+coreGo+`"`) {
		t.Errorf("the start does not name the core: %s", logs)
	}
	for _, secret := range []string{token, goSecret, goToken, mboxPassword} {
		if strings.Contains(logs, secret) || strings.Contains(ok.body, secret) {
			t.Errorf("a secret (%.4s…) logged or answered", secret)
		}
	}
}

// TestServeOnCoreRefusesSockets: on the Go core, serve does not start when systemd passes the
// console's socket, which speaks for Zimbra's accounts, nor the webmail's without the modules' keys,
// which its routes need there; it closes every socket and makes no key.
func TestServeOnCoreRefusesSockets(t *testing.T) {
	f, cfgPath, state := setupGoCore(t)
	cfg := readConfig(t, cfgPath)
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, which := range []string{frontSocket, adminSocket} {
		dir, err := os.MkdirTemp("", goSockDir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		var ls [2]net.Listener
		for i, name := range []string{"s", "o"} {
			if ls[i], err = net.Listen("unix", filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
		}
		var fl, al net.Listener
		if which == frontSocket {
			fl = ls[1]
		} else {
			al = ls[1]
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second) // a serve that starts stops
		err = serveAll(ctx, &cfg, ls[0], fl, al, discard)
		cancel()
		want := "named " + which + ","
		if which == frontSocket {
			want = "modules_keys is missing"
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v", which, err)
		}
		for _, l := range ls {
			_ = l.(interface{ SetDeadline(time.Time) error }).SetDeadline(time.Now().Add(2 * time.Second))
			c, err := l.Accept()
			if err == nil {
				c.Close()
			}
			if !errors.Is(err, net.ErrClosed) {
				t.Fatalf("%s: the listener %s is left open: %v", which, l.Addr(), err)
			}
		}
	}
	if _, err := os.Lstat(filepath.Join(state, "opaque.key")); err == nil {
		t.Error("a key made for a refused start")
	}
	if got := f.paths(); len(got) != 0 {
		t.Errorf("the core asked: %q", got)
	}
}
