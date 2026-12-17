// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// failingAuth answers every check of a password or a code with err. leave, when set, is the
// browser going away while the server answers.
type failingAuth struct {
	*withSession
	err   error
	leave func()
	calls int
}

func (f *failingAuth) fail() error {
	f.calls++
	if f.leave != nil {
		f.leave()
	}
	return f.err
}

func (f *failingAuth) Login(context.Context, string, string, mail.Device) (string, error) {
	return "", f.fail()
}

func (f *failingAuth) LoginCode(context.Context, string, string, string, bool) (string, mail.Device, error) {
	return "", mail.Device{}, f.fail()
}

func (f *failingAuth) ChangePassword(context.Context, string, string, string) (string, error) {
	return "", f.fail()
}

func (f *failingAuth) BeginTwoFactor(context.Context, string, string) (string, string, error) {
	return "", "", f.fail()
}

func (f *failingAuth) FinishTwoFactor(context.Context, string, string, string) (string, []string, error) {
	return "", nil, f.fail()
}

// checkedForms are the forms that put a password or a code to the server, each behind the limiter.
var checkedForms = []struct {
	name, target string
	cookies      map[string]string
	form         url.Values
}{
	{"connexion", "/ng/connexion", map[string]string{cookieCSRF: tokenCSRFTest},
		loginForm("x")},
	{"code", "/ng/connexion/code", map[string]string{cookieCSRF: tokenCSRFTest, cookieSecondFactor: "provisoire"},
		url.Values{"csrf": {tokenCSRFTest}, "compte": {"c@exemple.fr"}, "code": {"000000"}}},
	{"mot de passe", "/ng/reglages/securite/mot-de-passe", sessionCookies(),
		url.Values{"csrf": {tokenCSRFTest}, "actuel": {"a"}, "nouveau": {"b"}, "confirmation": {"b"}}},
	{"activer", "/ng/reglages/securite/activer", sessionCookies(),
		url.Values{"csrf": {tokenCSRFTest}, "motdepasse": {"a"}}},
	{"confirmer", "/ng/reglages/securite/confirmer",
		map[string]string{cookieCSRF: tokenCSRFTest, cookieSession: sealedSession("jeton-c@exemple.fr"), cookieSecondFactor: "provisoire"},
		url.Values{"csrf": {tokenCSRFTest}, "secret": {"JBSWY3DPEHPK3PXP"}, "code": {"000000"}}},
	{"desactiver", "/ng/reglages/securite/desactiver", sessionCookies(),
		url.Values{"csrf": {tokenCSRFTest}, "motdepasse": {"a"}}},
}

// tries puts the form n times, then once more, and says whether that last one was refused by the
// limiter. leaving makes the browser go away during each of the n calls.
func tries(t *testing.T, err error, leaving bool, target string, cookies map[string]string, form url.Values, n int) bool {
	t.Helper()
	account := &withSession{Store: demo.New(time.Now()), security: fakeSecurity{policy: mail.PasswordPolicy{CanChange: true}}}
	f := &failingAuth{withSession: account, err: err}
	s, e := New(f, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if e != nil {
		t.Fatal(e)
	}
	h := s.Handler()
	put := func(ctx context.Context) string {
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for k, v := range cookies {
			r.AddCookie(&http.Cookie{Name: k, Value: v})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		b, _ := io.ReadAll(w.Result().Body)
		return string(b)
	}
	for range n {
		ctx, cancel := context.WithCancel(context.Background())
		f.leave = nil
		if leaving {
			f.leave = cancel
		}
		body := put(ctx)
		cancel()
		if strings.Contains(body, "Trop d") {
			t.Fatalf("refused before the limit")
		}
	}
	if f.calls != n {
		t.Fatalf("the server was asked %d times out of %d", f.calls, n)
	}
	f.leave = nil
	return strings.Contains(put(context.Background()), "Trop d")
}

var unreached = fmt.Errorf("%w : dial tcp 192.0.2.1:443: connect: connection refused", mail.ErrUnreached)

// A server that cannot be reached judged nothing: the attempt is given back.
func TestUnreachedServerGivesTheAttemptBack(t *testing.T) {
	for _, c := range checkedForms {
		if tries(t, unreached, false, c.target, c.cookies, c.form, 3*loginRules.Pair.Limit) {
			t.Errorf("%s: limited", c.name)
		}
	}
}

// Any other failure may come after the server judged the password or the code: it counts.
func TestAnsweredFailureCounts(t *testing.T) {
	answered := errors.New("zimbra : réponse illisible à AuthRequest (HTTP 500)")
	for _, c := range checkedForms {
		if !tries(t, answered, false, c.target, c.cookies, c.form, loginRules.Pair.Limit) {
			t.Errorf("%s: not limited", c.name)
		}
	}
}

// A browser that leaves while the server answers keeps its attempt counted, whatever the error
// the call then returns.
func TestLeavingKeepsTheAttemptCounted(t *testing.T) {
	for _, err := range []error{unreached, context.Canceled} {
		for _, c := range checkedForms {
			if !tries(t, err, true, c.target, c.cookies, c.form, loginRules.Pair.Limit) {
				t.Errorf("%s, %v: not limited", c.name, err)
			}
		}
	}
}

// The filter of failed sign-ins of Zimbra suspends an address: the sign-in says so, with the wait, and is neither « incorrect »
// nor « does not answer ». The attempt is given back: nothing judged the password.
func TestSignInWithAnAddressSuspendedByTheMailServer(t *testing.T) {
	suspended := fmt.Errorf("%w: AuthRequest (HTTP 503 from the mailbox's filter)", mail.ErrAddressSuspended)
	account := &withSession{Store: demo.New(time.Now()), security: fakeSecurity{policy: mail.PasswordPolicy{CanChange: true}}}
	f := &failingAuth{withSession: account, err: suspended}
	s, e := New(f, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if e != nil {
		t.Fatal(e)
	}
	h := s.Handler()
	for i := range 3 * loginRules.Pair.Limit {
		r := httptest.NewRequest(http.MethodPost, "/ng/connexion", strings.NewReader(loginForm("x").Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenCSRFTest})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		body, _ := io.ReadAll(w.Result().Body)
		page := string(body)
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(page, "Trop d’échecs de connexion depuis votre adresse. Réessayez dans un quart d’heure.") ||
			strings.Contains(page, "incorrect") || strings.Contains(page, "ne répond pas") || strings.Contains(page, "Trop de tentatives") {
			t.Fatalf("attempt %d: %d %.400s", i, w.Code, page)
		}
	}
	if f.calls != 3*loginRules.Pair.Limit {
		t.Errorf("the server was asked %d times: an attempt that judged nothing counts for nothing", f.calls)
	}
}
