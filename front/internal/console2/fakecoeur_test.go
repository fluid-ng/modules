// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeCore plays the core's socket of the console as the core does (internal/serve/console.go): the browser's address
// asked on every path, a route with its method alone, a token of the console for Bearer, and the refusals it has.
type fakeCore struct {
	t *testing.T

	mu      sync.Mutex
	Seen    []string          // "METHOD path" of each request, in order
	Queries []string          // the raw query of /usage, in order
	Tokens  map[string]bool   // the tokens given and not ended
	Who     map[string]string // the address each token was given to
	// The administrators: address → password. An administrator with a second factor has a code; the others are let in
	// by the password alone; mustEnrol have none and are asked for one.
	Admins       map[string]string
	Factor       map[string]string // address → the code that is right now
	MustEnrol    map[string]bool
	ReauthRefuse string                      // a refusal of the proof again (its code) after the password is right, when set: what the core can say in a race
	StatusDown   []map[string]any            // the servers /status says are down (name, since), besides the core, when set
	NoAlerts     bool                        // an older core: /alerts is not known (404)
	Alerts       *string                     // what /alerts answers (a JSON document), when set; otherwise no alert
	NotServing   string                      // /status says the core does not serve, for this reason, when set
	UsageRefuse  *Refusal                    // /usage answers this refusal (status and code) instead of its lines, when set
	Usage        map[string][]map[string]any // domain → the lines /usage says, in the order of the accounts
	steps        map[string]string           // step → address
	enrolling    map[string]string
	next         int
}

func newFakeCore(t *testing.T) (*fakeCore, *Core) {
	t.Helper()
	f := &fakeCore{t: t, Tokens: map[string]bool{}, Who: map[string]string{}, Admins: map[string]string{}, Factor: map[string]string{}, MustEnrol: map[string]bool{},
		steps: map[string]string{}, enrolling: map[string]string{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return f, newCoreWith(hc)
}

// Account is the address a token was given to.
func (f *fakeCore) Account(token string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Who[token]
}

func (f *fakeCore) id(prefix string) string {
	f.next++
	return prefix + string(rune('a'+f.next%26)) + strings.Repeat("x", f.next/26+1)
}

func (f *fakeCore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Seen = append(f.Seen, r.Method+" "+r.URL.Path)
	w.Header().Set("Content-Type", "application/json")
	say := func(status int, v any) {
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v)
	}
	refuse := func(status int, code string) { say(status, map[string]string{"error": code}) }
	// The core answers a missing address in plain text, with no code (console.go): the console must not look for one.
	if r.Header.Get("X-Real-IP") == "" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte("the client's address is asked in X-Real-IP\n"))
		return
	}
	allowed := map[string]string{"/auth/login": "POST", "/auth/code": "POST", "/auth/totp/begin": "POST", "/auth/totp/finish": "POST",
		"/auth/reauth": "POST", "/auth/logout": "POST", "/auth/whoami": "GET", "/status": "GET", "/usage": "GET", "/alerts": "GET"}
	m, known := allowed[r.URL.Path]
	if r.URL.Path == "/alerts" && f.NoAlerts {
		known = false
	}
	switch {
	case !known:
		refuse(http.StatusNotFound, "not-found")
		return
	case m != r.Method:
		// A route with another method: 405 in plain text (console.go).
		w.Header().Set("Allow", m)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusMethodNotAllowed)
		w.Write([]byte("method not allowed\n"))
		return
	}
	var in map[string]string
	if r.Body != nil && r.Method == http.MethodPost {
		// An unreadable body is the core's "request" (web.go), for the routes that read one.
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil && r.URL.Path != "/auth/logout" {
			refuse(http.StatusBadRequest, "request")
			return
		}
	}
	bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	held := func() bool {
		if !f.Tokens[bearer] || bearer == "" {
			refuse(http.StatusUnauthorized, "token")
			return false
		}
		// As the core's holder (tokens.go): the token of an account that has no factor, where one is asked of it, is no
		// token of the console any more.
		if who := f.Who[bearer]; f.Factor[who] == "" && f.MustEnrol[who] {
			refuse(http.StatusUnauthorized, "token")
			return false
		}
		return true
	}
	give := func(addr string, extra map[string]any) {
		tok := f.id("tok-")
		f.Tokens[tok] = true
		f.Who[tok] = addr
		out := map[string]any{"token": tok, "expires": "2030-01-02T03:04:05Z"}
		for k, v := range extra {
			out[k] = v
		}
		say(http.StatusOK, out)
	}
	switch r.URL.Path {
	case "/auth/login":
		pw, ok := f.Admins[in["address"]]
		switch {
		case !ok || pw != in["password"]:
			refuse(http.StatusForbidden, "invalid")
		case f.MustEnrol[in["address"]]:
			refuse(http.StatusForbidden, "enrol")
		case f.Factor[in["address"]] != "":
			st := f.id("step-")
			f.steps[st] = in["address"]
			say(http.StatusOK, map[string]string{"step": st})
		default:
			give(in["address"], nil)
		}
	case "/auth/code":
		addr, ok := f.steps[in["step"]]
		switch {
		case !ok:
			refuse(http.StatusForbidden, "step")
		case f.Factor[addr] != in["code"]:
			refuse(http.StatusForbidden, "code")
		default:
			delete(f.steps, in["step"])
			give(addr, nil)
		}
	case "/auth/totp/begin":
		pw, ok := f.Admins[in["address"]]
		switch {
		case !ok || pw != in["password"]:
			refuse(http.StatusForbidden, "invalid")
		case !f.MustEnrol[in["address"]] && f.Factor[in["address"]] != "":
			refuse(http.StatusForbidden, "not-enrolling")
		default:
			st := f.id("enrol-")
			f.enrolling[st] = in["address"]
			say(http.StatusOK, map[string]string{"uri": "otpauth://totp/x:a?secret=JBSWY3DP&issuer=x", "step": st})
		}
	case "/auth/totp/finish":
		addr, ok := f.enrolling[in["step"]]
		switch {
		case !ok:
			refuse(http.StatusForbidden, "step")
		case in["code"] != "123456":
			refuse(http.StatusForbidden, "code")
		default:
			delete(f.enrolling, in["step"])
			delete(f.MustEnrol, addr)
			f.Factor[addr] = "123456"
			// The factor confirmed ends the account's tokens (confirm, totp.go): the sign-in that comes next is the one
			// that gives a new one.
			for tok, who := range f.Who {
				if who == addr {
					delete(f.Tokens, tok)
				}
			}
			give(addr, map[string]any{"codes": []string{"aaaa1111", "bbbb2222"}})
		}
	case "/auth/reauth":
		if !held() {
			return
		}
		// As the core (proveAgain, then Authenticate): a wrong password is "invalid" and nothing else; the account that has
		// no factor, where one is asked of it, is "enrol"; the one that has a factor is "code" for a code empty or wrong. An
		// administrator with none, where none is asked, goes through with the password alone.
		who := f.Who[bearer]
		switch {
		case in["password"] != f.Admins[who]:
			refuse(http.StatusForbidden, "invalid")
			return
		case f.ReauthRefuse != "":
			refuse(http.StatusForbidden, f.ReauthRefuse)
			return
		case f.Factor[who] == "" && f.MustEnrol[who]:
			refuse(http.StatusForbidden, "enrol")
			return
		case f.Factor[who] != "" && in["code"] != f.Factor[who]:
			refuse(http.StatusForbidden, "code")
			return
		}
		delete(f.Tokens, bearer)
		give(who, nil) // the new token is the same account's
	case "/auth/logout":
		if bearer == "" {
			refuse(http.StatusUnauthorized, "token")
			return
		}
		delete(f.Tokens, bearer)
		w.WriteHeader(http.StatusNoContent)
	case "/auth/whoami":
		if !held() {
			return
		}
		say(http.StatusOK, map[string]string{"account": "A1", "domain": "D1", "address": "root@example.test", "token_id": "T1", "expires": "2030-01-02T03:04:05Z"})
	case "/usage":
		if !held() {
			return
		}
		if f.UsageRefuse != nil {
			refuse(f.UsageRefuse.Status, f.UsageRefuse.Code)
			return
		}
		// As the core reads the query (console_usage.go): the domain, then the account alone, or a page's after and limit;
		// anything else, a name twice, an account with a page's names, a limit out of 1 to 500, is "request".
		f.Queries = append(f.Queries, r.URL.Query().Encode())
		q := r.URL.Query()
		for k, v := range q {
			if k != "domain" && k != "account" && k != "after" && k != "limit" || len(v) > 1 {
				refuse(http.StatusBadRequest, "request")
				return
			}
		}
		if q.Get("domain") == "" || q.Has("account") && (q.Get("account") == "" || q.Has("after") || q.Has("limit")) {
			refuse(http.StatusBadRequest, "request")
			return
		}
		if q.Has("limit") {
			if n, err := strconv.Atoi(q.Get("limit")); err != nil || n < 1 || n > 500 {
				refuse(http.StatusBadRequest, "request")
				return
			}
		}
		lines := f.Usage[q.Get("domain")]
		var next any
		if a := q.Get("account"); a != "" {
			var one []map[string]any
			for _, l := range lines {
				if l["account"] == a {
					one = append(one, l)
				}
			}
			if one == nil {
				refuse(http.StatusNotFound, "not-found")
				return
			}
			lines = one
		} else {
			// A page as the core cuts it: at most limit lines after the account "after", in the order of the accounts, and
			// the "after" of the next page when there are more.
			limit := 100
			if q.Has("limit") {
				limit, _ = strconv.Atoi(q.Get("limit"))
			}
			if after := q.Get("after"); after != "" {
				for i, l := range lines {
					if l["account"] == after {
						lines = lines[i+1:]
						break
					}
				}
			}
			if len(lines) > limit {
				lines = lines[:limit]
				next = lines[limit-1]["account"]
			}
		}
		say(http.StatusOK, map[string]any{"accounts": append([]map[string]any{}, lines...), "server": 1_000_000_000, "next": next})
	case "/alerts":
		// The core's /alerts: GET only (405 above), the console's token, "domain" at most once and no other parameter (400 request).
		if !held() {
			return
		}
		q := r.URL.Query()
		for k, v := range q {
			if k != "domain" || len(v) != 1 {
				refuse(http.StatusBadRequest, "request")
				return
			}
		}
		if f.Alerts != nil {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(*f.Alerts))
			return
		}
		say(http.StatusOK, map[string]any{"alerts": []any{}, "more": false, "partial": false, "read_at": "2026-12-16T12:00:00Z"})
	case "/status":
		if !held() {
			return
		}
		servers := []map[string]any{{"name": "core", "down": false, "since": nil}}
		servers = append(servers, f.StatusDown...)
		serving := map[string]any{"ok": f.NotServing == ""}
		if f.NotServing != "" {
			serving["reason"] = f.NotServing
		}
		say(http.StatusOK, map[string]any{"serving": serving, "servers": servers,
			"queues": map[string]any{"partial": false}, "started_at": "2026-12-16T00:00:00Z", "version": "test"})
	}
}

func TestTheLoginWithoutASecondFactorGivesATokenAtOnce(t *testing.T) {
	f, c := newFakeCore(t)
	f.Admins["root@example.test"] = "right"
	ctx := context.Background()
	step, tok, err := c.Login(ctx, "203.0.113.9", "root@example.test", "right")
	if err != nil || step.Step != "" || tok.Token == "" {
		t.Fatalf("login = %+v %+v %v", step, tok, err)
	}
	id, err := c.Whoami(ctx, "203.0.113.9", tok.Token)
	if err != nil || id.Address != "root@example.test" {
		t.Errorf("whoami = %+v %v", id, err)
	}
	if st, err := c.Status(ctx, "203.0.113.9", tok.Token); err != nil || !st.Serving.OK || st.Version != "test" || len(st.Servers) != 1 {
		t.Errorf("status = %+v %v", st, err)
	}
	if err := c.Logout(ctx, "203.0.113.9", tok.Token); err != nil {
		t.Errorf("logout = %v", err)
	}
	// A token that ended opens nothing.
	var rf *Refusal
	if _, err := c.Whoami(ctx, "203.0.113.9", tok.Token); !asRefusal(err, &rf) || rf.Code != "token" || rf.Status != 401 {
		t.Errorf("whoami after logout = %v", err)
	}
	if _, _, err := c.Login(ctx, "203.0.113.9", "root@example.test", "wrong"); !asRefusal(err, &rf) || rf.Code != "invalid" {
		t.Errorf("wrong password = %v", err)
	}
	// Without the browser's address the core says 400 in text: a refusal with no code.
	if _, _, err := c.Login(ctx, "", "root@example.test", "right"); !asRefusal(err, &rf) || rf.Status != 400 || rf.Code != "" {
		t.Errorf("no address = %v", err)
	}
	if err := c.Logout(ctx, "203.0.113.9", "none"); err != nil {
		t.Errorf("logout of a token the core does not hold = %v", err) // 204: ended now or before
	}
}

func TestTheSecondFactorIsAskedWhenTheAdministratorHasOne(t *testing.T) {
	f, c := newFakeCore(t)
	f.Admins["root@example.test"], f.Factor["root@example.test"] = "right", "654321"
	ctx := context.Background()
	step, tok, err := c.Login(ctx, "203.0.113.9", "root@example.test", "right")
	if err != nil || step.Step == "" || tok.Token != "" {
		t.Fatalf("login = %+v %+v %v", step, tok, err)
	}
	var rf *Refusal
	if _, err := c.Code(ctx, "203.0.113.9", step.Step, "000000"); !asRefusal(err, &rf) || rf.Code != "code" {
		t.Errorf("wrong code = %v", err)
	}
	got, err := c.Code(ctx, "203.0.113.9", step.Step, "654321")
	if err != nil || got.Token == "" {
		t.Fatalf("code = %+v %v", got, err)
	}
	// The step ended with the token.
	if _, err := c.Code(ctx, "203.0.113.9", step.Step, "654321"); !asRefusal(err, &rf) || rf.Code != "step" {
		t.Errorf("code again = %v", err)
	}
	// Proving again gives a new token, and the former ends.
	fresh, err := c.Reauth(ctx, "203.0.113.9", got.Token, "right", "654321")
	if err != nil || fresh.Token == "" || fresh.Token == got.Token {
		t.Fatalf("reauth = %+v %v", fresh, err)
	}
	if _, err := c.Whoami(ctx, "203.0.113.9", got.Token); !asRefusal(err, &rf) || rf.Code != "token" {
		t.Errorf("the former token = %v", err)
	}
}

func TestAnAdministratorWhoMustHaveASecondFactorSetsItUp(t *testing.T) {
	f, c := newFakeCore(t)
	f.Admins["new@example.test"], f.MustEnrol["new@example.test"] = "right", true
	ctx := context.Background()
	var rf *Refusal
	if _, _, err := c.Login(ctx, "203.0.113.9", "new@example.test", "right"); !asRefusal(err, &rf) || rf.Code != "enrol" {
		t.Fatalf("login = %v", err)
	}
	e, err := c.BeginTOTP(ctx, "203.0.113.9", "new@example.test", "right")
	if err != nil || !strings.HasPrefix(e.URI, "otpauth://") || e.Step == "" {
		t.Fatalf("begin = %+v %v", e, err)
	}
	if _, err := c.FinishTOTP(ctx, "203.0.113.9", e.Step, "000000"); !asRefusal(err, &rf) || rf.Code != "code" {
		t.Errorf("wrong first code = %v", err)
	}
	tok, err := c.FinishTOTP(ctx, "203.0.113.9", e.Step, "123456")
	if err != nil || tok.Token == "" || len(tok.Codes) != 2 {
		t.Fatalf("finish = %+v %v", tok, err)
	}
	// An administrator who has one has nothing to set up.
	if _, err := c.BeginTOTP(ctx, "203.0.113.9", "new@example.test", "right"); !asRefusal(err, &rf) || rf.Code != "not-enrolling" {
		t.Errorf("begin again = %v", err)
	}
}

func TestACoreThatDoesNotAnswerIsUnreachableNotARefusal(t *testing.T) {
	c := NewCore(t.TempDir()+"/none.sock", -1)
	_, _, err := c.Login(context.Background(), "203.0.113.9", "a", "b")
	if !errorsIs(err, ErrUnreachable) {
		t.Errorf("no socket = %v", err)
	}
	var rf *Refusal
	if asRefusal(err, &rf) {
		t.Errorf("an unreachable core is no refusal: %v", err)
	}
}

// A known route with another method is 405 in plain text, an unknown path 404 with its code, whatever the body.
func TestTheFakeCoreAnswersTheWrongMethodAndTheWrongPathAsTheCoreDoes(t *testing.T) {
	_, c := newFakeCore(t)
	var rf *Refusal
	err := c.do(context.Background(), "203.0.113.9", "", http.MethodGet, "/auth/login", nil, nil)
	if !asRefusal(err, &rf) || rf.Status != 405 || rf.Code != "" {
		t.Errorf("GET /auth/login = %v", err)
	}
	err = c.do(context.Background(), "203.0.113.9", "", http.MethodPost, "/nowhere", map[string]string{"a": "b"}, nil)
	if !asRefusal(err, &rf) || rf.Status != 404 || rf.Code != "not-found" {
		t.Errorf("POST /nowhere = %v", err)
	}
}

// /usage speaks as the core's does: the account alone or a page of the domain, a token of the console, and the refusals
// of its query ("request", "not-found").
func TestTheUsageIsReadForOneAccountOrAPage(t *testing.T) {
	f, c := newFakeCore(t)
	f.Admins["root@example.test"] = "right"
	f.Usage = map[string][]map[string]any{"d1": {
		{"account": "a1", "used": 5, "limit": 0, "source": "server"},
		{"account": "a2", "used": 7, "limit": 100, "source": "account"},
	}}
	ctx := context.Background()
	_, tok, _ := c.Login(ctx, "203.0.113.9", "root@example.test", "right")
	u, err := c.Usage(ctx, "203.0.113.9", tok.Token, "d1", "", "", 0)
	if err != nil || len(u.Accounts) != 2 || u.Accounts[1].Source != "account" || u.Accounts[1].Used != 7 || u.Server != 1_000_000_000 || u.Next != nil {
		t.Errorf("page = %+v %v", u, err)
	}
	if u, err = c.Usage(ctx, "203.0.113.9", tok.Token, "d1", "a2", "ignored", 9); err != nil || len(u.Accounts) != 1 || u.Accounts[0].Account != "a2" {
		t.Errorf("account = %+v %v", u, err)
	}
	var rf *Refusal
	if _, err = c.Usage(ctx, "203.0.113.9", tok.Token, "d1", "zz", "", 0); !asRefusal(err, &rf) || rf.Code != "not-found" {
		t.Errorf("unknown account = %v", err)
	}
	if _, err = c.Usage(ctx, "203.0.113.9", tok.Token, "d1", "", "", 501); !asRefusal(err, &rf) || rf.Code != "request" {
		t.Errorf("limit 501 = %v", err)
	}
	if _, err = c.Usage(ctx, "203.0.113.9", "no-token", "d1", "", "", 0); !asRefusal(err, &rf) || rf.Code != "token" {
		t.Errorf("without a token = %v", err)
	}
}

// A page of /usage is cut as the core cuts it: after the account given, at most limit lines, and the next after.
func TestTheUsageIsCutAsTheCoreCutsIt(t *testing.T) {
	f, c := newFakeCore(t)
	f.Admins["root@example.test"] = "right"
	f.Usage = map[string][]map[string]any{"d1": {
		{"account": "a1", "used": 1, "limit": 0, "source": "server"},
		{"account": "a2", "used": 2, "limit": 0, "source": "server"},
		{"account": "a3", "used": 3, "limit": 0, "source": "server"},
	}}
	ctx := context.Background()
	_, tok, _ := c.Login(ctx, "203.0.113.9", "root@example.test", "right")
	u, err := c.Usage(ctx, "203.0.113.9", tok.Token, "d1", "", "", 2)
	if err != nil || len(u.Accounts) != 2 || u.Next == nil || *u.Next != "a2" {
		t.Fatalf("first page = %+v %v", u, err)
	}
	u, err = c.Usage(ctx, "203.0.113.9", tok.Token, "d1", "", *u.Next, 2)
	if err != nil || len(u.Accounts) != 1 || u.Accounts[0].Account != "a3" || u.Next != nil {
		t.Errorf("last page = %+v %v", u, err)
	}
}
