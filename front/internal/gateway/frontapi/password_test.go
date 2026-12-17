package frontapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// passwordBody is a creation that carries the password typed for it, in place of a provisional token.
func passwordBody(more map[string]any) map[string]any {
	return createBody(body(map[string]any{"early": nil, "password": pwA, "code": nil}, more))
}

// An account with no second factor, a gateway whose grants hold a secret: the password alone is the
// login made for the act. The session it opens is a's, by GetInfo; the grant is written, the session
// ended. Nothing came before the act: the provisional token is not asked for.
func TestCreateByPasswordNoSecondFactor(t *testing.T) {
	f := newFixture(t, nil)
	f.issuer.secret = true
	w := f.post(PathCreate, passwordBody(nil))
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var out createAnswer
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Token == "" {
		t.Fatalf("%v %s", err, w.Body)
	}
	if got, want := f.steps.list(), []string{grantIntention, "free", "login-password", "account", "issue", grantResult, "logout"}; !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
	calls, ended := f.login.seen()
	if len(calls) != 0 || !slices.Equal(ended, []string{bornA}) || len(f.login.pwCalls) != 1 ||
		f.login.pwCalls[0] != (passwordCall{"a@example.org", pwA, "192.0.2.7"}) {
		t.Fatalf("%+v %v %+v", calls, ended, f.login.pwCalls)
	}
}

// The same account under a gateway whose grants hold an application password: it needs the class
// of service's second factor, so it is refused, the session the password opened ended, nothing written.
func TestCreateByPasswordNoSecondFactorApp(t *testing.T) {
	f := newFixture(t, nil)
	before := f.stored()
	w := f.post(PathCreate, passwordBody(nil))
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), CodeNoSecondFactor) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if _, ended := f.login.seen(); !slices.Equal(ended, []string{bornA}) {
		t.Fatalf("%v", ended)
	}
	if issues := issuesOf(f); issues != 0 || !slices.Equal(f.stored(), before) {
		t.Fatalf("%d %v", issues, f.stored())
	}
}

// An account with a second factor: the password gives its provisional token, which the gateway
// carries to the code step itself, with the code the user typed.
func TestCreateByPasswordWithSecondFactor(t *testing.T) {
	f := newFixture(t, nil)
	f.login.factor = &mail.SecondFactor{Token: earlyA}
	w := f.post(PathCreate, passwordBody(map[string]any{"code": codeA}))
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got, want := f.steps.list(), []string{grantIntention, "free", "login-password", "login", "account", "issue", grantResult, "logout"}; !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
	calls, ended := f.login.seen()
	if len(calls) != 1 || calls[0] != (loginCall{"a@example.org", earlyA, codeA, "192.0.2.7", false}) || !slices.Equal(ended, []string{bornA}) {
		t.Fatalf("%+v %v", calls, ended)
	}
}

// The refusals of a creation by the password, each with its own code, and nothing written.
func TestCreateByPasswordRefused(t *testing.T) {
	for name, c := range map[string]struct {
		set    func(*fixture)
		more   map[string]any
		status int
		code   string
	}{
		"password refused":                     {func(f *fixture) { f.login.pwErr = mail.ErrCredentials }, nil, 403, CodePasswordRefused},
		"password to change":                   {func(f *fixture) { f.login.pwErr = mail.ErrPasswordExpired }, nil, 403, CodePasswordExpired},
		"mailboxd down":                        {func(f *fixture) { f.login.pwErr = errors.New("connection reset; password " + pwA) }, nil, 503, CodeUnavailable},
		"second factor, no code":               {func(f *fixture) { f.login.factor = &mail.SecondFactor{Token: earlyA} }, nil, 403, CodeCodeNeeded},
		"password to change at the first step": {func(f *fixture) { f.login.pwErr = &mail.PasswordReset{Token: earlyA} }, nil, 403, CodePasswordExpired},
		"second factor to set up":              {func(f *fixture) { f.login.pwErr = mail.ErrTwoFactorSetup }, nil, 403, CodeTwoFactorSetup},
		"password to change at the code step": {func(f *fixture) {
			f.login.factor = &mail.SecondFactor{Token: earlyA}
			f.login.err = mail.ErrPasswordExpired
		}, map[string]any{"code": codeA}, 403, CodePasswordExpired},
		"mailboxd down at the code step": {func(f *fixture) {
			f.login.factor = &mail.SecondFactor{Token: earlyA}
			f.login.err = errors.New("connection reset; code " + codeA)
		}, map[string]any{"code": codeA}, 503, CodeUnavailable},
		"code refused": {func(f *fixture) {
			f.login.factor = &mail.SecondFactor{Token: earlyA}
			f.login.err = mail.ErrCredentials
		}, map[string]any{"code": codeA}, 403, CodeCodeRefused},
	} {
		f := newFixture(t, nil)
		f.issuer.secret = true
		c.set(f)
		before := f.stored()
		w := f.post(PathCreate, passwordBody(c.more))
		if w.Code != c.status || !strings.Contains(w.Body.String(), c.code) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
		if issuesOf(f) != 0 || !slices.Equal(f.stored(), before) {
			t.Errorf("%s: something was written", name)
		}
		if strings.Contains(f.logs.String(), pwA) {
			t.Errorf("%s: the password is in the log", name)
		}
	}
}

// The password and the provisional token are two ways to prove one thing: a request with both, a
// password too long, or a code out of shape is refused before mailboxd is asked.
func TestCreateByPasswordInvalid(t *testing.T) {
	f := newFixture(t, nil)
	f.issuer.secret = true
	for name, more := range map[string]map[string]any{
		"password and provisional token": {"early": earlyA},
		"password too long":              {"password": strings.Repeat("p", maxPassword+1)},
		"code with a space":              {"code": "421 337"},
		"password not a string":          {"password": 12},
	} {
		if w := f.post(PathCreate, passwordBody(more)); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if len(f.login.pwCalls) != 0 {
		t.Fatalf("%+v", f.login.pwCalls)
	}
}

// A renewal takes the password as well.
func TestRenewByPassword(t *testing.T) {
	f := newFixture(t, nil)
	f.issuer.secret = true
	if w := f.post(PathRenew, renewBody(f.a1.ID, body(map[string]any{"early": nil, "password": pwA, "code": nil}, nil))); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if _, ended := f.login.seen(); !slices.Equal(ended, []string{bornA}) || len(f.login.pwCalls) != 1 {
		t.Fatalf("%v %+v", ended, f.login.pwCalls)
	}
}

func issuesOf(f *fixture) int {
	_, issues := f.issuer.seen()
	return len(issues)
}

// The socket says which credential a grant holds: the list, the answer of a revocation and of a
// creation carry it, and a deactivation gives the names apart, secrets and application passwords,
// for the webmail to remove each by its own request.
func TestCredentialKindOnTheSocket(t *testing.T) {
	f := newFixture(t, nil)
	_, s, err := f.store.Create(grant.Terms{Account: "acc-a", Address: "a@example.org", Name: "Secret", Credential: grant.CredentialSecret,
		Scopes: []tools.Scope{tools.ScopeSearch}, Caps: grant.DefaultCaps}, []byte(asp), grant.Span(grant.DefaultLifetime))
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, g := range f.list(sessA, "192.0.2.7").Grants {
		kinds[g.Name] = g.Credential
	}
	if kinds["A1"] != CredentialAppPassword || kinds["Secret"] != CredentialMCP || len(kinds) != 3 {
		t.Fatalf("%v", kinds)
	}
	if code, out := f.revoke(sessA, s.ID, "requested"); code != http.StatusOK ||
		!strings.Contains(out, `"credential":"mcp"`) || !strings.Contains(out, `"app_password":"MCP — Secret"`) {
		t.Fatalf("%d %s", code, out)
	}
	if code, out := f.revoke(sessA, f.a1.ID, "requested"); code != http.StatusOK || !strings.Contains(out, `"credential":"app_password"`) {
		t.Fatalf("%d %s", code, out)
	}
	_, s, err = f.store.Create(grant.Terms{Account: "acc-a", Address: "a@example.org", Name: "Secret2", Credential: grant.CredentialSecret,
		Scopes: []tools.Scope{tools.ScopeSearch}, Caps: grant.DefaultCaps}, []byte(asp), grant.Span(grant.DefaultLifetime))
	if err != nil {
		t.Fatal(err)
	}
	code, out := f.activation(sessA, false)
	var got activationAnswer
	if err := json.Unmarshal([]byte(out), &got); code != http.StatusOK || err != nil ||
		!slices.Equal(got.AppPasswords, []string{"MCP — A2"}) || !slices.Equal(got.Secrets, []string{"MCP — Secret2"}) {
		t.Fatalf("%d %s %v", code, out, err)
	}
	_ = s
}

// A creation says the kind of what it made.
func TestCreateAnswerCredential(t *testing.T) {
	f := newFixture(t, nil)
	f.issuer.secret = true
	w := f.post(PathCreate, passwordBody(nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"credential":"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
