// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// rig is a console over the two fake sockets, and a browser with its cookies.
type rig struct {
	t     *testing.T
	core  *fakeCore
	admin *fakeAdmin
	s     *Server
	srv   *httptest.Server
	b     *http.Client
	mu    sync.Mutex
	now   time.Time
	logs  lockedBuffer // what the console logged
}

// lockedBuffer is a log destination that a test reads while the console writes.
type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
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

// clock is the console's time, which a test moves.
func (rg *rig) clock() time.Time {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	return rg.now
}

func (rg *rig) advance(d time.Duration) {
	rg.mu.Lock()
	rg.now = rg.now.Add(d)
	rg.mu.Unlock()
}

func newRig(t *testing.T) *rig {
	t.Helper()
	rg := &rig{t: t, now: time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)}
	var core *Core
	var adm *Admin
	rg.core, core = newFakeCore(t)
	rg.admin, adm = newFakeAdmin(t)
	s, err := New(Config{Core: core, Admin: adm, Prefix: "/admin", Log: slog.New(slog.NewTextHandler(&rg.logs, nil)),
		Now: rg.clock})
	if err != nil {
		t.Fatal(err)
	}
	rg.s = s
	mux := http.NewServeMux()
	mux.Handle("/", s.Handler())
	rg.srv = httptest.NewServer(mux)
	t.Cleanup(rg.srv.Close)
	jar, _ := cookiejar.New(nil)
	rg.b = &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	rg.admin.TokenAccount = rg.core.Account
	rg.core.Admins["root@example.test"] = "right"
	return rg
}

var csrfField = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// get reads a page; post sends a form with the page's token, which it reads first from the page given.
func (rg *rig) get(path string) (*http.Response, string) {
	rg.t.Helper()
	resp, err := rg.b.Get(rg.srv.URL + path)
	if err != nil {
		rg.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func (rg *rig) post(path string, csrf string, form url.Values) (*http.Response, string) {
	rg.t.Helper()
	if form == nil {
		form = url.Values{}
	}
	if csrf != "" {
		form.Set("csrf", csrf)
	}
	resp, err := rg.b.PostForm(rg.srv.URL+path, form)
	if err != nil {
		rg.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

// token reads the token of the page's form.
func tokenOf(t *testing.T, page string) string {
	t.Helper()
	m := csrfField.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no CSRF field in %.300s", page)
	}
	return m[1]
}

// signIn goes through the password: the sign-in page's token, then the password.
func (rg *rig) signIn(account, password string) (*http.Response, string) {
	_, page := rg.get("/admin/connexion")
	return rg.post("/admin/connexion", tokenOf(rg.t, page), url.Values{"compte": {account}, "motdepasse": {password}})
}

// The AGPL asks the console to offer its source: the link is at the foot of the sign-in page and of
// the pages of a signed-in administrator, and leads to the public repository. The commit of the binary
// is shown beside it when it is known, and a commit that is not one stops the console at its start.
func TestTheSourceLinkIsAtTheFootOfEveryKindOfPage(t *testing.T) {
	rg := newRig(t)
	link := `<a href="https://github.com/fluid-ng/modules">Source code</a>`
	if _, page := rg.get("/admin/connexion"); !strings.Contains(page, link) || strings.Contains(page, "<code>") {
		t.Errorf("sign-in page without the source link, or with a commit it does not know")
	}
	if resp, _ := rg.signIn("root@example.test", "right"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("sign-in = %d", resp.StatusCode)
	}
	if _, page := rg.get("/admin/"); !strings.Contains(page, link) {
		t.Errorf("home without the source link")
	}

	const commit = "0123456789abcdef0123456789abcdef01234567"
	_, core := newFakeCore(t)
	_, adm := newFakeAdmin(t)
	known, err := New(Config{Core: core, Admin: adm, Prefix: "/admin", Commit: commit})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	known.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/connexion", nil))
	if body := rec.Body.String(); !strings.Contains(body, link+" <code>0123456789ab</code>") {
		t.Errorf("sign-in page without the commit of the binary: %.300s", body)
	}
	if _, err := New(Config{Commit: "ABCDEF0"}); err == nil {
		t.Errorf("a commit that is not one was accepted")
	}
}

func TestAnAdministratorWithoutASecondFactorSignsInAndSeesTheHome(t *testing.T) {
	rg := newRig(t)
	rg.admin.Answers["services"] = `{"services":[{"unit":"zcsng-core.service","load":"loaded","active":"active","sub":"running","since":null,"restarts":2}]}`
	resp, _ := rg.signIn("root@example.test", "right")
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/" {
		t.Fatalf("sign-in = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp, page := rg.get("/admin/")
	if resp.StatusCode != 200 || !strings.Contains(page, "zcsng-core.service") || !strings.Contains(page, "root@example.test") {
		t.Fatalf("home = %d %.400s", resp.StatusCode, page)
	}
	// The token of the console never reaches the browser: not in a cookie, not in a page.
	for tok := range rg.core.Tokens {
		if strings.Contains(page, tok) {
			t.Errorf("the token is in the page")
		}
		for _, c := range rg.b.Jar.Cookies(mustURL(rg.srv.URL + "/admin/")) {
			if strings.Contains(c.Value, tok) {
				t.Errorf("the token is in the cookie %s", c.Name)
			}
		}
	}
	// Without a session, the home is the sign-in page.
	anon := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := anon.Get(rg.srv.URL + "/admin/")
	if err != nil || r.StatusCode != http.StatusSeeOther || r.Header.Get("Location") != "/admin/connexion" {
		t.Errorf("anonymous home = %v %v", r, err)
	}
}

func mustURL(s string) *url.URL { u, _ := url.Parse(s); return u }

func TestTheSessionChangesItsIdentifierAtSignIn(t *testing.T) {
	rg := newRig(t)
	_, page := rg.get("/admin/connexion")
	before := cookieOf(rg, "c2session")
	rg.post("/admin/connexion", tokenOf(t, page), url.Values{"compte": {"root@example.test"}, "motdepasse": {"right"}})
	after := cookieOf(rg, "c2session")
	if before == "" || after == "" || before == after {
		t.Errorf("session before %q, after %q: it must change at the sign-in", before, after)
	}
	// What the browser held before is nothing now.
	rg.s.mu.Lock()
	_, old := rg.s.sessions[before]
	rg.s.mu.Unlock()
	if old {
		t.Errorf("the former identifier still stands")
	}
}

func cookieOf(rg *rig, name string) string {
	for _, c := range rg.b.Jar.Cookies(mustURL(rg.srv.URL + "/admin/")) {
		if c.Name == name {
			return c.Value
		}
	}
	return ""
}

func TestAFormWithoutTheTokenOfItsSessionIsRefused(t *testing.T) {
	rg := newRig(t)
	rg.get("/admin/connexion")
	for _, csrf := range []string{"", "not-the-token"} {
		resp, _ := rg.post("/admin/connexion", csrf, url.Values{"compte": {"root@example.test"}, "motdepasse": {"right"}})
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("csrf %q = %d", csrf, resp.StatusCode)
		}
	}
	// No cookie at all: nothing to compare with.
	nojar := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := nojar.PostForm(rg.srv.URL+"/admin/connexion", url.Values{"csrf": {"x"}, "compte": {"a"}, "motdepasse": {"b"}})
	if err != nil || resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/connexion" {
		t.Errorf("no cookie = %v %v", resp, err)
	}
	// A refused password gives the page back with the sentence, and no session.
	resp, page := rg.signIn("root@example.test", "wrong")
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(page, "Wrong address, password or code.") {
		t.Errorf("wrong password = %d %.300s", resp.StatusCode, page)
	}
}

func TestTheCodeOfTheSecondFactorIsAskedThenGiven(t *testing.T) {
	rg := newRig(t)
	rg.core.Factor["root@example.test"] = "654321"
	resp, page := rg.signIn("root@example.test", "right")
	if resp.StatusCode != 200 || !strings.Contains(page, "/admin/connexion/code") {
		t.Fatalf("the code is asked: %d %.300s", resp.StatusCode, page)
	}
	tok := tokenOf(t, page)
	resp, page = rg.post("/admin/connexion/code", tok, url.Values{"code": {"000000"}})
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(page, "This code is not right.") {
		t.Errorf("wrong code = %d %.300s", resp.StatusCode, page)
	}
	resp, _ = rg.post("/admin/connexion/code", tok, url.Values{"code": {"654321"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/" {
		t.Errorf("right code = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	// A code with no password before it is a sign-in that ended.
	rg2 := newRig(t)
	_, p := rg2.get("/admin/connexion")
	resp, page = rg2.post("/admin/connexion/code", tokenOf(t, p), url.Values{"code": {"654321"}})
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(page, "This sign-in ended.") {
		t.Errorf("a code with no step = %d %.200s", resp.StatusCode, page)
	}
}

func TestAnAdministratorWhoMustHaveASecondFactorSetsItUpAndSeesItsCodes(t *testing.T) {
	rg := newRig(t)
	rg.core.Admins["new@example.test"], rg.core.MustEnrol["new@example.test"] = "right", true
	resp, page := rg.signIn("new@example.test", "right")
	if resp.StatusCode != 200 || !strings.Contains(page, "otpauth://") || !strings.Contains(page, "/admin/connexion/inscription") {
		t.Fatalf("set-up page = %d %.400s", resp.StatusCode, page)
	}
	// The address is drawn as a QR code by the console itself, inline: no image is asked of anyone, and the address stays
	// in the page for an application that cannot scan.
	if !strings.Contains(page, `<svg class="qr"`) || !strings.Contains(page, `aria-label="QR code to scan with your application"`) {
		t.Errorf("no QR code on the set-up page: %.600s", page)
	}
	if strings.Contains(page, "<img") {
		t.Errorf("the set-up page loads an image")
	}
	tok := tokenOf(t, page)
	resp, page = rg.post("/admin/connexion/inscription", tok, url.Values{"code": {"000000"}})
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(page, "This code is not right.") {
		t.Errorf("wrong first code = %d %.300s", resp.StatusCode, page)
	}
	resp, page = rg.post("/admin/connexion/inscription", tok, url.Values{"code": {"123456"}})
	if resp.StatusCode != 200 || !strings.Contains(page, "aaaa1111") || !strings.Contains(page, "bbbb2222") {
		t.Fatalf("codes = %d %.400s", resp.StatusCode, page)
	}
	// They are shown once: the home does not say them.
	_, page = rg.get("/admin/")
	if strings.Contains(page, "aaaa1111") {
		t.Errorf("the recovery codes are on the home page")
	}
}

func TestSigningOutEndsTheTokenAtTheCore(t *testing.T) {
	rg := newRig(t)
	rg.signIn("root@example.test", "right")
	_, page := rg.get("/admin/")
	resp, _ := rg.post("/admin/deconnexion", tokenOf(t, page), nil)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/connexion" {
		t.Errorf("sign-out = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if len(rg.core.Tokens) != 0 {
		t.Errorf("tokens still held by the core: %v", rg.core.Tokens)
	}
	if resp, _ := rg.get("/admin/"); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("home after sign-out = %d", resp.StatusCode)
	}
}

func TestATokenTheServiceRefusesEndsTheSession(t *testing.T) {
	rg := newRig(t)
	rg.signIn("root@example.test", "right")
	rg.admin.Refuse["services"] = Refusal{Status: 401, Code: "token"}
	resp, _ := rg.get("/admin/")
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/connexion" {
		t.Errorf("home with a dead token = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestTooManyWrongPasswordsAreRefusedForAWhile(t *testing.T) {
	rg := newRig(t)
	var last int
	for i := 0; i < 8; i++ {
		resp, _ := rg.signIn("root@example.test", "wrong")
		last = resp.StatusCode
	}
	if last != http.StatusTooManyRequests {
		t.Errorf("after 8 wrong passwords = %d", last)
	}
}

// --- the proof again ---

// A gesture the service refuses for want of a fresh proof waits in the session, and nowhere else: the proof page is
// empty of it; the new password is not in any page; the proof gives a new token and the gesture is replayed with it.
func TestAGestureWaitsForTheProofAndIsReplayedWithTheNewToken(t *testing.T) {
	rg := newRig(t)
	rg.core.Factor["root@example.test"] = "654321"
	_, page := rg.signIn("root@example.test", "right")
	rg.post("/admin/connexion/code", tokenOf(t, page), url.Values{"code": {"654321"}})
	_, home := rg.get("/admin/")
	tok := tokenOf(t, home)

	const secret = "N3w-Secret-Password-9"
	do := rg.gestureSetPassword(secret)
	rg.admin.Refuse["account-password"] = Refusal{Status: 403, Code: "reauth"}
	resp, _ := rg.post("/admin/x", tok, url.Values{"id": {"a1"}})
	_ = do
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/preuve" {
		t.Fatalf("the gesture = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp, proof := rg.get("/admin/preuve")
	if resp.StatusCode != 200 || strings.Contains(proof, secret) || strings.Contains(proof, "a1") && strings.Contains(proof, "value=\"a1\"") {
		t.Fatalf("proof page = %d (it must not carry the gesture)", resp.StatusCode)
	}
	// A wrong proof keeps the gesture waiting.
	resp, page = rg.post("/admin/preuve", tokenOf(t, proof), url.Values{"motdepasse": {"wrong"}, "code": {"123456"}})
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(page, "Wrong address, password or code.") {
		t.Errorf("wrong proof = %d %.200s", resp.StatusCode, page)
	}
	before := len(rg.admin.Hit)
	delete(rg.admin.Refuse, "account-password")
	oldTokens := map[string]bool{}
	for tk := range rg.core.Tokens {
		oldTokens[tk] = true
	}
	resp, _ = rg.post("/admin/preuve", tokenOf(t, proof), url.Values{"motdepasse": {"right"}, "code": {"123456"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/" {
		t.Fatalf("right proof = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if len(rg.admin.Hit) != before+1 || rg.admin.Hit[len(rg.admin.Hit)-1] != "account-password" {
		t.Fatalf("the gesture was not replayed once: %v", rg.admin.Hit)
	}
	if !strings.Contains(rg.admin.Bodies[len(rg.admin.Bodies)-1], secret) {
		t.Errorf("the replay did not carry the new password")
	}
	// It went with the new token, and the former ended.
	replay := rg.admin.Seen[len(rg.admin.Seen)-1].Header.Get("Authorization")
	if oldTokens[strings.TrimPrefix(replay, "Bearer ")] {
		t.Errorf("the replay used the former token")
	}
	// Nothing waits any more.
	if resp, _ := rg.get("/admin/preuve"); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("the proof page with nothing waiting = %d", resp.StatusCode)
	}
	_, home = rg.get("/admin/")
	if strings.Contains(home, secret) {
		t.Errorf("the new password is in a page")
	}
}

// gestureSetPassword mounts a test gesture that sets the password the way the account page will.
func (rg *rig) gestureSetPassword(password string) func() {
	mux := http.NewServeMux()
	mux.Handle("/", rg.s.Handler())
	mux.HandleFunc("POST /admin/x", rg.s.require(func(w http.ResponseWriter, r *http.Request, se *session) {
		id := r.PostFormValue("id")
		rg.s.gesture(w, r, se, rg.s.prefix+"/", "To do this, give your password and a code again.",
			func(ctx context.Context, who Caller) (string, error) {
				_, err := rg.s.admin.SetPassword(ctx, who, id, password)
				return "Password set.", err
			})
	}))
	rg.srv.Config.Handler = mux
	return func() {}
}

func TestAWeakPasswordAfterTheProofComesBackWithItsRule(t *testing.T) {
	rg := newRig(t)
	rg.signIn("root@example.test", "right")
	rg.core.Factor["root@example.test"] = "123456"
	rg.gestureSetPassword("short")
	_, home := rg.get("/admin/")
	rg.admin.Refuse["account-password"] = Refusal{Status: 403, Code: "reauth"}
	rg.post("/admin/x", tokenOf(t, home), url.Values{"id": {"a1"}})
	_, proof := rg.get("/admin/preuve")
	rg.admin.Refuse["account-password"] = Refusal{Status: 422, Code: "weak", Rule: "short", N: 15}
	resp, _ := rg.post("/admin/preuve", tokenOf(t, proof), url.Values{"motdepasse": {"right"}, "code": {"123456"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/" {
		t.Fatalf("weak after the proof = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	_, page := rg.get("/admin/")
	if !strings.Contains(page, "This password is too short: at least 15 characters.") {
		t.Errorf("the page does not say the rule: %.500s", page)
	}
	if resp, _ := rg.get("/admin/preuve"); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("the gesture still waits after a failure = %d", resp.StatusCode)
	}
}

func TestAGestureThatWaitsTooLongIsGone(t *testing.T) {
	rg := newRig(t)
	rg.signIn("root@example.test", "right")
	rg.gestureSetPassword("longenough-pw-1")
	_, home := rg.get("/admin/")
	rg.admin.Refuse["account-password"] = Refusal{Status: 403, Code: "reauth"}
	rg.post("/admin/x", tokenOf(t, home), url.Values{"id": {"a1"}})
	rg.advance(proofAge + time.Second)
	if resp, _ := rg.get("/admin/preuve"); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("the proof page after %s = %d", proofAge, resp.StatusCode)
	}
	_, page := rg.get("/admin/")
	if !strings.Contains(page, "ended") {
		t.Errorf("the page does not say it ended: %.300s", page)
	}
}

func TestASessionThatIsIdleTooLongEndsAndItsTokenWithIt(t *testing.T) {
	rg := newRig(t)
	rg.signIn("root@example.test", "right")
	rg.advance(idleTimeout + time.Minute)
	if resp, _ := rg.get("/admin/"); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("home after idle = %d", resp.StatusCode)
	}
	deadline := time.Now().Add(3 * time.Second)
	for rg.heldTokens() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := rg.heldTokens(); n != 0 {
		t.Errorf("the token of an ended session stands at the core")
	}
}

func (rg *rig) heldTokens() int {
	rg.core.mu.Lock()
	defer rg.core.mu.Unlock()
	return len(rg.core.Tokens)
}

// --- the livraison's notes: races, the flood, the address ---

// Two requests of one session at once, one of them signing in again (which changes the identifier and the token): under
// -race, nothing reads what the other writes.
func TestRequestsOfOneSessionAtOnceShareNothingUnlocked(t *testing.T) {
	rg := newRig(t)
	rg.signIn("root@example.test", "right")
	var wg sync.WaitGroup
	_, home := rg.get("/admin/")
	tok := tokenOf(t, home)
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); rg.b.Get(rg.srv.URL + "/admin/") }()
		go func() {
			defer wg.Done()
			rg.b.PostForm(rg.srv.URL+"/admin/connexion", url.Values{"csrf": {tok}, "compte": {"root@example.test"}, "motdepasse": {"right"}})
		}()
	}
	wg.Wait()
}

// A double submit of the proof page: one proof, one replay, and the administrator is still signed in.
func TestTheProofSubmittedTwiceAtOnceReplaysTheGestureOnce(t *testing.T) {
	rg := newRig(t)
	rg.core.Factor["root@example.test"] = "654321"
	_, page := rg.signIn("root@example.test", "right")
	rg.post("/admin/connexion/code", tokenOf(t, page), url.Values{"code": {"654321"}})
	rg.gestureSetPassword("longenough-pw-1")
	_, home := rg.get("/admin/")
	tok := tokenOf(t, home)
	rg.admin.Refuse["account-password"] = Refusal{Status: 403, Code: "reauth"}
	rg.post("/admin/x", tok, url.Values{"id": {"a1"}})
	_, proof := rg.get("/admin/preuve")
	ptok := tokenOf(t, proof)
	delete(rg.admin.Refuse, "account-password") // the fake's map is read under its own lock: no request is in flight
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rg.b.PostForm(rg.srv.URL+"/admin/preuve", url.Values{"csrf": {ptok}, "motdepasse": {"right"}, "code": {"123456"}})
		}()
	}
	wg.Wait()
	replays := 0
	rg.admin.mu.Lock()
	for _, id := range rg.admin.Hit {
		if id == "account-password" {
			replays++
		}
	}
	rg.admin.mu.Unlock()
	// Twice: the first time, refused for want of the proof; then the replay, once.
	if replays != 2 {
		t.Errorf("the gesture reached the service %d times: the refused one, and one replay", replays)
	}
	// Still signed in: the home page opens.
	if resp, _ := rg.get("/admin/"); resp.StatusCode != 200 {
		t.Errorf("home after a double proof = %d", resp.StatusCode)
	}
}

// A flood of anonymous visitors cannot push out an administrator at his code, nor leave the server with no room for ever.
func TestAFloodOfVisitorsDoesNotEndASignInAtItsCode(t *testing.T) {
	rg := newRig(t)
	rg.s.max = 30
	rg.core.Factor["root@example.test"] = "654321"
	_, page := rg.signIn("root@example.test", "right")
	tok := tokenOf(t, page)
	refused := 0
	for i := 0; i < 200; i++ {
		resp, err := http.Get(rg.srv.URL + "/admin/connexion")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusServiceUnavailable {
			refused++
			if resp.Header.Get("Retry-After") == "" {
				t.Errorf("a refused visitor is not told when to come back")
			}
		}
	}
	if refused == 0 {
		t.Errorf("the flood was all let in: the server keeps more than it says")
	}
	resp, _ := rg.post("/admin/connexion/code", tok, url.Values{"code": {"654321"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/" {
		t.Errorf("the administrator at his code = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	// The visitors go after a while, and the room comes back.
	rg.advance(visitorAge + time.Second)
	resp2, err := http.Get(rg.srv.URL + "/admin/connexion")
	if err != nil || resp2.StatusCode != 200 {
		t.Errorf("a visitor after the flood's age = %v %v", resp2, err)
	}
}

func TestTheAddressIsTheSameWhereverTheLimiterIsAsked(t *testing.T) {
	rg := newRig(t)
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "@"
	if got := rg.s.limitAddr(r).String(); got != "127.0.0.1" || rg.s.ip(r) != "127.0.0.1" {
		t.Errorf("an unknown address: limiter %s, sockets %s", got, rg.s.ip(r))
	}
	r.Header.Set("X-Real-IP", "198.51.100.7")
	r.RemoteAddr = "192.0.2.1:5000"
	if got := rg.s.limitAddr(r).String(); got != "192.0.2.1" {
		t.Errorf("without the proxy trusted, the browser's header counts: %s", got)
	}
	rg.s.proxy = true
	if got := rg.s.limitAddr(r).String(); got != "198.51.100.7" {
		t.Errorf("behind the trusted proxy: %s", got)
	}
}

func TestACookieIsSecureOnlyForATlsConnectionOrATrustedProxy(t *testing.T) {
	rg := newRig(t)
	get := func() *http.Cookie {
		req, _ := http.NewRequest("GET", rg.srv.URL+"/admin/connexion", nil)
		req.Header.Set("X-Forwarded-Proto", "https")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		for _, c := range resp.Cookies() {
			if c.Name == "c2session" {
				return c
			}
		}
		t.Fatal("no cookie")
		return nil
	}
	if get().Secure {
		t.Errorf("a header of the browser made the cookie Secure")
	}
	rg.s.proxy = true
	if !get().Secure {
		t.Errorf("behind the trusted proxy that says https, the cookie is not Secure")
	}
}

// Signing in on a session that is signed in ends the former token; a form on a session the server no longer holds goes
// back to the sign-in page.
func TestSigningInAgainEndsTheFormerTokenAndAGoneSessionGoesBack(t *testing.T) {
	rg := newRig(t)
	rg.signIn("root@example.test", "right")
	first := rg.heldTokens()
	_, home := rg.get("/admin/")
	rg.post("/admin/connexion", tokenOf(t, home), url.Values{"compte": {"root@example.test"}, "motdepasse": {"right"}})
	if first != 1 || rg.heldTokens() != 1 {
		t.Errorf("tokens held: before %d, after %d: the former must end", first, rg.heldTokens())
	}
	gone := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, _ := http.NewRequest("POST", rg.srv.URL+"/admin/connexion", strings.NewReader("csrf=x&compte=a&motdepasse=b"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "c2session", Value: "gone"})
	resp, err := gone.Do(req)
	if err != nil || resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/connexion" {
		t.Errorf("a session that is gone = %v %v", resp, err)
	}
}

// The rules a weak password breaks come as sentences, the number in them; a rule the console does not know keeps the form
// the core gave.
func TestTheRulesOfAWeakPasswordAreSentences(t *testing.T) {
	l := i18n.Choose("en")
	for _, c := range []struct {
		rule string
		n    int
		want string
	}{
		{"short", 15, "This password is too short: at least 15 characters."},
		{"long", 1024, "This password is too long: at most 1024 bytes."},
		{"name", 0, "This password holds a name of the account."},
		{"leaked", 0, "This password is known from leaks, or too common."},
		{"newrule", 3, "This password is too weak. (rule newrule, 3)"},
	} {
		if got := WeakText(l, c.rule, c.n); got != c.want {
			t.Errorf("%s: %q, want %q", c.rule, got, c.want)
		}
	}
	fr := i18n.Choose("fr")
	if got := WeakText(fr, "short", 15); !strings.Contains(got, "15 caractères") {
		t.Errorf("in French: %q", got)
	}
}

// One address that floods the sign-in page uses its own room: another address still gets its session, and the flood keeps
// at most what it may.
func TestOneAddressFloodingTheSignInPageDoesNotTakeTheRoomOfOthers(t *testing.T) {
	rg := newRig(t)
	rg.s.proxy = true
	rg.s.perAddr = 5
	visit := func(ip string) *http.Response {
		req, _ := http.NewRequest("GET", rg.srv.URL+"/admin/connexion", nil)
		req.Header.Set("X-Real-IP", ip)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	for i := 0; i < 100; i++ {
		visit("198.51.100.9")
	}
	rg.s.mu.Lock()
	flood := 0
	for _, se := range rg.s.sessions {
		if se.addr == "198.51.100.9" {
			flood++
		}
	}
	rg.s.mu.Unlock()
	if flood != 5 {
		t.Errorf("the flooding address keeps %d visitors, 5 at most", flood)
	}
	if resp := visit("203.0.113.4"); resp.StatusCode != 200 {
		t.Errorf("another address = %d", resp.StatusCode)
	}
}

// A draft of a refused account is given back to the domain it was typed for, and to no other.
func TestADraftIsGivenBackToItsDomainOnly(t *testing.T) {
	rg, tok := signed(t)
	rg.admin.Refuse["account-create"] = Refusal{Status: 422, Code: "bad_address"}
	rg.post("/admin/domaines/d1/comptes", tok, url.Values{"adresse": {"bob"}, "nom": {"Bob"}, "motdepasse": {"x"}})
	doc := `{"domain":"x.test","id":"d2","changed":false,"status":"active","closed_at":null,"delete_after":null,"contract_contact":null,"client":[],"client_addresses":0,"left_in_domain":0,"warning":"","support_warning":""}`
	rg.admin.Answers["domain"], rg.admin.Answers["accounts"] = doc, `{"accounts":[],"next":null}`
	_, other := rg.get("/admin/domaines/d2")
	if strings.Contains(other, `value="bob"`) {
		t.Errorf("another domain got the draft")
	}
	_, mine := rg.get("/admin/domaines/d1")
	if !strings.Contains(mine, `value="bob"`) {
		t.Errorf("its own domain lost the draft")
	}
}
