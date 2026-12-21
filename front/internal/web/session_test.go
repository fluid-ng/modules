// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// withSession is the demo account behind an authentication, like Zimbra: it notes the tokens it
// receives, and can simulate a token expired on the server side.
type withSession struct {
	*demo.Store
	mu          sync.Mutex
	expire      bool
	tokensSeen  []string
	signedOut   []string
	devicesSeen []mail.Device
	moreFolders []mail.Folder // after the demo's

	security fakeSecurity
}

func (a *withSession) Login(_ context.Context, account, password string, device mail.Device) (string, error) {
	a.mu.Lock()
	a.devicesSeen = append(a.devicesSeen, device)
	failure := a.security.loginErr
	a.mu.Unlock()
	if failure != nil {
		return "", failure
	}
	if token, err, ok := a.loginExpired(account, password, device); ok {
		return token, err
	}
	switch password {
	case "bon mot de passe":
		return "jeton-" + account, nil
	case "à changer":
		return "", mail.ErrPasswordExpired
	case "second facteur":
		if device.Token == "confiance" {
			return "jeton-" + account, nil
		}
		return "", &mail.SecondFactor{Token: "provisoire", CanTrust: true}
	case "à activer":
		return "", mail.ErrTwoFactorSetup
	}
	return "", mail.ErrCredentials
}

func (a *withSession) checkCode(provisional, code string) error {
	if provisional == "perime" {
		return mail.ErrSession
	}
	if provisional == "bloque" {
		return mail.ErrTooManyCodes
	}
	if provisional != "provisoire" || code != "123456" {
		return mail.ErrCredentials
	}
	return nil
}

func (a *withSession) LoginCode(_ context.Context, account, provisional, code string, trust bool) (string, mail.Device, error) {
	if err := a.checkCode(provisional, code); err != nil {
		return "", mail.Device{}, err
	}
	var device mail.Device
	if trust {
		device = mail.Device{ID: "appareil", Token: "confiance", Lifetime: 48 * time.Hour}
	}
	return "jeton-" + account, device, nil
}

func (a *withSession) BeginTwoFactor(_ context.Context, account, password string) (string, string, error) {
	if password != "à activer" && password != "bon mot de passe" {
		return "", "", mail.ErrCredentials
	}
	return "JBSWY3DPEHPK3PXP", "provisoire", nil
}

func (a *withSession) FinishTwoFactor(_ context.Context, account, provisional, code string) (string, []string, error) {
	if err := a.checkCode(provisional, code); err != nil {
		return "", nil, err
	}
	return "jeton-neuf", []string{"11112222", "33334444"}, nil
}

func (a *withSession) Logout(_ context.Context, token string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.signedOut = append(a.signedOut, token)
	return nil
}

func (a *withSession) Folders(ctx context.Context) ([]mail.Folder, error) {
	a.mu.Lock()
	a.tokensSeen = append(a.tokensSeen, mail.Token(ctx))
	expire, more := a.expire, slices.Clone(a.moreFolders)
	a.mu.Unlock()
	if expire {
		return nil, mail.ErrSession
	}
	folders, err := a.Store.Folders(ctx)
	if err != nil {
		return nil, err
	}
	return append(folders, more...), nil
}

// ResourceSettings is the first call to Zimbra of a search for rooms.
func (a *withSession) ResourceSettings(ctx context.Context) (mail.ResourceSettings, error) {
	a.mu.Lock()
	a.tokensSeen = append(a.tokensSeen, mail.Token(ctx))
	expire := a.expire
	a.mu.Unlock()
	if expire {
		return mail.ResourceSettings{}, mail.ErrSession
	}
	return a.Store.ResourceSettings(ctx)
}

// Zone is the first call to Zimbra of the event forms: a token refused stops them there.
func (a *withSession) Zone(ctx context.Context) (*time.Location, error) {
	a.mu.Lock()
	a.tokensSeen = append(a.tokensSeen, mail.Token(ctx))
	expire := a.expire
	a.mu.Unlock()
	if expire {
		return nil, mail.ErrSession
	}
	return a.Store.Timezone(ctx), nil
}

func serverSession(t *testing.T) (http.Handler, *withSession) {
	t.Helper()
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	st := &withSession{Store: demo.New(now)}
	s, err := New(st, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return now }
	return s.Handler(), st
}

const tokenCSRFTest = "0123456789abcdef0123456789abcdef0123456789a"

// submit makes a request with cookies and, for a POST, a form.
func submit(t *testing.T, h http.Handler, method, target string, cookies map[string]string, form url.Values, headers map[string]string) (*http.Response, string) {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	r := httptest.NewRequest(method, target, body)
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range cookies {
		r.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	b, _ := io.ReadAll(w.Result().Body)
	return w.Result(), withoutWords(string(b))
}

func cookie(res *http.Response, name string) *http.Cookie {
	for _, c := range res.Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestWithoutSessionToSignIn(t *testing.T) {
	h, _ := serverSession(t)
	for target, expected := range map[string]string{
		"/ng/":                    "/ng/connexion",
		"/ng/d/2/m/1":             "/ng/connexion?suite=%2Fng%2Fd%2F2%2Fm%2F1",
		"/ng/palette":             "/ng/connexion?suite=%2Fng%2Fpalette",
		"/ng/d/2/m/7/msg/7/corps": "/ng/connexion?suite=%2Fng%2Fd%2F2%2Fm%2F7%2Fmsg%2F7%2Fcorps",
	} {
		res, _ := submit(t, h, http.MethodGet, target, nil, nil, nil)
		if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != expected {
			t.Errorf("%s : %d vers %q, attendu 303 vers %q", target, res.StatusCode, res.Header.Get("Location"), expected)
		}
	}
	res, _ := submit(t, h, http.MethodGet, "/ng/d/2/m/1", nil, nil, map[string]string{"HX-Request": "true", "HX-Target": "lecture"})
	if res.StatusCode != http.StatusUnauthorized || res.Header.Get("HX-Redirect") != "/ng/connexion" {
		t.Errorf("htmx sans session : %d, HX-Redirect %q", res.StatusCode, res.Header.Get("HX-Redirect"))
	}
	// RFC 9110, 15.5.2: a 401 carries a challenge; a session has no registered scheme, the front names its own.
	if got := res.Header.Get("WWW-Authenticate"); got != `Session realm="webmail"` {
		t.Errorf("401 sans défi : WWW-Authenticate = %q", got)
	}
	res, _ = submit(t, h, http.MethodPost, "/ng/d/2/m/1/action", map[string]string{cookieCSRF: tokenCSRFTest},
		url.Values{"op": {"read"}}, map[string]string{"X-CSRF-Token": tokenCSRFTest, "HX-Request": "true"})
	if res.StatusCode != http.StatusUnauthorized || res.Header.Get("WWW-Authenticate") == "" {
		t.Errorf("action sans session : %d, défi %q", res.StatusCode, res.Header.Get("WWW-Authenticate"))
	}
	// Static files are still served: the login page needs them.
	if res, _ := submit(t, h, http.MethodGet, "/ng/static/front.css", nil, nil, nil); res.StatusCode != http.StatusOK {
		t.Errorf("feuille de style sans session : %d", res.StatusCode)
	}
}

func TestSignInClassicLink(t *testing.T) {
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	s, err := New(&withSession{Store: demo.New(now)}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if _, body := submit(t, s.Handler(), http.MethodGet, "/ng/connexion", nil, nil, nil); strings.Contains(body, "version classique") {
		t.Error("sans -classique, pas de choix")
	}
	for _, refused := range []string{"https://ailleurs.example/", "//ailleurs.example/", "javascript:alert(1)", "/\\ailleurs", "/a b"} {
		if s.UseClassic(refused) == nil {
			t.Errorf("%q accepté", refused)
		}
	}
	if err := s.UseClassic("/?client=advanced"); err != nil {
		t.Fatal(err)
	}
	_, body := submit(t, s.Handler(), http.MethodGet, "/ng/connexion", nil, nil, nil)
	if !strings.Contains(body, `value="classique"> La version classique`) {
		t.Error("le choix de Classic manque")
	}
}

func TestPageOfSignIn(t *testing.T) {
	h, _ := serverSession(t)
	res, body := submit(t, h, http.MethodGet, "/ng/connexion?suite=%2Fng%2Fd%2F2", nil, nil, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("code %d", res.StatusCode)
	}
	c := cookie(res, cookieCSRF)
	if c == nil {
		t.Fatal("la page de connexion doit poser le jeton CSRF")
	}
	for _, expected := range []string{`action="/ng/connexion"`, `name="csrf" value="` + c.Value + `"`, `name="suite" value="/ng/d/2"`,
		`autocomplete="current-password"`, `type="email"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("absent de la page de connexion : %s", expected)
		}
	}
	if !strings.Contains(res.Header.Get("Content-Security-Policy"), "script-src 'self'") {
		t.Error("la page de connexion doit avoir la CSP de l'interface")
	}
	if strings.Contains(body, "<script>") || strings.Contains(body, " style=") {
		t.Error("ni script ni style en ligne")
	}
}

func TestSignIn(t *testing.T) {
	h, st := serverSession(t)
	csrf := map[string]string{cookieCSRF: tokenCSRFTest}
	form := func(password, continued string) url.Values {
		return url.Values{"csrf": {tokenCSRFTest}, "compte": {"camille.bernard@exemple.fr"}, "motdepasse": {password}, "suite": {continued}}
	}

	// Without a CSRF token: refusal, even before calling Zimbra.
	res, _ := submit(t, h, http.MethodPost, "/ng/connexion", nil, form("bon mot de passe", ""), nil)
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("sans CSRF : %d", res.StatusCode)
	}
	// From another site: refusal.
	res, _ = submit(t, h, http.MethodPost, "/ng/connexion", csrf, form("bon mot de passe", ""), map[string]string{"Sec-Fetch-Site": "cross-site"})
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("autre site : %d", res.StatusCode)
	}

	// Wrong password: message, address kept, no session.
	res, body := submit(t, h, http.MethodPost, "/ng/connexion", csrf, form("faux", ""), nil)
	if res.StatusCode != http.StatusUnauthorized || res.Header.Get("WWW-Authenticate") == "" || !strings.Contains(body, "Adresse ou mot de passe incorrect") ||
		!strings.Contains(body, `value="camille.bernard@exemple.fr"`) || cookie(res, cookieSession) != nil {
		t.Errorf("mauvais mot de passe : %d, cookie %v", res.StatusCode, cookie(res, cookieSession))
	}
	if strings.Contains(body, "faux") {
		t.Error("le mot de passe ne doit jamais revenir dans la page")
	}

	// Right password: session, new CSRF token, back to the requested page; the list's view and what
	// follows a deletion are the account's.
	if err := st.WriteAfterDelete(t.Context(), "previous"); err != nil {
		t.Fatal(err)
	}
	res, _ = submit(t, h, http.MethodPost, "/ng/connexion", csrf, form("bon mot de passe", "/ng/d/2/m/3"), nil)
	if v, after, order := cookie(res, cookieView), cookie(res, cookieAfter), cookie(res, cookieOrder); v == nil || v.Value != "conversation" ||
		after == nil || after.Value != "previous" || order == nil || order.Value != "recent" {
		t.Errorf("vue, suite d'une suppression, ordre : %+v %+v %+v", v, after, order)
	}
	// The front's own settings are the account's: another account's copy, left by this browser,
	// goes; the first page reads them.
	if c := cookie(res, cookieFront); c == nil || c.MaxAge >= 0 {
		t.Errorf("copie des réglages du front gardée à la connexion : %+v", c)
	}
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/d/2/m/3" {
		t.Fatalf("connexion : %d vers %q", res.StatusCode, res.Header.Get("Location"))
	}
	sess := cookie(res, cookieSession)
	if sess == nil || openedSession(sess.Value) != "jeton-camille.bernard@exemple.fr" || !sess.HttpOnly || sess.Path != "/ng/" || sess.SameSite != http.SameSiteLaxMode || sess.MaxAge != 0 {
		t.Fatalf("cookie de session : %+v", sess)
	}
	if c := cookie(res, cookieCSRF); c == nil || c.Value == tokenCSRFTest {
		t.Error("la connexion doit renouveler le jeton CSRF")
	}

	// The session opens the mailbox, and the token reaches the source.
	res, body = submit(t, h, http.MethodGet, "/ng/", map[string]string{cookieSession: sess.Value, cookieAccount: "camille.bernard@exemple.fr"}, nil, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, ">CB</span>") || !strings.Contains(body, `action="/ng/deconnexion"`) {
		t.Errorf("boîte après connexion : %d", res.StatusCode)
	}
	st.mu.Lock()
	seen := st.tokensSeen[len(st.tokensSeen)-1]
	st.mu.Unlock()
	if seen != openedSession(sess.Value) {
		t.Errorf("jeton reçu par la source : %q", seen)
	}
}

// A browser strips tabs and line breaks from an address: they must not hide a way out of the front.
func TestNextRefusesControlCharacters(t *testing.T) {
	s := &Server{prefix: "/ng"}
	for _, v := range []string{"/ng/\t/ailleurs.test", "/ng/\n/x", "/ng/\x7f"} {
		if got := s.continued(v); got != "/ng/" {
			t.Errorf("%q: %q", v, got)
		}
	}
	if got := s.continued("/ng/d/2"); got != "/ng/d/2" {
		t.Errorf("an ordinary page: %q", got)
	}
}

func TestContinuedStaysInFront(t *testing.T) {
	h, _ := serverSession(t)
	for continued, expected := range map[string]string{
		"/ng/d/2":                   "/ng/d/2",
		"//ailleurs.example/ng/":    "/ng/",
		"https://ailleurs.example/": "/ng/",
		"/ng/\\ailleurs.example":    "/ng/",
		"/autre/chose":              "/ng/",
		"":                          "/ng/",
	} {
		res, _ := submit(t, h, http.MethodPost, "/ng/connexion", map[string]string{cookieCSRF: tokenCSRFTest},
			url.Values{"csrf": {tokenCSRFTest}, "compte": {"c@exemple.fr"}, "motdepasse": {"bon mot de passe"}, "suite": {continued}}, nil)
		if got := res.Header.Get("Location"); got != expected {
			t.Errorf("suite %q : vers %q, attendu %q", continued, got, expected)
		}
	}
}

func TestSessionExpiree(t *testing.T) {
	h, st := serverSession(t)
	st.expire = true
	res, _ := submit(t, h, http.MethodGet, "/ng/d/2", map[string]string{cookieSession: sealedSession("jeton-perime")}, nil, nil)
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/ng/connexion") {
		t.Fatalf("session expirée : %d vers %q", res.StatusCode, res.Header.Get("Location"))
	}
	if c := cookie(res, cookieSession); c == nil || c.MaxAge >= 0 {
		t.Errorf("le cookie de session expirée doit être effacé : %+v", c)
	}
	res, _ = submit(t, h, http.MethodGet, "/ng/palette?q=x", map[string]string{cookieSession: sealedSession("jeton-perime")}, nil, map[string]string{"HX-Request": "true"})
	if res.Header.Get("HX-Redirect") != "/ng/connexion" {
		t.Errorf("htmx, session expirée : HX-Redirect %q", res.Header.Get("HX-Redirect"))
	}
}

func TestSignOut(t *testing.T) {
	h, st := serverSession(t)
	cookies := map[string]string{cookieSession: sealedSession("jeton-x"), cookieCSRF: tokenCSRFTest}
	if res, _ := submit(t, h, http.MethodPost, "/ng/deconnexion", cookies, url.Values{}, nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("déconnexion sans CSRF : %d", res.StatusCode)
	}
	res, _ := submit(t, h, http.MethodPost, "/ng/deconnexion", cookies, url.Values{"csrf": {tokenCSRFTest}}, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/connexion" {
		t.Errorf("déconnexion : %d vers %q", res.StatusCode, res.Header.Get("Location"))
	}
	if c := cookie(res, cookieSession); c == nil || c.MaxAge >= 0 {
		t.Errorf("cookie de session non effacé : %+v", c)
	}
	if c := cookie(res, cookieFront); c == nil || c.MaxAge >= 0 {
		t.Errorf("copie des réglages du front non effacée : %+v", c)
	}
	if len(st.signedOut) != 1 || st.signedOut[0] != "jeton-x" {
		t.Errorf("jeton invalidé côté serveur : %v", st.signedOut)
	}
}

func TestDemoWithoutSignIn(t *testing.T) {
	h := server(t)
	res, _ := get(t, h, "/ng/connexion", nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/" {
		t.Errorf("démo : la page de connexion renvoie vers la boîte (%d %q)", res.StatusCode, res.Header.Get("Location"))
	}
	_, body := get(t, h, "/ng/", nil)
	if !strings.Contains(body, ">CB</span>") || strings.Contains(body, "/ng/deconnexion") {
		t.Error("démo : initiales du compte fictif, et pas de bouton de déconnexion")
	}
}

// A right password that opens no session says why, and sets no cookie.
func TestLoginWithoutSession(t *testing.T) {
	h, _ := serverSession(t)
	for password, expected := range map[string]string{"à changer": "doit être changé"} {
		res, body := submit(t, h, http.MethodPost, "/ng/connexion", map[string]string{cookieCSRF: tokenCSRFTest},
			url.Values{"csrf": {tokenCSRFTest}, "compte": {"c@exemple.fr"}, "motdepasse": {password}}, nil)
		if res.StatusCode != http.StatusForbidden || !strings.Contains(body, expected) {
			t.Errorf("%s: %d", password, res.StatusCode)
		}
		for _, c := range res.Cookies() {
			if c.Name == cookieSession {
				t.Errorf("%s: a session cookie", password)
			}
		}
	}
}

func TestSecondFactorLogin(t *testing.T) {
	h, _ := serverSession(t)
	cookies := map[string]string{cookieCSRF: tokenCSRFTest}
	res, body := submit(t, h, http.MethodPost, "/ng/connexion", cookies,
		url.Values{"csrf": {tokenCSRFTest}, "compte": {"c@exemple.fr"}, "motdepasse": {"second facteur"}, "suite": {"/ng/d/2"}}, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `action="/ng/connexion/code"`) || !strings.Contains(body, `autocomplete="one-time-code"`) {
		t.Fatalf("%d", res.StatusCode)
	}
	var provisional *http.Cookie
	for _, c := range res.Cookies() {
		switch c.Name {
		case cookieSession:
			t.Error("the password alone must open no session")
		case cookieSecondFactor:
			provisional = c
		}
	}
	if provisional == nil || !provisional.HttpOnly || provisional.MaxAge != secondFactorAge {
		t.Fatalf("cookie: %+v", provisional)
	}
	cookies[cookieSecondFactor] = provisional.Value
	send := func(code string) (*http.Response, string) {
		return submit(t, h, http.MethodPost, "/ng/connexion/code", cookies,
			url.Values{"csrf": {tokenCSRFTest}, "compte": {"c@exemple.fr"}, "code": {code}, "suite": {"/ng/d/2"}}, nil)
	}
	if res, body = send("000000"); res.StatusCode != http.StatusUnauthorized || !strings.Contains(body, `name="code"`) {
		t.Errorf("wrong code: %d", res.StatusCode)
	}
	res, _ = send(" 123 456 ")
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/d/2" {
		t.Fatalf("right code: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	session, cleared := false, false
	for _, c := range res.Cookies() {
		session = session || c.Name == cookieSession && openedSession(c.Value) == "jeton-c@exemple.fr"
		cleared = cleared || c.Name == cookieSecondFactor && c.MaxAge < 0
	}
	if !session || !cleared {
		t.Errorf("session %v, cleared %v", session, cleared)
	}
}

// A stolen password must not allow guessing six digits at will.
func TestCodesAreLimited(t *testing.T) {
	h, _ := serverSession(t)
	cookies := map[string]string{cookieCSRF: tokenCSRFTest, cookieSecondFactor: "provisoire"}
	last := 0
	for range 8 {
		res, _ := submit(t, h, http.MethodPost, "/ng/connexion/code", cookies,
			url.Values{"csrf": {tokenCSRFTest}, "compte": {"c@exemple.fr"}, "code": {"000000"}}, nil)
		last = res.StatusCode
	}
	if last != http.StatusTooManyRequests {
		t.Errorf("code %d", last)
	}
}

func TestCodeWithoutThePassword(t *testing.T) {
	h, _ := serverSession(t)
	res, body := submit(t, h, http.MethodPost, "/ng/connexion/code", map[string]string{cookieCSRF: tokenCSRFTest},
		url.Values{"csrf": {tokenCSRFTest}, "compte": {"c@exemple.fr"}, "code": {"123456"}}, nil)
	if res.StatusCode != http.StatusUnauthorized || !strings.Contains(body, "expiré") {
		t.Errorf("%d", res.StatusCode)
	}
}

// The token died on the server, while the cookie lived: only the password gives a new one.
func TestExpiredTokenGoesBackToThePassword(t *testing.T) {
	h, _ := serverSession(t)
	cookies := map[string]string{cookieCSRF: tokenCSRFTest, cookieSecondFactor: "perime"}
	res, body := submit(t, h, http.MethodPost, "/ng/connexion/code", cookies,
		url.Values{"csrf": {tokenCSRFTest}, "compte": {"c@exemple.fr"}, "code": {"123456"}}, nil)
	if res.StatusCode != http.StatusUnauthorized || !strings.Contains(body, `name="motdepasse"`) || !strings.Contains(body, "expiré") {
		t.Errorf("%d", res.StatusCode)
	}
	cleared := false
	for _, c := range res.Cookies() {
		cleared = cleared || c.Name == cookieSecondFactor && c.MaxAge < 0
	}
	if !cleared {
		t.Error("the dead token stays in the cookie")
	}
}

// A second factor the server blocked for a while says so, and is not told as an unreachable server.
func TestBlockedCodeIsSaid(t *testing.T) {
	h, _ := serverSession(t)
	cookies := map[string]string{cookieCSRF: tokenCSRFTest, cookieSecondFactor: "bloque"}
	res, body := submit(t, h, http.MethodPost, "/ng/connexion/code", cookies,
		url.Values{"csrf": {tokenCSRFTest}, "compte": {"c@exemple.fr"}, "code": {"123456"}}, nil)
	if res.StatusCode != http.StatusTooManyRequests || !strings.Contains(body, french.T("Too many wrong codes. Try again in a few minutes.")) {
		t.Errorf("%d", res.StatusCode)
	}
	if strings.Contains(body, french.T("The mail server does not answer. Try again in a moment.")) {
		t.Error("told as an unreachable server")
	}
}
