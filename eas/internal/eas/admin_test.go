// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeRights struct {
	allow                                                    bool
	only                                                     string // when set, the only right allowed
	err                                                      error
	admin                                                    string // what AdminAccount returns (default admin@x.test)
	adminErr                                                 error  // error from AdminAccount, e.g. an expired token
	gotToken, gotGrantee, gotTargetType, gotTarget, gotRight string
}

// The fake's ids are "id:" and the name, so a test sees which of the two reached CheckRight.
func (f *fakeRights) AdminAccount(_ context.Context, _ string) (Admin, error) {
	if f.adminErr != nil {
		return Admin{}, f.adminErr
	}
	name := "admin@x.test"
	if f.admin != "" {
		name = f.admin
	}
	return Admin{Name: name, ID: "id:" + name}, nil
}

func (f *fakeRights) CheckRight(_ context.Context, token, granteeID, targetType, target, right string) (bool, error) {
	f.gotToken, f.gotGrantee, f.gotTargetType, f.gotTarget, f.gotRight = token, granteeID, targetType, target, right
	if f.only != "" {
		return right == f.only, f.err
	}
	return f.allow, f.err
}

func reasonOf(w *httptest.ResponseRecorder) string {
	var r struct {
		Raison string `json:"raison"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &r)
	return r.Raison
}

// rightOf is the right a refusal names.
func rightOf(w *httptest.ResponseRecorder) string {
	var r struct {
		Droit string `json:"droit"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &r)
	return r.Droit
}

func adminServer(t *testing.T, r Rights) *Server {
	t.Helper()
	store, err := NewStateStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(NewMemory(), store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if r != nil {
		s.SetRights(r)
	}
	return s
}

func adminReq(method, account, body string) *http.Request {
	var b io.Reader
	if body != "" {
		b = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, AdminPath+"?compte="+account, b)
	req.Header.Set("X-Admin-Token", "admintok")
	req.Header.Set("X-Admin-Account", "admin@x.test")
	return req
}

func TestAdminInterfaceOffWithoutRights(t *testing.T) {
	s := adminServer(t, nil) // no SetRights
	w := httptest.NewRecorder()
	s.ServeAdmin(w, adminReq("GET", "u@x.test", ""))
	if w.Code != http.StatusNotFound {
		t.Errorf("interface off must be 404, got %d", w.Code)
	}
}

func TestAdminNeedsTokenAndAccount(t *testing.T) {
	s := adminServer(t, &fakeRights{allow: true})
	w := httptest.NewRecorder()
	noToken := httptest.NewRequest("GET", AdminPath+"?compte=u@x.test", nil)
	s.ServeAdmin(w, noToken)
	if w.Code != http.StatusBadRequest {
		t.Errorf("no token: want 400, got %d", w.Code)
	}
	w = httptest.NewRecorder()
	noAccount := httptest.NewRequest("GET", AdminPath, nil)
	noAccount.Header.Set("X-Admin-Token", "t")
	noAccount.Header.Set("X-Admin-Account", "admin@x.test")
	s.ServeAdmin(w, noAccount)
	if w.Code != http.StatusBadRequest {
		t.Errorf("no account: want 400, got %d", w.Code)
	}
}

// The grantee is read from the token, so X-Admin-Account is optional. Without it, the token decides.
func TestAdminWithoutXAdminAccountUsesToken(t *testing.T) {
	fr := &fakeRights{allow: true, admin: "boss@x.test"}
	s := adminServer(t, fr)
	req := httptest.NewRequest("GET", AdminPath+"?compte=u@x.test", nil)
	req.Header.Set("X-Admin-Token", "admintok") // no X-Admin-Account
	w := httptest.NewRecorder()
	s.ServeAdmin(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	if fr.gotGrantee != "id:boss@x.test" {
		t.Errorf("grantee must be the token's administrator, by id, got %q", fr.gotGrantee)
	}
}

// A stated X-Admin-Account that disagrees with the token's administrator is refused, and logged.
func TestAdminMismatchedXAdminAccountRefused(t *testing.T) {
	s := adminServer(t, &fakeRights{allow: true, admin: "alice@x.test"})
	req := httptest.NewRequest("GET", AdminPath+"?compte=u@x.test", nil)
	req.Header.Set("X-Admin-Token", "tokenOfAlice")
	req.Header.Set("X-Admin-Account", "bob@x.test") // token says alice, header says bob
	w := httptest.NewRecorder()
	s.ServeAdmin(w, req)
	if w.Code != http.StatusForbidden || reasonOf(w) != "incoherent" {
		t.Errorf("token/header mismatch: want 403 incoherent, got %d %q", w.Code, reasonOf(w))
	}
}

// An expired or invalid token cannot be resolved to an administrator: fail closed.
func TestAdminExpiredTokenFailsClosed(t *testing.T) {
	s := adminServer(t, &fakeRights{adminErr: errors.New("expired")})
	w := httptest.NewRecorder()
	s.ServeAdmin(w, adminReq("GET", "u@x.test", ""))
	if w.Code != http.StatusBadGateway {
		t.Errorf("expired token: want 502, got %d", w.Code)
	}
}

// A valid but non-admin token resolves to its account, which lacks the right: 403 droit.
func TestAdminNonAdminTokenDenied(t *testing.T) {
	s := adminServer(t, &fakeRights{admin: "user@x.test", allow: false})
	req := httptest.NewRequest("GET", AdminPath+"?compte=u@x.test", nil)
	req.Header.Set("X-Admin-Token", "tokenOfUser")
	w := httptest.NewRecorder()
	s.ServeAdmin(w, req)
	if w.Code != http.StatusForbidden || reasonOf(w) != "droit" {
		t.Errorf("non-admin token: want 403 droit, got %d %q", w.Code, reasonOf(w))
	}
}

// TestCheckRightSendsGranteeByID drives the real adminSOAP against a double that answers as Zimbra's
// CheckRightRequest does for a delegated administrator: without a grantee, "missing required element:
// grantee" (HTTP 500); with a grantee that is not the token's account given by id, PERM_DENIED, since
// Zimbra then also asks for checkRightUsr on the grantee, whatever the right. Named by its id, the
// administrator gets the answer on the right itself.
func TestCheckRightSendsGranteeByID(t *testing.T) {
	const tokenID = "4f2c-delegate"
	var sawGrantee bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env struct {
			Body struct {
				Req struct {
					Grantee map[string]any `json:"grantee"`
					Right   map[string]any `json:"right"`
				} `json:"CheckRightRequest"`
			} `json:"Body"`
		}
		_ = json.NewDecoder(r.Body).Decode(&env)
		g := env.Body.Req.Grantee
		if g == nil || g["_content"] == nil || g["_content"] == "" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"Body":{"Fault":{"Reason":{"Text":"invalid request: missing required element: grantee"}}}}`)
			return
		}
		sawGrantee = true
		if g["type"] != "usr" || g["by"] != "id" || g["_content"] != tokenID {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"Body":{"Fault":{"Reason":{"Text":"permission denied: need right: checkRightUsr"},"Detail":{"Error":{"Code":"service.PERM_DENIED"}}}}}`)
			return
		}
		if right := env.Body.Req.Right["_content"]; right != rightAccountDevices {
			t.Errorf("right sent: %v", right)
		}
		_, _ = io.WriteString(w, `{"Body":{"CheckRightResponse":{"allow":true}}}`)
	}))
	defer srv.Close()

	rights := NewAdminRights(srv.URL, srv.Client())
	allow, err := rights.CheckRight(context.Background(), "tok", tokenID, "account", "u@x.test", rightAccountDevices)
	if err != nil {
		t.Fatalf("CheckRight with the grantee by id must pass the double, got error: %v", err)
	}
	if !allow {
		t.Error("named by its id, the administrator must get allow=true")
	}
	if !sawGrantee {
		t.Error("the double never saw a grantee — the request still omits it")
	}
	if allow, _ := rights.CheckRight(context.Background(), "tok", "deleg@x.test", "account", "u@x.test", rightAccountDevices); allow {
		t.Error("the double must refuse a grantee that is not the token's id")
	}
}

// TestCheckRightPermDeniedIsNotAllowed drives the real adminSOAP against a double that answers a
// CheckRightRequest with Zimbra's PERM_DENIED fault, as it does when the delegated administrator may
// not touch the target. That is a clean "not allowed" (allow=false, no error), which ServeAdmin turns
// into 403 droit rather than a 502 server fault. Any other fault is still raised (fail closed).
func TestCheckRightPermDeniedIsNotAllowed(t *testing.T) {
	code := "service.PERM_DENIED"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"Body":{"Fault":{"Reason":{"Text":"permission denied"},"Detail":{"Error":{"Code":"`+code+`"}}}}}`)
	}))
	defer srv.Close()

	rights := NewAdminRights(srv.URL, srv.Client())
	allow, err := rights.CheckRight(context.Background(), "tok", "deleg@x.test", "account", "u@x.test", rightAccountDevices)
	if err != nil {
		t.Fatalf("PERM_DENIED must be a clean not-allowed, got error: %v", err)
	}
	if allow {
		t.Error("PERM_DENIED must give allow=false")
	}
	code = "service.AUTH_EXPIRED" // any other fault stays an error
	if _, err := rights.CheckRight(context.Background(), "tok", "deleg@x.test", "account", "u@x.test", rightAccountDevices); err == nil {
		t.Error("a non-PERM_DENIED fault must stay an error")
	}
}

// TestAdminAccountFromToken drives the real adminSOAP against a GetInfo double: a valid token resolves
// to its account's name and id, a fault (bad or expired token) or an answer without the id is an error.
func TestAdminAccountFromToken(t *testing.T) {
	var fault, noID bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if noID {
			_, _ = io.WriteString(w, `{"Body":{"GetInfoResponse":{"name":"Admin@X.test"}}}`)
			return
		}
		if fault {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"Body":{"Fault":{"Reason":{"Text":"auth credentials have expired"}}}}`)
			return
		}
		_, _ = io.WriteString(w, `{"Body":{"GetInfoResponse":{"id":"4f2c-admin","name":"Admin@X.test"}}}`)
	}))
	defer srv.Close()
	rights := NewAdminRights(srv.URL, srv.Client())

	who, err := rights.AdminAccount(context.Background(), "tok")
	if err != nil {
		t.Fatalf("AdminAccount: %v", err)
	}
	if who.Name != "admin@x.test" || who.ID != "4f2c-admin" { // the name lower-cased, the id as given
		t.Errorf("admin account: got %+v", who)
	}
	fault = true
	if _, err := rights.AdminAccount(context.Background(), "expired"); err == nil {
		t.Error("an expired token must be an error, not an empty account")
	}
	fault, noID = false, true
	if _, err := rights.AdminAccount(context.Background(), "tok"); err == nil {
		t.Error("an answer without the id must be an error: CheckRight could not name the administrator")
	}
}

func TestJSONText(t *testing.T) {
	for in, want := range map[string]string{
		`"admin@x.test"`:               "admin@x.test", // bare string
		`{"_content":"admin@x.test"}`:  "admin@x.test", // element with text
		`{"_content":"a@b","id":"77"}`: "a@b",
	} {
		if got := jsonText([]byte(in)); got != want {
			t.Errorf("jsonText(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestAdminForbiddenWhenRightDenied(t *testing.T) {
	s := adminServer(t, &fakeRights{allow: false})
	w := httptest.NewRecorder()
	s.ServeAdmin(w, adminReq("GET", "u@x.test", ""))
	if w.Code != http.StatusForbidden || reasonOf(w) != "droit" || rightOf(w) != rightAccountDevices {
		t.Errorf("right denied must be 403 droit naming the right, got %d %s", w.Code, w.Body)
	}
}

func TestAdminCheckRightError(t *testing.T) {
	s := adminServer(t, &fakeRights{err: errors.New("boom")})
	w := httptest.NewRecorder()
	s.ServeAdmin(w, adminReq("GET", "u@x.test", ""))
	if w.Code != http.StatusBadGateway {
		t.Errorf("CheckRight error must be 502, got %d", w.Code)
	}
}

func TestAdminListDevices(t *testing.T) {
	fr := &fakeRights{allow: true}
	s := adminServer(t, fr)
	_ = s.store.Record("u@x.test", "devA", "iPhone")
	w := httptest.NewRecorder()
	s.ServeAdmin(w, adminReq("GET", "u@x.test", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	if fr.gotRight != rightAccountDevices || fr.gotTargetType != "account" || fr.gotTarget != "u@x.test" ||
		fr.gotToken != "admintok" || fr.gotGrantee != "id:admin@x.test" {
		t.Errorf("CheckRight was called with the wrong arguments: %+v", fr)
	}
	var rep struct {
		Appareils        []map[string]any `json:"appareils"`
		EffacementPermis bool             `json:"effacement_permis"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	if len(rep.Appareils) != 1 || rep.Appareils[0]["appareil"] != "devA" || rep.Appareils[0]["type"] != "iPhone" {
		t.Errorf("devices listed wrong: %v", rep.Appareils)
	}
	if rep.EffacementPermis {
		t.Error("effacement_permis must be false when the domain has not opted in")
	}
}

func TestAdminWipeRequiresDomainOptIn(t *testing.T) {
	s := adminServer(t, &fakeRights{allow: true})
	_ = s.store.Record("u@x.test", "devA", "iPhone")
	w := httptest.NewRecorder()
	s.ServeAdmin(w, adminReq("POST", "u@x.test", `{"appareil":"devA","type":"complet"}`))
	if w.Code != http.StatusForbidden || reasonOf(w) != "domaine" {
		t.Fatalf("domain not opted in: want 403 domaine, got %d %q", w.Code, reasonOf(w))
	}
	_ = s.store.SetDomainSetting("x.test", DomainSetting{AllowWipe: true})
	w = httptest.NewRecorder()
	s.ServeAdmin(w, adminReq("POST", "u@x.test", `{"appareil":"devA","type":"complet"}`))
	if w.Code != http.StatusNoContent {
		t.Fatalf("domain opted in: want 204, got %d", w.Code)
	}
	if k, _ := s.store.WipePending("u@x.test", "devA"); k != WipeFull {
		t.Errorf("wipe not queued, got %q", k)
	}
}

func TestAdminWipeAccountOnlyRefused(t *testing.T) {
	s := adminServer(t, &fakeRights{allow: true})
	_ = s.store.Record("u@x.test", "devA", "iPhone")
	_ = s.store.SetDomainSetting("x.test", DomainSetting{AllowWipe: true})
	w := httptest.NewRecorder()
	s.ServeAdmin(w, adminReq("POST", "u@x.test", `{"appareil":"devA","type":"compte"}`))
	if w.Code != http.StatusConflict || reasonOf(w) != "protocole" {
		t.Fatalf("account-only must be 409 protocole, got %d %q", w.Code, reasonOf(w))
	}
	if k, _ := s.store.WipePending("u@x.test", "devA"); k != "" {
		t.Errorf("account-only must not queue anything, got %q", k)
	}
}

func TestAdminPathDistinctFromActiveSync(t *testing.T) {
	// nginx publishes only the exact eas.Path; the reserved path must not sit under it (nor the
	// reverse), so no prefix location could ever reach it.
	for _, p := range []string{AdminPath, AdminDomainPath, FormerAdminPath, FormerAdminDomainPath} {
		if strings.HasPrefix(p, Path) || strings.HasPrefix(Path, p) {
			t.Errorf("%q and Path %q share a prefix", p, Path)
		}
	}
}

func domainReq(method, domain, body string) *http.Request {
	var b io.Reader
	if body != "" {
		b = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, AdminDomainPath+"?domaine="+domain, b)
	req.Header.Set("X-Admin-Token", "admintok")
	req.Header.Set("X-Admin-Account", "admin@x.test")
	return req
}

func TestServeDomainReadAndSet(t *testing.T) {
	fr := &fakeRights{allow: true}
	s := adminServer(t, fr)
	w := httptest.NewRecorder()
	s.ServeDomain(w, domainReq("GET", "x.test", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("GET: %d", w.Code)
	}
	if fr.gotTargetType != "domain" || fr.gotTarget != "x.test" || fr.gotRight != rightReadDomain {
		t.Errorf("CheckRight args, reading: %+v", fr)
	}
	var got struct {
		AllowWipe bool `json:"allow_wipe"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if got.AllowWipe {
		t.Error("default must be false")
	}
	w = httptest.NewRecorder()
	s.ServeDomain(w, domainReq("POST", "x.test", `{"allow_wipe":true}`))
	if w.Code != http.StatusNoContent {
		t.Fatalf("POST true: %d", w.Code)
	}
	if fr.gotRight != rightModifyDomain {
		t.Errorf("CheckRight args, setting: %+v", fr)
	}
	if set, _ := s.store.DomainSetting("x.test"); !set.AllowWipe {
		t.Error("setting not turned on")
	}
	w = httptest.NewRecorder()
	s.ServeDomain(w, domainReq("POST", "x.test", `{"allow_wipe":false}`)) // false must be accepted
	if w.Code != http.StatusNoContent {
		t.Fatalf("POST false: %d", w.Code)
	}
	if set, _ := s.store.DomainSetting("x.test"); set.AllowWipe {
		t.Error("setting not turned off")
	}
}

func TestServeDomainForbiddenWithoutModifyDomain(t *testing.T) {
	s := adminServer(t, &fakeRights{allow: false})
	w := httptest.NewRecorder()
	s.ServeDomain(w, domainReq("POST", "x.test", `{"allow_wipe":true}`))
	if w.Code != http.StatusForbidden || reasonOf(w) != "droit" || rightOf(w) != rightModifyDomain {
		t.Fatalf("want 403 droit modifyDomain, got %d %s", w.Code, w.Body)
	}
	if set, _ := s.store.DomainSetting("x.test"); set.AllowWipe {
		t.Error("setting changed despite 403")
	}
}

// A domain administrator holds getDomain, not modifyDomain: they read the opt-in, and cannot change it.
func TestServeDomainReadWithGetDomainOnly(t *testing.T) {
	s := adminServer(t, &fakeRights{only: rightReadDomain})
	w := httptest.NewRecorder()
	s.ServeDomain(w, domainReq("GET", "x.test", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("GET with getDomain: %d", w.Code)
	}
	w = httptest.NewRecorder()
	s.ServeDomain(w, domainReq("POST", "x.test", `{"allow_wipe":true}`))
	if w.Code != http.StatusForbidden || rightOf(w) != rightModifyDomain {
		t.Fatalf("POST with getDomain only: want 403 modifyDomain, got %d %s", w.Code, w.Body)
	}
	if set, _ := s.store.DomainSetting("x.test"); set.AllowWipe {
		t.Error("setting changed despite 403")
	}
}

// A method the interface does not serve is refused before any right is checked.
func TestServeDomainOtherMethodBeforeRight(t *testing.T) {
	fr := &fakeRights{allow: true}
	s := adminServer(t, fr)
	w := httptest.NewRecorder()
	s.ServeDomain(w, domainReq("PUT", "x.test", `{"allow_wipe":true}`))
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, POST" {
		t.Fatalf("PUT: want 405, got %d", w.Code)
	}
	if fr.gotRight != "" {
		t.Errorf("CheckRight called for PUT: %+v", fr)
	}
}

// The devices of an account need the right a domain administrator holds, not modifyAccount.
func TestAdminDevicesWithMobileSyncRight(t *testing.T) {
	s := adminServer(t, &fakeRights{only: rightAccountDevices})
	_ = s.store.Record("u@x.test", "devA", "iPhone")
	w := httptest.NewRecorder()
	s.ServeAdmin(w, adminReq("GET", "u@x.test", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("GET with %s: %d", rightAccountDevices, w.Code)
	}
}

func TestServeDomainBadBody(t *testing.T) {
	s := adminServer(t, &fakeRights{allow: true})
	w := httptest.NewRecorder()
	s.ServeDomain(w, domainReq("POST", "x.test", `{}`)) // no allow_wipe
	if w.Code != http.StatusBadRequest || reasonOf(w) != "corps" {
		t.Errorf("want 400 corps, got %d %q", w.Code, reasonOf(w))
	}
}

// TestDomainOptInEnablesWipe, end to end: a wipe is refused until the domain opts in through
// the domain endpoint, then accepted.
func TestDomainOptInEnablesWipe(t *testing.T) {
	s := adminServer(t, &fakeRights{allow: true})
	_ = s.store.Record("u@x.test", "devA", "iPhone")
	w := httptest.NewRecorder()
	s.ServeAdmin(w, adminReq("POST", "u@x.test", `{"appareil":"devA","type":"complet"}`))
	if w.Code != http.StatusForbidden || reasonOf(w) != "domaine" {
		t.Fatalf("before opt-in: want 403 domaine, got %d %q", w.Code, reasonOf(w))
	}
	w = httptest.NewRecorder()
	s.ServeDomain(w, domainReq("POST", "x.test", `{"allow_wipe":true}`))
	if w.Code != http.StatusNoContent {
		t.Fatalf("enabling the domain: %d", w.Code)
	}
	w = httptest.NewRecorder()
	s.ServeAdmin(w, adminReq("POST", "u@x.test", `{"appareil":"devA","type":"complet"}`))
	if w.Code != http.StatusNoContent {
		t.Fatalf("after opt-in: want 204, got %d", w.Code)
	}
}
