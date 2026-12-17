// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakeAdmin plays zcsng-admin's socket as its contract says it, read from contrat/admin-v1.yaml: the routes are the
// contract's, each asks the token, the client's address and the request's id as the service does, and says its API-Version.
// A test sets what an operation answers, or that it refuses.
type fakeAdmin struct {
	t   *testing.T
	ops []op

	mu       sync.Mutex
	Hit      []string // the operations asked, in order ("me" aside, unless RecordMe)
	MeHits   int
	RecordMe bool
	Seen     []*http.Request   // what was asked
	Bodies   []string          // the bodies of the requests
	Refused  []string          // why a body was refused as unreadable
	Answers  map[string]string // by operation: the JSON of its 200
	Refuse   map[string]Refusal
	Version  string // API-Version; "" is "1.4"

	// Roles say who a token is: a token with no entry is an administrator of the server. World, when set, is what the
	// fake answers from for the operations of fakescope_test.go, bounded to a delegate's domains as the service does.
	Roles map[string]fakeRole
	// ByAccount says who an address is, for a test that signs in through the console: the token it was given is found by
	// TokenAccount.
	// Leak lists operations that a delegate is answered as an administrator of the server would be, while /me says its own
	// domains: it is what shows that a console shows what the service says, and does not cut it by /me.
	Leak         []string
	ByAccount    map[string]fakeRole
	TokenAccount func(token string) string
	World        *fakeWorld
	Settings     *fakeSettings
}

var idShape = regexp.MustCompile(`^[A-Za-z0-9._-]{0,64}$`)

func newFakeAdmin(t *testing.T) (*fakeAdmin, *Admin) {
	t.Helper()
	f := &fakeAdmin{t: t, ops: readContract(t), Answers: map[string]string{}, Refuse: map[string]Refusal{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return f, newAdminWith(hc)
}

// route finds the operation of a request by the contract's path templates; allow lists the methods the path has, for
// a method it does not.
func (f *fakeAdmin) route(r *http.Request) (o op, allow []string, ok bool) {
	for _, c := range f.ops {
		re := "^" + regexp.MustCompile(`\\\{[^}]+\\\}`).ReplaceAllString(regexp.QuoteMeta(c.Path), `[^/]+`) + "$"
		if !regexp.MustCompile(re).MatchString(r.URL.EscapedPath()) {
			continue
		}
		allow = append(allow, c.Method)
		if c.Method == r.Method {
			o, ok = c, true
		}
	}
	return o, allow, ok
}

// badBody says why a body is not the contract's, as the service's Decode does: one JSON object, of the names of its
// schema alone, each that the schema requires, and nothing after. A gesture with no body takes none.
func (f *fakeAdmin) badBody(o op, body string) string {
	if o.Body == "" {
		if body != "" {
			return "a body for a gesture that has none"
		}
		return ""
	}
	sc := readSchemas(f.t)[o.Body]
	d := json.NewDecoder(strings.NewReader(body))
	d.DisallowUnknownFields()
	var in map[string]json.RawMessage
	if err := d.Decode(&in); err != nil {
		return "the body does not read: " + err.Error()
	}
	if _, err := d.Token(); err == nil || err.Error() != "EOF" {
		return "more than one document"
	}
	for name := range in {
		if !slices.Contains(sc.Props, name) {
			return "unknown name " + name
		}
	}
	for _, name := range sc.Required {
		if _, ok := in[name]; !ok {
			return "name required: " + name
		}
	}
	return ""
}

func (f *fakeAdmin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v := f.Version
	if v == "" {
		v = "1.4"
	}
	// As the service does, in its order (service.go): the version on every answer, the request's id, the address, the
	// route, the token, then the body.
	w.Header().Set("API-Version", v)
	w.Header().Set("Content-Type", "application/json")
	refuse := func(status int, code string) {
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]string{"error": code, "message": "in English"})
	}
	if !idShape.MatchString(r.Header.Get("X-Request-Id")) {
		refuse(http.StatusBadRequest, "bad_request")
		return
	}
	if r.Header.Get("X-Real-IP") == "" {
		refuse(http.StatusBadRequest, "bad_request")
		return
	}
	o, allow, ok := f.route(r)
	switch {
	case len(allow) == 0:
		refuse(http.StatusNotFound, "not_found")
		return
	case !ok:
		w.Header().Set("Allow", strings.Join(allow, ", "))
		refuse(http.StatusMethodNotAllowed, "bad_request")
		return
	}
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		refuse(http.StatusUnauthorized, "token")
		return
	}
	raw, _ := io.ReadAll(r.Body)
	if why := f.badBody(o, string(raw)); why != "" {
		f.Refused = append(f.Refused, why)
		refuse(http.StatusBadRequest, "bad_request")
		return
	}
	if o.ID == "me" {
		f.MeHits++ // the console asks it at every page: it is counted apart, the lists of what a page asked do not hold it
	}
	if o.ID != "me" || f.RecordMe {
		f.Hit = append(f.Hit, o.ID)
		f.Seen = append(f.Seen, r)
		f.Bodies = append(f.Bodies, string(raw))
	}
	if rf, ok := f.Refuse[o.ID]; ok {
		w.WriteHeader(rf.Status)
		json.NewEncoder(w).Encode(map[string]any{"error": rf.Code, "message": rf.Message, "rule": rf.Rule, "n": rf.N})
		return
	}
	if f.scoped(w, r, o, raw) {
		return
	}
	if f.Settings != nil && f.Settings.serve(w, r, o.ID, raw) {
		return
	}
	a, ok := f.Answers[o.ID]
	if !ok {
		a = "{}"
	}
	if o.ID == "backup-move" { // accepted: the agent goes on without the answer
		w.WriteHeader(http.StatusAccepted)
	}
	w.Write([]byte(a))
}

var someone = Caller{Token: "tok-a", IP: "203.0.113.9"}

// clientCalls is a call of the client for each operation of the contract, by its id.
func clientCalls(a *Admin) map[string]func() error {
	ctx := context.Background()
	return map[string]func() error{
		"domains":          func() error { _, err := a.Domains(ctx, someone, "", 0); return err },
		"domain-create":    func() error { _, err := a.CreateDomain(ctx, someone, "example.test", ""); return err },
		"domain":           func() error { _, err := a.Domain(ctx, someone, "d1"); return err },
		"domain-contact":   func() error { _, err := a.SetDomainContact(ctx, someone, "d1", "c@example.test"); return err },
		"domain-close":     func() error { _, err := a.CloseDomain(ctx, someone, "d1"); return err },
		"domain-reopen":    func() error { _, err := a.ReopenDomain(ctx, someone, "d1"); return err },
		"accounts":         func() error { _, err := a.Accounts(ctx, someone, "d1", "", 0); return err },
		"account-create":   func() error { _, err := a.CreateAccount(ctx, someone, "a@example.test", "", "pw"); return err },
		"account":          func() error { _, err := a.Account(ctx, someone, "a1"); return err },
		"account-name":     func() error { _, err := a.SetAccountName(ctx, someone, "a1", "Alice"); return err },
		"account-password": func() error { _, err := a.SetPassword(ctx, someone, "a1", "pw"); return err },
		"account-lock":     func() error { _, err := a.LockAccount(ctx, someone, "a1"); return err },
		"account-unlock":   func() error { _, err := a.UnlockAccount(ctx, someone, "a1"); return err },
		"factor-reset":     func() error { _, err := a.ResetFactor(ctx, someone, "a1"); return err },
		"account-close":    func() error { _, err := a.CloseAccount(ctx, someone, "a1"); return err },
		"account-reopen":   func() error { _, err := a.ReopenAccount(ctx, someone, "a1", ""); return err },
		"alias-add":        func() error { _, err := a.AddAlias(ctx, someone, "a1", "b@example.test"); return err },
		"alias-remove":     func() error { _, err := a.RemoveAlias(ctx, someone, "a1", "b@example.test"); return err },
		"search":           func() error { _, err := a.Search(ctx, someone, "al", 0); return err },
		"admins":           func() error { _, err := a.Admins(ctx, someone); return err },
		"settings":         func() error { _, err := a.Settings(ctx, someone); return err },
		"services":         func() error { _, err := a.Services(ctx, someone); return err },
		"journal":          func() error { _, err := a.Journal(ctx, someone, "", 0); return err },
		"account-quota":    func() error { n := int64(5_000_000_000); _, err := a.SetQuota(ctx, someone, "a1", &n); return err },
		"lists":            func() error { _, err := a.Lists(ctx, someone, "d1", "", 0); return err },
		"list-create":      func() error { _, err := a.CreateList(ctx, someone, "all@example.test", "All", "", false); return err },
		"list":             func() error { _, err := a.List(ctx, someone, "l1"); return err },
		"list-change": func() error {
			n := "All staff"
			_, err := a.ChangeList(ctx, someone, "l1", ListChange{DisplayName: &n})
			return err
		},
		"list-delete":        func() error { _, err := a.DeleteList(ctx, someone, "l1"); return err },
		"list-members":       func() error { _, err := a.ListMembers(ctx, someone, "l1", "", 0); return err },
		"list-members-add":   func() error { _, err := a.AddMembers(ctx, someone, "l1", []string{"a@example.test"}); return err },
		"list-member-remove": func() error { _, err := a.RemoveMember(ctx, someone, "l1", "a@example.test"); return err },
		"list-alias-add":     func() error { _, err := a.AddListAlias(ctx, someone, "l1", "staff@example.test"); return err },
		"list-alias-remove":  func() error { _, err := a.RemoveListAlias(ctx, someone, "l1", "staff@example.test"); return err },
		"me":                 func() error { _, err := a.Me(ctx, someone); return err },
		"delegates":          func() error { _, err := a.Delegates(ctx, someone, "d1"); return err },
		"delegate-add":       func() error { _, err := a.AddDelegate(ctx, someone, "d1", "a1"); return err },
		"delegate-remove":    func() error { _, err := a.RemoveDelegate(ctx, someone, "d1", "a1"); return err },
		"backup-retention":   func() error { _, err := a.SetRetention(ctx, someone, 30); return err },
		"store-cold-days":    func() error { _, err := a.SetColdDays(ctx, someone, 90); return err },
		"store-keys":         func() error { _, err := a.SetStoreKeys(ctx, someone, "AK", "SK"); return err },
		"backup-target-add": func() error {
			_, err := a.AddBackupTarget(ctx, someone, TargetIn{Endpoint: "https://s3.example.test", Region: "eu", Bucket: "b", AccessKey: "AK", SecretKey: "SK"})
			return err
		},
		"backup-target-keys": func() error { _, err := a.SetTargetKeys(ctx, someone, "t1", "AK", "SK"); return err },
		"backup-start":       func() error { _, err := a.StartBackup(ctx, someone, "t1"); return err },
		"backup-move":        func() error { _, err := a.MoveBackup(ctx, someone, "t1"); return err },
	}
}

// The client has a method for every operation of the contract, and each one speaks the contract's route.
func TestTheClientSpeaksEveryGestureOfTheContract(t *testing.T) {
	f, a := newFakeAdmin(t)
	f.RecordMe = true
	calls := clientCalls(a)
	want := map[string]bool{}
	for _, o := range f.ops {
		want[o.ID] = true
		call := calls[o.ID]
		if call == nil {
			t.Errorf("the contract has %s %s (%s) and the client has no method for it", o.Method, o.Path, o.ID)
			continue
		}
		if err := call(); err != nil {
			t.Errorf("%s: %v", o.ID, err)
		}
	}
	for id := range calls {
		if !want[id] {
			t.Errorf("the client speaks %s, which the contract does not have", id)
		}
	}
	// Each call arrived at its own operation, by its method and its path.
	for _, id := range f.Hit {
		if !want[id] {
			t.Errorf("unknown operation hit: %s", id)
		}
	}
	if len(f.Refused) != 0 {
		t.Errorf("bodies the service would not read: %v", f.Refused)
	}
	// A gesture that has a body in the contract sent one, and the others sent none.
	for i, id := range f.Hit {
		var withBody string
		for _, o := range f.ops {
			if o.ID == id {
				withBody = o.Body
			}
		}
		if (withBody != "") != (f.Bodies[i] != "") {
			t.Errorf("%s: body %q for the schema %q", id, f.Bodies[i], withBody)
		}
	}
	if len(f.Hit) != len(f.ops) {
		t.Errorf("%d operations hit for %d in the contract: %v", len(f.Hit), len(f.ops), f.Hit)
	}
}

// Every gesture carries the token, the browser's address, and an id of the contract's shape.
func TestEveryRequestCarriesTheTokenTheAddressAndAnId(t *testing.T) {
	f, a := newFakeAdmin(t)
	if _, err := a.Domains(context.Background(), someone, "x", 5); err != nil {
		t.Fatal(err)
	}
	r := f.Seen[0]
	if r.Header.Get("Authorization") != "Bearer tok-a" || r.Header.Get("X-Real-IP") != "203.0.113.9" || !idShape.MatchString(r.Header.Get("X-Request-Id")) || r.Header.Get("X-Request-Id") == "" {
		t.Errorf("headers = %v", r.Header)
	}
	if r.URL.RawQuery != "after=x&limit=5" {
		t.Errorf("query = %q", r.URL.RawQuery)
	}
	// Without the address, the service says 400, and the client says it as a refusal.
	_, err := a.Domains(context.Background(), Caller{Token: "t"}, "", 0)
	var rf *Refusal
	if !asRefusal(err, &rf) || rf.Status != 400 || rf.Code != "bad_request" {
		t.Errorf("no address = %v", err)
	}
}

func asRefusal(err error, r **Refusal) bool {
	for err != nil {
		if x, ok := err.(*Refusal); ok {
			*r = x
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func TestRefusalsAreRefusalsWithTheirCodeRuleAndNumber(t *testing.T) {
	f, a := newFakeAdmin(t)
	ctx := context.Background()
	f.Refuse["account-password"] = Refusal{Status: 403, Code: "reauth", Message: "again"}
	_, err := a.SetPassword(ctx, someone, "a1", "x")
	if !IsReauth(err) {
		t.Errorf("reauth = %v", err)
	}
	f.Refuse["account-password"] = Refusal{Status: 422, Code: "weak", Message: "short", Rule: "short", N: 15}
	var rf *Refusal
	_, err = a.SetPassword(ctx, someone, "a1", "x")
	if !asRefusal(err, &rf) || rf.Code != "weak" || rf.Rule != "short" || rf.N != 15 || IsReauth(err) {
		t.Errorf("weak = %v", err)
	}
	f.Refuse["domain"] = Refusal{Status: 404, Code: "not_found"}
	if _, err := a.Domain(ctx, someone, "nope"); !asRefusal(err, &rf) || rf.Status != 404 || rf.Code != "not_found" {
		t.Errorf("not found = %v", err)
	}
	// What the client sends is escaped: nothing in an identifier leaves its segment.
	f.Refuse = map[string]Refusal{}
	if _, err := a.Account(ctx, someone, "a/../b"); err == nil {
		if got := f.Seen[len(f.Seen)-1].URL.EscapedPath(); got != "/admin/v1/accounts/a%2F..%2Fb" {
			t.Errorf("path = %s", got)
		}
	}
}

func TestAnotherMajorOfTheContractIsNotSpokenTo(t *testing.T) {
	f, a := newFakeAdmin(t)
	ctx := context.Background()
	f.Version = "1.7" // a minor above: welcome
	if _, err := a.Admins(ctx, someone); err != nil {
		t.Errorf("1.7 = %v", err)
	}
	if err := a.Probe(ctx); err != nil {
		t.Errorf("probe 1.7 = %v", err)
	}
	f.Version = "2.0"
	if _, err := a.Admins(ctx, someone); !errorsIs(err, ErrVersion) {
		t.Errorf("2.0 = %v", err)
	}
	if err := a.Probe(ctx); !errorsIs(err, ErrVersion) {
		t.Errorf("probe 2.0 = %v", err)
	}
	// An answer that is not the contract's shape is said so, not guessed.
	f.Version = ""
	f.Answers["admins"] = `{"admins": "no"}`
	if _, err := a.Admins(ctx, someone); !errorsIs(err, ErrBadAnswer) {
		t.Errorf("bad shape = %v", err)
	}
}

func errorsIs(err, target error) bool { return errors.Is(err, target) }

// The fake reads a body as the service's Decode does, so that a client that gets it wrong is seen.
func TestTheFakeRefusesABodyTheServiceWouldNotRead(t *testing.T) {
	f, a := newFakeAdmin(t)
	ctx := context.Background()
	for _, c := range []struct {
		name, method, path string
		in                 any
	}{
		{"no body for a gesture that needs one", http.MethodPost, "/admin/v1/accounts/a1/reopen", nil},
		{"a name it does not have", http.MethodPost, "/admin/v1/accounts/a1/reopen", map[string]string{"nope": "x"}},
		{"a name required and missing", http.MethodPost, "/admin/v1/accounts", map[string]string{"address": "a@example.test"}},
		{"a body for a gesture that has none", http.MethodPost, "/admin/v1/accounts/a1/lock", map[string]string{"as": "x"}},
	} {
		var rf *Refusal
		err := a.do(ctx, someone, c.method, c.path, nil, c.in, nil)
		if !asRefusal(err, &rf) || rf.Status != 400 || rf.Code != "bad_request" {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	if len(f.Refused) != 4 {
		t.Errorf("refused bodies = %v", f.Refused)
	}
	var rf *Refusal
	if err := a.do(ctx, someone, http.MethodGet, "/admin/v1/nowhere", nil, nil, nil); !asRefusal(err, &rf) || rf.Status != 404 {
		t.Errorf("a path that is not there = %v", err)
	}
	if err := a.do(ctx, someone, http.MethodDelete, "/admin/v1/domains", nil, nil, nil); !asRefusal(err, &rf) || rf.Status != 405 {
		t.Errorf("a method the path does not have = %v", err)
	}
	// {} reopens: the ordinary case, a closed account that kept its state.
	if _, err := a.ReopenAccount(ctx, someone, "a1", ""); err != nil {
		t.Errorf("reopen = %v", err)
	}
	if len(f.Bodies) == 0 || f.Bodies[len(f.Bodies)-1] != "{}" {
		t.Errorf("reopen sent %q", f.Bodies)
	}
}

// A limit out of 0 to 2^53 - 1 is not sent: the contract refuses it (bad_quota), and the client says so before asking.
// A null takes the account's own away; the body always names octets, as the contract requires.
func TestTheQuotaIsSentAsTheContractTakesIt(t *testing.T) {
	f, a := newFakeAdmin(t)
	ctx := context.Background()
	for _, n := range []int64{-1, MaxQuota + 1} {
		_, err := a.SetQuota(ctx, someone, "a1", &n)
		var rf *Refusal
		if !asRefusal(err, &rf) || rf.Code != "bad_quota" || rf.Status != 422 {
			t.Errorf("%d = %v", n, err)
		}
	}
	if len(f.Hit) != 0 {
		t.Errorf("a limit out of bounds was sent: %v", f.Hit)
	}
	zero, top := int64(0), int64(MaxQuota)
	for _, n := range []*int64{&zero, &top, nil} {
		if _, err := a.SetQuota(ctx, someone, "a1", n); err != nil {
			t.Errorf("%v: %v", n, err)
		}
	}
	want := []string{`{"octets":0}`, `{"octets":9007199254740991}`, `{"octets":null}`}
	if len(f.Bodies) != 3 || f.Bodies[0] != want[0] || f.Bodies[1] != want[1] || f.Bodies[2] != want[2] {
		t.Errorf("bodies = %q", f.Bodies)
	}
}

// What a list's gestures put in their paths and bodies: an address in a path is escaped, a change names only what it sets,
// and the members come as the contract's "addresses".
func TestTheListsSpeakTheirRoutesAndTheirBodies(t *testing.T) {
	f, a := newFakeAdmin(t)
	ctx := context.Background()
	name := "Staff"
	if _, err := a.ChangeList(ctx, someone, "l1", ListChange{DisplayName: &name}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.AddMembers(ctx, someone, "l1", []string{"a@example.test", "b@example.test"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RemoveMember(ctx, someone, "l1", "a+b@example.test/x"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateList(ctx, someone, "all@example.test", "", "", true); err != nil {
		t.Fatal(err)
	}
	if f.Bodies[0] != `{"display_name":"Staff"}` || f.Bodies[1] != `{"addresses":["a@example.test","b@example.test"]}` || f.Bodies[3] != `{"address":"all@example.test","hidden":true}` {
		t.Errorf("bodies = %q", f.Bodies)
	}
	if got := f.Seen[2].URL.EscapedPath(); got != "/admin/v1/lists/l1/members/a+b@example.test%2Fx" {
		t.Errorf("path = %q", got)
	}
}
