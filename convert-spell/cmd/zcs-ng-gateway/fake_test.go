// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// Secrets of the test mailbox. None may appear in what the command prints or writes in the clear.
const (
	mboxPassword = "mot-de-passe-de-la-boite"
	mboxCode     = "421337"
)

// mailboxd plays the two ports grant uses: the ordinary SOAP port, and AuthRequest on the
// authentication port (/service/admin/soap/), both on one TLS server of the loopback.
type mailboxd struct {
	t   *testing.T
	srv *httptest.Server

	mu        sync.Mutex
	twoFactor bool
	id, name  string
	aliases   []string
	tags      []map[string]any
	root      map[string]any
	asps      map[string]string // application passwords, by name
	// secrets are the MCP secrets by name (fluid-ng-2fa), and secretCreated when each was made, in milliseconds.
	secrets       map[string]string
	secretCreated map[string]int64
	// created is when an application password was created, in milliseconds, as Zimbra lists it.
	// One the test put in place without a date was created long ago; -1: the list gives no date.
	created map[string]int64
	// stamp, when set, is the date mailboxd gives a password it creates: its clock, not the test's.
	stamp int64
	limit int
	// mtaAccount is the account GetInfo names for a token of the authentication port; "" : id.
	mtaAccount string
	// zone is the account's time zone GetInfo gives (zimbraPrefTimeZoneId); "": none.
	zone string
	// pwDate is the date of the account's last password change GetInfo gives in its attrs section
	// (zimbraPasswordModifiedTime), as mailboxd writes it; "": none.
	pwDate string
	// refuseMTA: the authentication port refuses every application password.
	refuseMTA bool
	// createThenFail: CreateAppSpecificPassword writes the password, then answers a fault.
	createThenFail bool
	// revokeThenFail: RevokeAppSpecificPassword removes the password, then answers a fault.
	revokeThenFail bool
	// redirect, when set, answers every request of the ordinary port by a redirection to it.
	redirect string
	// hooks run before a request is answered; a non-empty result is a fault code.
	hooks    map[string]func(body map[string]any) string
	sessions map[string]bool // live tokens, session and authentication port alike
	early    map[string]bool // the provisional tokens the password gave
	ended    []string
	calls    []string
	// hits are the messages Search finds, and sources the messages as the content servlet gives them,
	// by identifier. Without hits, Search is unknown, as before.
	hits    []map[string]any
	sources map[string]string
	// forwarded is every request's path and X-Forwarded-For, as "path=address".
	forwarded []string
	n         int
	// zmprov is the program the configuration names to read an account in the core: the test binary,
	// which answers from this fake (fakeZmprov). others are the other accounts of the core, by
	// address, with their identifier; zmprovDown, when set, is the error every zmprov prints;
	// zmprovCalls are the arguments of each.
	zmprov      string
	others      map[string]string
	zmprovDown  string
	zmprovCalls [][]string
	// zmprovSays, when set, is what every zmprov prints, whatever it is asked.
	zmprovSays string
	// adminCalls are the administration port's requests, as "name by=…", for the token adminToken alone.
	adminCalls []string
}

// set changes the fake under its lock. Its handler reads it on another goroutine, and the zmprov a
// command runs reaches it from another process, through which the race detector sees no order.
func (d *mailboxd) set(f func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f()
}

// zmprovCallsNow is a copy of the zmprov calls so far, read under the fake's lock.
func (d *mailboxd) zmprovCallsNow() [][]string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.zmprovCalls)
}

func newMailboxd(t *testing.T) *mailboxd {
	d := &mailboxd{t: t, twoFactor: true, id: "acct-1", name: "boite@example.org", limit: 25, pwDate: "20261114095501.042Z",
		asps: map[string]string{}, created: map[string]int64{}, secrets: map[string]string{}, secretCreated: map[string]int64{}, sessions: map[string]bool{}, early: map[string]bool{}, hooks: map[string]func(map[string]any) string{},
		tags: []map[string]any{{"id": "64", "name": "Projet"}, {"id": "65", "name": "a,b"}, {"id": "66", "name": `cité "x"`}},
		root: map[string]any{"id": "1", "name": "USER_ROOT", "folder": []any{
			map[string]any{"id": "2", "name": "Inbox", "view": "message", "folder": []any{
				map[string]any{"id": "257", "name": "Projets", "view": "message"},
				map[string]any{"id": "258", "name": "Vieux", "view": "message"},
			}},
			map[string]any{"id": "3", "name": "Trash", "view": "message"},
			map[string]any{"id": "4", "name": "Junk", "view": "message"},
			map[string]any{"id": "5", "name": "Sent", "view": "message"},
			map[string]any{"id": "7", "name": "Contacts", "view": "contact"},
		}, "link": []any{
			map[string]any{"id": "300", "name": "Partage", "view": "message"},
		}}}
	d.others = map[string]string{"boite@example.org": "acct-1", "autre@example.org": "acct-2", "x@ailleurs.example": "acct-x", "y@example.org": "acct-y", "x@example.net": "acct-n", "x@other.org": "acct-xo", "a@other.org": "acct-o"}
	d.srv = httptest.NewUnstartedServer(d)
	d.srv.Config.ErrorLog = log.New(io.Discard, "", 0) // the handshakes the TLS tests refuse
	d.srv.StartTLS()
	t.Cleanup(d.srv.Close)
	d.zmprov = fakeZmprovFor(t, d.srv)
	return d
}

// fakeZmprovFor puts the test binary in a directory of its own under the name zmprov, with what it
// needs to reach the fake: its address and its certificate.
func fakeZmprovFor(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ca := filepath.Join(dir, "ca.pem")
	os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600)
	raw, _ := json.Marshal(map[string]string{"url": srv.URL, "ca": ca})
	os.WriteFile(filepath.Join(dir, "zmprov.json"), raw, 0o600)
	if err := os.Symlink(exe, filepath.Join(dir, "zmprov")); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "zmprov")
}

// fakeZmprov is the test binary run as zmprov: it asks the fake mailboxd, and prints its answer as
// zmprov prints it, on the standard output when the account is read, on the error output with a
// failure otherwise.
func fakeZmprov(args []string) int {
	var c struct{ URL, CA string }
	raw, _ := os.ReadFile(filepath.Join(filepath.Dir(os.Args[0]), "zmprov.json"))
	json.Unmarshal(raw, &c)
	pool := x509.NewCertPool()
	certs, _ := os.ReadFile(c.CA)
	pool.AppendCertsFromPEM(certs)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	resp, err := client.Get(c.URL + "/fake-zmprov?" + url.Values{"a": args}.Encode())
	if err != nil {
		fmt.Fprintln(os.Stderr, "ERROR: fake zmprov:", err)
		return 1
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		os.Stderr.Write(body)
		return 2
	}
	os.Stdout.Write(body)
	return 0
}

// answerZmprov answers one zmprov: "-l ga <key> zimbraId", the key being an address of an account or
// its identifier.
func (d *mailboxd) answerZmprov(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	args := r.URL.Query()["a"]
	d.zmprovCalls = append(d.zmprovCalls, args)
	if d.zmprovDown != "" {
		http.Error(w, d.zmprovDown, http.StatusInternalServerError)
		return
	}
	if d.zmprovSays != "" {
		io.WriteString(w, d.zmprovSays)
		return
	}
	if len(args) != 4 || args[0] != "-l" || args[1] != "ga" || args[3] != "zimbraId" {
		http.Error(w, "ERROR: unexpected arguments "+strings.Join(args, " "), http.StatusBadRequest)
		return
	}
	// The other accounts first: a test that puts an address in both says the core and the mailbox
	// disagree (an alias moved between zmprov and the login).
	key := args[2]
	id, name := "", ""
	for a, i := range d.others {
		if key == a || key == i {
			id, name = i, a
		}
	}
	if id == "" && (key == d.id || key == d.name || slices.Contains(d.aliases, key)) {
		id, name = d.id, d.name
	}
	if id == "" {
		http.Error(w, "ERROR: account.NO_SUCH_ACCOUNT (no such account: "+key+")", http.StatusNotFound)
		return
	}
	fmt.Fprintf(w, "# name %s\nzimbraId: %s\n\n", name, id)
}

func (d *mailboxd) token(kind string) string {
	d.n++
	tok := kind + "-" + strconv.Itoa(d.n)
	d.sessions[tok] = true
	return tok
}

// provisional is a new token of the first step of a login, shaped as mailboxd shapes it:
// <key version>_<HMAC>_<data in hexadecimal>, with the usage it writes there (u=tfa), which the front
// reads. A number stands for the key version, so that each token is unique.
func (d *mailboxd) provisional() string {
	d.n++
	data := "id=6:acct-1;exp=13:1893456000000;type=6:zimbra;u=3:tfa;"
	token := "provisional-" + strconv.Itoa(d.n) + "_" + strings.Repeat("ab", 20) + "_" + hex.EncodeToString([]byte(data))
	d.early[token] = true
	return token
}

func (d *mailboxd) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/fake-zmprov" {
		d.answerZmprov(w, r)
		return
	}
	if r.URL.Path == "/service/content/get" {
		d.content(w, r)
		return
	}
	raw, _ := io.ReadAll(r.Body)
	var env struct {
		Header struct {
			Context struct {
				AuthToken struct {
					Content string `json:"_content"`
				} `json:"authToken"`
			} `json:"context"`
		}
		Body map[string]map[string]any
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		d.t.Errorf("a request that is not JSON: %s", r.URL.Path)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.forwarded = append(d.forwarded, r.URL.Path+"="+r.Header.Get("X-Forwarded-For"))
	answer := func(name string, v any) {
		w.Header().Set("Content-Type", "application/json")
		if code, ok := v.(fault); ok {
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(map[string]any{"Body": map[string]any{"Fault": map[string]any{
				"Reason": map[string]any{"Text": code.reason}, "Detail": map[string]any{"Error": map[string]any{"Code": code.code}}}}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"Body": map[string]any{name + "Response": v}})
	}
	if r.URL.Path == "/service/admin/soap/AuthRequest" {
		d.calls = append(d.calls, "Auth@7073")
		body := env.Body["AuthRequest"]
		pw, _ := body["password"].(map[string]any)["_content"].(string)
		for _, p := range d.asps {
			if p == pw && !d.refuseMTA {
				answer("Auth", map[string]any{"authToken": []any{map[string]any{"_content": d.token("mta")}}})
				return
			}
		}
		answer("Auth", fault{code: "account.AUTH_FAILED", reason: "authentication failed"})
		return
	}
	if r.URL.Path == "/service/admin/soap/McpAuthRequest" {
		d.calls = append(d.calls, "McpAuth@7073")
		body := env.Body["McpAuthRequest"]
		acct, _ := body["account"].(string)
		secretName, _ := body["name"].(string)
		secret, _ := body["secret"].(string)
		if s, ok := d.secrets[secretName]; ok && s == secret && acct == d.name && !d.refuseMTA {
			answer("McpAuth", map[string]any{"authToken": []any{map[string]any{"_content": d.token("mta")}}, "lifetime": 300000})
			return
		}
		answer("McpAuth", fault{code: "account.AUTH_FAILED", reason: "authentication failed"})
		return
	}
	if a, isAdmin := strings.CutPrefix(r.URL.Path, "/service/admin/soap/"); isAdmin {
		d.adminSOAP(env.Body, env.Header.Context.AuthToken.Content, strings.TrimSuffix(a, "Request"), answer)
		return
	}
	name, ok := strings.CutPrefix(r.URL.Path, "/service/soap/")
	if ok && d.redirect != "" {
		d.calls = append(d.calls, "redirect")
		http.Redirect(w, r, d.redirect+r.URL.Path, http.StatusTemporaryRedirect)
		return
	}
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	name = strings.TrimSuffix(name, "Request")
	d.calls = append(d.calls, name)
	body := env.Body[name+"Request"]
	if h := d.hooks[name]; h != nil {
		if code := h(body); code != "" {
			answer(name, fault{code: code, reason: code})
			return
		}
	}
	if name == "Auth" {
		answer(name, d.auth(body))
		return
	}
	tok := env.Header.Context.AuthToken.Content
	if !d.sessions[tok] {
		answer(name, fault{code: "service.AUTH_REQUIRED", reason: "no valid authtoken present"})
		return
	}
	switch name {
	case "GetInfo":
		id := d.id
		if strings.HasPrefix(tok, "mta-") && d.mtaAccount != "" {
			id = d.mtaAccount
		}
		info := map[string]any{"id": id, "name": d.name}
		if d.zone != "" {
			info["prefs"] = map[string]any{"_attrs": map[string]any{"zimbraPrefTimeZoneId": d.zone}}
		}
		// The attrs section, when it is asked for, or when no section is: all of them.
		sections, _ := body["sections"].(string)
		if d.pwDate != "" && (sections == "" || slices.Contains(strings.Split(sections, ","), "attrs")) {
			info["attrs"] = map[string]any{"_attrs": map[string]any{"zimbraPasswordModifiedTime": d.pwDate}}
		}
		answer(name, info)
	case "GetFolder":
		answer(name, map[string]any{"folder": []any{d.root}})
	case "GetTag":
		answer(name, map[string]any{"tag": d.tags})
	case "GetAppSpecificPasswords":
		var data []any
		for n := range d.asps {
			p := map[string]any{"appName": n, "created": int64(1)}
			switch c := d.created[n]; {
			case c == -1:
				delete(p, "created")
			case c != 0:
				p["created"] = c
			}
			data = append(data, p)
		}
		answer(name, map[string]any{"appSpecificPasswords": map[string]any{"passwordData": data}})
	case "CreateAppSpecificPassword":
		app, _ := body["appName"].(string)
		switch {
		case d.asps[app] != "":
			answer(name, fault{code: "service.FAILURE", reason: "app-specific password already exists for the name " + app})
		case len(d.asps) >= d.limit:
			answer(name, fault{code: "service.FAILURE", reason: "app-specific password limit reached"})
		default:
			d.asps[app] = "asp" + strconv.Itoa(d.n) + "abcdefghijklmn"
			d.created[app] = time.Now().UnixMilli()
			if d.stamp != 0 {
				d.created[app] = d.stamp
			}
			d.n++
			if d.createThenFail {
				answer(name, fault{code: "service.FAILURE", reason: "lost"})
				return
			}
			answer(name, map[string]any{"pw": d.asps[app]})
		}
	case "ListMcpSecrets":
		var data []any
		for n := range d.secrets {
			data = append(data, map[string]any{"name": n, "created": d.secretCreated[n], "lastUsed": int64(0)})
		}
		answer(name, map[string]any{"secret": data})
	case "CreateMcpSecret":
		secretName, _ := body["name"].(string)
		if _, held := d.secrets[secretName]; held {
			answer(name, fault{code: "service.INVALID_REQUEST", reason: "invalid request: mcp: a secret is already held under that name"})
			return
		}
		d.secrets[secretName] = "sec" + strconv.Itoa(d.n) + "0123456789abcdef0123456789abcdef"
		d.secretCreated[secretName] = time.Now().UnixMilli()
		if d.stamp != 0 {
			d.secretCreated[secretName] = d.stamp
		}
		d.n++
		answer(name, map[string]any{"secret": []any{map[string]any{"_content": d.secrets[secretName]}}, "name": secretName})
	case "RevokeMcpSecret":
		secretName, _ := body["name"].(string)
		_, held := d.secrets[secretName]
		delete(d.secrets, secretName)
		delete(d.secretCreated, secretName)
		answer(name, map[string]any{"removed": held})
	case "RevokeAppSpecificPassword":
		app, _ := body["appName"].(string)
		delete(d.asps, app)
		delete(d.created, app)
		if d.revokeThenFail {
			answer(name, fault{code: "service.FAILURE", reason: "lost"})
			return
		}
		answer(name, map[string]any{})
	case "Search":
		if d.hits == nil {
			answer(name, fault{code: "service.UNKNOWN_DOCUMENT", reason: name})
			return
		}
		answer(name, map[string]any{"m": d.hits, "more": false})
	case "GetMsg":
		id, _ := body["m"].(map[string]any)["id"].(string)
		for _, h := range d.hits {
			if h["id"] == id {
				m := maps.Clone(h)
				m["mp"] = []any{map[string]any{"part": "1", "ct": "text/plain", "body": true, "content": "Bonjour"}}
				answer(name, map[string]any{"m": []any{m}})
				return
			}
		}
		answer(name, fault{code: "mail.NO_SUCH_MSG", reason: "no such message"})
	case "EndSession":
		delete(d.sessions, tok)
		d.ended = append(d.ended, tok)
		answer(name, map[string]any{})
	default:
		answer(name, fault{code: "service.UNKNOWN_DOCUMENT", reason: name})
	}
}

type fault struct{ code, reason string }

// content plays the content servlet: a message as it was received, for the session in the
// cookie, as mailboxd serves /service/content/get.
func (d *mailboxd) content(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.forwarded = append(d.forwarded, r.URL.Path+"="+r.Header.Get("X-Forwarded-For"))
	d.calls = append(d.calls, "content")
	c, err := r.Cookie("ZM_AUTH_TOKEN")
	if err != nil || !d.sessions[c.Value] {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	src, ok := d.sources[r.URL.Query().Get("id")]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	io.WriteString(w, src)
}

// auth plays AuthRequest on the ordinary port: the password, then the code with the provisional
// token. As mailboxd does (Auth.java), a token that already opens a session is answered back as it
// is, the code not looked at; a token that is neither a session nor one of its provisional tokens
// is refused.
func (d *mailboxd) auth(body map[string]any) any {
	account, _ := body["account"].(map[string]any)["_content"].(string)
	if account != d.name && !slices.Contains(d.aliases, account) {
		return fault{code: "account.AUTH_FAILED", reason: "authentication failed"}
	}
	if pw, ok := body["password"].(map[string]any); ok {
		if pw["_content"] != mboxPassword {
			return fault{code: "account.AUTH_FAILED", reason: "authentication failed"}
		}
		if !d.twoFactor {
			return map[string]any{"authToken": []any{map[string]any{"_content": d.token("session")}}}
		}
		return map[string]any{"authToken": []any{map[string]any{"_content": d.provisional()}},
			"twoFactorAuthRequired": map[string]any{"_content": "true"}}
	}
	presented, _ := body["authToken"].(map[string]any)["_content"].(string)
	switch {
	case d.sessions[presented]:
		return map[string]any{"authToken": []any{map[string]any{"_content": presented}}}
	case !d.early[presented]:
		return fault{code: "service.AUTH_REQUIRED", reason: "no valid authtoken present"}
	}
	code, _ := body["twoFactorCode"].(map[string]any)["_content"].(string)
	if code != mboxCode {
		return fault{code: "account.TWO_FACTOR_AUTH_FAILED", reason: "invalid code"}
	}
	if body["deviceTrusted"] != nil {
		d.t.Error("grant asked to trust a device")
	}
	return map[string]any{"authToken": []any{map[string]any{"_content": d.token("session")}}}
}

func (d *mailboxd) callList() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.calls)
}

// live lists the tokens not ended.
func (d *mailboxd) live() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []string
	for t := range d.sessions {
		out = append(out, t)
	}
	return out
}

func (d *mailboxd) appPasswords() map[string]string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[string]string{}
	for k, v := range d.asps {
		out[k] = v
	}
	return out
}

// fakeTerm types the answers in order, and keeps what is shown, and the lines it gave, to see that
// the command cleared them.
type fakeTerm struct {
	answers []string
	asked   []string
	given   [][]byte
	shown   strings.Builder
	showErr error
	onShow  func() // runs before Show answers
	// interruptAt is the question, from 1, during which a signal arrives; 0: none. The fake runs
	// what the command gave OnInterrupt, then answers errExited where the real one exits.
	interruptAt int
	interrupted func()
}

func (f *fakeTerm) OnInterrupt(fn func()) { f.interrupted = fn }

// errExited stands for the end of the process, in the fake.
var errExited = errors.New("fin du processus")

// cleared: every line given was cleared once used.
func (f *fakeTerm) cleared() bool {
	for _, g := range f.given {
		for _, b := range g {
			if b != 0 {
				return false
			}
		}
	}
	return true
}

func (f *fakeTerm) Secret(prompt string) ([]byte, error) {
	f.asked = append(f.asked, prompt)
	if len(f.asked) == f.interruptAt {
		if f.interrupted != nil {
			f.interrupted()
		}
		return nil, errExited
	}
	if len(f.answers) == 0 {
		return nil, i18n.New("input interrupted") // as readLine says it
	}
	line := []byte(f.answers[0])
	f.answers = f.answers[1:]
	f.given = append(f.given, line)
	return line, nil
}

func (f *fakeTerm) Show(text string) error {
	if f.onShow != nil {
		f.onShow()
	}
	if f.showErr != nil {
		return f.showErr
	}
	f.shown.WriteString(text)
	return nil
}

// setup writes a configuration toward the fake, with a private state directory whose door is open
// for example.org, and for the fake's account, activated; it returns its path.
func setup(t *testing.T, d *mailboxd) (configPath, state string) {
	t.Helper()
	dir := t.TempDir()
	state = filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	ca := filepath.Join(dir, "ca.pem")
	os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: d.srv.Certificate().Raw}), 0o600)
	configPath = filepath.Join(dir, "gateway.json")
	writeConfig(t, configPath, config{SOAP: d.srv.URL, MTAAuth: d.srv.URL, CAFile: ca, State: state,
		Audit: filepath.Join(dir, "audit.jsonl"), Zmprov: d.zmprov, ZimbraUser: currentUser(), Credential: "app"})
	var out, errOut strings.Builder
	if code := run(french, []string{"mcp", "open", "-config", configPath, "--domain", "example.org"}, &out, &errOut, noTerminal); code != exitOK {
		t.Fatalf("open: %d %s", code, errOut.String())
	}
	activate(t, state, d.id, d.name)
	return configPath, state
}

// activate activates MCP for an account, as its user does in the webmail's preferences.
func activate(t *testing.T, state, id, address string) {
	t.Helper()
	s, err := grant.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Activate(id, address); err != nil {
		t.Fatal(err)
	}
}

// activationPath is the file of an account's activation, as the store names it.
func activationPath(state, id string) string {
	sum := sha256.Sum256([]byte(id))
	return filepath.Join(state, "activations", hex.EncodeToString(sum[:])+".json")
}

func noTerminal() (terminal, error) { return nil, errNoTerminal }

// french is the language the tests play the commands in: their French texts were the commands' own
// before English became the source, and fr.json gives them back word for word. The audit log is
// English whatever the language.
var french = func() *i18n.Lang {
	l, ok := i18n.Lookup("fr")
	if !ok {
		panic("no French")
	}
	return l
}()

func writeConfig(t *testing.T, path string, c config) {
	t.Helper()
	raw, _ := json.Marshal(c)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func readConfig(t *testing.T, path string) config {
	t.Helper()
	var c config
	raw, _ := os.ReadFile(path)
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

// result is one run of the command.
type result struct {
	code        int
	out, errOut string
	term        *fakeTerm
}

func play(t *testing.T, term *fakeTerm, args ...string) result {
	t.Helper()
	var out, errOut strings.Builder
	opened := false
	open := func() (terminal, error) {
		opened = true
		if term == nil {
			return nil, errNoTerminal
		}
		return term, nil
	}
	code := run(french, args, &out, &errOut, open)
	if term != nil && !opened && len(term.asked) > 0 {
		t.Fatal("asked without a terminal")
	}
	return result{code: code, out: out.String(), errOut: errOut.String(), term: term}
}

func typing() *fakeTerm { return &fakeTerm{answers: []string{mboxPassword, mboxCode}} }

// fixed is a clock for the tests that read dates.
var fixed = time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)

// adminToken is the administration token of the test's global administrator on the fake's administration port.
const adminToken = "0_administration-token-of-the-test"

// adminSOAP plays the administration port for what the gateway's administration socket asks of it: GetInfo (the account
// namespace) and GetAccount (the administration one), in the shapes the real server gives (internal/zimbra's tests, and the
// answers of a Zimbra 10.1.21 to the same requests, recorded). Called under d.mu.
func (d *mailboxd) adminSOAP(body map[string]map[string]any, token, name string, answer func(string, any)) {
	if token != adminToken {
		answer(name, fault{code: "service.AUTH_REQUIRED", reason: "no valid authtoken present"})
		return
	}
	switch name {
	case "GetInfo":
		d.adminCalls = append(d.adminCalls, "GetInfo")
		answer(name, map[string]any{"id": "root-id", "name": "root@example.org",
			"attrs": map[string]any{"_attrs": map[string]any{"zimbraIsAdminAccount": "TRUE"}}})
	case "GetAccount":
		acc, _ := body["GetAccountRequest"]["account"].(map[string]any)
		by, _ := acc["by"].(string)
		key, _ := acc["_content"].(string)
		d.adminCalls = append(d.adminCalls, "GetAccount by="+by)
		id, primary := "", ""
		switch {
		case key == "root-id" && by == "id":
			id, primary = "root-id", "root@example.org"
		case by == "id" && key == d.id, by == "name" && (key == d.name || slices.Contains(d.aliases, key)):
			id, primary = d.id, d.name
		case by == "name" && d.others[key] != "":
			id, primary = d.others[key], key
		}
		if id == "" {
			answer(name, fault{code: "account.NO_SUCH_ACCOUNT", reason: "no such account: " + key})
			return
		}
		attrs := []any{map[string]any{"n": "zimbraId", "_content": id}}
		if id == "root-id" {
			attrs = append(attrs, map[string]any{"n": "zimbraIsAdminAccount", "_content": "TRUE"})
		}
		answer(name, map[string]any{"account": []any{map[string]any{"name": primary, "id": id, "a": attrs}}})
	default:
		answer(name, fault{code: "service.UNKNOWN_DOCUMENT", reason: name})
	}
}
