// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func ctxFrom(ip string) context.Context { return mail.WithClientIP(context.Background(), ip) }

func newStore(t *testing.T) (*Store, *fakeCore) {
	f := newFakeCore(t)
	return NewStore(New(f.Socket)), f
}

func TestLoginGivesATokenWithItsEnd(t *testing.T) {
	s, f := newStore(t)
	tok, err := s.Login(ctxFrom("192.0.2.7"), "a@example.org", "right", mail.Device{})
	if err != nil {
		t.Fatal(err)
	}
	if raw(tok) != "tok-a" {
		t.Fatalf("raw token = %q", raw(tok))
	}
	end, ok := s.TokenExpiry(tok)
	if !ok || !end.Equal(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Fatalf("end = %v, %v", end, ok)
	}
	if got := f.Seen[0]; got.IP != "192.0.2.7" || got.Path != "/auth/login" || got.Method != "POST" || got.Auth != "" {
		t.Fatalf("request seen = %+v", got)
	}
	if got := f.Seen[0].Body; got["address"] != "a@example.org" || got["password"] != "right" {
		t.Fatalf("body seen = %v", got)
	}
}

func TestLoginRefusals(t *testing.T) {
	s, _ := newStore(t)
	ctx := ctxFrom("192.0.2.7")
	for _, c := range []struct {
		account, password string
		want              error
	}{
		{"a@example.org", "wrong", mail.ErrCredentials},
		{"locked@example.org", "x", mail.ErrCredentials}, // a lock answers invalid, as a wrong password does
		{"closed@example.org", "x", mail.ErrCredentials},
		{"enrol@example.org", "x", mail.ErrTwoFactorSetup},
		{"down@example.org", "x", mail.ErrUnreached},
	} {
		if _, err := s.Login(ctx, c.account, c.password, mail.Device{}); !errors.Is(err, c.want) {
			t.Errorf("Login(%s) = %v, want %v", c.account, err, c.want)
		}
	}
}

func TestSecondFactorThenCode(t *testing.T) {
	s, _ := newStore(t)
	ctx := ctxFrom("192.0.2.7")
	_, err := s.Login(ctx, "coded@example.org", "x", mail.Device{})
	var sf *mail.SecondFactor
	if !errors.As(err, &sf) || sf.Token != "step-1" || sf.CanTrust {
		t.Fatalf("Login = %v, want a SecondFactor with the step and no trust", err)
	}
	if _, _, err := s.LoginCode(ctx, "coded@example.org", sf.Token, "000000", true); !errors.Is(err, mail.ErrCredentials) {
		t.Errorf("wrong code = %v", err)
	}
	if _, _, err := s.LoginCode(ctx, "coded@example.org", sf.Token, "999999", false); !errors.Is(err, mail.ErrTooManyCodes) {
		t.Errorf("blocked = %v", err)
	}
	if _, _, err := s.LoginCode(ctx, "coded@example.org", "other", "123456", false); !errors.Is(err, mail.ErrSession) {
		t.Errorf("unknown step = %v", err)
	}
	tok, dev, err := s.LoginCode(ctx, "coded@example.org", sf.Token, "123456", true)
	if err != nil || raw(tok) != "tok-coded" || dev != (mail.Device{}) {
		t.Fatalf("LoginCode = %q, %+v, %v", tok, dev, err)
	}
}

func TestEveryCallCarriesTheBrowsersAddress(t *testing.T) {
	s, f := newStore(t)
	if _, err := s.Login(context.Background(), "a@example.org", "right", mail.Device{}); !errors.Is(err, ErrNoClientIP) {
		t.Fatalf("Login without an address = %v", err)
	}
	if len(f.Seen) != 0 {
		t.Fatalf("a call without an address reached the core: %+v", f.Seen)
	}
}

func TestLogoutEndsTheTokenAndForgivesAnEndedOne(t *testing.T) {
	s, f := newStore(t)
	ctx := ctxFrom("192.0.2.7")
	tok, err := s.Login(ctx, "a@example.org", "right", mail.Device{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Logout(ctx, tok); err != nil {
		t.Fatal(err)
	}
	if f.Tokens["tok-a"] {
		t.Error("the token still stands at the core")
	}
	last := f.Seen[len(f.Seen)-1]
	if last.Path != "/auth/logout" || last.Auth != "Bearer tok-a" || last.IP != "192.0.2.7" {
		t.Errorf("logout seen = %+v", last)
	}
	if err := s.Logout(ctx, "garbage"); err != nil {
		t.Errorf("Logout of a token that is not ours = %v", err)
	}
}

func TestTheCoreUnreached(t *testing.T) {
	s := NewStore(New("/nonexistent/web.sock"))
	if _, err := s.Login(ctxFrom("192.0.2.7"), "a@example.org", "right", mail.Device{}); !errors.Is(err, mail.ErrUnreached) {
		t.Fatalf("Login = %v, want ErrUnreached", err)
	}
}

func TestWhatTheCoreDoesNotOfferIsSaid(t *testing.T) {
	s, f, ctx := withWrites(t)
	f.Prefs = map[string]any{"id": "singleton"} // Preferences without the settings of the contract: a core that does not give them
	if err := s.WriteDisplayImages(ctx, true); !errors.Is(err, mail.ErrNotOffered) {
		t.Fatalf("WriteDisplayImages = %v", err)
	}
	if s.SettingOffered(ctx, mail.CardImages) {
		t.Error("the card of the images is offered by a core that does not give remoteImages")
	}
}

func TestTimezoneIsNeverNil(t *testing.T) {
	s, _ := newStore(t)
	if s.Timezone(context.Background()) == nil {
		t.Fatal("Timezone is nil: the agenda would panic")
	}
}

func TestPing(t *testing.T) {
	s, f := newStore(t)
	if err := s.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := f.Seen[0]; got.IP != "127.0.0.1" || got.Auth != "" {
		t.Fatalf("ping seen = %+v", got)
	}
	if err := NewStore(New("/nonexistent/web.sock")).Ping(context.Background()); !errors.Is(err, mail.ErrUnreached) {
		t.Fatalf("Ping of a core that is not there = %v", err)
	}
}

func TestAnAnswerOfTheCoreIsNotAnUnreachedCall(t *testing.T) {
	err := loginError(&Refusal{Kind: "server", Status: 500})
	if errors.Is(err, mail.ErrUnreached) {
		t.Fatalf("a 500 of the core reads as unreached, and the attempt would be given back: %v", err)
	}
}

// loggedIn is a store with a token of the core under it.
func loggedIn(t *testing.T) (*Store, *fakeCore, context.Context) {
	s, f := newStore(t)
	ctx := ctxFrom("192.0.2.7")
	tok, err := s.Login(ctx, "a@example.org", "right", mail.Device{})
	if err != nil {
		t.Fatal(err)
	}
	return s, f, mail.WithToken(ctx, tok)
}

func TestWhatTheSettingsShow(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Codes = 7
	p, err := s.PasswordPolicy(ctx)
	if err != nil || !p.CanChange || p.MinLength != 15 || p.MaxLength != 1024 || !p.BlockCommon {
		t.Fatalf("PasswordPolicy = %+v, %v", p, err)
	}
	tf, err := s.TwoFactor(ctx)
	if err != nil || !tf.Available || tf.Enabled || !tf.AppPasswords || tf.TrustedDevices {
		t.Fatalf("TwoFactor = %+v, %v", tf, err)
	}
	f.Factor = true
	if tf, _ = s.TwoFactor(ctx); !tf.Enabled {
		t.Error("the second factor is set and not said")
	}
	if codes, err := s.ScratchCodes(ctx); err != nil || len(codes) != 7 || codes[0] == "" {
		t.Fatalf("ScratchCodes = %v, %v", codes, err)
	}
	last := f.Seen[len(f.Seen)-1]
	if last.Auth != "Bearer tok-a" || last.IP != "192.0.2.7" {
		t.Errorf("the account's API was called as %+v", last)
	}
	if _, err := s.PasswordPolicy(context.Background()); !errors.Is(err, mail.ErrSession) {
		t.Errorf("PasswordPolicy without a token = %v", err)
	}
}

func TestTheFreshProofIsAskedAndTheGestureRepeatable(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Factor, f.Codes = true, 10
	if _, err := s.CreateAppPassword(ctx, "phone"); !errors.Is(err, mail.ErrReauth) {
		t.Fatalf("CreateAppPassword = %v", err)
	}
	if err := s.DisableTwoFactor(ctx); !errors.Is(err, mail.ErrReauth) {
		t.Fatalf("DisableTwoFactor = %v", err)
	}
	if _, err := s.NewScratchCodes(ctx); !errors.Is(err, mail.ErrReauth) {
		t.Fatalf("NewScratchCodes = %v", err)
	}
	if len(f.Apps) != 0 || !f.Factor {
		t.Fatal("a gesture went through without the proof")
	}
	f.Fresh = true
	if pw, err := s.CreateAppPassword(ctx, "phone"); err != nil || pw != "app-secret" {
		t.Fatalf("CreateAppPassword = %q, %v", pw, err)
	}
	if _, err := s.CreateAppPassword(ctx, "phone"); !errors.Is(err, mail.ErrExistsAlready) {
		t.Fatalf("a name taken = %v", err)
	}
	if codes, err := s.NewScratchCodes(ctx); err != nil || len(codes) != 2 {
		t.Fatalf("NewScratchCodes = %v, %v", codes, err)
	}
	apps, err := s.AppPasswords(ctx)
	if err != nil || len(apps) != 1 || apps[0].Name != "phone" || apps[0].Created.IsZero() {
		t.Fatalf("AppPasswords = %+v, %v", apps, err)
	}
	if err := s.RevokeAppPassword(ctx, "phone"); err != nil || len(f.Apps) != 0 {
		t.Fatalf("RevokeAppPassword = %v, %v", err, f.Apps)
	}
	if err := s.DisableTwoFactor(ctx); err != nil || f.Factor {
		t.Fatalf("DisableTwoFactor = %v", err)
	}
}

func TestPasswordChangeGivesAToken(t *testing.T) {
	s, f, ctx := loggedIn(t)
	if _, err := s.ChangePassword(ctx, "a@example.org", "wrong", "a very long new password"); !errors.Is(err, mail.ErrCredentials) {
		t.Fatalf("a wrong current password = %v", err)
	}
	// The new password is judged first: a weak one is told as weak, whatever the current one is.
	if _, err := s.ChangePassword(ctx, "a@example.org", "wrong", "short"); !errors.As(err, new(*mail.PasswordRefused)) {
		t.Fatalf("a weak password with a wrong current one = %v", err)
	}
	_, err := s.ChangePassword(ctx, "a@example.org", "right", "short")
	var refused *mail.PasswordRefused
	if !errors.As(err, &refused) || refused.Rule != mail.PasswordTooShort || refused.N != 15 {
		t.Fatalf("a short password = %v", err)
	}
	tok, err := s.ChangePassword(ctx, "a@example.org", "right", "a very long new password")
	if err != nil || raw(tok) != "tok-a2" {
		t.Fatalf("ChangePassword = %q, %v", tok, err)
	}
	f.Factor = true
	if _, err := s.ChangePassword(ctx, "a@example.org", "right", "another very long password"); !errors.Is(err, mail.ErrCode) {
		t.Fatalf("no code for a second factor = %v", err)
	}
	if _, err := s.ChangePassword(mail.WithCode(ctx, "123456"), "a@example.org", "right", "another very long password"); err != nil {
		t.Fatalf("with the code = %v", err)
	}
	if last := f.Seen[len(f.Seen)-1].Body; last["code"] != "123456" {
		t.Errorf("the code did not go to the core: %v", last)
	}
}

func TestSettingUpTheSecondFactor(t *testing.T) {
	s, f, ctx := loggedIn(t)
	secret, step, err := s.BeginTwoFactor(ctx, "a@example.org", "right")
	if err != nil || secret != "JBSWY3DP" || step != "step-enrol" {
		t.Fatalf("BeginTwoFactor = %q, %q, %v", secret, step, err)
	}
	if got := f.Seen[len(f.Seen)-1]; got.Auth != "Bearer tok-a" || got.Body["address"] != nil {
		t.Errorf("in a session the token goes, not the address: %+v", got)
	}
	if _, _, err := s.FinishTwoFactor(ctx, "a@example.org", step, "000000"); !errors.Is(err, mail.ErrCredentials) {
		t.Errorf("a wrong first code = %v", err)
	}
	tok, codes, err := s.FinishTwoFactor(ctx, "a@example.org", step, "123456")
	if err != nil || raw(tok) != "tok-a3" || len(codes) != 2 {
		t.Fatalf("FinishTwoFactor = %q, %v, %v", tok, codes, err)
	}
	if _, _, err := s.BeginTwoFactor(ctx, "a@example.org", "right"); !errors.Is(err, mail.ErrHasSecondFactor) {
		t.Errorf("a second set-up = %v", err)
	}
}

func TestSettingUpTheSecondFactorBeforeAnySession(t *testing.T) {
	s, f := newStore(t)
	ctx := ctxFrom("192.0.2.7")
	secret, step, err := s.BeginTwoFactor(ctx, "enrol@example.org", "right")
	if err != nil || secret != "ENROLSECRET" || step != "enrol-step" {
		t.Fatalf("BeginTwoFactor = %q, %q, %v", secret, step, err)
	}
	if got := f.Seen[len(f.Seen)-1]; got.Auth != "" || got.Body["address"] != "enrol@example.org" {
		t.Errorf("without a session the address goes, not a token: %+v", got)
	}
	if _, _, err := s.BeginTwoFactor(ctx, "a@example.org", "right"); !errors.Is(err, mail.ErrEnrolRefused) {
		t.Errorf("an account that is not enrolling = %v", err)
	}
	if _, _, err := s.BeginTwoFactor(ctx, "enrol@example.org", "wrong"); !errors.Is(err, mail.ErrCredentials) {
		t.Errorf("a wrong password = %v", err)
	}
	tok, codes, err := s.FinishTwoFactor(ctx, "enrol@example.org", step, "123456")
	if err != nil || raw(tok) != "tok-a3" || len(codes) != 2 {
		t.Fatalf("FinishTwoFactor = %q, %v, %v", tok, codes, err)
	}
}

func TestRefusalsOfTheAccountHaveTheirWords(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Fresh = true
	if err := s.DisableTwoFactor(ctx); !errors.Is(err, mail.ErrNoSecondFactor) {
		t.Errorf("no second factor to remove = %v", err)
	}
	if got := accountError(&Refusal{Kind: "disabled", Status: 403}); !errors.Is(got, mail.ErrSession) {
		t.Errorf("a closed account = %v", got)
	}
	tf, err := s.TwoFactor(ctx)
	if err != nil || !tf.CodesMasked {
		t.Errorf("the codes left are not said masked: %+v, %v", tf, err)
	}
}
