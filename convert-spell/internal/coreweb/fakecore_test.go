// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeCore plays the socket of the core as its contract says (W1: exchange, account's API, JMAP by Bearer): the
// browser's address is asked on every path, a refusal has its type, a token has its end.
type fakeCore struct {
	Socket string

	mu     sync.Mutex
	Seen   []seen
	Tokens map[string]bool // the tokens given and not ended

	// The account of tok-a.
	Factor   bool // its second factor is set
	Fresh    bool // its token is under a recent proof
	Apps     []string
	Codes    int
	Password string // "" is "right"

	// JMAP, for the token tok-a: the folders of the account, its quota, its identities, and how many times each
	// method was called.
	Mailboxes   []map[string]any
	Quota       []map[string]any
	Identities  []map[string]any
	Called      map[string]int
	Emails      []map[string]any  // the Emails of the account, by the properties of RFC 8621
	MaxGet      int               // maxObjectsInGet of the session; 0 is the core's 500
	MaxCalls    int               // maxCallsInRequest of the session; 0 is the core's 64: a longer request is refused whole
	Blobs       map[string]string // the blobs of the account, by identifier
	Downloads   []string          // what was asked of the download address
	Events      string            // what the event source says when nothing changed, then closes
	StateID     string            // the state of the account as the event source numbers it; "" is the first
	SourcesFull bool              // the event source answers 429
	Sources     []string          // the queries of the event sources opened, with their Last-Event-ID
	// Shared are the accounts that share with the account of tok-a, by identifier, as the session lists them (RFC 9670,
	// 1.4): the core answers for them the methods it declares for a shared account, and accountNotFound to the rest.
	Shared map[string]*fakeShare
	// Methods answer the other calls: the arguments in, the answer out.
	Methods map[string]func(args map[string]any) any
}

// fakeShare is an account that shares folders with the account of tok-a.
type fakeShare struct {
	Name      string // its address, as the GAL gives it
	Mailboxes []map[string]any
	Emails    []map[string]any
	Blobs     map[string]string
}

// sharedMethods are the methods the core declares for a shared account (README « Les comptes partagés »).
var sharedMethods = map[string]bool{"Mailbox/get": true, "Mailbox/set": true, "Email/get": true, "Email/query": true, "Thread/get": true, "Identity/get": true}

type seen struct {
	Method, Path, IP, Auth string
	Body                   map[string]any
}

const fakeEnd = "2030-01-02T03:04:05Z"

func newFakeCore(t *testing.T) *fakeCore {
	t.Helper()
	dir, err := os.MkdirTemp("", "cw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	f := &fakeCore{Socket: filepath.Join(dir, "web.sock"), Tokens: map[string]bool{}}
	l, err := net.Listen("unix", f.Socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: f, ReadHeaderTimeout: 5 * time.Second}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return f
}

func refuse(w http.ResponseWriter, status int, kind string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": kind})
}

func (f *fakeCore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if r.Body != nil {
		json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body)
	}
	ip := r.Header.Get("X-Real-IP")
	f.mu.Lock()
	f.Seen = append(f.Seen, seen{r.Method, r.URL.Path, ip, r.Header.Get("Authorization"), body})
	f.mu.Unlock()
	if ip == "" {
		http.Error(w, "the webmail gives the client's address in X-Real-IP", http.StatusBadRequest)
		return
	}
	str := func(k string) string { s, _ := body[k].(string); return s }
	reply := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	if r.URL.Path == "/jmap/eventsource" {
		f.eventSource(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/jmap/download/") {
		f.download(w, r)
		return
	}
	switch r.URL.Path {
	case "/auth/login":
		switch str("address") {
		case "a@example.org":
			if str("password") != "right" {
				refuse(w, http.StatusForbidden, "invalid")
				return
			}
			f.give(reply, "tok-a")
		case "coded@example.org":
			reply(map[string]string{"step": "step-1"})
		case "enrol@example.org":
			refuse(w, http.StatusForbidden, "enrol")
		case "locked@example.org", "closed@example.org":
			refuse(w, http.StatusForbidden, "invalid")
		case "down@example.org":
			w.Header().Set("Retry-After", "30")
			refuse(w, http.StatusServiceUnavailable, "unavailable")
		}
	case "/auth/code":
		switch {
		case str("step") != "step-1":
			refuse(w, http.StatusForbidden, "step")
		case str("code") == "000000":
			refuse(w, http.StatusForbidden, "code")
		case str("code") == "999999":
			refuse(w, http.StatusTooManyRequests, "blocked")
		default:
			f.give(reply, "tok-coded")
		}
	case "/auth/logout":
		tok := r.Header.Get("Authorization")
		if len(tok) < 8 {
			refuse(w, http.StatusUnauthorized, "token")
			return
		}
		f.mu.Lock()
		delete(f.Tokens, tok[7:])
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	case "/account", "/account/password", "/account/totp/begin", "/account/totp/finish", "/account/totp/remove",
		"/account/recovery-codes", "/account/app-passwords":
		f.account(w, r, body, reply)
	case "/jmap/session":
		f.session(w, r, reply)
	case "/jmap/api":
		f.api(w, r, body, reply)
	default:
		http.NotFound(w, r)
	}
}

// session plays the session of tok-a: the core builds its URLs on its public address, which the front ignores.
func (f *fakeCore) session(w http.ResponseWriter, r *http.Request, reply func(any)) {
	if r.Header.Get("Authorization") != "Bearer tok-a" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	accounts := map[string]any{"A1": map[string]any{"name": "a@example.org", "isPersonal": true, "isReadOnly": false,
		"accountCapabilities": map[string]any{capMail: map[string]any{}, capQuota: map[string]any{}}}}
	f.mu.Lock()
	for id, sh := range f.Shared {
		// The session lists the accounts that share a folder the token is subscribed to.
		if !slices.ContainsFunc(sh.Mailboxes, func(b map[string]any) bool { return b["isSubscribed"] == true }) {
			continue
		}
		accounts[id] = map[string]any{"name": sh.Name, "isPersonal": false, "isReadOnly": false,
			"accountCapabilities": map[string]any{capMail: map[string]any{}}}
	}
	f.mu.Unlock()
	reply(map[string]any{
		"username":        "a@example.org",
		"accounts":        accounts,
		"primaryAccounts": map[string]string{capMail: "A1", capQuota: "A1"},
		"capabilities":    map[string]any{capCore: map[string]any{"maxObjectsInGet": f.maxGet(), "maxCallsInRequest": f.maxCalls()}, capMail: map[string]any{}, capQuota: map[string]any{}, capPrincipals: map[string]any{}},
		"apiUrl":          "https://mail.public.example/jmap/api",
		"downloadUrl":     "https://mail.public.example/jmap/download/{accountId}/{blobId}/{name}?type={type}",
		"eventSourceUrl":  "https://mail.public.example/jmap/eventsource?types={types}&closeafter={closeafter}&ping={ping}",
	})
}

// api plays the API for tok-a: each method call is answered by its own, in order.
func (f *fakeCore) api(w http.ResponseWriter, r *http.Request, body map[string]any, reply func(any)) {
	if r.Header.Get("Authorization") != "Bearer tok-a" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Called == nil {
		f.Called = map[string]int{}
	}
	var out []any
	if calls, _ := body["methodCalls"].([]any); len(calls) > f.maxCalls() {
		// The core refuses the whole request (urn:ietf:params:jmap:error:limit, RFC 8620, 3.6.1).
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]any{"type": "urn:ietf:params:jmap:error:limit", "limit": "maxCallsInRequest"})
		return
	}
	results := map[string]any{} // the answers so far by call identifier, for the back references (RFC 8620, 3.7)
	calls, _ := body["methodCalls"].([]any)
	for _, c := range calls {
		call := c.([]any)
		name, args, id := call[0].(string), call[1].(map[string]any), call[2].(string)
		args = resolveRefs(args, results)
		f.Called[name]++
		// An account that is not the token's own is a shared one, or is not found; a method a shared account does not
		// declare is not found there either.
		acct, _ := args["accountId"].(string)
		var share *fakeShare
		if acct != "" && acct != "A1" {
			share = f.Shared[acct]
			if share == nil || !sharedMethods[name] {
				out = append(out, []any{"error", map[string]string{"type": "accountNotFound"}, id})
				results[id] = map[string]any{}
				continue
			}
		}
		restore := func() {}
		if share != nil {
			// The account's mail is the shared one's for this call.
			ownBoxes, ownEmails, ownBlobs := f.Mailboxes, f.Emails, f.Blobs
			f.Mailboxes, f.Emails, f.Blobs = share.Mailboxes, share.Emails, share.Blobs
			restore = func() { f.Mailboxes, f.Emails, f.Blobs = ownBoxes, ownEmails, ownBlobs }
		}
		// What the core refuses, as the core refuses it: a property it does not know, more ids than maxObjectsInGet.
		if typ, text := f.refuses(name, args); typ != "" {
			restore()
			out = append(out, []any{"error", map[string]string{"type": typ, "description": text}, id})
			results[id] = map[string]any{}
			continue
		}
		var res any
		switch name {
		case "Mailbox/get":
			res = map[string]any{"accountId": args["accountId"], "state": "s", "list": f.Mailboxes, "notFound": []string{}}
		case "Principal/get":
			// The directory: the token's own principal with its account, and the owners that share with it (subscribed
			// to or not), each with its account.
			list := []map[string]any{{"id": "P-A", "name": "Alice A", "email": "a@example.org", "accounts": map[string]any{"A1": map[string]any{}}}}
			for id, sh := range f.Shared {
				list = append(list, map[string]any{"id": "P-" + id, "name": sh.Name, "email": sh.Name, "accounts": map[string]any{id: map[string]any{}}})
			}
			res = map[string]any{"accountId": args["accountId"], "state": "s", "list": list, "notFound": []string{}}
		case "Mailbox/set":
			updated, notUpdated := map[string]any{}, map[string]any{}
			ups, _ := args["update"].(map[string]any)
			for id, patch := range ups {
				i := slices.IndexFunc(f.Mailboxes, func(b map[string]any) bool { return b["id"] == id })
				if i < 0 {
					notUpdated[id] = map[string]string{"type": "notFound"}
					continue
				}
				for k, v := range patch.(map[string]any) {
					f.Mailboxes[i][k] = v
				}
				updated[id] = nil
			}
			res = map[string]any{"accountId": args["accountId"], "oldState": "s", "newState": "s2", "updated": updated, "notUpdated": notUpdated}
		case "Quota/get":
			res = map[string]any{"accountId": args["accountId"], "state": "s", "list": f.Quota, "notFound": []string{}}
		case "Identity/get":
			res = map[string]any{"accountId": args["accountId"], "state": "s", "list": f.Identities, "notFound": []string{}}
		default:
			if m := f.Methods[name]; m != nil {
				f.mu.Unlock()
				res = m(args)
				f.mu.Lock()
			} else if r, ok := f.mailMethod(name, args); ok {
				res = r
			} else {
				restore()
				out = append(out, []any{"error", map[string]string{"type": "unknownMethod"}, id})
				continue
			}
		}
		restore()
		b, _ := json.Marshal(res)
		var plain any
		_ = json.Unmarshal(b, &plain)
		results[id] = plain
		out = append(out, []any{name, res, id})
	}
	reply(map[string]any{"methodResponses": out, "sessionState": "s"})
}

// account plays the account's API for the token tok-a (and the enrolment of enrol@example.org, without a token).
func (f *fakeCore) account(w http.ResponseWriter, r *http.Request, body map[string]any, reply func(any)) {
	str := func(k string) string { s, _ := body[k].(string); return s }
	f.mu.Lock()
	defer f.mu.Unlock()
	auth := r.Header.Get("Authorization")
	if r.URL.Path == "/account/totp/begin" && auth == "" {
		// The core reads the password first (a wrong one is invalid, whoever the account is), then asks whether the
		// account has a set-up to do before its first session.
		switch {
		case str("password") != "right":
			refuse(w, http.StatusForbidden, "invalid")
			return
		case str("address") != "enrol@example.org":
			refuse(w, http.StatusForbidden, "not-enrolling")
			return
		}
		reply(map[string]string{"uri": "otpauth://totp/x:enrol?secret=ENROLSECRET&issuer=x", "step": "enrol-step"})
		return
	}
	if r.URL.Path == "/account/totp/begin" && f.Factor && auth != "" {
		refuse(w, http.StatusConflict, "factor")
		return
	}
	if r.URL.Path == "/account/totp/remove" && !f.Factor && auth != "" {
		refuse(w, http.StatusConflict, "no-factor")
		return
	}
	if r.URL.Path == "/account/totp/finish" && auth == "" && str("step") != "enrol-step" {
		refuse(w, http.StatusForbidden, "step")
		return
	}
	if auth != "Bearer tok-a" && !(r.URL.Path == "/account/totp/finish" && auth == "") {
		refuse(w, http.StatusUnauthorized, "token")
		return
	}
	proof := func() bool {
		if !f.Fresh {
			refuse(w, http.StatusForbidden, "reauth")
		}
		return f.Fresh
	}
	switch r.URL.Path {
	case "/account":
		reply(map[string]any{
			"password":       map[string]any{"minLength": 15, "maxBytes": 1024, "denylist": true},
			"secondFactor":   map[string]any{"required": false, "enabled": f.Factor, "recoveryCodes": f.Codes},
			"appPasswords":   true,
			"trustedDevices": false,
		})
	case "/account/password":
		// The core judges the new password first, against its rules, before it reads the current one and the code.
		switch {
		case len(str("new")) < 15:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			json.NewEncoder(w).Encode(map[string]any{"error": "weak", "rule": "short", "n": 15})
		case str("current") != "right" && str("current") != f.Password:
			refuse(w, http.StatusForbidden, "invalid")
		case f.Factor && str("code") != "123456":
			refuse(w, http.StatusForbidden, "code")
		default:
			f.Password = str("new")
			f.Tokens["tok-a2"] = true
			reply(map[string]string{"token": "tok-a2", "expires": fakeEnd})
		}
	case "/account/totp/begin":
		if f.Factor {
			refuse(w, http.StatusConflict, "factor")
			return
		}
		reply(map[string]string{"uri": "otpauth://totp/x:a?secret=JBSWY3DP&issuer=x", "step": "step-enrol"})
	case "/account/totp/finish":
		if str("code") != "123456" {
			refuse(w, http.StatusForbidden, "code")
			return
		}
		f.Factor, f.Codes = true, 10
		reply(map[string]any{"token": "tok-a3", "expires": fakeEnd, "codes": []string{"aaaa1111", "bbbb2222"}})
	case "/account/totp/remove":
		if proof() {
			f.Factor, f.Codes = false, 0
			w.WriteHeader(http.StatusNoContent)
		}
	case "/account/recovery-codes":
		if proof() {
			f.Codes = 10
			reply(map[string]any{"codes": []string{"cccc3333", "dddd4444"}})
		}
	case "/account/app-passwords":
		switch r.Method {
		case http.MethodGet:
			out := []map[string]string{}
			for _, n := range f.Apps {
				out = append(out, map[string]string{"name": n, "created": fakeEnd})
			}
			reply(map[string]any{"appPasswords": out})
		case http.MethodPost:
			if !proof() {
				return
			}
			for _, n := range f.Apps {
				if n == str("name") {
					refuse(w, http.StatusConflict, "taken")
					return
				}
			}
			f.Apps = append(f.Apps, str("name"))
			reply(map[string]string{"password": "app-secret"})
		case http.MethodDelete:
			f.Apps = slices.DeleteFunc(f.Apps, func(n string) bool { return n == str("name") })
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

func (f *fakeCore) give(reply func(any), token string) {
	f.mu.Lock()
	f.Tokens[token] = true
	f.mu.Unlock()
	reply(map[string]string{"token": token, "expires": fakeEnd})
}
